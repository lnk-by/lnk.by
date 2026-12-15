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
  { name: "lang", hint: "e.g. en, de" },
  { name: "hour", hint: "0–23, UTC (number)" },
];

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

  // menu decides what Ctrl+Space offers based on what's just before the caret: the values for a field
  // once the caret follows `<field> ==`, otherwise the field names. partial is whatever the user has
  // already typed, so the list filters as they go; removeLen is how much of that to replace on pick.
  function menu() {
    const ta = taRef.current;
    const pos = ta ? ta.selectionStart : value.length;
    const before = value.slice(0, pos);
    const vm = before.match(/\b(os|device|browser|country|lang)\s*(?:==|!=)\s*("?)([A-Za-z]*)$/);
    if (vm) {
      const field = vm[1], quoteOpen = vm[2] === '"', partial = vm[3].toLowerCase();
      const all = CEL_VALUES[field] ?? [];
      const hit = all.filter((v) => v.name.toLowerCase().startsWith(partial));
      return {
        heading: field + " values",
        items: hit.length ? hit : all,
        removeLen: vm[3].length + (quoteOpen ? 1 : 0),
        wrap: (n: string) => `"${n}"`,
      };
    }
    const fm = before.match(/([A-Za-z]*)$/);
    const partial = (fm ? fm[1] : "").toLowerCase();
    const hit = CEL_VARS.filter((v) => v.name.startsWith(partial));
    return {
      heading: "fields",
      items: hit.length ? hit : CEL_VARS,
      removeLen: fm ? fm[1].length : 0,
      wrap: (n: string) => n,
    };
  }

  function pick(name: string, removeLen: number, wrap: (n: string) => string) {
    const ta = taRef.current;
    const caret = ta ? ta.selectionStart : value.length;
    const end = ta ? ta.selectionEnd : value.length;
    const start = Math.max(0, caret - removeLen);
    const ins = wrap(name);
    const next = value.slice(0, start) + ins + value.slice(end);
    onChange(next);
    setSuggest(false);
    requestAnimationFrame(() => {
      if (!ta) return;
      ta.focus();
      const p = start + ins.length;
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
                  if (it) { e.preventDefault(); pick(it.name, m.removeLen, m.wrap); return; }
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
                  onMouseDown={(e) => { e.preventDefault(); pick(v.name, m.removeLen, m.wrap); }}
                >
                  <code>{v.name}</code>
                  {"hint" in v && v.hint && <span className="cel-suggest-hint">{v.hint}</span>}
                </button>
              ))}
            </div>
          )}
        </div>
        <div className="cond-hint">
          Fields: {CEL_VARS.map((v, i) => (
            <span key={v.name}>
              {i > 0 && " "}
              <code>{v.name}</code>
            </span>
          ))}
          {" — press "}
          <kbd>Ctrl</kbd>+<kbd>Space</kbd> for the list (field names, or values after <code>==</code>). Strings need quotes; combine with <code>&amp;&amp;</code> / <code>||</code>.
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
