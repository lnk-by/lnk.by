package alerts

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestHealthAlerts(t *testing.T) {
	testdb.WithTables(t, append([]string{"health_target", "health_host_sub", "health_gift", "entitlement_grant"}, tables...), func() {
		ctx := context.Background()
		now := time.Now()
		org := newOrg(t, 1)
		for _, k := range []string{"down1", "down2", "down3", "wall", "fine"} {
			link(t, org, k, time.Time{})
		}
		exec(t, `INSERT INTO health_target (kind, host, url, interval_seconds, state, last_status) VALUES
			('host', 'example.com', 'https://example.com/', 900, 'up', 200),
			('url', 'example.com', 'https://example.com', 3600, 'down', 404)`)
		exec(t, `INSERT INTO health_link (key, organization_id, host, coverage, status, cause) VALUES
			('down1', $1, 'example.com', 'own', 'down', 'gone'), ('down2', $1, 'example.com', 'own', 'down', 'unreachable'),
			('down3', $1, 'example.com', 'gift', 'down', 'failing'),
			('wall', $1, 'example.com', 'own', 'unverifiable', 'unverifiable'), ('fine', $1, 'example.com', 'own', 'up', '')`, org)
		exec(t, `UPDATE shorturl SET failover = 'https://backup.example.org/' WHERE key = 'down1'`)
		exec(t, `UPDATE shorturl SET failover = '' WHERE key = 'down2'`)
		exec(t, `INSERT INTO health_gift (organization_id, host, stopped_at) VALUES ($1, 'stopped.example', now()), ($1, 'running.example', NULL)`, org)

		got, err := healthAlerts(ctx, now, nil)
		require.NoError(t, err)
		down := ofKey(got, KeyTargetDown)
		require.Len(t, down, 3)
		assert.Equal(t, "Link down1 is broken", down[0].Title)
		assert.Equal(t, notify.SeverityProblem, down[0].Severity)
		assert.Contains(t, down[0].Body, "the page no longer exists")
		assert.Contains(t, down[0].Body, "backup URL")
		assert.Equal(t, 404, down[0].Params["httpStatus"])
		assert.Contains(t, down[1].Body, `"temporarily unavailable"`)
		assert.Contains(t, down[2].Body, "Add a backup URL")
		wall := ofKey(got, KeyTargetUnverifiable)
		require.Len(t, wall, 1)
		assert.Equal(t, "/?focus=wall", wall[0].Link)
		stopped := ofKey(got, KeyMonitoringStopped)
		require.Len(t, stopped, 1)
		assert.Equal(t, "Monitoring of stopped.example stopped", stopped[0].Title)
		assert.Empty(t, ofKey(got, KeyBonusSlot))

		// a referral bonus slot: told while it is free
		exec(t, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, status) VALUES (gen_random_uuid(), $1, 'max_monitored_hosts', 1, 'referral_step', 'active')`, org)
		got, err = healthAlerts(ctx, now, &org)
		require.NoError(t, err)
		bonus := ofKey(got, KeyBonusSlot)
		require.Len(t, bonus, 1)
		assert.Contains(t, bonus[0].Body, "choose 4 hosts")
		for _, h := range []string{"a.test", "b.test", "c.test", "d.test"} {
			exec(t, `INSERT INTO health_host_sub (organization_id, host) VALUES ($1, $2)`, org, h)
		}
		got, err = healthAlerts(ctx, now, &org)
		require.NoError(t, err)
		assert.Empty(t, ofKey(got, KeyBonusSlot), "every slot used")

		// a blocked organization isn't told
		exec(t, `UPDATE organization SET status = 'blocked' WHERE id = $1`, org)
		got, err = healthAlerts(ctx, now, nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}
