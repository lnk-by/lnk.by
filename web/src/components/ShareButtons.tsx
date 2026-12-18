import { useState } from "react";
import type { ShareContent } from "../lib/share";
import { t } from "../lib/i18n";
import { canWebShare, gmailShare, mailtoShare, outlookShare, telegramShare, webShare, whatsappShare, xShare } from "../lib/share";

// A row of brand-coloured icon buttons for sharing a link (gmail, outlook, email, whatsapp, telegram,
// X, native share) plus copy. Used both for short-URL sharing and workspace invites, so they look and
// behave the same everywhere. Icons are inline SVG (no external assets) tinted via currentColor.
const Mail = (
  <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <rect x="3" y="5" width="18" height="14" rx="2" /><path d="m3.5 7 8.5 6 8.5-6" />
  </svg>
);
const Link = (
  <svg viewBox="0 0 24 24" width="17" height="17" fill="currentColor" aria-hidden="true">
    <path d="M3.9 12a4.1 4.1 0 0 1 4.1-4.1h3V6H8a6 6 0 0 0 0 12h3v-1.9H8A4.1 4.1 0 0 1 3.9 12zm9.1-6v1.9h3a4.1 4.1 0 0 1 0 8.2h-3V18h3a6 6 0 0 0 0-12h-3zM8 11h8v2H8z" />
  </svg>
);
const Chat = (
  <svg viewBox="0 0 24 24" width="17" height="17" fill="currentColor" aria-hidden="true">
    <path d="M12 2a10 10 0 0 0-8.6 15.1L2 22l5-1.3A10 10 0 1 0 12 2zm0 2a8 8 0 1 1-4.2 14.8l-.3-.2-2.6.7.7-2.5-.2-.3A8 8 0 0 1 12 4z" />
  </svg>
);
const Plane = (
  <svg viewBox="0 0 24 24" width="17" height="17" fill="currentColor" aria-hidden="true">
    <path d="M21.5 3.5 2.5 11l5.5 2 2 6 3-4 5 3.5 3.5-15zM9 14.8 18 7l-7 8.3V18l-2-3.2z" />
  </svg>
);
const XMark = (
  <svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor" aria-hidden="true">
    <path d="M18.2 2H21l-6.4 7.3L22 22h-5.9l-4.6-6-5.3 6H3.4l6.9-7.9L2.3 2h6l4.1 5.5L18.2 2zm-2 18h1.6L7.9 3.7H6.2L16.2 20z" />
  </svg>
);
const ShareArrow = (
  <svg viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <circle cx="18" cy="5" r="3" /><circle cx="6" cy="12" r="3" /><circle cx="18" cy="19" r="3" /><path d="m8.6 13.5 6.8 4M15.4 6.5l-6.8 4" />
  </svg>
);
// Server-send: an envelope being dispatched (distinct from the outline mail-client icons).
const SendServer = (
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" aria-hidden="true">
    <path d="M2 4h20v2.2l-10 6-10-6V4zm0 4.5 10 6 10-6V20H2V8.5z" />
  </svg>
);

// social=false hides public-broadcast channels (X) — right for a private workspace invite.
// serverSend, when passed, adds a "send via the server" button (shown only when the server can email);
// it's the one channel that delivers without the admin's own mail client.
export function ShareButtons({ content, social = true, serverSend }: { content: ShareContent; social?: boolean; serverSend?: () => Promise<void> }) {
  const [copied, setCopied] = useState(false);
  const [sendState, setSendState] = useState<"idle" | "sending" | "sent" | "error">("idle");
  const open = (href: string) => window.open(href, "_blank", "noopener,noreferrer");
  const doServerSend = async () => {
    setSendState("sending");
    try {
      await serverSend!();
      setSendState("sent");
      setTimeout(() => setSendState("idle"), 2500);
    } catch {
      setSendState("error");
      setTimeout(() => setSendState("idle"), 2500);
    }
  };
  const copy = async () => {
    try {
      await navigator.clipboard?.writeText(content.url);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      /* clipboard may be blocked */
    }
  };

  return (
    <div className="share-row">
      {serverSend && (
        <button
          type="button"
          className="share-btn server"
          title={sendState === "error" ? t("Couldn't send — try again") : t("Send email from the server")}
          aria-label={t("Send email from the server")}
          disabled={sendState === "sending"}
          onClick={() => void doServerSend()}
        >
          {sendState === "sending" ? <span className="spinner" /> : sendState === "sent" ? <span className="share-check">✓</span> : sendState === "error" ? "!" : SendServer}
        </button>
      )}
      <button type="button" className="share-btn copy" title={t("Copy link")} aria-label={t("Copy link")} onClick={() => void copy()}>
        {copied ? <span className="share-check">✓</span> : Link}
      </button>
      <button type="button" className="share-btn gmail" title="Gmail" aria-label={t("Share via Gmail")} onClick={() => open(gmailShare(content))}>{Mail}</button>
      <button type="button" className="share-btn outlook" title="Outlook" aria-label={t("Share via Outlook")} onClick={() => open(outlookShare(content))}>{Mail}</button>
      <a className="share-btn email" title={t("Email app")} aria-label={t("Share via email")} href={mailtoShare(content)}>{Mail}</a>
      <button type="button" className="share-btn whatsapp" title="WhatsApp" aria-label={t("Share via WhatsApp")} onClick={() => open(whatsappShare(content))}>{Chat}</button>
      <button type="button" className="share-btn telegram" title="Telegram" aria-label={t("Share via Telegram")} onClick={() => open(telegramShare(content))}>{Plane}</button>
      {social && (
        <button type="button" className="share-btn x" title="X" aria-label={t("Share on X")} onClick={() => open(xShare(content))}>{XMark}</button>
      )}
      {canWebShare() && (
        <button type="button" className="share-btn more" title={t("More…")} aria-label={t("More share options")} onClick={() => void webShare(content)}>{ShareArrow}</button>
      )}
    </div>
  );
}
