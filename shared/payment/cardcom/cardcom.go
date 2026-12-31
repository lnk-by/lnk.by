// Package cardcom is the Cardcom (Israel) payment provider: PAYMENT_PROVIDER=cardcom.
//
// It speaks Cardcom API v11. The reference is Cardcom's own OpenAPI document:
//
//	https://secure.cardcom.solutions/swagger/v11/swagger.json (rendered at https://secure.cardcom.solutions/Api/v11/Docs)
//
// The flow (lnk.by owns the subscription, Cardcom only takes money; see docs/payments/ISRAEL.md):
//
//   - StartCheckout: POST /api/v11/LowProfile/Create with Operation=ChargeAndCreateToken, so the
//     hosted page charges the first amount AND saves a card token. ReturnValue = our payment id.
//     The customer is sent to the returned Url.
//   - ParseWebhook: Cardcom POSTs the deal (a LowProfileResult) to WebHookUrl. The call is NOT
//     signed, so only its LowProfileId is taken from it: the adapter asks Cardcom itself
//     (POST /api/v11/LowProfile/GetLpResult) and trusts only that answer. The answer carries our
//     payment id (ReturnValue) and the token, which becomes Event.ProviderRef.
//   - Charge: POST /api/v11/Transactions/Transaction with the saved Token + CardExpirationMMYY.
//     ExternalUniqTranId = the idempotency key and ExternalUniqUniqTranIdResponse = true, so a retry
//     returns the first transaction instead of charging again.
//   - Refund: POST /api/v11/Transactions/RefundByTransactionId (needs CARDCOM_API_PASSWORD).
//
// Nothing here logs; error messages never carry a token, card data or credentials.
package cardcom

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/payment"
)

// Name is the provider id (PAYMENT_PROVIDER=cardcom), stored with subscriptions and payments.
const Name = "cardcom"

// TestTerminal is Cardcom's public test terminal number; a provider on it moves no real money.
const TestTerminal = 1000

// DefaultAPIBase is Cardcom's API host.
const DefaultAPIBase = "https://secure.cardcom.solutions"

// ErrNotConfigured is returned by the factory when the required environment is missing.
var ErrNotConfigured = payment.ErrNotConfigured

// ErrIgnored is returned by ParseWebhook for a verified call that needs no action, e.g. a deal that
// is still open on Cardcom's page (the customer may still pay). Answer it 200 and do nothing.
var ErrIgnored = payment.ErrIgnored

func init() {
	payment.Register(Name, func() (payment.Provider, error) {
		p, err := FromEnv()
		if err != nil {
			return nil, err
		}
		return p, nil
	})
}

// Config is the provider's settings; FromEnv reads them from the environment.
type Config struct {
	Terminal    int    // CARDCOM_TERMINAL (required)
	APIName     string // CARDCOM_API_NAME (required)
	APIPassword string // CARDCOM_API_PASSWORD (refunds only)
	WebhookURL  string // CARDCOM_WEBHOOK_URL (optional): overrides CheckoutRequest.WebhookURL
	APIBase     string // CARDCOM_API_BASE (tests), default DefaultAPIBase
	Documents   bool   // CARDCOM_DOCUMENTS=true: Cardcom issues the Israeli tax document for each charge
	Test        bool   // CARDCOM_TEST=true (also implied by TestTerminal)
	Language    string // CARDCOM_LANGUAGE: he / en / ru / sp; default he for IL customers, else en
	HTTPClient  *http.Client
}

// Provider is the Cardcom adapter.
type Provider struct {
	cfg  Config
	http *http.Client
}

// FromEnv builds the provider from CARDCOM_* variables; ErrNotConfigured when required ones are missing.
func FromEnv() (*Provider, error) {
	cfg := Config{
		APIName:     strings.TrimSpace(os.Getenv("CARDCOM_API_NAME")),
		APIPassword: strings.TrimSpace(os.Getenv("CARDCOM_API_PASSWORD")),
		WebhookURL:  strings.TrimSpace(os.Getenv("CARDCOM_WEBHOOK_URL")),
		APIBase:     strings.TrimSpace(os.Getenv("CARDCOM_API_BASE")),
		Documents:   envBool("CARDCOM_DOCUMENTS"),
		Test:        envBool("CARDCOM_TEST"),
		Language:    strings.TrimSpace(os.Getenv("CARDCOM_LANGUAGE")),
	}
	if t := strings.TrimSpace(os.Getenv("CARDCOM_TERMINAL")); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil || n <= 0 {
			return nil, errors.New("cardcom: CARDCOM_TERMINAL must be a terminal number")
		}
		cfg.Terminal = n
	}
	return New(cfg)
}

// New builds the provider from cfg.
func New(cfg Config) (*Provider, error) {
	var missing []string
	if cfg.Terminal <= 0 {
		missing = append(missing, "CARDCOM_TERMINAL")
	}
	if cfg.APIName == "" {
		missing = append(missing, "CARDCOM_API_NAME")
	}
	switch {
	case len(missing) == 2 && cfg.APIPassword == "":
		return nil, fmt.Errorf("cardcom: %w", ErrNotConfigured)
	case len(missing) > 0: // partly configured: a mistake, not "off"
		return nil, fmt.Errorf("cardcom: set %s", strings.Join(missing, ", "))
	}
	if cfg.APIBase == "" {
		cfg.APIBase = DefaultAPIBase
	}
	cfg.APIBase = strings.TrimRight(cfg.APIBase, "/")
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	return &Provider{cfg: cfg, http: c}, nil
}

func (p *Provider) Name() string { return Name }

// Test reports Cardcom's public test terminal or CARDCOM_TEST=true.
func (p *Provider) Test() bool { return p.cfg.Test || p.cfg.Terminal == TestTerminal }

// --- currencies and amounts ---

// coinID maps an ISO-4217 code to Cardcom's ISOCoinId: "1 - ILS, 2 - USD, else ISO Coin" (numeric
// ISO 4217), per CreateLowProfile.ISOCoinId in the v11 OpenAPI document.
func coinID(currency string) (int, error) {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "ILS":
		return 1, nil
	case "USD":
		return 2, nil
	case "EUR":
		return 978, nil
	}
	return 0, fmt.Errorf("cardcom: currency %q is not supported (ILS, USD, EUR)", currency)
}

// amount is a decimal in major units that marshals as a JSON number ("10.50" → 10.50), never a float.
type amount string

func (a amount) MarshalJSON() ([]byte, error) { return []byte(a), nil }

func decimal(m payment.Money) (amount, error) {
	if m.AmountMinor <= 0 {
		return "", fmt.Errorf("cardcom: the amount must be positive")
	}
	if _, err := coinID(m.Currency); err != nil {
		return "", err
	}
	return amount(m.Decimal()), nil
}

// --- the saved-card reference ---

// Ref is what lnk.by stores as provider_ref: for checkout.succeeded the saved card (Token, Exp) and
// the first transaction (Tran); for a charge only its transaction. Encoded as a URL query string,
// e.g. "e=0129&t=<token>&x=123456":
//
//	t = Cardcom token (TokenInfo.Token), e = card expiry MMYY, x = Cardcom TranzactionId.
//
// Charge needs t and e; Refund needs x. A token alone can't charge without our API credentials, but
// it is still treated as a secret: never logged, never put in an error.
type Ref struct {
	Token string
	Exp   string // MMYY
	Tran  int64
}

func (r Ref) String() string {
	v := url.Values{}
	if r.Token != "" {
		v.Set("t", r.Token)
	}
	if r.Exp != "" {
		v.Set("e", r.Exp)
	}
	if r.Tran != 0 {
		v.Set("x", strconv.FormatInt(r.Tran, 10))
	}
	return v.Encode()
}

// ParseRef reads a Ref written by String.
func ParseRef(s string) (Ref, error) {
	v, err := url.ParseQuery(strings.TrimSpace(s))
	if err != nil {
		return Ref{}, fmt.Errorf("cardcom: unreadable provider reference")
	}
	r := Ref{Token: v.Get("t"), Exp: v.Get("e")}
	if x := v.Get("x"); x != "" {
		if r.Tran, err = strconv.ParseInt(x, 10, 64); err != nil {
			return Ref{}, fmt.Errorf("cardcom: unreadable transaction id in the provider reference")
		}
	}
	return r, nil
}

func mmyy(month, year int) string {
	if month < 1 || month > 12 || year <= 0 {
		return ""
	}
	return fmt.Sprintf("%02d%02d", month, year%100)
}

// --- API types (field names as in the v11 OpenAPI document) ---

type uiDefinition struct {
	CardOwnerEmailValue string `json:"CardOwnerEmailValue,omitempty"`
}

type product struct {
	Description string  `json:"Description"`
	Quantity    float64 `json:"Quantity"`
	UnitCost    amount  `json:"UnitCost"`
}

// document is DocumentLP / DocumentTran (both extend DocumentBase; Name is required). Without
// DocumentTypeToCreate Cardcom uses the terminal's configured document type ("Auto").
type document struct {
	Name          string    `json:"Name"`
	Email         string    `json:"Email,omitempty"`
	IsSendByEmail bool      `json:"IsSendByEmail"`
	Products      []product `json:"Products"`
}

type createLowProfile struct {
	TerminalNumber     int           `json:"TerminalNumber"`
	APIName            string        `json:"ApiName"`
	Operation          string        `json:"Operation"`
	ReturnValue        string        `json:"ReturnValue"`
	Amount             amount        `json:"Amount"`
	SuccessRedirectURL string        `json:"SuccessRedirectUrl"`
	FailedRedirectURL  string        `json:"FailedRedirectUrl"`
	CancelRedirectURL  string        `json:"CancelRedirectUrl,omitempty"`
	WebHookURL         string        `json:"WebHookUrl"`
	ProductName        string        `json:"ProductName,omitempty"`
	Language           string        `json:"Language,omitempty"`
	ISOCoinID          int           `json:"ISOCoinId"`
	UIDefinition       *uiDefinition `json:"UIDefinition,omitempty"`
	Document           *document     `json:"Document,omitempty"`
}

type createLowProfileResponse struct {
	ResponseCode int    `json:"ResponseCode"`
	Description  string `json:"Description"`
	LowProfileID string `json:"LowProfileId"`
	URL          string `json:"Url"`
}

type getLowProfileResult struct {
	TerminalNumber int    `json:"TerminalNumber"`
	APIName        string `json:"ApiName"`
	LowProfileID   string `json:"LowProfileId"`
}

type tokenInfo struct {
	Token     string `json:"Token"`
	CardYear  int    `json:"CardYear"`
	CardMonth int    `json:"CardMonth"`
}

type transactionInfo struct {
	ResponseCode  int    `json:"ResponseCode"`
	Description   string `json:"Description"`
	TranzactionID int64  `json:"TranzactionId"`
	CardMonth     int    `json:"CardMonth"`
	CardYear      int    `json:"CardYear"`
	Token         string `json:"Token"`
}

type lowProfileResult struct {
	ResponseCode    int              `json:"ResponseCode"`
	Description     string           `json:"Description"`
	TerminalNumber  int              `json:"TerminalNumber"`
	LowProfileID    string           `json:"LowProfileId"`
	TranzactionID   int64            `json:"TranzactionId"`
	ReturnValue     string           `json:"ReturnValue"`
	Operation       string           `json:"Operation"`
	TokenInfo       *tokenInfo       `json:"TokenInfo"`
	TranzactionInfo *transactionInfo `json:"TranzactionInfo"`
}

type transactionReq struct {
	TerminalNumber                 int       `json:"TerminalNumber"`
	APIName                        string    `json:"ApiName"`
	Amount                         amount    `json:"Amount"`
	Token                          string    `json:"Token"`
	CardExpirationMMYY             string    `json:"CardExpirationMMYY"`
	ExternalUniqTranID             string    `json:"ExternalUniqTranId"`
	ExternalUniqUniqTranIDResponse bool      `json:"ExternalUniqUniqTranIdResponse"`
	ISOCoinID                      int       `json:"ISOCoinId"`
	Document                       *document `json:"Document,omitempty"`
}

type externalUniqTranReq struct {
	TerminalNumber     int    `json:"TerminalNumber"`
	APIName            string `json:"ApiName"`
	ExternalUniqTranID string `json:"ExternalUniqTranId"`
}

type refundReq struct {
	APIName              string `json:"ApiName"`
	APIPassword          string `json:"ApiPassword"`
	TransactionID        int64  `json:"TransactionId"`
	PartialSum           amount `json:"PartialSum"`
	AllowMultipleRefunds bool   `json:"AllowMultipleRefunds"`
	ExternalRefundDealID string `json:"ExternalRefundDealId,omitempty"`
}

type refundResp struct {
	ResponseCode     int    `json:"ResponseCode"`
	Description      string `json:"Description"`
	NewTranzactionID int64  `json:"NewTranzactionId"`
}

// Response codes named in the v11 OpenAPI document.
const (
	codeOK        = 0
	codeDuplicate = 608 // ExternalUniqTranId already used (when ExternalUniqUniqTranIdResponse is false)
)

// pending reports a GetLpResult code of a deal still open on the payment page
// (LowProfileResult.PendingReason: "ResponseCode 5117/5118/5119").
func pending(code int) bool { return code == 5117 || code == 5118 || code == 5119 }

// --- HTTP ---

// errAmbiguous marks a call whose outcome is unknown (network error, 5xx, unreadable answer).
var errAmbiguous = errors.New("cardcom: no clear answer")

type errorInfo struct {
	ResponseCode int    `json:"ResponseCode"`
	Description  string `json:"Description"`
}

func (p *Provider) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("cardcom: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.APIBase+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("cardcom: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		// the URL and the error carry no credentials (they are in the body)
		return fmt.Errorf("%w: %s: %v", errAmbiguous, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: %s: %v", errAmbiguous, path, err)
	}
	switch {
	case resp.StatusCode >= 500:
		return fmt.Errorf("%w: %s: HTTP %d", errAmbiguous, path, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		var e errorInfo
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("cardcom: %s refused (HTTP %d, code %d): %s", path, resp.StatusCode, e.ResponseCode, safe(e.Description))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: %s: unreadable answer", errAmbiguous, path)
	}
	return nil
}

// --- Provider ---

func (p *Provider) language(country string) string {
	if p.cfg.Language != "" {
		return p.cfg.Language
	}
	if strings.EqualFold(country, "IL") {
		return "he"
	}
	return "en"
}

func (p *Provider) doc(email, description string, a amount) *document {
	if !p.cfg.Documents {
		return nil
	}
	name := email
	if name == "" {
		name = "Customer"
	}
	return &document{
		Name: truncate(name, 50), Email: email, IsSendByEmail: email != "",
		Products: []product{{Description: truncate(description, 250), Quantity: 1, UnitCost: a}},
	}
}

// StartCheckout creates a Low Profile page that charges the first amount and saves a token.
func (p *Provider) StartCheckout(ctx context.Context, req payment.CheckoutRequest) (payment.Checkout, error) {
	a, err := decimal(req.Amount)
	if err != nil {
		return payment.Checkout{}, err
	}
	coin, _ := coinID(req.Amount.Currency)
	if req.SuccessURL == "" || req.CancelURL == "" {
		return payment.Checkout{}, fmt.Errorf("cardcom: success and cancel URLs are required")
	}
	webhookURL := p.cfg.WebhookURL // CARDCOM_WEBHOOK_URL overrides the URL billing computed
	if webhookURL == "" {
		webhookURL = req.WebhookURL
	}
	if webhookURL == "" {
		return payment.Checkout{}, fmt.Errorf("cardcom: no webhook URL (set API_BASE_URL or CARDCOM_WEBHOOK_URL)")
	}
	in := createLowProfile{
		TerminalNumber: p.cfg.Terminal, APIName: p.cfg.APIName,
		Operation:          "ChargeAndCreateToken",
		ReturnValue:        req.PaymentID.String(),
		Amount:             a,
		SuccessRedirectURL: req.SuccessURL, FailedRedirectURL: req.CancelURL, CancelRedirectURL: req.CancelURL,
		WebHookURL:  webhookURL,
		ProductName: truncate(req.Description, 250),
		Language:    p.language(req.Country),
		ISOCoinID:   coin,
		Document:    p.doc(req.Email, req.Description, a),
	}
	if req.Email != "" && len(req.Email) <= 50 {
		in.UIDefinition = &uiDefinition{CardOwnerEmailValue: req.Email}
	}
	var out createLowProfileResponse
	if err := p.post(ctx, "/api/v11/LowProfile/Create", in, &out); err != nil {
		return payment.Checkout{}, err
	}
	if out.ResponseCode != codeOK || out.URL == "" {
		return payment.Checkout{}, fmt.Errorf("cardcom: payment page not created (code %d): %s", out.ResponseCode, safe(out.Description))
	}
	return payment.Checkout{URL: out.URL, ProviderRef: out.LowProfileID}, nil
}

// webhookClaim is what an (unsigned) webhook call says; only LowProfileId is used to ask Cardcom,
// ReturnValue only to reject a call that contradicts Cardcom's answer.
type webhookClaim struct {
	LowProfileID string `json:"LowProfileId"`
	ReturnValue  string `json:"ReturnValue"`
}

func readClaim(r *http.Request) (webhookClaim, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return webhookClaim{}, fmt.Errorf("cardcom: unreadable webhook")
	}
	var c webhookClaim
	// v11 posts the LowProfileResult as JSON (the "callbacks" of /LowProfile/Create); a form or query
	// string with the same names (or the legacy "lowprofilecode") is accepted too.
	if err := json.Unmarshal(raw, &c); err != nil || c.LowProfileID == "" {
		form, _ := url.ParseQuery(string(raw))
		for k, v := range r.URL.Query() {
			form[k] = append(form[k], v...)
		}
		c = webhookClaim{LowProfileID: first(form, "LowProfileId", "lowprofileid", "lowprofilecode"), ReturnValue: first(form, "ReturnValue", "returnvalue")}
	}
	c.LowProfileID = strings.TrimSpace(c.LowProfileID)
	if c.LowProfileID == "" {
		return webhookClaim{}, fmt.Errorf("cardcom: the webhook has no LowProfileId")
	}
	return c, nil
}

// ParseWebhook verifies a webhook by asking Cardcom (GetLpResult) and maps Cardcom's answer:
// a completed ChargeAndCreateToken deal → checkout.succeeded (ProviderRef = Ref with the token);
// a deal still open on the page → ErrIgnored; a finished, failed deal → checkout.failed.
// It makes an outbound call with the request's context.
func (p *Provider) ParseWebhook(r *http.Request) (payment.Event, error) {
	claim, err := readClaim(r)
	if err != nil {
		return payment.Event{}, err
	}
	var res lowProfileResult
	if err := p.post(r.Context(), "/api/v11/LowProfile/GetLpResult",
		getLowProfileResult{TerminalNumber: p.cfg.Terminal, APIName: p.cfg.APIName, LowProfileID: claim.LowProfileID}, &res); err != nil {
		return payment.Event{}, fmt.Errorf("cardcom: could not verify the webhook: %w", err)
	}
	if res.LowProfileID != "" && !strings.EqualFold(res.LowProfileID, claim.LowProfileID) {
		return payment.Event{}, fmt.Errorf("cardcom: verification answered for another deal")
	}
	if res.TerminalNumber != 0 && res.TerminalNumber != p.cfg.Terminal {
		return payment.Event{}, fmt.Errorf("cardcom: the deal belongs to another terminal")
	}
	pid, err := uuid.FromString(strings.TrimSpace(res.ReturnValue))
	if err != nil {
		if res.ResponseCode != codeOK && !pending(res.ResponseCode) {
			// Cardcom doesn't know the deal (or refused the lookup): not verified
			return payment.Event{}, fmt.Errorf("cardcom: could not verify the webhook (code %d): %s", res.ResponseCode, safe(res.Description))
		}
		return payment.Event{}, fmt.Errorf("cardcom: the deal is not an lnk.by payment")
	}
	if claim.ReturnValue != "" && !strings.EqualFold(strings.TrimSpace(claim.ReturnValue), pid.String()) {
		return payment.Event{}, fmt.Errorf("cardcom: the webhook's payment id does not match Cardcom's")
	}
	switch {
	case pending(res.ResponseCode):
		return payment.Event{}, fmt.Errorf("%w (payment %v is still open on the payment page)", ErrIgnored, pid)
	case res.ResponseCode != codeOK:
		return payment.Event{Type: payment.CheckoutFailed, PaymentID: pid, Message: failMessage(res.ResponseCode, res.Description)}, nil
	}
	tx := res.TranzactionInfo
	if tx == nil {
		return payment.Event{}, fmt.Errorf("cardcom: the deal for payment %v has no transaction", pid)
	}
	if tx.ResponseCode != codeOK {
		return payment.Event{Type: payment.CheckoutFailed, PaymentID: pid, Message: failMessage(tx.ResponseCode, tx.Description)}, nil
	}
	ref := Ref{Tran: tx.TranzactionID}
	if ref.Tran == 0 {
		ref.Tran = res.TranzactionID
	}
	if ti := res.TokenInfo; ti != nil {
		ref.Token, ref.Exp = ti.Token, mmyy(ti.CardMonth, ti.CardYear)
	}
	if ref.Token == "" {
		ref.Token = tx.Token
	}
	if ref.Exp == "" {
		ref.Exp = mmyy(tx.CardMonth, tx.CardYear)
	}
	if ref.Token == "" || ref.Exp == "" {
		// money was taken but renewals would be impossible: refuse rather than report a failure
		return payment.Event{}, fmt.Errorf("cardcom: the deal for payment %v has no card token (is Operation ChargeAndCreateToken enabled on the terminal?)", pid)
	}
	// the subscription keeps the card (for Charge); the payment only needs its deal (for Refund), so the
	// token is not copied onto payment rows
	return payment.Event{Type: payment.CheckoutSucceeded, PaymentID: pid, ProviderRef: ref.String(),
		PaymentRef: Ref{Tran: ref.Tran}.String()}, nil
}

// uniqTranID is the ExternalUniqTranId for an idempotency key: the key itself when short, else a
// stable hash of it (the field's maximum length is not documented; TODO(sandbox)).
func uniqTranID(key string) string {
	if len(key) <= 50 {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return "h" + hex.EncodeToString(sum[:])[:40]
}

// Charge charges the saved token. A retry with the same IdempotencyKey returns the first transaction
// (ExternalUniqTranId + ExternalUniqUniqTranIdResponse); after a network error the adapter asks
// Cardcom whether the transaction exists (GetTransactionByExternalUniqTran) before giving up.
func (p *Provider) Charge(ctx context.Context, req payment.ChargeRequest) (payment.Result, error) {
	if req.IdempotencyKey == "" {
		return payment.Result{}, fmt.Errorf("cardcom: charge: idempotency key is required")
	}
	a, err := decimal(req.Amount)
	if err != nil {
		return payment.Result{}, err
	}
	coin, _ := coinID(req.Amount.Currency)
	ref, err := ParseRef(req.ProviderRef)
	if err != nil {
		return payment.Result{}, err
	}
	if ref.Token == "" || ref.Exp == "" {
		return payment.Result{}, fmt.Errorf("cardcom: charge: no saved card for this subscription")
	}
	uniq := uniqTranID(req.IdempotencyKey)
	in := transactionReq{
		TerminalNumber: p.cfg.Terminal, APIName: p.cfg.APIName, Amount: a,
		Token: ref.Token, CardExpirationMMYY: ref.Exp,
		ExternalUniqTranID: uniq, ExternalUniqUniqTranIDResponse: true,
		ISOCoinID: coin,
		Document:  p.doc("", req.Description, a),
	}
	var out transactionInfo
	if err := p.post(ctx, "/api/v11/Transactions/Transaction", in, &out); err != nil {
		if !errors.Is(err, errAmbiguous) {
			return payment.Result{}, err
		}
		if found, ok := p.lookup(ctx, uniq); ok {
			return found, nil
		}
		return payment.Result{}, err
	}
	if out.ResponseCode == codeDuplicate {
		if found, ok := p.lookup(ctx, uniq); ok {
			return found, nil
		}
	}
	return chargeResult(out), nil
}

func chargeResult(t transactionInfo) payment.Result {
	if t.ResponseCode == codeOK && t.TranzactionID != 0 {
		return payment.Result{Status: payment.StatusSucceeded, ProviderRef: Ref{Tran: t.TranzactionID}.String()}
	}
	r := payment.Result{Status: payment.StatusFailed, Message: failMessage(t.ResponseCode, t.Description)}
	if t.TranzactionID != 0 {
		r.ProviderRef = Ref{Tran: t.TranzactionID}.String()
	}
	return r
}

// lookup finds a successful transaction by ExternalUniqTranId ("use to validate if there is a
// successful transaction using the External UniqTranId parameter"). ok=false: not found or no answer.
func (p *Provider) lookup(ctx context.Context, uniq string) (payment.Result, bool) {
	var t transactionInfo
	if err := p.post(ctx, "/api/v11/Transactions/GetTransactionByExternalUniqTran",
		externalUniqTranReq{TerminalNumber: p.cfg.Terminal, APIName: p.cfg.APIName, ExternalUniqTranID: uniq}, &t); err != nil {
		return payment.Result{}, false
	}
	if t.ResponseCode != codeOK || t.TranzactionID == 0 {
		return payment.Result{}, false
	}
	return chargeResult(t), true
}

// Refund refunds (part of) a transaction. AllowMultipleRefunds is on so several partial refunds can
// follow each other; ExternalRefundDealId carries the idempotency key. Cardcom documents no
// de-duplication on that field (TODO(sandbox)), so a refund is never retried here: billing's own
// idempotency (a pending refund row per key) is what stops a second refund.
func (p *Provider) Refund(ctx context.Context, req payment.RefundRequest) (string, error) {
	if req.IdempotencyKey == "" {
		return "", fmt.Errorf("cardcom: refund: idempotency key is required")
	}
	a, err := decimal(req.Amount)
	if err != nil {
		return "", err
	}
	if p.cfg.APIPassword == "" {
		return "", fmt.Errorf("cardcom: refunds need CARDCOM_API_PASSWORD")
	}
	ref, err := ParseRef(req.PaymentRef)
	if err != nil {
		return "", err
	}
	if ref.Tran == 0 {
		return "", fmt.Errorf("cardcom: refund: the payment has no Cardcom transaction id")
	}
	var out refundResp
	if err := p.post(ctx, "/api/v11/Transactions/RefundByTransactionId", refundReq{
		APIName: p.cfg.APIName, APIPassword: p.cfg.APIPassword, TransactionID: ref.Tran,
		PartialSum: a, AllowMultipleRefunds: true, ExternalRefundDealID: uniqTranID(req.IdempotencyKey),
	}, &out); err != nil {
		return "", err
	}
	if out.ResponseCode != codeOK {
		return "", fmt.Errorf("cardcom: refund refused: %s", failMessage(out.ResponseCode, out.Description))
	}
	return Ref{Tran: out.NewTranzactionID}.String(), nil
}

// --- helpers ---

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

func first(v url.Values, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(v.Get(k)); s != "" {
			return s
		}
	}
	return ""
}

func truncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n])
	}
	return string(r)
}

var digitRun = regexp.MustCompile(`\d[\d \-]{6,}\d`)

// safe makes provider text fit to show and store: no long digit runs (card numbers), short.
func safe(s string) string {
	return truncate(digitRun.ReplaceAllString(s, "…"), 200)
}

func failMessage(code int, desc string) string {
	d := safe(desc)
	if d == "" {
		d = "declined"
	}
	return fmt.Sprintf("Cardcom: %s (code %d)", d, code)
}
