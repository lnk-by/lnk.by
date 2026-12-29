import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { SubmissionsDialog } from "../components/SubmissionsDialog";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { useSession } from "../lib/useSession";
import type { LandingPage, PageTemplate, ShortURL } from "../api/types";
import { dir as uiDir, t } from "../lib/i18n";
import { serverLabel } from "../components/FieldControl";
import { rich } from "../lib/rich";
import { PASSWORD_TEMPLATE, showPagePreview, showsPasswordPage } from "../lib/passwordPage";
import { FullActions, UsageMeter, meterFull } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";
import { OrgCell, OrgScopeSwitch, useOrgScope } from "../components/OrgScope";


const TEMPLATE_ICON: Record<string, string> = {
  "visit-card": "🪪",
  links: "🔗",
  event: "🎟️",
  landing: "🚀",
  splash: "⏩",
  linkhub: "🧭",
  menu: "🍽️",
  form: "📝",
  languages: "🗣️",
  brochure: "📖",
  [PASSWORD_TEMPLATE]: "🔒",
};

// A function, not a constant: the descriptions are translated at render time.
function templateDesc(name: string): string | undefined {
  switch (name) {
    case "visit-card": return t("A personal card — photo, name, title and contact details.");
    case "links": return t("A link-in-bio hub: avatar, bio and a stack of buttons.");
    case "event": return t("Promote an event — date, location and an RSVP button.");
    case "landing": return t("A focused page with a headline, pitch and call-to-action.");
    case "splash": return t("A brief branded screen that auto-forwards to your link.");
    case "linkhub": return t("A hub of buttons powered by a router — pick several short links.");
    case "menu": return t("A menu or list — any number of items, each with a picture, name and text.");
    case "form": return t("A form or survey — text, single- and multi-choice questions; answers are logged.");
    case "languages": return t("A first screen where visitors pick their language — each language opens its own page or link.");
    case "brochure": return t("A PDF brochure or guide, one per language, shown page by page and sized for phones.");
    case PASSWORD_TEMPLATE: return t("Your own page for password-protected links — logo, texts and colors around the password field.");
    default: return undefined;
  }
}

export default function Pages() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const confirm = useConfirm();
  const [searchParams] = useSearchParams();
  // When present, we arrived from a link's 🪪 button: pick (or create) a page to attach to it.
  const attachTo = searchParams.get("attachTo");
  // ?create=<template> (e.g. the link editor's "create a password page"): make a page of that template
  // right away and open it in the editor.
  const createParam = searchParams.get("create");
  const autoCreated = useRef(false);
  const [attaching, setAttaching] = useState<string | null>(null);

  const [pages, setPages] = useState<LandingPage[]>([]);
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [templates, setTemplates] = useState<PageTemplate[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [picking, setPicking] = useState(false);
  const meters = useUsage();
  const reloadMeters = meters.reload;
  const scope = useOrgScope();
  const { all, ready } = scope;
  const [creating, setCreating] = useState<string | null>(null);
  const [previews, setPreviews] = useState<Record<string, string>>({});
  const [shortBase, setShortBase] = useState("");
  const [linking, setLinking] = useState<string | null>(null);
  const [linkResult, setLinkResult] = useState<Record<string, string>>({});
  const [answersOf, setAnswersOf] = useState<LandingPage | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const [p, tpls, base, ls] = await Promise.all([
        api.listPages(all),
        api.pageTemplates(),
        getShortUrlBase().catch(() => ""),
        api.listShortURLs(all).catch(() => [] as ShortURL[]),
      ]);
      setPages(p);
      setTemplates(tpls);
      setShortBase(base);
      setLinks(ls);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load pages."));
    } finally {
      setLoading(false);
    }
  }, [all]);

  useEffect(() => {
    if (!isLoggedIn) setLoading(false);
    else if (ready) void load();
  }, [isLoggedIn, ready, load]);

  useEffect(() => {
    if (!createParam || autoCreated.current || loading) return;
    const tpl = templates.find((x) => x.name === createParam);
    if (!tpl) return;
    autoCreated.current = true;
    void createFrom(tpl);
    // createFrom is a plain function of this render; the ref makes this run once.
  }, [createParam, templates, loading]);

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
        name: t("Untitled {template}", { template: serverLabel(template.label).toLowerCase() }),
        template: template.name,
        configuration: {},
      });
      // Arrived here to give a link a page: attach the new page, then open it to style.
      if (attachTo) await api.attachLandingPage(attachTo, page.id).catch(() => {});
      navigate(`/pages/${page.id}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't create the page."));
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
      setError(e instanceof Error ? e.message : t("Couldn't attach the page."));
      setAttaching(null);
    }
  }

  // Clone a page's content into a new page, e.g. to point a different link at a variant.
  async function duplicate(page: LandingPage) {
    setError(null);
    try {
      const copy = await api.createPage({
        name: t("Copy of {name}", { name: page.name }),
        template: page.template,
        configuration: page.configuration,
      });
      setPages((prev) => [copy, ...prev]);
      reloadMeters();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't duplicate the page."));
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
      setError(e instanceof Error ? e.message : t("Couldn't create a short link."));
    } finally {
      setLinking(null);
    }
  }

  async function remove(page: LandingPage) {
    const ok = await confirm({
      title: t("Delete page?"),
      body: t("\"{name}\" will be permanently deleted.", { name: page.name }),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deletePage(page.id);
      setPages((prev) => prev.filter((p) => p.id !== page.id));
      reloadMeters();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't delete the page."));
    }
  }

  // Which links use each page — pages are shared, so a page can be used by several links.
  // A password page is "used" by the protected links that show it.
  const usage = new Map<string, ShortURL[]>();
  for (const l of links) {
    for (const id of [l.landingPageId, l.passwordPageId && showsPasswordPage(l, l.passwordPageId) ? l.passwordPageId : null]) {
      if (!id) continue;
      const arr = usage.get(id) ?? [];
      arr.push(l);
      usage.set(id, arr);
    }
  }
  // A password page's "Open": it has no address of its own, so its rendering opens in a new tab.
  async function previewPassword(page: LandingPage) {
    const win = window.open("", "_blank"); // in the click itself, or a popup blocker may refuse it
    if (!win) return;
    try {
      const html = previews[page.id] ?? (await api.previewPage(page.template, page.configuration as Record<string, unknown>));
      showPagePreview(
        win,
        html,
        page.name,
        {
          note: t("Preview: visitors of a protected link see this page; the password works only there."),
          explain: t("This is only a preview. On the real page, a visitor who enters the link's password and presses Continue goes on to the link's target."),
          ok: t("OK"),
        },
        uiDir(),
      );
    } catch {
      win.close();
      setError(t("Preview unavailable — is the server running?"));
    }
  }

  // Attaching a landing page to a link: a password page can't be one.
  const shown = attachTo ? pages.filter((p) => p.template !== PASSWORD_TEMPLATE) : pages;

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
      title: t("Delete {count} pages?", { count: ids.length }),
      body:
        inUse > 0
          ? t("{count} of them are still used by links, which will fall back to their own targets. This can't be undone.", { count: inUse })
          : t("This can't be undone."),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    const results = await Promise.allSettled(ids.map((id) => api.deletePage(id)));
    const failed = ids.filter((_, i) => results[i].status === "rejected").length;
    setSelected(new Set());
    reloadMeters();
    if (failed) setError(t("{count} pages couldn't be deleted.", { count: failed }));
    void load();
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Pages")}</h1></div>
        <SignInPrompt note={t("Create landing pages and visit-card pages for your links.")} />
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Pages")}</h1>
          <div className="sub">{t("Landing & visit-card pages — a short link can point at one.")}</div>
        </div>
        <div className="right" style={{ display: "flex", gap: 10, alignItems: "center" }}>
          {!attachTo && <OrgScopeSwitch scope={scope} />}
          {meterFull(meters, "maxLandingPages") ? (
            <FullActions field="maxLandingPages" state={meters} />
          ) : (
            <button className="btn btn-primary" onClick={() => setPicking(true)}>{t("+ New page")}</button>
          )}
        </div>
      </div>
      {/* the plan meter is the active organization's: not shown over every organization's pages */}
      {!all && <UsageMeter field="maxLandingPages" state={meters} />}

      {attachTo && (
        <div className="attach-banner">
          <span>
            {rich(t("Choose a landing page for {key} — or create a new one."), { key: <span className="mono" dir="ltr">{attachTo}</span> })}
          </span>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/")}>{t("← Back to link")}</button>
        </div>
      )}

      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />

      {loading ? (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      ) : shown.length === 0 ? (
        <div className="card"><div className="empty">{t("No pages yet — click “New page” to make one.")}</div></div>
      ) : (
        <>
          {!attachTo && (
            <div className="pages-toolbar">
              <div className="sel-actions">
                <span className="muted">
                  {selected.size > 0 ? t("{count} selected", { count: selected.size }) : t("{count} pages", { count: pages.length })}
                </span>
                <button type="button" className="linklike" onClick={selectAll}>{t("Select all")}</button>
                <button type="button" className="linklike" onClick={selectAttached}>{t("Attached")}</button>
                <button type="button" className="linklike" onClick={selectUnattached}>{t("Unattached")}</button>
                {selected.size > 0 && <button type="button" className="linklike" onClick={() => setSelected(new Set())}>{t("Clear")}</button>}
              </div>
              {selected.size > 0 && (
                <button className="btn btn-danger btn-sm" onClick={() => void bulkDelete()}>{t("Delete {count} selected", { count: selected.size })}</button>
              )}
            </div>
          )}
          <div className="pagegrid">
            {shown.map((page) => (
            <div className={"card pagecard" + (selected.has(page.id) ? " selected" : "")} key={page.id}>
              {!attachTo && (
                <label className="pagecard-check" title={t("Select")}>
                  <input type="checkbox" checked={selected.has(page.id)} onChange={() => toggleSel(page.id)} />
                </label>
              )}
              <button className="pagecard-open" onClick={() => navigate(`/pages/${page.id}`)} aria-label={t("Edit {name}", { name: page.name })}>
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
                <div className="pagecard-sub mono" dir="ltr">{page.template}</div>
                {all && <div className="pagecard-sub"><OrgCell id={page.organizationId} names={scope.names} /></div>}
                {!attachTo && (
                  <div className="pagecard-usage">
                    {(usage.get(page.id)?.length ?? 0) === 0 ? (
                      page.template === PASSWORD_TEMPLATE ? (
                        <span className="usage-free">{t("Not used by any link. Choose it in a link's Edit link → Password.")}</span>
                      ) : (
                        <span className="usage-free">{t("Not attached")}</span>
                      )
                    ) : (
                      [
                        <span key="" className="usage-count">{t("Used by {count} links:", { count: usage.get(page.id)!.length })}</span>,
                        ...usage.get(page.id)!.map((l) => (
                        <button
                          key={l.key}
                          type="button"
                          className="usage-chip"
                          title={t("Used by {key} — open in Links", { key: l.key })}
                          dir="ltr"
                          onClick={() => navigate(`/?focus=${encodeURIComponent(l.key)}${all ? "&scope=all" : ""}`)}
                        >
                          {page.template === PASSWORD_TEMPLATE ? "🔒" : "🔗"} {l.key}
                        </button>
                      )),
                      ]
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
                    {attaching === page.id ? <span className="spinner" /> : t("Attach to link")}
                  </button>
                ) : (
                  <>
                    <button className="iconbtn" onClick={() => navigate(`/pages/${page.id}`)}>{t("Edit")}</button>
                    {/* A password page is shown by a protected link's password gate, not at its own address. */}
                    {page.template === PASSWORD_TEMPLATE ? (
                      <button className="iconbtn" onClick={() => void previewPassword(page)} title={t("A password page has no address of its own: this shows how it looks.")}>{t("Preview ↗")}</button>
                    ) : (
                      page.url && <a className="iconbtn" href={page.url} target="_blank" rel="noopener">{t("Open ↗")}</a>
                    )}
                    {page.template !== PASSWORD_TEMPLATE && (
                      <button className="iconbtn" disabled={linking === page.id} onClick={() => void createLink(page)}>
                        {linking === page.id ? "…" : t("🔗 Short link")}
                      </button>
                    )}
                    {page.template === "form" && <button className="iconbtn" onClick={() => setAnswersOf(page)}>{t("Submissions")}</button>}
                    <button className="iconbtn" onClick={() => void duplicate(page)}>{t("Duplicate")}</button>
                    <button className="iconbtn danger" onClick={() => void remove(page)}>{t("Delete")}</button>
                  </>
                )}
              </div>
              {!attachTo && linkResult[page.id] && (
                <div className="pagecard-link">
                  <span className="mono" dir="ltr" title={linkResult[page.id]}>{linkResult[page.id]}</span>
                  <button
                    className="iconbtn icon"
                    title={t("Copy short link")}
                    aria-label={t("Copy short link")}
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

      {answersOf && <SubmissionsDialog page={answersOf} onClose={() => setAnswersOf(null)} />}

      {picking && (
        <TemplatePicker
          templates={attachTo ? templates.filter((x) => x.name !== PASSWORD_TEMPLATE) : templates}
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
    for (const tpl of templates) {
      api
        .previewPage(tpl.name, (tpl.defaults ?? {}) as Record<string, unknown>)
        .then((html) => { if (alive) setPreviews((prev) => ({ ...prev, [tpl.name]: html })); })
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
            <h2>{t("Choose a template")}</h2>
            <div className="sub">{t("Pick a starting point — you can change every word, color and image after.")}</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>

        <div className="picker-grid">
          {templates.length === 0 && <div className="empty">{t("No templates available.")}</div>}
          {templates.map((tpl) => {
            const html = previews[tpl.name];
            const busy = creating === tpl.name;
            const desc = templateDesc(tpl.name);
            return (
              <button
                key={tpl.name}
                className="tpl-card"
                onClick={() => onPick(tpl)}
                disabled={creating != null}
              >
                <div className="tpl-thumb">
                  {html ? (
                    <iframe
                      className="tpl-frame"
                      title={serverLabel(tpl.label)}
                      srcDoc={html}
                      sandbox=""
                      scrolling="no"
                      tabIndex={-1}
                    />
                  ) : (
                    <div className="tpl-thumb-fallback">{TEMPLATE_ICON[tpl.name] ?? "📄"}</div>
                  )}
                  {busy && <div className="tpl-busy"><span className="spinner" /> {t("Creating…")}</div>}
                  <span className="tpl-use">{t("Use this template →")}</span>
                </div>
                <div className="tpl-meta">
                  <div className="tpl-title">
                    <span className="tpl-ico">{TEMPLATE_ICON[tpl.name] ?? "📄"}</span>
                    {serverLabel(tpl.label)}
                  </div>
                  {desc && <div className="tpl-desc">{desc}</div>}
                </div>
              </button>
            );
          })}
        </div>
      </div>
    </div>
  );
}
