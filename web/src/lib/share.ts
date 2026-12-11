// Client-side invite delivery — no server email needed. Web Share (native sheet: WhatsApp,
// Telegram, Mail, …) when available, with mailto + copy-link as universal fallbacks.

export function inviteUrl(token: string): string {
  return `${window.location.origin}/invite/${token}`;
}

export function inviteMessage(orgName: string, url: string): string {
  return (
    `Hi,\n\n` +
    `I'd like to add you to the "${orgName}" workspace on lnk.by, a link-management tool we use.\n\n` +
    `Open this link to accept the invitation:\n${url}\n\n` +
    `If you weren't expecting this, you can safely ignore this email.`
  );
}

// True on touch devices — a heuristic to decide whether to offer the SMS deep link.
export function isTouchDevice(): boolean {
  return typeof window !== "undefined" && window.matchMedia?.("(pointer: coarse)").matches === true;
}

function subjectOf(orgName: string): string {
  return `Join ${orgName} on lnk.by`;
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

export function canWebShare(): boolean {
  return typeof navigator !== "undefined" && typeof navigator.share === "function";
}

// Opens the OS share sheet. Returns false if unsupported or the user cancelled.
export async function webShareInvite(orgName: string, url: string): Promise<boolean> {
  if (!canWebShare()) return false;
  try {
    await navigator.share({ title: `Join ${orgName}`, text: inviteMessage(orgName, url), url });
    return true;
  } catch {
    return false; // cancelled or failed — caller still has copy/email
  }
}
