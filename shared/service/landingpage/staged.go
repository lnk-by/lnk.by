package landingpage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/aws/s3client"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Direct uploads (docs/UPLOADS.md, "Direct uploads (S3)"). On AWS the API sits behind API Gateway, whose
// request body is capped at ~6 MB, so a larger file can't be POSTed to the API. Instead the browser asks for
// an upload (StartDirectUpload), PUTs the file straight to the bucket with a presigned URL, to a private
// staging key, and then asks the API to finish it (ClaimDirectUpload), which reads the staged object and
// processes it as if it had been posted. A filesystem store (the standalone server) has no direct uploads:
// the client posts the file to the API as before.

// StagingPrefix is where direct uploads land before they are processed: private (not under a publicly
// readable prefix, docs/AWS_S3.md) and expired by the bucket's lifecycle rule after a day.
const StagingPrefix = "uploads/staging/"

const (
	// presignTTL is how long the presigned PUT may be started.
	presignTTL = 15 * time.Minute
	// pendingTTL is how long an upload may be completed after it was started: room for a slow upload of the
	// largest file (100 MB at 1 Mbit/s ≈ 14 min).
	pendingTTL = 2 * time.Hour
)

// DirectUploader is a Store the browser can upload to directly (S3). The filesystem store is not one.
type DirectUploader interface {
	// PresignPut returns a URL to PUT exactly size bytes of contentType to key, valid for ttl, and the
	// headers the client must send with it.
	PresignPut(ctx context.Context, key string, size int64, contentType string, ttl time.Duration) (url string, headers map[string]string, err error)
	// Size is the size of the object at key; found is false when there is none.
	Size(ctx context.Context, key string) (size int64, found bool, err error)
}

func (s3Store) PresignPut(ctx context.Context, key string, size int64, contentType string, ttl time.Duration) (string, map[string]string, error) {
	p, err := s3client.PresignPut(ctx, key, size, contentType, ttl)
	return p.URL, p.Headers, err
}

func (s3Store) Size(ctx context.Context, key string) (int64, bool, error) {
	return s3client.Size(ctx, key)
}

// directUploader is the active store when it takes direct uploads.
func directUploader() (DirectUploader, bool) {
	d, ok := store.(DirectUploader)
	return d, ok
}

// DirectUploads reports whether the active store takes direct uploads.
func DirectUploads() bool {
	_, ok := directUploader()
	return ok
}

// DirectUpload is a started direct upload: PUT the file to URL with Headers before ExpiresAt, then complete ID.
type DirectUpload struct {
	ID        uuid.UUID         `json:"id"`
	URL       string            `json:"url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expiresAt"`
}

// PendingUpload is a direct upload being completed.
type PendingUpload struct {
	ID          uuid.UUID
	Org         uuid.UUID
	Purpose     string
	Ref         string
	Key         string
	Filename    string
	ContentType string
	Bytes       int64
}

var contentTypeRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,63}/[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,126}$`)

// CleanContentType is a declared MIME type fit to sign into a URL (application/octet-stream when it isn't one).
func CleanContentType(ct string) string {
	ct = strings.TrimSpace(strings.SplitN(ct, ";", 2)[0])
	if !contentTypeRE.MatchString(ct) {
		return "application/octet-stream"
	}
	return strings.ToLower(ct)
}

// CleanFilename is the base name of a declared file name, at most 255 bytes.
func CleanFilename(name string) string {
	name = path.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"))
	if name == "." || name == "/" {
		name = "file"
	}
	if len(name) > 255 {
		ext := path.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		name = strings.ToValidUTF8(name[:255-len(ext)], "") + ext
	}
	return name
}

// StartDirectUpload records a pending upload of size bytes for org and presigns its PUT. It returns nil
// (and no error) when the store takes no direct uploads: the client then posts the file to the API. The
// caller has checked the size against the plan.
func StartDirectUpload(ctx context.Context, org uuid.UUID, user *uuid.UUID, purpose, ref, filename, contentType string, size int64) (*DirectUpload, error) {
	d, ok := directUploader()
	if !ok {
		return nil, nil
	}
	if size <= 0 {
		return nil, fmt.Errorf("%w: size must be positive", service.ErrValidation)
	}
	id, err := uuid.NewV4()
	if err != nil {
		return nil, err
	}
	key := StagingPrefix + org.String() + "/" + id.String()
	contentType = CleanContentType(contentType)
	expires := time.Now().Add(pendingTTL).UTC().Truncate(time.Second)
	url, headers, err := d.PresignPut(ctx, key, size, contentType, presignTTL)
	if err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `INSERT INTO upload_pending (id, organization_id, customer_id, purpose, ref, store_key, filename, content_type, bytes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, org, user, purpose, ref, key, CleanFilename(filename), contentType, size, expires); err != nil {
		return nil, fmt.Errorf("failed to record the upload: %w", err)
	}
	if headers == nil {
		headers = map[string]string{}
	}
	return &DirectUpload{ID: id, URL: url, Method: "PUT", Headers: headers, ExpiresAt: time.Now().Add(presignTTL).UTC().Truncate(time.Second)}, nil
}

// errUnknownUpload is the answer for an upload that doesn't exist, belongs to another organization, or was
// completed already (indistinguishable on purpose).
var errUnknownUpload = fmt.Errorf("%w: unknown or already completed upload", service.ErrNotFound)

// ClaimDirectUpload takes the pending upload id of org, once: it checks the staged file (present, of the
// declared size, within maxMB), reads it and deletes it. The caller then processes the content. A file that
// is not there yet leaves the upload pending (409, the client may complete again); any other refusal ends it.
func ClaimDirectUpload(ctx context.Context, id, org uuid.UUID, maxMB int) (*PendingUpload, []byte, error) {
	d, ok := directUploader()
	if !ok {
		return nil, nil, fmt.Errorf("%w: direct uploads are not enabled", service.ErrValidation)
	}
	p, expired, err := loadPending(ctx, id, org)
	if err != nil {
		return nil, nil, err
	}
	if expired {
		dropPending(ctx, p)
		return nil, nil, fmt.Errorf("%w: this upload expired — upload the file again", service.ErrValidation)
	}
	size, found, err := d.Size(ctx, p.Key)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, fmt.Errorf("%w: the file has not been uploaded yet", service.ErrConflict)
	}
	if !claimPending(ctx, p) {
		return nil, nil, errUnknownUpload // completed concurrently
	}
	defer DeleteStored(context.WithoutCancel(ctx), []string{p.Key})
	if err := CheckFileSize(size, maxMB); err != nil {
		return nil, nil, err
	}
	if size != p.Bytes {
		return nil, nil, fmt.Errorf("%w: the uploaded file is %s, not the %s declared", service.ErrValidation, FormatBytes(size), FormatBytes(p.Bytes))
	}
	content, err := store.GetBytes(ctx, p.Key)
	if err != nil {
		return nil, nil, err
	}
	if int64(len(content)) != size {
		return nil, nil, fmt.Errorf("%w: the uploaded file changed while it was read", service.ErrValidation)
	}
	return p, content, nil
}

func loadPending(ctx context.Context, id, org uuid.UUID) (*PendingUpload, bool, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	p := PendingUpload{ID: id}
	var expired bool
	err = conn.QueryRow(ctx, `SELECT organization_id, purpose, ref, store_key, filename, content_type, bytes, expires_at < now()
		FROM upload_pending WHERE id = $1 AND organization_id = $2`, id, org).
		Scan(&p.Org, &p.Purpose, &p.Ref, &p.Key, &p.Filename, &p.ContentType, &p.Bytes, &expired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, errUnknownUpload
	}
	if err != nil {
		return nil, false, fmt.Errorf("failed to read the upload: %w", err)
	}
	return &p, expired, nil
}

// claimPending deletes the pending row; false when another request took it first.
func claimPending(ctx context.Context, p *PendingUpload) bool {
	conn, err := db.Get(ctx)
	if err != nil {
		return false
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, `DELETE FROM upload_pending WHERE id = $1 AND organization_id = $2`, p.ID, p.Org)
	return err == nil && tag.RowsAffected() == 1
}

// dropPending ends a pending upload and deletes its staged file. Best-effort.
func dropPending(ctx context.Context, p *PendingUpload) {
	if claimPending(ctx, p) {
		DeleteStored(context.WithoutCancel(ctx), []string{p.Key})
	}
}

// SweepStagedUploads ends the direct uploads that expired without being completed: their rows are deleted
// and their staged files, if any, removed (the bucket's lifecycle rule would remove those a day later
// anyway). At most limit per call; returns how many. Run by the periodic preview-refresh job.
func SweepStagedUploads(ctx context.Context, limit int) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	rows, err := conn.Query(ctx, `DELETE FROM upload_pending WHERE id IN
		(SELECT id FROM upload_pending WHERE expires_at < now() ORDER BY expires_at LIMIT $1)
		RETURNING store_key`, limit)
	if err != nil {
		conn.Release()
		return 0, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			keys = append(keys, k)
		}
	}
	err = rows.Err()
	rows.Close()
	conn.Release() // before the object-store round-trips
	DeleteStored(ctx, keys)
	if len(keys) > 0 {
		slog.Info("expired direct uploads swept", "count", len(keys))
	}
	return len(keys), err
}
