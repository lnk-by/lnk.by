package httpapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/campaign"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/shorturl"
)

// Notifications (docs/NOTIFICATIONS.md). The /notifications routes call only the notify package: any
// member of the organization reads subscriptions, the delivery log and previews; org admins create,
// change, delete, test and retry. Producers below publish events after the change that caused them.

func registerNotificationRoutes(router *gin.Engine) {
	g := router.Group("/notifications")
	member := func(h func(c *gin.Context, org uuid.UUID)) gin.HandlerFunc {
		return func(c *gin.Context) {
			if org, ok := notificationOrg(c); ok {
				h(c, org)
			}
		}
	}
	admin := func(h func(c *gin.Context, org uuid.UUID)) gin.HandlerFunc {
		return func(c *gin.Context) {
			org, ok := notificationOrg(c)
			if !ok {
				return
			}
			if !authzOf(c).IsOrgAdmin() {
				abort(c, http.StatusForbidden, "organization admin required")
				return
			}
			h(c, org)
		}
	}
	g.GET("/presets", func(c *gin.Context) {
		if requireUser(c) {
			respond(c, http.StatusOK, gin.H{"presets": notify.Presets(), "prelude": notify.Prelude()}, nil)
		}
	})
	g.GET("/event-types", func(c *gin.Context) {
		if requireUser(c) {
			respond(c, http.StatusOK, gin.H{"eventTypes": notify.EventTypeInfos(), "specVersion": notify.SpecVersion}, nil)
		}
	})
	g.POST("/preview", member(previewNotification))
	g.GET("/subscriptions", member(listNotificationSubscriptions))
	g.POST("/subscriptions", admin(createNotificationSubscription))
	g.GET("/subscriptions/:id", member(func(c *gin.Context, org uuid.UUID) {
		if id, ok := parseUUIDParam(c, "id"); ok {
			v, err := notify.GetSubscription(c.Request.Context(), org, id)
			respond(c, http.StatusOK, v, err)
		}
	}))
	g.PUT("/subscriptions/:id", admin(updateNotificationSubscription))
	g.DELETE("/subscriptions/:id", admin(func(c *gin.Context, org uuid.UUID) {
		if id, ok := parseUUIDParam(c, "id"); ok {
			respond(c, http.StatusNoContent, nil, notify.DeleteSubscription(c.Request.Context(), org, id))
		}
	}))
	g.POST("/subscriptions/:id/rotate-secret", admin(func(c *gin.Context, org uuid.UUID) {
		if id, ok := parseUUIDParam(c, "id"); ok {
			secret, err := notify.RotateSecret(c.Request.Context(), org, id)
			respond(c, http.StatusOK, gin.H{"secret": secret}, err)
		}
	}))
	g.POST("/subscriptions/:id/test", admin(func(c *gin.Context, org uuid.UUID) {
		if id, ok := parseUUIDParam(c, "id"); ok {
			d, err := notify.SendTest(c.Request.Context(), org, id)
			respond(c, http.StatusOK, d, err)
		}
	}))
	g.GET("/subscriptions/:id/deliveries", member(listNotificationDeliveries))
	g.GET("/deliveries/:id", member(func(c *gin.Context, org uuid.UUID) {
		if id, ok := parseUUIDParam(c, "id"); ok {
			d, err := notify.GetDelivery(c.Request.Context(), org, id)
			respond(c, http.StatusOK, d, err)
		}
	}))
	g.POST("/deliveries/:id/retry", admin(func(c *gin.Context, org uuid.UUID) {
		if id, ok := parseUUIDParam(c, "id"); ok {
			d, err := notify.RetryDelivery(c.Request.Context(), org, id)
			respond(c, http.StatusOK, d, err)
		}
	}))
}

// notificationOrg is the active organization of a notifications request (it must have one).
func notificationOrg(c *gin.Context) (uuid.UUID, bool) {
	if !requireActiveOrg(c) {
		return uuid.Nil, false
	}
	org := authzOf(c).OwnerOrg()
	if org == nil {
		abort(c, http.StatusBadRequest, "select an organization ("+orgIDHeader+")")
		return uuid.Nil, false
	}
	return *org, true
}

func readJSON(c *gin.Context, v any) bool {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(raw, v)
	}
	if err != nil {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: %v", service.ErrInvalidInput, err))
		return false
	}
	return true
}

type notificationList struct {
	Subscriptions []notify.Subscription `json:"subscriptions"`
	Used          int                   `json:"used"`
	Limit         int                   `json:"limit"` // the plan's maxNotificationSubscriptions; -1 = unlimited
}

func listNotificationSubscriptions(c *gin.Context, org uuid.UUID) {
	subs, err := notify.ListSubscriptions(c.Request.Context(), org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ent, err := entitlement.ForOrg(c.Request.Context(), org)
	respond(c, http.StatusOK, notificationList{Subscriptions: subs, Used: len(subs), Limit: ent.MaxNotificationSubscriptions}, err)
}

func createNotificationSubscription(c *gin.Context, org uuid.UUID) {
	var in notify.SubscriptionInput
	if !readJSON(c, &in) {
		return
	}
	if err := enforceOrgLimit(c.Request.Context(), &org, func(e entitlement.Entitlements) int { return e.MaxNotificationSubscriptions },
		notify.CountSubscriptions, "notification subscription"); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	v, err := notify.CreateSubscription(c.Request.Context(), org, principalOf(c).UserID(), in)
	respond(c, http.StatusCreated, v, err)
}

func updateNotificationSubscription(c *gin.Context, org uuid.UUID) {
	id, ok := parseUUIDParam(c, "id")
	if !ok {
		return
	}
	var in notify.SubscriptionInput
	if !readJSON(c, &in) {
		return
	}
	v, err := notify.UpdateSubscription(c.Request.Context(), org, id, in)
	respond(c, http.StatusOK, v, err)
}

func listNotificationDeliveries(c *gin.Context, org uuid.UUID) {
	id, ok := parseUUIDParam(c, "id")
	if !ok {
		return
	}
	limit, err := parseQueryInt(c, "limit", 50)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	before, ok := parseBefore(c)
	if !ok {
		return
	}
	ds, err := notify.ListDeliveries(c.Request.Context(), org, id, c.Query("status"), before, limit)
	respond(c, http.StatusOK, gin.H{"deliveries": ds}, err)
}

func parseBefore(c *gin.Context) (*time.Time, bool) {
	v := c.Query("before")
	if v == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: before must be an RFC 3339 time", service.ErrInvalidInput))
		return nil, false
	}
	return &t, true
}

func previewNotification(c *gin.Context, _ uuid.UUID) {
	var in notify.PreviewInput
	if !readJSON(c, &in) {
		return
	}
	res, err := notify.Preview(c.Request.Context(), in)
	respond(c, http.StatusOK, res, err)
}

// ---- producers: links -------------------------------------------------------------------------------

// linkSnapshot is a short link as the notification payload shows it.
func linkSnapshot(c *gin.Context, su *shorturl.ShortURL) notify.Link {
	l := notify.Link{Key: su.Key, ShortURL: shortURLBase(c) + "/" + su.Key, Target: su.Destination()}
	if su.CampaignID != nil {
		l.CampaignID = su.CampaignID.String()
		if cmp, err := service.Retrieve(c.Request.Context(), campaign.RetrieveSQL, su.CampaignID.String(), nil,
			func(x *campaign.Campaign) (*campaign.Campaign, error) { return x, nil }); err == nil {
			l.CampaignName = cmp.Name
		}
	}
	if su.LandingPageID != nil {
		l.LandingPageID = su.LandingPageID.String()
	}
	if su.RouterID != nil {
		l.RouterID = su.RouterID.String()
	}
	if !su.ValidFrom.IsZero() {
		t := su.ValidFrom.UTC()
		l.ValidFrom = &t
	}
	if !su.ValidUntil.IsZero() {
		t := su.ValidUntil.UTC()
		l.ValidUntil = &t
	}
	l.TotalLimit, l.DailyLimit, l.HourlyLimit = limitOrZero(su.TotalLimit), limitOrZero(su.DailyLimit), limitOrZero(su.HourlyLimit)
	return l
}

// limitOrZero shows "no limit" (stored as MaxInt32) as 0.
func limitOrZero(n int) int {
	if n <= 0 || n >= 1<<31-1 {
		return 0
	}
	return n
}

func actorOf(c *gin.Context) *notify.Actor {
	p := principalOf(c)
	if p.IsAnonymous() {
		return nil
	}
	return &notify.Actor{ID: p.ID.String(), Email: p.Email}
}

// publishLinkEvent publishes link.created / link.updated / link.deleted after the change. A failure is
// logged and never fails the request (the change is done). prev is the link before an update.
func publishLinkEvent(c *gin.Context, typ string, su, prev *shorturl.ShortURL) {
	if su == nil || su.OrganizationID == nil {
		return // a guest link belongs to no organization
	}
	data := notify.LinkData{Link: linkSnapshot(c, su), Actor: actorOf(c)}
	if prev != nil {
		p := linkSnapshot(c, prev)
		data.Previous = &p
	}
	e, err := notify.NewEvent(typ, *su.OrganizationID, "/shorturls/"+su.Key, data)
	if err == nil {
		err = notify.Publish(context.WithoutCancel(c.Request.Context()), e)
	}
	if err != nil {
		slog.Warn("failed to publish a link event", "type", typ, "key", su.Key, "error", err)
	}
}

// ---- producers: form submissions --------------------------------------------------------------------

// submitPageForm receives a form-template page's submission (public: visitors submit). Every submission
// is stored with the page and published as form.submitted, in one transaction. When the page configures
// a Submit URL and its organization's plan includes form relay, the answers are also relayed there by
// the notification worker, with retries, encoded as before (form-encoded, JSON or GET query). The
// visitor gets the thank-you page whether or not the relay target is up.
func submitPageForm(c *gin.Context) {
	if err := c.Request.ParseForm(); err != nil {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: could not read form", service.ErrInvalidInput))
		return
	}
	ctx := c.Request.Context()
	p, err := service.Retrieve(ctx, landingpage.RetrieveSQL, c.Param("id"), nil, identityPage)
	if err != nil {
		slog.Info("form submission to an unknown page", "pageId", c.Param("id"))
		c.Data(http.StatusNotFound, "text/html; charset=utf-8", []byte(formErrorHTML))
		return
	}
	orgID, _ := p.Owner()
	fields := landingpage.CleanFields(c.Request.PostForm)
	sub := &landingpage.Submission{PageID: p.ID, Fields: fields}

	var opts []notify.Option
	if action, _ := p.Configuration["action"].(string); strings.TrimSpace(action) != "" && orgID != nil {
		// Form relay (forwarding to an external URL) is a plan feature; without it the answers are only stored.
		if ent, err := entitlement.ForOrg(ctx, *orgID); err == nil && ent.FormRelay {
			method, _ := p.Configuration["method"].(string)
			headers, _ := p.Configuration["headers"].(string)
			opts = append(opts, notify.WithFormRelay(action, method, headers))
		} else {
			slog.Info("form relay not entitled; storing only", "pageId", p.ID)
		}
	}

	err = func() error {
		conn, err := db.Get(ctx)
		if err != nil {
			return err
		}
		defer conn.Release()
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		var ev notify.Event
		if orgID != nil {
			eventID := uuid.Must(uuid.NewV4())
			sub.EventID = &eventID
		}
		if err := landingpage.StoreSubmission(ctx, tx, sub, orgID); err != nil {
			return err
		}
		if orgID != nil {
			ev, err = notify.NewEvent(notify.TypeFormSubmitted, *orgID, "/landingpages/"+p.ID.String(), notify.FormData{
				Page:       notify.Page{ID: p.ID.String(), Name: p.Name, URL: pageURLOf(c, p)},
				Submission: notify.Submission{ID: sub.ID.String(), SubmittedAt: sub.CreatedAt.UTC(), Fields: fields},
			})
			if err != nil {
				return err
			}
			ev.ID = sub.EventID.String()
			if err := notify.PublishTx(ctx, tx, ev, opts...); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}()
	if err != nil {
		slog.Error("failed to store a form submission", "pageId", p.ID, "error", err)
		c.Data(http.StatusInternalServerError, "text/html; charset=utf-8", []byte(formErrorHTML))
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(formThanksHTML))
}

// pageURLOf is the public URL of a page: where the form was posted from (Referer, without its query),
// else this server's baked-page path.
func pageURLOf(c *gin.Context, p *landingpage.LandingPage) string {
	if ref, err := url.Parse(c.Request.Referer()); err == nil && (ref.Scheme == "https" || ref.Scheme == "http") && ref.Host != "" {
		ref.RawQuery, ref.Fragment = "", ""
		return ref.String()
	}
	return strings.TrimSuffix(shortURLBase(c), "/go") + landingpage.BakedURL(p.ID)
}

// formPage returns the org-scoped page of a submissions request.
func formPage(c *gin.Context) (*landingpage.LandingPage, bool) {
	p, err := service.Retrieve(c.Request.Context(), landingpage.RetrieveSQL, c.Param("id"), authzOf(c).OrgScope(), identityPage)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return nil, false
	}
	return p, true
}

// submissionView is a stored submission with its relay delivery state.
type submissionView struct {
	landingpage.Submission
	Relay *notify.RelayState `json:"relay,omitempty"`
}

// listPageSubmissions: GET /landingpages/:id/submissions[?before=&limit=][&format=csv]
func listPageSubmissions(c *gin.Context) {
	p, ok := formPage(c)
	if !ok {
		return
	}
	before, ok := parseBefore(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if c.Query("format") == "csv" {
		exportPageSubmissions(c, p)
		return
	}
	limit, err := parseQueryInt(c, "limit", 100)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	subs, total, err := landingpage.ListSubmissions(ctx, p.ID, authzOf(c).OrgScope(), before, limit)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	out := make([]submissionView, len(subs))
	var ids []uuid.UUID
	for i, s := range subs {
		out[i].Submission = s
		if s.EventID != nil {
			ids = append(ids, *s.EventID)
		}
	}
	if orgID, _ := p.Owner(); orgID != nil && len(ids) > 0 {
		if st, err := notify.RelayStatus(ctx, *orgID, ids); err == nil {
			for i := range out {
				if out[i].EventID != nil {
					if r, ok := st[out[i].EventID.String()]; ok {
						out[i].Relay = &r
					}
				}
			}
		}
	}
	respond(c, http.StatusOK, gin.H{"submissions": out, "total": total}, nil)
}

// exportPageSubmissions writes every submission of a page as CSV: submitted_at, then one column per
// field name (sorted), repeated values joined with "; ".
func exportPageSubmissions(c *gin.Context, p *landingpage.LandingPage) {
	ctx := c.Request.Context()
	var all []landingpage.Submission
	var before *time.Time
	for len(all) < 100_000 {
		page, _, err := landingpage.ListSubmissions(ctx, p.ID, authzOf(c).OrgScope(), before, 1000)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		all = append(all, page...)
		if len(page) < 1000 {
			break
		}
		t := page[len(page)-1].CreatedAt
		before = &t
	}
	keys := map[string]bool{}
	for _, s := range all {
		for k := range s.Fields {
			keys[k] = true
		}
	}
	cols := make([]string, 0, len(keys))
	for k := range keys {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(append([]string{"submitted_at"}, csvSafeAll(cols)...))
	for _, s := range all {
		row := []string{s.CreatedAt.UTC().Format(time.RFC3339)}
		for _, k := range cols {
			row = append(row, csvValue(s.Fields[k]))
		}
		_ = w.Write(row)
	}
	w.Flush()
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || r == '"' || r == '\\' || r == '/' {
			return '-'
		}
		return r
	}, p.Name)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-submissions.csv"`, name))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

func csvValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return csvSafe(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, fmt.Sprint(e))
		}
		return csvSafe(strings.Join(parts, "; "))
	default:
		return csvSafe(fmt.Sprint(x))
	}
}

// csvSafeAll is csvSafe (shorturl_import.go) for each cell.
func csvSafeAll(vs []string) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = csvSafe(v)
	}
	return out
}

// deletePageSubmissions: DELETE /landingpages/:id/submissions[/:sid] — the page's creator or an org admin.
// Without :sid, the body {"ids": [...]} deletes those, and an empty body deletes all of them.
func deletePageSubmissions(c *gin.Context) {
	p, ok := formPage(c)
	if !ok {
		return
	}
	if !authzOf(c).IsOrgAdmin() {
		if _, owner := p.Owner(); owner == nil || *owner != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the page's creator or an organization admin can delete its submissions")
			return
		}
	}
	var ids []uuid.UUID
	if sid := c.Param("sid"); sid != "" {
		id, ok := parseUUIDParam(c, "sid")
		if !ok {
			return
		}
		ids = []uuid.UUID{id}
	} else if c.Request.ContentLength != 0 {
		var body struct {
			IDs []uuid.UUID `json:"ids"`
		}
		if !readJSON(c, &body) {
			return
		}
		if len(body.IDs) == 0 {
			respond(c, http.StatusOK, nil, fmt.Errorf("%w: ids is empty", service.ErrInvalidInput))
			return
		}
		ids = body.IDs
	}
	n, err := landingpage.DeleteSubmissions(c.Request.Context(), p.ID, authzOf(c).OrgScope(), ids)
	respond(c, http.StatusOK, gin.H{"deleted": n}, err)
}
