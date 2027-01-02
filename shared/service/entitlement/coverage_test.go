package entitlement

import (
	"context"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

func ip(v int) *int              { return &v }
func bp(v bool) *bool            { return &v }
func sp(v string) *string        { return &v }
func uid(v uuid.UUID) *uuid.UUID { return &v }

// newOrg inserts an active organization (no bundle yet) on the given plan and removes it at the end.
func newOrg(t *testing.T, plan int) uuid.UUID {
	t.Helper()
	id := service.UUID()
	exec(t, "INSERT INTO organization (id, name, status, plan) VALUES ($1, 'Org', 'active', $2)", id, plan)
	t.Cleanup(func() { exec(t, "DELETE FROM organization WHERE id = $1", id) })
	return id
}

// newCustomer inserts an active customer (no bundle yet) on the given plan and removes it at the end.
func newCustomer(t *testing.T, plan int) uuid.UUID {
	t.Helper()
	id := service.UUID()
	exec(t, "INSERT INTO customer (id, email, name, status, plan) VALUES ($1, $2, 'C', 'active', $3)", id, id.String()+"@x.test", plan)
	t.Cleanup(func() { exec(t, "DELETE FROM customer WHERE id = $1", id) })
	return id
}

// validPlan is a tier that passes validate; each case below breaks one field.
func validPlan() Entitlements {
	return Entitlements{Plan: 60, Name: "Ok"}
}

func TestValidateDefaultsAndCanonicalTTLs(t *testing.T) {
	e := validPlan()
	require.NoError(t, validate(&e))
	assert.Equal(t, DefaultPreviewRefreshMinDays, e.PreviewRefreshMinDays, "0 takes the platform floor")
	assert.Equal(t, DefaultTokenTTLs, e.APITokenTTLs, "blank takes the default lifetimes")

	e = validPlan()
	e.APITokenTTLs = "  "
	e.PreviewRefreshMinDays = 7
	require.NoError(t, validate(&e))
	assert.Equal(t, DefaultTokenTTLs, e.APITokenTTLs, "whitespace is blank")
	assert.Equal(t, 7, e.PreviewRefreshMinDays, "an explicit value is kept")

	e = validPlan()
	e.APITokenTTLs = "not-a-ttl"
	assert.ErrorIs(t, validate(&e), service.ErrValidation)
}

func TestValidateRejectsEachOutOfRangeField(t *testing.T) {
	cases := map[string]func(e *Entitlements){
		"negative plan":           func(e *Entitlements) { e.Plan = -1 },
		"no name":                 func(e *Entitlements) { e.Name = "" },
		"negative price":          func(e *Entitlements) { e.PriceCents = -1 },
		"short urls":              func(e *Entitlements) { e.MaxShortURLs = -2 },
		"campaigns":               func(e *Entitlements) { e.MaxCampaigns = -2 },
		"urls per campaign":       func(e *Entitlements) { e.MaxURLsPerCampaign = -2 },
		"ttl":                     func(e *Entitlements) { e.MaxTTLSeconds = -1 },
		"stats level low":         func(e *Entitlements) { e.StatsLevel = -1 },
		"stats level high":        func(e *Entitlements) { e.StatsLevel = 4 },
		"seats":                   func(e *Entitlements) { e.MaxSeats = -2 },
		"owned orgs":              func(e *Entitlements) { e.MaxOwnedOrganizations = -2 },
		"landing pages":           func(e *Entitlements) { e.MaxLandingPages = -2 },
		"routers":                 func(e *Entitlements) { e.MaxRouters = -2 },
		"brand protections":       func(e *Entitlements) { e.MaxBrandProtections = -2 },
		"blocked attempts":        func(e *Entitlements) { e.MaxBlockedAttempts = -2 },
		"qr codes per link":       func(e *Entitlements) { e.MaxQRCodesPerLink = -2 },
		"api tokens":              func(e *Entitlements) { e.MaxAPITokens = -2 },
		"notification subs":       func(e *Entitlements) { e.MaxNotificationSubscriptions = -2 },
		"stats history":           func(e *Entitlements) { e.StatsHistoryDays = -2 },
		"preview refresh below 1": func(e *Entitlements) { e.PreviewRefreshMinDays = -1 },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			e := validPlan()
			breakIt(&e)
			assert.ErrorIs(t, validate(&e), service.ErrValidation)
		})
	}

	// -1 (unlimited) is accepted everywhere it is documented
	e := validPlan()
	e.MaxShortURLs, e.MaxCampaigns, e.MaxURLsPerCampaign, e.MaxSeats, e.MaxOwnedOrganizations = -1, -1, -1, -1, -1
	e.MaxLandingPages, e.MaxRouters, e.MaxBrandProtections, e.MaxBlockedAttempts, e.MaxQRCodesPerLink = -1, -1, -1, -1, -1
	e.MaxAPITokens, e.MaxNotificationSubscriptions, e.StatsHistoryDays, e.StatsLevel = -1, -1, -1, 3
	assert.NoError(t, validate(&e))
}

func TestNormalizeAccess(t *testing.T) {
	org := service.UUID()

	// blanks take the platform defaults; values are trimmed and lower-cased
	a := Access{}
	require.NoError(t, normalizeAccess(&a))
	assert.Equal(t, PlatformAccess(), a)
	a = Access{Audience: " OWNER ", Editors: "Owner", Section: "MORE", Pricing: " Composed", OwnerOrgID: &org}
	require.NoError(t, normalizeAccess(&a))
	assert.Equal(t, Access{Audience: AudienceOwner, Editors: EditorsOwner, Section: SectionMore, Pricing: PricingComposed, OwnerOrgID: &org}, a)

	bad := map[string]Access{
		"unknown audience":           {Audience: "friends"},
		"unknown editors":            {Editors: "anyone"},
		"unknown section":            {Section: "side"},
		"unknown pricing":            {Pricing: "free"},
		"everyone edited by owner":   {Audience: AudienceEveryone, Editors: EditorsOwner, OwnerOrgID: &org},
		"owner-edited without owner": {Audience: AudienceOwner, Editors: EditorsOwner},
	}
	for name, a := range bad {
		assert.ErrorIs(t, normalizeAccess(&a), service.ErrValidation, name)
	}
	// a superadmin-edited plan for the owner only needs no owner (it is a hidden platform plan)
	a = Access{Audience: AudienceOwner}
	assert.NoError(t, normalizeAccess(&a))
}

func TestAccessVisibleAndEditable(t *testing.T) {
	mine, other := service.UUID(), service.UUID()

	everyone := PlatformAccess()
	assert.True(t, everyone.VisibleTo(nil), "a plan for everyone is shown to visitors too")
	assert.True(t, everyone.VisibleTo(&other))
	assert.False(t, everyone.EditableBy(mine), "only superadmins edit a platform plan")

	owned := Access{Audience: AudienceOwner, Editors: EditorsOwner, OwnerOrgID: &mine}
	assert.True(t, owned.VisibleTo(&mine))
	assert.False(t, owned.VisibleTo(&other))
	assert.False(t, owned.VisibleTo(nil))
	assert.True(t, owned.EditableBy(mine))
	assert.False(t, owned.EditableBy(other))

	special := Access{Audience: AudienceOwner, Editors: EditorsSuperadmin, OwnerOrgID: &mine}
	assert.True(t, special.VisibleTo(&mine), "a special plan is shown to its organization")
	assert.False(t, special.EditableBy(mine), "but only superadmins change it")

	hidden := Access{Audience: AudienceOwner, Editors: EditorsSuperadmin}
	assert.False(t, hidden.VisibleTo(&mine), "no owner: nobody but superadmins")
}

func TestValidateBundle(t *testing.T) {
	assert.NoError(t, validateBundle(&Bundle{}), "all inherited")
	ok := &Bundle{MaxShortURLs: ip(-1), MaxTTLSeconds: ip(0), StatsLevel: ip(3), PreviewRefreshMinDays: ip(1),
		MaxVisitorPeriodDays: ip(366), MaxUploadMB: ip(MaxUploadCeilingMB), MaxSeats: ip(-1), StorageMB: ip(-1)}
	assert.NoError(t, validateBundle(ok))

	// lifetimes are put in canonical form in place
	ttl := &Bundle{APITokenTTLs: sp(DefaultTokenTTLs)}
	require.NoError(t, validateBundle(ttl))
	assert.Equal(t, DefaultTokenTTLs, *ttl.APITokenTTLs)
	assert.ErrorIs(t, validateBundle(&Bundle{APITokenTTLs: sp("soon")}), service.ErrValidation)

	bad := map[string]*Bundle{
		"short urls":          {MaxShortURLs: ip(-2)},
		"campaigns":           {MaxCampaigns: ip(-2)},
		"urls per campaign":   {MaxURLsPerCampaign: ip(-2)},
		"ttl":                 {MaxTTLSeconds: ip(-1)},
		"preview refresh":     {PreviewRefreshMinDays: ip(0)},
		"visitor period low":  {MaxVisitorPeriodDays: ip(0)},
		"visitor period high": {MaxVisitorPeriodDays: ip(367)},
		"upload low":          {MaxUploadMB: ip(0)},
		"upload above cap":    {MaxUploadMB: ip(MaxUploadCeilingMB + 1)},
		"stats level":         {StatsLevel: ip(4)},
		"seats":               {MaxSeats: ip(-2)},
		"owned orgs":          {MaxOwnedOrganizations: ip(-2)},
		"landing pages":       {MaxLandingPages: ip(-2)},
		"routers":             {MaxRouters: ip(-2)},
		"brand protections":   {MaxBrandProtections: ip(-2)},
		"blocked attempts":    {MaxBlockedAttempts: ip(-2)},
		"qr codes":            {MaxQRCodesPerLink: ip(-2)},
		"stats history":       {StatsHistoryDays: ip(-2)},
		"api tokens":          {MaxAPITokens: ip(-2)},
		"notification subs":   {MaxNotificationSubscriptions: ip(-2)},
		"audit days":          {AuditDays: ip(-2)},
		"storage":             {StorageMB: ip(-2)},
		"assistant":           {AssistantQuestionsMonthly: ip(-2)},
		"conversions":         {ConversionsMonthly: ip(-2)},
	}
	for name, b := range bad {
		assert.ErrorIs(t, validateBundle(b), service.ErrValidation, name)
	}

	// an invalid bundle never reaches the DB, and an unknown bundle is not found
	ctx := context.Background()
	assert.ErrorIs(t, UpdateBundle(ctx, "root", &Bundle{MaxSeats: ip(-5)}), service.ErrValidation)
	assert.ErrorIs(t, UpdateBundle(ctx, "no-such-bundle", &Bundle{}), service.ErrNotFound)
	_, err := GetBundle(ctx, "no-such-bundle")
	assert.ErrorIs(t, err, service.ErrNotFound)
}

func TestWrapNoRows(t *testing.T) {
	err := wrapNoRows(errNoRows, "thing %d", 7)
	assert.ErrorIs(t, err, service.ErrNotFound)
	assert.Contains(t, err.Error(), "thing 7")
	other := assert.AnError
	assert.Equal(t, other, wrapNoRows(other, "thing"), "other errors pass through untouched")
}

func TestGrantFeatureByColumn(t *testing.T) {
	f, ok := GrantFeatureByColumn("max_short_urls")
	require.True(t, ok)
	assert.Equal(t, "maxShortURLs", f.JSON)
	assert.False(t, f.Bool)
	f, ok = GrantFeatureByColumn("custom_keys")
	require.True(t, ok)
	assert.True(t, f.Bool)
	_, ok = GrantFeatureByColumn("stats_level")
	assert.False(t, ok, "an access level is not grantable")
}

func TestFloor(t *testing.T) {
	floor, err := Floor(context.Background())
	require.NoError(t, err)
	// the root bundle is the free tier's floor: Free inherits its limits from it
	free, err := For(context.Background(), 0)
	require.NoError(t, err)
	assert.Equal(t, free.MaxShortURLs, floor.MaxShortURLs)
	assert.False(t, floor.CustomKeys)
	assert.Empty(t, floor.Name, "the floor carries capabilities only, no billing identity")
}

// Plans created with autoID take ids from plan_id_seq (1000 up), skipping ids that are already used.
func TestAutoIDSkipsTakenIDs(t *testing.T) {
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	var last int
	require.NoError(t, conn.QueryRow(ctx, "SELECT nextval('plan_id_seq')").Scan(&last))
	conn.Release()

	// a superadmin took the next id by hand
	taken, err := Create(ctx, Entitlements{Plan: last + 1, Name: "Hand"}, Access{}, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = Delete(ctx, taken.Plan) })
	assert.Equal(t, 0, taken.Sort, "ids from 1000 are not ranks: sort stays as given")

	auto, err := Create(ctx, Entitlements{Plan: 3, Name: "Auto"}, Access{}, true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = Delete(ctx, auto.Plan) })
	assert.Equal(t, last+2, auto.Plan, "the plan number given is ignored and the taken id is skipped")
}

func TestCreateWithOwnerAndSetAccess(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t, 0)

	// an unknown owner is refused before anything is written
	_, err := Create(ctx, Entitlements{Name: "Ghost"}, Access{Audience: AudienceOwner, Editors: EditorsOwner, OwnerOrgID: uid(service.UUID())}, true)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = Create(ctx, Entitlements{Name: "Bad"}, Access{Audience: "nobody"}, true)
	assert.ErrorIs(t, err, service.ErrValidation)

	p, err := Create(ctx, Entitlements{Name: "Org plan", PriceCents: 1200, Currency: "EUR", MaxShortURLs: 77},
		Access{Audience: AudienceOwner, Editors: EditorsOwner, OwnerOrgID: &org, Section: SectionMore}, true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = Delete(ctx, p.Plan) })
	assert.GreaterOrEqual(t, p.Plan, FirstPlanID)
	assert.Equal(t, "EUR", p.Currency)
	assert.Equal(t, 77, p.MaxShortURLs)
	require.NotNil(t, p.OwnerOrgName)
	assert.Equal(t, "Org", *p.OwnerOrgName)
	assert.Equal(t, SectionMore, p.Section)

	// a fixed-price plan starts its price list with the given price
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	var minor int
	require.NoError(t, conn.QueryRow(ctx, "SELECT monthly_minor FROM plan_price WHERE plan = $1 AND currency = 'EUR'", p.Plan).Scan(&minor))
	conn.Release()
	assert.Equal(t, 1200, minor)

	got, err := GetPlan(ctx, p.Plan)
	require.NoError(t, err)
	assert.Equal(t, p, got)
	_, err = GetPlan(ctx, 999_999)
	assert.ErrorIs(t, err, service.ErrNotFound)

	// publish it: everyone sees it, superadmins edit it, renamed (trimmed)
	pub, err := SetAccess(ctx, p.Plan, "  Published  ", Access{Audience: AudienceEveryone, OwnerOrgID: &org, Sort: 5})
	require.NoError(t, err)
	assert.Equal(t, "Published", pub.Name)
	assert.Equal(t, AudienceEveryone, pub.Audience)
	assert.Equal(t, EditorsSuperadmin, pub.Editors)
	assert.Equal(t, 5, pub.Sort)
	assert.Equal(t, 77, pub.MaxShortURLs, "capabilities are untouched")

	// a blank name keeps the current one
	pub, err = SetAccess(ctx, p.Plan, "", Access{Sort: 5})
	require.NoError(t, err)
	assert.Equal(t, "Published", pub.Name)
	assert.Nil(t, pub.OwnerOrgID)

	_, err = SetAccess(ctx, p.Plan, strings.Repeat("x", 65), Access{})
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = SetAccess(ctx, p.Plan, "", Access{OwnerOrgID: uid(service.UUID())})
	assert.ErrorIs(t, err, service.ErrValidation, "unknown owner")
	_, err = SetAccess(ctx, p.Plan, "", Access{Editors: "nobody"})
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = SetAccess(ctx, 999_999, "", Access{})
	assert.ErrorIs(t, err, service.ErrNotFound)

	// the catalog lists it with its access and capabilities, ordered by sort then id
	all, err := ListPlans(ctx)
	require.NoError(t, err)
	var found *PlanInfo
	for i := range all {
		if i > 0 {
			prev, cur := all[i-1], all[i]
			assert.True(t, prev.Sort < cur.Sort || (prev.Sort == cur.Sort && prev.Plan < cur.Plan), "ordered by sort, plan")
		}
		if all[i].Plan == p.Plan {
			found = &all[i]
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, 77, found.MaxShortURLs)
	assert.Equal(t, AudienceEveryone, found.Audience)
}

// A missing plan from 1000 up is not clamped to a lower tier (ids are not ranks): its left-over default
// bundle still resolves, under a placeholder Free identity.
func TestDeletedAutoPlanIsNotClamped(t *testing.T) {
	ctx := context.Background()
	p, err := Create(ctx, Entitlements{Name: "Temp", MaxShortURLs: 4321}, Access{}, true)
	require.NoError(t, err)
	require.NoError(t, Delete(ctx, p.Plan))
	t.Cleanup(func() {
		exec(t, "DELETE FROM entitlement WHERE id IN ($1, $2)", OrgDefault(p.Plan), PersonalDefault(p.Plan))
	})

	got, err := For(ctx, p.Plan)
	require.NoError(t, err)
	assert.Equal(t, p.Plan, got.Plan)
	assert.Equal(t, 4321, got.MaxShortURLs, "the def:org:N bundle deletion left in place")
	assert.Equal(t, "Free", got.Name)
	assert.Equal(t, "USD", got.Currency)
}

func TestComposedPlan(t *testing.T) {
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	floor, err := Floor(ctx)
	require.NoError(t, err)

	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck // rolled back unless committed

	_, err = CreateComposedTx(ctx, tx, ComposedPlan{Name: "Bad", Access: Access{Pricing: "barter"}})
	require.ErrorIs(t, err, service.ErrValidation)

	id, err := CreateComposedTx(ctx, tx, ComposedPlan{Name: "Mine", Access: Access{Pricing: PricingComposed},
		Values: map[string]string{"max_short_urls": "500", "custom_keys": "true", "api_token_ttls": "30d,never"}})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, id, FirstPlanID)

	for _, bundle := range []string{OrgDefault(id), PersonalDefault(id)} {
		e, err := ResolveIn(ctx, tx, bundle)
		require.NoError(t, err)
		assert.Equal(t, 500, e.MaxShortURLs, bundle)
		assert.True(t, e.CustomKeys, bundle)
		assert.Equal(t, "30d,never", e.APITokenTTLs, bundle)
		assert.Equal(t, floor.MaxCampaigns, e.MaxCampaigns, "unset features inherit from root")
	}
	info, err := GetPlanIn(ctx, tx, id, true)
	require.NoError(t, err)
	assert.Equal(t, "Mine", info.Name)
	assert.Equal(t, PricingComposed, info.Pricing)
	assert.Equal(t, 0, info.PriceCents, "a composed plan's price is the sum of its options, not a column")

	// update: renamed, a feature dropped goes back to inheriting, a new one is set
	require.NoError(t, UpdateComposedTx(ctx, tx, id, "Mine 2", map[string]string{"max_campaigns": "9"}))
	e, err := ResolveIn(ctx, tx, OrgDefault(id))
	require.NoError(t, err)
	assert.Equal(t, floor.MaxShortURLs, e.MaxShortURLs, "cleared → inherit")
	assert.Equal(t, floor.CustomKeys, e.CustomKeys)
	assert.Equal(t, 9, e.MaxCampaigns)
	info, err = GetPlanIn(ctx, tx, id, false)
	require.NoError(t, err)
	assert.Equal(t, "Mine 2", info.Name)

	// only composable features may be set
	err = UpdateComposedTx(ctx, tx, id, "Mine 3", map[string]string{"max_owned_organizations": "3"})
	assert.ErrorIs(t, err, service.ErrValidation)
}

func TestCustomerBundleAndPlanChange(t *testing.T) {
	ctx := context.Background()
	cust := newCustomer(t, 0)

	_, err := CustomerBundleID(ctx, service.UUID())
	assert.ErrorIs(t, err, service.ErrNotFound)

	id, err := CustomerBundleID(ctx, cust)
	require.NoError(t, err)
	t.Cleanup(func() {
		exec(t, "UPDATE customer SET entitlement_id = NULL WHERE id = $1", cust)
		exec(t, "DELETE FROM entitlement WHERE id = $1", id)
	})
	again, err := CustomerBundleID(ctx, cust)
	require.NoError(t, err)
	assert.Equal(t, id, again, "provisioned once, then reused")
	b, err := GetBundle(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, b.ParentID)
	assert.Equal(t, PersonalDefault(0), *b.ParentID)

	// pin one capability, then move to Starter: inherited fields follow the tier, the pin stays
	require.NoError(t, UpdateBundle(ctx, id, &Bundle{MaxShortURLs: ip(42)}))
	starter, err := For(ctx, 1)
	require.NoError(t, err)
	got, err := ChangeCustomerPlan(ctx, cust, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Plan)
	assert.Equal(t, starter.Name, got.Name)
	assert.Equal(t, 42, got.MaxShortURLs)
	b, err = GetBundle(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, PersonalDefault(1), *b.ParentID, "the bundle is re-parented at the new tier's personal default")

	_, err = ChangeCustomerPlan(ctx, cust, -1)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = ChangeCustomerPlan(ctx, service.UUID(), 1)
	assert.ErrorIs(t, err, service.ErrNotFound)

	// a customer that is not active is not resolved
	exec(t, "UPDATE customer SET status = 'deleted' WHERE id = $1", cust)
	_, err = ForCustomer(ctx, cust)
	assert.Error(t, err)
}

func TestOrgPlanChangeErrorsAndSetOrgPlanTx(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t, 0)

	_, err := ChangeOrgPlan(ctx, org, -1)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = ChangeOrgPlan(ctx, service.UUID(), 1)
	assert.ErrorIs(t, err, service.ErrNotFound)

	// an org without a bundle can still change plan: resolution falls back to the tier default
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	assert.ErrorIs(t, SetOrgPlanTx(ctx, tx, org, -3), service.ErrValidation)
	require.NoError(t, SetOrgPlanTx(ctx, tx, org, 2))
	require.NoError(t, tx.Commit(ctx))

	pro, err := For(ctx, 2)
	require.NoError(t, err)
	got, err := ForOrg(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, "Pro", got.Name)
	assert.Equal(t, pro.MaxShortURLs, got.MaxShortURLs)

	// an org that is not active is not found
	exec(t, "UPDATE organization SET status = 'deleted' WHERE id = $1", org)
	_, err = ForOrg(ctx, org)
	assert.Error(t, err)
	_, err = OrgBundleID(ctx, org)
	assert.ErrorIs(t, err, service.ErrNotFound)
	_, err = ForMember(ctx, org, service.UUID())
	assert.Error(t, err)
}

// MemberBundleID provisions the org's bundle as well when the org has none, and refuses non-members.
func TestMemberBundleProvisionsOrgBundle(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t, 1)
	cust := newCustomer(t, 0)
	exec(t, "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, 'member')", cust, org)

	_, err := MemberBundleID(ctx, org, service.UUID())
	assert.ErrorIs(t, err, service.ErrNotFound, "not a member")

	mem, err := MemberBundleID(ctx, org, cust)
	require.NoError(t, err)
	orgBundle, err := OrgBundleID(ctx, org)
	require.NoError(t, err)
	t.Cleanup(func() {
		exec(t, "DELETE FROM membership WHERE organization_id = $1", org)
		exec(t, "UPDATE organization SET entitlement_id = NULL WHERE id = $1", org)
		exec(t, "DELETE FROM entitlement WHERE id = $1", mem)
		exec(t, "DELETE FROM entitlement WHERE id = $1", orgBundle)
	})
	b, err := GetBundle(ctx, mem)
	require.NoError(t, err)
	require.NotNil(t, b.ParentID)
	assert.Equal(t, orgBundle, *b.ParentID, "member bundle hangs off the (new) org bundle")
	ob, err := GetBundle(ctx, orgBundle)
	require.NoError(t, err)
	assert.Equal(t, OrgDefault(1), *ob.ParentID)

	again, err := MemberBundleID(ctx, org, cust)
	require.NoError(t, err)
	assert.Equal(t, mem, again)

	// a non-member resolving in the org gets the org's own entitlements
	outsider, err := ForMember(ctx, org, service.UUID())
	require.NoError(t, err)
	starter, err := For(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, starter.MaxShortURLs, outsider.MaxShortURLs)
}

func grant(t *testing.T, org uuid.UUID, feature string, delta *int, flag *bool, kind, until string) {
	t.Helper()
	exec(t, `INSERT INTO entitlement_grant (id, org_id, feature, delta, flag, source_kind, status, valid_until)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', NULLIF($7, '')::timestamptz)`, service.UUID(), org, feature, delta, flag, kind, until)
}

// Additive grants: referral grants are clamped to the ceiling, superadmin comps are not, expired or
// inactive grants don't count, unlimited stays unlimited, flags turn features on, and a member's own
// explicit override beats the org bonus.
func TestApplyGrants(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t, 0)
	cust := newCustomer(t, 0)
	exec(t, "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, 'member')", cust, org)
	t.Cleanup(func() { exec(t, "DELETE FROM membership WHERE organization_id = $1", org) })

	base, err := ForOrg(ctx, org)
	require.NoError(t, err)
	assert.Nil(t, base.Bonus, "no grants, no bonus")
	assert.Empty(t, base.BonusFlags)

	// the referral ceiling for max_short_urls (config 'default') bounds referral grants
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	ceil := ceiling(ctx, conn)
	conn.Release()
	c, ok := ceil["max_short_urls"]
	require.True(t, ok, "the seeded referral config has a ceiling for links")
	require.Positive(t, c)

	grant(t, org, "max_short_urls", ip(c+500), nil, "referral", "")                      // clamped to c
	grant(t, org, "max_short_urls", ip(10), nil, "superadmin", "")                       // a comp: never clamped
	grant(t, org, "max_short_urls", ip(1000), nil, "superadmin", "2000-01-01T00:00:00Z") // expired
	grant(t, org, "max_landing_pages", ip(2), nil, "referral_step", "")
	grant(t, org, "custom_keys", nil, bp(true), "referral_milestone", "")
	grant(t, org, "stats_level", ip(3), nil, "superadmin", "") // not a grantable feature
	exec(t, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, status)
		VALUES ($1, $2, 'max_campaigns', 50, 'referral', 'suspended')`, service.UUID(), org)

	got, err := ForOrg(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, base.MaxShortURLs+c+10, got.MaxShortURLs)
	assert.Equal(t, base.MaxLandingPages+2, got.MaxLandingPages)
	assert.Equal(t, base.MaxCampaigns, got.MaxCampaigns, "a suspended grant doesn't count")
	assert.Equal(t, base.StatsLevel, got.StatsLevel, "only grantable features are added to")
	assert.True(t, got.CustomKeys)
	assert.Equal(t, map[string]int{"maxShortURLs": c + 10, "maxLandingPages": 2}, got.Bonus)
	assert.Equal(t, []string{"customKeys"}, got.BonusFlags)

	// For(plan) never sees grants
	free, err := For(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, base.MaxShortURLs, free.MaxShortURLs)

	// a member with an explicit limit of their own keeps it; other fields get the org bonus
	mem, err := MemberBundleID(ctx, org, cust)
	require.NoError(t, err)
	orgBundle, err := OrgBundleID(ctx, org)
	require.NoError(t, err)
	t.Cleanup(func() {
		exec(t, "UPDATE membership SET entitlement_id = NULL WHERE organization_id = $1", org)
		exec(t, "UPDATE organization SET entitlement_id = NULL WHERE id = $1", org)
		exec(t, "DELETE FROM entitlement WHERE id = $1", mem)
		exec(t, "DELETE FROM entitlement WHERE id = $1", orgBundle)
	})
	require.NoError(t, UpdateBundle(ctx, mem, &Bundle{MaxShortURLs: ip(3), CustomKeys: bp(false)}))
	m, err := ForMember(ctx, org, cust)
	require.NoError(t, err)
	assert.Equal(t, 3, m.MaxShortURLs, "the admin's restriction wins over the bonus")
	assert.False(t, m.CustomKeys)
	assert.Equal(t, base.MaxLandingPages+2, m.MaxLandingPages)
	assert.Equal(t, map[string]int{"maxLandingPages": 2}, m.Bonus)

	// an unlimited org stays unlimited (no bonus recorded on top of -1)
	require.NoError(t, UpdateBundle(ctx, orgBundle, &Bundle{MaxShortURLs: ip(-1)}))
	got, err = ForOrg(ctx, org)
	require.NoError(t, err)
	assert.True(t, Unlimited(got.MaxShortURLs))
	_, has := got.Bonus["maxShortURLs"]
	assert.False(t, has)

	// a flag already on is not reported as a bonus
	require.NoError(t, UpdateBundle(ctx, orgBundle, &Bundle{CustomKeys: bp(true)}))
	got, err = ForOrg(ctx, org)
	require.NoError(t, err)
	assert.Empty(t, got.BonusFlags)
}
