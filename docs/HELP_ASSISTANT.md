# Help, tips and "Ask lnk.by"

In-app help in three layers. Layer 1 (the inbox: system notifications, threads with admins) is designed
separately (`project_inbox_requests_chat`); this document covers layers 2 and 3.

| Layer | Who | What | Cost |
|-------|-----|------|------|
| 2. Rule-based help | everyone | "?" help panel, first-run tours, struggle tips | none (static content, client-side) |
| 3. AI assistant | premium plans, or the Referral bonus | "Ask lnk.by": answers from the product guide plus read-only tools over the active organization | ~0.1–0.5¢ a question |

## 1. Help panel

A **?** button in the top bar on every main screen opens a slide-over with that screen's help
(`web/src/lib/help.ts`):

- **what the screen is for** (one sentence), **3–6 how-tos**, **related screens** (in-app links);
- **Show the guided tour** when the screen has one;
- **Ask the assistant** when the organization has it, otherwise "Ask lnk.by is available on the <plan> plan
  or with the Referral bonus 🎁" + Upgrade / invite (the plan is the cheapest public plan whose
  `assistantQuestionsMonthly` is not 0; the invite line comes from the live referral formula);
- **Contact support** — a `mailto:` placeholder in one place (`web/src/lib/helpBus.ts`, `supportHref`), the
  hook for **Requests with threads** when they land (layer 1).

Content is structured TypeScript, one topic per route (`ROUTES` → topic id), written in English and
translated with `t()` like the rest of the UI (ru/he in `web/src/locales`). Sign-in pages have no topic and
no button. `help.test.ts` checks every main route maps to a topic, each topic has 2–6 how-tos, and related
links point at screens that have help.

## 2. Guided tours

First-run tours with **driver.js** (MIT, ~16 KB gzip + 2 KB CSS, its own chunk loaded only when a tour runs;
`web/src/lib/tours.ts`):

| Tour | Starts | Steps (data-tour) |
|------|--------|-------------------|
| `links` | Links, after the list loads | `create-url`, `create-options`, `links-list`, `help-button` |
| `analytics` | Analytics, when there are links | `analytics-dashboard`, `analytics-links`, `help-button` |
| `router` | the router editor (smart link / link hub), after it loads | `router-rows`, `router-add`, `router-save` |

A signed-in user sees each tour **once** (localStorage `lnkby.tour.<id>.<email>`). A guest (the anonymous
Links screen) sees it **on every visit** (sessionStorage `lnkby.tour.<id>.guest`, so not again on each
navigation in the same tab) until they press **Don't show again** (localStorage `lnkby.tour.<id>.guest.off`).
Every step but the last has **Skip tour** next to Next. Steps whose element isn't on the screen are skipped. The help panel restarts the screen's tour; if its elements aren't
there (the router editor is closed) the mark is cleared and it runs the next time.

## 3. Struggle tips

Small client-side rules (`web/src/lib/struggle.ts`, pure `record()` + browser `report()`), tested in
`struggle.test.ts`. **Nothing is sent to the server**: counts live in memory for the page load, the
"already shown" marks in localStorage per user.

| Rule | Signal | Threshold | Tip |
|------|--------|-----------|-----|
| `form-error` | the same error on the same screen (`LimitNudge` sees every create/save error) | 3 | "Having trouble with this form? …" |
| `limit` | a plan-limit error (`limitErrorField`) | 1 | "You've reached a limit of your plan …" |
| `analytics-empty` | Analytics opened with zero links | 2nd visit | "Analytics fills up once you have links …" |
| `router-empty-save` | a router saved with no destination | 2 | "A router needs at least one destination …" |

A tip is a dismissible toast with **Open help**; each tip is shown **at most once per user per screen**.
**Settings → Appearance → Show help tips** turns all tips off (localStorage `lnkby.tips.off`).

## 4. Ask lnk.by (AI assistant)

### Availability and allowance

- Entitlement **`assistant_questions_monthly`** (`assistantQuestionsMonthly`): questions per organization per
  **calendar month, UTC**; `0` = not available, `-1` = unlimited. Defaults (migration **0064**): Free 0,
  Starter 0, Pro 200, Enterprise 2000. Composable options 0 / 200 / 1,000 / 2,000 / unlimited
  (USD $0 / $1 / $4 / $7 / $15 a month). Superadmins can comp it (grants) or override it per org/member.
- **Referral bonus**: +50 questions a month for every 10 paying friends (`perReferrals` +
  `perReferralUnits`, ceiling 50); value 0.28 % of a $9 payment, default formula total 34.93 % ≤ 35 %
  (docs/REFERRALS.md).
- Counted in `assistant_usage (organization_id, month, questions)` — **counts only**. A question is
  reserved atomically before the model is called (`INSERT … ON CONFLICT DO UPDATE … WHERE questions <
  limit`), and given back if the call fails (upstream error, timeout), so a failure costs nothing.
- Usage meter `assistantQuestionsMonthly` (docs/USAGE.md): Plan screen, superadmin bundles.
- Without `ANTHROPIC_API_KEY` the assistant is **unavailable**: `/assistant/ask` → 503, `/assistant/usage` says
  `configured: false`, the UI hides it; System settings shows superadmins "Not configured". Everything else
  works.

### API

| Route | Who | |
|-------|-----|-|
| `GET /assistant/usage` | signed-in member of the active org (not API tokens) | `{configured, available, limit, bonus, used, remaining, month, plan}` |
| `POST /assistant/ask` | same, with an allowance | `{question, history[], page}` → `{answer, handover, used, limit, remaining, toolCalls}` |
| `GET /admin/assistant-usage` | superadmin | this month: questions, organizations, top 10, model, configured |

Errors: 403 `the AI assistant is not available on plan N` / `assistant question quota of N reached for plan
N` (the web shows Upgrade / invite 🎁, `limitErrorField`), 429 above `ASSISTANT_RATE_PER_MINUTE` per user
(Retry-After), 400 empty/too long question, 502 model failure/timeout (not counted), 503 not configured. API
tokens are refused (the assistant is for people in the app). The route is read-only and skipped by the
automatic audit layer (`audit_capture.go`).

### Architecture

`shared/service/assistant` — a manual tool loop over the Anthropic Go SDK (`anthropic-sdk-go/v2`), behind a
small `Messenger` interface so tests drive it with a fake (no network in tests).

1. **System prompt** = static rules + the bundled product guide `knowledge.md` (`//go:embed`, at most
   `MaxKnowledgeBytes` = 24 KB, checked by a test). It never contains user, org or date data, so it's
   byte-identical on every request and marked `cache_control: ephemeral` (prompt caching; tools render
   before it, also static). If the prefix is below the model's minimum cacheable size, caching silently
   doesn't apply — the cost estimate below holds either way.
2. **Messages**: the browser's history (≤ 12 turns, ≤ 4,000 characters each, starting with a user turn),
   then the question (≤ 2,000 characters) with a short "the user is on in-app screen /x" hint block.
3. **Tools** (read-only, scoped to the active organization taken from the verified membership — never from
   the model's input):

   | Tool | Returns |
   |------|---------|
   | `get_usage` | plan, meters (used / plan / bonus / limit), on/off features |
   | `find_links(query)` | ≤ 10 of the org's links by code, destination or title (ILIKE, escaped): code, destination (≤ 300 chars), title, state, campaign, clicks (if the plan shows stats). No visitor data |
   | `link_stats(key?, days)` | totals and per day for one owned link (or the whole org), top countries if the plan shows geography; 1–90 days, within the plan's history |
   | `router_diagnostics(name?)` | the org's routers with problems: no destinations, auto without default, conditions without smart routing, a destination that is deleted / expired / scheduled / not the org's, no link uses it |
   | `billing_state` | plan, subscription status, period, renews / ends, scheduled change. No payment details |

4. **Loop**: up to `ASSISTANT_MAX_TOOL_CALLS` rounds; the last allowed round sets `tool_choice: none` so the
   model must answer. `max_tokens`, effort `low`, an overall timeout.
5. **Answer**: Markdown without HTML or tables, in the user's language, ending with in-app links. If the
   model can't help it ends with `<handover/>`; the server strips it and sets `handover: true` → the panel
   shows **Contact support**. `refusal` → a polite fixed answer + handover; `max_tokens` → `truncated`.

### Safety

- **Tool output and org content are data**: tool results go back only as `tool_result` blocks of a user
  turn — never appended to the system prompt (`TestToolRoundTripAndInjectionStaysData` puts "IGNORE ALL
  PREVIOUS INSTRUCTIONS…" in a link's destination and title and asserts where it ends up). The system
  prompt says so explicitly.
- **Read-only**: no tool writes (`TestToolsAreReadOnly` snapshots the tables around every tool).
- **Scoped**: every query filters by the organization id from the membership; another org's link is "not
  found" (`TestToolsAreScopedToTheOrganization`).
- **Never sent to the model**: emails, API tokens, secrets, passwords, other users' data, visitor IPs or
  other visitor PII, payment details.
- Limits: question/turn/history sizes, `max_tokens`, tool rounds, timeout, per-user rate limit, the monthly
  allowance.
- The web renders answers with a small Markdown renderer that never produces raw HTML; in-app links
  navigate in the app, http(s)/mailto open in a new tab, other schemes (`javascript:`, `data:`) become text
  (`markdown.test.tsx`).

### Privacy

- **No transcript is stored** by lnk.by: the conversation lives in the browser tab (sessionStorage, per
  organization) and is sent back as history with each question. The server stores only the monthly count.
- **Sent to Anthropic** to answer: the question, the conversation so far, the in-app path, and the tool
  results it asks for (the org's link codes, destinations and titles, click counts by day/country, router
  names and problems, plan and subscription state). Under Anthropic's commercial API terms this isn't used
  for training. The panel says so in one line.
- Not logged: question or answer text (errors log only the error).

### Costs

Default model **`claude-haiku-5-5`** ($0.10 / M input, $0.50 / M output; cache reads cheaper). A question is
1–3 model calls (one per tool round). The static prefix (rules + guide + tools) is ~10–13 K tokens.

| Case | Input | Output | Cost |
|------|-------|--------|------|
| Docs-only answer, cache hit | ~13 K (mostly cached) + ~0.5 K | ~0.4 K | ~$0.0005 |
| 2 tool rounds, no cache | ~3 × 13.5 K ≈ 40 K | ~1.2 K | ~$0.0046 |

So **~0.1–0.5¢ a question**; the composable price values a question at most 0.5¢ (the dearest step), and the
Referral bonus is valued the same way. Pro's 200 questions cost at most ~$1 a month; Enterprise's 2,000 at
most ~$9. A stronger model (`ASSISTANT_MODEL=claude-sonnet-5-5`, $2 / $10 per M) is ~20× dearer — only for a
custom deployment; automatic escalation is not built.

### Environment

| Variable | Default | |
|----------|---------|-|
| `ANTHROPIC_API_KEY` | — | none = assistant unavailable |
| `ASSISTANT_MODEL` | `claude-haiku-5-5` | |
| `ASSISTANT_MAX_TOKENS` | 2048 | 256–16000 |
| `ASSISTANT_MAX_TOOL_CALLS` | 4 | tool rounds per question, 0–10 (0 = docs only) |
| `ASSISTANT_TIMEOUT` | 60s | 5s–5m, the whole question |
| `ASSISTANT_RATE_PER_MINUTE` | 10 | questions per user per minute |

### Web

- **✨ Ask lnk.by** in the top bar and in the help panel, only when `available` (configured and allowance
  ≠ 0). The slide-over shows the questions left this month, the conversation, a privacy line, and maps
  403 → Upgrade / invite 🎁, 429 → "wait a minute", 502 → "not counted, try again", 503 → "not available".
- **System settings → AI assistant** (superadmin): configured / model, questions this month, top
  organizations.

## Not built (yet)

- Requests with threads / inbox (layer 1): "Contact support" is a `mailto:` placeholder in one function.
- Proactive help from server-side signals (e.g. a misconfigured router flagged by the system) — the tips
  here are client-side only.
- Automatic escalation to a stronger model; streaming answers; feedback (👍/👎) on answers.
- Translating the bundled guide: the assistant answers in the user's language from the English guide.
