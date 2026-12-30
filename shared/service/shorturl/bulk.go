package shorturl

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
)

// Row statuses of a bulk import.
const (
	ImportOK      = "ok"      // dry run: would be created
	ImportCreated = "created" // created
	ImportExists  = "exists"  // the key already exists in this org with the same target (a retried import)
	ImportError   = "error"   // refused; Code + Reason say why
)

// Row error codes of a bulk import (stable, for API clients; Reason is the human text).
const (
	CodeInvalid      = "invalid"       // a bad cell (date, number) or a failed validation
	CodeInvalidURL   = "invalid_url"   // the target is not an absolute http(s) URL
	CodeKeyTaken     = "key_taken"     // the custom key already exists (another link)
	CodeKeyDuplicate = "key_duplicate" // the custom key appears earlier in the same file
	CodeBlocked      = "blocked"       // refused by URL risk screening
	CodePlanLimit    = "plan_limit"    // the org's (or a campaign's) plan quota is reached
	CodeForbidden    = "forbidden"     // not allowed by the plan (custom keys) or reserved by a brand
	CodeNotFound     = "not_found"     // the campaign doesn't exist in this organization
	CodeFailed       = "error"         // an unexpected failure
)

// ImportResult is the outcome of one row. Link is the created short URL (status created).
type ImportResult struct {
	Row    int       `json:"row"` // line number in the file
	Target string    `json:"target"`
	Key    string    `json:"key,omitempty"`
	Status string    `json:"status"`
	Code   string    `json:"code,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Link   *ShortURL `json:"link,omitempty"`
}

// BulkOptions says who imports and how.
type BulkOptions struct {
	OrgID  uuid.UUID  // the owning organization (required: an import always targets an org)
	UserID *uuid.UUID // the creating user (created_by metadata)
	DryRun bool       // validate every row, create nothing
	// DefaultCampaign applies to rows with an empty campaign cell (the Links view's selected campaign).
	DefaultCampaign *uuid.UUID
}

// BulkCreate imports rows through the SAME create path as POST /shorturls (prepareCreate + insert):
// URL-risk screening, reserved codes, ownership, the plan's entitlements. Rows are independent — a
// failing row is reported and skipped (partial success). Once the org-wide link quota is reached the
// remaining rows are reported as plan_limit without further checks. A dry run checks every row and
// projects the quota as if the earlier OK rows had been created, but writes nothing (flagged targets
// are still logged for review, like any screened submission).
//
// Idempotency: a custom key that already exists in this org with the same target is reported as
// "exists" (not created twice), so a retried import is harmless for rows with a key. Rows without a
// key get a fresh generated key each time.
func BulkCreate(ctx context.Context, rows []ImportRow, opts BulkOptions) ([]ImportResult, error) {
	org := opts.OrgID
	campaigns, err := orgCampaigns(ctx, org)
	if err != nil {
		return nil, err
	}
	if opts.DefaultCampaign != nil && !campaigns.has(*opts.DefaultCampaign) {
		return nil, fmt.Errorf("%w: campaign %v", service.ErrNotFound, *opts.DefaultCampaign)
	}
	existing, err := existingKeys(ctx, rows)
	if err != nil {
		return nil, err
	}

	use := &batchUsage{campaignCounts: map[uuid.UUID]int{}}
	var moderated sync.Once
	env := createEnv{use: use, moderate: func(ctx context.Context, orgID, userID *uuid.UUID, reason string) {
		moderated.Do(func() { autoModerate(ctx, orgID, userID, reason) }) // one flagged file = one strike
	}}
	prewarmScreening(ctx, rows)

	results := make([]ImportResult, 0, len(rows))
	seenKeys := map[string]int{} // key → first line (keys are case-sensitive)
	quotaErr := ""
	for _, row := range rows {
		res := ImportResult{Row: row.Line, Target: row.Target, Key: row.Key}
		fail := func(code, reason string) { res.Status, res.Code, res.Reason = ImportError, code, reason }

		su, campErr := rowShortURL(row, campaigns, opts.DefaultCampaign)
		switch {
		case row.Err != nil:
			fail(CodeInvalid, row.Err.Error())
		case campErr != nil:
			fail(CodeNotFound, campErr.Error())
		case row.Target == "":
			fail(CodeInvalidURL, "the target URL is empty")
		case !absoluteHTTPURL(row.Target):
			fail(CodeInvalidURL, "the target must be an absolute http:// or https:// URL")
		default:
			if err := su.Validate(); err != nil {
				fail(CodeInvalid, err.Error())
				break
			}
			if su.Key != "" {
				if first, dup := seenKeys[su.Key]; dup {
					fail(CodeKeyDuplicate, fmt.Sprintf("the key is already used on line %d of this file", first))
					break
				}
				seenKeys[su.Key] = row.Line
				if ex, ok := existing[su.Key]; ok {
					if ex.org != nil && *ex.org == org && ex.target == su.Target {
						res.Status, res.Reason = ImportExists, "already exists"
					} else {
						fail(CodeKeyTaken, "the key is already taken")
					}
					break
				}
			}
			if quotaErr != "" {
				fail(CodePlanLimit, quotaErr)
				break
			}
			if err := prepareCreate(ctx, su, &org, opts.UserID, env); err != nil {
				var qe *QuotaError
				if errors.As(err, &qe) && qe.OrgWide {
					quotaErr = err.Error()
				}
				fail(errorCode(err), err.Error())
				break
			}
			if opts.DryRun {
				res.Status = ImportOK
				use.accept(su)
				break
			}
			created, err := insert(ctx, su)
			if err != nil {
				if errors.Is(err, service.ErrConflict) && su.IsCustom() {
					fail(CodeKeyTaken, "already exists") // lost a race with a concurrent create
				} else {
					fail(errorCode(err), err.Error())
				}
				break
			}
			res.Status, res.Key, res.Link = ImportCreated, created.Key, created
			use.accept(created)
		}
		results = append(results, res)
	}
	return results, nil
}

// rowShortURL builds the create input of a row (what POST /shorturls would get as JSON).
func rowShortURL(row ImportRow, campaigns campaignIndex, def *uuid.UUID) (*ShortURL, error) {
	su := &ShortURL{
		Key: row.Key, Target: row.Target, ValidFrom: row.ValidFrom, ValidUntil: row.ValidUntil,
		TotalLimit: row.TotalLimit, DailyLimit: row.DailyLimit, HourlyLimit: row.HourlyLimit,
		CampaignID: def,
	}
	if row.Campaign != "" {
		id, err := campaigns.resolve(row.Campaign)
		if err != nil {
			return su, err
		}
		su.CampaignID = &id
	}
	return su, nil
}

func absoluteHTTPURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}

// errorCode classifies a create-path error for the import report.
func errorCode(err error) string {
	var qe *QuotaError
	var nw notWebTarget
	switch {
	case errors.As(err, &qe):
		return CodePlanLimit
	case errors.Is(err, service.ErrUnsafeURL):
		return CodeBlocked
	case errors.As(err, &nw): // before ErrValidation, which it wraps
		return CodeInvalidURL
	case errors.Is(err, service.ErrConflict):
		return CodeKeyTaken
	case errors.Is(err, service.ErrForbidden):
		return CodeForbidden
	case errors.Is(err, service.ErrNotFound):
		return CodeNotFound
	case errors.Is(err, service.ErrValidation), errors.Is(err, service.ErrInvalidInput):
		return CodeInvalid
	default:
		return CodeFailed
	}
}

// prewarmScreening runs the URL-risk check of every distinct target with bounded concurrency before
// the (sequential) import loop, so a paid reputation lookup per row doesn't serialize into minutes; the
// loop then hits the screener's cache. The verdicts themselves are acted on in the loop, per row.
func prewarmScreening(ctx context.Context, rows []ImportRow) {
	if !screeningEnabled() {
		return
	}
	targets := map[string]struct{}{}
	for _, r := range rows {
		if r.Err == nil && absoluteHTTPURL(r.Target) {
			targets[r.Target] = struct{}{}
		}
	}
	if len(targets) < 2 {
		return
	}
	const workers = 8
	ch := make(chan string)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for t := range ch {
				screener.Check(ctx, t)
			}
		})
	}
	for t := range targets {
		ch <- t
	}
	close(ch)
	wg.Wait()
}

// batchUsage serves the entitlement checks of one import: the entitlements and base counts are read
// once, and every accepted row (created, or OK in a dry run) is added on top.
type batchUsage struct {
	ent            *entitlement.Entitlements
	orgBase        *int
	accepted       int
	campaignBase   map[uuid.UUID]int
	campaignCounts map[uuid.UUID]int
}

func (b *batchUsage) entitlements(ctx context.Context, orgID uuid.UUID) (entitlement.Entitlements, error) {
	if b.ent == nil {
		e, err := dbUsage{}.entitlements(ctx, orgID)
		if err != nil {
			return e, err
		}
		b.ent = &e
	}
	return *b.ent, nil
}

func (b *batchUsage) orgCount(ctx context.Context, orgID uuid.UUID) (int, error) {
	if b.orgBase == nil {
		n, err := CountForOrg(ctx, orgID)
		if err != nil {
			return 0, err
		}
		b.orgBase = &n
	}
	return *b.orgBase + b.accepted, nil
}

func (b *batchUsage) campaignCount(ctx context.Context, campaignID uuid.UUID) (int, error) {
	if b.campaignBase == nil {
		b.campaignBase = map[uuid.UUID]int{}
	}
	base, ok := b.campaignBase[campaignID]
	if !ok {
		n, err := CountForCampaign(ctx, campaignID)
		if err != nil {
			return 0, err
		}
		base = n
		b.campaignBase[campaignID] = n
	}
	return base + b.campaignCounts[campaignID], nil
}

func (b *batchUsage) accept(su *ShortURL) {
	b.accepted++
	if su.CampaignID != nil {
		b.campaignCounts[*su.CampaignID]++
	}
}

// campaignIndex resolves a campaign cell — an id or a name (case-insensitive) — within the org.
type campaignIndex struct {
	byID   map[uuid.UUID]bool
	byName map[string][]uuid.UUID
}

func (ci campaignIndex) has(id uuid.UUID) bool { return ci.byID[id] }

func (ci campaignIndex) resolve(v string) (uuid.UUID, error) {
	if id, err := uuid.FromString(v); err == nil && ci.byID[id] {
		return id, nil
	}
	ids := ci.byName[strings.ToLower(v)]
	switch len(ids) {
	case 1:
		return ids[0], nil
	case 0:
		return uuid.Nil, fmt.Errorf("campaign %q not found in this organization", v)
	default:
		return uuid.Nil, fmt.Errorf("several campaigns are named %q; use the campaign id", v)
	}
}

func orgCampaigns(ctx context.Context, org uuid.UUID) (campaignIndex, error) {
	ci := campaignIndex{byID: map[uuid.UUID]bool{}, byName: map[string][]uuid.UUID{}}
	conn, err := db.Get(ctx)
	if err != nil {
		return ci, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx,
		"SELECT id, name FROM campaign WHERE organization_id = $1 AND status = 'active' AND now() BETWEEN valid_from AND valid_until", org)
	if err != nil {
		return ci, fmt.Errorf("failed to list campaigns: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return ci, err
		}
		ci.byID[id] = true
		k := strings.ToLower(strings.TrimSpace(name))
		ci.byName[k] = append(ci.byName[k], id)
	}
	return ci, rows.Err()
}

type existingKey struct {
	org    *uuid.UUID
	target string
}

// existingKeys returns the rows' custom keys that already exist (any org, any status — the key is
// the primary key), with their owner and target, so a retried import can say "exists".
func existingKeys(ctx context.Context, rows []ImportRow) (map[string]existingKey, error) {
	var keys []string
	for _, r := range rows {
		if r.Key != "" {
			keys = append(keys, r.Key)
		}
	}
	out := map[string]existingKey{}
	if len(keys) == 0 {
		return out, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rs, err := conn.Query(ctx, "SELECT key, organization_id, target FROM shorturl WHERE key = ANY($1)", keys)
	if err != nil {
		return nil, fmt.Errorf("failed to look up keys: %w", err)
	}
	defer rs.Close()
	for rs.Next() {
		var k string
		var e existingKey
		if err := rs.Scan(&k, &e.org, &e.target); err != nil {
			return nil, err
		}
		out[k] = e
	}
	return out, rs.Err()
}
