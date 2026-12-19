// Shared by the service worker, the popup and the options page: settings, the lnk.by API and share links.
// The server is configurable (Options): the web app's URL. Signing in goes through the web app's
// /extension/connect page, which hands over the API base and a 30-day token.

// The direction of the language the messages are shown in (from the catalog itself, so it always
// matches the text; Chrome's @@bidi_dir follows the browser's UI language instead).
export const textDir = () => (chrome.i18n.getMessage("textDir") === "rtl" ? "rtl" : "ltr");

// In right-to-left text each inserted value (a host, an e-mail, a link) is isolated, so it keeps its own
// order and doesn't reorder the sentence around it.
export const msg = (key, subs) => {
  if (subs && textDir() === "rtl") subs = [].concat(subs).map((v) => `\u2068${v}\u2069`);
  return chrome.i18n.getMessage(key, subs) || key;
};

// stored: { appUrl, apiBase, token, email, expiresAt, orgId, shortBase }
export async function settings() {
  return chrome.storage.local.get(["appUrl", "apiBase", "token", "email", "expiresAt", "orgId", "shortBase"]);
}
export async function save(patch) {
  await chrome.storage.local.set(patch);
}
export async function disconnect() {
  await chrome.storage.local.remove(["token", "email", "expiresAt", "apiBase", "shortBase"]);
}

export function originPattern(url) {
  const u = new URL(url);
  return `${u.protocol}//${u.host}/*`;
}
export function normalizeAppUrl(input) {
  let s = (input || "").trim();
  if (!s) return "";
  if (!/^https?:\/\//i.test(s)) s = "https://" + s;
  const u = new URL(s); // throws on garbage
  return `${u.protocol}//${u.host}`;
}

export function connected(s) {
  return !!(s.token && s.apiBase && (!s.expiresAt || s.expiresAt > Date.now()));
}

export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

async function call(s, path, opts = {}) {
  const headers = { Accept: "application/json" };
  if (s.token) headers.Authorization = `Bearer ${s.token}`;
  if (s.orgId && opts.org !== false) headers["X-Org-Id"] = s.orgId;
  if (opts.body) headers["Content-Type"] = "application/json";
  const res = await fetch(s.apiBase + path, { method: opts.method || "GET", headers, body: opts.body ? JSON.stringify(opts.body) : undefined });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) {
    await disconnect();
    throw new ApiError(401, msg("errExpired"));
  }
  if (!res.ok) throw new ApiError(res.status, data.error || msg("errFailed", [String(res.status)]));
  return data;
}

async function shortBase(s) {
  if (s.shortBase) return s.shortBase;
  const c = await call(s, "/config", { org: false });
  const base = (c.shortUrlBase || s.appUrl).replace(/\/$/, "");
  await save({ shortBase: base });
  return base;
}

// Shorten a URL in the selected organization; returns { key, shortUrl, target }.
export async function shorten(target) {
  const s = await settings();
  if (!connected(s)) throw new ApiError(401, msg("errNotConnected"));
  if (!/^https?:\/\//i.test(target)) throw new ApiError(400, msg("errNotWeb"));
  const link = await call(s, "/shorturls", { method: "POST", body: { target } });
  return { key: link.key, target, shortUrl: `${await shortBase(s)}/${link.key}` };
}

export async function organizations() {
  const s = await settings();
  return call(s, "/organizations", { org: false });
}

// Share dialogs of the networks (the extension never posts by itself; the user confirms on the network).
export function shareTargets(url, text = "") {
  const u = encodeURIComponent(url);
  const ut = encodeURIComponent(text ? `${text} ${url}` : url);
  return [
    { id: "facebook", label: "Facebook", href: `https://www.facebook.com/sharer/sharer.php?u=${u}` },
    { id: "x", label: "X", href: `https://x.com/intent/post?url=${u}${text ? `&text=${encodeURIComponent(text)}` : ""}` },
    { id: "linkedin", label: "LinkedIn", href: `https://www.linkedin.com/sharing/share-offsite/?url=${u}` },
    { id: "whatsapp", label: "WhatsApp", href: `https://wa.me/?text=${ut}` },
    { id: "telegram", label: "Telegram", href: `https://t.me/share/url?url=${u}${text ? `&text=${encodeURIComponent(text)}` : ""}` },
    { id: "email", label: msg("shareEmail"), href: `mailto:?body=${ut}` },
  ];
}

// Fill a page's text from the message catalog: data-i18n (text), data-i18n-placeholder, data-i18n-title.
// Sets the page's language and direction (Hebrew reads right to left).
export function localize(root = document) {
  document.documentElement.lang = chrome.i18n.getUILanguage();
  document.documentElement.dir = textDir();
  for (const el of root.querySelectorAll("[data-i18n]")) el.textContent = msg(el.dataset.i18n);
  for (const el of root.querySelectorAll("[data-i18n-placeholder]")) el.placeholder = msg(el.dataset.i18nPlaceholder);
  for (const el of root.querySelectorAll("[data-i18n-title]")) el.title = msg(el.dataset.i18nTitle);
}

export function hostOf(url) {
  try {
    return new URL(url).host;
  } catch {
    return url || "";
  }
}

// Ask Chrome for access to the site at url (must run inside a click handler, before any other await).
export function requestAccess(url) {
  return chrome.permissions.request({ origins: [originPattern(url)] });
}
export function hasAccess(url) {
  return chrome.permissions.contains({ origins: [originPattern(url)] });
}
