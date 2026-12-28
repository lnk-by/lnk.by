import { useRef, useState } from "react";
import { displayName, t } from "../lib/i18n";
import { rich } from "../lib/rich";


// A visitor condition, authored either as a few simple rules (ANDed) or as raw CEL. The stored
// value is always a CEL string ("" = always / any visitor).

// The variables a condition can reference, with a hint — shown in the field tip and the Ctrl+Space
// autocomplete. Keep in sync with the server's CEL env (service/routing).
// A function, not a constant: the hints are translated and the UI language can change at runtime.
const celVars = (): { name: string; hint: string }[] => [
  { name: "os", hint: "ios · android · windows · macos · linux" },
  { name: "device", hint: "mobile · tablet · desktop" },
  { name: "browser", hint: t("e.g. Chrome, Safari") },
  { name: "country", hint: t("ISO-2 upper-case, e.g. DE") },
  { name: "lang", hint: t("primary language, e.g. en, de") },
  { name: "langs", hint: t('all accepted languages (list) — e.g. "de" in langs') },
  { name: "hour", hint: t("0–23, UTC (number)") },
  { name: "now", hint: t("request time — now.getHours(), now.getDayOfWeek() …") },
  { name: "tz", hint: t("visitor's zone, approx. from country ('' → UTC)") },
  { name: "rnd", hint: t("random 0–1, the same for every rule of this route and sticky per visitor (rnd < 0.3 → 30%)") },
];

// The operator authors conditions in their own browser, so an explicit zone defaults to their local
// one (and is always editable). Falls back to UTC if the browser won't report it.
const LOCAL_TZ = (() => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
})();

// A curated set of IANA zones for the explicit-zone autocomplete (now.getHours("…")). Not exhaustive —
// any valid IANA name works; these are the common business zones, with the operator's own zone first.
const TZ_ZONES = [
  LOCAL_TZ, "UTC",
  "America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles",
  "America/Toronto", "America/Sao_Paulo", "America/Mexico_City",
  "Europe/London", "Europe/Dublin", "Europe/Paris", "Europe/Berlin", "Europe/Madrid",
  "Europe/Rome", "Europe/Amsterdam", "Europe/Warsaw", "Europe/Moscow", "Europe/Istanbul",
  "Asia/Jerusalem", "Asia/Dubai", "Asia/Kolkata", "Asia/Shanghai", "Asia/Tokyo",
  "Asia/Singapore", "Asia/Seoul", "Australia/Sydney", "Pacific/Auckland",
].filter((z, i, a) => a.indexOf(z) === i); // dedupe (LOCAL_TZ may already be in the list)

// The values each string field can take — the context-aware side of the Ctrl+Space menu: once the
// caret sits after `<field> ==`, these are offered instead of the field names. country/lang are open
// sets (any ISO code works), so these are the common picks rather than an exhaustive list.
// Country / language hints are their names in the UI language (Intl.DisplayNames).
const COUNTRY_PICKS = ["US", "GB", "DE", "FR", "IT", "ES", "NL", "SE", "PL", "CA", "AU", "JP", "CN", "IN", "BR", "IL"];
const LANG_PICKS = ["en", "de", "fr", "es", "it", "pt", "nl", "sv", "pl", "ru", "ja", "zh", "ar", "he"];
const celValues = (): Record<string, { name: string; hint?: string }[]> => ({
  os: ["ios", "android", "windows", "macos", "linux"].map((name) => ({ name })),
  device: ["mobile", "tablet", "desktop"].map((name) => ({ name })),
  browser: ["Chrome", "Safari", "Firefox", "Edge", "Opera", "Samsung Internet"].map((name) => ({ name })),
  country: COUNTRY_PICKS.map((name) => ({ name, hint: displayName("region", name) })),
  lang: LANG_PICKS.map((name) => ({ name, hint: displayName("language", name) })),
});

// The operators the Ctrl+Space menu offers once a field name has been typed. String fields compare
// for (in)equality or membership; hour also takes the numeric comparisons. The insert text leaves
// the caret where the value goes next (a trailing space, or an open bracket for `in`).
type Op = { name: string; hint: string; insert: string; caret?: number };
const opsStr = (): Op[] => [
  { name: "==", hint: t("equals"), insert: "== " },
  { name: "!=", hint: t("doesn't equal"), insert: "!= " },
  { name: "in", hint: t("is one of a list"), insert: "in []", caret: 4 }, // caret lands inside the brackets
];
const opsNum = (): Op[] => [
  { name: "==", hint: t("equals"), insert: "== " },
  { name: "!=", hint: t("doesn't equal"), insert: "!= " },
  { name: ">=", hint: t("at or after"), insert: ">= " },
  { name: "<", hint: t("before"), insert: "< " },
  { name: "<=", hint: t("at or before"), insert: "<= " },
  { name: ">", hint: t("after"), insert: "> " },
];
// `langs` is a list, so it takes list macros rather than a scalar comparison. The caret lands inside
// the empty quotes so the next thing typed is the language to match.
const opsList = (): Op[] => [
  { name: ".exists(…)", hint: t("any accepted language matches"), insert: '.exists(l, l == "")', caret: 17 },
  { name: ".all(…)", hint: t("every accepted language matches"), insert: '.all(l, l == "")', caret: 14 },
];
// `now` is a timestamp; these are its CEL methods. Each returns a number to compare against, so the
// snippet leaves a trailing space ready for `>= 9` etc. Pass an IANA zone to any getter for local
// time, e.g. now.getHours("Europe/Berlin").
const opsTime = (): Op[] => [
  { name: `.getHours("${LOCAL_TZ}")`, hint: t("hour in your zone — editable"), insert: `.getHours("${LOCAL_TZ}") ` },
  { name: ".getHours(tz)", hint: t("hour in the visitor's zone (from country)"), insert: ".getHours(tz) " },
  { name: ".getDayOfWeek()", hint: t("0 Sun … 6 Sat (UTC)"), insert: ".getDayOfWeek() " },
  { name: ".getMonth()", hint: t("0 Jan … 11 Dec"), insert: ".getMonth() " },
  { name: ".getDate()", hint: t("day of month, 1–31"), insert: ".getDate() " },
  { name: ".getMinutes()", hint: "0–59", insert: ".getMinutes() " },
  { name: ".getFullYear()", hint: t("year, e.g. 2026"), insert: ".getFullYear() " },
];

const fields = (): { key: string; label: string; values: string[] }[] => [
  { key: "os", label: t("OS"), values: ["ios", "android", "windows", "macos", "linux"] },
  { key: "device", label: t("Device"), values: ["mobile", "tablet", "desktop"] },
  { key: "country", label: t("Country"), values: [] }, // ISO-2, upper-case (e.g. DE)
  { key: "lang", label: t("Language"), values: [] }, // e.g. en
];

interface Clause {
  field: string;
  value: string;
}

// parseSimple turns a CEL string into simple clauses, or null if it isn't a plain AND of
// `field == "value"` over the supported fields (then we fall back to advanced/raw editing).
function parseSimple(cel: string): Clause[] | null {
  const src = cel.trim();
  if (!src) return [];
  const clauses: Clause[] = [];
  for (const part of src.split("&&")) {
    const m = part.trim().match(/^(os|device|country|lang)\s*==\s*"([^"]*)"$/);
    if (!m) return null;
    clauses.push({ field: m[1], value: m[2] });
  }
  return clauses;
}

function toCEL(clauses: Clause[]): string {
  return clauses
    .filter((c) => c.value.trim())
    .map((c) => `${c.field} == "${c.value.trim()}"`)
    .join(" && ");
}

export function ConditionEditor({ value, onChange }: { value: string; onChange: (cel: string) => void }) {
  const initial = parseSimple(value);
  const [advanced, setAdvanced] = useState(initial === null);
  const [clauses, setClauses] = useState<Clause[]>(initial ?? []);

  const commit = (next: Clause[]) => {
    setClauses(next);
    onChange(toCEL(next));
  };
  const setClause = (i: number, patch: Partial<Clause>) =>
    commit(clauses.map((c, j) => (j === i ? { ...c, ...patch } : c)));

  const taRef = useRef<HTMLTextAreaElement>(null);
  const [suggest, setSuggest] = useState(false);
  const [active, setActive] = useState(0); // highlighted row in the Ctrl+Space menu (keyboard nav)
  const [, setCursor] = useState(0); // force a re-render on caret move so the menu stays context-aware

  // menu decides what Ctrl+Space offers based on what's just before the caret: values once the caret
  // follows `<field> ==` / `!=` or sits inside a `<field> in [ … ` list; operators right after a bare
  // field name; otherwise the field names. Each item carries its own insert text, and removeLen is how
  // much of what the user already typed to replace on pick (so the list filters as they go).
  function menu() {
    const ta = taRef.current;
    const pos = ta ? ta.selectionStart : value.length;
    const before = value.slice(0, pos);

    // Inside a timestamp method's zone argument: now.getHours("<partial>  — offer IANA zones.
    const zm = before.match(/\.get[A-Za-z]+\(\s*"([\w/+-]*)$/);
    if (zm) {
      const typed = zm[1];
      const hit = TZ_ZONES.filter((z) => z.toLowerCase().includes(typed.toLowerCase()));
      return {
        heading: t("time zones"),
        removeLen: typed.length,
        items: (hit.length ? hit : TZ_ZONES).map((z) => ({ name: z, hint: undefined as string | undefined, insert: z, caret: undefined as number | undefined })),
      };
    }

    const vm =
      before.match(/\b(os|device|browser|country|lang)\s*(?:==|!=)\s*("?)([A-Za-z]*)$/) ||
      before.match(/\b(os|device|browser|country|lang)\s+in\s*\[[^\]]*?("?)([A-Za-z]*)$/);
    if (vm) {
      const field = vm[1], quoteOpen = vm[2] === '"', typed = vm[3];
      const all = celValues()[field] ?? [];
      const hit = all.filter((v) => v.name.toLowerCase().startsWith(typed.toLowerCase()));
      return {
        heading: t("{field} values", { field }),
        removeLen: typed.length + (quoteOpen ? 1 : 0),
        items: (hit.length ? hit : all).map((v) => ({ name: v.name, hint: v.hint, insert: `"${v.name}"`, caret: undefined as number | undefined })),
      };
    }

    const om = before.match(/\b(os|device|browser|country|langs|lang|now|hour)\s+$/);
    if (om) {
      const ops = om[1] === "hour" ? opsNum() : om[1] === "langs" ? opsList() : om[1] === "now" ? opsTime() : opsStr();
      return {
        heading: t("{field} operators", { field: om[1] }),
        removeLen: 0,
        items: ops.map((o) => ({ name: o.name, hint: o.hint, insert: o.insert, caret: o.caret })),
      };
    }

    const fm = before.match(/([A-Za-z]*)$/);
    const typed = fm ? fm[1] : "";
    const vars = celVars();
    const hit = vars.filter((v) => v.name.startsWith(typed.toLowerCase()));
    return {
      heading: t("fields"),
      removeLen: typed.length,
      items: (hit.length ? hit : vars).map((v) => ({ name: v.name, hint: v.hint, insert: v.name, caret: undefined as number | undefined })),
    };
  }

  function pick(insert: string, removeLen: number, caretAt?: number) {
    const ta = taRef.current;
    const caret = ta ? ta.selectionStart : value.length;
    const end = ta ? ta.selectionEnd : value.length;
    const start = Math.max(0, caret - removeLen);
    const next = value.slice(0, start) + insert + value.slice(end);
    onChange(next);
    setSuggest(false);
    requestAnimationFrame(() => {
      if (!ta) return;
      ta.focus();
      const p = start + (caretAt ?? insert.length);
      ta.setSelectionRange(p, p);
      setCursor(p);
    });
  }

  if (advanced) {
    const m = suggest ? menu() : null;
    const act = m ? Math.min(active, Math.max(0, m.items.length - 1)) : 0;
    return (
      <div className="cond">
        <div className="cel-wrap">
          <textarea
            ref={taRef}
            className="fld-input cond-cel"
            dir="ltr"
            rows={2}
            placeholder={'os == "ios" && country == "DE"'}
            value={value}
            onChange={(e) => { onChange(e.target.value); setActive(0); }}
            onKeyUp={(e) => setCursor(e.currentTarget.selectionStart)}
            onClick={(e) => setCursor(e.currentTarget.selectionStart)}
            onKeyDown={(e) => {
              if (e.ctrlKey && (e.code === "Space" || e.key === " ")) {
                e.preventDefault();
                setCursor(e.currentTarget.selectionStart);
                setActive(0);
                setSuggest((s) => !s);
                return;
              }
              if (m) {
                if (e.key === "ArrowDown") { e.preventDefault(); setActive((a) => Math.min(a + 1, m.items.length - 1)); return; }
                if (e.key === "ArrowUp") { e.preventDefault(); setActive((a) => Math.max(a - 1, 0)); return; }
                if (e.key === "Enter" || e.key === "Tab") {
                  const it = m.items[act];
                  if (it) { e.preventDefault(); pick(it.insert, m.removeLen, it.caret); return; }
                }
                if (e.key === "Escape") { e.preventDefault(); setSuggest(false); return; }
              } else if (e.key === "Escape") {
                setSuggest(false);
              }
            }}
            onBlur={() => setSuggest(false)}
          />
          {m && (
            <div className="cel-suggest" dir="ltr">
              <div className="cel-suggest-head">{m.heading}</div>
              {m.items.map((v, i) => (
                <button
                  key={v.name}
                  type="button"
                  ref={(el) => { if (i === act && el) el.scrollIntoView({ block: "nearest" }); }}
                  className={"cel-suggest-item" + (i === act ? " active" : "")}
                  onMouseEnter={() => setActive(i)}
                  onMouseDown={(e) => { e.preventDefault(); pick(v.insert, m.removeLen, v.caret); }}
                >
                  <code>{v.name}</code>
                  {v.hint && <span className="cel-suggest-hint">{v.hint}</span>}
                </button>
              ))}
            </div>
          )}
        </div>
        <div className="cond-hint">
          <div>
            {t("Fields:")} {celVars().map((v, i) => (
              <span key={v.name}>
                {i > 0 && " "}
                <code dir="ltr">{v.name}</code>
              </span>
            ))}
          </div>
          <div>
            {rich(t("Operators: {eq} equals, {ne} not, {in} one of a list ({example}); combine with {and} / {or} / {not}; {hour} also takes {cmp}. Strings need quotes."), {
              eq: <code dir="ltr">==</code>,
              ne: <code dir="ltr">!=</code>,
              in: <code dir="ltr">in</code>,
              example: <code dir="ltr">country in ["DE", "FR"]</code>,
              and: <code dir="ltr">&amp;&amp;</code>,
              or: <code dir="ltr">||</code>,
              not: <code dir="ltr">!</code>,
              hour: <code dir="ltr">hour</code>,
              cmp: <><code dir="ltr">&lt;</code> <code dir="ltr">&lt;=</code> <code dir="ltr">&gt;</code> <code dir="ltr">&gt;=</code></>,
            })}
          </div>
          <div>
            {rich(t("{lang} is the visitor's top language; {langs} is the full accepted list — use {in} or {exists}."), {
              lang: <code dir="ltr">lang</code>,
              langs: <code dir="ltr">langs</code>,
              in: <code dir="ltr">"de" in langs</code>,
              exists: <code dir="ltr">langs.exists(l, l == "de")</code>,
            })}
          </div>
          <div>
            {rich(
              t("Time: {now} has {getHours} / {getDayOfWeek} (0 Sun…6 Sat) / {getMonth} (0 Jan…11 Dec) etc. For a fixed business zone pass it explicitly — the menu defaults to your zone ({zone}), editable — {example}. For the visitor's own local time use {visitorExample} ({tz} is approximated from their country, UTC if unknown). Weekend: {weekend}."),
              {
                now: <code dir="ltr">now</code>,
                getHours: <code dir="ltr">getHours</code>,
                getDayOfWeek: <code dir="ltr">getDayOfWeek</code>,
                getMonth: <code dir="ltr">getMonth</code>,
                zone: <code dir="ltr">{LOCAL_TZ}</code>,
                example: <code dir="ltr">now.getHours("{LOCAL_TZ}") &gt;= 9 &amp;&amp; now.getHours("{LOCAL_TZ}") &lt; 20</code>,
                visitorExample: <code dir="ltr">now.getHours(tz)</code>,
                tz: <code dir="ltr">tz</code>,
                weekend: <code dir="ltr">now.getDayOfWeek() == 0 || now.getDayOfWeek() == 6</code>,
              },
            )}
          </div>
          <div>
            {rich(t("Press {keys} for suggestions — fields, then operators after a field, then values after {eq} / inside {in}."), {
              keys: <><kbd>Ctrl</kbd>+<kbd>Space</kbd></>,
              eq: <code dir="ltr">==</code>,
              in: <code dir="ltr">in [ … ]</code>,
            })}
          </div>
        </div>
        <button
          type="button"
          className="linklike"
          onClick={() => {
            const parsed = parseSimple(value);
            if (parsed) {
              setClauses(parsed);
              setAdvanced(false);
            }
          }}
        >
          {t("← simple rules")}
        </button>
      </div>
    );
  }

  const fieldList = fields();
  return (
    <div className="cond">
      {clauses.length === 0 && <div className="cond-any">{t("Any visitor")}</div>}
      {clauses.map((c, i) => {
        const field = fieldList.find((f) => f.key === c.field) ?? fieldList[0];
        return (
          <div className="cond-row" key={i}>
            <span className="cond-when">{i === 0 ? t("When") : t("and")}</span>
            <select value={c.field} onChange={(e) => setClause(i, { field: e.target.value, value: "" })}>
              {fieldList.map((f) => (
                <option key={f.key} value={f.key}>{f.label}</option>
              ))}
            </select>
            <span className="cond-is">{t("is")}</span>
            {field.values.length ? (
              <select value={c.value} onChange={(e) => setClause(i, { value: e.target.value })}>
                <option value="">{t("choose…")}</option>
                {field.values.map((v) => (
                  <option key={v} value={v}>{v}</option>
                ))}
              </select>
            ) : (
              <input
                className="fld-input"
                dir="ltr"
                placeholder={c.field === "country" ? "DE" : "en"}
                value={c.value}
                onChange={(e) => setClause(i, { value: c.field === "country" ? e.target.value.toUpperCase() : e.target.value })}
              />
            )}
            <button type="button" className="iconbtn icon danger" onClick={() => commit(clauses.filter((_, j) => j !== i))} aria-label={t("Remove rule")}>✕</button>
          </div>
        );
      })}
      <div className="cond-actions">
        <button type="button" className="linklike" onClick={() => commit([...clauses, { field: "os", value: "" }])}>{t("+ rule")}</button>
        <button type="button" className="linklike" onClick={() => setAdvanced(true)}>{t("advanced (CEL)")}</button>
      </div>
    </div>
  );
}
