package landingpage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Where a page's baked HTML lives (docs/LINK_PASSWORD.md, "Landing pages behind a password"):
//
//   - public, landingpages/pages/: served statically (the public bucket, or the standalone server's
//     static route), no server in the view path;
//   - private, landingpages/private/: never served statically; the app serves it at /p/<key>/<file>
//     after checking the link's unlock (ViewPath), or to its owners with a view token.
//
// A page is private while any active password-protected link points at it, also when other,
// unprotected links share it (they then reach it through /p too, without a password). The placement
// actually in effect is recorded in landingpage.private, so SyncPlacement finds the pages to move
// with one query and the redirect knows where to send a visitor.
const privateDir = "landingpages/private/"

// wantPrivate is the SQL condition (over landingpage p) for a page that must be private.
const wantPrivate = `EXISTS (SELECT 1 FROM shorturl s WHERE s.landing_page_id = p.id AND s.status = 'active' AND s.password_hash IS NOT NULL)`

func dirOf(private bool) string {
	if private {
		return privateDir
	}
	return pagesDir
}

// ViewPath is the app path that serves a private page's file to a visitor of link key.
func ViewPath(key string, id uuid.UUID) string {
	return "/p/" + key + "/" + id.String() + ".html"
}

// OwnerViewPath is the app path the page's owners open a private page at (with a view token).
func OwnerViewPath(id uuid.UUID) string {
	return "/p/-/" + id.String() + ".html"
}

// mustBePrivate reports whether page id must be private now.
func mustBePrivate(ctx context.Context, id uuid.UUID) (bool, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var private bool
	err = conn.QueryRow(ctx, `SELECT `+wantPrivate+` FROM landingpage p WHERE p.id = $1`, id).Scan(&private)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // no row, no links: public
	}
	if err != nil {
		return false, fmt.Errorf("reading the placement of page %v: %w", id, err)
	}
	return private, nil
}

// IsPrivate reports whether page id is currently placed in private storage (served through /p).
func IsPrivate(ctx context.Context, id uuid.UUID) (bool, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var private bool
	err = conn.QueryRow(ctx, `SELECT private FROM landingpage WHERE id = $1`, id).Scan(&private)
	if err != nil {
		return false, fmt.Errorf("reading the placement of page %v: %w", id, err)
	}
	return private, nil
}

func setPrivate(ctx context.Context, id uuid.UUID, private bool) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	// Only a real move writes: every UPDATE bumps updated_at, and re-recording the same placement on
	// each publish would make a page's create/save response older than its row.
	if _, err := conn.Exec(ctx, `UPDATE landingpage SET private = $2 WHERE id = $1 AND private <> $2`, id, private); err != nil {
		return fmt.Errorf("recording the placement of page %v: %w", id, err)
	}
	return nil
}

// filesIn lists the stored files of page id under dir: "<id>.html" and "<id>.<lang>.html".
func filesIn(ctx context.Context, dir string, id uuid.UUID) ([]string, error) {
	keys, err := store.List(ctx, dir+id.String()+".", "html")
	if err != nil {
		return nil, fmt.Errorf("listing the files of page %v: %w", id, err)
	}
	return keys, nil
}

// move moves every file of page id into the placement private (copy, then delete the source), and
// records it. Idempotent: a file already in place is left alone.
func move(ctx context.Context, id uuid.UUID, private bool) error {
	from, to := dirOf(!private), dirOf(private)
	keys, err := filesIn(ctx, from, id)
	if err != nil {
		return err
	}
	for _, key := range keys {
		b, err := store.GetBytes(ctx, key)
		if err != nil {
			return fmt.Errorf("moving page %v: %w", id, err)
		}
		if err := store.PutBytes(ctx, to+strings.TrimPrefix(key, from), b, "text/html; charset=utf-8"); err != nil {
			return fmt.Errorf("moving page %v: %w", id, err)
		}
		if err := store.Delete(ctx, key); err != nil {
			return fmt.Errorf("moving page %v: %w", id, err)
		}
	}
	return setPrivate(ctx, id, private)
}

// SyncPlacement moves every page whose recorded placement differs from what its links need: into
// private storage when a protected link points at it, back to public when none does any more. One
// query when nothing needs moving. orgID limits it to one organization (nil = all). Run after any
// change to links or pages (the API does it after each successful write), at server start and by
// the daily job. Returns how many pages moved; a page that fails to move is logged and retried on the
// next run.
func SyncPlacement(ctx context.Context, orgID *uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	rows, err := conn.Query(ctx, `
		SELECT p.id, `+wantPrivate+` FROM landingpage p
		WHERE p.private <> `+wantPrivate+` AND ($1::uuid IS NULL OR p.organization_id = $1)`, orgID)
	if err != nil {
		conn.Release()
		return 0, fmt.Errorf("finding pages to move: %w", err)
	}
	type change struct {
		id      uuid.UUID
		private bool
	}
	var changes []change
	for rows.Next() {
		var ch change
		if err := rows.Scan(&ch.id, &ch.private); err != nil {
			rows.Close()
			conn.Release()
			return 0, fmt.Errorf("finding pages to move: %w", err)
		}
		changes = append(changes, ch)
	}
	rows.Close()
	conn.Release() // the moves are object-store round-trips: don't hold a pooled connection
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("finding pages to move: %w", err)
	}
	moved := 0
	var errs []error
	for _, ch := range changes {
		if err := move(ctx, ch.id, ch.private); err != nil {
			slog.Error("Failed to move a landing page", "page", ch.id, "private", ch.private, "error", err)
			errs = append(errs, err)
			continue
		}
		moved++
	}
	return moved, errors.Join(errs...)
}

// fileName matches the file part of a page path: "<uuid>.html" or "<uuid>.<lang>.html".
var fileName = regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(\.[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*)?\.html$`)

// ParseFile reads the page id out of a page file name ("<id>.html" or "<id>.<lang>.html"); ok=false
// for anything else (no directories, no other files).
func ParseFile(file string) (id uuid.UUID, ok bool) {
	m := fileName.FindStringSubmatch(file)
	if m == nil {
		return uuid.Nil, false
	}
	id, err := uuid.FromString(m[1])
	return id, err == nil
}

// LoadFile reads one baked file of a page for the app to serve, private storage first, then public
// (a page that moved between the two moments of a visit, or shared by an unprotected link). file must
// be a page file name (ParseFile). service.ErrNotFound when the page has no such file.
func LoadFile(ctx context.Context, file string) ([]byte, error) {
	if _, ok := ParseFile(file); !ok {
		return nil, fmt.Errorf("%w: page file %q", service.ErrNotFound, file)
	}
	for _, dir := range []string{privateDir, pagesDir} {
		if b, err := store.GetBytes(ctx, dir+file); err == nil {
			return b, nil
		}
	}
	return nil, fmt.Errorf("%w: page file %q", service.ErrNotFound, file)
}
