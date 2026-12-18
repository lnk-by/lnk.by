import { msg, settings, save, disconnect, connected, normalizeAppUrl, shorten, organizations, shareTargets, localize, hostOf, requestAccess, hasAccess } from "./lib.js";

const $ = (id) => document.getElementById(id);
const show = (id) => ["setup", "connect", "main"].forEach((s) => ($(s).hidden = s !== id));
const fail = (id, text) => {
  $(id).textContent = text || "";
  $(id).hidden = !text;
};

localize();
$("optionsBtn").addEventListener("click", () => chrome.runtime.openOptionsPage());

async function activeTab() {
  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  return tab;
}

// Ask the service worker to run the sign-in; the popup closes when the sign-in tab opens.
async function startConnect(errId) {
  const r = await chrome.runtime.sendMessage({ type: "connect" });
  if (r?.error) fail(errId, r.error);
}

async function render() {
  const s = await settings();
  if (!s.appUrl) return renderSetup(s);
  if (!connected(s)) return renderConnect(s);
  return renderMain(s);
}

function renderSetup() {
  show("setup");
  $("appUrl").focus();
  const go = async () => {
    let url;
    try {
      url = normalizeAppUrl($("appUrl").value);
    } catch {
      url = "";
    }
    if (!url) return fail("setupErr", msg("badUrl"));
    // The permission prompt needs the click: ask before anything else awaits.
    const granted = await requestAccess(url);
    if (!granted) return fail("setupErr", msg("permissionDenied", [hostOf(url)]));
    await save({ appUrl: url });
    await startConnect("setupErr");
  };
  $("saveConnect").onclick = go;
  $("appUrl").onkeydown = (e) => e.key === "Enter" && go();
}

function renderConnect(s) {
  show("connect");
  $("connectHint").textContent = msg("connectHint", [hostOf(s.appUrl)]);
  $("connectBtn").onclick = async () => {
    const granted = await requestAccess(s.appUrl);
    if (!granted) return fail("connectErr", msg("permissionDenied", [hostOf(s.appUrl)]));
    await startConnect("connectErr");
  };
}

async function renderMain(s) {
  show("main");
  $("who").textContent = msg("signedInAs", [s.email || "?"]);
  $("openApp").onclick = () => chrome.tabs.create({ url: s.appUrl });
  $("disconnectBtn").onclick = async () => {
    await disconnect();
    render();
  };

  // The API may live on another address than the web app; the extension needs access to it as well.
  if (!(await hasAccess(s.apiBase))) {
    $("apiAccess").hidden = false;
    $("allowApi").textContent = msg("allowApi", [hostOf(s.apiBase)]);
    $("allowApi").onclick = async () => {
      if (await requestAccess(s.apiBase)) $("apiAccess").hidden = true;
    };
  }

  const tab = await activeTab();
  const web = /^https?:\/\//i.test(tab?.url || "");
  $("target").value = web ? tab.url : "";
  $("pickBtn").disabled = !web;
  $("pickBtn").onclick = async () => {
    const r = await chrome.runtime.sendMessage({ type: "pick", tabId: tab.id });
    if (r?.error) return fail("mainErr", r.error);
    window.close();
  };

  const go = async () => {
    fail("mainErr", "");
    $("shortenBtn").disabled = true;
    try {
      const r = await shorten($("target").value.trim());
      await save({ last: r });
      showResult(r.shortUrl);
    } catch (e) {
      fail("mainErr", e.message);
      if (e.status === 401) setTimeout(render, 1500);
    } finally {
      $("shortenBtn").disabled = false;
    }
  };
  $("shortenBtn").onclick = go;
  $("target").onkeydown = (e) => e.key === "Enter" && go();
  $("shortenBtn").focus();

  try {
    const orgs = await organizations();
    const sel = $("org");
    sel.replaceChildren(...orgs.map((o) => new Option(o.name, o.id, false, o.id === s.orgId)));
    if (!orgs.some((o) => o.id === s.orgId) && orgs[0]) await save({ orgId: orgs[0].id });
    sel.onchange = () => save({ orgId: sel.value });
  } catch (e) {
    fail("mainErr", e.message);
    if (e.status === 401) setTimeout(render, 1500);
  }
}

function showResult(shortUrl) {
  $("result").hidden = false;
  $("short").textContent = shortUrl;
  const copy = async () => {
    await navigator.clipboard.writeText(shortUrl);
    $("copyBtn").textContent = msg("copied");
  };
  $("copyBtn").textContent = msg("copy");
  $("copyBtn").onclick = copy;
  void copy().catch(() => {});
  $("share").replaceChildren(
    ...shareTargets(shortUrl).map((t) => {
      const a = document.createElement("a");
      a.href = t.href;
      a.textContent = t.label;
      a.addEventListener("click", (e) => {
        e.preventDefault();
        chrome.tabs.create({ url: t.href });
      });
      return a;
    }),
  );
}

chrome.storage.onChanged.addListener((changes) => {
  if (changes.token) render();
});
render();
