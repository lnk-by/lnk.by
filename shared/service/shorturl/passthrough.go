package shorturl

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/botua"
	"github.com/lnk.by/shared/service/clickid"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/utm"
)

// Passthrough is a link's inherit/on/off setting: UTM passthrough (docs/UTM.md) and conversion tracking
// (docs/CONVERSIONS.md).
type Passthrough string

const (
	PassthroughInherit Passthrough = "inherit" // follow the organization's default
	PassthroughOn      Passthrough = "on"
	PassthroughOff     Passthrough = "off"
)

// valid accepts the three settings, and "" (omitted: inherit on create, unchanged on update).
func (p Passthrough) valid() bool {
	switch p {
	case "", PassthroughInherit, PassthroughOn, PassthroughOff:
		return true
	}
	return false
}

// ForwardsParams reports whether clicks on this link forward their UTM parameters: the link's own
// setting, else its organization's default, else off. Only meaningful on a link read through
// RetrieveSQL, RetrieveValidSQL or ListSQL (which resolve the org default).
func (u *ShortURL) ForwardsParams() bool {
	return u.forwardParams
}

// WithForwardedParams returns dest (where this click is about to be sent) with the click's utm_*
// parameters, and the translation of a QR scan's qr=<ref>, merged in — when the link forwards them
// (see ForwardsParams). Target values win; signed and non-http targets are left alone (utm.Merge).
// The qr ref is checked against this link's registered QR codes only when the click carries one.
func (u *ShortURL) WithForwardedParams(ctx context.Context, dest string, query url.Values) string {
	if !u.forwardParams || len(query) == 0 {
		return dest
	}
	params := utm.Params(query, func(ref string) bool { return HasQRRef(ctx, u.Key, ref) })
	return utm.Merge(dest, params)
}

// HasQRRef reports whether ref is one of the link's registered QR codes. A lookup failure counts as
// unknown (the click then gets utm_medium=qr without a source), so the redirect never fails on it.
func HasQRRef(ctx context.Context, key, ref string) bool {
	if !ValidQRRef(ref) {
		return false
	}
	conn, err := db.Get(ctx)
	if err != nil {
		slog.Warn("qr ref lookup: no DB connection", "error", err)
		return false
	}
	defer conn.Release()
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM qr_code WHERE key = $1 AND ref = $2)", key, ref).Scan(&ok); err != nil {
		slog.Warn("qr ref lookup failed", "key", key, "error", err)
		return false
	}
	return ok
}

// TracksConversions reports whether clicks on this link carry a click id to the target (lnk_cid, docs/
// CONVERSIONS.md): the link's own setting, else its organization's default, else off. Resolved by the read
// queries (RetrieveSQL, RetrieveValidSQL, ListSQL), so the redirect needs no extra lookup.
func (u *ShortURL) TracksConversions() bool {
	return u.tracksConversions
}

// WithClickID returns dest with lnk_cid=<id> added through the same merge as UTM passthrough: only http(s)
// and site-relative targets, never a signed URL, never over a value the target already has. ok reports
// whether the id was added; when it wasn't, the click shouldn't store the id either.
func WithClickID(dest string, id int64) (string, bool) {
	enc := clickid.Format(id)
	if enc == "" {
		return dest, false
	}
	out := utm.Merge(dest, url.Values{clickid.Param: {enc}})
	return out, out != dest
}

// WithConversionClickID adds a fresh click id (lnk_cid) to dest when this link tracks conversions, and returns
// the id the click row should store (0 = none). No id for a bot (botua.IsBot, the click's own bot flag), for a
// landing-page link (the page's onward button doesn't carry it yet: docs/CONVERSIONS.md, "Limitations"), or
// when the target can't take a parameter (signed, non-http). Pure and DB-free: the redirect stays one lookup.
func (u *ShortURL) WithConversionClickID(dest, userAgent string, now time.Time) (string, int64) {
	if !u.tracksConversions || u.LandingPageID != nil || botua.IsBot(userAgent) {
		return dest, 0
	}
	id := clickid.New(now)
	out, ok := WithClickID(dest, id)
	if !ok {
		return dest, 0
	}
	return out, id
}

// ErrConversionsNotInPlan is the refusal for turning conversion tracking on without the plan's
// conversionsMonthly allowance.
func ErrConversionsNotInPlan(plan int) error {
	return fmt.Errorf("%w: conversion tracking is not available on plan %d", service.ErrForbidden, plan)
}

// CheckConversionsAllowed refuses (403) when the organization's plan has no conversion tracking.
func CheckConversionsAllowed(ctx context.Context, orgID *uuid.UUID) error {
	if orgID == nil {
		return fmt.Errorf("%w: conversion tracking needs an organization", service.ErrForbidden)
	}
	ent, err := entitlement.ForOrg(ctx, *orgID)
	if err != nil {
		return err
	}
	if ent.ConversionsMonthly == 0 {
		return ErrConversionsNotInPlan(ent.Plan)
	}
	return nil
}
