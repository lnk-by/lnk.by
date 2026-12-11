// Client-side invite delivery — no server email needed. Web Share (native sheet: WhatsApp,
// Telegram, Mail, …) when available, with mailto + copy-link as universal fallbacks.

export function inviteUrl(token: string): string {
  return `${window.location.origin}/invite/${token}`;
}

export function inviteMessage(orgName: string, url: string): string {
  return `You're invited to join ${orgName} on lnk.by.\nAccept here: ${url}`;
}

export function mailtoInvite(email: string, orgName: string, url: string): string {
  const subject = encodeURIComponent(`Join ${orgName} on lnk.by`);
  const body = encodeURIComponent(inviteMessage(orgName, url));
  return `mailto:${encodeURIComponent(email)}?subject=${subject}&body=${body}`;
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
