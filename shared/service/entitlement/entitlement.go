// Package entitlement maps an organization's numeric plan level to the concrete
// capabilities it unlocks. Plans are numeric and ordered — 0 = free, higher = more
// entitled — so new tiers can be added by appending to the ladder without touching
// callers. The plan level is stored on the organization; what each level grants lives
// here in code (billing/Stripe wiring is intentionally out of scope for now).
package entitlement

// Entitlements describes what one plan level allows. Numeric limits use -1 for
// "unlimited".
type Entitlements struct {
	Plan         int  `json:"plan"`         // the plan level these entitlements are for
	MaxShortURLs int  `json:"maxShortURLs"` // max active short URLs per org; -1 = unlimited
	CustomKeys   bool `json:"customKeys"`   // may choose a custom short code
}

// ladder is the ordered entitlement table, indexed by plan level. Index 0 is the free
// tier. A plan at or above the top of the ladder gets the top tier, so an organization
// whose stored plan exceeds the known tiers is never under-served.
var ladder = []Entitlements{
	{MaxShortURLs: 25, CustomKeys: false},   // 0 — free
	{MaxShortURLs: 500, CustomKeys: true},   // 1 — starter
	{MaxShortURLs: 10000, CustomKeys: true}, // 2 — pro
	{MaxShortURLs: -1, CustomKeys: true},    // 3 — enterprise (unlimited)
}

// For returns the entitlements for a plan level, clamping out-of-range levels into the
// ladder. The returned Plan echoes the requested level (not the clamped index).
func For(plan int) Entitlements {
	i := plan
	if i < 0 {
		i = 0
	}
	if i >= len(ladder) {
		i = len(ladder) - 1
	}
	e := ladder[i]
	e.Plan = plan
	return e
}

// Unlimited reports whether a numeric limit (e.g. MaxShortURLs) means "no limit".
func Unlimited(limit int) bool {
	return limit < 0
}
