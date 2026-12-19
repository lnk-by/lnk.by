// Pick-a-link mode: hovering outlines the link under the pointer; a click shortens it instead of
// following it; Esc (or the banner's ×) leaves. Injected on demand (shortcut or popup button).
(() => {
  if (window.__lnkbyPicking) return;
  window.__lnkbyPicking = true;
  const t = (k) => chrome.i18n.getMessage(k) || k;
  const dir = chrome.i18n.getMessage("textDir") === "rtl" ? "rtl" : "ltr";

  const host = document.createElement("lnkby-picker");
  host.style.cssText = "all: initial;";
  const root = host.attachShadow({ mode: "closed" });
  root.innerHTML = `
    <style>
      .bar { position: fixed; z-index: 2147483647; inset-block-start: 12px; inset-inline-start: 50%; transform: translateX(-50%);
        font: 14px/1.4 system-ui, -apple-system, "Segoe UI", sans-serif; background: #1d4ed8; color: #fff; padding: 8px 14px;
        border-radius: 999px; box-shadow: 0 6px 20px rgba(15, 23, 42, .25); display: flex; gap: 10px; align-items: center; }
      [dir="rtl"].bar { transform: translateX(50%); }
      .bar button { all: unset; cursor: pointer; font-size: 18px; line-height: 1; padding: 0 2px; }
      .box { position: fixed; z-index: 2147483646; pointer-events: none; border: 2px solid #1d4ed8; border-radius: 4px;
        background: rgba(29, 78, 216, .08); display: none; transition: all .05s; }
    </style>
    <div class="box"></div>
    <div class="bar" dir="${dir}"><span></span><button aria-label="">×</button></div>`;
  const box = root.querySelector(".box");
  const bar = root.querySelector(".bar");
  bar.querySelector("span").textContent = t("pickBanner");
  bar.querySelector("button").setAttribute("aria-label", t("toastClose"));
  (document.body || document.documentElement).appendChild(host);

  const linkAt = (target) => (target instanceof Element ? target.closest("a[href]") : null);
  const usable = (a) => a && /^https?:/i.test(a.href);

  function onMove(e) {
    const a = linkAt(e.target);
    if (!usable(a)) {
      box.style.display = "none";
      return;
    }
    const r = a.getBoundingClientRect();
    Object.assign(box.style, { display: "block", left: `${r.left - 3}px`, top: `${r.top - 3}px`, width: `${r.width + 2}px`, height: `${r.height + 2}px` });
  }

  function onClick(e) {
    if (e.composedPath().includes(host)) return; // the banner's own ×
    e.preventDefault();
    e.stopImmediatePropagation();
    const a = linkAt(e.target);
    if (!usable(a)) return;
    stop();
    chrome.runtime.sendMessage({ type: "picked", url: a.href });
  }

  // Swallow the rest of the gesture too, so the page doesn't open the link on mousedown/up.
  function swallow(e) {
    if (e.composedPath().includes(host)) return;
    if (linkAt(e.target)) {
      e.preventDefault();
      e.stopImmediatePropagation();
    }
  }

  function onKey(e) {
    if (e.key === "Escape") {
      e.preventDefault();
      stop();
    }
  }

  function stop() {
    window.__lnkbyPicking = false;
    removeEventListener("mousemove", onMove, true);
    removeEventListener("click", onClick, true);
    removeEventListener("mousedown", swallow, true);
    removeEventListener("mouseup", swallow, true);
    removeEventListener("auxclick", swallow, true);
    removeEventListener("keydown", onKey, true);
    host.remove();
  }

  bar.querySelector("button").addEventListener("click", stop);
  addEventListener("mousemove", onMove, true);
  addEventListener("click", onClick, true);
  addEventListener("mousedown", swallow, true);
  addEventListener("mouseup", swallow, true);
  addEventListener("auxclick", swallow, true);
  addEventListener("keydown", onKey, true);
})();
