import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import type { InboxItem, InboxSeverity, Me } from "../api/types";
import { InboxLine, inboxChanged, openInboxItem } from "../components/InboxBell";
import { SignInPrompt } from "../components/SignInPrompt";
import { BONUS_ICON } from "../lib/bonus";
import { alertTypeName, itemTarget, offersInvite } from "../lib/inbox";
import { t } from "../lib/i18n";
import { session } from "../lib/session";
import { rewardableFields } from "../lib/usage";
import { useBonusContext } from "../lib/useUsage";
import { useSession } from "../lib/useSession";

const msg = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

// /inbox (docs/INBOX.md): system alerts (problems, approaching limits, billing) and announcements, newest
// first. Each item links to the screen where it can be fixed; a user can mute an alert type for themselves.
export default function Inbox() {
  const { isLoggedIn, orgId } = useSession();
  const navigate = useNavigate();
  const bonus = useBonusContext();
  const rewardable = useMemo(() => rewardableFields(bonus.terms), [bonus.terms]);
  const [unreadOnly, setUnreadOnly] = useState(false);
  const [severity, setSeverity] = useState<InboxSeverity | "">("");
  const [items, setItems] = useState<InboxItem[] | null>(null);
  const [next, setNext] = useState<string | undefined>();
  const [mutes, setMutes] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [note, setNote] = useState<string | null>(null);
  const [me, setMe] = useState<Me | null>(null);

  const load = useCallback(async (before?: string) => {
    setError(null);
    try {
      const p = await api.inbox({ unread: unreadOnly, severity, before, limit: 50 });
      setItems((cur) => (before && cur ? [...cur, ...p.items] : p.items));
      setNext(p.nextBefore);
    } catch (e) {
      setError(msg(e, t("Couldn't load the inbox.")));
    }
  }, [unreadOnly, severity]);

  useEffect(() => {
    if (!isLoggedIn) return;
    void load();
  }, [isLoggedIn, orgId, load]);

  useEffect(() => {
    if (!isLoggedIn) return;
    api.inboxMutes().then(setMutes, () => {});
    api.me().then(setMe, () => setMe(null));
  }, [isLoggedIn]);

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Inbox")}</h1></div>
        <SignInPrompt note={t("Problems, approaching limits and billing notices for your organization.")} />
      </>
    );
  }

  async function markAll() {
    await api.markInboxAllRead().catch(() => {});
    inboxChanged();
    void load();
  }

  async function markRead(it: InboxItem) {
    await api.markInboxRead(it.id).catch(() => {});
    inboxChanged();
    setItems((l) => l?.map((x) => (x.id === it.id ? { ...x, read: true } : x)) ?? null);
  }

  async function setMute(key: string, on: boolean) {
    try {
      if (on) await api.muteInbox(key);
      else await api.unmuteInbox(key);
      setMutes((m) => (on ? [...m.filter((k) => k !== key), key].sort() : m.filter((k) => k !== key)));
      setNote(on ? t("Muted “{type}” for you. Unmute it below at any time.", { type: alertTypeName(key) }) : null);
      inboxChanged();
      void load();
    } catch (e) {
      setError(msg(e, t("Couldn't change the mute.")));
    }
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Inbox")}</h1>
          <div className="sub">
            {t("Problems, approaching limits and billing notices, checked right after your changes and every 15 minutes. Each one links to where you can fix it; a fixed problem is marked resolved by itself.")}{" "}
            <Link to="/settings/notifications">{t("Also send them to Slack or Teams")}</Link>
          </div>
        </div>
      </div>

      <div className="inbox-toolbar">
        <div className="seg" role="group" aria-label={t("Show")}>
          <button type="button" aria-pressed={!unreadOnly} onClick={() => setUnreadOnly(false)}>{t("All")}</button>
          <button type="button" aria-pressed={unreadOnly} onClick={() => setUnreadOnly(true)}>{t("Unread")}</button>
        </div>
        <select className="filter-select" aria-label={t("Severity")} value={severity} onChange={(e) => setSeverity(e.target.value as InboxSeverity | "")}>
          <option value="">{t("Any severity")}</option>
          <option value="problem">🛑 {t("Problems")}</option>
          <option value="warning">⚠️ {t("Warnings")}</option>
          <option value="info">ℹ️ {t("Info")}</option>
        </select>
        <span className="inbox-spacer" />
        <button className="btn btn-ghost btn-sm" onClick={markAll} disabled={!items?.some((i) => !i.read)}>{t("Mark all read")}</button>
      </div>

      {error && <div className="err">{error}</div>}
      {note && <div className="inbox-note" role="status">{note}</div>}

      <div className="card">
        {items === null ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : items.length === 0 ? (
          <div className="empty">{unreadOnly ? t("No unread items.") : t("Nothing here: no problems or limits to report.")}</div>
        ) : (
          <ul className="inbox-list">
            {items.map((it) => {
              const target = itemTarget(it, session.orgId);
              const invite = bonus.isAdmin && offersInvite(it, rewardable);
              return (
                <li key={it.id} className="inbox-row">
                  <InboxLine item={it} />
                  <span className="inbox-actions">
                    {target && (
                      <button className="btn btn-primary btn-sm" onClick={() => void openInboxItem(it, navigate)}>
                        {it.source.startsWith("usage.") ? t("Upgrade") : it.source === "announcement" || it.source.startsWith("request.") ? t("Open") : t("Fix")}
                      </button>
                    )}
                    {invite && (
                      <Link className="btn btn-ghost btn-sm" to="/referrals" onClick={() => void markRead(it)}>
                        <span aria-hidden="true">{BONUS_ICON}</span> {t("Get more free — invite a friend")}
                      </Link>
                    )}
                    {!it.read && (
                      <button className="btn btn-ghost btn-sm" onClick={() => void markRead(it)}>{t("Mark read")}</button>
                    )}
                    <button className="btn btn-ghost btn-sm" title={t("Hide this type of notice for you")} onClick={() => void setMute(it.source, true)}>
                      {t("Mute this type")}
                    </button>
                  </span>
                </li>
              );
            })}
          </ul>
        )}
        {next && (
          <div className="inbox-more">
            <button className="btn btn-ghost btn-sm" onClick={() => void load(next)}>{t("Show older")}</button>
          </div>
        )}
      </div>

      {mutes.length > 0 && (
        <div className="card pad inbox-mutes">
          <strong>{t("Muted for you")}</strong>
          <ul>
            {mutes.map((k) => (
              <li key={k}>
                {alertTypeName(k)} <button className="btn btn-ghost btn-sm" onClick={() => void setMute(k, false)}>{t("Unmute")}</button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {me?.superadmin && <AnnouncementForm onPosted={() => { inboxChanged(); void load(); }} />}
    </>
  );
}

// A superadmin's announcement to every user (an info or warning item in everyone's inbox).
function AnnouncementForm({ onPosted }: { onPosted: () => void }) {
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [link, setLink] = useState("");
  const [severity, setSeverity] = useState<"info" | "warning">("info");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<string | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setResult(null);
    try {
      await api.postAnnouncement({ title: title.trim(), body: body.trim(), link: link.trim(), severity });
      setTitle("");
      setBody("");
      setLink("");
      setResult(t("Posted to every user's inbox."));
      onPosted();
    } catch (err) {
      setResult(msg(err, t("Couldn't post the announcement.")));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="card pad inbox-announce" onSubmit={submit}>
      <strong>{t("Announcement to all users")}</strong>
      <label>
        {t("Title")}
        <input type="text" required maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} />
      </label>
      <label>
        {t("Text (optional)")}
        <textarea maxLength={1000} rows={2} value={body} onChange={(e) => setBody(e.target.value)} />
      </label>
      <label>
        {t("Link (optional): an app path such as /plan, or an https address")}
        <input type="text" dir="ltr" value={link} onChange={(e) => setLink(e.target.value)} placeholder="/plan" />
      </label>
      <label>
        {t("Severity")}
        <select className="filter-select" value={severity} onChange={(e) => setSeverity(e.target.value as "info" | "warning")}>
          <option value="info">ℹ️ {t("Info")}</option>
          <option value="warning">⚠️ {t("Warning")}</option>
        </select>
      </label>
      <div>
        <button className="btn btn-primary btn-sm" type="submit" disabled={busy || !title.trim()}>{t("Post to everyone")}</button>
        {result && <span className="muted" role="status"> {result}</span>}
      </div>
    </form>
  );
}
