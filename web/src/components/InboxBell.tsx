import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, type NavigateFunction } from "react-router-dom";
import { api } from "../api/client";
import type { InboxItem } from "../api/types";
import { badgeText, itemTarget, itemText, POLL_MS, severityIcon, severityLabel } from "../lib/inbox";
import { fmtRelative, t } from "../lib/i18n";
import { session } from "../lib/session";

/** Fired after the inbox changes here (read, mute), so the bell refreshes at once. */
export const INBOX_CHANGED = "lnkby:inbox-changed";
export const inboxChanged = () => window.dispatchEvent(new Event(INBOX_CHANGED));

/** Opens an item: marks it read, then goes to its fix (switching to its organization when needed). */
export async function openInboxItem(item: InboxItem, navigate: NavigateFunction): Promise<void> {
  if (!item.read) {
    await api.markInboxRead(item.id).catch(() => {});
    inboxChanged();
  }
  const target = itemTarget(item, session.orgId);
  if (!target) return;
  if (target.path.startsWith("https://")) {
    window.open(target.path, "_blank", "noopener,noreferrer");
  } else if (target.switchOrg) {
    session.setActiveOrg(target.switchOrg);
    window.location.assign(target.path); // re-scope every view to that organization
  } else {
    navigate(target.path);
  }
}

/** One item as a line: severity icon (with its name for screen readers), title, body, time, state. */
export function InboxLine({ item, compact }: { item: InboxItem; compact?: boolean }) {
  const { title, body } = itemText(item);
  return (
    <span className={"inbox-line" + (item.read || item.resolved ? "" : " unread")}>
      <span className={"inbox-sev sev-" + item.severity} role="img" aria-label={severityLabel(item.severity)} title={severityLabel(item.severity)}>
        {severityIcon(item.severity)}
      </span>
      <span className="inbox-text">
        <strong className="inbox-title">{title}</strong>
        {body && <span className={"inbox-body" + (compact ? " clamp" : "")}>{body}</span>}
        <span className="inbox-meta">
          <time dateTime={item.createdAt} title={new Date(item.createdAt).toLocaleString()}>{fmtRelative(item.createdAt)}</time>
          {item.resolved && <span className="pill pill-approved">{t("Resolved")}</span>}
          {!item.read && !item.resolved && <span className="sr-only">{t("Unread")}</span>}
        </span>
      </span>
    </span>
  );
}

// The 🔔 in the top bar: the unread count (asked every minute while the tab is visible; no websockets) and a
// dropdown with the latest items, "Mark all read" and a link to /inbox.
export function InboxBell() {
  const navigate = useNavigate();
  const [count, setCount] = useState(0);
  const [open, setOpen] = useState(false);
  const [items, setItems] = useState<InboxItem[] | null>(null);
  const [failed, setFailed] = useState(false);
  const ref = useRef<HTMLDivElement>(null);

  const refresh = useCallback(() => {
    if (document.visibilityState !== "visible") return;
    api.inboxUnreadCount().then(setCount, () => {});
  }, []);

  useEffect(() => {
    refresh();
    const timer = window.setInterval(refresh, POLL_MS);
    document.addEventListener("visibilitychange", refresh);
    window.addEventListener(INBOX_CHANGED, refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener(INBOX_CHANGED, refresh);
    };
  }, [refresh]);

  useEffect(() => {
    if (!open) return;
    setFailed(false);
    api.inbox({ limit: 8 }).then((p) => setItems(p.items), () => setFailed(true));
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onEsc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", onDoc);
    document.addEventListener("keydown", onEsc);
    return () => {
      document.removeEventListener("mousedown", onDoc);
      document.removeEventListener("keydown", onEsc);
    };
  }, [open]);

  async function markAll() {
    await api.markInboxAllRead().catch(() => {});
    setItems((list) => list?.map((i) => ({ ...i, read: true })) ?? null);
    setCount(0);
    inboxChanged();
  }

  const badge = badgeText(count);
  const label = count ? t("Inbox: {n} unread", { n: count }) : t("Inbox");
  return (
    <div className="usermenu inbox-bell" ref={ref}>
      <button className="iconbtn bell-btn" onClick={() => setOpen((o) => !o)} aria-haspopup="true" aria-expanded={open} title={label} aria-label={label}>
        <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" style={{ display: "block" }}>
          <path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9M13.73 21a2 2 0 0 1-3.46 0" />
        </svg>
        {badge && <span className="bell-badge" aria-hidden="true">{badge}</span>}
      </button>
      {open && (
        <div className="usermenu-pop inbox-pop">
          <div className="inbox-pop-head">
            <strong>{t("Inbox")}</strong>
            <button className="btn btn-ghost btn-sm" onClick={markAll} disabled={!items?.some((i) => !i.read)}>{t("Mark all read")}</button>
          </div>
          {failed ? (
            <div className="muted inbox-empty">{t("Couldn't load the inbox.")}</div>
          ) : items === null ? (
            <div className="muted inbox-empty">{t("Loading…")}</div>
          ) : items.length === 0 ? (
            <div className="muted inbox-empty">{t("Nothing here: no problems or limits to report.")}</div>
          ) : (
            <ul className="inbox-list compact">
              {items.map((it) => (
                <li key={it.id}>
                  <button className="inbox-item" onClick={() => { setOpen(false); void openInboxItem(it, navigate); }}>
                    <InboxLine item={it} compact />
                  </button>
                </li>
              ))}
            </ul>
          )}
          <div className="usermenu-sep" />
          <button className="usermenu-item" onClick={() => { setOpen(false); navigate("/inbox"); }}>{t("See all")}</button>
        </div>
      )}
    </div>
  );
}
