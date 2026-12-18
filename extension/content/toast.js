// The result card shown on the page after shortening from a menu, a shortcut or the link picker.
// Injected on demand; lives in a closed shadow root so the page's styles can't touch it (nor it the page).
(() => {
  if (window.__lnkbyToast) return;
  const t = (k, s) => chrome.i18n.getMessage(k, s) || k;
  const dir = chrome.i18n.getMessage("textDir") === "rtl" ? "rtl" : "ltr";

  let host = null;
  let root = null;
  let timer = 0;

  function mount() {
    if (host?.isConnected) return;
    host = document.createElement("lnkby-toast");
    host.style.cssText = "all: initial; position: fixed; z-index: 2147483647; inset-block-start: 16px; inset-inline-end: 16px;";
    root = host.attachShadow({ mode: "closed" });
    (document.body || document.documentElement).appendChild(host);
  }

  function close() {
    clearTimeout(timer);
    host?.remove();
    host = null;
  }

  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.cssText = "position:fixed;opacity:0;";
      root.appendChild(ta);
      ta.select();
      const ok = document.execCommand("copy");
      ta.remove();
      return ok;
    }
  }

  const share = (url) => {
    const u = encodeURIComponent(url);
    return [
      ["Facebook", `https://www.facebook.com/sharer/sharer.php?u=${u}`],
      ["X", `https://x.com/intent/post?url=${u}`],
      ["LinkedIn", `https://www.linkedin.com/sharing/share-offsite/?url=${u}`],
      ["WhatsApp", `https://wa.me/?text=${u}`],
      ["Telegram", `https://t.me/share/url?url=${u}`],
    ];
  };

  const CSS = `
    :host { all: initial; }
    .card { box-sizing: border-box; width: 340px; max-width: calc(100vw - 32px); font: 14px/1.4 system-ui, -apple-system, "Segoe UI", sans-serif;
      color: #1a1d24; background: #fff; border: 1px solid #dfe3ea; border-radius: 12px; box-shadow: 0 10px 30px rgba(15, 23, 42, .18); padding: 14px 16px; }
    .row { display: flex; align-items: center; gap: 8px; }
    .brand { font-weight: 700; font-family: ui-monospace, monospace; flex: 1; }
    .brand b { color: #1d4ed8; }
    .x { border: 0; background: none; font-size: 18px; cursor: pointer; color: #6b7280; padding: 0 4px; }
    .link { margin: 10px 0 8px; padding: 8px 10px; background: #f3f5f9; border-radius: 8px; font-family: ui-monospace, monospace; font-size: 13px;
      direction: ltr; text-align: left; word-break: break-all; color: #1d4ed8; }
    .muted { color: #6b7280; font-size: 12.5px; }
    .err { color: #b42318; }
    button.btn { font: inherit; font-size: 13px; padding: 6px 12px; border-radius: 8px; border: 1px solid #1d4ed8; background: #1d4ed8; color: #fff; cursor: pointer; }
    button.ghost { background: #fff; color: #1a1d24; border-color: #dfe3ea; }
    .share { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 10px; }
    .share a { font-size: 12.5px; padding: 4px 9px; border: 1px solid #dfe3ea; border-radius: 999px; color: #1a1d24; text-decoration: none; }
    .share a:hover { border-color: #1d4ed8; color: #1d4ed8; }
    .spin { width: 14px; height: 14px; border: 2px solid #c7d2fe; border-top-color: #1d4ed8; border-radius: 50%; animation: s .8s linear infinite; }
    @keyframes s { to { transform: rotate(360deg); } }
    @media (prefers-color-scheme: dark) {
      .card { color: #e6e8ee; background: #171a21; border-color: #2a2f3a; }
      .link { background: #222733; color: #8ab4ff; }
      button.ghost, .share a { background: #171a21; color: #e6e8ee; border-color: #2a2f3a; }
    }`;

  function el(tag, attrs = {}, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (k === "on") for (const [ev, fn] of Object.entries(v)) e.addEventListener(ev, fn);
      else if (k === "text") e.textContent = v;
      else e.setAttribute(k, v);
    }
    e.append(...kids.filter(Boolean));
    return e;
  }

  window.__lnkbyToast = async (s) => {
    mount();
    clearTimeout(timer);
    const card = el("div", { class: "card", dir });
    const head = el("div", { class: "row" }, el("span", { class: "brand" }, "lnk", el("b", { text: "." }), "by"), el("button", { class: "x", title: t("toastClose"), "aria-label": t("toastClose"), text: "×", on: { click: close } }));
    card.append(head);

    if (s.state === "busy") {
      card.append(el("div", { class: "row", style: "margin-top:10px" }, el("span", { class: "spin" }), el("span", { class: "muted", text: t("toastWorking") })));
    } else if (s.state === "error") {
      card.append(el("p", { class: "err", text: s.message }));
      if (s.reconnect) card.append(el("button", { class: "btn", text: t("toastReconnect"), on: { click: () => { chrome.runtime.sendMessage({ type: "open-options" }); close(); } } }));
      timer = setTimeout(close, 12000);
    } else {
      const status = el("span", { class: "muted" });
      const copyBtn = el("button", {
        class: "btn ghost",
        text: t("toastCopy"),
        on: { click: async () => { status.textContent = (await copy(s.shortUrl)) ? t("toastCopied") : ""; } },
      });
      card.append(el("div", { class: "link", text: s.shortUrl }), el("div", { class: "row" }, copyBtn, status));
      const links = el("div", { class: "share" });
      for (const [label, href] of share(s.shortUrl)) links.append(el("a", { href, target: "_blank", rel: "noopener noreferrer", text: label }));
      card.append(el("div", { class: "muted", style: "margin-top:10px", text: t("toastShare") }), links);
      status.textContent = (await copy(s.shortUrl)) ? t("toastCopied") : "";
      timer = setTimeout(close, 20000);
      card.addEventListener("mouseenter", () => clearTimeout(timer));
    }
    root.replaceChildren(el("style", { text: CSS }), card);
  };
})();
