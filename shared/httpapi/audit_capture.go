package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/authz"
	"github.com/lnk.by/shared/service/audit"
)

// The audit log's two layers in the HTTP API (docs/AUDIT.md):
//
//  1. Automatic: auditRequestMiddleware records every mutating request (POST/PUT/PATCH/DELETE) of a signed-in
//     caller on an API route — actor, route template, object id from the path, status, request id. Never a
//     body. Public high-volume routes (redirects, form submissions, sign-in, webhooks) are skipped.
//  2. Explicit: auditSpecs name the important actions (link.updated, member.added, plan.changed, …). For those,
//     auditExplicitMiddleware snapshots the object before and after (through the GET route that reads it, the
//     "twin") and records one readable entry with the changed fields. A request that recorded an explicit
//     entry gets no automatic one — unless it failed, then the automatic layer records the failure.

const requestIDHeader = "X-Request-Id"

type internalKey struct{}

// isInternal reports a twin read issued by the audit layer (not logged, not audited).
func isInternal(c *gin.Context) bool { return c.Request.Context().Value(internalKey{}) != nil }

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

func newRequestID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// auditRequestMiddleware runs first: it assigns the request id (kept from X-Request-Id when well-formed),
// attaches the audit state to the context, and after the handler writes the automatic entry.
func auditRequestMiddleware(c *gin.Context) {
	if isInternal(c) {
		c.Next()
		return
	}
	rid := c.GetHeader(requestIDHeader)
	if !requestIDPattern.MatchString(rid) {
		rid = newRequestID()
	}
	c.Header(requestIDHeader, rid)
	r := &audit.Request{IP: c.ClientIP(), UserAgent: c.Request.UserAgent(), RequestID: rid}
	if route := c.FullPath(); route != "" {
		r.Route = c.Request.Method + " " + route
	}
	c.Request = c.Request.WithContext(audit.WithRequest(c.Request.Context(), r))
	c.Next()
	recordAutomatic(c, r)
}

// skipAutomatic lists routes the automatic layer ignores: public high-volume traffic, sign-in (recorded
// explicitly as auth.* events), provider webhooks and read-only POSTs.
var skipAutomatic = []string{
	"/go/", "/landingpages/:id/submit", "/auth/", "/dev/login", "/billing/webhook/", "/billing/quote",
	"/page-preview", "/billing/fake/checkouts/", "/inbox/:id/read", "/inbox/read-all", "/assistant/ask",
	"/track/", // conversions: high-volume machine traffic, recorded in conversion_event itself
}

func skipsAutomatic(route string) bool {
	for _, p := range skipAutomatic {
		if route == strings.TrimSuffix(p, "/") || strings.HasPrefix(route, p) {
			return true
		}
	}
	return false
}

func mutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// pathIDParams are the route params that name an object, most specific first. Never :token (a secret).
var pathIDParams = []struct{ param, objectType string }{
	{"cid", "user"}, {"ref", "qr_code"}, {"plan", "plan"}, {"feature", "feature"}, {"key", "setting"}, {"provider", "identity"}, {"id", ""}, {"orgId", "organization"},
}

func recordAutomatic(c *gin.Context, r *audit.Request) {
	if !mutating(c.Request.Method) {
		return
	}
	route := c.FullPath()
	if route == "" || skipsAutomatic(route) {
		return
	}
	status := c.Writer.Status()
	if r.Explicit() > 0 && status < http.StatusBadRequest {
		return
	}
	actor := r.Actor()
	if actor.UserID == nil {
		return // only signed-in callers; anonymous traffic is public and high-volume
	}
	e := audit.Entry{
		Automatic:  true,
		Action:     "api." + strings.ToLower(c.Request.Method),
		Route:      c.Request.Method + " " + route,
		HTTPStatus: status,
		Result:     audit.ResultSuccess,
		ObjectType: objectTypeOf(route),
	}
	if status >= http.StatusBadRequest {
		e.Result = audit.ResultFailure
	}
	for _, p := range pathIDParams {
		if v := c.Param(p.param); v != "" {
			e.ObjectID = v
			if p.objectType != "" {
				e.ObjectType = p.objectType
			}
			break
		}
	}
	e.OrgID = requestOrg(c)
	audit.Log(context.WithoutCancel(c.Request.Context()), e)
}

// objectTypeOf derives an object type from a route's first segment: /shorturls/:id → link.
func objectTypeOf(route string) string {
	seg := strings.Split(strings.TrimPrefix(route, "/"), "/")[0]
	switch seg {
	case "shorturls":
		return "link"
	case "landingpages":
		return "page"
	case "customers":
		return "user"
	case "apitokens":
		return "api_token"
	case "admin":
		return "moderation"
	}
	return strings.TrimSuffix(strings.ReplaceAll(seg, "-", "_"), "s")
}

// requestOrg is the organization a request acts in: the one in the path (/organizations/:id/…), else the
// active org when the caller is a member of it or a superadmin.
func requestOrg(c *gin.Context) *uuid.UUID {
	if strings.HasPrefix(c.FullPath(), "/organizations/:id") {
		if id, err := uuid.FromString(c.Param("id")); err == nil {
			return &id
		}
	}
	ac := authzOf(c)
	if ac.OrgID != nil && (ac.HasActiveOrg() || ac.IsSuperadmin()) {
		return ac.OrgID
	}
	return nil
}

// setAuditActor records who is acting, once authorization is resolved.
func setAuditActor(c *gin.Context, ac *authz.Context) {
	r := audit.RequestFrom(c.Request.Context())
	if r == nil || isInternal(c) {
		return
	}
	p := ac.Principal
	if p.IsAnonymous() {
		r.SetActor(audit.Actor{Kind: audit.ActorAnonymous})
		return
	}
	a := audit.Actor{Kind: audit.ActorUser, UserID: p.UserID(), Email: p.Email, Superadmin: ac.IsSuperadmin()}
	if ac.HasActiveOrg() {
		a.MemberOf = ac.OrgID
	}
	if tok := apiTokenOf(c); tok != nil {
		id := tok.TokenID
		a.Kind, a.TokenID, a.TokenName, a.Superadmin = audit.ActorAPIToken, &id, tok.Name, false
	}
	r.SetActor(a)
}

// ---- explicit entries ----------------------------------------------------------------------------------

type specKind int

const (
	kindUpdate specKind = iota // before and after through the twin
	kindCreate                 // after from the response
	kindDelete                 // before through the twin
	kindAct                    // an action: before/after through the twin when there is one, else the response
)

// auditSpec describes the explicit entry of one route.
type auditSpec struct {
	action     string
	objectType string
	kind       specKind
	twin       string                                                    // GET route (":param" filled from this request) returning the object's state
	pick       func(c *gin.Context, v any) map[string]any                // picks the object out of a twin that returns a list
	idParam    string                                                    // route param holding the object id ("id" by default; "-" = none)
	id         func(c *gin.Context, before, after map[string]any) string // computes the object id instead
	body       []string                                                  // request fields recorded as the action's parameters
	platform   bool                                                      // a platform-level entry (no organization)
	opts       []audit.DiffOption                                        // marks fields as secret / omitted / skipped
	dynamic    func(c *gin.Context, resp map[string]any) string          // the action, decided after the fact
	self       bool                                                      // the object is the actor (accepting an invitation)
}

var landingPageOpts = []audit.DiffOption{audit.Omit("configuration"), audit.Skip("url")}

func byField(field, param string) func(*gin.Context, any) map[string]any {
	return func(c *gin.Context, v any) map[string]any {
		want := c.Param(param)
		for _, x := range listOf(v) {
			if m, ok := x.(map[string]any); ok && fmt.Sprint(m[field]) == want {
				return m
			}
		}
		return nil
	}
}

// allByField collects every item of the list matching the param (e.g. a plan's prices per currency).
func allByField(field, param, as string) func(*gin.Context, any) map[string]any {
	return func(c *gin.Context, v any) map[string]any {
		want := c.Param(param)
		var out []any
		for _, x := range listOf(v) {
			if m, ok := x.(map[string]any); ok && fmt.Sprint(m[field]) == want {
				out = append(out, m)
			}
		}
		return map[string]any{as: out}
	}
}

// listOf unwraps a list, or a list held in an object's single list field ({"tokens": [...]}).
func listOf(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case map[string]any:
		for _, x := range t {
			if l, ok := x.([]any); ok {
				return l
			}
		}
	}
	return nil
}

// tokenRef identifies an invitation in the log without its (secret) token.
func tokenRef(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return "inv:" + hex.EncodeToString(sum[:8])
}

func fromParamToken(c *gin.Context, _, _ map[string]any) string { return tokenRef(c.Param("token")) }

func fromRespToken(_ *gin.Context, _, after map[string]any) string {
	s, _ := after["token"].(string)
	return tokenRef(s)
}

func superadminInviteAction(_ *gin.Context, resp map[string]any) string {
	if resp["status"] == "granted" {
		return "superadmin.granted"
	}
	return "superadmin.invited"
}

func memberRemovedAction(c *gin.Context, _ map[string]any) string {
	if c.Param("cid") == principalOf(c).ID.String() {
		return "member.left"
	}
	return "member.removed"
}

var orgPlanSkip = []audit.DiffOption{audit.Skip("blockedAttempts")}

// providerRulesOpts: the rules change; the providers' status and the live flag are context.
var providerRulesOpts = []audit.DiffOption{audit.Skip("providers"), audit.Skip("live")}

// auditSpecs: the actions recorded explicitly, by "METHOD route".
var auditSpecs = map[string]auditSpec{
	// organizations
	"POST /organizations":                         {action: "org.created", objectType: "organization", kind: kindCreate},
	"PUT /organizations/:id":                      {action: "org.updated", objectType: "organization", twin: "/organizations/:id", opts: orgPlanSkip},
	"PUT /organizations/:id/status":               {action: "org.status_changed", objectType: "organization", twin: "/admin/organizations", pick: byField("id", "id"), opts: orgPlanSkip},
	"PUT /organizations/:id/plan":                 {action: "plan.changed", objectType: "organization", twin: "/organizations/:id/entitlements"},
	"PUT /organizations/:id/expected-country":     {action: "org.settings_changed", objectType: "organization", twin: "/organizations/:id/expected-country"},
	"PUT /organizations/:id/entitlement-override": {action: "org.entitlements_changed", objectType: "organization", twin: "/organizations/:id/entitlement-override"},
	"POST /organizations/:id/move-content":        {action: "org.content_moved", objectType: "organization", kind: kindAct, body: []string{"targetOrgId", "newOrgName"}},
	// DELETE /organizations/:id is recorded inside the deleting transaction (tenant.DeleteCascade: org.deleted).

	// members and invitations
	"PUT /organizations/:id/members/:cid/entitlement-override": {action: "member.entitlements_changed", objectType: "user", idParam: "cid", twin: "/organizations/:id/members/:cid/entitlement-override"},
	"PATCH /organizations/:id/members/:cid":                    {action: "member.role_changed", objectType: "user", idParam: "cid", twin: "/organizations/:id/members", pick: byField("customerId", "cid")},
	"DELETE /organizations/:id/members/:cid":                   {action: "member.removed", dynamic: memberRemovedAction, objectType: "user", idParam: "cid", kind: kindDelete, twin: "/organizations/:id/members", pick: byField("customerId", "cid")},
	"POST /invitations":                                        {action: "member.invited", objectType: "invitation", kind: kindCreate, body: []string{"email", "role"}, id: fromRespToken},
	"POST /invitations/:token/send":                            {action: "member.invite_sent", objectType: "invitation", kind: kindAct, twin: "/invitations", pick: byField("token", "token"), id: fromParamToken},
	"DELETE /invitations/:token":                               {action: "member.invite_canceled", objectType: "invitation", kind: kindDelete, twin: "/invitations", pick: byField("token", "token"), id: fromParamToken},
	"POST /invitations/accept":                                 {action: "member.added", objectType: "user", kind: kindAct, self: true},

	// superadmins
	"POST /superadmin-invites":             {action: "superadmin.invited", dynamic: superadminInviteAction, objectType: "user", kind: kindCreate, body: []string{"email"}, platform: true, id: fromRespToken},
	"POST /superadmin-invites/:token/send": {action: "superadmin.invite_sent", objectType: "invitation", kind: kindAct, platform: true, twin: "/superadmin-invites", pick: byField("token", "token"), id: fromParamToken},
	"DELETE /superadmin-invites/:token":    {action: "superadmin.invite_canceled", objectType: "invitation", kind: kindDelete, platform: true, twin: "/superadmin-invites", pick: byField("token", "token"), id: fromParamToken},
	"POST /superadmin-invites/accept":      {action: "superadmin.granted", objectType: "user", kind: kindAct, platform: true, self: true},
	"DELETE /superadmins/:cid":             {action: "superadmin.revoked", objectType: "user", idParam: "cid", kind: kindDelete, platform: true, twin: "/superadmins", pick: byField("customerId", "cid")},

	// user accounts and capability bundles
	"POST /customers":                         {action: "user.created", objectType: "user", kind: kindCreate, platform: true},
	"PUT /customers/:id":                      {action: "user.updated", objectType: "user", twin: "/customers/:id", platform: true, opts: orgPlanSkip},
	"DELETE /customers/:id":                   {action: "user.deleted", objectType: "user", kind: kindDelete, twin: "/customers/:id", platform: true},
	"PUT /customers/:id/status":               {action: "user.status_changed", objectType: "user", twin: "/admin/users", pick: byField("id", "id"), platform: true, opts: orgPlanSkip},
	"PUT /customers/:id/entitlement-override": {action: "user.entitlements_changed", objectType: "user", twin: "/customers/:id/entitlement-override", platform: true},
	"PUT /customers/:id/plan":                 {action: "user.plan_changed", objectType: "user", twin: "/customers/:id/entitlements", platform: true},
	"PUT /entitlements/:id":                   {action: "entitlement.bundle_changed", objectType: "entitlement_bundle", twin: "/entitlements/:id", platform: true},

	// plans, prices, billing
	"POST /plans":                            {action: "plan.created", objectType: "plan", kind: kindCreate, platform: true, id: fieldID("plan")},
	"PUT /plans/:plan":                       {action: "plan.updated", objectType: "plan", idParam: "plan", twin: "/plans", pick: byField("plan", "plan"), platform: true},
	"DELETE /plans/:plan":                    {action: "plan.deleted", objectType: "plan", idParam: "plan", kind: kindDelete, twin: "/plans", pick: byField("plan", "plan"), platform: true},
	"PUT /plans/:plan/prices":                {action: "plan.prices_changed", objectType: "plan", idParam: "plan", twin: "/billing/plan-prices", pick: allByField("plan", "plan", "prices"), platform: true},
	"PUT /plans/:plan/access":                {action: "plan.access_changed", objectType: "plan", idParam: "plan", twin: "/plans", pick: byField("plan", "plan"), platform: true},
	"POST /billing/plans":                    {action: "plan.created", objectType: "plan", kind: kindCreate, id: fieldID("plan")},
	"PUT /billing/plans/:plan":               {action: "plan.updated", objectType: "plan", idParam: "plan", twin: "/billing/plans/:plan/composition"},
	"DELETE /billing/plans/:plan":            {action: "plan.deleted", objectType: "plan", idParam: "plan", kind: kindDelete, twin: "/billing/plans/:plan/composition"},
	"PUT /billing/features/:feature/options": {action: "billing.feature_prices_changed", objectType: "feature", idParam: "feature", twin: "/billing/features", pick: byField("feature", "feature"), platform: true},
	"PUT /billing/settings":                  {action: "billing.settings_changed", objectType: "billing_settings", idParam: "-", twin: "/billing/settings", platform: true},
	"PUT /billing/provider-rules":            {action: "billing.provider_rules_changed", objectType: "billing_settings", idParam: "-", twin: "/billing/provider-rules", platform: true, opts: providerRulesOpts},
	"POST /billing/checkout":                 {action: "subscription.checkout", objectType: "subscription", idParam: "-", kind: kindAct, twin: "/billing/subscription", body: []string{"plan", "currency", "period"}},
	"POST /billing/subscription/cancel":      {action: "subscription.canceled", objectType: "subscription", idParam: "-", kind: kindAct, twin: "/billing/subscription"},
	"POST /billing/subscription/resume":      {action: "subscription.resumed", objectType: "subscription", idParam: "-", kind: kindAct, twin: "/billing/subscription"},

	// platform settings
	"PUT /settings/:key": {action: "setting.changed", objectType: "setting", idParam: "key", twin: "/settings", pick: byField("key", "key"), platform: true},

	// API tokens (the token itself is never recorded)
	"POST /apitokens":       {action: "api_token.created", objectType: "api_token", kind: kindCreate},
	"DELETE /apitokens/:id": {action: "api_token.revoked", objectType: "api_token", kind: kindDelete, twin: "/apitokens", pick: byField("id", "id")},

	// links and QR codes
	"POST /shorturls":                    {action: "link.created", objectType: "link", kind: kindCreate, id: fieldID("key")},
	"PUT /shorturls/:id":                 {action: "link.updated", objectType: "link", twin: "/shorturls/:id"},
	"DELETE /shorturls/:id":              {action: "link.deleted", objectType: "link", kind: kindDelete, twin: "/shorturls/:id"},
	"POST /shorturls/claim":              {action: "link.claimed", objectType: "link", idParam: "-", kind: kindAct, body: []string{"keys"}},
	"POST /shorturls/campaign":           {action: "link.moved", objectType: "link", idParam: "-", kind: kindAct, body: []string{"keys", "campaignId"}},
	"PUT /shorturls/:id/landingpage":     {action: "link.page_changed", objectType: "link", twin: "/shorturls/:id"},
	"PUT /shorturls/:id/router":          {action: "link.router_changed", objectType: "link", twin: "/shorturls/:id"},
	"PUT /shorturls/:id/qr":              {action: "qr.design_changed", objectType: "link", twin: "/shorturls/:id/qr"},
	"POST /shorturls/:id/qrcodes":        {action: "qr.created", objectType: "qr_code", kind: kindCreate, id: qrID},
	"PUT /shorturls/:id/qrcodes/:ref":    {action: "qr.updated", objectType: "qr_code", twin: "/shorturls/:id/qrcodes", pick: byField("ref", "ref"), id: qrID},
	"DELETE /shorturls/:id/qrcodes/:ref": {action: "qr.deleted", objectType: "qr_code", kind: kindDelete, twin: "/shorturls/:id/qrcodes", pick: byField("ref", "ref"), id: qrID},

	// campaigns, landing pages, routers
	"POST /campaigns":              {action: "campaign.created", objectType: "campaign", kind: kindCreate},
	"PUT /campaigns/:id":           {action: "campaign.updated", objectType: "campaign", twin: "/campaigns/:id"},
	"DELETE /campaigns/:id":        {action: "campaign.deleted", objectType: "campaign", kind: kindDelete, twin: "/campaigns/:id"},
	"POST /landingpages":           {action: "page.created", objectType: "page", kind: kindCreate, opts: landingPageOpts},
	"PUT /landingpages/:id":        {action: "page.updated", objectType: "page", twin: "/landingpages/:id", opts: landingPageOpts},
	"DELETE /landingpages/:id":     {action: "page.deleted", objectType: "page", kind: kindDelete, twin: "/landingpages/:id", opts: landingPageOpts},
	"PUT /landingpages/:id/router": {action: "page.router_changed", objectType: "page", twin: "/landingpages/:id", opts: landingPageOpts},
	"POST /routers":                {action: "router.created", objectType: "router", kind: kindCreate},
	"PUT /routers/:id":             {action: "router.updated", objectType: "router", twin: "/routers/:id"},
	"DELETE /routers/:id":          {action: "router.deleted", objectType: "router", kind: kindDelete, twin: "/routers/:id"},

	// brand protection and moderation
	"POST /protections":             {action: "protection.requested", objectType: "protection", kind: kindCreate},
	"DELETE /protections/:id":       {action: "protection.deleted", objectType: "protection", kind: kindDelete, twin: "/protections", pick: byField("id", "id")},
	"POST /protections/:id/approve": {action: "protection.approved", objectType: "protection", kind: kindAct, twin: "/admin/protections", pick: byField("id", "id")},
	"POST /protections/:id/reject":  {action: "protection.rejected", objectType: "protection", kind: kindAct, twin: "/admin/protections", pick: byField("id", "id")},
	"POST /admin/blocked/:id/allow": {action: "moderation.allowed", objectType: "blocked_attempt", kind: kindAct, twin: "/admin/blocked", pick: byField("id", "id"), platform: true},
	"POST /admin/blocked/:id/block": {action: "moderation.blocked", objectType: "blocked_attempt", kind: kindAct, twin: "/admin/blocked", pick: byField("id", "id"), platform: true},

	// linked sign-in methods
	"DELETE /auth/identities/:provider": {action: "auth.identity_unlinked", objectType: "user", kind: kindAct, platform: true, self: true, body: nil},
	"POST /auth/extension-token":        {action: "auth.extension_token_created", objectType: "user", kind: kindAct, platform: true, self: true},
}

func fieldID(field string) func(*gin.Context, map[string]any, map[string]any) string {
	return func(_ *gin.Context, before, after map[string]any) string {
		for _, m := range []map[string]any{after, before} {
			if v, ok := m[field]; ok && v != nil {
				return fmt.Sprint(v)
			}
		}
		return ""
	}
}

// qrID is "<link key>/<ref>".
func qrID(c *gin.Context, before, after map[string]any) string {
	ref := c.Param("ref")
	if ref == "" {
		ref, _ = after["ref"].(string)
	}
	return c.Param("id") + "/" + ref
}

// captureWriter keeps a copy of the response (up to a cap) for the explicit entry.
type captureWriter struct {
	gin.ResponseWriter
	buf bytes.Buffer
}

const captureCap = 1 << 20

func (w *captureWriter) Write(b []byte) (int, error) {
	if w.buf.Len()+len(b) <= captureCap {
		w.buf.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *captureWriter) WriteString(s string) (int, error) {
	if w.buf.Len()+len(s) <= captureCap {
		w.buf.WriteString(s)
	}
	return w.ResponseWriter.WriteString(s)
}

// auditExplicit returns the middleware that records the explicit entry of a route in auditSpecs (after
// authorization). It reads objects' state through the router's own GET routes.
func auditExplicit(router *gin.Engine) gin.HandlerFunc {
	return func(c *gin.Context) { auditExplicitEntry(c, router) }
}

func auditExplicitEntry(c *gin.Context, router *gin.Engine) {
	if isInternal(c) || !mutating(c.Request.Method) {
		c.Next()
		return
	}
	spec, ok := auditSpecs[c.Request.Method+" "+c.FullPath()]
	if !ok || principalOf(c).IsAnonymous() {
		c.Next()
		return
	}
	params := requestParams(c, spec.body)
	var before map[string]any
	if spec.twin != "" && spec.kind != kindCreate {
		before = twinState(c, router, spec)
	}
	cw := &captureWriter{ResponseWriter: c.Writer}
	c.Writer = cw
	c.Next()
	c.Writer = cw.ResponseWriter
	if status := c.Writer.Status(); status < 200 || status >= 300 {
		return // the automatic layer records the failure
	}
	var resp map[string]any
	_ = json.Unmarshal(cw.buf.Bytes(), &resp)

	var after map[string]any
	switch {
	case spec.kind == kindDelete:
	case spec.twin != "" && spec.kind != kindCreate:
		after = twinState(c, router, spec)
		if after == nil && spec.kind == kindAct {
			after = resp
		}
	default:
		after = resp
	}
	for k, v := range params {
		if after == nil {
			after = map[string]any{}
		}
		if _, exists := after[k]; !exists {
			after[k] = v
		}
	}

	e := audit.Entry{Action: spec.action, ObjectType: spec.objectType}
	if spec.dynamic != nil {
		e.Action = spec.dynamic(c, resp)
	}
	switch {
	case spec.id != nil:
		e.ObjectID = spec.id(c, before, after)
	case spec.self:
		e.ObjectID = principalOf(c).ID.String()
		e.ObjectLabel = principalOf(c).Email
	case spec.idParam == "-":
	case spec.idParam != "":
		e.ObjectID = c.Param(spec.idParam)
	case c.Param("id") != "":
		e.ObjectID = c.Param("id")
	default:
		e.ObjectID = fieldID("id")(c, before, after)
	}
	if e.ObjectLabel == "" {
		e.ObjectLabel = labelOf(after, before)
	}
	if !spec.platform {
		e.OrgID = entityOrg(c, before, after, resp)
	}
	opts := spec.opts
	if secret, _ := firstOf(after, before)["secret"].(bool); secret {
		opts = append(append([]audit.DiffOption{}, opts...), audit.Secret("value", "default"))
	}
	var b any
	if before != nil {
		b = before
	}
	switch spec.kind {
	case kindCreate:
		e.Changes = audit.Diff(nil, after, opts...)
	case kindDelete:
		e.Changes = audit.Diff(b, nil, opts...)
	default:
		if before == nil && after != nil {
			e.Changes = audit.Fields(after, opts...)
		} else {
			e.Changes = audit.Diff(b, after, opts...)
		}
	}
	e.HTTPStatus = c.Writer.Status()
	audit.Log(context.WithoutCancel(c.Request.Context()), e)
}

func firstOf(ms ...map[string]any) map[string]any {
	for _, m := range ms {
		if m != nil {
			return m
		}
	}
	return map[string]any{}
}

// requestParams reads the named fields of a JSON request body (and puts the body back for the handler).
func requestParams(c *gin.Context, fields []string) map[string]any {
	if len(fields) == 0 || c.Request.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 4<<20))
	if err != nil {
		return nil
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	var all map[string]any
	if json.Unmarshal(raw, &all) != nil {
		return nil
	}
	out := map[string]any{}
	for _, f := range fields {
		if v, ok := all[f]; ok && !audit.IsSecret(f) {
			out[f] = v
		}
	}
	return out
}

// labelOf picks a human-readable name for the object.
func labelOf(ms ...map[string]any) string {
	for _, m := range ms {
		for _, k := range []string{"name", "key", "email", "title", "label", "value", "prefix"} {
			if s, ok := m[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// entityOrg is the organization an entry belongs to: the object's own organizationId, else the request's.
func entityOrg(c *gin.Context, ms ...map[string]any) *uuid.UUID {
	for _, m := range ms {
		for _, k := range []string{"organizationId", "orgId"} {
			if s, ok := m[k].(string); ok {
				if id, err := uuid.FromString(s); err == nil {
					return &id
				}
			}
		}
	}
	return requestOrg(c)
}

var routeParam = regexp.MustCompile(`:([A-Za-z]+)`)

// twinState reads the object's current state through its GET route, with the caller's own credentials (so
// it sees exactly what the caller may see). Nil when it can't be read.
func twinState(c *gin.Context, router *gin.Engine, spec auditSpec) map[string]any {
	path := routeParam.ReplaceAllStringFunc(spec.twin, func(m string) string {
		return url.PathEscape(c.Param(m[1:]))
	})
	ctx := context.WithValue(context.WithoutCancel(c.Request.Context()), internalKey{}, true)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil
	}
	for _, h := range []string{authorizationHeader, orgIDHeader, "X-API-Key", "Cookie"} {
		if v := c.GetHeader(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.RemoteAddr = c.Request.RemoteAddr
	w := &twinWriter{header: http.Header{}, status: http.StatusOK}
	router.ServeHTTP(w, req)
	if w.status != http.StatusOK {
		return nil
	}
	var v any
	if json.Unmarshal(w.body.Bytes(), &v) != nil {
		return nil
	}
	if spec.pick != nil {
		return spec.pick(c, v)
	}
	m, _ := v.(map[string]any)
	return m
}

// twinWriter is a minimal in-memory http.ResponseWriter for twin reads.
type twinWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (w *twinWriter) Header() http.Header         { return w.header }
func (w *twinWriter) Write(b []byte) (int, error) { return w.body.Write(b) }
func (w *twinWriter) WriteHeader(s int)           { w.status = s }
