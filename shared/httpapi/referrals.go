package httpapi

// Referral bonus routes (docs/REFERRALS.md): the customer side (terms, referral link, invitations, the
// referral list, claiming an invitation or link after sign-up) and the superadmin side (the bonus formula
// with its live value check, the referral list with approve / revoke, additive grants on an organization).

import (
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/referral"
	"github.com/lnk.by/shared/service/shorturl"
)

func registerReferralRoutes(router *gin.Engine) {
	// --- customer side ---
	router.GET("/referral-bonus", func(c *gin.Context) {
		if !requireUser(c) {
			return
		}
		org, ok := referralOrg(c, false)
		if !ok {
			return
		}
		t, err := referral.TermsFor(c.Request.Context(), org)
		respond(c, http.StatusOK, t, err)
	})
	router.GET("/me/referral-link", func(c *gin.Context) {
		if requireUser(c) && requireReferrals(c) {
			referralLink(c)
		}
	})
	router.PUT("/me/referral-link", func(c *gin.Context) {
		if !requireUser(c) || !requireReferrals(c) {
			return
		}
		var body struct {
			BonusOrgID uuid.UUID `json:"bonusOrgId"`
		}
		if err := c.ShouldBindJSON(&body); err != nil || body.BonusOrgID == uuid.Nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: bonusOrgId is required", service.ErrValidation))
			return
		}
		if _, err := referral.SetLinkOrg(c.Request.Context(), principalOf(c).ID, body.BonusOrgID); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		referralLink(c)
	})
	router.POST("/me/referral-link/rotate", func(c *gin.Context) {
		if !requireUser(c) || !requireReferrals(c) {
			return
		}
		if _, err := referral.RotateLink(c.Request.Context(), principalOf(c).ID); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		// the old short link pointed at the old code: make a new one
		_ = referral.SetLinkShortKey(c.Request.Context(), principalOf(c).ID, nil)
		referralLink(c)
	})
	router.GET("/referrals", func(c *gin.Context) {
		if !requireUser(c) {
			return
		}
		org, ok := referralOrg(c, true)
		if !ok {
			return
		}
		list, err := referral.ListMine(c.Request.Context(), principalOf(c).ID, org)
		respond(c, http.StatusOK, list, err)
	})
	router.POST("/referrals", func(c *gin.Context) {
		if requireUser(c) && requireReferrals(c) {
			referralInvite(c)
		}
	})
	router.DELETE("/referrals/:id", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireUser(c) {
			respond(c, http.StatusNoContent, nil, referral.Withdraw(c.Request.Context(), principalOf(c).ID, id))
		}
	})
	router.POST("/referrals/claim", func(c *gin.Context) {
		if !requireUser(c) || !requireReferrals(c) {
			return
		}
		var body struct {
			Invite string `json:"invite"`
			Ref    string `json:"ref"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invite or ref is required", service.ErrValidation))
			return
		}
		r, err := referral.Claim(c.Request.Context(), principalOf(c).ID, body.Invite, body.Ref, time.Now())
		referral.FlushNotices(c.Request.Context())
		if r != nil {
			r.ReferrerID, r.BonusOrgID, r.BonusOrgName, r.ReferrerEmail = nil, nil, "", "" // the invitee's view
		}
		respond(c, http.StatusOK, gin.H{"referral": r}, err)
	})
	router.GET("/referral-invites/:token", func(c *gin.Context) {
		info, err := referral.DescribeInvite(c.Request.Context(), c.Param("token"))
		respond(c, http.StatusOK, info, err)
	})

	// --- superadmin ---
	router.GET("/admin/referral-bonus", func(c *gin.Context) {
		if !requireSuperadmin(c) {
			return
		}
		cfg, err := referral.GetConfig(c.Request.Context())
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		ev, err := referral.Evaluate(c.Request.Context(), cfg, referral.GetSettings(c.Request.Context()))
		respond(c, http.StatusOK, ev, err)
	})
	router.POST("/admin/referral-bonus/check", func(c *gin.Context) {
		if body, ok := bindReferralConfig(c); ok {
			ev, err := referral.CheckConfig(c.Request.Context(), body.Config, body.Settings)
			respond(c, http.StatusOK, ev, err)
		}
	})
	router.PUT("/admin/referral-bonus", func(c *gin.Context) {
		if body, ok := bindReferralConfig(c); ok {
			ev, err := referral.SaveAll(c.Request.Context(), body.Config, body.Settings, principalOf(c).ID)
			if err != nil && errors.Is(err, service.ErrValidation) && len(ev.Currencies) > 0 {
				// refused by the value check: answer with the evaluation so the editor can show why
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "evaluation": ev})
				return
			}
			respond(c, http.StatusOK, ev, err)
		}
	})
	router.GET("/admin/referrals", func(c *gin.Context) {
		if !requireSuperadmin(c) {
			return
		}
		f := referral.AdminFilter{Status: c.Query("status"), Reason: c.Query("reason"), Query: c.Query("q")}
		f.Limit, _ = strconv.Atoi(c.Query("limit"))
		f.Offset, _ = strconv.Atoi(c.Query("offset"))
		if s := c.Query("org"); s != "" {
			id, err := uuid.FromString(s)
			if err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: org must be an id", service.ErrValidation))
				return
			}
			f.Org = &id
		}
		list, total, err := referral.AdminList(c.Request.Context(), f)
		respond(c, http.StatusOK, gin.H{"referrals": list, "total": total}, err)
	})
	router.GET("/admin/referrals/:id", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			r, err := referral.Get(c.Request.Context(), id)
			respond(c, http.StatusOK, r, err)
		}
	})
	router.POST("/admin/referrals/:id/approve", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			r, err := referral.Approve(c.Request.Context(), id, time.Now())
			respond(c, http.StatusOK, r, err)
		}
	})
	router.POST("/admin/referrals/:id/revoke", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			r, err := referral.Revoke(c.Request.Context(), id, time.Now())
			respond(c, http.StatusOK, r, err)
		}
	})
	// development aid with the fake payment provider: end a referral's hold now
	router.POST("/admin/referrals/:id/release-hold", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) && requireTestProvider(c) {
			r, err := referral.ReleaseHoldNow(c.Request.Context(), id, time.Now())
			respond(c, http.StatusOK, r, err)
		}
	})
	router.POST("/admin/referrals/run", func(c *gin.Context) {
		if requireSuperadmin(c) {
			n, err := referral.RunDue(c.Request.Context(), time.Now())
			respond(c, http.StatusOK, gin.H{"changed": n}, err)
		}
	})
	// apply the current formula to every organization now (instead of at its next referral event)
	router.POST("/admin/referrals/resync", func(c *gin.Context) {
		if requireSuperadmin(c) {
			res, err := referral.Resync(c.Request.Context(), time.Now())
			respond(c, http.StatusOK, res, err)
		}
	})
	router.GET("/organizations/:id/grants", func(c *gin.Context) {
		if org, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			gs, err := referral.ListGrants(c.Request.Context(), org)
			respond(c, http.StatusOK, gs, err)
		}
	})
	router.POST("/organizations/:id/grants", func(c *gin.Context) {
		org, ok := parseUUIDParam(c, "id")
		if !ok || !requireSuperadmin(c) {
			return
		}
		var in referral.GrantInput
		if err := c.ShouldBindJSON(&in); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: %v", service.ErrValidation, err))
			return
		}
		g, err := referral.AddGrant(c.Request.Context(), org, in, principalOf(c).ID, time.Now())
		respond(c, http.StatusCreated, g, err)
	})
	router.DELETE("/organizations/:id/grants/:gid", func(c *gin.Context) {
		org, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		if gid, ok := parseUUIDParam(c, "gid"); ok && requireSuperadmin(c) {
			respond(c, http.StatusNoContent, nil, referral.EndGrant(c.Request.Context(), org, gid))
		}
	})
}

type referralConfigBody struct {
	Config   referral.Config         `json:"config"`
	Settings *referral.SettingsInput `json:"settings"`
}

func bindReferralConfig(c *gin.Context) (referralConfigBody, bool) {
	var body referralConfigBody
	if !requireSuperadmin(c) {
		return body, false
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: %v", service.ErrValidation, err))
		return body, false
	}
	return body, true
}

// requireReferrals: the customer-side actions exist only while the program is on (referral.enabled).
func requireReferrals(c *gin.Context) bool {
	if !referral.GetSettings(c.Request.Context()).Enabled {
		abort(c, http.StatusForbidden, "the Referral bonus is not available")
		return false
	}
	return true
}

// referralOrg is the organization in ?orgId= (else the active one, when the caller is a member of it).
// adminOnly: the caller must admin it (it decides whose referrals are listed); otherwise membership is
// enough (terms and standing). nil = none.
func referralOrg(c *gin.Context, adminOnly bool) (*uuid.UUID, bool) {
	var org *uuid.UUID
	if s := c.Query("orgId"); s != "" {
		id, err := uuid.FromString(s)
		if err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: orgId must be an id", service.ErrValidation))
			return nil, false
		}
		org = &id
	} else if ac := authzOf(c); ac.HasActiveOrg() || ac.IsSuperadmin() {
		org = ac.OrgID
	}
	if org == nil {
		return nil, true
	}
	if adminOnly {
		if role, ok := orgRoleOf(c, *org); !(ok && role == "admin") && !authzOf(c).IsSuperadmin() {
			return nil, true // list only the caller's own referrals
		}
		return org, true
	}
	if !requireOrgMember(c, *org) {
		return nil, false
	}
	return org, true
}

// referralLinkView is the referral link with its URLs.
type referralLinkView struct {
	referral.Link
	URL      string `json:"url"`      // the sign-up URL with the code
	ShortURL string `json:"shortUrl"` // the lnk.by short link to it (empty when none could be made)
}

// referralLink answers the caller's referral link, making its lnk.by short link (in the bonus
// organization, so its clicks show up there) when there is none yet. A short link that can't be made
// (e.g. the organization's link quota is full) is skipped: the plain URL works the same.
func referralLink(c *gin.Context) {
	ctx := c.Request.Context()
	me := principalOf(c).ID
	l, _, err := referral.GetLink(ctx, me, authzOf(c).OwnerOrg())
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	v := referralLinkView{Link: *l, URL: appBaseURL(c) + "/join?ref=" + l.Code}
	if l.ShortKey == nil && l.BonusOrgID != nil {
		body := fmt.Appendf(nil, `{"target":%q}`, v.URL)
		if su, err := shorturl.CreateShortURL(ctx, body, l.BonusOrgID, &me); err == nil {
			key := su.Key
			if err := referral.SetLinkShortKey(ctx, me, &key); err == nil {
				v.ShortKey = &key
			}
		} else {
			slog.Info("referral link: no short link", "error", err)
		}
	}
	if v.ShortKey != nil {
		v.ShortURL = shortURLBase(c) + "/" + *v.ShortKey
	}
	respond(c, http.StatusOK, v, nil)
}

// referralInvite sends a platform invitation by email for the bonus organization (default: the active one).
func referralInvite(c *gin.Context) {
	var body struct {
		Email      string     `json:"email"`
		BonusOrgID *uuid.UUID `json:"bonusOrgId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Email == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email is required", service.ErrValidation))
		return
	}
	org := body.BonusOrgID
	if org == nil {
		org = authzOf(c).OwnerOrg()
	}
	if org == nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: bonusOrgId is required", service.ErrValidation))
		return
	}
	if !requireOrgAdmin(c, *org) {
		return
	}
	ctx := c.Request.Context()
	r, token, err := referral.Invite(ctx, principalOf(c).ID, *org, body.Email, time.Now())
	if errors.Is(err, referral.ErrTooManyInvites) {
		abort(c, http.StatusTooManyRequests, "you've sent the most invitations for today; try again tomorrow")
		return
	}
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	name := principalOf(c).Email
	if info, err := referral.DescribeInvite(ctx, token); err == nil && info.Referrer != "" {
		name = info.Referrer
	}
	link := appBaseURL(c) + "/join?invite=" + token
	// a fixed template: the referrer's name, no free text (docs/REFERRALS.md, "Platform invites as a spam channel")
	subject := name + " invites you to lnk.by"
	text := name + " invites you to try lnk.by — short links, QR codes, landing pages and analytics.\n\nAccept the invitation:\n" + link +
		"\n\nIf you weren't expecting this, you can ignore it."
	htmlBody := "<p>" + html.EscapeString(name) + " invites you to try lnk.by — short links, QR codes, landing pages and analytics.</p>" +
		"<p><a href=\"" + link + "\">Accept the invitation</a></p><p>" + link + "</p>"
	sendErr := appMailer().Send(ctx, r.Invitee, subject, text, htmlBody)
	if sendErr != nil {
		slog.Warn("referral invitation not sent", "error", sendErr)
	}
	respond(c, http.StatusCreated, gin.H{"referral": r, "sent": sendErr == nil}, nil)
}
