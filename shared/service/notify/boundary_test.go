package notify

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBoundary keeps the module extractable (docs/NOTIFICATIONS.md, "Boundary rules"): no Go code outside
// shared/service/notify touches the notify schema or imports the module's internals. Producers use
// Publish/PublishTx/PublishStmt and the event types only.
func TestBoundary(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	notifyDir := filepath.Dir(here)
	repo := filepath.Join(notifyDir, "..", "..", "..")
	// the schema's tables, as create.sql declares them
	schema, err := os.ReadFile(filepath.Join(repo, "shared", "db", "create.sql"))
	require.NoError(t, err)
	var names []string
	for _, m := range regexp.MustCompile(`CREATE TABLE IF NOT EXISTS notify\.([a-z_]+)`).FindAllSubmatch(schema, -1) {
		names = append(names, string(m[1]))
	}
	require.NotEmpty(t, names)
	tables := regexp.MustCompile(`\bnotify\.(` + strings.Join(names, "|") + `)\b`)
	internals := regexp.MustCompile(`"github\.com/lnk\.by/shared/service/notify/internal[/"]`)

	checked := 0
	for _, module := range []string{"shared", "server", "aws", "azure", "gcp"} {
		root := filepath.Join(repo, module)
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == notifyDir || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			checked++
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			if m := tables.Find(src); m != nil {
				t.Errorf("%s references %q: only shared/service/notify may touch the notify schema", rel, m)
			}
			if internals.Match(src) {
				t.Errorf("%s imports notify internals: use the notify package's public API", rel)
			}
			return nil
		})
		require.NoError(t, err)
	}
	assert.Greater(t, checked, 100, "the walk found the repository's Go files")
}
