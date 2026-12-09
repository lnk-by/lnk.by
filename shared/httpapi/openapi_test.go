package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/httpapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestDocsEndpoints verifies the spec and Swagger UI are served publicly (no auth).
func TestDocsEndpoints(t *testing.T) {
	spec, err := http.Get(srv.URL + "/openapi.yaml")
	require.NoError(t, err)
	defer func() { _ = spec.Body.Close() }()
	assert.Equal(t, http.StatusOK, spec.StatusCode)
	assert.Contains(t, spec.Header.Get("Content-Type"), "yaml")
	body, _ := io.ReadAll(spec.Body)
	assert.Contains(t, string(body), "openapi: 3.0")

	docs, err := http.Get(srv.URL + "/docs")
	require.NoError(t, err)
	defer func() { _ = docs.Body.Close() }()
	assert.Equal(t, http.StatusOK, docs.StatusCode)
	assert.Contains(t, docs.Header.Get("Content-Type"), "html")
}

// TestOpenAPICoversAllRoutes is the drift guard: every route registered on the shared
// router must be documented in openapi.yaml, so the spec can't silently fall behind.
func TestOpenAPICoversAllRoutes(t *testing.T) {
	raw, err := os.ReadFile("openapi.yaml")
	require.NoError(t, err)

	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &doc))

	authn, err := auth.FromEnv(context.Background())
	require.NoError(t, err)
	router := httpapi.BuildRouter(authn)

	// meta/docs endpoints are not part of the documented API surface
	skip := map[string]bool{"GET /openapi.yaml": true, "GET /docs": true}

	for _, r := range router.Routes() {
		path := ginPathToOpenAPI(r.Path)
		if skip[r.Method+" "+path] {
			continue
		}
		ops, ok := doc.Paths[path]
		if !assert.Truef(t, ok, "path %q (%s) is not documented in openapi.yaml", path, r.Method) {
			continue
		}
		_, ok = ops[strings.ToLower(r.Method)]
		assert.Truef(t, ok, "operation %s %s is not documented in openapi.yaml", r.Method, path)
	}
}

// ginPathToOpenAPI converts gin's ":param" path segments to OpenAPI's "{param}".
func ginPathToOpenAPI(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if strings.HasPrefix(s, ":") {
			segs[i] = "{" + s[1:] + "}"
		}
	}
	return strings.Join(segs, "/")
}
