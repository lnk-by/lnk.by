// The service worker: context menus, keyboard commands, the sign-in handoff and the page scripts
// (link picker, result toast). It never posts anywhere by itself: sharing opens a network's own dialog.
import { msg, settings, save, shorten } from "./lib.js";

const MENU = { link: "shorten-link", page: "shorten-page", insert: "insert-last" };

function createMenus() {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({ id: MENU.link, title: msg("menuShortenLink"), contexts: ["link"] });
    chrome.contextMenus.create({ id: MENU.page, title: msg("menuShortenPage"), contexts: ["page", "selection", "image"] });
    chrome.contextMenus.create({ id: MENU.insert, title: msg("menuInsertLast"), contexts: ["editable"], enabled: false });
    void syncInsertMenu();
  });
}

// "Insert …" names the last short link, so it is clear what lands in the text box.
async function syncInsertMenu() {
  const { last } = await chrome.storage.local.get("last");
  chrome.contextMenus.update(MENU.insert, last?.shortUrl ? { title: msg("menuInsertLastWith", [last.shortUrl]), enabled: true } : { title: msg("menuInsertLast"), enabled: false }, () => void chrome.runtime.lastError);
}

chrome.runtime.onInstalled.addListener((details) => {
  createMenus();
  if (details.reason === "install") chrome.runtime.openOptionsPage();
});
chrome.runtime.onStartup.addListener(createMenus);
chrome.storage.onChanged.addListener((changes) => {
  if (changes.last) void syncInsertMenu();
});

chrome.contextMenus.onClicked.addListener((info, tab) => {
  if (!tab?.id) return;
  if (info.menuItemId === MENU.link) void shortenAndShow(tab.id, info.linkUrl);
  else if (info.menuItemId === MENU.page) void shortenAndShow(tab.id, info.pageUrl || tab.url);
  else if (info.menuItemId === MENU.insert) void insertLast(tab.id, info.frameId);
});

chrome.commands.onCommand.addListener(async (command, tab) => {
  if (command !== "pick-link") return;
  const t = tab ?? (await chrome.tabs.query({ active: true, currentWindow: true }))[0];
  if (t?.id) await startPicker(t.id);
});

chrome.runtime.onMessage.addListener((m, sender, reply) => {
  switch (m?.type) {
    case "picked":
      if (sender.tab?.id) void shortenAndShow(sender.tab.id, m.url);
      return false;
    case "pick":
      startPicker(m.tabId).then(reply, (e) => reply({ error: String(e?.message || e) }));
      return true;
    case "connect":
      connect().then(reply, (e) => reply({ error: String(e?.message || e) }));
      return true;
    case "open-options":
      chrome.runtime.openOptionsPage();
      return false;
  }
  return false;
});

// ---- page scripts ----------------------------------------------------------------------------------

async function toast(tabId, state) {
  try {
    await chrome.scripting.executeScript({ target: { tabId }, files: ["content/toast.js"] });
    await chrome.scripting.executeScript({ target: { tabId }, func: (s) => window.__lnkbyToast?.(s), args: [state] });
    return true;
  } catch {
    // chrome:// pages, the Web Store and the like take no scripts: say it on the toolbar icon instead.
    await chrome.action.setBadgeBackgroundColor({ color: state.state === "error" ? "#c62828" : "#1d4ed8" });
    await chrome.action.setBadgeText({ tabId, text: state.state === "error" ? "!" : state.state === "done" ? "✓" : "" });
    return false;
  }
}

async function shortenAndShow(tabId, url) {
  await toast(tabId, { state: "busy" });
  try {
    const r = await shorten(url);
    await save({ last: r });
    await toast(tabId, { state: "done", ...r });
  } catch (e) {
    await toast(tabId, { state: "error", message: e.message, reconnect: e.status === 401 });
  }
}

async function startPicker(tabId) {
  await chrome.scripting.executeScript({ target: { tabId }, files: ["content/picker.js"] });
  return { ok: true };
}

// Types the last short link into the focused text box, as if typed: rich editors (a social network's
// composer) see an ordinary input event. The user still presses their own Post button.
async function insertLast(tabId, frameId) {
  const { last } = await chrome.storage.local.get("last");
  if (!last?.shortUrl) return;
  await chrome.scripting.executeScript({
    target: { tabId, frameIds: [frameId ?? 0] },
    args: [last.shortUrl],
    func: (text) => {
      const el = document.activeElement;
      if (!el) return;
      if (document.execCommand("insertText", false, text)) return;
      if ("value" in el) {
        const { selectionStart: a = el.value.length, selectionEnd: b = el.value.length } = el;
        el.value = el.value.slice(0, a) + text + el.value.slice(b);
        el.dispatchEvent(new Event("input", { bubbles: true }));
      }
    },
  });
}

// ---- sign-in --------------------------------------------------------------------------------------
// Opens <app>/extension/connect#n=<one-time code>. Once the user is signed in there, the page puts a
// token in an element tagged with that code; we read it from that tab (we have access to that site
// only) and close the tab. A page we didn't open can't know the code.

let connecting = null;

function nonce() {
  const b = crypto.getRandomValues(new Uint8Array(24));
  return btoa(String.fromCharCode(...b)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

// The tab's origin, compared exactly with the app's (a prefix would also match app.lnk.by.example.com).
function originOf(url) {
  try {
    return new URL(url).origin;
  } catch {
    return "";
  }
}

function connect() {
  connecting ??= doConnect().finally(() => (connecting = null));
  return connecting;
}

async function doConnect() {
  const { appUrl } = await settings();
  if (!appUrl) throw new Error(msg("statusNoApp"));
  const n = nonce();
  const tab = await chrome.tabs.create({ url: `${appUrl}/extension/connect#n=${n}` });
  const deadline = Date.now() + 15 * 60 * 1000; // time to sign in, or to sign up
  while (Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 1000));
    let t;
    try {
      t = await chrome.tabs.get(tab.id);
    } catch {
      throw new Error(msg("connectCancelled"));
    }
    if (originOf(t.url) !== appUrl) continue; // e.g. on a social sign-in page
    let raw = null;
    try {
      const [res] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        args: [n],
        func: (code) => {
          const el = document.getElementById("lnkby-extension-handoff");
          return el && el.dataset.nonce === code ? el.textContent : null;
        },
      });
      raw = res?.result ?? null;
    } catch {
      continue; // still loading
    }
    if (!raw) continue;
    const h = JSON.parse(raw);
    if (typeof h.token !== "string" || !/^https?:\/\//.test(h.apiBase || "")) throw new Error(msg("connectBad"));
    await save({
      token: h.token,
      email: h.email || "",
      expiresAt: h.expiresAt || 0,
      apiBase: h.apiBase.replace(/\/$/, ""),
      orgId: h.orgId || "", // the organization selected in the web app; the popup can switch
      shortBase: "",
    });
    await chrome.action.setBadgeText({ text: "" });
    await chrome.tabs.remove(tab.id).catch(() => {});
    return { ok: true, email: h.email };
  }
  throw new Error(msg("connectTimeout"));
}
