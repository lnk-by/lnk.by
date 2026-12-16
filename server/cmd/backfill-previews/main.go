// Command backfill-previews captures a link preview (thumbnail) for every existing active short URL
// that doesn't have one yet — plain-target links fetch the target's OG tags / render a card, and
// landing-page links render a card from the page's own content. Previews are normally captured on
// create or manual refresh, so run this once after enabling the feature to populate older links.
//
// Run it from the server directory, with the same environment the server uses (it loads .env the
// same way):
//
//	cd server && go run ./cmd/backfill-previews
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/gofrs/uuid"
	"github.com/joho/godotenv"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/preview"
)

type job struct {
	key    string
	target string
	pageID *uuid.UUID
	orgID  *uuid.UUID
}

func main() {
	if err := godotenv.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Error("failed to load .env", "error", err)
		os.Exit(1)
	}
	ctx := context.Background()
	if err := db.InitFromEnvironment(ctx); err != nil {
		slog.Error("failed to init DB", "error", err)
		os.Exit(1)
	}
	// Same page/image store the server uses, so written thumbnails land where it serves them.
	if os.Getenv("PAGE_STORE") == "" && os.Getenv("PAGE_STORE_DIR") == "" {
		_ = os.Setenv("PAGE_STORE_DIR", "..")
	}
	landingpage.InitStoreFromEnv(ctx)

	jobs, err := pending(ctx)
	if err != nil {
		slog.Error("failed to list links", "error", err)
		os.Exit(1)
	}
	slog.Info("backfilling link previews", "links", len(jobs))

	for i, j := range jobs {
		switch {
		case j.pageID != nil:
			capturePage(ctx, j)
		case j.target != "":
			preview.Capture(j.key, j.target) // fetch target OG tags / render a fallback card
		}
		slog.Info("captured", "key", j.key, "progress", fmt.Sprintf("%d/%d", i+1, len(jobs)))
	}
	slog.Info("backfill complete", "links", len(jobs))
}

// pending returns active links that still lack a usable preview (no row, or a row with no image).
// Router-only links are skipped — the Links view resolves them per request and shows no thumbnail.
func pending(ctx context.Context) ([]job, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `
		SELECT s.key, s.target, s.landing_page_id, s.organization_id
		FROM shorturl s
		LEFT JOIN link_preview lp ON lp.key = s.key
		WHERE s.status = 'active' AND s.router_id IS NULL
		  AND (lp.key IS NULL OR lp.image = '')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.key, &j.target, &j.pageID, &j.orgID); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func capturePage(ctx context.Context, j job) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	p, err := service.Retrieve(ctx, landingpage.RetrieveSQL, j.pageID.String(), j.orgID,
		func(p *landingpage.LandingPage) (*landingpage.LandingPage, error) { return p, nil })
	if err != nil {
		slog.Warn("landing-page retrieve failed", "key", j.key, "error", err)
		return
	}
	title, desc, img := landingpage.PreviewContent(p)
	preview.CaptureLandingPage(ctx, j.key, p.Name, title, desc, img)
}
