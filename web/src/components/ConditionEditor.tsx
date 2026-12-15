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

  function insertAtCursor(text: string) {
    const ta = taRef.current;
    const start = ta?.selectionStart ?? value.length;
    const end = ta?.selectionEnd ?? value.length;
    const next = value.slice(0, start) + text + value.slice(end);
    onChange(next);
    setSuggest(false);
    requestAnimationFrame(() => {
      if (!ta) return;
      ta.focus();
      const pos = start + text.length;
      ta.setSelectionRange(pos, pos);
    });
  }

  if (advanced) {
    return (
      <div className="cond">
        <div className="cel-wrap">
          <textarea
            ref={taRef}
            className="fld-input cond-cel"
            rows={2}
            placeholder={'os == "ios" && country == "DE"'}
            value={value}
            onChange={(e) => onChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.ctrlKey && (e.code === "Space" || e.key === " ")) {
                e.preventDefault();
                setSuggest((s) => !s);
              } else if (e.key === "Escape") {
                setSuggest(false);
              }
            }}
            onBlur={() => setSuggest(false)}
          />
          {suggest && (
            <div className="cel-suggest">
              {CEL_VARS.map((v) => (
                <button
                  key={v.name}
                  type="button"
                  className="cel-suggest-item"
                  onMouseDown={(e) => { e.preventDefault(); insertAtCursor(v.name); }}
                >
                  <code>{v.name}</code>
                  <span className="cel-suggest-hint">{v.hint}</span>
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
          <kbd>Ctrl</kbd>+<kbd>Space</kbd> for the list. Strings need quotes; combine with <code>&amp;&amp;</code> / <code>||</code>.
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
