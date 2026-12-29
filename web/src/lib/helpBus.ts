// Opens the help panel or the assistant from anywhere (a tip, a button deep in a screen) without passing
// callbacks around: AppShell listens for these window events.
export const OPEN_HELP = "lnkby:open-help";
export const OPEN_ASSISTANT = "lnkby:open-assistant";

export const openHelp = () => window.dispatchEvent(new Event(OPEN_HELP));
export const openAssistant = () => window.dispatchEvent(new Event(OPEN_ASSISTANT));

/**
 * Where "Contact support" goes. Today a mail draft; when Requests with threads land (docs/HELP_ASSISTANT.md,
 * "Handover"), this is the one place to point at the new-request form instead.
 */
export const SUPPORT_MAILTO = "mailto:support@lnk.by";
export function supportHref(subject: string): string {
  return `${SUPPORT_MAILTO}?subject=${encodeURIComponent(subject)}`;
}
