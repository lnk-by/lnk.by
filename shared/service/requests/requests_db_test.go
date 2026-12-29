package requests

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/blocked"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/referral"
	"github.com/lnk.by/shared/service/usage"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

var tables = []string{"request_comment", "request", "entitlement_grant", "blocked_attempt", "membership", "platform_role", "organization", "customer"}

func exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

func scalar[T any](t *testing.T, sql string, args ...any) T {
	t.Helper()
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	var v T
	require.NoError(t, conn.QueryRow(context.Background(), sql, args...).Scan(&v))
	return v
}

// everyone is the world's users, whose inbox cleanInbox marks read (inbox lists unread items only).
var everyone []Actor

func cleanInbox(t *testing.T) {
	t.Helper()
	for _, a := range everyone {
		require.NoError(t, notify.MarkAllRead(context.Background(), notify.InboxReader{UserID: a.UserID}))
	}
}

// world: two organizations; acme has an admin, two members; other has its own admin; plus a superadmin.
type world struct {
	acme, other                       uuid.UUID
	admin, alice, bob, stranger, root Actor
}

func user(t *testing.T, email string) Actor {
	id := uuid.Must(uuid.NewV4())
	exec(t, `INSERT INTO customer (id, email, name, status) VALUES ($1, $2, $2, 'active')`, id, email)
	return Actor{UserID: id, Email: email}
}

func newWorld(t *testing.T) world {
	t.Helper()
	w := world{acme: uuid.Must(uuid.NewV4()), other: uuid.Must(uuid.NewV4())}
	exec(t, `INSERT INTO organization (id, name, plan, status) VALUES ($1, 'Acme', 0, 'active'), ($2, 'Other', 0, 'active')`, w.acme, w.other)
	w.admin, w.alice, w.bob = user(t, "admin@acme.test"), user(t, "alice@acme.test"), user(t, "bob@acme.test")
	w.stranger, w.root = user(t, "boss@other.test"), user(t, "root@lnk.test")
	w.root.Superadmin = true
	exec(t, `INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $4, 'admin'), ($2, $4, 'member'), ($3, $4, 'member'), ($5, $6, 'admin')`,
		w.admin.UserID, w.alice.UserID, w.bob.UserID, w.acme, w.stranger.UserID, w.other)
	exec(t, `INSERT INTO platform_role (customer_id, role) VALUES ($1, 'superadmin')`, w.root.UserID)
	everyone = []Actor{w.admin, w.alice, w.bob, w.stranger, w.root}
	return w
}

func resultOf(t *testing.T, th *Thread) map[string]any {
	var m map[string]any
	require.NoError(t, json.Unmarshal(th.Result, &m))
	return m
}

func payload(t *testing.T, v any) json.RawMessage {
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func inbox(t *testing.T, a Actor, org *uuid.UUID) []notify.InboxItem {
	t.Helper()
	p, err := notify.ListInbox(context.Background(), notify.InboxReader{UserID: a.UserID, OrgID: org}, notify.InboxQuery{UnreadOnly: true})
	require.NoError(t, err)
	return p.Items
}

func sources(items []notify.InboxItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Source)
	}
	return out
}

func auditCount(t *testing.T, id uuid.UUID, action string) int {
	return scalar[int](t, `SELECT count(*) FROM audit_log WHERE object_type = 'request' AND object_id = $1 AND action = $2`, id.String(), action)
}

// room makes the acme campaigns meter exactly full (a superadmin grant sized to what is used + 0 free).
func campaignsMeter(t *testing.T, org uuid.UUID) usage.Meter {
	u, err := usage.ForOrg(context.Background(), org, nil)
	require.NoError(t, err)
	return u.Meters["maxCampaigns"]
}

func TestMigration0065(t *testing.T) {
	sql, err := os.ReadFile("../../db/migrations/0065_requests.sql")
	require.NoError(t, err)
	for range 2 {
		exec(t, string(sql))
	}
	assert.Equal(t, 2, scalar[int](t, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name IN ('request', 'request_comment')`))
	// a personal inbox item may now have no organization (the constraint is tested in the notify package)
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	require.NoError(t, notify.NotifyUsersTx(context.Background(), conn, notify.Note{UserIDs: []uuid.UUID{uuid.Must(uuid.NewV4())}, Title: "t", Source: "request.created"}))
}

func TestRegistry(t *testing.T) {
	assert.Equal(t, []string{TypeBlockedAppeal, TypeCustomPlan, TypeMoreCapacity}, Types())
	assert.Panics(t, func() { Register(&Type{Name: TypeCustomPlan, Decider: DeciderSuperadmins, Validate: validateCustomPlan}) })
	assert.Panics(t, func() { Register(&Type{Name: "x"}) })
	// a new type plugs in without touching the service
	Register(&Type{Name: "support_test", Decider: DeciderSuperadmins, Validate: func(_ context.Context, _ Querier, a Asker, _ json.RawMessage) (Draft, error) {
		return Draft{OrgID: a.OrgID, Title: "Help"}, nil
	}})
	_, ok := TypeOf("support_test")
	assert.True(t, ok)
	regMu.Lock()
	delete(registry, "support_test")
	regMu.Unlock()
}

// more_capacity: a member asks, the admins decide; without room the approval forwards a custom_plan request to
// superadmins, whose approval applies a comp and tells the member.
func TestMoreCapacityForwardedAndApplied(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		w := newWorld(t)
		m := campaignsMeter(t, w.acme)
		require.False(t, entitlement.Unlimited(m.Limit), "free plan limits campaigns")
		need := m.Limit - int(m.Used) + 5 // more than there is room for

		// validation
		_, err := Create(ctx, w.admin, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: 1})})
		assert.ErrorIs(t, err, service.ErrValidation, "an admin asks lnk.by, not themselves")
		_, err = Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxQRCodes", Amount: 1})})
		assert.ErrorIs(t, err, service.ErrValidation)
		_, err = Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: json.RawMessage(`{"meter":"maxCampaigns","amount":1,"extra":1}`)})
		assert.ErrorIs(t, err, service.ErrValidation, "unknown payload fields")
		_, err = Create(ctx, w.stranger, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: 1})})
		assert.ErrorIs(t, err, service.ErrForbidden, "not a member")
		_, err = Create(ctx, w.alice, &w.acme, CreateInput{Type: "nope"})
		assert.ErrorIs(t, err, service.ErrValidation)

		r, err := Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: need, Reason: "Spring sale"})})
		require.NoError(t, err)
		assert.Equal(t, StatusPending, r.Status)
		assert.Equal(t, DeciderOrgAdmins, r.Decider)
		assert.Contains(t, r.Title, "More campaigns")
		require.NotNil(t, r.ExpiresAt)
		assert.WithinDuration(t, time.Now().Add(DefaultExpiry), *r.ExpiresAt, time.Minute)
		assert.Equal(t, 1, auditCount(t, r.ID, "request.created"))

		// the admin is told, nobody else
		assert.Equal(t, []string{SourceCreated}, sources(inbox(t, w.admin, &w.acme)))
		assert.Empty(t, inbox(t, w.alice, &w.acme))
		assert.Empty(t, inbox(t, w.bob, &w.acme))
		assert.Empty(t, inbox(t, w.root, &w.acme), "superadmins don't decide org-admin requests")

		// visibility
		_, err = Get(ctx, w.bob, r.ID)
		assert.ErrorIs(t, err, service.ErrNotFound, "another member of the org")
		_, err = Get(ctx, w.stranger, r.ID)
		assert.ErrorIs(t, err, service.ErrNotFound, "another org")
		_, err = AddComment(ctx, w.stranger, r.ID, "hi")
		assert.ErrorIs(t, err, service.ErrNotFound)
		_, err = Approve(ctx, w.stranger, r.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrNotFound)
		_, err = Approve(ctx, w.alice, r.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrForbidden, "the requester can't approve")
		_, err = Withdraw(ctx, w.admin, r.ID)
		assert.ErrorIs(t, err, service.ErrForbidden, "only the requester withdraws")
		th, err := Get(ctx, w.admin, r.ID)
		require.NoError(t, err)
		assert.True(t, th.CanDecide)
		assert.False(t, th.CanWithdraw)
		th, err = Get(ctx, w.alice, r.ID)
		require.NoError(t, err)
		assert.False(t, th.CanDecide)
		assert.True(t, th.CanWithdraw)

		// lists
		mine, err := List(ctx, w.alice, ListQuery{Box: BoxMine})
		require.NoError(t, err)
		assert.Equal(t, 1, mine.Total)
		dec, err := List(ctx, w.admin, ListQuery{Box: BoxDecide, Status: StatusPending})
		require.NoError(t, err)
		assert.Equal(t, 1, dec.Total)
		dec, err = List(ctx, w.stranger, ListQuery{Box: BoxDecide})
		require.NoError(t, err)
		assert.Zero(t, dec.Total)
		s, err := Summarize(ctx, w.admin)
		require.NoError(t, err)
		assert.Equal(t, Summary{ToDecide: 1}, *s)
		_, err = List(ctx, w.admin, ListQuery{Box: "all"})
		assert.ErrorIs(t, err, service.ErrValidation)

		// comments: both sides; the other side is told
		cleanInbox(t)
		_, err = AddComment(ctx, w.admin, r.ID, "How many exactly?")
		require.NoError(t, err)
		th, err = AddComment(ctx, w.alice, r.ID, "As asked, thanks")
		require.NoError(t, err)
		require.Len(t, th.Thread, 2)
		assert.Equal(t, "decider", th.Thread[0].AuthorRole)
		assert.Equal(t, "requester", th.Thread[1].AuthorRole)
		assert.Equal(t, []string{SourceCommented}, sources(inbox(t, w.alice, &w.acme)))
		assert.Equal(t, []string{SourceCommented}, sources(inbox(t, w.admin, &w.acme)))
		_, err = AddComment(ctx, w.alice, r.ID, string(make([]rune, MaxTextLen+1)))
		assert.ErrorIs(t, err, service.ErrValidation)
		assert.Equal(t, 2, auditCount(t, r.ID, "request.commented"))

		// approve without room → forwarded to superadmins as custom_plan
		cleanInbox(t)
		th, err = Approve(ctx, w.admin, r.ID, DecideInput{Comment: "Asking lnk.by"})
		require.NoError(t, err)
		assert.Equal(t, StatusApproved, th.Status)
		require.NotNil(t, th.ForwardedTo)
		var res map[string]any
		require.NoError(t, json.Unmarshal(th.Result, &res))
		assert.Equal(t, "forwarded", res["outcome"])
		assert.Equal(t, th.ForwardedTo.String(), res["forwardedTo"])
		assert.Equal(t, 1, auditCount(t, r.ID, "request.approved"))
		_, err = Approve(ctx, w.admin, r.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrConflict, "decided once")

		child, err := Get(ctx, w.root, *th.ForwardedTo)
		require.NoError(t, err)
		assert.Equal(t, TypeCustomPlan, child.Type)
		assert.Equal(t, DeciderSuperadmins, child.Decider)
		assert.Equal(t, w.admin.UserID, *child.RequesterID, "filed by the approving admin")
		assert.Equal(t, r.ID, *child.ParentID)
		var cp CustomPlan
		require.NoError(t, json.Unmarshal(child.Payload, &cp))
		assert.Equal(t, int(m.Used)+need, cp.Limits["maxCampaigns"])
		assert.Contains(t, cp.Message, "Spring sale")
		assert.Equal(t, []string{SourceDecided}, sources(inbox(t, w.alice, &w.acme)))
		assert.Equal(t, []string{SourceCreated}, sources(inbox(t, w.root, nil)), "superadmins hear about the forwarded request")
		_, err = Get(ctx, w.alice, child.ID)
		assert.ErrorIs(t, err, service.ErrNotFound, "the member follows it through the parent")

		// the superadmin applies a comp: the meter grows, the member is told through the parent
		cleanInbox(t)
		delta := need
		th, err = Approve(ctx, w.root, child.ID, DecideInput{Params: payload(t, CustomPlanDecision{Grants: []referral.GrantInput{{Feature: "maxCampaigns", Delta: &delta}}})})
		require.NoError(t, err)
		assert.Equal(t, StatusApproved, th.Status)
		after := campaignsMeter(t, w.acme)
		assert.Equal(t, m.Limit+need, after.Limit)
		assert.Equal(t, 1, scalar[int](t, `SELECT count(*) FROM entitlement_grant WHERE org_id = $1 AND source_kind = 'superadmin'`, w.acme))
		assert.Equal(t, 1, scalar[int](t, `SELECT count(*) FROM audit_log WHERE action = 'grant.created' AND org_id = $1`, w.acme))
		parent, err := Get(ctx, w.alice, r.ID)
		require.NoError(t, err)
		assert.Contains(t, parent.Thread[len(parent.Thread)-1].Body, "was approved")
		assert.ElementsMatch(t, []string{SourceDecided}, sources(inbox(t, w.alice, &w.acme)))
		assert.ElementsMatch(t, []string{SourceDecided}, sources(inbox(t, w.admin, &w.acme)))
		// the superadmin stays anonymous to the organization
		for _, c := range th.Thread {
			if c.AuthorRole == "decider" {
				assert.NotEmpty(t, c.AuthorEmail, "superadmins see each other")
			}
		}
		adminView, err := Get(ctx, w.admin, child.ID)
		require.NoError(t, err)
		for _, c := range adminView.Thread {
			if c.Kind == KindDecision {
				assert.Empty(t, c.AuthorEmail)
			}
		}
	})
}


func TestMoreCapacityRoomAndAdminUpgrades(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		w := newWorld(t)
		m := campaignsMeter(t, w.acme)
		// room for 1 → recorded only
		r, err := Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: max(1, m.Limit-int(m.Used))})})
		require.NoError(t, err)
		th, err := Approve(ctx, w.admin, r.ID, DecideInput{})
		require.NoError(t, err)
		assert.Equal(t, "capacity_available", resultOf(t, th)["outcome"])
		assert.Nil(t, th.ForwardedTo)

		// no room, forward: false → the admin takes it on
		r, err = Create(ctx, w.bob, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: m.Limit + 10})})
		require.NoError(t, err)
		th, err = Approve(ctx, w.admin, r.ID, DecideInput{Params: json.RawMessage(`{"forward":false}`)})
		require.NoError(t, err)
		assert.Equal(t, "admin_upgrades", resultOf(t, th)["outcome"])
		assert.Nil(t, th.ForwardedTo)
		assert.Zero(t, scalar[int](t, `SELECT count(*) FROM request WHERE type = 'custom_plan'`))
		_, err = Approve(ctx, w.admin, r.ID, DecideInput{Params: json.RawMessage(`{"forward":"maybe"}`)})
		assert.Error(t, err)
	})
}

// Anti-spam: one pending request per meter, at most 3 pending per type; withdraw frees a slot.
func TestPendingLimitsAndWithdraw(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		w := newWorld(t)
		ask := func(meter string) (*Request, error) {
			return Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: meter, Amount: 1})})
		}
		first, err := ask("maxCampaigns")
		require.NoError(t, err)
		_, err = ask("maxCampaigns")
		assert.ErrorIs(t, err, service.ErrConflict, "the same meter is pending")
		_, err = ask("maxRouters")
		require.NoError(t, err)
		_, err = ask("maxLandingPages")
		require.NoError(t, err)
		_, err = ask("maxApiTokens")
		assert.ErrorIs(t, err, service.ErrConflict, "3 pending of a type")

		cleanInbox(t)
		th, err := Withdraw(ctx, w.alice, first.ID)
		require.NoError(t, err)
		assert.Equal(t, StatusWithdrawn, th.Status)
		assert.Equal(t, []string{SourceDecided}, sources(inbox(t, w.admin, &w.acme)), "the deciders are told")
		assert.Equal(t, 1, auditCount(t, first.ID, "request.withdrawn"))
		_, err = Withdraw(ctx, w.alice, first.ID)
		assert.ErrorIs(t, err, service.ErrConflict)
		_, err = Approve(ctx, w.admin, first.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrConflict, "a withdrawn request can't be approved")
		_, err = ask("maxApiTokens")
		require.NoError(t, err, "withdrawing freed a slot")
		// comments stay possible on a closed request
		_, err = AddComment(ctx, w.alice, first.ID, "never mind")
		require.NoError(t, err)
	})
}

func TestCustomPlan(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		w := newWorld(t)
		_, err := Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeCustomPlan, Payload: payload(t, CustomPlan{Message: "please"})})
		assert.ErrorIs(t, err, service.ErrForbidden, "members ask their admins")
		_, err = Create(ctx, w.admin, &w.acme, CreateInput{Type: TypeCustomPlan, Payload: payload(t, CustomPlan{})})
		assert.ErrorIs(t, err, service.ErrValidation, "say what you need")
		_, err = Create(ctx, w.admin, &w.acme, CreateInput{Type: TypeCustomPlan, Payload: payload(t, CustomPlan{Limits: map[string]int{"maxShortURLs": 0}})})
		assert.ErrorIs(t, err, service.ErrValidation)

		r, err := Create(ctx, w.admin, &w.acme, CreateInput{Type: TypeCustomPlan, Payload: payload(t, CustomPlan{Limits: map[string]int{"maxShortURLs": 5000}, Budget: "$30/month"})})
		require.NoError(t, err)
		assert.Equal(t, "Custom plan for Acme", r.Title)
		assert.Equal(t, []string{SourceCreated}, sources(inbox(t, w.root, nil)))
		_, err = Get(ctx, w.alice, r.ID)
		assert.ErrorIs(t, err, service.ErrNotFound, "a member isn't a participant")

		// a plan move: the org is put on plan 1, like the superadmin plan override
		th, err := Approve(ctx, w.root, r.ID, DecideInput{Params: json.RawMessage(`{"plan":1}`), Comment: "Starter it is, on us"})
		require.NoError(t, err)
		assert.Equal(t, 1, scalar[int](t, `SELECT plan FROM organization WHERE id = $1`, w.acme))
		assert.EqualValues(t, 1, resultOf(t, th)["plan"])
		assert.Equal(t, 1, scalar[int](t, `SELECT count(*) FROM audit_log WHERE action = 'org.plan_changed' AND org_id = $1`, w.acme))

		// nothing to apply: recorded, with follow-up links (interim flow for prices)
		r, err = Create(ctx, w.admin, &w.acme, CreateInput{Type: TypeCustomPlan, Payload: payload(t, CustomPlan{Message: "20% off?"})})
		require.NoError(t, err)
		th, err = Approve(ctx, w.root, r.ID, DecideInput{Comment: "15% from next month"})
		require.NoError(t, err)
		assert.Contains(t, resultOf(t, th), "followUp")
		assert.Contains(t, th.Thread[len(th.Thread)-1].Body, "by hand")
		// a bad grant rolls the whole decision back
		r, err = Create(ctx, w.admin, &w.acme, CreateInput{Type: TypeCustomPlan, Payload: payload(t, CustomPlan{Message: "x"})})
		require.NoError(t, err)
		_, err = Approve(ctx, w.root, r.ID, DecideInput{Params: json.RawMessage(`{"grants":[{"feature":"maxCampaigns","delta":2},{"feature":"statsLevel","delta":1}]}`)})
		assert.ErrorIs(t, err, service.ErrValidation)
		assert.Zero(t, scalar[int](t, `SELECT count(*) FROM entitlement_grant WHERE org_id = $1`, w.acme))
		assert.Equal(t, StatusPending, scalar[string](t, `SELECT status FROM request WHERE id = $1`, r.ID))
		// reject tells the requester, with a warning
		cleanInbox(t)
		th, err = Reject(ctx, w.root, r.ID, DecideInput{Comment: "Not this time"})
		require.NoError(t, err)
		assert.Equal(t, StatusRejected, th.Status)
		items := inbox(t, w.admin, &w.acme)
		require.Len(t, items, 1)
		assert.Equal(t, notify.SeverityWarning, items[0].Severity)
		assert.Equal(t, "Not this time", items[0].Body)
		assert.Equal(t, 1, auditCount(t, r.ID, "request.rejected"))
	})
}

func TestBlockedAppeals(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		w := newWorld(t)
		const url = "https://paypa1-login.example.com/x"
		require.NoError(t, blocked.Record(ctx, blocked.KindTarget, url, "looks like paypal", "heuristic", &w.acme, &w.alice.UserID))

		_, err := Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeBlockedAppeal, Payload: payload(t, BlockedAppeal{Kind: AppealTarget, Value: "https://fine.example.com", Explanation: "x"})})
		assert.ErrorIs(t, err, service.ErrValidation, "nothing to appeal")
		_, err = Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeBlockedAppeal, Payload: payload(t, BlockedAppeal{Kind: AppealTarget, Value: url})})
		assert.ErrorIs(t, err, service.ErrValidation, "an explanation is required")

		r, err := Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeBlockedAppeal, Payload: payload(t, BlockedAppeal{Kind: AppealTarget, Value: "  " + url, Explanation: "It is our own staging site"})})
		require.NoError(t, err)
		_, err = Create(ctx, w.bob, &w.acme, CreateInput{Type: TypeBlockedAppeal, Payload: payload(t, BlockedAppeal{Kind: AppealTarget, Value: url, Explanation: "me too"})})
		require.NoError(t, err, "dedup is per requester")
		_, err = Approve(ctx, w.admin, r.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrNotFound, "org admins don't decide appeals")
		assert.False(t, blocked.IsAllowed(ctx, blocked.KindTarget, url))
		th, err := Approve(ctx, w.root, r.ID, DecideInput{Comment: "Verified"})
		require.NoError(t, err)
		assert.Equal(t, StatusApproved, th.Status)
		assert.True(t, blocked.IsAllowed(ctx, blocked.KindTarget, url), "approve really allows the URL")
		assert.Contains(t, scalar[string](t, `SELECT review_note FROM blocked_attempt WHERE value = $1`, url), r.ID.String())
		assert.Equal(t, 1, scalar[int](t, `SELECT count(*) FROM audit_log WHERE action = 'moderation.allowed'`))

		// an auto-blocked account appeals from its blocked state; approval reactivates it
		exec(t, `UPDATE customer SET status = 'blocked', status_note = 'auto-blocked: 5 flagged', blocked_attempts = 5 WHERE id = $1`, w.bob.UserID)
		bob := w.bob
		bob.BlockedAccount = true
		_, err = Create(ctx, bob, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: 1})})
		assert.ErrorIs(t, err, service.ErrForbidden)
		_, err = Create(ctx, w.alice, nil, CreateInput{Type: TypeBlockedAppeal, Payload: payload(t, BlockedAppeal{Kind: AppealAccount, Explanation: "?"})})
		assert.ErrorIs(t, err, service.ErrValidation, "alice isn't blocked")
		cleanInbox(t)
		acc, err := Create(ctx, bob, nil, CreateInput{Type: TypeBlockedAppeal, Payload: payload(t, BlockedAppeal{Kind: AppealAccount, Explanation: "Those were test URLs"})})
		require.NoError(t, err)
		assert.Nil(t, acc.OrgID, "an account appeal belongs to no organization")
		assert.Equal(t, []string{SourceCreated}, sources(inbox(t, w.root, nil)))
		mine, err := List(ctx, bob, ListQuery{})
		require.NoError(t, err)
		assert.Equal(t, 2, mine.Total, "a blocked account still sees its own requests")
		dec, err := List(ctx, bob, ListQuery{Box: BoxDecide})
		require.NoError(t, err)
		assert.Zero(t, dec.Total)
		_, err = Approve(ctx, w.root, acc.ID, DecideInput{})
		require.NoError(t, err)
		assert.Equal(t, "active", scalar[string](t, `SELECT status FROM customer WHERE id = $1`, w.bob.UserID))
		assert.Equal(t, 0, scalar[int](t, `SELECT blocked_attempts FROM customer WHERE id = $1`, w.bob.UserID))
		assert.Equal(t, []string{SourceDecided}, sources(inbox(t, w.bob, nil)), "an org-less item reaches the user")

		// a blocked organization
		exec(t, `UPDATE organization SET status = 'blocked' WHERE id = $1`, w.acme)
		org, err := Create(ctx, w.admin, &w.acme, CreateInput{Type: TypeBlockedAppeal, Payload: payload(t, BlockedAppeal{Kind: AppealOrganization, Explanation: "Please"})})
		require.NoError(t, err)
		exec(t, `UPDATE organization SET status = 'active' WHERE id = $1`, w.acme)
		_, err = Approve(ctx, w.root, org.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrConflict, "unblocked meanwhile: nothing to apply")
		exec(t, `UPDATE organization SET status = 'blocked' WHERE id = $1`, w.acme)
		_, err = Approve(ctx, w.root, org.ID, DecideInput{})
		require.NoError(t, err)
		assert.Equal(t, "active", scalar[string](t, `SELECT status FROM organization WHERE id = $1`, w.acme))
	})
}

func TestMaintainExpiresAndPurges(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		w := newWorld(t)
		r, err := Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: 1})})
		require.NoError(t, err)
		rep, err := Maintain(ctx, time.Now())
		require.NoError(t, err)
		assert.Zero(t, rep.Expired)

		cleanInbox(t)
		later := time.Now().Add(DefaultExpiry + time.Hour)
		rep, err = Maintain(ctx, later)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Expired)
		th, err := Get(ctx, w.alice, r.ID)
		require.NoError(t, err)
		assert.Equal(t, StatusExpired, th.Status)
		assert.Equal(t, []string{SourceExpired}, sources(inbox(t, w.alice, &w.acme)))
		assert.Equal(t, 1, auditCount(t, r.ID, "request.expired"))
		_, err = Approve(ctx, w.admin, r.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrConflict)

		rep, err = Maintain(ctx, later.Add(ClosedRetention+time.Hour))
		require.NoError(t, err)
		assert.EqualValues(t, 1, rep.Purged)
		_, err = Get(ctx, w.alice, r.ID)
		assert.True(t, errors.Is(err, service.ErrNotFound))
	})
}

// A pending request past its expiry can't be decided even before the job ran.
func TestDecideAfterExpiry(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		w := newWorld(t)
		r, err := Create(ctx, w.alice, &w.acme, CreateInput{Type: TypeMoreCapacity, Payload: payload(t, MoreCapacity{Meter: "maxCampaigns", Amount: 1})})
		require.NoError(t, err)
		exec(t, `UPDATE request SET expires_at = now() - interval '1 minute' WHERE id = $1`, r.ID)
		_, err = Reject(ctx, w.admin, r.ID, DecideInput{})
		assert.ErrorIs(t, err, service.ErrConflict)
	})
}
