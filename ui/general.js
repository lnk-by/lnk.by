// Session is the small client-side state shared across the pages: the API base, the
// access token, the signed-in email, and the active organization — plus one fetch
// wrapper that attaches `Authorization: Bearer <token>` and `X-Org-Id: <org>` to every
// call, so no page has to set those headers by hand.
const Session = {
  apiBase() { return localStorage.getItem("apiBase") || "http://localhost:8080"; },
  setApiBase(b) { localStorage.setItem("apiBase", b); },

  token() { return localStorage.getItem("accessToken") || ""; },
  setToken(t) { localStorage.setItem("accessToken", t); },

  email() { return localStorage.getItem("email") || ""; },
  setEmail(e) { localStorage.setItem("email", e || ""); },

  orgId() { return localStorage.getItem("orgId") || ""; },
  setOrg(id) { id ? localStorage.setItem("orgId", id) : localStorage.removeItem("orgId"); },

  loggedIn() { return !!this.token(); },
  logout() { ["accessToken", "email", "orgId"].forEach((k) => localStorage.removeItem(k)); },

  // api issues a request to `${apiBase}${path}` with the token and active org attached.
  async api(path, opts = {}) {
    const headers = Object.assign({ "Content-Type": "application/json" }, opts.headers || {});
    if (this.token()) headers["Authorization"] = `Bearer ${this.token()}`;
    if (this.orgId()) headers["X-Org-Id"] = this.orgId();
    return fetch(this.apiBase() + path, Object.assign({}, opts, { headers }));
  },
};

// initConfiguration fills an #apiSelector (if present) with "localhost" plus every
// configured environment, restoring and persisting the chosen base in the session.
async function initConfiguration() {
  const res = await fetch("env-config.json");
  const config = await res.json();

  const selector = document.getElementById("apiSelector");
  if (selector) {
    selector.appendChild(new Option("localhost", "http://localhost:8080"));
    for (const [envName, envData] of Object.entries(config)) {
      const url = `https://${envData.apiId}.execute-api.${envData.region}.amazonaws.com`;
      selector.appendChild(new Option(envName, url));
    }
    selector.value = Session.apiBase();
    if (selector.selectedIndex < 0) selector.selectedIndex = 0;
    Session.setApiBase(selector.value);
    selector.addEventListener("change", () => Session.setApiBase(selector.value));
  }
  return config;
}

// loadOrganizations returns the signed-in user's organizations (empty on error).
async function loadOrganizations() {
  const res = await Session.api("/organizations");
  if (!res.ok) return [];
  return res.json();
}

// isLocalhost reports whether the active API base is the local dev server.
function isLocalhost() {
  return Session.apiBase().includes("localhost");
}
