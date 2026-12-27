package httpapi

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/preview"
	"github.com/lnk.by/shared/service/shorturl"
)

// Bulk import of short links from CSV — see docs/CSV_IMPORT.md.
//
//	GET  /shorturls/import/template          → the CSV template
//	POST /shorturls/import?dryRun=1          → validate every row, create nothing
//	POST /shorturls/import                   → create the valid rows (partial success)
//
// The CSV travels as the raw body (Content-Type text/csv or text/plain), as a multipart "file" field,
// or as JSON {"csv": "..."}. Query: campaignId (default campaign for rows without one), tz (IANA zone
// for dates without an offset; default UTC), format=csv (the per-row results as CSV instead of JSON).

// importRequestLimit caps the raw request: the CSV itself is capped at MaxImportBytes by the parser;
// the slack covers multipart framing and JSON string escaping.
const importRequestLimit = 3 * shorturl.MaxImportBytes

// importRowJSON is one row of the import response: the service result plus the shareable short URL.
type importRowJSON struct {
	shorturl.ImportResult
	ShortURL string `json:"shortUrl,omitempty"`
}

type importResponse struct {
	DryRun   bool            `json:"dryRun"`
	Total    int             `json:"total"`
	OK       int             `json:"ok"`      // dry run: rows that would be created
	Created  int             `json:"created"` // real import: rows created
	Exists   int             `json:"exists"`  // rows whose key already exists with the same target
	Failed   int             `json:"failed"`
	Warnings []string        `json:"warnings"`
	Rows     []importRowJSON `json:"rows"`
}

func importTemplate(c *gin.Context) {
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.Header("Content-Disposition", `attachment; filename="links-import-template.csv"`)
	c.Data(http.StatusOK, "text/csv; charset=utf-8", shorturl.ImportTemplateCSV())
}

func importShortURLs(c *gin.Context) {
	org := authzOf(c).OwnerOrg()
	if org == nil {
		abort(c, http.StatusForbidden, "an active organization is required")
		return
	}
	data, err := readImportBody(c)
	if err != nil {
		abort(c, http.StatusBadRequest, err.Error())
		return
	}
	loc := time.UTC
	if tz := c.Query("tz"); tz != "" {
		if loc, err = time.LoadLocation(tz); err != nil {
			abort(c, http.StatusBadRequest, "unknown time zone "+strconv.Quote(tz))
			return
		}
	}
	opts := shorturl.BulkOptions{OrgID: *org, UserID: principalOf(c).UserID(), DryRun: truthy(c.Query("dryRun"))}
	if v := strings.TrimSpace(c.Query("campaignId")); v != "" && v != "none" {
		id, err := uuid.FromString(v)
		if err != nil {
			abort(c, http.StatusBadRequest, "campaignId must be a UUID")
			return
		}
		opts.DefaultCampaign = &id
	}

	parsed, err := shorturl.ParseImportCSV(data, loc)
	if err != nil {
		if errors.Is(err, shorturl.ErrImportFile) {
			abort(c, http.StatusBadRequest, err.Error())
		} else {
			respond(c, http.StatusOK, nil, err)
		}
		return
	}
	results, err := shorturl.BulkCreate(c.Request.Context(), parsed.Rows, opts)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}

	base := shortURLBase(c)
	resp := importResponse{DryRun: opts.DryRun, Total: len(results), Warnings: parsed.Warnings, Rows: make([]importRowJSON, len(results))}
	if resp.Warnings == nil {
		resp.Warnings = []string{}
	}
	var created []*shorturl.ShortURL
	for i, r := range results {
		row := importRowJSON{ImportResult: r}
		switch r.Status {
		case shorturl.ImportOK:
			resp.OK++
		case shorturl.ImportCreated:
			resp.Created++
			created = append(created, r.Link)
		case shorturl.ImportExists:
			resp.Exists++
		default:
			resp.Failed++
		}
		if (r.Status == shorturl.ImportCreated || r.Status == shorturl.ImportExists) && r.Key != "" {
			row.ShortURL = base + "/" + r.Key
		}
		resp.Rows[i] = row
	}
	capturePreviewsAsync(created)

	status := http.StatusOK
	if resp.Created > 0 {
		status = http.StatusCreated
	}
	if c.Query("format") == "csv" {
		c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
		c.Header("Content-Disposition", `attachment; filename="links-import-results.csv"`)
		c.Data(status, "text/csv; charset=utf-8", importResultsCSV(resp.Rows))
		return
	}
	respond(c, status, resp, nil)
}

// readImportBody returns the CSV of an import request: a multipart "file" field, JSON {"csv": ...},
// or the raw body.
func readImportBody(c *gin.Context) ([]byte, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, importRequestLimit)
	ct := strings.ToLower(c.GetHeader("Content-Type"))
	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		fh, err := c.FormFile("file")
		if err != nil {
			return nil, fmt.Errorf("a multipart field \"file\" with the CSV is required (max %d KiB)", shorturl.MaxImportBytes/1024)
		}
		if fh.Size > shorturl.MaxImportBytes {
			return nil, fmt.Errorf("the file is larger than %d KiB", shorturl.MaxImportBytes/1024)
		}
		f, err := fh.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		return io.ReadAll(io.LimitReader(f, shorturl.MaxImportBytes+1))
	case strings.HasPrefix(ct, "application/json"):
		var body struct {
			CSV string `json:"csv"`
		}
		if err := json.NewDecoder(c.Request.Body).Decode(&body); err != nil {
			return nil, fmt.Errorf("invalid JSON body (expected {\"csv\": \"...\"}, max %d KiB): %w", shorturl.MaxImportBytes/1024, err)
		}
		return []byte(body.CSV), nil
	default:
		data, err := io.ReadAll(c.Request.Body)
		if err != nil {
			return nil, fmt.Errorf("the request is larger than %d KiB", importRequestLimit/1024)
		}
		return data, nil
	}
}

func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// importResultsCSV renders the per-row results: created/existing rows with their short URL, failed
// rows with the reason. The web app builds the same columns client-side for its download.
func importResultsCSV(rows []importRowJSON) []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"row", "status", "code", "reason", "target", "key", "shortUrl"})
	for _, r := range rows {
		_ = w.Write([]string{strconv.Itoa(r.Row), r.Status, r.Code, csvSafe(r.Reason), csvSafe(r.Target), csvSafe(r.Key), r.ShortURL})
	}
	w.Flush()
	return b.Bytes()
}

// csvSafe neutralizes spreadsheet formula injection in echoed user input (a cell starting with
// = + - @ is prefixed with a quote, the OWASP recommendation).
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// previewSlots bounds the preview captures running for imports across the whole process, so a big
// import (or several) can't open hundreds of outbound fetches at once.
var previewSlots = make(chan struct{}, 4)

// capturePreviewsAsync fetches the created links' previews in the background with bounded
// concurrency; the import response doesn't wait for them. A link whose capture is lost (process
// restart, a Lambda freezing after the response) simply has no thumbnail until someone refreshes it
// (POST /shorturls/{id}/preview).
func capturePreviewsAsync(links []*shorturl.ShortURL) {
	if len(links) == 0 {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Warn("import preview capture stopped", "panic", r)
			}
		}()
		for _, l := range links {
			if l.Target == "" {
				continue
			}
			previewSlots <- struct{}{}
			go func(key, target string) {
				defer func() { <-previewSlots }()
				preview.Capture(key, target)
			}(l.Key, l.Target)
		}
	}()
}
