package shorturl

import (
	"context"
	"log/slog"
	"net/url"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/utm"
)

// Passthrough is a link's UTM passthrough setting (docs/UTM.md).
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
