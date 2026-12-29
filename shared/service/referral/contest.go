package referral

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/settings"
)

// Contest statuses and prize statuses.
const (
	ContestProposed = "proposed"
	ContestApproved = "approved"
	ContestRejected = "rejected"

	PrizePending  = "pending"
	PrizeActive   = "active"
	PrizeRevoked  = "revoked"
	PrizeRejected = "rejected"
)

// revocationWindow: a revocation this long after a period's close still re-ranks it.
const revocationWindow = 60 * 24 * time.Hour

// countedStatuses are referrals that count once confirmed: paying friends now (active, waiting for a slot)
// and those that stopped later (suspended, ended) — the count is final once confirmed; only a revocation
// (refund, chargeback, superadmin) takes one away.
var countedStatuses = []string{StatusActive, StatusWaiting, StatusSuspended, StatusEnded}

// contestCurrency is the currency tie-break 2 compares: the platform's first billing currency.
func contestCurrency(ctx context.Context) string {
	if cs := settings.Currencies(settings.Value(ctx, settings.KeyBillingCurrencies)); len(cs) > 0 {
		return cs[0]
	}
	return "USD"
}

// standings computes every competing organization's standing for referrals confirmed in [from, to).
// Excluded: organizations not active, those a superadmin admins, those with a referral revoked by a
// superadmin in the 12 months before to, and those of excluded countries.
func standings(ctx context.Context, q querier, from, to time.Time, currency string, rules ContestConfig) ([]Standing, error) {
	rows, err := q.Query(ctx, `SELECT r.bonus_org_id,
			(array_agg(COALESCE(r.confirmed_country::text, '') ORDER BY r.confirmed_at, r.id))[1],
			count(*), COALESCE(sum(r.counted_minor) FILTER (WHERE r.currency = $3), 0),
			COALESCE(bool_or(r.currency IS DISTINCT FROM $3), false), max(r.confirmed_at),
			array_agg(DISTINCT COALESCE(po.expected_country::text, ''))
		FROM referral r
		JOIN organization o ON o.id = r.bonus_org_id AND o.status = 'active'
		LEFT JOIN organization po ON po.id = r.paying_org_id
		WHERE r.confirmed_at >= $1 AND r.confirmed_at < $2 AND r.status = ANY($4)
		  AND NOT EXISTS (SELECT 1 FROM membership m JOIN platform_role p ON p.customer_id = m.customer_id AND p.role = 'superadmin'
		                  WHERE m.organization_id = r.bonus_org_id AND m.role = 'admin')
		  AND NOT EXISTS (SELECT 1 FROM referral x WHERE x.bonus_org_id = r.bonus_org_id AND x.status = 'revoked' AND x.reason = 'superadmin'
		                  AND x.ended_at > $2::timestamptz - interval '12 months')
		GROUP BY r.bonus_org_id`, from, to, currency, countedStatuses)
	if err != nil {
		return nil, fmt.Errorf("failed to compute contest standings: %w", err)
	}
	defer rows.Close()
	out := []Standing{}
	for rows.Next() {
		var s Standing
		var country string
		if err := rows.Scan(&s.OrgID, &country, &s.Qualified, &s.AmountMinor, &s.Mixed, &s.LastAt, &s.payingCountries); err != nil {
			return nil, err
		}
		s.Country = trimCountry(country)
		if rules.Excluded(s.Country) {
			continue
		}
		s.Flags = []string{}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	Rank(out)
	return out, nil
}

func trimCountry(s string) string {
	if len(s) > 2 {
		s = s[:2]
	}
	if s == "  " || s == " " {
		return ""
	}
	return s
}

// --- closing a period ----------------------------------------------------------------------------------

// CloseDue closes every contest period that ended (UTC calendar), from the first full period after
// contests were switched on, catching up periods a stopped job missed. A closed period is never closed
// again, so running it twice (or on two instances) is safe. Returns how many periods it closed.
func CloseDue(ctx context.Context, now time.Time) (int, error) {
	c, err := GetConfig(ctx)
	if err != nil {
		return 0, err
	}
	rules := c.ContestRules()
	if !rules.Enabled || rules.Since == nil || !GetSettings(ctx).Enabled {
		return 0, nil
	}
	n := 0
	for _, p := range ContestPeriods {
		if !rules.Rules(p).On() {
			continue
		}
		start := firstFullPeriod(p, *rules.Since)
		for i := 0; i < 240; i++ {
			_, end := PeriodBounds(p, start)
			if end.After(now) {
				break
			}
			closed, err := closePeriod(ctx, p, start, end, now, false)
			if err != nil {
				return n, err
			}
			if closed {
				n++
			}
			start = end
		}
	}
	return n, nil
}

// CloseNow closes the current period now (a development aid with the fake payment provider: referrals
// confirmed so far count; the real close at the period's end then finds it closed and skips it).
func CloseNow(ctx context.Context, period string, now time.Time) error {
	if period != PeriodMonth && period != PeriodYear {
		return fmt.Errorf("%w: period must be month or year", service.ErrValidation)
	}
	c, err := GetConfig(ctx)
	if err != nil {
		return err
	}
	if !c.ContestRules().Enabled {
		return fmt.Errorf("%w: contests are off (turn them on in the Referral bonus editor)", service.ErrConflict)
	}
	start, end := PeriodBounds(period, now)
	closed, err := closePeriod(ctx, period, start, end, now, true)
	if err != nil {
		return err
	}
	if !closed {
		return fmt.Errorf("%w: this %s is already closed", service.ErrConflict, period)
	}
	FlushContestNotices(ctx)
	return nil
}

// closePeriod ranks one period and writes its contests (overall + one per country with entries) and entries
// in one transaction; false when the period was already closed.
func closePeriod(ctx context.Context, period string, start, end, now time.Time, test bool) (bool, error) {
	closed := false
	err := withTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('referral_contest_close'))"); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM referral_contest WHERE period = $1 AND starts_at = $2)", period, start).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		c, err := loadConfig(ctx, tx)
		if err != nil {
			return err
		}
		rules := c.ContestRules()
		currency := contestCurrency(ctx)
		to := end
		if test && now.Before(end) {
			to = now
		}
		all, err := standings(ctx, tx, start, to, currency, rules)
		if err != nil {
			return err
		}
		frozen, err := json.Marshal(rules)
		if err != nil {
			return err
		}
		pr := rules.Rules(period)
		write := func(scope, country string, list []Standing, prizes bool) error {
			id, err := uuid.NewV4()
			if err != nil {
				return err
			}
			winners, flagged := 0, false
			for i := range list {
				if scope == ScopeCountry {
					list[i].Flags = countryFlags(list[i])
				}
				if prizes && pr.Multiplier(list[i].Rank, list[i].Qualified) > 0 {
					winners++
					flagged = flagged || len(list[i].Flags) > 0
				}
			}
			status := ContestProposed
			if winners == 0 {
				status = ContestApproved // nothing to review
			}
			if _, err := tx.Exec(ctx, `INSERT INTO referral_contest (id, period, starts_at, ends_at, scope, country, status, config, currency, test, closed_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, id, period, start, end, scope, country, status, frozen, currency, test, now); err != nil {
				return fmt.Errorf("failed to record the contest: %w", err)
			}
			for _, s := range list {
				var m *float64
				var ps *string
				var place *int
				if x := pr.Multiplier(s.Rank, s.Qualified); prizes && x > 0 {
					q := s.Rank
					m, ps, place = &x, strp(PrizePending), &q
				}
				if _, err := tx.Exec(ctx, `INSERT INTO referral_contest_entry (contest_id, org_id, country, qualified, amount_minor, mixed, last_at, rank, flags, prize_multiplier, prize_status, prize_place)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`, id, s.OrgID, s.Country, s.Qualified, s.AmountMinor, s.Mixed, s.LastAt, s.Rank, s.Flags, m, ps, place); err != nil {
					return fmt.Errorf("failed to record a contest entry: %w", err)
				}
			}
			if err := audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_closed", ObjectType: "referral_contest", ObjectID: id.String(), Actor: systemActor,
				Changes: audit.Fields(map[string]any{"period": period, "startsAt": start.Format(time.RFC3339), "scope": scope, "country": country,
					"entries": len(list), "winners": winners, "test": test})}); err != nil {
				return err
			}
			if status == ContestProposed && rules.AutoApprove && !flagged {
				return approveTx(ctx, tx, id, nil, now)
			}
			return nil
		}
		// the overall contest is always written (it marks the period closed); it awards prizes only while
		// the overall scope is on
		if err := write(ScopeOverall, "", all, rules.HasScope(ScopeOverall)); err != nil {
			return err
		}
		if rules.HasScope(ScopeCountry) {
			for _, cc := range countriesOf(all) {
				if err := write(ScopeCountry, cc, inCountry(all, cc), true); err != nil {
					return err
				}
			}
		}
		closed = true
		return nil
	})
	return closed, err
}

// --- review --------------------------------------------------------------------------------------------

// ApproveContest starts the prizes of a proposed contest (superadmin).
func ApproveContest(ctx context.Context, id uuid.UUID, by uuid.UUID, now time.Time) error {
	err := withTx(ctx, func(tx pgx.Tx) error {
		var actor *uuid.UUID
		if by != uuid.Nil {
			actor = &by
		}
		return approveTx(ctx, tx, id, actor, now)
	})
	if err != nil {
		return err
	}
	FlushContestNotices(ctx)
	return nil
}

func lockContest(ctx context.Context, tx pgx.Tx, id uuid.UUID) (period, status string, end time.Time, err error) {
	err = tx.QueryRow(ctx, "SELECT period, status, ends_at FROM referral_contest WHERE id = $1 FOR UPDATE", id).Scan(&period, &status, &end)
	if errors.Is(err, pgx.ErrNoRows) {
		err = fmt.Errorf("%w: contest %v", service.ErrNotFound, id)
	}
	return
}

func approveTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, by *uuid.UUID, now time.Time) error {
	period, status, end, err := lockContest(ctx, tx, id)
	if err != nil {
		return err
	}
	if status != ContestProposed {
		return fmt.Errorf("%w: only proposed results can be approved (this contest is %s)", service.ErrConflict, status)
	}
	if _, err := tx.Exec(ctx, "UPDATE referral_contest SET status = 'approved', decided_by = $2, decided_at = $3 WHERE id = $1", id, by, now); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `UPDATE referral_contest_entry SET prize_status = 'active', prize_from = $2, prize_until = $3
		WHERE contest_id = $1 AND prize_status = 'pending' RETURNING org_id, prize_multiplier::float8, rank`, id, now, prizeEnd(period, end))
	if err != nil {
		return err
	}
	type won struct {
		org  uuid.UUID
		m    float64
		rank int
	}
	list := []won{}
	for rows.Next() {
		var w won
		if err := rows.Scan(&w.org, &w.m, &w.rank); err != nil {
			rows.Close()
			return err
		}
		list = append(list, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	c, err := loadConfig(ctx, tx)
	if err != nil {
		return err
	}
	for _, w := range list {
		org := w.org
		if err := audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_won", OrgID: &org, ObjectType: "referral_contest", ObjectID: id.String(),
			Actor: systemActor, Changes: audit.Fields(map[string]any{"rank": w.rank, "multiplier": w.m, "until": prizeEnd(period, end).Format(time.RFC3339)})}); err != nil {
			return err
		}
		if err := syncContestGrants(ctx, tx, org, c, now); err != nil {
			return err
		}
	}
	return audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_approved", ObjectType: "referral_contest", ObjectID: id.String(),
		Changes: audit.Fields(map[string]any{"winners": len(list)})})
}

// RejectContest voids a proposed contest's prizes (superadmin): nobody wins it.
func RejectContest(ctx context.Context, id uuid.UUID, by uuid.UUID, now time.Time) error {
	return withTx(ctx, func(tx pgx.Tx) error {
		_, status, _, err := lockContest(ctx, tx, id)
		if err != nil {
			return err
		}
		if status != ContestProposed {
			return fmt.Errorf("%w: only proposed results can be rejected (revoke a prize of approved results instead)", service.ErrConflict)
		}
		var actor any
		if by != uuid.Nil {
			actor = by
		}
		if _, err := tx.Exec(ctx, "UPDATE referral_contest SET status = 'rejected', decided_by = $2, decided_at = $3 WHERE id = $1", id, actor, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE referral_contest_entry SET prize_status = 'rejected' WHERE contest_id = $1 AND prize_status = 'pending'", id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_rejected", ObjectType: "referral_contest", ObjectID: id.String()})
	})
}

// RevokePrize takes one winner's prize away (superadmin), pending or running.
func RevokePrize(ctx context.Context, id, org uuid.UUID, now time.Time) error {
	return withTx(ctx, func(tx pgx.Tx) error {
		if _, _, _, err := lockContest(ctx, tx, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "UPDATE referral_contest_entry SET prize_status = 'revoked' WHERE contest_id = $1 AND org_id = $2 AND prize_status IN ('pending', 'active')", id, org)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: this organization has no prize in this contest", service.ErrConflict)
		}
		c, err := loadConfig(ctx, tx)
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_prize_revoked", OrgID: &org, ObjectType: "referral_contest", ObjectID: id.String()}); err != nil {
			return err
		}
		return syncContestGrants(ctx, tx, org, c, now)
	})
}

// --- revocations after the close -----------------------------------------------------------------------

// contestOnRevokedTx re-ranks the closed contests a revoked referral counted in, if they closed within the
// revocation window: a winner who no longer wins loses the prize; with re-award on (the contest's frozen
// reawardOnRevocation) the entry that now wins gets it (pending while the results are proposed, running when
// approved), with re-award off the place stays vacant. Manually revoked prizes stay revoked.
func contestOnRevokedTx(ctx context.Context, tx pgx.Tx, r *Referral, now time.Time) error {
	if r.BonusOrgID == nil {
		return nil
	}
	var at *time.Time
	if err := tx.QueryRow(ctx, "SELECT confirmed_at FROM referral WHERE id = $1", r.ID).Scan(&at); err != nil || at == nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT k.id FROM referral_contest k
		WHERE k.starts_at <= $1 AND k.ends_at > $1 AND k.status IN ('proposed', 'approved') AND k.closed_at > $3
		  AND EXISTS (SELECT 1 FROM referral_contest_entry e WHERE e.contest_id = k.id AND e.org_id = $2)
		ORDER BY k.starts_at, k.scope, k.country`, *at, *r.BonusOrgID, now.Add(-revocationWindow))
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := rerankTx(ctx, tx, id, now); err != nil {
			return fmt.Errorf("failed to re-rank contest %v: %w", id, err)
		}
	}
	return nil
}

type oldPrize struct {
	rank   int
	place  *int // the place the prize was awarded for (nil: the rank)
	m      *float64
	status *string
	from   *time.Time
	until  *time.Time
	notify *time.Time
}

func (p oldPrize) placeOr() int {
	if p.place != nil {
		return *p.place
	}
	return p.rank
}

// rerankTx recomputes a closed contest from the referrals that still count, with its frozen rules. With
// re-award off nobody gains from a re-rank: an entry without a prize doesn't get one and a remaining winner
// keeps the worse of its awarded and its new place. A place whose prize was held before and isn't any more is
// recorded in vacant_places (with re-award on that happens only when nobody else qualifies for it).
func rerankTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	var period, scope, country, status, currency string
	var start, end, closedAt time.Time
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT period, starts_at, ends_at, scope, country, status, config, currency, closed_at
		FROM referral_contest WHERE id = $1 FOR UPDATE`, id).Scan(&period, &start, &end, &scope, &country, &status, &raw, &currency, &closedAt); err != nil {
		return err
	}
	var rules ContestConfig
	if err := json.Unmarshal(raw, &rules); err != nil {
		return err
	}
	to := end
	if closedAt.Before(end) {
		to = closedAt // closed early (test)
	}
	all, err := standings(ctx, tx, start, to, currency, rules)
	if err != nil {
		return err
	}
	list := all
	prizes := rules.HasScope(ScopeOverall)
	if scope == ScopeCountry {
		list, prizes = inCountry(all, trimCountry(country)), true
		for i := range list {
			list[i].Flags = countryFlags(list[i])
		}
	}
	old := map[uuid.UUID]oldPrize{}
	rows, err := tx.Query(ctx, "SELECT org_id, rank, prize_place, prize_multiplier::float8, prize_status, prize_from, prize_until, notified_at FROM referral_contest_entry WHERE contest_id = $1", id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var org uuid.UUID
		var p oldPrize
		if err := rows.Scan(&org, &p.rank, &p.place, &p.m, &p.status, &p.from, &p.until, &p.notify); err != nil {
			rows.Close()
			return err
		}
		old[org] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM referral_contest_entry WHERE contest_id = $1", id); err != nil {
		return err
	}
	pr := rules.Rules(period)
	reaward := rules.Reawards()
	holds := func(p oldPrize) bool {
		return p.status != nil && (*p.status == PrizeActive || *p.status == PrizePending)
	}
	affected := map[uuid.UUID]bool{}
	heldBefore := map[int]bool{}
	for org, p := range old {
		if holds(p) {
			affected[org] = true
			heldBefore[p.placeOr()] = true
		}
	}
	heldAfter := map[int]bool{}
	insert := func(s Standing, m *float64, ps *string, place *int, from, until, notified *time.Time) error {
		_, err := tx.Exec(ctx, `INSERT INTO referral_contest_entry (contest_id, org_id, country, qualified, amount_minor, mixed, last_at, rank, flags,
				prize_multiplier, prize_status, prize_place, prize_from, prize_until, notified_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`, id, s.OrgID, s.Country, s.Qualified, s.AmountMinor, s.Mixed, s.LastAt,
			s.Rank, s.Flags, m, ps, place, from, until, notified)
		return err
	}
	for _, s := range list {
		p := old[s.OrgID]
		x := 0.0
		if prizes {
			x = pr.Multiplier(s.Rank, s.Qualified)
		}
		var m *float64
		var ps *string
		var place *int
		from, until, notified := p.from, p.until, p.notify
		switch {
		case p.status != nil && (*p.status == PrizeRevoked || *p.status == PrizeRejected):
			m, ps, place = p.m, p.status, p.place // a decision stays
		case x > 0 && holds(p):
			q := s.Rank
			if !reaward {
				// without re-award nobody gains: a remaining winner keeps the worse of its awarded and its new place
				q = max(q, p.placeOr())
				x = pr.Multiplier(q, s.Qualified)
			}
			m, ps, place = &x, p.status, &q // still a winner (maybe another place)
		case x > 0 && !reaward:
			// the place a winner lost stays vacant: nobody else gets the prize
		case x > 0 && status == ContestApproved:
			pu := prizeEnd(period, end)
			q := s.Rank
			m, ps, place, from, until, notified = &x, strp(PrizeActive), &q, &now, &pu, nil // re-awarded
			affected[s.OrgID] = true
		case x > 0:
			q := s.Rank
			m, ps, place = &x, strp(PrizePending), &q
		case holds(p):
			m, ps, place = p.m, strp(PrizeRevoked), p.place // no longer a winner
		}
		if ps != nil && (*ps == PrizeActive || *ps == PrizePending) && place != nil {
			heldAfter[*place] = true
		}
		if err := insert(s, m, ps, place, from, until, notified); err != nil {
			return err
		}
		delete(old, s.OrgID)
	}
	// prize holders (and decided prizes) left without any counted friend stay in the results, last, with 0
	last := len(list) + 1
	for org, p := range old {
		if p.status == nil {
			continue
		}
		ps := p.status
		if holds(p) {
			ps = strp(PrizeRevoked)
		}
		if err := insert(Standing{OrgID: org, Rank: last, Flags: []string{}}, p.m, ps, p.place, p.from, p.until, p.notify); err != nil {
			return err
		}
	}
	vacated := []int{}
	for q := range heldBefore {
		if !heldAfter[q] {
			vacated = append(vacated, q)
		}
	}
	slices.Sort(vacated)
	if len(vacated) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE referral_contest SET vacant_places = ARRAY(SELECT DISTINCT x FROM unnest(vacant_places || $2::int[]) x ORDER BY x)
			WHERE id = $1`, id, vacated); err != nil {
			return fmt.Errorf("failed to record the vacant places: %w", err)
		}
	}
	c, err := loadConfig(ctx, tx)
	if err != nil {
		return err
	}
	changes := map[string]any{"entries": len(list), "dropped": len(old), "reaward": reaward}
	if len(vacated) > 0 {
		changes["vacated"] = vacated
	}
	if err := audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_reranked", ObjectType: "referral_contest", ObjectID: id.String(), Actor: systemActor,
		Changes: audit.Fields(changes)}); err != nil {
		return err
	}
	for org := range affected {
		if err := syncContestGrants(ctx, tx, org, c, now); err != nil {
			return err
		}
	}
	return nil
}

// --- the prize grants ----------------------------------------------------------------------------------

// activeMultiplier is the contest multiplier an organization holds at now (1 = none) and when the earliest
// of its running prizes ends.
func activeMultiplier(ctx context.Context, q querier, org uuid.UUID, rules ContestConfig, now time.Time) (float64, *time.Time, error) {
	rows, err := q.Query(ctx, `SELECT k.period, max(e.prize_multiplier)::float8, min(e.prize_until)
		FROM referral_contest_entry e JOIN referral_contest k ON k.id = e.contest_id
		WHERE e.org_id = $1 AND e.prize_status = 'active' AND e.prize_from <= $2 AND e.prize_until > $2
		GROUP BY k.period`, org, now)
	if err != nil {
		return 1, nil, err
	}
	defer rows.Close()
	best := map[string]float64{}
	var until *time.Time
	for rows.Next() {
		var p string
		var m float64
		var u time.Time
		if err := rows.Scan(&p, &m, &u); err != nil {
			return 1, nil, err
		}
		best[p] = m
		if until == nil || u.Before(*until) {
			uu := u
			until = &uu
		}
	}
	if err := rows.Err(); err != nil {
		return 1, nil, err
	}
	if len(best) == 0 {
		return 1, nil, nil
	}
	return rules.Stack(best[PeriodMonth], best[PeriodYear]), until, nil
}

// syncContestGrants makes an organization's 'referral_contest' grants equal floor(Σ its rate-based referral
// grants × (multiplier − 1)) per feature, valid until its earliest running prize ends (the job re-syncs after
// that, so a remaining prize carries on). Milestones, per-friends steps and the step bonus are not multiplied.
func syncContestGrants(ctx context.Context, tx pgx.Tx, org uuid.UUID, c Config, now time.Time) error {
	m, until, err := activeMultiplier(ctx, tx, org, c.ContestRules(), now)
	if err != nil {
		return err
	}
	deltas := map[string]int{}
	if k := mult100(m) - 100; k > 0 {
		rows, err := tx.Query(ctx, "SELECT feature, SUM(delta) FROM entitlement_grant WHERE org_id = $1 AND source_kind = 'referral' AND status = 'active' GROUP BY feature", org)
		if err != nil {
			return err
		}
		for rows.Next() {
			var f string
			var sum int64
			if err := rows.Scan(&f, &sum); err != nil {
				rows.Close()
				return err
			}
			if n := sum * k / 100; n > 0 {
				deltas[f] = int(n)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	before := map[string]int{}
	same := true
	rows, err := tx.Query(ctx, `SELECT feature, delta, valid_until FROM entitlement_grant
		WHERE org_id = $1 AND source_kind = 'referral_contest' AND status = 'active' AND (valid_until IS NULL OR valid_until > $2)`, org, now)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f string
		var d int
		var vu *time.Time
		if err := rows.Scan(&f, &d, &vu); err != nil {
			rows.Close()
			return err
		}
		before[f] = d
		if (vu == nil) != (until == nil) || (vu != nil && until != nil && !vu.Equal(*until)) {
			same = false
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if same && equalDeltas(before, deltas) {
		return nil
	}
	for _, f := range RateFeatures {
		if d := deltas[f]; d > 0 {
			id, err := uuid.NewV4()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, status, valid_until)
				VALUES ($1, $2, $3, $4, 'referral_contest', 'active', $5)
				ON CONFLICT (org_id, feature) WHERE source_kind = 'referral_contest'
				DO UPDATE SET delta = EXCLUDED.delta, status = 'active', valid_until = EXCLUDED.valid_until, updated_at = now()`, id, org, f, d, until); err != nil {
				return fmt.Errorf("failed to grant the contest prize: %w", err)
			}
		} else if _, err := tx.Exec(ctx, "UPDATE entitlement_grant SET status = 'ended', updated_at = now() WHERE org_id = $1 AND feature = $2 AND source_kind = 'referral_contest' AND status = 'active'", org, f); err != nil {
			return err
		}
	}
	return audit.Record(ctx, tx, audit.Entry{Action: "referral.contest_bonus_changed", OrgID: &org, ObjectType: "entitlement_grant", ObjectID: "referral_contest", Actor: systemActor,
		Changes: audit.Fields(map[string]any{"before": before, "after": deltas, "multiplier": m})})
}

// syncAllContestGrants re-syncs every organization holding a contest grant or a running prize (prizes that
// ended, a monthly prize ending under a yearly one); one transaction each, failures logged.
func syncAllContestGrants(ctx context.Context, now time.Time) {
	conn, err := db.Get(ctx)
	if err != nil {
		return
	}
	// Read every row before the connection goes back to the pool: releasing a connection with an unread
	// result destroys it, and the rows then fail (or not, depending on timing).
	rows, err := conn.Query(ctx, `SELECT org_id FROM entitlement_grant WHERE source_kind = 'referral_contest' AND status = 'active'
		UNION SELECT org_id FROM referral_contest_entry WHERE prize_status = 'active' AND prize_until > $1`, now)
	var orgs []uuid.UUID
	if err == nil {
		orgs, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	}
	conn.Release()
	if err != nil {
		slog.Warn("referral contests: failed to list prize holders", "error", err)
		return
	}
	for _, org := range orgs {
		err := withTx(ctx, func(tx pgx.Tx) error {
			c, err := loadConfig(ctx, tx)
			if err != nil {
				return err
			}
			return syncContestGrants(ctx, tx, org, c, now)
		})
		if err != nil {
			slog.Warn("referral contests: failed to re-sync a prize", "org", org, "error", err)
		}
	}
}

// runContests is the contests' part of the referral job: close ended periods, re-sync prizes, send notices.
func runContests(ctx context.Context, now time.Time) {
	if n, err := CloseDue(ctx, now); err != nil {
		slog.Warn("referral contests: closing failed", "error", err, "closed", n)
	} else if n > 0 {
		slog.Info("referral contests closed", "periods", n)
	}
	syncAllContestGrants(ctx, now)
	FlushContestNotices(ctx)
}
