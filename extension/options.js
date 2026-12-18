import { msg, settings, save, disconnect, connected, normalizeAppUrl, localize, hostOf, requestAccess } from "./lib.js";

const $ = (id) => document.getElementById(id);
const note = (id, text) => {
  $(id).textContent = text || "";
  $(id).hidden = !text;
};

localize();
document.title = `lnk.by · ${msg("optionsTitle")}`;

let current = {}; // last read settings: the Connect click must ask Chrome before awaiting anything else

async function render() {
  const s = (current = await settings());
  $("appUrl").value = s.appUrl || "";
  const on = connected(s);
  $("status").textContent = !s.appUrl ? msg("statusNoApp") : on ? msg("statusConnected", [hostOf(s.appUrl), s.email || "?"]) : msg("statusNotConnected");
  $("connectBtn").disabled = !s.appUrl;
  $("connectBtn").hidden = on;
  $("disconnectBtn").hidden = !on;
}

$("saveBtn").addEventListener("click", async () => {
  note("urlErr", "");
  note("urlOk", "");
  let url;
  try {
    url = normalizeAppUrl($("appUrl").value);
  } catch {
    url = "";
  }
  if (!url) return note("urlErr", msg("badUrl"));
  const granted = await requestAccess(url); // needs the click: first await
  if (!granted) return note("urlErr", msg("permissionDenied", [hostOf(url)]));
  const s = await settings();
  if (s.appUrl !== url) {
    await disconnect(); // a key from one server means nothing to another
    await save({ appUrl: url, orgId: "" });
  }
  note("urlOk", msg("saved"));
  render();
});

$("connectBtn").addEventListener("click", async () => {
  note("connectErr", "");
  const s = current;
  if (!(await requestAccess(s.appUrl))) return note("connectErr", msg("permissionDenied", [hostOf(s.appUrl)]));
  $("status").textContent = msg("connectingTab");
  const r = await chrome.runtime.sendMessage({ type: "connect" });
  if (r?.error) note("connectErr", r.error);
  render();
});

$("disconnectBtn").addEventListener("click", async () => {
  await disconnect();
  render();
});

$("shortcutsBtn").addEventListener("click", () => chrome.tabs.create({ url: "chrome://extensions/shortcuts" }));

chrome.storage.onChanged.addListener(render);
render();
