import { useCallback, useEffect, useState, type ChangeEvent } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { ensureActiveOrg } from "../lib/org";
import type { LandingPage, PageConfig, PageTemplate, TemplateField } from "../api/types";

// Injected into the preview so a click on an element maps to the field that drives it.
const CLICK_SCRIPT = `<script>
document.addEventListener('click', function (e) {
  var el = e.target.closest('[data-field]');
  if (el) { e.preventDefault(); parent.postMessage({ lnkbyField: el.getAttribute('data-field') }, '*'); }
}, true);
</script>`;

export default function PageEditor() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();

  const [page, setPage] = useState<LandingPage | null>(null);
  const [schema, setSchema] = useState<PageTemplate | null>(null);
  const [name, setName] = useState("");
  const [config, setConfig] = useState<PageConfig>({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);

  const [previewHtml, setPreviewHtml] = useState("");
  const [previewErr, setPreviewErr] = useState<string | null>(null);

  // ---- load ----
  useEffect(() => {
    let alive = true;
    (async () => {
      if (!id) return;
      try {
        await ensureActiveOrg();
        const [p, tmpls] = await Promise.all([api.getPage(id), api.pageTemplates()]);
        if (!alive) return;
        setPage(p);
        setName(p.name);
        setConfig(p.configuration ?? {});
        setSchema(tmpls.find((t) => t.name === p.template) ?? null);
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : "Couldn't load the page.");
      } finally {
        if (alive) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [id]);

  // ---- live preview (debounced) ----
  useEffect(() => {
    if (!page) return;
    const handle = setTimeout(async () => {
      try {
        const html = await api.previewPage(page.template, config);
        const injected = html.includes("</body>") ? html.replace("</body>", CLICK_SCRIPT + "</body>") : html + CLICK_SCRIPT;
        setPreviewHtml(injected);
        setPreviewErr(null);
      } catch {
        setPreviewErr("Preview unavailable — is the server running?");
      }
    }, 300);
    return () => clearTimeout(handle);
  }, [page, config]);

  // ---- click-in-preview focuses the matching field ----
  useEffect(() => {
    function onMessage(e: MessageEvent) {
      const key = (e.data as { lnkbyField?: string } | null)?.lnkbyField;
      if (typeof key !== "string") return;
      const el = document.getElementById(`fld-${key}`);
      el?.scrollIntoView({ block: "center", behavior: "smooth" });
      (el as HTMLElement | null)?.focus();
    }
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, []);

  const setField = useCallback((key: string, value: string) => {
    setConfig((c) => ({ ...c, [key]: value }));
    setDirty(true);
  }, []);

  async function save() {
    if (!page) return;
    setSaving(true);
    setError(null);
    try {
      const updated = await api.updatePage(page.id, { name, template: page.template, configuration: config });
      setPage(updated);
      setDirty(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Save failed.");
    } finally {
      setSaving(false);
    }
  }

  if (loading) {
    return <div className="editor-loading"><span className="spinner" /> Loading…</div>;
  }
  if (!page) {
    return (
      <div className="editor-loading">
        <p>{error ?? "Page not found."}</p>
        <button className="btn btn-ghost" onClick={() => navigate("/pages")}>← Back to Pages</button>
      </div>
    );
  }

  return (
    <div className="editor">
      <header className="editor-top">
        <button className="iconbtn" onClick={() => navigate("/pages")}>← Pages</button>
        <input className="editor-name" value={name} onChange={(e) => { setName(e.target.value); setDirty(true); }} aria-label="Page name" />
        <span className="pill mono">{page.template}</span>
        <div className="editor-top-right">
          {page.url && <a className="iconbtn" href={page.url} target="_blank" rel="noopener">Open ↗</a>}
          <button className="btn btn-primary btn-sm" onClick={() => void save()} disabled={saving || !dirty}>
            {saving ? <span className="spinner" /> : dirty ? "Save" : "Saved"}
          </button>
        </div>
      </header>

      {error && <div className="err" style={{ margin: "10px 16px 0" }}>{error}</div>}

      <div className="editor-body">
        <div className="editor-canvas">
          <div className="hint-pill">👆 Click an element in the preview to jump to its field</div>
          {previewErr ? (
            <div className="empty">{previewErr}</div>
          ) : (
            <iframe title="Page preview" className="preview-frame" srcDoc={previewHtml} sandbox="allow-scripts" />
          )}
        </div>

        <aside className="editor-panel">
          {!schema ? (
            <div className="empty">No field schema for template “{page.template}”.</div>
          ) : (
            schema.fields.map((f) => (
              <div className="fld" key={f.key}>
                <label htmlFor={`fld-${f.key}`}>{f.label} <span className="cls mono">{f.key}</span></label>
                <FieldControl field={f} value={(config[f.key] as string) ?? ""} onChange={(v) => setField(f.key, v)} />
              </div>
            ))
          )}
        </aside>
      </div>
    </div>
  );
}

function FieldControl({ field, value, onChange }: { field: TemplateField; value: string; onChange: (v: string) => void }) {
  const id = `fld-${field.key}`;
  switch (field.type) {
    case "textarea":
      return <textarea id={id} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)} rows={3} />;
    case "color":
      return (
        <div className="color-row">
          <input id={id} type="color" value={/^#[0-9a-fA-F]{6}$/.test(value) ? value : "#1b35e0"} onChange={(e) => onChange(e.target.value)} />
          <input className="fld-input mono" value={value} placeholder="#rrggbb" onChange={(e) => onChange(e.target.value)} />
        </div>
      );
    case "image":
      return <ImageField id={id} value={value} onChange={onChange} />;
    default:
      return <input id={id} type={field.type} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)} />;
  }
}

function ImageField({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function pick(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    setBusy(true);
    setErr(null);
    try {
      const { path } = await api.uploadImage(file);
      onChange(path);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : "Upload failed.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="image-field">
      {value && <img className="image-preview" src={value} alt="" />}
      <label className="btn btn-ghost btn-sm" htmlFor={id} style={{ cursor: "pointer" }}>
        {busy ? <span className="spinner" /> : value ? "Replace image" : "Upload image"}
      </label>
      <input id={id} type="file" accept="image/*" hidden onChange={(e) => void pick(e)} />
      {err && <div className="err" style={{ fontSize: 12 }}>{err}</div>}
    </div>
  );
}
