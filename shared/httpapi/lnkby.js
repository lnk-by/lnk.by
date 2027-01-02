/*! lnkby.js — lnk.by conversion tracking (docs/CONVERSIONS.md). No dependencies, no third-party cookies.
 *
 *   <script src="https://API/lnkby.js" data-key="lnkpk_…" data-days="90" async></script>
 *   lnkby.track("signup", { customerId: "u_123" });                                   // a lead
 *   lnkby.track("purchase", { customerId: "u_123", amount: 4999, currency: "USD", invoiceId: "inv_1" }); // a sale
 *
 * On load it keeps the click id the short link appended (?lnk_cid=…) in a first-party cookie on this site
 * (SameSite=Lax, for data-days days: the attribution window). track() posts the event with that click id to
 * the API's browser endpoint, authenticated by the publishable key (allowed only from the key's origins).
 * Calls made before the script loaded can be queued: window.lnkby = window.lnkby || []; lnkby.push(["track", "signup", {…}]).
 * Optional: data-api (the API base; default: the address this script came from, without /lnkby.js), data-domain (cookie domain, e.g.
 * ".example.com" to share it across subdomains).
 */
(function (w, d) {
  "use strict";
  var PARAM = "lnk_cid";
  var COOKIE = "lnk_cid";
  var ID = /^[0-9A-Za-z]{1,11}$/;

  var script = d.currentScript || (function () {
    var all = d.getElementsByTagName("script");
    for (var i = all.length - 1; i >= 0; i--) {
      if (/\/lnkby\.js(\?|$)/.test(all[i].src || "")) return all[i];
    }
    return null;
  })();
  function attr(name) { return script ? script.getAttribute(name) : null; }

  var key = attr("data-key") || "";
  var api = attr("data-api");
  if (!api && script && script.src) {
    // where this script came from, path included: an API served under a path (https://app.example/api) works too
    try {
      var u = new URL(script.src, w.location.href);
      api = u.origin + u.pathname.replace(/\/lnkby\.js$/, "");
    } catch (e) { api = ""; }
  }
  api = (api || "").replace(/\/+$/, "");
  var days = parseInt(attr("data-days"), 10);
  if (!(days >= 1 && days <= 365)) days = 90;
  var domain = attr("data-domain");

  function readParam() {
    try {
      return new URL(w.location.href).searchParams.get(PARAM);
    } catch (e) {
      var m = new RegExp("[?&]" + PARAM + "=([^&#]*)").exec(w.location.search || "");
      return m ? decodeURIComponent(m[1]) : null;
    }
  }

  function setCookie(value) {
    var c = COOKIE + "=" + encodeURIComponent(value) + "; Max-Age=" + days * 86400 + "; Path=/; SameSite=Lax";
    if (domain) c += "; Domain=" + domain;
    if (w.location.protocol === "https:") c += "; Secure";
    d.cookie = c;
  }

  function getCookie() {
    var parts = (d.cookie || "").split(/;\s*/);
    for (var i = 0; i < parts.length; i++) {
      var eq = parts[i].indexOf("=");
      if (eq > 0 && parts[i].slice(0, eq) === COOKIE) {
        var v = decodeURIComponent(parts[i].slice(eq + 1));
        return ID.test(v) ? v : null;
      }
    }
    return null;
  }

  var fresh = readParam();
  if (fresh && ID.test(fresh)) setCookie(fresh); // a newer click replaces an older one (last click)

  function clickId() { return getCookie(); }

  // track(eventName, {customerId, amount, currency, invoiceId, type}) → Promise of {ok, status, ...response}.
  // A sale is an event with an amount or an invoiceId (or type: "sale"); anything else is a lead.
  function track(eventName, opts) {
    opts = opts || {};
    var body = { eventName: eventName ? String(eventName) : "" };
    var id = clickId();
    if (id) body.clickId = id;
    if (opts.customerId != null) body.customerId = String(opts.customerId);
    if (opts.amount != null) body.amount = Math.round(Number(opts.amount));
    if (opts.currency) body.currency = String(opts.currency).toUpperCase();
    if (opts.invoiceId != null) body.invoiceId = String(opts.invoiceId);
    body.type = opts.type || (body.amount != null || body.invoiceId != null ? "sale" : "lead");
    if (!key || !api || typeof w.fetch !== "function") {
      return Promise.resolve({ ok: false, status: 0, error: "lnkby: missing data-key, API base or fetch" });
    }
    return w.fetch(api + "/track/browser/" + encodeURIComponent(key), {
      method: "POST",
      mode: "cors",
      credentials: "omit",
      keepalive: true,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body)
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (j) {
        j = j || {};
        j.ok = r.ok;
        j.status = r.status;
        return j;
      });
    }, function (e) {
      return { ok: false, status: 0, error: String(e) };
    });
  }

  var queued = w.lnkby;
  var api_ = { track: track, clickId: clickId, version: "1" };
  // calls queued before the script loaded: lnkby.push(["track", name, opts])
  api_.push = function (call) {
    if (call && call[0] === "track") return track(call[1], call[2]);
    return undefined;
  };
  w.lnkby = api_;
  if (queued && typeof queued.length === "number") {
    for (var i = 0; i < queued.length; i++) api_.push(queued[i]);
  }
})(window, document);
