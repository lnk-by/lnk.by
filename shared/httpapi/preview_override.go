package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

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
//
// The automatic refresh policy of an organization (docs/LINK_PREVIEW.md, "Automatic refresh"):
//
//	GET /organizations/:id/preview-settings  {refreshDays, platformDefaultDays, planMinDays, effectiveDays} — any member
//	PUT /organizations/:id/preview-settings  {"refreshDays": null|0|N} — org admin or superadmin
func registerPreviewOverrideRoutes(router gin.IRouter) {
	router.GET("/organizations/:id/preview-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			p, err := preview.PolicyFor(c.Request.Context(), &orgID)
			respond(c, http.StatusOK, p, err)
		}
	})
	router.PUT("/organizations/:id/preview-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok || !requireOrgAdmin(c, orgID) {
			return
		}
		var body struct {
			RefreshDays *int `json:"refreshDays"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid preview settings: %w", service.ErrValidation, err))
			return
		}
		p, err := preview.SetOrgRefreshDays(c.Request.Context(), orgID, body.RefreshDays)
		respond(c, http.StatusOK, p, err)
	})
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
	st, err := shortURLPreviewState(c, su)
	respond(c, http.StatusOK, st, err)
}

// shortURLPreviewState is a link's preview state with its automatic-refresh context: whether the link
// can be refreshed at all and its organization's effective interval.
func shortURLPreviewState(c *gin.Context, su *shorturl.ShortURL) (preview.State, error) {
	ctx := c.Request.Context()
	st, err := preview.LoadState(ctx, su.Key)
	if err != nil {
		return st, err
	}
	t := strings.ToLower(su.Target)
	st.Refreshable = su.LandingPageID == nil && su.RouterID == nil && (strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://"))
	if p, perr := preview.PolicyFor(ctx, su.OrganizationID); perr == nil {
		st.RefreshDays = p.EffectiveDays
	}
	return st, nil
}

// editableShortURLPreview loads a link of the active org whose preview the caller may change.
func editableShortURLPreview(c *gin.Context) (*shorturl.ShortURL, bool) {
	return editableShortURLPreviewOf(c, c.Param("id"))
}

// editableShortURLPreviewOf is editableShortURLPreview of the link id (key or id).
func editableShortURLPreviewOf(c *gin.Context, id string) (*shorturl.ShortURL, bool) {
	su, ok := retrieveShortURLInOrgByID(c, id)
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
	raw, err := c.GetRawData()
	if err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid preview: %w", service.ErrValidation, err))
		return
	}
	// autoRefresh (false = keep this preview) is optional; a body with only autoRefresh leaves the custom
	// values as they are, any other body replaces them.
	var body struct {
		preview.Override
		AutoRefresh *bool `json:"autoRefresh"`
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid preview: %w", service.ErrValidation, err))
		return
	}
	_ = json.Unmarshal(raw, &fields)
	onlyAutoRefresh := body.AutoRefresh != nil && len(fields) == 1
	ctx := c.Request.Context()
	textChanged := false
	if !onlyAutoRefresh {
		if textChanged, err = preview.SetOverride(ctx, su.Key, body.Override); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
	}
	if body.AutoRefresh != nil {
		if err := preview.SetAutoRefresh(ctx, su.Key, *body.AutoRefresh); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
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
	_, content, ok := readUploadedFile(c, su.OrganizationID)
	if !ok {
		return
	}
	setCustomPreviewImage(c, su, content)
}

// setCustomPreviewImage stores a link's custom preview image and answers the link's preview state; the
// "preview" upload purpose (uploads.go) and the multipart endpoint above share it.
func setCustomPreviewImage(c *gin.Context, su *shorturl.ShortURL, content []byte) {
	if err := preview.SetCustomImage(c.Request.Context(), su.OrganizationID, su.Key, content); err != nil {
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
	st, err := shortURLPreviewState(c, su)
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
	landingpage.ForgetUpload(ctx, landingpage.CustomPreviewImageKey(key))
}
