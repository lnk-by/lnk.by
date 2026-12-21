package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/preview"
	"github.com/lnk.by/shared/service/shorturl"
)

// Editable link preview (docs/LINK_PREVIEW.md): the owner's custom title, description and image for a
// link's messenger card, on top of the captured one.
//
//	GET    /shorturls/:id/preview        the preview state (automatic, custom, effective) — any org member
//	PUT    /shorturls/:id/preview        set the custom title/description, keep or remove the custom image
//	DELETE /shorturls/:id/preview        reset all to automatic
//	POST   /shorturls/:id/preview/image  upload a custom image (multipart "file")
//
// (POST /shorturls/:id/preview re-captures the automatic preview.) Changes are for the link's creator or
// an org admin, like editing the link itself.
func registerPreviewOverrideRoutes(router gin.IRouter) {
	router.GET("/shorturls/:id/preview", func(c *gin.Context) {
		if requireActiveOrg(c) {
			getShortURLPreview(c)
		}
	})
	router.PUT("/shorturls/:id/preview", func(c *gin.Context) {
		if requireActiveOrg(c) {
			setShortURLPreview(c)
		}
	})
	router.DELETE("/shorturls/:id/preview", func(c *gin.Context) {
		if requireActiveOrg(c) {
			resetShortURLPreview(c)
		}
	})
	router.POST("/shorturls/:id/preview/image", func(c *gin.Context) {
		if requireActiveOrg(c) {
			uploadShortURLPreviewImage(c)
		}
	})
}

func getShortURLPreview(c *gin.Context) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return
	}
	st, err := preview.LoadState(c.Request.Context(), su.Key)
	respond(c, http.StatusOK, st, err)
}

// editableShortURLPreview loads a link of the active org whose preview the caller may change.
func editableShortURLPreview(c *gin.Context) (*shorturl.ShortURL, bool) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return nil, false
	}
	if !authzOf(c).IsOrgAdmin() {
		if _, ownerID := su.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can change the link preview")
			return nil, false
		}
	}
	return su, true
}

func setShortURLPreview(c *gin.Context) {
	su, ok := editableShortURLPreview(c)
	if !ok {
		return
	}
	var body preview.Override
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid preview: %w", service.ErrValidation, err))
		return
	}
	textChanged, err := preview.SetOverride(c.Request.Context(), su.Key, body)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respondPreviewState(c, su, textChanged)
}

func resetShortURLPreview(c *gin.Context) {
	su, ok := editableShortURLPreview(c)
	if !ok {
		return
	}
	textChanged, err := preview.ResetOverride(c.Request.Context(), su.Key)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respondPreviewState(c, su, textChanged)
}

func uploadShortURLPreviewImage(c *gin.Context) {
	su, ok := editableShortURLPreview(c)
	if !ok {
		return
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: a multipart 'file' field is required", service.ErrValidation))
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to open uploaded file: %w", err))
		return
	}
	defer func() { _ = f.Close() }()
	content, err := io.ReadAll(io.LimitReader(f, landingpage.MaxImageBytes+1))
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read uploaded file: %w", err))
		return
	}
	if err := preview.SetCustomImage(c.Request.Context(), su.Key, content); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respondPreviewState(c, su, false)
}

// respondPreviewState answers a preview change with the link's new state. When the custom text changed
// and the automatic image is our generated card, the card is first redrawn with the new text — locally,
// from the stored capture, without fetching the site (a re-hosted og:image carries no text, so it is
// left alone).
func respondPreviewState(c *gin.Context, su *shorturl.ShortURL, textChanged bool) {
	ctx := c.Request.Context()
	if textChanged {
		if st, err := preview.LoadState(ctx, su.Key); err == nil && st.Generated {
			if rerr := redrawShortURLPreview(c, su); rerr != nil { // the custom values are saved; only the redraw failed
				slog.Warn("preview card redraw failed", "key", su.Key, "error", rerr)
			}
		}
	}
	st, err := preview.LoadState(ctx, su.Key)
	respond(c, http.StatusOK, st, err)
}

// redrawShortURLPreview redraws a link's generated card with the current custom text: a landing-page
// link's from the page (local), a plain link's from the captured text stored in link_preview (no fetch).
// Only a link with no redrawable capture (none, or one from before migration 0040) is re-captured.
func redrawShortURLPreview(c *gin.Context, su *shorturl.ShortURL) error {
	if su.LandingPageID != nil || su.Target == "" {
		return recaptureShortURLPreview(c, su)
	}
	err := preview.Redraw(c.Request.Context(), su.Key, su.Target)
	if errors.Is(err, preview.ErrNeedsCapture) {
		return recaptureShortURLPreview(c, su)
	}
	return err
}

// recaptureShortURLPreview re-captures a link's automatic preview now (synchronously): a landing-page
// link's card from the page's content, a plain link's from its target. The owner's overrides are kept.
func recaptureShortURLPreview(c *gin.Context, su *shorturl.ShortURL) error {
	ctx := c.Request.Context()
	switch {
	case su.LandingPageID != nil:
		p, err := service.Retrieve(ctx, landingpage.RetrieveSQL, su.LandingPageID.String(), authzOf(c).OrgScope(),
			func(p *landingpage.LandingPage) (*landingpage.LandingPage, error) { return p, nil })
		if err != nil {
			return err
		}
		preview.CaptureLandingPage(ctx, su.Key, p)
	case su.Target != "":
		_, err := preview.Refresh(ctx, su.Key, su.Target)
		return err
	}
	return nil
}

// deleteShortURLPreviewImages removes a deleted link's captured thumbnail and custom preview image.
// Best-effort, after the row is gone.
func deleteShortURLPreviewImages(ctx context.Context, key string) {
	_ = landingpage.DeletePreviewImage(ctx, key)
	_ = landingpage.DeleteCustomPreviewImage(ctx, key)
}
