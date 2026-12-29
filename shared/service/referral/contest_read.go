package referral

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
)

// --- public rules --------------------------------------------------------------------------------------

// ContestRulesView is what the public rules page is generated from.
type ContestRulesView struct {
	Enabled           bool         `json:"enabled"` // contests and the Referral bonus both on
	Periods           []PeriodView `json:"periods"` // periods with a contest
	Scopes            []string     `json:"scopes"`
	MaxMultiplier     float64      `json:"maxMultiplier"`
	ExcludedCountries []string     `json:"excludedCountries"`
	HoldDays          int          `json:"holdDays"`
	AutoApprove       bool         `json:"autoApprove"`
	RevocationDays    int          `json:"revocationDays"`
	// ReawardOnRevocation: a prize a revocation takes away passes to the next organization (else the place
	// stays vacant).
	ReawardOnRevocation bool          `json:"reawardOnRevocation"`
	StartsAt            *time.Time    `json:"startsAt"` // the first contest period's start (null while off)
	Since               *time.Time    `json:"-"`
	Rules               ContestConfig `json:"-"`
}

// PeriodView is one period's rules.
type PeriodView struct {
	Period       string    `json:"period"`
	Winners      int       `json:"winners"`
	Multipliers  []float64 `json:"multipliers"`
	MinQualified int       `json:"minQualified"`
}

// ContestRulesFor returns the contest rules as published.
func ContestRulesFor(ctx context.Context) (*ContestRulesView, error) {
	c, err := GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	r := c.ContestRules()
	v := &ContestRulesView{Enabled: r.Enabled && GetSettings(ctx).Enabled, Periods: []PeriodView{}, Scopes: r.Scopes, MaxMultiplier: r.MaxMultiplier,
		ExcludedCountries: r.ExcludedCountries, HoldDays: c.HoldDays, AutoApprove: r.AutoApprove, RevocationDays: int(revocationWindow / (24 * time.Hour)),
		ReawardOnRevocation: r.Reawards(), Since: r.Since, Rules: r}
	for _, p := range ContestPeriods {
		pr := r.Rules(p)
		if !pr.On() {
			continue
		}
		ms := pr.Multipliers
		if len(ms) > pr.Winners {
			ms = ms[:pr.Winners]
		}
		v.Periods = append(v.Periods, PeriodView{Period: p, Winners: pr.Winners, Multipliers: ms, MinQualified: max(pr.MinQualified, 1)})
		if r.Since != nil {
			s := firstFullPeriod(p, *r.Since)
			if v.StartsAt == nil || s.Before(*v.StartsAt) {
				v.StartsAt = &s
			}
		}
	}
	return v, nil
}

// --- the organization's own standing -------------------------------------------------------------------

// RankView is an organization's place in one contest (overall or its country).
type RankView struct {
	Country   string `json:"country,omitempty"`
	Rank      int    `json:"rank"` // 0 = no confirmed friends in the period yet
	Entries   int    `json:"entries"`
	Qualified int    `json:"qualified"`
	Gap       Gap    `json:"gap"`
}

// PeriodStanding is the organization's live standing in the running period.
type PeriodStanding struct {
	Period       string    `json:"period"`
	StartsAt     time.Time `json:"startsAt"`
	EndsAt       time.Time `json:"endsAt"`
	MinQualified int       `json:"minQualified"`
	Winners      int       `json:"winners"`
	Overall      *RankView `json:"overall"`
	Country      *RankView `json:"country"`
}

// PrizeView is one prize an organization won.
type PrizeView struct {
	ContestID  uuid.UUID  `json:"contestId"`
	Period     string     `json:"period"`
	StartsAt   time.Time  `json:"startsAt"` // the contest period it was won in
	Scope      string     `json:"scope"`
	Country    string     `json:"country,omitempty"`
	Rank       int        `json:"rank"`
	Qualified  int        `json:"qualified"`
	Multiplier float64    `json:"multiplier"`
	Status     string     `json:"status"` // pending | active | ended | revoked | rejected
	From       *time.Time `json:"from"`
	Until      *time.Time `json:"until"`
}

// Consent is how the organization may be announced.
type Consent struct {
	Announce    string `json:"announce"` // "" = not asked yet
	PersonName  string `json:"personName"`
	DisplayName string `json:"displayName"`
	PublicName  string `json:"publicName"` // what the public lists show ("" = anonymous)
	Country     string `json:"country"`
	Ask         bool   `json:"ask"` // the organization won and hasn't answered
}

// MyContest is the contest card of the Referral bonus page.
type MyContest struct {
	Enabled    bool             `json:"enabled"`
	Periods    []PeriodStanding `json:"periods"`
	Prizes     []PrizeView      `json:"prizes"`     // newest first
	Multiplier float64          `json:"multiplier"` // held now (1 = none)
	Consent    Consent          `json:"consent"`
}

// MyContestFor returns an organization's live ranks, prizes and announcement consent.
func MyContestFor(ctx context.Context, org uuid.UUID, now time.Time) (*MyContest, error) {
	c, err := GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	rules := c.ContestRules()
	out := &MyContest{Enabled: rules.Enabled && GetSettings(ctx).Enabled, Periods: []PeriodStanding{}, Prizes: []PrizeView{}, Multiplier: 1}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var orgName string
	var announce, person, nick *string
	var country string
	if err := conn.QueryRow(ctx, "SELECT name, contest_announce, contest_person_name, contest_display_name, expected_country::text FROM organization WHERE id = $1", org).
		Scan(&orgName, &announce, &person, &nick, &country); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: organization %v", service.ErrNotFound, org)
		}
		return nil, err
	}
	out.Consent = Consent{Announce: deref(announce), PersonName: deref(person), DisplayName: deref(nick), Country: trimCountry(country)}
	out.Consent.PublicName = PublicName(out.Consent.Announce, out.Consent.PersonName, orgName, out.Consent.DisplayName)

	prizes, err := prizesOf(ctx, conn, org, now)
	if err != nil {
		return nil, err
	}
	out.Prizes = prizes
	for _, p := range prizes {
		if p.Status == PrizeActive || p.Status == PrizePending {
			out.Consent.Ask = out.Consent.Announce == ""
		}
	}
	if m, _, err := activeMultiplier(ctx, conn, org, rules, now); err == nil {
		out.Multiplier = m
	}
	if !out.Enabled {
		return out, nil
	}
	currency := contestCurrency(ctx)
	for _, p := range ContestPeriods {
		pr := rules.Rules(p)
		if !pr.On() {
			continue
		}
		start, end := PeriodBounds(p, now)
		all, err := standings(ctx, conn, start, now, currency, rules)
		if err != nil {
			return nil, err
		}
		ps := PeriodStanding{Period: p, StartsAt: start, EndsAt: end, MinQualified: max(pr.MinQualified, 1), Winners: pr.Winners}
		if rules.HasScope(ScopeOverall) {
			ps.Overall = rankView(all, org, ps.MinQualified, "")
		}
		if rules.HasScope(ScopeCountry) {
			cc := out.Consent.Country
			for _, s := range all {
				if s.OrgID == org {
					cc = s.Country // frozen for this period
				}
			}
			if cc != "" && !rules.Excluded(cc) {
				ps.Country = rankView(inCountry(all, cc), org, ps.MinQualified, cc)
			}
		}
		out.Periods = append(out.Periods, ps)
	}
	return out, nil
}

func rankView(list []Standing, org uuid.UUID, minQ int, country string) *RankView {
	mine, gap := GapOf(list, org, minQ)
	v := &RankView{Country: country, Entries: len(list), Gap: gap}
	if mine != nil {
		v.Rank, v.Qualified = mine.Rank, mine.Qualified
	}
	return v
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func prizesOf(ctx context.Context, q querier, org uuid.UUID, now time.Time) ([]PrizeView, error) {
	rows, err := q.Query(ctx, `SELECT k.id, k.period, k.starts_at, k.scope, k.country::text, e.rank, e.qualified, e.prize_multiplier::float8, e.prize_status, e.prize_from, e.prize_until
		FROM referral_contest_entry e JOIN referral_contest k ON k.id = e.contest_id
		WHERE e.org_id = $1 AND e.prize_status IS NOT NULL ORDER BY k.starts_at DESC, k.period, k.scope LIMIT 50`, org)
	if err != nil {
		return nil, fmt.Errorf("failed to read contest prizes: %w", err)
	}
	defer rows.Close()
	out := []PrizeView{}
	for rows.Next() {
		var p PrizeView
		var country string
		if err := rows.Scan(&p.ContestID, &p.Period, &p.StartsAt, &p.Scope, &country, &p.Rank, &p.Qualified, &p.Multiplier, &p.Status, &p.From, &p.Until); err != nil {
			return nil, err
		}
		p.Country = trimCountry(country)
		if p.Status == PrizeActive && p.Until != nil && !p.Until.After(now) {
			p.Status = "ended"
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- consent -------------------------------------------------------------------------------------------

// ConsentInput is an admin's answer to "May we announce you as …?" and/or the opt-in public nickname.
type ConsentInput struct {
	Announce    *string `json:"announce"`    // person | organization | nickname | anonymous
	DisplayName *string `json:"displayName"` // "" clears it
}

// SetConsent stores how the organization may be announced (an admin of it; the transport checks). With
// "person", the answering admin's name is captured (refused when it looks like an email address).
func SetConsent(ctx context.Context, org, by uuid.UUID, in ConsentInput) error {
	return withTx(ctx, func(tx pgx.Tx) error {
		var announce, person, nick *string
		if err := tx.QueryRow(ctx, "SELECT contest_announce, contest_person_name, contest_display_name FROM organization WHERE id = $1 FOR UPDATE", org).
			Scan(&announce, &person, &nick); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("%w: organization %v", service.ErrNotFound, org)
			}
			return err
		}
		if in.DisplayName != nil {
			n := strings.TrimSpace(*in.DisplayName)
			switch {
			case n == "":
				nick = nil
			case len([]rune(n)) > 40:
				return fmt.Errorf("%w: the display name may have at most 40 characters", service.ErrValidation)
			case strings.Contains(n, "@"):
				return fmt.Errorf("%w: the display name can't be an email address", service.ErrValidation)
			default:
				nick = &n
			}
		}
		if in.Announce != nil {
			a := *in.Announce
			switch a {
			case AnnouncePerson:
				var name string
				if err := tx.QueryRow(ctx, "SELECT name FROM customer WHERE id = $1", by).Scan(&name); err != nil {
					return err
				}
				name = strings.TrimSpace(name)
				if name == "" || strings.Contains(name, "@") {
					return fmt.Errorf("%w: set your name in Settings first (it must not be an email address)", service.ErrValidation)
				}
				person = &name
			case AnnounceOrganization, AnnounceAnonymous:
				person = nil
			case AnnounceNickname:
				person = nil
			default:
				return fmt.Errorf("%w: announce must be person, organization, nickname or anonymous", service.ErrValidation)
			}
			announce = &a
		}
		if announce != nil && *announce == AnnounceNickname && nick == nil {
			return fmt.Errorf("%w: choose a nickname to be announced by it", service.ErrValidation)
		}
		if _, err := tx.Exec(ctx, "UPDATE organization SET contest_announce = $2, contest_person_name = $3, contest_display_name = $4, updated_at = now() WHERE id = $1",
			org, announce, person, nick); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_consent", OrgID: &org, ObjectType: "organization", ObjectID: org.String(),
			Changes: audit.Fields(map[string]any{"announce": deref(announce), "displayName": deref(nick)})})
	})
}

// --- public leaderboard --------------------------------------------------------------------------------

// PublicEntry is one row of a public list: a place, a name only with consent, counts only (no amounts,
// never an email).
type PublicEntry struct {
	Rank      int    `json:"rank"`
	Name      string `json:"name"` // "" = anonymous ("an organization from <country>")
	Country   string `json:"country"`
	Qualified int    `json:"qualified"`
}

// PastWinner is a winner of an approved contest.
type PastWinner struct {
	PublicEntry
	Period   string    `json:"period"`
	StartsAt time.Time `json:"startsAt"`
	Scope    string    `json:"scope"`
}

// Leaderboard is the public top 10 of the running period and the latest winners.
type Leaderboard struct {
	Enabled     bool          `json:"enabled"`
	Period      string        `json:"period"`
	Country     string        `json:"country,omitempty"`
	StartsAt    time.Time     `json:"startsAt"`
	EndsAt      time.Time     `json:"endsAt"`
	Top         []PublicEntry `json:"top"`
	PastWinners []PastWinner  `json:"pastWinners"`
}

type publicOrg struct {
	name, announce, person, nick, country string
}

func publicOrgs(ctx context.Context, q querier, ids []uuid.UUID) (map[uuid.UUID]publicOrg, error) {
	out := map[uuid.UUID]publicOrg{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT id, name, COALESCE(contest_announce, ''), COALESCE(contest_person_name, ''), COALESCE(contest_display_name, ''), expected_country::text
		FROM organization WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var p publicOrg
		if err := rows.Scan(&id, &p.name, &p.announce, &p.person, &p.nick, &p.country); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}

func (p publicOrg) entry(rank, qualified int, country string) PublicEntry {
	return PublicEntry{Rank: rank, Name: PublicName(p.announce, p.person, p.name, p.nick), Country: country, Qualified: qualified}
}

// LeaderboardFor returns the public lists of a period (month | year), overall or for one country.
func LeaderboardFor(ctx context.Context, period, country string, now time.Time) (*Leaderboard, error) {
	if period == "" {
		period = PeriodMonth
	}
	if period != PeriodMonth && period != PeriodYear {
		return nil, fmt.Errorf("%w: period must be month or year", service.ErrValidation)
	}
	country = strings.ToUpper(strings.TrimSpace(country))
	c, err := GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	rules := c.ContestRules()
	start, end := PeriodBounds(period, now)
	lb := &Leaderboard{Enabled: rules.Enabled && GetSettings(ctx).Enabled && rules.Rules(period).On(), Period: period, Country: country,
		StartsAt: start, EndsAt: end, Top: []PublicEntry{}, PastWinners: []PastWinner{}}
	if !lb.Enabled {
		return lb, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	all, err := standings(ctx, conn, start, now, contestCurrency(ctx), rules)
	if err != nil {
		return nil, err
	}
	list := all
	if country != "" {
		list = inCountry(all, country)
	}
	if len(list) > 10 {
		list = list[:10]
	}
	ids := []uuid.UUID{}
	for _, s := range list {
		ids = append(ids, s.OrgID)
	}
	// the latest winners of approved contests of this period kind (and scope)
	scope, cc := ScopeOverall, ""
	if country != "" {
		scope, cc = ScopeCountry, country
	}
	rows, err := conn.Query(ctx, `SELECT k.period, k.starts_at, k.scope, k.country::text, e.org_id, e.rank, e.qualified
		FROM referral_contest k JOIN referral_contest_entry e ON e.contest_id = k.id
		WHERE k.period = $1 AND k.scope = $2 AND k.country = $3 AND k.status = 'approved' AND NOT k.test AND e.prize_status IN ('active', 'pending')
		ORDER BY k.starts_at DESC, e.rank LIMIT 24`, period, scope, cc)
	if err != nil {
		return nil, err
	}
	type pw struct {
		w   PastWinner
		org uuid.UUID
	}
	past := []pw{}
	for rows.Next() {
		var x pw
		var kc string
		if err := rows.Scan(&x.w.Period, &x.w.StartsAt, &x.w.Scope, &kc, &x.org, &x.w.Rank, &x.w.Qualified); err != nil {
			rows.Close()
			return nil, err
		}
		x.w.Country = trimCountry(kc)
		past = append(past, x)
		ids = append(ids, x.org)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	orgs, err := publicOrgs(ctx, conn, ids)
	if err != nil {
		return nil, err
	}
	for _, s := range list {
		lb.Top = append(lb.Top, orgs[s.OrgID].entry(s.Rank, s.Qualified, s.Country))
	}
	for _, x := range past {
		e := orgs[x.org].entry(x.w.Rank, x.w.Qualified, x.w.Country)
		if e.Country == "" {
			e.Country = trimCountry(orgs[x.org].country)
		}
		x.w.PublicEntry = e
		lb.PastWinners = append(lb.PastWinners, x.w)
	}
	return lb, nil
}

// --- superadmin views ----------------------------------------------------------------------------------

// AdminEntry is a contest entry as a superadmin sees it (names and amounts; still no emails).
type AdminEntry struct {
	Standing
	OrgName         string     `json:"orgName"`
	PublicName      string     `json:"publicName"`
	PrizeMultiplier *float64   `json:"prizeMultiplier"`
	PrizeStatus     *string    `json:"prizeStatus"`
	PrizeFrom       *time.Time `json:"prizeFrom"`
	PrizeUntil      *time.Time `json:"prizeUntil"`
}

// AdminContest is one closed contest with its ranking.
type AdminContest struct {
	ID        uuid.UUID  `json:"id"`
	Period    string     `json:"period"`
	StartsAt  time.Time  `json:"startsAt"`
	EndsAt    time.Time  `json:"endsAt"`
	Scope     string     `json:"scope"`
	Country   string     `json:"country"`
	Status    string     `json:"status"`
	Currency  string     `json:"currency"`
	Test      bool       `json:"test"`
	ClosedAt  time.Time  `json:"closedAt"`
	DecidedAt *time.Time `json:"decidedAt"`
	// VacantPlaces: places a revocation after the close emptied, not re-awarded (the contest's rules had
	// reawardOnRevocation off).
	VacantPlaces []int        `json:"vacantPlaces"`
	Entries      []AdminEntry `json:"entries"` // the top 50
}

// AdminContests lists closed contests, newest first (status filters; "" = all).
func AdminContests(ctx context.Context, status string, limit int) ([]AdminContest, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT id, period, starts_at, ends_at, scope, country::text, status, currency, test, closed_at, decided_at, vacant_places
		FROM referral_contest WHERE ($1 = '' OR status = $1) ORDER BY starts_at DESC, period, scope, country LIMIT $2`, status, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to list contests: %w", err)
	}
	out := []AdminContest{}
	for rows.Next() {
		var k AdminContest
		var cc string
		if err := rows.Scan(&k.ID, &k.Period, &k.StartsAt, &k.EndsAt, &k.Scope, &cc, &k.Status, &k.Currency, &k.Test, &k.ClosedAt, &k.DecidedAt, &k.VacantPlaces); err != nil {
			rows.Close()
			return nil, err
		}
		k.Country = trimCountry(cc)
		k.Entries = []AdminEntry{}
		out = append(out, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		rows, err := conn.Query(ctx, `SELECT e.org_id, e.country::text, e.qualified, e.amount_minor, e.mixed, COALESCE(e.last_at, k.ends_at), e.rank, e.flags,
				e.prize_multiplier::float8, e.prize_status, e.prize_from, e.prize_until, o.name, COALESCE(o.contest_announce, ''), COALESCE(o.contest_person_name, ''), COALESCE(o.contest_display_name, '')
			FROM referral_contest_entry e JOIN referral_contest k ON k.id = e.contest_id JOIN organization o ON o.id = e.org_id
			WHERE e.contest_id = $1 ORDER BY e.rank, e.org_id LIMIT 50`, out[i].ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var e AdminEntry
			var cc, announce, person, nick string
			if err := rows.Scan(&e.OrgID, &cc, &e.Qualified, &e.AmountMinor, &e.Mixed, &e.LastAt, &e.Rank, &e.Flags, &e.PrizeMultiplier, &e.PrizeStatus, &e.PrizeFrom, &e.PrizeUntil,
				&e.OrgName, &announce, &person, &nick); err != nil {
				rows.Close()
				return nil, err
			}
			e.Country = trimCountry(cc)
			e.PublicName = PublicName(announce, person, e.OrgName, nick)
			out[i].Entries = append(out[i].Entries, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AdminStanding is the running period's live ranking (superadmin).
type AdminStanding struct {
	Period   string       `json:"period"`
	StartsAt time.Time    `json:"startsAt"`
	EndsAt   time.Time    `json:"endsAt"`
	Currency string       `json:"currency"`
	Rules    PeriodRules  `json:"rules"`
	Entries  []AdminEntry `json:"entries"` // overall ranking, the top 100, with each entry's country
}

// AdminStandingsFor returns the live ranking of the running period.
func AdminStandingsFor(ctx context.Context, period string, now time.Time) (*AdminStanding, error) {
	if period == "" {
		period = PeriodMonth
	}
	if period != PeriodMonth && period != PeriodYear {
		return nil, fmt.Errorf("%w: period must be month or year", service.ErrValidation)
	}
	c, err := GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	rules := c.ContestRules()
	start, end := PeriodBounds(period, now)
	currency := contestCurrency(ctx)
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	all, err := standings(ctx, conn, start, now, currency, rules)
	if err != nil {
		return nil, err
	}
	if len(all) > 100 {
		all = all[:100]
	}
	ids := make([]uuid.UUID, len(all))
	for i, s := range all {
		ids[i] = s.OrgID
	}
	orgs, err := publicOrgs(ctx, conn, ids)
	if err != nil {
		return nil, err
	}
	out := &AdminStanding{Period: period, StartsAt: start, EndsAt: end, Currency: currency, Rules: rules.Rules(period), Entries: []AdminEntry{}}
	for _, s := range all {
		s.Flags = countryFlags(s)
		o := orgs[s.OrgID]
		out.Entries = append(out.Entries, AdminEntry{Standing: s, OrgName: o.name, PublicName: PublicName(o.announce, o.person, o.name, o.nick)})
	}
	return out, nil
}

// --- notices -------------------------------------------------------------------------------------------

func periodLabel(period string, start time.Time) string {
	if period == PeriodYear {
		return start.UTC().Format("2006")
	}
	return start.UTC().Format("January 2006")
}

func fmtMult(m float64) string {
	s := fmt.Sprintf("%.2f", m)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s + "×"
}

// winnerText is the winner email: the prize, and where to answer the announcement question (never by email).
func winnerText(period string, start time.Time, scope, country string, rank int, m float64, until time.Time) (string, string) {
	where := "overall"
	if scope == ScopeCountry {
		where = "in " + country
	}
	subject := "You won the " + periodLabel(period, start) + " referral contest"
	body := fmt.Sprintf("Congratulations — your organization is #%d %s in the %s referral contest: %s your Referral bonus until %s.\n\n"+
		"May we announce you as a winner? Answer on the Referral bonus page in lnk.by; without your consent we never show your name.",
		rank, where, periodLabel(period, start), fmtMult(m), until.UTC().AddDate(0, 0, -1).Format("2 January 2006"))
	return subject, body
}

// FlushContestNotices emails the admins of organizations whose prize just started, and superadmins once per
// closed period whose results wait for review (best effort; a failure keeps the notice for the next run).
func FlushContestNotices(ctx context.Context) {
	conn, err := db.Get(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	type win struct {
		contest, org  uuid.UUID
		period, scope string
		country       string
		start, until  time.Time
		rank          int
		m             float64
	}
	rows, err := conn.Query(ctx, `SELECT k.id, e.org_id, k.period, k.scope, k.country::text, k.starts_at, e.prize_until, e.rank, e.prize_multiplier::float8
		FROM referral_contest_entry e JOIN referral_contest k ON k.id = e.contest_id
		WHERE e.prize_status = 'active' AND e.notified_at IS NULL AND e.prize_until IS NOT NULL LIMIT 200`)
	if err != nil {
		return
	}
	wins := []win{}
	for rows.Next() {
		var w win
		if rows.Scan(&w.contest, &w.org, &w.period, &w.scope, &w.country, &w.start, &w.until, &w.rank, &w.m) == nil {
			w.country = trimCountry(w.country)
			wins = append(wins, w)
		}
	}
	rows.Close()
	for _, w := range wins {
		emails, err := adminEmails(ctx, conn, w.org)
		if err != nil {
			continue
		}
		subject, body := winnerText(w.period, w.start, w.scope, w.country, w.rank, w.m, w.until)
		failed := false
		for _, to := range emails {
			if err := appMailer().Send(ctx, to, subject, body+"\n\nlnk.by", "<p>"+html.EscapeString(body)+"</p><p>lnk.by</p>"); err != nil {
				slog.Warn("contest notice not sent", "org", w.org, "error", err)
				failed = true
			}
		}
		if !failed {
			_, _ = conn.Exec(ctx, "UPDATE referral_contest_entry SET notified_at = now() WHERE contest_id = $1 AND org_id = $2", w.contest, w.org)
		}
	}

	// superadmins: one email per closed period with results to review
	rows, err = conn.Query(ctx, `SELECT period, starts_at, count(*) FROM referral_contest WHERE status = 'proposed' AND notified_at IS NULL GROUP BY period, starts_at`)
	if err != nil {
		return
	}
	type review struct {
		period string
		start  time.Time
		n      int
	}
	reviews := []review{}
	for rows.Next() {
		var r review
		if rows.Scan(&r.period, &r.start, &r.n) == nil {
			reviews = append(reviews, r)
		}
	}
	rows.Close()
	if len(reviews) == 0 {
		return
	}
	rows, err = conn.Query(ctx, "SELECT c.email FROM platform_role p JOIN customer c ON c.id = p.customer_id WHERE p.role = 'superadmin' AND c.status = 'active'")
	if err != nil {
		return
	}
	supers, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, r := range reviews {
		subject := periodLabel(r.period, r.start) + " referral contest results are ready for review"
		body := fmt.Sprintf("%d contest result(s) of %s wait for your review: Superadmin → Referral bonus → Contests. Prizes start when you approve them.", r.n, periodLabel(r.period, r.start))
		for _, to := range supers {
			if err := appMailer().Send(ctx, to, subject, body, "<p>"+html.EscapeString(body)+"</p>"); err != nil {
				slog.Warn("contest review notice not sent", "error", err)
			}
		}
		_, _ = conn.Exec(ctx, "UPDATE referral_contest SET notified_at = now() WHERE period = $1 AND starts_at = $2 AND status = 'proposed' AND notified_at IS NULL", r.period, r.start)
	}
}

func adminEmails(ctx context.Context, q querier, org uuid.UUID) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT c.email FROM membership m JOIN customer c ON c.id = m.customer_id
		WHERE m.organization_id = $1 AND m.role = 'admin' AND c.status = 'active' ORDER BY c.email`, org)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
