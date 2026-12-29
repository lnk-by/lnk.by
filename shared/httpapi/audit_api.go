package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/stats"
)

// The audit-log views (docs/AUDIT.md): the platform log for superadmins (GET /audit, everything, optionally
// one organization), an organization's log for its admins (GET /organizations/:id/audit, within the plan's
// auditDays window, support staff shown as "lnk.by support"), and the archive of dropped months for
// superadmins. Every view filters on any column, sorts by any column, pages, and exports CSV.

func registerAuditRoutes(router *gin.Engine) {
	router.GET("/audit", func(c *gin.Context) {
		if requireSuperadmin(c) {
			auditView(c, nil, false)
		}
	})
	router.GET("/organizations/:id/audit", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireOrgAdmin(c, orgID) {
			auditView(c, &orgID, !authzOf(c).IsSuperadmin())
		}
	})
	router.GET("/audit/stats", func(c *gin.Context) {
		if requireSuperadmin(c) {
			var org *uuid.UUID
			if s := c.Query("org"); s != "" {
				id, err := uuid.FromString(s)
				if err != nil {
					respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: org must be an organization id", service.ErrValidation))
					return
				}
				org = &id
			}
			auditStatsView(c, org, false)
		}
	})
	router.GET("/organizations/:id/audit/stats", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireOrgAdmin(c, orgID) {
			auditStatsView(c, &orgID, !authzOf(c).IsSuperadmin())
		}
	})
	router.GET("/audit/archives", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listAuditArchives(c)
		}
	})
	router.GET("/audit/archives/:id/download", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			downloadAuditArchive(c, id, nil, false)
		}
	})
	// an organization's own archived months, for its admins: within the plan window, support staff masked
	router.GET("/organizations/:id/audit/archives", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireOrgAdmin(c, orgID) {
			listOrgAuditArchives(c, orgID, !authzOf(c).IsSuperadmin())
		}
	})
	router.GET("/organizations/:id/audit/archives/:file/download", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok || !requireOrgAdmin(c, orgID) {
			return
		}
		if id, ok := parseUUIDParam(c, "file"); ok {
			downloadAuditArchive(c, id, &orgID, !authzOf(c).IsSuperadmin())
		}
	})
}

// parseTime accepts RFC 3339 or a date (YYYY-MM-DD, UTC); endOfDay moves a date to the next midnight (an
// inclusive "to" date).
func parseTime(v string, endOfDay bool) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return &t, nil
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return nil, fmt.Errorf("%w: %q is not a date or RFC 3339 time", service.ErrValidation, v)
	}
	if endOfDay {
		t = t.AddDate(0, 0, 1)
	}
	return &t, nil
}

func auditFilter(c *gin.Context) (audit.Filter, error) {
	f := audit.Filter{
		Actor: c.Query("actor"), ActorKind: c.Query("actorKind"), Action: c.Query("action"), ObjectType: c.Query("objectType"),
		ObjectID: c.Query("objectId"), Object: c.Query("object"), Result: c.Query("result"), IP: c.Query("ip"),
		RequestID: c.Query("requestId"), Org: c.Query("org"),
	}
	var err error
	if f.From, err = parseTime(c.Query("from"), false); err != nil {
		return f, err
	}
	if f.To, err = parseTime(c.Query("to"), true); err != nil {
		return f, err
	}
	return f, nil
}

// auditView answers both views. org scopes it to one organization; orgAdmin applies the plan window and
// hides support staff's identity.
func auditView(c *gin.Context, org *uuid.UUID, orgAdmin bool) {
	ctx := c.Request.Context()
	f, err := auditFilter(c)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	if org != nil {
		f.OrgID, f.Org = org, ""
	}
	windowDays, notBefore, ok := auditWindow(c, org, orgAdmin)
	if !ok {
		return
	}
	f.Masked, f.NotBefore = orgAdmin, notBefore
	s := audit.Sort{Column: c.Query("sort"), Desc: c.DefaultQuery("order", "desc") != "asc"}
	if c.Query("format") == "csv" {
		exportAudit(c, f, s, org, orgAdmin)
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	offset, _ := strconv.Atoi(c.Query("offset"))
	res, err := audit.Query(ctx, f, s, audit.Page{Limit: limit, Cursor: c.Query("cursor"), Offset: offset})
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if orgAdmin {
		for i := range res.Entries {
			audit.MaskSupport(&res.Entries[i])
		}
	}
	respond(c, http.StatusOK, gin.H{"entries": res.Entries, "nextCursor": res.NextCursor, "nextOffset": res.NextOffset, "windowDays": windowDays}, nil)
}

// auditWindow is what an organization's admin may see of its log (docs/AUDIT.md, "Plan window"): the plan's
// auditDays (-1 = unlimited) and the earliest instant (nil = no limit). Superadmins (orgAdmin false) see
// everything. A plan without an audit view is a 403. ok=false: the response was written.
func auditWindow(c *gin.Context, org *uuid.UUID, orgAdmin bool) (windowDays int, notBefore *time.Time, ok bool) {
	if !orgAdmin {
		return -1, nil, true
	}
	ent, err := entitlement.ForOrg(c.Request.Context(), *org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return 0, nil, false
	}
	windowDays = ent.AuditDays
	if windowDays == 0 {
		abort(c, http.StatusForbidden, audit.ErrNoAccess.Error())
		return 0, nil, false
	}
	if !entitlement.Unlimited(windowDays) {
		nb := time.Now().UTC().AddDate(0, 0, -windowDays)
		notBefore = &nb
	}
	return windowDays, notBefore, true
}

// exportAudit streams the filtered log as CSV, and records the export itself.
func exportAudit(c *gin.Context, f audit.Filter, s audit.Sort, org *uuid.UUID, orgAdmin bool) {
	if err := audit.Validate(f, s); err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	name := "audit-" + time.Now().UTC().Format("20060102-150405") + ".csv"
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.Status(http.StatusOK)
	w, err := audit.NewCSVWriter(c.Writer)
	if err != nil {
		return
	}
	rows := 0
	err = audit.Stream(c.Request.Context(), f, s, func(e audit.Entry) error {
		if orgAdmin {
			audit.MaskSupport(&e)
		}
		rows++
		if err := w.Write(e); err != nil {
			return err
		}
		if rows%500 == 0 {
			if err := w.Flush(); err != nil {
				return err
			}
			c.Writer.Flush()
		}
		return nil
	})
	if ferr := w.Flush(); err == nil {
		err = ferr
	}
	if err != nil {
		slog.Warn("audit export interrupted", "error", err)
		return
	}
	audit.Log(context.WithoutCancel(c.Request.Context()), audit.Entry{
		Action: "audit.exported", OrgID: org, ObjectType: "audit_log",
		Changes: audit.Fields(map[string]any{"rows": rows, "filter": c.Request.URL.RawQuery}),
	})
}

// auditStore is the archive location (AUDIT_ARCHIVE), opened once.
var auditStore = sync.OnceValues(func() (audit.Store, error) {
	return audit.ParseStore(context.Background(), os.Getenv("AUDIT_ARCHIVE"))
})

func listAuditArchives(c *gin.Context) {
	var org *uuid.UUID
	if s := c.Query("org"); s != "" {
		id, err := uuid.FromString(s)
		if err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: org must be an organization id", service.ErrValidation))
			return
		}
		org = &id
	}
	files, err := audit.ListArchives(c.Request.Context(), org)
	store, serr := auditStore()
	respond(c, http.StatusOK, gin.H{"files": files, "configured": store != nil && serr == nil}, err)
}

// archiveInWindow reports whether an archived month ends after notBefore (nil = no limit), so an org admin
// sees the archive only as far back as the plan's audit window reaches.
func archiveInWindow(f audit.ArchiveFile, notBefore *time.Time) bool {
	if notBefore == nil {
		return true
	}
	m, err := time.Parse("2006-01", f.Month)
	return err == nil && m.AddDate(0, 1, 0).After(*notBefore)
}

// listOrgAuditArchives lists one organization's archive files. orgAdmin applies the plan window (archived
// months are older than the retention, so in practice only an unlimited window shows them).
func listOrgAuditArchives(c *gin.Context, orgID uuid.UUID, orgAdmin bool) {
	windowDays, notBefore, ok := auditWindow(c, &orgID, orgAdmin)
	if !ok {
		return
	}
	files, err := audit.ListArchives(c.Request.Context(), &orgID)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	visible := make([]audit.ArchiveFile, 0, len(files))
	for _, f := range files {
		if archiveInWindow(f, notBefore) {
			visible = append(visible, f)
		}
	}
	store, serr := auditStore()
	respond(c, http.StatusOK, gin.H{"files": visible, "configured": store != nil && serr == nil, "windowDays": windowDays}, nil)
}

// downloadAuditArchive streams an archive file (gzip JSON Lines) from the configured store. org (an
// organization's own download) requires the file to be that organization's; orgAdmin also applies the plan
// window and serves a copy with support staff masked, as the organization's log view does.
func downloadAuditArchive(c *gin.Context, id uuid.UUID, org *uuid.UUID, orgAdmin bool) {
	ctx := c.Request.Context()
	f, err := audit.GetArchive(ctx, id)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if org != nil {
		if f.OrgID == nil || *f.OrgID != *org {
			abort(c, http.StatusNotFound, "no such archive file in this organization")
			return
		}
		_, notBefore, ok := auditWindow(c, org, orgAdmin)
		if !ok {
			return
		}
		if !archiveInWindow(f, notBefore) {
			abort(c, http.StatusForbidden, "this month is older than the organization's plan shows")
			return
		}
	}
	store, err := auditStore()
	if err != nil || store == nil {
		abort(c, http.StatusServiceUnavailable, "the audit archive (AUDIT_ARCHIVE) is not configured on this server")
		return
	}
	if store.Location(f.Key()) != f.Location {
		abort(c, http.StatusConflict, "this file was archived to "+f.Location+", not to the configured archive location")
		return
	}
	r, err := store.Open(ctx, f.Key())
	if err != nil {
		slog.Error("audit archive download failed", "file", f.Location, "error", err)
		abort(c, http.StatusBadGateway, "the archive file could not be read")
		return
	}
	defer func() { _ = r.Close() }()
	name := "audit-" + f.Month
	if f.OrgID != nil {
		name += "-org-" + f.OrgID.String()
	}
	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", `attachment; filename="`+name+`.jsonl.gz"`)
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	if orgAdmin {
		// a re-encoded copy: its size and checksum differ from the archived file's
		c.Status(http.StatusOK)
		err = audit.CopyMasked(c.Writer, r)
	} else {
		c.Header("Content-Length", strconv.FormatInt(f.Bytes, 10))
		c.Header("X-Checksum-Sha256", f.SHA256)
		c.Status(http.StatusOK)
		_, err = io.Copy(c.Writer, r)
	}
	if err != nil {
		slog.Warn("audit archive download interrupted", "error", err)
		return
	}
	audit.Log(context.WithoutCancel(ctx), audit.Entry{
		Action: "audit.archive_downloaded", OrgID: org, ObjectType: "audit_archive", ObjectID: f.ID.String(),
		ObjectLabel: strings.TrimPrefix(name, "audit-"),
	})
}

// auditStatsView serves the API usage analytics (docs/AUDIT.md, "API usage analytics") with the same scoping
// as the log: org nil is the platform (superadmins), orgAdmin applies the plan window and hides support
// staff. Parameters as /stats/summary: from/to (local dates), tz, filter=dim:value (repeated), series=<dim>
// (+ seriesTop), compare=previous.
func auditStatsView(c *gin.Context, org *uuid.UUID, orgAdmin bool) {
	from, to, loc, err := stats.ParseRange(c.Query("from"), c.Query("to"), c.Query("tz"))
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	filters, err := audit.ParseStatFilters(c.QueryArray("filter"), org == nil)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	series := c.Query("series")
	if series != "" && !audit.IsStatDim(series, org == nil) {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: unknown series dimension %q", service.ErrValidation, series))
		return
	}
	seriesTop, _ := strconv.Atoi(c.Query("seriesTop"))
	windowDays, notBefore, ok := auditWindow(c, org, orgAdmin)
	if !ok {
		return
	}
	cmp := c.Query("compare")
	res, err := audit.ComputeStats(c.Request.Context(), audit.StatsQuery{
		OrgID: org, From: from, To: to, Loc: loc, NotBefore: notBefore, Masked: orgAdmin, Filters: filters,
		Compare: cmp == "previous" || cmp == "true" || cmp == "1", Series: series, SeriesTop: seriesTop,
	})
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	res.WindowDays = windowDays
	respond(c, http.StatusOK, res, nil)
}
