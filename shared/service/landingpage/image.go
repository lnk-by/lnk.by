package landingpage

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
)

// MaxImageBytes is the platform's largest upload (entitlement.MaxUploadCeilingMB); a plan's own per-file
// limit (max_upload_mb) is checked by the caller before the upload is read (docs/UPLOADS.md).
const MaxImageBytes = entitlement.MaxUploadCeilingMB * MB

// imageContentTypes is the allow-list of image extensions and their content types.
var imageContentTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
}

// validateImage checks an uploaded page image and returns its (lower-case) extension and content type.
func validateImage(filename string, content []byte) (ext, contentType string, err error) {
	switch {
	case len(content) == 0:
		return "", "", fmt.Errorf("%w: the image is empty", service.ErrValidation)
	case len(content) > MaxImageBytes:
		return "", "", fmt.Errorf("%w: the image exceeds %d bytes", service.ErrValidation, MaxImageBytes)
	}

	ext = strings.ToLower(filepath.Ext(filename))
	contentType, ok := imageContentTypes[ext]
	if !ok {
		return "", "", fmt.Errorf("%w: unsupported image type %q (allowed: png, jpg, gif, webp, svg)", service.ErrValidation, ext)
	}

	// Guard against a non-image masquerading by extension. SVG sniffs as XML/text, so it is
	// trusted by extension; raster types must sniff as an image.
	if ext != ".svg" {
		if sniffed := http.DetectContentType(content); !strings.HasPrefix(sniffed, "image/") {
			return "", "", fmt.Errorf("%w: the file content is not an image (%s)", service.ErrValidation, sniffed)
		}
	}
	return ext, contentType, nil
}

// SaveImage stores an uploaded page image for an organization and returns the root-relative
// path used to reference it from a page config (e.g. "/landingpages/images/<org>/<id>.png").
// The file itself is written to the configured store (filesystem or S3); only the returned
// path is persisted — inside the page config, like any other slot value. It is not counted against
// the organization's storage: StoreImage is the upload path that is.
func SaveImage(ctx context.Context, orgID uuid.UUID, filename string, content []byte) (string, error) {
	ext, contentType, err := validateImage(filename, content)
	if err != nil {
		return "", err
	}
	key := fmt.Sprintf("landingpages/images/%s/%s%s", orgID, service.UUID(), ext)
	if err := store.PutBytes(ctx, key, content, contentType); err != nil {
		return "", fmt.Errorf("failed to store image: %w", err)
	}
	return "/" + key, nil
}

// StoreImage is the upload of a page image: it checks the file, shrinks a raster image (ShrinkImage),
// checks that the result fits the organization's storage quota, stores it and counts it
// (docs/UPLOADS.md). Returns the path for the page config.
func StoreImage(ctx context.Context, orgID uuid.UUID, filename string, content []byte) (string, error) {
	ext, _, err := validateImage(filename, content)
	if err != nil {
		return "", err
	}
	content, outExt, err := ShrinkImage(ext, content)
	if err != nil {
		return "", err
	}
	filename = strings.TrimSuffix(filename, filepath.Ext(filename)) + outExt
	if err := CheckStorage(ctx, &orgID, int64(len(content)), ""); err != nil {
		return "", err
	}
	path, err := SaveImage(ctx, orgID, filename, content)
	if err != nil {
		return "", err
	}
	key := strings.TrimPrefix(path, "/")
	if err := RecordUpload(ctx, &orgID, key, UploadImage, int64(len(content))); err != nil {
		DeleteStored(ctx, []string{key})
		return "", err
	}
	return path, nil
}

// LoadImageBytes reads a stored page image by the root-relative path kept in a page's config, e.g.
// "/landingpages/images/<org>/<id>.png" — used to render the page's own photo/avatar/logo into a
// preview card.
func LoadImageBytes(ctx context.Context, path string) ([]byte, error) {
	return store.GetBytes(ctx, strings.TrimPrefix(path, "/"))
}

// previewImageKey is the store key of a short link's re-hosted preview thumbnail.
func previewImageKey(key string) string { return "landingpages/images/previews/" + key + ".jpg" }

// SavePreviewImage stores a re-hosted/resized link-preview thumbnail (JPEG) for a short-link key and
// returns its public root-relative URL, under the same publicly-served images prefix. Overwrites any
// previous thumbnail for that key, so a refresh doesn't accumulate files.
func SavePreviewImage(ctx context.Context, key string, jpeg []byte) (path string, err error) {
	// Best-effort: a store misconfiguration (e.g. an uninitialised S3 client, as in tests) is turned
	// into an error rather than a panic, so a background capture goroutine can't crash the process.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("preview image store failed: %v", r)
		}
	}()
	if perr := store.PutBytes(ctx, previewImageKey(key), jpeg, "image/jpeg"); perr != nil {
		return "", fmt.Errorf("failed to store preview image: %w", perr)
	}
	return "/" + previewImageKey(key), nil
}

// DeletePreviewImage removes a short link's re-hosted preview thumbnail from the store (no-op if there
// never was one). Called when the short link is deleted so the file doesn't orphan. Best-effort: a
// store misconfiguration (e.g. an uninitialised client) is turned into an error rather than a panic,
// so it can never break the caller (incl. a background cleanup goroutine).
func DeletePreviewImage(ctx context.Context, key string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("preview image delete failed: %v", r)
		}
	}()
	return store.Delete(ctx, previewImageKey(key))
}

// CustomPreviewImageKey is the store key of the image a link owner uploaded for the link's preview.
// Kept apart from the captured thumbnail, so a re-capture (which overwrites that one) never touches it.
func CustomPreviewImageKey(key string) string {
	return "landingpages/images/previews/" + key + "-custom.jpg"
}

// SaveCustomPreviewImage stores a link owner's (already resized) preview image for a short-link key
// and returns its public root-relative URL. Overwrites the previous custom image of that key.
func SaveCustomPreviewImage(ctx context.Context, key string, jpeg []byte) (path string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("custom preview image store failed: %v", r)
		}
	}()
	if perr := store.PutBytes(ctx, CustomPreviewImageKey(key), jpeg, "image/jpeg"); perr != nil {
		return "", fmt.Errorf("failed to store custom preview image: %w", perr)
	}
	return "/" + CustomPreviewImageKey(key), nil
}

// DeleteCustomPreviewImage removes a short link's custom preview image (no-op if there is none).
// Best-effort and panic-safe, like DeletePreviewImage.
func DeleteCustomPreviewImage(ctx context.Context, key string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("custom preview image delete failed: %v", r)
		}
	}()
	return store.Delete(ctx, CustomPreviewImageKey(key))
}
