package landingpage

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
)

// Upload accounting (docs/UPLOADS.md): every file an organization stores is a row of the upload table
// with its stored size; the organization's usage is the sum. The plan caps the size of one file
// (entitlement max_upload_mb) and the total (storage_mb). Re-hosted link-preview thumbnails are made by
// the platform and are not counted; files stored before migration 0049 have no row and are not counted.

// Upload kinds.
const (
	UploadImage   = "image"   // a page image (POST /images)
	UploadPreview = "preview" // a link's custom preview image
	// UploadDocument ("document", document.go): a PDF and its page images, one row keyed by their folder.
)

// MB is the unit of the upload limits.
const MB = 1 << 20

// orphanGrace is how old an unreferenced page image must be before it is deleted: the editor uploads an
// image before the page that uses it is saved.
const orphanGrace = "1 day"

// StorageUsage is an organization's storage use and its plan's upload limits.
type StorageUsage struct {
	UsedBytes   int64 `json:"usedBytes"`
	StorageMB   int   `json:"storageMb"`   // -1 = unlimited
	MaxUploadMB int   `json:"maxUploadMb"` // the largest file, MB
}

// EffectiveMaxUploadMB is a plan's per-file limit within the platform ceiling.
func EffectiveMaxUploadMB(planMB int) int {
	if planMB < 1 || planMB > entitlement.MaxUploadCeilingMB {
		return entitlement.MaxUploadCeilingMB
	}
	return planMB
}

// UploadLimits is the per-file limit (MB) and storage quota (MB, -1 = unlimited) of an organization;
// nil (no organization) gets the platform ceiling and no quota.
func UploadLimits(ctx context.Context, org *uuid.UUID) (maxUploadMB, storageMB int, err error) {
	if org == nil {
		return entitlement.MaxUploadCeilingMB, -1, nil
	}
	ent, err := entitlement.ForOrg(ctx, *org)
	if err != nil {
		return 0, 0, err
	}
	return EffectiveMaxUploadMB(ent.MaxUploadMB), ent.StorageMB, nil
}

// CheckFileSize refuses a file larger than maxMB with a message that says both sizes.
func CheckFileSize(size int64, maxMB int) error {
	if size > int64(maxMB)*MB {
		return fmt.Errorf("%w: this file is %s; your plan allows %d MB per file", service.ErrTooLarge, FormatBytes(size), maxMB)
	}
	return nil
}

// FormatBytes shows a size the way people read it: 350 KB, 22 MB, 1.5 GB.
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 10*MB:
		return fmt.Sprintf("%d MB", (n+MB/2)/MB)
	case n >= MB:
		return fmt.Sprintf("%.1f MB", float64(n)/MB)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", (n+512)>>10)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

// formatMB shows a quota in MB as people read it: 100 MB, 1 GB, 10 GB.
func formatMB(mb int) string {
	if mb >= 1024 && mb%1024 == 0 {
		return fmt.Sprintf("%d GB", mb/1024)
	}
	if mb >= 1024 {
		return fmt.Sprintf("%.1f GB", float64(mb)/1024)
	}
	return fmt.Sprintf("%d MB", mb)
}

// StorageUsed is the total stored size of an organization's uploads.
func StorageUsed(ctx context.Context, org uuid.UUID) (int64, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var used int64
	err = conn.QueryRow(ctx, `SELECT COALESCE(SUM(bytes), 0) FROM upload WHERE organization_id = $1`, org).Scan(&used)
	return used, err
}

// Usage is an organization's storage use with its plan's limits.
func Usage(ctx context.Context, org uuid.UUID) (StorageUsage, error) {
	maxMB, storageMB, err := UploadLimits(ctx, &org)
	if err != nil {
		return StorageUsage{}, err
	}
	used, err := StorageUsed(ctx, org)
	return StorageUsage{UsedBytes: used, StorageMB: storageMB, MaxUploadMB: maxMB}, err
}

// CheckStorage refuses storing `size` more bytes when it would take the organization over its quota.
// replacing is the key of a stored upload the new file replaces (its size is freed), or "".
// nil (no organization) is never limited.
func CheckStorage(ctx context.Context, org *uuid.UUID, size int64, replacing string) error {
	if org == nil {
		return nil
	}
	_, storageMB, err := UploadLimits(ctx, org)
	if err != nil || entitlement.Unlimited(storageMB) {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var used int64
	if err := conn.QueryRow(ctx, `SELECT COALESCE(SUM(bytes), 0) FROM upload WHERE organization_id = $1 AND store_key <> $2`,
		*org, replacing).Scan(&used); err != nil {
		return fmt.Errorf("failed to read storage usage: %w", err)
	}
	if used+size > int64(storageMB)*MB {
		return fmt.Errorf("%w: storage full: %s of %s used, this file needs %s — delete images you no longer use or upgrade the plan",
			service.ErrTooLarge, FormatBytes(used), formatMB(storageMB), FormatBytes(size))
	}
	return nil
}

// RecordUpload counts a stored file against its organization (replacing the row of the same key).
// nil (no organization) is not counted.
func RecordUpload(ctx context.Context, org *uuid.UUID, key, kind string, size int64) error {
	if org == nil {
		return nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `INSERT INTO upload (store_key, organization_id, bytes, kind) VALUES ($1, $2, $3, $4)
		ON CONFLICT (store_key) DO UPDATE SET organization_id = $2, bytes = $3, kind = $4, created_at = now()`,
		key, *org, size, kind)
	if err != nil {
		return fmt.Errorf("failed to record upload: %w", err)
	}
	return nil
}

// ForgetUpload stops counting a deleted file. Best-effort.
func ForgetUpload(ctx context.Context, key string) {
	conn, err := db.Get(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `DELETE FROM upload WHERE store_key = $1`, key); err != nil {
		slog.Warn("failed to forget upload", "key", key, "error", err)
	}
}

// UploadKeys lists the stored files of an organization (to delete them with it).
func UploadKeys(ctx context.Context, org uuid.UUID) ([]string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT store_key FROM upload WHERE organization_id = $1`, org)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// DeleteStored removes files from the store. Best-effort and panic-safe (an uninitialised store client
// must not break the caller).
func DeleteStored(ctx context.Context, keys []string) {
	defer func() { _ = recover() }()
	for _, k := range expandFolders(ctx, keys) {
		if err := store.Delete(ctx, k); err != nil {
			slog.Warn("failed to delete stored upload", "key", k, "error", err)
		}
	}
}

// expandFolders replaces a folder key (a document's, ending in "/") by the files in it.
func expandFolders(ctx context.Context, keys []string) []string {
	var out []string
	for _, k := range keys {
		if !strings.HasSuffix(k, "/") {
			out = append(out, k)
			continue
		}
		for _, ext := range []string{"jpg", "pdf", "json"} {
			files, err := store.List(ctx, k, ext)
			if err != nil {
				slog.Warn("failed to list a stored folder", "key", k, "error", err)
				continue
			}
			out = append(out, files...)
		}
	}
	return out
}

// ReleaseUnusedImages deletes an organization's page images that no landing page refers to any more
// (replaced or removed in the editor, or their page deleted) and stops counting them. An image younger
// than a day is kept: the editor uploads an image before the page that uses it is saved. Pages of every
// organization are searched, so an image stays as long as any page (e.g. a copy) still shows it.
// Called after a page is saved or deleted. Best-effort: failures are logged.
func ReleaseUnusedImages(ctx context.Context, org uuid.UUID) {
	conn, err := db.Get(ctx)
	if err != nil {
		slog.Warn("failed to release unused images", "org", org, "error", err)
		return
	}
	rows, err := conn.Query(ctx, `DELETE FROM upload u
		WHERE u.organization_id = $1 AND u.kind IN ($2, $4) AND u.created_at < now() - $3::interval
		  AND NOT EXISTS (SELECT 1 FROM landingpage p WHERE strpos(p.config::text, u.store_key) > 0)
		RETURNING u.store_key`, org, UploadImage, orphanGrace, UploadDocument)
	if err != nil {
		conn.Release()
		slog.Warn("failed to release unused images", "org", org, "error", err)
		return
	}
	var keys []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			keys = append(keys, k)
		}
	}
	rows.Close()
	conn.Release() // before the object-store round-trips
	DeleteStored(ctx, keys)
}
