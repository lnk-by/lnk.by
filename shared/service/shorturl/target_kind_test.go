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
