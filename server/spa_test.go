package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The unified-mode front handler must route by intent: page loads get the SPA shell even when an
// API route has the same path, while API fetches and backend pages still reach the API router.
func TestSPAHandlerRouting(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "index.html"), []byte("SHELL"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "env-config.js"), []byte("ENV"), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "assets"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("JS"), 0o644))

	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("API")) })
	h := spaHandler(api, dir)

	const html = "text/html,application/xhtml+xml,*/*;q=0.8" // what a browser sends on navigation
	cases := []struct {
		method, path, accept, want string
	}{
		{"GET", "/", html, "SHELL"},
		{"GET", "/login", html, "SHELL"},
		{"GET", "/auth/callback?token=x", html, "SHELL"}, // SPA route under /auth
		{"GET", "/organizations", html, "SHELL"},         // page refresh on a path the API also serves
		{"GET", "/organizations", "*/*", "API"},          // the SPA's fetch of the same path
		{"GET", "/config", "application/json", "API"},
		{"POST", "/auth/login", html, "API"},
		{"GET", "/go/abc", html, "API"}, // short-link redirect
		{"GET", "/auth/oauth/google/start", html, "API"},
		{"GET", "/landingpages/pages/x.html", html, "API"},
		{"GET", "/docs", html, "API"},
		{"GET", "/env-config.js", "*/*", `window.__ENV__ = { apiBase: "" };`}, // generated, not the dist file
		{"GET", "/assets/app.js", "*/*", "JS"},
		{"GET", "/assets/../index.html", "*/*", "invalid URL path"}, // ServeFile refuses ".."
		{"GET", "/../../etc/passwd", "*/*", "API"},                  // no escape from dir
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Accept", tc.accept)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := strings.TrimSpace(rec.Body.String()); got != tc.want {
			t.Errorf("%s %s (Accept %q) = %q, want %q", tc.method, tc.path, tc.accept, got, tc.want)
		}
	}
}
