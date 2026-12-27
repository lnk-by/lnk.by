package notify

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
)

// A filter that compiles but fails on an event (a missing key) fails that event's delivery, visibly,
// instead of dropping it or sending it.
func TestDispatchFilterRuntimeError(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric,
		Filter: `data.link.nope == "x"`, Target: Target{URL: rcv.URL}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "f")))
	drain(t, newWorker(rcv, newClock(), nil))

	assert.Empty(t, rcv.requests())
	ds := deliveriesOf(t, org, sub.ID)
	require.Len(t, ds, 1)
	assert.Equal(t, "failed", ds[0].Status)
	assert.Contains(t, ds[0].LastError, "filter failed")
	assert.Zero(t, ds[0].Attempts, "never sent")
}

func publishClicks(t *testing.T, org uuid.UUID, countries ...string) {
	t.Helper()
	var stmts []shareddb.Stmt
	for _, cc := range countries {
		st, err := PublishStmt(clickEvent(t, org, "k", cc))
		require.NoError(t, err)
		stmts = append(stmts, st)
	}
	require.NoError(t, shareddb.BulkExec(context.Background(), stmts))
}

// A click filter is applied per click: clicks it fails on are left out of the batch; when it fails on
// every click, the batch is recorded as a failed delivery of 0 clicks and nothing is sent.
func TestClickFilterRuntimeErrors(t *testing.T) {
	clean(t)
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	// true for US (|| short-circuits); a missing key for anything else
	partial := subscribe(t, org, SubscriptionInput{Name: "partial", EventTypes: []string{TypeLinkClicked}, Preset: PresetGeneric,
		Filter: `data.country == "US" || data.nope == "x"`, Target: Target{URL: rcv.URL + "/partial"}})
	broken := subscribe(t, org, SubscriptionInput{Name: "broken", EventTypes: []string{TypeLinkClicked}, Preset: PresetGeneric,
		Filter: `data.nope == "x"`, Target: Target{URL: rcv.URL + "/broken"}})
	none := subscribe(t, org, SubscriptionInput{Name: "none", EventTypes: []string{TypeLinkClicked}, Preset: PresetGeneric,
		Filter: `data.country == "FR"`, Target: Target{URL: rcv.URL + "/none"}})
	publishClicks(t, org, "US", "DE", "US")

	c := newClock()
	w := newWorker(rcv, c, nil)
	c.Add(2 * time.Minute)
	drain(t, w)

	reqs := rcv.requests()
	require.Len(t, reqs, 1, "only the partial subscription sends")
	var e struct {
		Data ClickBatch `json:"data"`
	}
	require.NoError(t, json.Unmarshal(reqs[0].Body, &e))
	assert.Equal(t, 2, e.Data.Count)
	for _, cl := range e.Data.Clicks {
		assert.Equal(t, "US", cl.Country)
	}

	ds := deliveriesOf(t, org, partial.ID)
	require.Len(t, ds, 1)
	assert.Equal(t, "succeeded", ds[0].Status)
	assert.Equal(t, 2, ds[0].EventCount)

	ds = deliveriesOf(t, org, broken.ID)
	require.Len(t, ds, 1)
	assert.Equal(t, "failed", ds[0].Status)
	assert.Contains(t, ds[0].LastError, "filter failed")

	assert.Empty(t, deliveriesOf(t, org, none.ID), "no click matched: no delivery at all")
}

// A custom jq transform that fails on an event fails the delivery without sending; it is not retried.
func TestTransformRuntimeErrorFailsDelivery(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric,
		Transform: `if .data.link.key == "bad" then error("cannot render \(.data.link.key)") else {k: .data.link.key} end`, Target: Target{URL: rcv.URL}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "bad")))
	require.NoError(t, Publish(ctx, linkEvent(t, org, "good")))
	c := newClock()
	w := newWorker(rcv, c, nil)
	drain(t, w)
	c.Add(time.Hour)
	drain(t, w)

	reqs := rcv.requests()
	require.Len(t, reqs, 1)
	assert.JSONEq(t, `{"k":"good"}`, string(reqs[0].Body))
	byStatus := map[string]Delivery{}
	for _, d := range deliveriesOf(t, org, sub.ID) {
		byStatus[d.Status] = d
	}
	require.Contains(t, byStatus, "failed")
	assert.Contains(t, byStatus["failed"].LastError, "cannot render bad")
	assert.Equal(t, 1, byStatus["failed"].Attempts)
	assert.Contains(t, byStatus, "succeeded")
}
