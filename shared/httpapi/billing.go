package httpapi

// Billing routes (docs/BILLING.md): the customer side (catalog, quote, checkout, subscription,
// payments, provider webhooks), the fake provider's checkout page API, and the superadmin price lists
// and billing settings. The org is the active one (X-Org-Id).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/billing"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/stats"
)

func registerBillingRoutes(router *gin.Engine) {
	// --- customer side ---
	router.GET("/billing/catalog", billingCatalog)
	router.POST("/billing/quote", billingQuote)
	router.POST("/billing/checkout", func(c *gin.Context) {
		if org, ok := requireBillingAdmin(c); ok {
			billingCheckout(c, org)
		}
	})
	router.GET("/billing/subscription", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if org, ok := billingOrg(c); ok {
			billingSubscription(c, org)
		}
	})
	router.POST("/billing/subscription/cancel", func(c *gin.Context) {
		if org, ok := requireBillingAdmin(c); ok {
			sub, err := billing.Cancel(c.Request.Context(), org)
			respond(c, http.StatusOK, sub, err)
		}
	})
	router.POST("/billing/subscription/resume", func(c *gin.Context) {
		if org, ok := requireBillingAdmin(c); ok {
			sub, err := billing.Resume(c.Request.Context(), org)
			respond(c, http.StatusOK, sub, err)
		}
	})
	router.GET("/billing/payments", func(c *gin.Context) {
		if org, ok := requireBillingAdmin(c); ok {
			ps, err := billing.ListOrgPayments(c.Request.Context(), org)
			respond(c, http.StatusOK, ps, err)
		}
	})
	// Custom plans: an org admin composes plans for the active organization.
	router.POST("/billing/plans", func(c *gin.Context) {
		if org, ok := requireBillingAdmin(c); ok {
			saveComposition(c, org, nil)
		}
	})
	router.PUT("/billing/plans/:plan", func(c *gin.Context) {
		if level, ok := parsePlanLevel(c); ok {
			if org, ok := requireBillingAdmin(c); ok {
				saveComposition(c, org, &level)
			}
		}
	})
	router.DELETE("/billing/plans/:plan", func(c *gin.Context) {
		if level, ok := parsePlanLevel(c); ok {
			if org, ok := requireBillingAdmin(c); ok {
				err := billing.DeleteComposition(c.Request.Context(), billing.Composer{OrgID: org, Superadmin: authzOf(c).IsSuperadmin()}, level)
				respond(c, http.StatusNoContent, nil, err)
			}
		}
	})
	router.GET("/billing/plans/:plan/composition", func(c *gin.Context) {
		if level, ok := parsePlanLevel(c); ok {
			var org *uuid.UUID
			if !principalOf(c).IsAnonymous() {
				org = authzOf(c).OwnerOrg()
			}
			cmp, err := billing.CompositionOf(c.Request.Context(), org, authzOf(c).IsSuperadmin(), level)
			respond(c, http.StatusOK, cmp, err)
		}
	})
	// Provider events: no auth; the provider's signature is checked by ParseWebhook.
	router.POST("/billing/webhook/:provider", billingWebhook)
	// The providers offered for a billing country (the checkout dialog), and a provider's public browser
	// settings (Paddle's checkout page).
	router.GET("/billing/payment-options", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if org, ok := billingOrg(c); ok {
			billingPaymentOptions(c, org)
		}
	})
	// open: Paddle's emails link to its checkout page (payment method updates) without a lnk.by session,
	// and the settings are public by design
	router.GET("/billing/providers/:provider/client-config", billingClientConfig)
	// Superadmin: the geo rules (billing country → providers) and every provider's status.
	router.GET("/billing/provider-rules", func(c *gin.Context) {
		if requireSuperadmin(c) {
			respond(c, http.StatusOK, providerRulesView(c), nil)
		}
	})
	router.PUT("/billing/provider-rules", func(c *gin.Context) {
		if requireSuperadmin(c) {
			var body payment.Rules
			if err := c.ShouldBindJSON(&body); err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: rules and default are required", service.ErrValidation))
				return
			}
			if _, err := billing.SetProviderRules(c.Request.Context(), body, principalOf(c).ID); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
			respond(c, http.StatusOK, providerRulesView(c), nil)
		}
	})

	// --- the fake provider's checkout page (development) ---
	router.GET("/billing/fake/checkouts/:id", func(c *gin.Context) {
		if p, ok := fakePayment(c); ok {
			respond(c, http.StatusOK, gin.H{"payment": p, "test": true}, nil)
		}
	})
	router.POST("/billing/fake/checkouts/:id/pay", func(c *gin.Context) { fakeCheckoutResult(c, true) })
	router.POST("/billing/fake/checkouts/:id/decline", func(c *gin.Context) { fakeCheckoutResult(c, false) })
	// Superadmin dev switches: decline this org's renewals; make its renewal (or retry) due now.
	router.PUT("/billing/fake/decline/:orgId", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "orgId"); ok && requireSuperadmin(c) && requireTestProvider(c) {
			var body struct {
				Decline bool `json:"decline"`
			}
			if err := c.ShouldBindJSON(&body); err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: decline is required", service.ErrValidation))
				return
			}
			err := payment.SetFakeDeclines(c.Request.Context(), orgID, body.Decline)
			respond(c, http.StatusOK, gin.H{"decline": body.Decline}, err)
		}
	})
	router.POST("/billing/fake/renew/:orgId", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "orgId"); ok && requireSuperadmin(c) && requireTestProvider(c) {
			sub, err := billing.ExpireNow(c.Request.Context(), orgID, time.Now())
			respond(c, http.StatusOK, sub, err)
		}
	})

	// --- superadmin: the billing manager (every payment across organizations) ---
	router.GET("/admin/payments", func(c *gin.Context) {
		if requireSuperadmin(c) {
			adminPayments(c)
		}
	})
	router.GET("/admin/payments.csv", func(c *gin.Context) {
		if requireSuperadmin(c) {
			adminPaymentsCSV(c)
		}
	})
	router.POST("/admin/payments/:id/refunds", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			adminRefund(c, id)
		}
	})
	router.GET("/admin/organizations/:id/subscription", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			sub, err := billing.AdminGetSubscription(c.Request.Context(), orgID)
			prov := activeProviderInfo()
			if sub != nil {
				prov = providerInfoOf(sub.Provider)
			}
			out := gin.H{"subscription": sub, "provider": prov}
			if p := prov; p != nil && p.Test {
				if on, derr := payment.FakeDeclines(c.Request.Context(), orgID); derr == nil {
					out["fakeDeclines"] = on
				}
			}
			respond(c, http.StatusOK, out, err)
		}
	})

	// --- superadmin: price lists and settings ---
	router.GET("/billing/plan-prices", func(c *gin.Context) {
		if requireSuperadmin(c) {
			ps, err := billing.ListPlanPrices(c.Request.Context())
			respond(c, http.StatusOK, ps, err)
		}
	})
	router.PUT("/plans/:plan/prices", func(c *gin.Context) {
		if level, ok := parsePlanLevel(c); ok && requireSuperadmin(c) {
			var body []billing.PlanPrice
			if err := c.ShouldBindJSON(&body); err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: a list of prices is required", service.ErrValidation))
				return
			}
			ps, err := billing.SetPlanPrices(c.Request.Context(), level, body)
			respond(c, http.StatusOK, ps, err)
		}
	})
	router.PUT("/plans/:plan/access", func(c *gin.Context) {
		if level, ok := parsePlanLevel(c); ok && requireSuperadmin(c) {
			var body billing.AccessInput
			if err := c.ShouldBindJSON(&body); err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid plan access", service.ErrValidation))
				return
			}
			p, err := billing.SetPlanAccess(c.Request.Context(), level, body)
			respond(c, http.StatusOK, p, err)
		}
	})
	router.GET("/billing/features", func(c *gin.Context) {
		fs, err := billing.ListFeatures(c.Request.Context())
		respond(c, http.StatusOK, fs, err)
	})
	router.PUT("/billing/features/:feature/options", func(c *gin.Context) {
		if requireSuperadmin(c) {
			var body []billing.FeatureOption
			if err := c.ShouldBindJSON(&body); err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: a list of options is required", service.ErrValidation))
				return
			}
			f, err := billing.SetFeatureOptions(c.Request.Context(), c.Param("feature"), body)
			respond(c, http.StatusOK, f, err)
		}
	})
	router.GET("/billing/composition", func(c *gin.Context) {
		if requireSuperadmin(c) {
			cur := strings.ToUpper(strings.TrimSpace(c.Query("currency")))
			if cur == "" {
				cur = "USD"
			}
			cmp, err := billing.CompareWithComposition(c.Request.Context(), cur)
			respond(c, http.StatusOK, cmp, err)
		}
	})
	router.GET("/billing/settings", func(c *gin.Context) {
		if requireSuperadmin(c) {
			respond(c, http.StatusOK, billing.GetSettings(c.Request.Context()), nil)
		}
	})
	router.PUT("/billing/settings", func(c *gin.Context) {
		if requireSuperadmin(c) {
			var body billing.Settings
			if err := c.ShouldBindJSON(&body); err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid billing settings", service.ErrValidation))
				return
			}
			s, err := billing.SetSettings(c.Request.Context(), body, principalOf(c).ID)
			respond(c, http.StatusOK, s, err)
		}
	})
}

// billingOrg is the organization billing acts on: the active one (a member's, or the one a superadmin
// selected).
func billingOrg(c *gin.Context) (uuid.UUID, bool) {
	if org := authzOf(c).OwnerOrg(); org != nil {
		return *org, true
	}
	abort(c, http.StatusBadRequest, "select an organization ("+orgIDHeader+")")
	return uuid.Nil, false
}

// requireBillingAdmin: billing actions are for the active organization's admins (or a superadmin).
func requireBillingAdmin(c *gin.Context) (uuid.UUID, bool) {
	if !requireActiveOrg(c) {
		return uuid.Nil, false
	}
	if !authzOf(c).IsOrgAdmin() {
		abort(c, http.StatusForbidden, "organization admin required")
		return uuid.Nil, false
	}
	return billingOrg(c)
}

func requireTestProvider(c *gin.Context) bool {
	p, err := billing.ActiveProvider()
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return false
	}
	if !p.Test() {
		abort(c, http.StatusNotFound, "only with a test payment provider")
		return false
	}
	return true
}

type providerInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Test        bool   `json:"test"`
}

// activeProviderInfo describes the default provider (the catalog's "Test payments" badge).
func activeProviderInfo() *providerInfo {
	p, err := billing.ActiveProvider()
	if err != nil {
		return nil
	}
	return &providerInfo{Name: p.Name(), DisplayName: payment.InfoOf(p.Name()).DisplayName, Test: p.Test()}
}

// providerInfoOf describes a subscription's provider (nil when it is no longer configured).
func providerInfoOf(name string) *providerInfo {
	reg, err := billing.Registry()
	if err != nil {
		return nil
	}
	p, ok := reg.Get(name)
	if !ok {
		return nil
	}
	return &providerInfo{Name: p.Name(), DisplayName: payment.InfoOf(p.Name()).DisplayName, Test: p.Test()}
}

// billingPaymentOptions: the billing country to pre-fill (the query's, else the request's geo country,
// else the organization's expected country, else the browser's language) and the providers offered for it.
func billingPaymentOptions(c *gin.Context, org uuid.UUID) {
	ctx := c.Request.Context()
	country, ok := payment.NormalizeCountry(c.Query("country"))
	if !ok {
		country = ""
		for _, cand := range []string{
			stats.ResolveCountry(ctx, c.GetHeader(stats.EdgeCountryHeader()), c.ClientIP(), nil),
			organization.ExpectedCountry(ctx, org),
			languageCountry(c.GetHeader("Accept-Language")),
		} {
			if cc, ok := payment.NormalizeCountry(cand); ok {
				country = cc
				break
			}
		}
	}
	opts := []billing.PaymentOption{}
	if country != "" {
		var err error
		if opts, err = billing.PaymentOptions(ctx, country); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
	}
	respond(c, http.StatusOK, gin.H{"country": country, "options": opts}, nil)
}

// billingClientConfig: a provider's public browser settings (never a secret), for its checkout page.
func billingClientConfig(c *gin.Context) {
	reg, err := billing.Registry()
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	p, ok := reg.Get(c.Param("provider"))
	cc, has := p.(payment.ClientConfigurer)
	if !ok || !has {
		abort(c, http.StatusNotFound, "this payment provider has no browser settings")
		return
	}
	respond(c, http.StatusOK, cc.ClientConfig(), nil)
}

// providerRulesView is the System settings view of the geo rules: the rules, every known provider with
// whether it is configured, and whether billing is live.
func providerRulesView(c *gin.Context) gin.H {
	r := billing.ProviderRules(c.Request.Context())
	reg, _ := billing.Registry()
	return gin.H{"rules": r.Rules, "default": r.Default, "providers": reg.Statuses(), "live": payment.Live()}
}

// billingCatalog: the plans the caller sees (for everyone, plus the active org's own and current ones)
// with prices in one currency, the currencies offered and the default one. Open (a pricing page needs
// it); with an active org it also says which currency the org is billed in.
func billingCatalog(c *gin.Context) {
	ctx := c.Request.Context()
	offered, err := billing.OfferedCurrencies(ctx)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	var org *uuid.UUID
	if ac := authzOf(c); !principalOf(c).IsAnonymous() {
		org = ac.OwnerOrg()
	}
	var locked *string
	if org != nil {
		if sub, err := billing.GetSubscription(ctx, *org); err == nil && sub.Live() {
			locked = &sub.Currency
		}
	}
	def := defaultCurrency(c, offered, org)
	cur := def
	if locked != nil {
		cur = *locked
	} else if q, ok := payment.NormalizeCurrency(c.Query("currency")); ok && contains(offered, q) {
		cur = q
	}
	settings := billing.GetSettings(ctx)
	out, err := billing.CatalogPlans(ctx, org, authzOf(c).IsSuperadmin(), cur)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusOK, gin.H{
		"currencies":            offered,
		"currency":              cur,
		"defaultCurrency":       def,
		"lockedCurrency":        locked,
		"annualDiscountPercent": settings.AnnualDiscountPercent,
		"provider":              activeProviderInfo(),
		"plans":                 out,
	}, nil)
}

type planChoice struct {
	Plan     *int           `json:"plan"`
	Currency string         `json:"currency"`
	Period   billing.Period `json:"period"`
	// Quote only: an unsaved composition (feature → option value) instead of a plan, and its name.
	Choices map[string]string `json:"choices"`
	Name    string            `json:"name"`
	// Checkout of a first paid plan: the billing country and the provider chosen among those offered.
	BillingCountry string `json:"billingCountry"`
	Provider       string `json:"provider"`
}

func bindPlanChoice(c *gin.Context) (planChoice, bool) {
	var body planChoice
	if err := c.ShouldBindJSON(&body); err != nil || (body.Plan == nil && body.Choices == nil) {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: plan, currency and period are required", service.ErrValidation))
		return body, false
	}
	if body.Period == "" {
		body.Period = billing.Month
	}
	return body, true
}

// billingQuote prices a plan for the active org (or for nobody, signed out) without side effects.
func billingQuote(c *gin.Context) {
	body, ok := bindPlanChoice(c)
	if !ok {
		return
	}
	var org *uuid.UUID
	if !principalOf(c).IsAnonymous() {
		org = authzOf(c).OwnerOrg()
	}
	if body.Plan == nil {
		pv, err := billing.PreviewComposition(c.Request.Context(), org, body.Name, body.Choices, body.Currency, body.Period, time.Now())
		respond(c, http.StatusOK, pv, err)
		return
	}
	pv, err := billing.PreviewChange(c.Request.Context(), org, *body.Plan, body.Currency, body.Period, time.Now())
	respond(c, http.StatusOK, pv, err)
}

// saveComposition saves a composed plan for the active organization: a new one (plan nil) or a change of
// its own (a new version when the plan is in use).
func saveComposition(c *gin.Context, org uuid.UUID, plan *int) {
	var body struct {
		Name    string            `json:"name"`
		Choices map[string]string `json:"choices"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Choices == nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: choices are required", service.ErrValidation))
		return
	}
	by := billing.Composer{OrgID: org, Superadmin: authzOf(c).IsSuperadmin()}
	saved, err := billing.SaveComposition(c.Request.Context(), by, plan, body.Name, body.Choices)
	if err == nil && !by.Superadmin {
		saved.Plan.OwnerOrgID, saved.Plan.OwnerOrgName, saved.Plan.ReplacedBy = nil, nil, nil
	}
	status := http.StatusOK
	if plan == nil || saved.Versioned {
		status = http.StatusCreated
	}
	respond(c, status, saved, err)
}

func billingCheckout(c *gin.Context, org uuid.UUID) {
	body, ok := bindPlanChoice(c)
	if !ok {
		return
	}
	if body.Plan == nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: save the plan before checking out", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	base := appBaseURL(c)
	res, err := billing.Checkout(ctx, billing.CheckoutInput{
		OrgID: org, Plan: *body.Plan, Currency: body.Currency, Period: body.Period,
		Email: principalOf(c).Email, Country: organization.ExpectedCountry(ctx, org),
		SuccessURL: base + "/plan?checkout=success", CancelURL: base + "/plan?checkout=cancel",
		By: principalOf(c).ID, BillingCountry: body.BillingCountry, Provider: strings.ToLower(strings.TrimSpace(body.Provider)),
		AppBaseURL: base, APIBaseURL: apiBaseURL(c), Language: requestLanguage(c),
	}, time.Now())
	if errors.Is(err, billing.ErrPaymentFailed) {
		abort(c, http.StatusPaymentRequired, err.Error())
		return
	}
	respond(c, http.StatusOK, res, err)
}

// apiBaseURL is the API's public origin, for provider webhooks: API_BASE_URL, else the origin this request
// reached (the API itself).
func apiBaseURL(c *gin.Context) string {
	if b := strings.TrimRight(os.Getenv("API_BASE_URL"), "/"); b != "" {
		return b
	}
	scheme := "https"
	if c.Request.TLS == nil && c.GetHeader("X-Forwarded-Proto") == "" {
		scheme = "http"
	}
	return scheme + "://" + c.Request.Host
}

// requestLanguage is the primary language of the request's Accept-Language ("he-IL,he;q=0.9" → "he").
func requestLanguage(c *gin.Context) string {
	tag := strings.TrimSpace(strings.SplitN(strings.SplitN(c.GetHeader("Accept-Language"), ",", 2)[0], ";", 2)[0])
	lang := strings.ToLower(strings.SplitN(strings.ReplaceAll(tag, "_", "-"), "-", 2)[0])
	if len(lang) < 2 || len(lang) > 3 || lang == "*" {
		return ""
	}
	return lang
}

// webhookTimeout bounds a webhook call: ParseWebhook may call the provider's API (with the request's
// context) and is never run inside a database transaction; HandleEvent runs after it.
const webhookTimeout = 25 * time.Second

// billingSubscription: the org's subscription (admins: everything; members: the plan name and status).
func billingSubscription(c *gin.Context, org uuid.UUID) {
	ctx := c.Request.Context()
	sub, err := billing.GetSubscription(ctx, org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ac := authzOf(c)
	prov := activeProviderInfo()
	if sub != nil {
		prov = providerInfoOf(sub.Provider)
	}
	out := gin.H{"plan": ent.Plan, "planName": ent.Name, "provider": prov}
	if sub != nil {
		out["status"] = sub.Status
	}
	if ac.IsOrgAdmin() {
		out["subscription"] = sub
	}
	if ac.IsSuperadmin() {
		if p := prov; p != nil && p.Test {
			on, err := payment.FakeDeclines(ctx, org)
			if err == nil {
				out["fakeDeclines"] = on
			}
		}
	}
	respond(c, http.StatusOK, out, nil)
}

// billingWebhook: one route per provider (/billing/webhook/:provider); the provider must be configured.
// Answers: 200 for a handled or ignored (payment.ErrIgnored) event; 400 for a call that fails
// verification (the provider should not retry it as is); 404 for an unknown provider or (from HandleEvent)
// a payment not found yet — e.g. a renewal whose transaction is still committing — and 5xx for a
// transient failure: on both the provider retries.
func billingWebhook(c *gin.Context) {
	reg, err := billing.Registry()
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	p, ok := reg.Get(c.Param("provider"))
	if !ok {
		abort(c, http.StatusNotFound, "unknown payment provider")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), webhookTimeout)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	ev, err := p.ParseWebhook(c.Request)
	if errors.Is(err, payment.ErrIgnored) {
		respond(c, http.StatusOK, gin.H{"ok": true, "ignored": true}, nil)
		return
	}
	if err != nil {
		abort(c, http.StatusBadRequest, err.Error())
		return
	}
	respond(c, http.StatusOK, gin.H{"ok": true}, billing.HandleEvent(c.Request.Context(), ev, time.Now()))
}

// fakePayment loads a payment for the fake checkout page: the fake provider must be configured and the
// caller an admin of the payment's organization.
func fakePayment(c *gin.Context) (*billing.Payment, bool) {
	id, ok := parseUUIDParam(c, "id")
	if !ok || !requireUser(c) {
		return nil, false
	}
	reg, err := billing.Registry()
	if _, ok := reg.Get(payment.FakeName); err != nil || !ok {
		abort(c, http.StatusNotFound, "the fake payment provider is not configured")
		return nil, false
	}
	p, err := billing.GetPayment(c.Request.Context(), id)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return nil, false
	}
	if p.Provider != payment.FakeName {
		abort(c, http.StatusNotFound, "not a test payment")
		return nil, false
	}
	if !requireOrgAdmin(c, p.OrgID) {
		return nil, false
	}
	return p, true
}

// fakeCheckoutResult is the fake page's Pay / Decline: a direct "webhook" call, no network.
func fakeCheckoutResult(c *gin.Context, pay bool) {
	p, ok := fakePayment(c)
	if !ok {
		return
	}
	if p.Status != "pending" {
		respond(c, http.StatusConflict, nil, fmt.Errorf("%w: this payment is already %s", service.ErrConflict, p.Status))
		return
	}
	ev := payment.Event{Type: payment.CheckoutFailed, PaymentID: p.ID, Message: "declined on the test checkout page"}
	if pay {
		ev = payment.Event{Type: payment.CheckoutSucceeded, PaymentID: p.ID, ProviderRef: "fake_cust_" + p.OrgID.String()}
	}
	if err := billing.HandleEvent(c.Request.Context(), ev, time.Now()); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	result := "cancel"
	if pay {
		result = "success"
	}
	respond(c, http.StatusOK, gin.H{"status": result, "returnPath": "/plan?checkout=" + result + "&payment=" + p.ID.String()}, nil)
}

// countryCurrency maps a country to the currency its price list would be in. Only offered currencies
// are ever picked, so this can list more than is sold today.
var countryCurrency = map[string]string{
	"IL": "ILS", "US": "USD", "GB": "GBP", "CA": "CAD", "AU": "AUD", "NZ": "NZD", "JP": "JPY", "CH": "CHF",
	"SE": "SEK", "NO": "NOK", "DK": "DKK", "PL": "PLN", "CZ": "CZK", "HU": "HUF", "RO": "RON", "UA": "UAH",
	"BY": "BYN", "RU": "RUB", "IN": "INR", "BR": "BRL", "MX": "MXN", "TR": "TRY", "ZA": "ZAR", "SG": "SGD",
	"AT": "EUR", "BE": "EUR", "CY": "EUR", "DE": "EUR", "EE": "EUR", "ES": "EUR", "FI": "EUR", "FR": "EUR",
	"GR": "EUR", "HR": "EUR", "IE": "EUR", "IT": "EUR", "LT": "EUR", "LU": "EUR", "LV": "EUR", "MT": "EUR",
	"NL": "EUR", "PT": "EUR", "SI": "EUR", "SK": "EUR",
}

// languageCountry guesses a country from the browser's first language (he → IL; en-GB → GB).
func languageCountry(acceptLanguage string) string {
	tag := strings.TrimSpace(strings.SplitN(strings.SplitN(acceptLanguage, ",", 2)[0], ";", 2)[0])
	if tag == "" {
		return ""
	}
	parts := strings.Split(strings.ReplaceAll(tag, "_", "-"), "-")
	if len(parts) > 1 && len(parts[len(parts)-1]) == 2 {
		return strings.ToUpper(parts[len(parts)-1])
	}
	switch strings.ToLower(parts[0]) {
	case "he", "iw":
		return "IL"
	case "ru":
		return "RU"
	case "uk":
		return "UA"
	case "ja":
		return "JP"
	}
	return ""
}

// defaultCurrency is the first known of: the org's country, the request's geo country, the browser's
// language, then USD (or the first offered currency) — restricted to the currencies offered.
func defaultCurrency(c *gin.Context, offered []string, org *uuid.UUID) string {
	ctx := c.Request.Context()
	var countries []string
	if org != nil {
		countries = append(countries, organization.ExpectedCountry(ctx, *org))
	}
	countries = append(countries,
		stats.ResolveCountry(ctx, c.GetHeader(stats.EdgeCountryHeader()), c.ClientIP(), nil),
		languageCountry(c.GetHeader("Accept-Language")))
	for _, country := range countries {
		if cur, ok := countryCurrency[strings.ToUpper(country)]; ok && contains(offered, cur) {
			return cur
		}
	}
	if contains(offered, "USD") || len(offered) == 0 {
		return "USD"
	}
	return offered[0]
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
