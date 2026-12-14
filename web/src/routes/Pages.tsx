import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import type { LandingPage, PageTemplate } from "../api/types";

const TEMPLATE_ICON: Record<string, string> = {
  "visit-card": "🪪",
  links: "🔗",
  event: "🎟️",
  landing: "🚀",
};

export default function Pages() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const confirm = useConfirm();

  const [pages, setPages] = useState<LandingPage[]>([]);
  const [templates, setTemplates] = useState<PageTemplate[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [picking, setPicking] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const [p, t] = await Promise.all([api.listPages(), api.pageTemplates()]);
      setPages(p);
      setTemplates(t);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load pages.");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  async function createFrom(template: PageTemplate) {
    setPicking(false);
    setError(null);
    try {
      const page = await api.createPage({
        name: "Untitled " + template.label.toLowerCase(),
        template: template.name,
        configuration: {},
      });
      navigate(`/pages/${page.id}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't create the page.");
    }
  }

  async function remove(page: LandingPage) {
    const ok = await confirm({
      title: "Delete page?",
      body: `"${page.name}" will be permanently deleted.`,
      confirmLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deletePage(page.id);
      setPages((prev) => prev.filter((p) => p.id !== page.id));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't delete the page.");
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>Pages</h1></div>
        <SignInPrompt note="Create landing pages and visit-card pages for your links." />
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Pages</h1>
          <div className="sub">Landing &amp; visit-card pages — a short link can point at one.</div>
        </div>
        <div className="right" style={{ position: "relative" }}>
          <button className="btn btn-primary" onClick={() => setPicking((v) => !v)}>+ New page</button>
          {picking && (
            <div className="menu" onMouseLeave={() => setPicking(false)}>
              {templates.length === 0 && <div className="menu-item muted">No templates</div>}
              {templates.map((t) => (
                <button key={t.name} className="menu-item" onClick={() => void createFrom(t)}>
                  {t.label}
                </button>
              ))}
            </div>
          )}
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      {loading ? (
        <div className="card"><div className="empty"><span className="spinner" /> Loading…</div></div>
      ) : pages.length === 0 ? (
        <div className="card"><div className="empty">No pages yet — click “New page” to make one.</div></div>
      ) : (
        <div className="pagegrid">
          {pages.map((page) => (
            <div className="card pagecard" key={page.id}>
              <button className="pagecard-open" onClick={() => navigate(`/pages/${page.id}`)} aria-label={`Edit ${page.name}`}>
                <div className="pagecard-thumb">{TEMPLATE_ICON[page.template] ?? "📄"}</div>
              </button>
              <div className="pagecard-meta">
                <div className="pagecard-name">{page.name}</div>
                <div className="pagecard-sub mono">{page.template}</div>
              </div>
              <div className="pagecard-actions">
                <button className="iconbtn" onClick={() => navigate(`/pages/${page.id}`)}>Edit</button>
                {page.url && <a className="iconbtn" href={page.url} target="_blank" rel="noopener">Open ↗</a>}
                <button className="iconbtn danger" onClick={() => void remove(page)}>Delete</button>
              </div>
            </div>
          ))}
        </div>
      )}
    </>
  );
}
