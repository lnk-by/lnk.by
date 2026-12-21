# UTM passthrough and the UTM builder

Before this change the redirect sent visitors to the bare target and dropped the short link's query string.
A click on `/go/abc?utm_source=facebook` showed up in lnk.by's own analytics, but the customer's Google
Analytics saw a direct visit. UTM passthrough forwards those parameters, and the link editor gets a UTM
builder for tags that are fixed in the target.

## Behaviour

When passthrough is on for a link, the redirect adds parameters from the click to the target's query:

| Click carries | Added to the target |
|---|---|
| `utm_*` (any key: source, medium, campaign, term, content, id, …) | the same key and value (the first non-empty value if it repeats) |
| `qr=<ref>` where `<ref>` is one of the link's QR codes | `utm_medium=qr&utm_source=<ref>` |
| `qr=<anything else>` | `utm_medium=qr` |
| `qr`, `ref`, `via`, anything else | nothing (they are not forwarded) |

**Precedence:** values already in the target win, then `utm_*` values on the click, then the QR
translation. Only missing keys are filled in. A key that the target already has, even with an empty value,
is never changed.

**Encoding:** the target's own query and `#fragment` are kept exactly as they are. New pairs are
URL-encoded and added in key order before the fragment. Each value is cut to 256 characters.

**Only web targets:** parameters are added only to absolute `http(s)` targets and to our own
landing-page paths. `mailto:`, `tel:`, app deep links and protocol-relative URLs are left unchanged.

**Signed targets are skipped automatically.** An extra parameter would break a pre-signed URL. The target
is left untouched if its query has `X-Amz-Signature` (S3), `X-Goog-Signature` (GCS), `Signature` or
`Key-Pair-Id` (CloudFront), or `sig` together with `se`/`sv`/`expires`/`exp` (Azure SAS and similar).
Keys are matched without regard to case. The check is deliberately small. If it misses a signed URL, the
owner can turn passthrough off for that link.

Example: the target is `https://shop.example/p?utm_source=site`, and the click is
`/go/abc?utm_source=fb&utm_medium=social&qr=poster`, where `poster` is a QR code of this link. The visitor
lands on `https://shop.example/p?utm_source=site&utm_medium=social`.

## Setting

- **Org default**: `organization.utm_passthrough` (boolean, starts **off**). Read it with
  `GET /organizations/{id}/link-settings` (any member). Change it with `PUT /organizations/{id}/link-settings`
  and the body `{"utmPassthrough": true}` (org admin or superadmin). In the UI it is the **Link defaults**
  card in Settings, which only org admins see.
- **Per link**: `shorturl.utm_passthrough`. NULL means inherit, true means on, false means off. In the
  short URL JSON it is `utmPassthrough`: `"inherit" | "on" | "off"`. On create, a missing value becomes
  `"inherit"`. On update (`PUT`), a missing value **keeps the current setting**, so clients that don't
  know the field can't reset it.
- **Existing links:** migration `0039_utm_passthrough.sql` sets every link that already exists to
  `false` (off), not NULL. Turning the org default on later therefore never changes where QR codes that
  are already printed send people. Links created after the migration inherit the org default.
- Every read query (`RetrieveSQL`, `ListSQL`, `RetrieveValidSQL`) also returns the **effective** value:
  the link's own setting, else the org default, else off. A subquery on `organization` provides it, so
  the redirect makes no extra round trip. The only extra query is the QR-ref lookup, which runs only
  when passthrough is on and the click has `qr=`.

## Where it applies

- **Redirect:** both `/go/:id` in `shared/httpapi` (the standalone server) and `aws/redirect` call
  `ShortURL.WithForwardedParams`. That method wraps the pure `shared/service/utm` package (`Params`,
  `Merge` and `LooksSigned`, all unit-tested).
- **Smart links (routers):** the setting and QR codes of the **entry** link (the one that was clicked or
  scanned) apply to the destination the router chose.
- **Landing pages:** a link with a landing page redirects to
  `/landingpages/pages/<id>.html?s=<key>&utm_…`. The interstitial/splash CTA passes the page's `utm_*`
  on to `GET /shorturls/<key>/target?utm_…`. That endpoint merges them into the onward target when the
  link forwards parameters. `qr` is ignored there because the redirect has already translated it.
  An explicit CTA button link is used as-is, without parameters. **Pages that were baked before this
  change need to be published again** before their CTA passes the tags on.
- **Previews for crawlers** are unchanged.

## UTM builder (web)

The link edit dialog on the Links page (it used to be titled "Active window") now has these parts:

- The destination URL, plus Source/Medium/Campaign fields. Term and Content sit behind "More UTM fields".
  The fields write into the URL's query, and editing the URL updates the fields. Only the edited pair
  changes, so the rest of the URL is never re-encoded.
- The passthrough select: Organization default (on/off), On, or Off.
- A line that shows where an example click `…?utm_source=newsletter` lands. If the target looks signed,
  it says so.

Landing-page links and router links show only the passthrough select, because their target isn't edited
here. The frontend merge preview in `web/src/lib/utm.ts` mirrors the server's rules.

Because the dialog can now change the target, `PUT /shorturls/{id}` screens a **changed** target the same
way it screens a new link's target (phishing/malware). Before this change, an update skipped that check.

## Not done

- `ref` / `via` passthrough (out of scope).
- A UTM builder in the "shorten" form when a link is created. Tags can be typed into the pasted URL, or
  added afterwards in the edit dialog.
- Per-key allow/deny lists, and renaming parameters (for example `qr` → a custom `utm_content`).
- Re-baking existing landing pages automatically, so that the CTA passthrough reaches pages published
  before this change.
- Telling the owner in the UI that a non-http target is skipped. The builder only disables its fields
  for such targets.
