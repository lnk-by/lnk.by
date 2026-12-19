import { t } from "./i18n";

// Client-side invite delivery — no server email needed. Web Share (native sheet: WhatsApp,
// Telegram, Mail, …) when available, with mailto + copy-link as universal fallbacks.

export function inviteUrl(token: string): string {
  return `${window.location.origin}/invite/${token}`;
}

export function inviteMessage(orgName: string, url: string): string {
  // the message is written in the inviter's UI language
  return (
    t("Hi,") + "\n\n" +
    t("I'd like to add you to the “{org}” workspace on lnk.by, a link-management tool we use.", { org: orgName }) + "\n\n" +
    t("Open this link to accept the invitation:") + "\n" + url + "\n\n" +
    t("If you weren't expecting this, you can safely ignore this email.")
  );
}

// True on touch devices — a heuristic to decide whether to offer the SMS deep link.
export function isTouchDevice(): boolean {
  return typeof window !== "undefined" && window.matchMedia?.("(pointer: coarse)").matches === true;
}

function subjectOf(orgName: string): string {
  return t("Join {org} on lnk.by", { org: orgName });
}

// mailto: → the OS default mail client (does nothing if none is configured).
export function mailtoInvite(email: string, orgName: string, url: string): string {
  const subject = encodeURIComponent(subjectOf(orgName));
  const body = encodeURIComponent(inviteMessage(orgName, url));
  return `mailto:${email}?subject=${subject}&body=${body}`;
}

// Gmail web composer — opens in a browser tab, no mail-client config needed.
export function gmailCompose(email: string, orgName: string, url: string): string {
  const su = encodeURIComponent(subjectOf(orgName));
  const body = encodeURIComponent(inviteMessage(orgName, url));
  return `https://mail.google.com/mail/?view=cm&fs=1&to=${encodeURIComponent(email)}&su=${su}&body=${body}`;
}

// Outlook web composer.
export function outlookCompose(email: string, orgName: string, url: string): string {
  const subject = encodeURIComponent(subjectOf(orgName));
  const body = encodeURIComponent(inviteMessage(orgName, url));
  return `https://outlook.office.com/mail/deeplink/compose?to=${encodeURIComponent(email)}&subject=${subject}&body=${body}`;
}

// SMS app with the message prefilled (recipient chosen by the user). "?&body" is the form
// that works across iOS and Android.
export function smsInvite(orgName: string, url: string): string {
  return `sms:?&body=${encodeURIComponent(inviteMessage(orgName, url))}`;
}

// WhatsApp (app or web) with the text prefilled; the user picks the contact.
export function whatsappInvite(orgName: string, url: string): string {
  return `https://wa.me/?text=${encodeURIComponent(inviteMessage(orgName, url))}`;
}

// ---- Generic sharing (any URL, not just invites) — powers the icon-button share row ----

export interface ShareContent {
  url: string; // the link being shared
  subject: string; // used as email subject / post text
  body: string; // email/message body (usually includes the url)
  email?: string; // optional prefilled recipient (invites); omitted for a plain link share
}

const enc = encodeURIComponent;

export function mailtoShare(c: ShareContent): string {
  return `mailto:${c.email ?? ""}?subject=${enc(c.subject)}&body=${enc(c.body)}`;
}
export function gmailShare(c: ShareContent): string {
  return `https://mail.google.com/mail/?view=cm&fs=1${c.email ? `&to=${enc(c.email)}` : ""}&su=${enc(c.subject)}&body=${enc(c.body)}`;
}
export function outlookShare(c: ShareContent): string {
  return `https://outlook.office.com/mail/deeplink/compose?${c.email ? `to=${enc(c.email)}&` : ""}subject=${enc(c.subject)}&body=${enc(c.body)}`;
}
export function whatsappShare(c: ShareContent): string {
  // api.whatsapp.com/send carries the prefilled text to WhatsApp Web reliably; wa.me/?text= (no phone)
  // often drops it on the web client. Include the URL in the text so a bare-link share still has it.
  const text = c.body.includes(c.url) ? c.body : `${c.body} ${c.url}`;
  return `https://api.whatsapp.com/send?text=${enc(text)}`;
}
export function telegramShare(c: ShareContent): string {
  return `https://t.me/share/url?url=${enc(c.url)}&text=${enc(c.subject)}`;
}
export function xShare(c: ShareContent): string {
  return `https://twitter.com/intent/tweet?url=${enc(c.url)}&text=${enc(c.subject)}`;
}
export async function webShare(c: ShareContent): Promise<boolean> {
  if (!canWebShare()) return false;
  try {
    await navigator.share({ title: c.subject, text: c.body, url: c.url });
    return true;
  } catch {
    return false;
  }
}

export function canWebShare(): boolean {
  return typeof navigator !== "undefined" && typeof navigator.share === "function";
}

// Opens the OS share sheet. Returns false if unsupported or the user cancelled.
export async function webShareInvite(orgName: string, url: string): Promise<boolean> {
  if (!canWebShare()) return false;
  try {
    await navigator.share({ title: t("Join {org}", { org: orgName }), text: inviteMessage(orgName, url), url });
    return true;
  } catch {
    return false; // cancelled or failed — caller still has copy/email
  }
}
