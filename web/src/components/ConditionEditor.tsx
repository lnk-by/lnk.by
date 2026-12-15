import { useRef, useState } from "react";

// A visitor condition, authored either as a few simple rules (ANDed) or as raw CEL. The stored
// value is always a CEL string ("" = always / any visitor).

// The variables a condition can reference, with a hint — shown in the field tip and the Ctrl+Space
// autocomplete. Keep in sync with the server's CEL env (service/routing).
const CEL_VARS: { name: string; hint: string }[] = [
  { name: "os", hint: "ios · android · windows · macos · linux" },
  { name: "device", hint: "mobile · tablet · desktop" },
  { name: "browser", hint: "e.g. Chrome, Safari" },
  { name: "country", hint: "ISO-2 upper-case, e.g. DE" },
  { name: "lang", hint: "primary language, e.g. en, de" },
  { name: "langs", hint: 'all accepted languages (list) — e.g. "de" in langs' },
  { name: "hour", hint: "0–23, UTC (number)" },
  { name: "now", hint: "request time — now.getHours(), now.getDayOfWeek() …" },
  { name: "tz", hint: "visitor's zone, approx. from country ('' → UTC)" },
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
const CEL_VALUES: Record<string, { name: string; hint?: string }[]> = {
  os: ["ios", "android", "windows", "macos", "linux"].map((name) => ({ name })),
  device: ["mobile", "tablet", "desktop"].map((name) => ({ name })),
  browser: ["Chrome", "Safari", "Firefox", "Edge", "Opera", "Samsung Internet"].map((name) => ({ name })),
  country: [
    { name: "US", hint: "United States" }, { name: "GB", hint: "United Kingdom" },
    { name: "DE", hint: "Germany" }, { name: "FR", hint: "France" },
    { name: "IT", hint: "Italy" }, { name: "ES", hint: "Spain" },
    { name: "NL", hint: "Netherlands" }, { name: "SE", hint: "Sweden" },
    { name: "PL", hint: "Poland" }, { name: "CA", hint: "Canada" },
    { name: "AU", hint: "Australia" }, { name: "JP", hint: "Japan" },
    { name: "CN", hint: "China" }, { name: "IN", hint: "India" },
    { name: "BR", hint: "Brazil" }, { name: "IL", hint: "Israel" },
  ],
  lang: [
    { name: "en", hint: "English" }, { name: "de", hint: "German" },
    { name: "fr", hint: "French" }, { name: "es", hint: "Spanish" },
    { name: "it", hint: "Italian" }, { name: "pt", hint: "Portuguese" },
    { name: "nl", hint: "Dutch" }, { name: "sv", hint: "Swedish" },
    { name: "pl", hint: "Polish" }, { name: "ru", hint: "Russian" },
    { name: "ja", hint: "Japanese" }, { name: "zh", hint: "Chinese" },
    { name: "ar", hint: "Arabic" }, { name: "he", hint: "Hebrew" },
  ],
};

// The operators the Ctrl+Space menu offers once a field name has been typed. String fields compare
// for (in)equality or membership; hour also takes the numeric comparisons. The insert text leaves
// the caret where the value goes next (a trailing space, or an open bracket for `in`).
type Op = { name: string; hint: string; insert: string; caret?: number };
const OPS_STR: Op[] = [
  { name: "==", hint: "equals", insert: "== " },
  { name: "!=", hint: "doesn't equal", insert: "!= " },
  { name: "in", hint: "is one of a list", insert: "in []", caret: 4 }, // caret lands inside the brackets
];
const OPS_NUM: Op[] = [
  { name: "==", hint: "equals", insert: "== " },
  { name: "!=", hint: "doesn't equal", insert: "!= " },
  { name: ">=", hint: "at or after", insert: ">= " },
  { name: "<", hint: "before", insert: "< " },
  { name: "<=", hint: "at or before", insert: "<= " },
  { name: ">", hint: "after", insert: "> " },
];
// `langs` is a list, so it takes list macros rather than a scalar comparison. The caret lands inside
// the empty quotes so the next thing typed is the language to match.
const OPS_LIST: Op[] = [
  { name: ".exists(…)", hint: "any accepted language matches", insert: '.exists(l, l == "")', caret: 17 },
  { name: ".all(…)", hint: "every accepted language matches", insert: '.all(l, l == "")', caret: 14 },
];
// `now` is a timestamp; these are its CEL methods. Each returns a number to compare against, so the
// snippet leaves a trailing space ready for `>= 9` etc. Pass an IANA zone to any getter for local
// time, e.g. now.getHours("Europe/Berlin").
const OPS_TIME: Op[] = [
  { name: `.getHours("${LOCAL_TZ}")`, hint: "hour in your zone — editable", insert: `.getHours("${LOCAL_TZ}") ` },
  { name: ".getHours(tz)", hint: "hour in the visitor's zone (from country)", insert: ".getHours(tz) " },
  { name: ".getDayOfWeek()", hint: "0 Sun … 6 Sat (UTC)", insert: ".getDayOfWeek() " },
  { name: ".getMonth()", hint: "0 Jan … 11 Dec", insert: ".getMonth() " },
  { name: ".getDate()", hint: "day of month, 1–31", insert: ".getDate() " },
  { name: ".getMinutes()", hint: "0–59", insert: ".getMinutes() " },
  { name: ".getFullYear()", hint: "year, e.g. 2026", insert: ".getFullYear() " },
];

const FIELDS: { key: string; label: string; values: string[] }[] = [
  { key: "os", label: "OS", values: ["ios", "android", "windows", "macos", "linux"] },
  { key: "device", label: "Device", values: ["mobile", "tablet", "desktop"] },
  { key: "country", label: "Country", values: [] }, // ISO-2, upper-case (e.g. DE)
  { key: "lang", label: "Language", values: [] }, // e.g. en
];

interface Clause {
  field: string;
  value: string;
}

// parseSimple turns a CEL string into simple clauses, or null if it isn't a plain AND of
// `field == "value"` over the supported fields (then we fall back to advanced/raw editing).
function parseSimple(cel: string): Clause[] | null {
  const t = cel.trim();
  if (!t) return [];
  const clauses: Clause[] = [];
  for (const part of t.split("&&")) {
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
        heading: "time zones",
        removeLen: typed.length,
        items: (hit.length ? hit : TZ_ZONES).map((z) => ({ name: z, hint: undefined as string | undefined, insert: z, caret: undefined as number | undefined })),
      };
    }

    const vm =
      before.match(/\b(os|device|browser|country|lang)\s*(?:==|!=)\s*("?)([A-Za-z]*)$/) ||
      before.match(/\b(os|device|browser|country|lang)\s+in\s*\[[^\]]*?("?)([A-Za-z]*)$/);
    if (vm) {
      const field = vm[1], quoteOpen = vm[2] === '"', typed = vm[3];
      const all = CEL_VALUES[field] ?? [];
      const hit = all.filter((v) => v.name.toLowerCase().startsWith(typed.toLowerCase()));
      return {
        heading: field + " values",
        removeLen: typed.length + (quoteOpen ? 1 : 0),
        items: (hit.length ? hit : all).map((v) => ({ name: v.name, hint: v.hint, insert: `"${v.name}"`, caret: undefined as number | undefined })),
      };
    }

    const om = before.match(/\b(os|device|browser|country|langs|lang|now|hour)\s+$/);
    if (om) {
      const ops = om[1] === "hour" ? OPS_NUM : om[1] === "langs" ? OPS_LIST : om[1] === "now" ? OPS_TIME : OPS_STR;
      return {
        heading: om[1] + " operators",
        removeLen: 0,
        items: ops.map((o) => ({ name: o.name, hint: o.hint, insert: o.insert, caret: o.caret })),
      };
    }

    const fm = before.match(/([A-Za-z]*)$/);
    const typed = fm ? fm[1] : "";
    const hit = CEL_VARS.filter((v) => v.name.startsWith(typed.toLowerCase()));
    return {
      heading: "fields",
      removeLen: typed.length,
      items: (hit.length ? hit : CEL_VARS).map((v) => ({ name: v.name, hint: v.hint, insert: v.name, caret: undefined as number | undefined })),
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
            <div className="cel-suggest">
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
            Fields: {CEL_VARS.map((v, i) => (
              <span key={v.name}>
                {i > 0 && " "}
                <code>{v.name}</code>
              </span>
            ))}
          </div>
          <div>
            Operators: <code>==</code> equals, <code>!=</code> not, <code>in</code> one of a list{" "}
            (<code>country in ["DE", "FR"]</code>); combine with <code>&amp;&amp;</code> / <code>||</code> / <code>!</code>;{" "}
            <code>hour</code> also takes <code>&lt;</code> <code>&lt;=</code> <code>&gt;</code> <code>&gt;=</code>. Strings need quotes.
          </div>
          <div>
            <code>lang</code> is the visitor's top language; <code>langs</code> is the full accepted list —{" "}
            use <code>"de" in langs</code> or <code>langs.exists(l, l == "de")</code>.
          </div>
          <div>
            Time: <code>now</code> has <code>getHours</code> / <code>getDayOfWeek</code> (0 Sun…6 Sat) /{" "}
            <code>getMonth</code> (0 Jan…11 Dec) etc. For a fixed business zone pass it explicitly — the menu
            defaults to your zone (<code>{LOCAL_TZ}</code>), editable —{" "}
            <code>now.getHours("{LOCAL_TZ}") &gt;= 9 &amp;&amp; now.getHours("{LOCAL_TZ}") &lt; 20</code>.{" "}
            For the visitor's own local time use <code>now.getHours(tz)</code> (<code>tz</code> is approximated from
            their country, UTC if unknown). Weekend: <code>now.getDayOfWeek() == 0 || now.getDayOfWeek() == 6</code>.
          </div>
          <div>
            Press <kbd>Ctrl</kbd>+<kbd>Space</kbd> for suggestions — fields, then operators after a field, then values after <code>==</code> / inside <code>in [ … ]</code>.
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
          ← simple rules
        </button>
      </div>
    );
  }

  return (
    <div className="cond">
      {clauses.length === 0 && <div className="cond-any">Any visitor</div>}
      {clauses.map((c, i) => {
        const field = FIELDS.find((f) => f.key === c.field) ?? FIELDS[0];
        return (
          <div className="cond-row" key={i}>
            <span className="cond-when">{i === 0 ? "When" : "and"}</span>
            <select value={c.field} onChange={(e) => setClause(i, { field: e.target.value, value: "" })}>
              {FIELDS.map((f) => (
                <option key={f.key} value={f.key}>{f.label}</option>
              ))}
            </select>
            <span className="cond-is">is</span>
            {field.values.length ? (
              <select value={c.value} onChange={(e) => setClause(i, { value: e.target.value })}>
                <option value="">choose…</option>
                {field.values.map((v) => (
                  <option key={v} value={v}>{v}</option>
                ))}
              </select>
            ) : (
              <input
                className="fld-input"
                placeholder={c.field === "country" ? "DE" : "en"}
                value={c.value}
                onChange={(e) => setClause(i, { value: c.field === "country" ? e.target.value.toUpperCase() : e.target.value })}
              />
            )}
            <button type="button" className="iconbtn icon danger" onClick={() => commit(clauses.filter((_, j) => j !== i))} aria-label="Remove rule">✕</button>
          </div>
        );
      })}
      <div className="cond-actions">
        <button type="button" className="linklike" onClick={() => commit([...clauses, { field: "os", value: "" }])}>+ rule</button>
        <button type="button" className="linklike" onClick={() => setAdvanced(true)}>advanced (CEL)</button>
      </div>
    </div>
  );
}
