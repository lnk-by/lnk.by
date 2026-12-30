package shorturl

import (
	"context"
	"encoding/json"
	"testing"

	sdb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTargetKind(t *testing.T) {
	for raw, want := range map[string]targetClass{
		"https://example.com/a?b=1":         targetWeb,
		"HTTP://Example.com":                targetWeb,
		"  https://example.com  ":           targetWeb,
		"not a url":                         targetInvalid,
		"example.com":                       targetInvalid, // no scheme: the user forgot https://
		"www.example.com/path":              targetInvalid,
		"https://":                          targetInvalid,
		"/relative/path":                    targetInvalid,
		"":                                  targetInvalid,
		"ftp://files.example.com/x":         targetInvalid, // not a web page, but nothing hostile
		"mailto:someone@example.com":        targetInvalid,
		"tel:+15551234567":                  targetInvalid,
		"https://exa mple.com":              targetInvalid,
		"javascript:alert(1)":               targetHostile,
		"JavaScript:alert(1)":               targetHostile,
		" javascript:alert(1)":              targetHostile,
		"javascript://x.com/%0Aalert(1)":    targetHostile, // parses with a host; the scheme still runs script
		"vbscript:msgbox(1)":                targetHostile,
		"data:text/html,<script>x</script>": targetHostile,
		"file:///etc/passwd":                targetHostile,
		"file://server/share":               targetHostile,
		"blob:https://example.com/1-2":      targetHostile,
		"view-source:https://example.com":   targetHostile,
	} {
		assert.Equal(t, want, targetKind(raw), "%q", raw)
	}
}

// A mistyped target is a validation error that costs nothing; a script or local-content scheme is
// refused like a flagged target and counts towards the auto-block. Neither creates a link.
func TestCreateRefusesNonWebTargets(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "Targets", 0)
		u, err := service.Create(ctx, customer.CreateSQL, []byte(`{"email":"targets@test.io","name":"T"}`))
		require.NoError(t, err)
		count := func(sql string) int {
			conn, err := sdb.Get(ctx)
			require.NoError(t, err)
			defer conn.Release()
			var n int
			require.NoError(t, conn.QueryRow(ctx, sql, u.ID).Scan(&n))
			return n
		}
		create := func(target string) error {
			body, _ := json.Marshal(map[string]string{"target": target})
			_, err := CreateShortURL(ctx, body, &org, &u.ID)
			return err
		}

		// Free tolerates 3 strikes: many typos must not get anywhere near it.
		for _, typo := range []string{"not a url", "example.com", "www.example.com/x", "mailto:a@b.c", "ftp://f.example.com/x"} {
			err := create(typo)
			assert.ErrorIs(t, err, service.ErrValidation, typo)
			assert.NotErrorIs(t, err, service.ErrUnsafeURL, typo)
		}
		assert.Equal(t, 0, count("SELECT blocked_attempts FROM customer WHERE id = $1"), "typos are not strikes")
		assert.Equal(t, 0, count("SELECT count(*) FROM blocked_attempt WHERE customer_id = $1"), "nor flagged for review")

		err = create("javascript:alert(document.cookie)")
		assert.ErrorIs(t, err, service.ErrUnsafeURL)
		assert.Contains(t, err.Error(), "only point to a web page")
		assert.Equal(t, 1, count("SELECT blocked_attempts FROM customer WHERE id = $1"), "a script target is a strike")
		assert.Equal(t, 1, count("SELECT count(*) FROM blocked_attempt WHERE customer_id = $1"), "and logged for review")

		require.NoError(t, create("https://example.com/fine"))
		assert.Equal(t, 1, count("SELECT count(*) FROM shorturl WHERE customer_id = $1"), "only the web link was created")
		status, _, err := customer.StatusOf(ctx, u.ID)
		require.NoError(t, err)
		assert.Equal(t, utils.StatusActive, status)
	})
}

func TestTargetKindHosts(t *testing.T) {
	for raw, want := range map[string]targetClass{
		"http://xxx":                    targetInternal,
		"https://wiki/page":             targetInternal,
		"http://localhost:8080/admin":   targetInternal,
		"http://app.localhost":          targetInternal,
		"http://printer.local":          targetInternal,
		"https://db.internal":           targetInternal,
		"https://intranet.corp/x":       targetInternal,
		"http://router.home.arpa":       targetInternal,
		"http://127.0.0.1/":             targetInternal,
		"http://10.1.2.3":               targetInternal,
		"http://192.168.0.10:8080":      targetInternal,
		"http://169.254.169.254/latest": targetInternal,
		"http://[::1]:3000":             targetInternal,
		"http://[fd00::1]":              targetInternal,
		"https://example.123":           targetInvalid,
		"https://foo.c":                 targetInvalid,
		"https://foo.c0m":               targetInvalid,
		"https://8.8.8.8/":              targetWeb, // a public IP: screening judges it
		"https://example.com.":          targetWeb, // the fully qualified form
		"https://xn--80ak6aa92e.com":    targetWeb,
		"https://пример.рф/путь":        targetWeb,
		"https://example.xn--p1ai":      targetWeb,
		"https://sub.domain.co.uk/x":    targetWeb,
		"https://localhost.example.com": targetWeb, // "localhost" only as a whole name or suffix
		"https://my-local.dev":          targetWeb,
	} {
		assert.Equal(t, want, targetKind(raw), "%q", raw)
	}
}

// Internal hosts are a mistake on a public server (400, not counted) and allowed where the setting
// says the server lives inside a company network.
func TestCreateInternalTargetsFollowTheSetting(t *testing.T) {
	db.WithTables(t, append(bulkTables, "platform_setting"), func() {
		ctx := context.Background()
		org := newOrg(t, "Intranet", 0)
		u, err := service.Create(ctx, customer.CreateSQL, []byte(`{"email":"intra@test.io","name":"I"}`))
		require.NoError(t, err)
		create := func(target string) error {
			body, _ := json.Marshal(map[string]string{"target": target})
			_, err := CreateShortURL(ctx, body, &org, &u.ID)
			return err
		}

		t.Setenv("URL_INTERNAL_TARGETS", "")
		for _, target := range []string{"http://xxx", "http://wiki.local/page", "http://10.0.0.5/"} {
			err := create(target)
			assert.ErrorIs(t, err, service.ErrValidation, target)
			assert.Contains(t, err.Error(), "public web address", target)
		}
		var strikes int
		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		require.NoError(t, conn.QueryRow(ctx, "SELECT blocked_attempts FROM customer WHERE id = $1", u.ID).Scan(&strikes))
		conn.Release()
		assert.Zero(t, strikes, "an internal address is a mistake, not a strike")

		t.Setenv("URL_INTERNAL_TARGETS", "on")
		assert.NoError(t, create("http://wiki.local/page"))
		assert.NoError(t, create("http://10.0.0.5/"))
		assert.ErrorIs(t, create("https://example.123"), service.ErrValidation, "still not a web address")
		assert.ErrorIs(t, create("javascript:alert(1)"), service.ErrUnsafeURL, "the setting doesn't open hostile schemes")
	})
}

// A CSV import reports a non-web target as that row's error and imports the rest. None of them is a
// strike or goes to the moderation log, a script scheme included: a file counts at most one strike
// (for a target the screening flags), and a bad cell in a spreadsheet is far likelier a paste error
// than an attack. A deliberate choice: a single create of javascript:... is a strike.
func TestBulkImportNonWebTargetsAreRowErrors(t *testing.T) {
	db.WithTables(t, append(bulkTables, "platform_setting"), func() {
		ctx := context.Background()
		t.Setenv("URL_INTERNAL_TARGETS", "")
		org := newOrg(t, "ImportTargets", 0)
		u, err := service.Create(ctx, customer.CreateSQL, []byte(`{"email":"import-targets@test.io","name":"I"}`))
		require.NoError(t, err)

		res, err := BulkCreate(ctx, parseRows(t, "target\n"+
			"https://example.com/good\n"+
			"javascript:alert(1)\n"+
			"example.com/no-scheme\n"+
			"http://10.0.0.5/admin\n"+
			"http://wiki\n"+
			"https://example.123\n"+
			"https://example.org/also-good\n"), BulkOptions{OrgID: org, UserID: &u.ID})
		require.NoError(t, err)
		require.Len(t, res, 7)

		codes := map[string]string{}
		for _, r := range res {
			codes[r.Target] = r.Code
		}
		assert.Equal(t, map[string]string{
			"https://example.com/good":      "",
			"javascript:alert(1)":           CodeInvalidURL, // refused by the import's own pre-check: not http(s)
			"example.com/no-scheme":         CodeInvalidURL,
			"http://10.0.0.5/admin":         CodeInvalidURL, // http(s), refused by the target rules (shorturl/screening.go)
			"http://wiki":                   CodeInvalidURL,
			"https://example.123":           CodeInvalidURL,
			"https://example.org/also-good": "",
		}, codes)
		for _, r := range res[3:6] {
			assert.Contains(t, r.Reason, "web address", r.Target)
		}

		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		var strikes, logged, links int
		require.NoError(t, conn.QueryRow(ctx, "SELECT blocked_attempts FROM customer WHERE id = $1", u.ID).Scan(&strikes))
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM blocked_attempt WHERE customer_id = $1", u.ID).Scan(&logged))
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM shorturl WHERE customer_id = $1", u.ID).Scan(&links))
		assert.Zero(t, strikes, "no strike for any of them")
		assert.Zero(t, logged, "nor a moderation entry")
		assert.Equal(t, 2, links, "the good rows are imported")
	})
}
