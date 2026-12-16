import { useCallback, useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { useSession } from "../lib/useSession";
import type { LandingPage, PageTemplate, ShortURL } from "../api/types";

const TEMPLATE_ICON: Record<string, string> = {
  "visit-card": "🪪",
  links: "🔗",
  event: "🎟️",
  landing: "🚀",
  splash: "⏩",
  linkhub: "🧭",
  menu: "🍽️",
  form: "📝",
};

const TEMPLATE_DESC: Record<string, string> = {
  "visit-card": "A personal card — photo, name, title and contact details.",
  links: "A link-in-bio hub: avatar, bio and a stack of buttons.",
  event: "Promote an event — date, location and an RSVP button.",
  landing: "A focused page with a headline, pitch and call-to-action.",
  splash: "A brief branded screen that auto-forwards to your link.",
  linkhub: "A hub of buttons powered by a router — pick several short links.",
  menu: "A menu or list — any number of items, each with a picture, name and text.",
  form: "A form or survey — text, single- and multi-choice questions; answers are logged.",
};

export default function Pages() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const confirm = useConfirm();
  const [searchParams] = useSearchParams();
  // When present, we arrived from a link's 🪪 button: pick (or create) a page to attach to it.
  const attachTo = searchParams.get("attachTo");
  const [attaching, setAttaching] = useState<string | null>(null);

  const [pages, setPages] = useState<LandingPage[]>([]);
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [templates, setTemplates] = useState<PageTemplate[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [picking, setPicking] = useState(false);
  const [creating, setCreating] = useState<string | null>(null);
  const [previews, setPreviews] = useState<Record<string, string>>({});
  const [shortBase, setShortBase] = useState("");
  const [linking, setLinking] = useState<string | null>(null);
  const [linkResult, setLinkResult] = useState<Record<string, string>>({});

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const [p, t, base, ls] = await Promise.all([
        api.listPages(),
        api.pageTemplates(),
        getShortUrlBase().catch(() => ""),
        api.listShortURLs().catch(() => [] as ShortURL[]),
      ]);
      setPages(p);
      setTemplates(t);
      setShortBase(base);
      setLinks(ls);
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

  // Render a live thumbnail of each existing page from its own configuration,
  // so the card shows the real page (not just a template icon).
  useEffect(() => {
    let alive = true;
    for (const pg of pages) {
      api
        .previewPage(pg.template, pg.configuration as Record<string, unknown>)
        .then((html) => { if (alive) setPreviews((prev) => ({ ...prev, [pg.id]: html })); })
        .catch(() => { /* keep the icon fallback */ });
    }
    return () => { alive = false; };
  }, [pages]);

  async function createFrom(template: PageTemplate) {
    if (creating) return;
    setCreating(template.name);
    setError(null);
    try {
      const page = await api.createPage({
        name: "Untitled " + template.label.toLowerCase(),
        template: template.name,
        configuration: {},
      });
      // Arrived here to give a link a page: attach the new page, then open it to style.
      if (attachTo) await api.attachLandingPage(attachTo, page.id).catch(() => {});
      navigate(`/pages/${page.id}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't create the page.");
      setCreating(null);
      setPicking(false);
    }
  }

  // Attach an existing page to the link we came from, then return to Links.
  async function attachExisting(page: LandingPage) {
    if (!attachTo || attaching) return;
    setAttaching(page.id);
    setError(null);
    try {
      await api.attachLandingPage(attachTo, page.id);
      navigate("/");
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't attach the page.");
      setAttaching(null);
    }
  }

  // Clone a page's content into a new page, e.g. to point a different link at a variant.
  async function duplicate(page: LandingPage) {
    setError(null);
    try {
      const copy = await api.createPage({
        name: "Copy of " + page.name,
        template: page.template,
        configuration: page.configuration,
      });
      setPages((prev) => [copy, ...prev]);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't duplicate the page.");
    }
  }

  // Flow 2: mint a short link that points at this page. target is the page's public path as a
  // post-detach fallback; the server resolves the live page URL from landingPageId on redirect.
  async function createLink(page: LandingPage) {
    if (linking) return;
    setLinking(page.id);
    setError(null);
    try {
      // The server derives the target from the page; we only need to send landingPageId.
      const su = await api.createShortURL({ target: "", landingPageId: page.id });
      const full = shortBase ? shortUrl(shortBase, su.key) : su.key;
      setLinkResult((prev) => ({ ...prev, [page.id]: full }));
      void navigator.clipboard?.writeText(full);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't create a short link.");
    } finally {
      setLinking(null);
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

  // Which links use each page — pages are shared, so a page can be used by several links.
  const usage = new Map<string, ShortURL[]>();
  for (const l of links) {
    if (!l.landingPageId) continue;
    const arr = usage.get(l.landingPageId) ?? [];
    arr.push(l);
    usage.set(l.landingPageId, arr);
  }

  const toggleSel = (pageId: string) =>
    setSelected((s) => {
      const n = new Set(s);
      if (n.has(pageId)) n.delete(pageId);
      else n.add(pageId);
      return n;
    });
  const selectAll = () => setSelected(new Set(pages.map((p) => p.id)));
  const selectAttached = () => setSelected(new Set(pages.filter((p) => usage.has(p.id)).map((p) => p.id)));
  const selectUnattached = () => setSelected(new Set(pages.filter((p) => !usage.has(p.id)).map((p) => p.id)));

  async function bulkDelete() {
    const ids = [...selected];
    if (!ids.length) return;
    const inUse = ids.filter((id) => (usage.get(id)?.length ?? 0) > 0).length;
    const ok = await confirm({
      title: `Delete ${ids.length} page${ids.length > 1 ? "s" : ""}?`,
      body:
        inUse > 0
          ? `${inUse} ${inUse > 1 ? "are" : "is"} still used by a link, which will fall back to its own target. This can't be undone.`
          : "This can't be undone.",
      confirmLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    const results = await Promise.allSettled(ids.map((id) => api.deletePage(id)));
    const failed = ids.filter((_, i) => results[i].status === "rejected").length;
    setSelected(new Set());
    if (failed) setError(`${failed} page(s) couldn't be deleted.`);
    void load();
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
        <div className="right">
          <button className="btn btn-primary" onClick={() => setPicking(true)}>+ New page</button>
        </div>
      </div>

      {attachTo && (
        <div className="attach-banner">
          <span>
            Choose a landing page for <span className="mono">{attachTo}</span> — or create a new one.
          </span>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/")}>← Back to link</button>
        </div>
      )}

      {error && <div className="err">{error}</div>}

      {loading ? (
        <div className="card"><div className="empty"><span className="spinner" /> Loading…</div></div>
      ) : pages.length === 0 ? (
        <div className="card"><div className="empty">No pages yet — click “New page” to make one.</div></div>
      ) : (
        <>
          {!attachTo && (
            <div className="pages-toolbar">
              <div className="sel-actions">
                <span className="muted">
                  {selected.size > 0 ? `${selected.size} selected` : `${pages.length} page${pages.length > 1 ? "s" : ""}`}
                </span>
                <button type="button" className="linklike" onClick={selectAll}>Select all</button>
                <button type="button" className="linklike" onClick={selectAttached}>Attached</button>
                <button type="button" className="linklike" onClick={selectUnattached}>Unattached</button>
                {selected.size > 0 && <button type="button" className="linklike" onClick={() => setSelected(new Set())}>Clear</button>}
              </div>
              {selected.size > 0 && (
                <button className="btn btn-danger btn-sm" onClick={() => void bulkDelete()}>Delete {selected.size} selected</button>
              )}
            </div>
          )}
          <div className="pagegrid">
            {pages.map((page) => (
            <div className={"card pagecard" + (selected.has(page.id) ? " selected" : "")} key={page.id}>
              {!attachTo && (
                <label className="pagecard-check" title="Select">
                  <input type="checkbox" checked={selected.has(page.id)} onChange={() => toggleSel(page.id)} />
                </label>
              )}
              <button className="pagecard-open" onClick={() => navigate(`/pages/${page.id}`)} aria-label={`Edit ${page.name}`}>
                <div className="tpl-thumb">
                  {previews[page.id] ? (
                    <iframe className="tpl-frame" srcDoc={previews[page.id]} sandbox="" scrolling="no" tabIndex={-1} title={page.name} />
                  ) : (
                    <div className="tpl-thumb-fallback pagecard-thumb">{TEMPLATE_ICON[page.template] ?? "📄"}</div>
                  )}
                </div>
              </button>
              <div className="pagecard-meta">
                <div className="pagecard-name">{page.name}</div>
                <div className="pagecard-sub mono">{page.template}</div>
                {!attachTo && (
                  <div className="pagecard-usage">
                    {(usage.get(page.id)?.length ?? 0) === 0 ? (
                      <span className="usage-free">Not attached</span>
                    ) : (
                      usage.get(page.id)!.map((l) => (
                        <button
                          key={l.key}
                          type="button"
                          className="usage-chip"
                          title={`Used by ${l.key} — open in Links`}
                          onClick={() => navigate(`/?focus=${encodeURIComponent(l.key)}`)}
                        >
                          🔗 {l.key}
                        </button>
                      ))
                    )}
                  </div>
                )}
              </div>
              <div className="pagecard-actions">
                {attachTo ? (
                  <button
                    className="btn btn-primary btn-sm attach-btn"
                    disabled={attaching != null}
                    onClick={() => void attachExisting(page)}
                  >
                    {attaching === page.id ? <span className="spinner" /> : "Attach to link"}
                  </button>
                ) : (
                  <>
                    <button className="iconbtn" onClick={() => navigate(`/pages/${page.id}`)}>Edit</button>
                    {page.url && <a className="iconbtn" href={page.url} target="_blank" rel="noopener">Open ↗</a>}
                    <button className="iconbtn" disabled={linking === page.id} onClick={() => void createLink(page)}>
                      {linking === page.id ? "…" : "🔗 Short link"}
                    </button>
                    <button className="iconbtn" onClick={() => void duplicate(page)}>Duplicate</button>
                    <button className="iconbtn danger" onClick={() => void remove(page)}>Delete</button>
                  </>
                )}
              </div>
              {!attachTo && linkResult[page.id] && (
                <div className="pagecard-link">
                  <span className="mono" title={linkResult[page.id]}>{linkResult[page.id]}</span>
                  <button
                    className="iconbtn icon"
                    title="Copy short link"
                    aria-label="Copy short link"
                    onClick={() => void navigator.clipboard?.writeText(linkResult[page.id])}
                  >
                    ⧉
                  </button>
                </div>
              )}
            </div>
          ))}
          </div>
        </>
      )}

      {picking && (
        <TemplatePicker
          templates={templates}
          creating={creating}
          onPick={createFrom}
          onClose={() => { if (!creating) setPicking(false); }}
        />
      )}
    </>
  );
}

function TemplatePicker({
  templates,
  creating,
  onPick,
  onClose,
}: {
  templates: PageTemplate[];
  creating: string | null;
  onPick: (t: PageTemplate) => void;
  onClose: () => void;
}) {
  const [previews, setPreviews] = useState<Record<string, string>>({});

  useEffect(() => {
    let alive = true;
    for (const t of templates) {
      api
        .previewPage(t.name, (t.defaults ?? {}) as Record<string, unknown>)
        .then((html) => { if (alive) setPreviews((prev) => ({ ...prev, [t.name]: html })); })
        .catch(() => { /* leave the icon fallback in place */ });
    }
    return () => { alive = false; };
  }, [templates]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  return (
    <div className="modal-overlay" onClick={onClose}>
      <div className="modal picker-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>Choose a template</h2>
            <div className="sub">Pick a starting point — you can change every word, color and image after.</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label="Close">✕</button>
        </div>

        <div className="picker-grid">
          {templates.length === 0 && <div className="empty">No templates available.</div>}
          {templates.map((t) => {
            const html = previews[t.name];
            const busy = creating === t.name;
            return (
              <button
                key={t.name}
                className="tpl-card"
                onClick={() => onPick(t)}
                disabled={creating != null}
              >
                <div className="tpl-thumb">
                  {html ? (
                    <iframe
                      className="tpl-frame"
                      title={t.label}
                      srcDoc={html}
                      sandbox=""
                      scrolling="no"
                      tabIndex={-1}
                    />
                  ) : (
                    <div className="tpl-thumb-fallback">{TEMPLATE_ICON[t.name] ?? "📄"}</div>
                  )}
                  {busy && <div className="tpl-busy"><span className="spinner" /> Creating…</div>}
                  <span className="tpl-use">Use this template →</span>
                </div>
                <div className="tpl-meta">
                  <div className="tpl-title">
                    <span className="tpl-ico">{TEMPLATE_ICON[t.name] ?? "📄"}</span>
                    {t.label}
                  </div>
                  {TEMPLATE_DESC[t.name] && <div className="tpl-desc">{TEMPLATE_DESC[t.name]}</div>}
                </div>
              </button>
            );
          })}
        </div>
      </div>
    </div>
  );
}
