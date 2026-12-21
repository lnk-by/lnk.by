import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { LinkPreview, LinkPreviewOverride, LinkPreviewState } from "../api/types";
import { fmtRelative, t } from "../lib/i18n";

// LinkPreviewEditor shows a link's messenger/social card as it will look (image, title, description,
// domain) and lets the owner override the title, description and image. Each field independently:
// empty = the captured (automatic) value, which keeps updating underneath on a refresh / target change.
// See docs/LINK_PREVIEW.md.
export function LinkPreviewEditor({ linkKey, domain, onChange }: { linkKey: string; domain: string; onChange?: (effective: LinkPreview) => void }) {
  const [state, setState] = useState<LinkPreviewState | null>(null);
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const fileRef = useRef<HTMLInputElement>(null);

  // keep: unsaved text of a field the operation didn't touch (e.g. resetting the title keeps an edited description)
  const apply = (s: LinkPreviewState, keep: { title?: string; description?: string } = {}) => {
    setState(s);
    setTitle(keep.title ?? s.custom.title);
    setDescription(keep.description ?? s.custom.description);
    onChange?.(s.effective);
  };

  useEffect(() => {
    let live = true;
    api
      .getPreviewState(linkKey)
      .then((s) => live && (setState(s), setTitle(s.custom.title), setDescription(s.custom.description)))
      .catch((e) => live && setError(e instanceof Error ? e.message : t("Couldn't load the link preview.")));
    return () => {
      live = false;
    };
  }, [linkKey]);

  async function run(op: () => Promise<LinkPreviewState>, keep: { title?: string; description?: string } = {}) {
    setBusy(true);
    setError(null);
    try {
      apply(await op(), keep);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't save the link preview."));
    } finally {
      setBusy(false);
    }
  }

  if (!state) return error ? <div className="err">{error}</div> : null;

  const custom = state.custom;
  const save = () => run(() => api.setPreviewOverride(linkKey, { title: title.trim(), description: description.trim(), image: custom.image }));
  // change one stored field only, keeping any unsaved text of the others in their inputs
  const saveField = (o: Partial<LinkPreviewOverride>) =>
    run(() => api.setPreviewOverride(linkKey, { ...custom, ...o }), {
      ...("title" in o ? {} : { title }),
      ...("description" in o ? {} : { description }),
    });
  const dirty = title.trim() !== custom.title || description.trim() !== custom.description;
  const hasCustom = !!(custom.title || custom.description || custom.image);
  // the card as it will look: unsaved text already shown, falling back to the automatic values
  const cardTitle = title.trim() || state.automatic.title;
  const cardDesc = description.trim() || state.automatic.description;
  const cardImage = state.effective.image;
  const refreshLine = [
    state.checkedAt ? t("Captured {when}", { when: fmtRelative(state.checkedAt) }) : "",
    !state.autoRefresh
      ? t("Automatic refresh is off for this link")
      : state.refreshDays === 0
        ? t("Automatic refresh is off for your organization")
        : state.nextRefreshAt && new Date(state.nextRefreshAt).getTime() > Date.now()
          ? t("next automatic refresh {when}", { when: fmtRelative(state.nextRefreshAt) })
          : t("next automatic refresh soon"),
  ]
    .filter(Boolean)
    .join(" · ");

  return (
    <div className="lp-editor">
      <div className="lp-head">
        <span className="lp-label">{t("Link preview")}</span>
        {hasCustom && (
          <button type="button" className="lp-link" disabled={busy} onClick={() => void run(() => api.resetPreview(linkKey))}>
            {t("Reset all to automatic")}
          </button>
        )}
      </div>
      <div className="edit-preview lp-card">
        {cardImage ? <img src={cardImage} alt="" /> : <div className="lp-noimg">{t("No image")}</div>}
        <div className="edit-preview-cap">
          <div className="lp-domain" dir="ltr">{domain}</div>
          {cardTitle && <div className="edit-preview-title">{cardTitle}</div>}
          {cardDesc && <div className="edit-preview-desc">{cardDesc}</div>}
        </div>
      </div>
      {error && <div className="err">{error}</div>}

      {state.refreshable && (
        <div className="lp-row">
          <span className="lp-hint" title={t("Only links clicked in the last 30 days are refreshed; pages that don't change are checked less often.")}>{refreshLine}</span>
          <label className="lp-check">
            <input
              type="checkbox"
              checked={!state.autoRefresh}
              disabled={busy}
              onChange={(e) => void run(() => api.setPreviewAutoRefresh(linkKey, !e.target.checked), { title, description })}
            />
            {t("Keep this preview (don't refresh automatically)")}
          </label>
          <button
            type="button"
            className="btn btn-ghost btn-sm lp-refresh"
            disabled={busy}
            title={t("Fetch the preview from the site again")}
            onClick={() =>
              void run(
                async () => {
                  await api.refreshPreview(linkKey);
                  return api.getPreviewState(linkKey);
                },
                { title, description },
              )
            }
          >
            🔄 {t("Refresh now")}
          </button>
        </div>
      )}

      <div className="lp-row">
        <input ref={fileRef} type="file" accept="image/png,image/jpeg,image/gif,image/webp" hidden onChange={(e) => {
          const f = e.target.files?.[0];
          e.target.value = "";
          if (f) void run(() => api.uploadPreviewImage(linkKey, f), { title, description });
        }} />
        <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => fileRef.current?.click()}>
          {custom.image ? t("Replace image") : t("Upload image")}
        </button>
        {custom.image && (
          <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void saveField({ image: "" })}>
            {t("Use automatic image")}
          </button>
        )}
        <span className="lp-hint">{t("JPEG, PNG, GIF or WebP; resized to 1200px.")}</span>
      </div>

      <label className="sched-field">
        <span className="lp-field-head">
          {t("Title")}
          {custom.title && (
            <button type="button" className="lp-link" disabled={busy} onClick={() => void saveField({ title: "" })}>{t("Reset")}</button>
          )}
        </span>
        <input value={title} maxLength={300} placeholder={state.automatic.title || t("Automatic")} onChange={(e) => setTitle(e.target.value)} />
      </label>
      <label className="sched-field">
        <span className="lp-field-head">
          {t("Description")}
          {custom.description && (
            <button type="button" className="lp-link" disabled={busy} onClick={() => void saveField({ description: "" })}>{t("Reset")}</button>
          )}
        </span>
        <textarea className="lp-textarea" rows={2} value={description} maxLength={1000} placeholder={state.automatic.description || t("Automatic")} onChange={(e) => setDescription(e.target.value)} />
      </label>
      <div className="lp-row">
        <span className="lp-hint">
          {state.generated && !custom.image
            ? t("Leave a field empty to use the automatic value. Your title and description are also drawn on the generated card.")
            : t("Leave a field empty to use the automatic value.")}
        </span>
        <button type="button" className="btn btn-primary btn-sm" disabled={busy || !dirty} onClick={() => void save()}>
          {busy ? <span className="spinner" /> : t("Save preview")}
        </button>
      </div>
    </div>
  );
}
