// Package tranzila is the Tranzila (Israel) payment provider: PAYMENT_PROVIDER=tranzila.
//
// References (Tranzila Developer Guide, https://docs.tranzila.com):
//
//	Payment page / iframe:  https://docs.tranzila.com/docs/payments-and-billing/iframe-integration
//	                        https://docs.tranzila.com/docs/payments-and-billing/iframe-integration-directng
//	API authentication:     https://docs.tranzila.com/docs/payments-and-billing/authentication
//	Charge / credit (v1):   https://docs.tranzila.com/docs/payments-and-billing/tranzila-api/create-a-credit-card-transaction
//	Handshake (v2):         https://docs.tranzila.com/docs/payments-and-billing/handshake-v2/createhandshakev2
//	Transaction lookup:     https://docs.tranzila.com/docs/reports/track-transaction-data/get-transaction-information
//
// The flow (lnk.by owns the subscription, Tranzila only takes money; see docs/payments/ISRAEL.md):
//
//   - StartCheckout returns a URL of the hosted payment page
//     <direct>/<terminal>/iframenew.php?sum=…&currency=…&tranmode=AK&… — tranmode AK charges and
//     creates a token ("With token add K (AK, NK, VK)"). The page's DCdisable field (Tranzila's
//     duplicate-charge guard, terminal field 20) carries a reference signed with our API secret:
//     lnk1.<payment id>.<amount minor>.<currency>.<signature>. With TRANZILA_HANDSHAKE=true the
//     amount is also locked by a handshake token (thtk).
//   - ParseWebhook: the notify call is NOT signed. Only its transaction index is used: the adapter
//     looks the transaction up through the API (POST /v1/transactions) and trusts only that record —
//     its result code, token, and the signed reference in user_defined_20 (DCdisable), whose amount
//     and currency must match the record's (a customer can edit a GET URL's sum).
//   - Charge: POST /v1/transaction/credit_card/create, txn_type debit, card_number = the token
//     ("Submit the transaction using the token in the card_number field"), DCdisable = the
//     idempotency key so Tranzila refuses a second charge with the same key (24 hours back).
//   - Refund: the same endpoint with txn_type credit, reference_txn_id + authorization_number.
//
// Nothing here logs; error messages never carry a token, card data or credentials.
package tranzila

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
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

// Name is the provider id (PAYMENT_PROVIDER=tranzila), stored with subscriptions and payments.
const Name = "tranzila"

const (
	// DefaultAPIBase is Tranzila's API host (v1 transactions, v2 handshake).
	DefaultAPIBase = "https://api.tranzila.com"
	// DefaultDirectBase is the host of Tranzila's hosted payment page.
	DefaultDirectBase = "https://direct.tranzila.com"
)

// ErrNotConfigured is returned by the factory when the required environment is missing.
var ErrNotConfigured = payment.ErrNotConfigured

// ErrIgnored is returned by ParseWebhook for a verified call that needs no action: a declined attempt
// on the payment page, where the customer may still try another card. Answer it 200 and do nothing.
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
	Terminal      string // TRANZILA_TERMINAL (required): the payment page terminal
	TokenTerminal string // TRANZILA_TOKEN_TERMINAL: the terminal for token charges, if Tranzila gave a separate one (default Terminal)
	AppKey        string // TRANZILA_APP_KEY (required): API public key
	Secret        string // TRANZILA_SECRET (required): API secret key
	NotifyURL     string // TRANZILA_NOTIFY_URL (optional): overrides CheckoutRequest.WebhookURL
	Handshake     bool   // TRANZILA_HANDSHAKE=true: lock the amount with a handshake token (needs it enabled on the terminal)
	APIBase       string // TRANZILA_API_BASE (tests), default DefaultAPIBase
	DirectBase    string // TRANZILA_DIRECT_BASE (tests), default DefaultDirectBase
	Test          bool   // TRANZILA_TEST=true: a test terminal, no real money
	Lang          string // TRANZILA_LANG: the page language (il, ru, es, …); default il for IL customers, else English
	HTTPClient    *http.Client
	Now           func() time.Time // tests
}

// Provider is the Tranzila adapter.
type Provider struct {
	cfg  Config
	http *http.Client
}

// FromEnv builds the provider from TRANZILA_* variables; ErrNotConfigured when required ones are missing.
func FromEnv() (*Provider, error) {
	return New(Config{
		Terminal:      strings.TrimSpace(os.Getenv("TRANZILA_TERMINAL")),
		TokenTerminal: strings.TrimSpace(os.Getenv("TRANZILA_TOKEN_TERMINAL")),
		AppKey:        strings.TrimSpace(os.Getenv("TRANZILA_APP_KEY")),
		Secret:        strings.TrimSpace(os.Getenv("TRANZILA_SECRET")),
		NotifyURL:     strings.TrimSpace(os.Getenv("TRANZILA_NOTIFY_URL")),
		Handshake:     envBool("TRANZILA_HANDSHAKE"),
		APIBase:       strings.TrimSpace(os.Getenv("TRANZILA_API_BASE")),
		DirectBase:    strings.TrimSpace(os.Getenv("TRANZILA_DIRECT_BASE")),
		Test:          envBool("TRANZILA_TEST"),
		Lang:          strings.TrimSpace(os.Getenv("TRANZILA_LANG")),
	})
}

var terminalRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// New builds the provider from cfg.
func New(cfg Config) (*Provider, error) {
	var missing []string
	if cfg.Terminal == "" {
		missing = append(missing, "TRANZILA_TERMINAL")
	}
	if cfg.AppKey == "" {
		missing = append(missing, "TRANZILA_APP_KEY")
	}
	if cfg.Secret == "" {
		missing = append(missing, "TRANZILA_SECRET")
	}
	switch {
	case len(missing) == 3:
		return nil, fmt.Errorf("tranzila: %w", ErrNotConfigured)
	case len(missing) > 0: // partly configured: a mistake, not "off"
		return nil, fmt.Errorf("tranzila: set %s", strings.Join(missing, ", "))
	}
	if cfg.TokenTerminal == "" {
		cfg.TokenTerminal = cfg.Terminal
	}
	if !terminalRe.MatchString(cfg.Terminal) || !terminalRe.MatchString(cfg.TokenTerminal) {
		return nil, errors.New("tranzila: a terminal name has letters, digits, - and _ only")
	}
	if cfg.APIBase == "" {
		cfg.APIBase = DefaultAPIBase
	}
	if cfg.DirectBase == "" {
		cfg.DirectBase = DefaultDirectBase
	}
	cfg.APIBase = strings.TrimRight(cfg.APIBase, "/")
	cfg.DirectBase = strings.TrimRight(cfg.DirectBase, "/")
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	return &Provider{cfg: cfg, http: c}, nil
}

func (p *Provider) Name() string { return Name }

// Test reports TRANZILA_TEST=true (Tranzila has no fixed public test terminal; ask for one).
func (p *Provider) Test() bool { return p.cfg.Test }

// --- currencies and amounts ---

// pageCurrency is the payment page's currency code: "1 - NIS, 2 - US dollar, 978 - Euro".
func pageCurrency(c string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(c)) {
	case "ILS":
		return "1", nil
	case "USD":
		return "2", nil
	case "EUR":
		return "978", nil
	}
	return "", fmt.Errorf("tranzila: currency %q is not supported (ILS, USD, EUR)", c)
}

// sameCurrency compares a lookup's currency (an ISO code or a page code) with ours.
func sameCurrency(got, want string) bool {
	got = strings.ToUpper(strings.TrimSpace(got))
	if got == strings.ToUpper(want) {
		return true
	}
	code, err := pageCurrency(want)
	return err == nil && strings.TrimLeft(got, "0") == code
}

// amount is a decimal in major units that marshals as a JSON number ("10.50" → 10.50), never a float.
type amount string

func (a amount) MarshalJSON() ([]byte, error) { return []byte(a), nil }

func decimal(m payment.Money) (amount, error) {
	if m.AmountMinor <= 0 {
		return "", fmt.Errorf("tranzila: the amount must be positive")
	}
	if _, err := pageCurrency(m.Currency); err != nil {
		return "", err
	}
	return amount(m.Decimal()), nil
}

// minor parses a decimal amount ("10.5", "10.50", "10") into minor units of currency.
func minor(s, currency string) (int64, bool) {
	s = strings.TrimSpace(s)
	if !decimalRe.MatchString(s) {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	frac = strings.TrimRight(frac, "0")
	d := payment.MinorDigits(currency)
	if len(frac) > d {
		return 0, false
	}
	n, err := strconv.ParseInt(whole+frac+strings.Repeat("0", d-len(frac)), 10, 64)
	return n, err == nil
}

var decimalRe = regexp.MustCompile(`^\d+(\.\d+)?$`)

// --- the saved-card reference ---

// Ref is what lnk.by stores as provider_ref, encoded as a URL query string:
//
//	t = Tranzila token (TranzilaTK / credit_card_token), e = card expiry MMYY,
//	x = transaction index, a = authorization number, n = the terminal of that transaction.
//
// checkout.succeeded carries all five (the saved card for Charge, the transaction for Refund); a
// charge carries all five too, because a Tranzila credit needs the card again. The token can't charge
// without our API keys but is treated as a secret: never logged, never put in an error.
type Ref struct {
	Token    string
	Exp      string // MMYY
	Tran     int64
	Auth     string
	Terminal string
}

func (r Ref) String() string {
	v := url.Values{}
	set := func(k, s string) {
		if s != "" {
			v.Set(k, s)
		}
	}
	set("t", r.Token)
	set("e", r.Exp)
	if r.Tran != 0 {
		v.Set("x", strconv.FormatInt(r.Tran, 10))
	}
	set("a", r.Auth)
	set("n", r.Terminal)
	return v.Encode()
}

// ParseRef reads a Ref written by String.
func ParseRef(s string) (Ref, error) {
	v, err := url.ParseQuery(strings.TrimSpace(s))
	if err != nil {
		return Ref{}, fmt.Errorf("tranzila: unreadable provider reference")
	}
	r := Ref{Token: v.Get("t"), Exp: v.Get("e"), Auth: v.Get("a"), Terminal: v.Get("n")}
	if x := v.Get("x"); x != "" {
		if r.Tran, err = strconv.ParseInt(x, 10, 64); err != nil {
			return Ref{}, fmt.Errorf("tranzila: unreadable transaction index in the provider reference")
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

// expiry splits MMYY into the API's expire_month and four-digit expire_year.
func expiry(e string) (int, int, bool) {
	if len(e) != 4 {
		return 0, 0, false
	}
	m, err1 := strconv.Atoi(e[:2])
	y, err2 := strconv.Atoi(e[2:])
	if err1 != nil || err2 != nil || m < 1 || m > 12 {
		return 0, 0, false
	}
	return m, 2000 + y, true
}

// --- the signed checkout reference (DCdisable) ---

const refPrefix = "lnk1"

func (p *Provider) sign(pid uuid.UUID, amountMinor int64, currency string) string {
	mac := hmac.New(sha256.New, []byte(p.cfg.Secret))
	_, _ = fmt.Fprintf(mac, "lnk.by/tranzila/checkout|%s|%d|%s", pid, amountMinor, strings.ToUpper(currency))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// checkoutRef is the payment page's DCdisable value: unique per payment (so Tranzila refuses to take
// the same checkout twice) and signed, so a notify can't be pointed at another payment or amount.
func (p *Provider) checkoutRef(pid uuid.UUID, m payment.Money) string {
	cur := strings.ToUpper(m.Currency)
	return fmt.Sprintf("%s.%s.%d.%s.%s", refPrefix, pid, m.AmountMinor, cur, p.sign(pid, m.AmountMinor, cur))
}

func (p *Provider) parseCheckoutRef(s string) (uuid.UUID, payment.Money, error) {
	parts := strings.Split(strings.TrimSpace(s), ".")
	if len(parts) != 5 || parts[0] != refPrefix {
		return uuid.Nil, payment.Money{}, fmt.Errorf("tranzila: the transaction is not an lnk.by checkout")
	}
	pid, err := uuid.FromString(parts[1])
	if err != nil {
		return uuid.Nil, payment.Money{}, fmt.Errorf("tranzila: the transaction is not an lnk.by checkout")
	}
	n, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return uuid.Nil, payment.Money{}, fmt.Errorf("tranzila: the transaction is not an lnk.by checkout")
	}
	if !hmac.Equal([]byte(parts[4]), []byte(p.sign(pid, n, parts[3]))) {
		return uuid.Nil, payment.Money{}, fmt.Errorf("tranzila: the checkout reference's signature is wrong")
	}
	return pid, payment.Money{AmountMinor: n, Currency: parts[3]}, nil
}

// dcValue is the DCdisable of a charge or refund: the idempotency key, hashed when long
// (the field takes up to 254 characters).
func dcValue(kind, key string) string {
	v := "lnk." + kind + "." + key
	if len(v) <= 254 {
		return v
	}
	sum := sha256.Sum256([]byte(key))
	return "lnk." + kind + ".h" + hex.EncodeToString(sum[:])
}

// --- HTTP ---

// errAmbiguous marks a call whose outcome is unknown (network error, 5xx, unreadable answer).
var errAmbiguous = errors.New("tranzila: no clear answer")

// authHeaders are Tranzila's API headers: access token = hex(HMAC-SHA256(key = secret + request
// time + nonce, message = app key)), nonce = 80 hex characters (40 random bytes).
func (p *Provider) authHeaders(h http.Header) error {
	nb := make([]byte, 40)
	if _, err := rand.Read(nb); err != nil {
		return fmt.Errorf("tranzila: %w", err)
	}
	nonce := hex.EncodeToString(nb)
	ts := strconv.FormatInt(p.cfg.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(p.cfg.Secret+ts+nonce))
	_, _ = mac.Write([]byte(p.cfg.AppKey))
	h.Set("X-tranzila-api-app-key", p.cfg.AppKey)
	h.Set("X-tranzila-api-request-time", ts)
	h.Set("X-tranzila-api-nonce", nonce)
	h.Set("X-tranzila-api-access-token", hex.EncodeToString(mac.Sum(nil)))
	return nil
}

type apiError struct {
	ErrorCode int    `json:"error_code"`
	Message   string `json:"message"`
}

func (p *Provider) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("tranzila: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.APIBase+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("tranzila: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if err := p.authHeaders(req.Header); err != nil {
		return err
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", errAmbiguous, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%w: %s: %v", errAmbiguous, path, err)
	}
	switch {
	case resp.StatusCode >= 500:
		return fmt.Errorf("%w: %s: HTTP %d", errAmbiguous, path, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		var e apiError
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("tranzila: %s refused (HTTP %d, code %d): %s", path, resp.StatusCode, e.ErrorCode, safe(e.Message))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: %s: unreadable answer", errAmbiguous, path)
	}
	return nil
}

// flex reads a JSON string or number as a string (Tranzila returns e.g. auth_number either way;
// a number would lose an authorization number's leading zeros, so prefer the string form).
type flex string

func (f *flex) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*f = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = flex(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flex(n.String())
	return nil
}

// --- API types ---

type handshakeReq struct {
	TerminalName  string            `json:"terminal_name"`
	Sum           amount            `json:"sum"`
	RequestParams map[string]string `json:"request_params,omitempty"`
}

type handshakeResp struct {
	ErrorCode int    `json:"error_code"`
	Message   string `json:"message"`
	Thtk      string `json:"thtk"`
}

type lookupReq struct {
	TerminalName     string `json:"terminal_name"`
	TransactionIndex int64  `json:"transaction_index,omitempty"`
	StartDate        string `json:"transaction_start_date,omitempty"`
	EndDate          string `json:"transaction_end_date,omitempty"`
	Page             int    `json:"page,omitempty"`
}

// record is one row of POST /v1/transactions (TransactionResponse.transactions); every field is a string.
type record struct {
	Index                 flex `json:"index"`
	Amount                flex `json:"amount"`
	Currency              flex `json:"currency"`
	Token                 flex `json:"credit_card_token"`
	ExpirationMonth       flex `json:"expiration_month"`
	ExpirationYear        flex `json:"expiration_year"`
	AuthorizationNumber   flex `json:"authorization_number"`
	ProcessorResponseCode flex `json:"processor_response_code"`
	TxnType               flex `json:"txn_type"`
	UserDefined20         flex `json:"user_defined_20"` // DCdisable (terminal field 20)
}

type lookupResp struct {
	ErrorCode    int      `json:"error_code"`
	Message      string   `json:"message"`
	Transactions []record `json:"transactions"`
}

type item struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	UnitPrice   amount `json:"unit_price"`
	UnitsNumber int    `json:"units_number"`
	PriceType   string `json:"price_type"` // G = gross, VAT included
}

type udf struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type txnReq struct {
	TerminalName      string `json:"terminal_name"`
	TxnType           string `json:"txn_type"`
	TxnCurrencyCode   string `json:"txn_currency_code"`
	CardNumber        string `json:"card_number"`
	ExpireMonth       int    `json:"expire_month"`
	ExpireYear        int    `json:"expire_year"`
	ReferenceTxnID    int64  `json:"reference_txn_id,omitempty"`
	AuthorizationNum  string `json:"authorization_number,omitempty"`
	Items             []item `json:"items"`
	UserDefinedFields []udf  `json:"user_defined_fields,omitempty"`
	ResponseLanguage  string `json:"response_language"`
	CreatedBySystem   string `json:"created_by_system"`
}

type txnResult struct {
	ProcessorResponseCode flex `json:"processor_response_code"`
	TransactionID         flex `json:"transaction_id"`
	AuthNumber            flex `json:"auth_number"`
}

type txnResp struct {
	ErrorCode         int        `json:"error_code"`
	Message           string     `json:"message"`
	TransactionResult *txnResult `json:"transaction_result"`
}

const approved = "000"

func isApproved(code flex) bool {
	c := strings.TrimSpace(string(code))
	return c == approved || c == "0"
}

// --- Provider ---

func (p *Provider) lang(country string) string {
	if p.cfg.Lang != "" {
		return p.cfg.Lang
	}
	if strings.EqualFold(country, "IL") {
		return "il"
	}
	return "" // the page's default (English)
}

// StartCheckout returns the hosted payment page URL. The page charges the amount and creates a token
// (tranmode AK); the outcome arrives at the notify URL.
func (p *Provider) StartCheckout(ctx context.Context, req payment.CheckoutRequest) (payment.Checkout, error) {
	a, err := decimal(req.Amount)
	if err != nil {
		return payment.Checkout{}, err
	}
	cur, _ := pageCurrency(req.Amount.Currency)
	q := url.Values{}
	q.Set("sum", string(a))
	q.Set("currency", cur)
	q.Set("tranmode", "AK")
	q.Set("cred_type", "1")
	q.Set("DCdisable", p.checkoutRef(req.PaymentID, req.Amount))
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	set("success_url_address", req.SuccessURL)
	set("fail_url_address", req.CancelURL)
	notify := p.cfg.NotifyURL // TRANZILA_NOTIFY_URL overrides the URL billing computed
	if notify == "" {
		notify = req.WebhookURL
	}
	set("notify_url_address", notify)
	set("email", req.Email)
	set("pdesc", truncate(req.Description, 100))
	set("lang", p.lang(req.Country))
	if p.cfg.Handshake {
		var hs handshakeResp
		if err := p.post(ctx, "/v2/handshake/create", handshakeReq{
			TerminalName: p.cfg.Terminal, Sum: a, RequestParams: map[string]string{"payment_id": req.PaymentID.String()},
		}, &hs); err != nil {
			return payment.Checkout{}, err
		}
		if hs.ErrorCode != 0 || hs.Thtk == "" {
			return payment.Checkout{}, fmt.Errorf("tranzila: handshake refused (code %d): %s", hs.ErrorCode, safe(hs.Message))
		}
		q.Set("thtk", hs.Thtk)
	}
	return payment.Checkout{URL: p.cfg.DirectBase + "/" + p.cfg.Terminal + "/iframenew.php?" + q.Encode()}, nil
}

// lookupIndex fetches one transaction of terminal by index.
func (p *Provider) lookupIndex(ctx context.Context, terminal string, index int64) (*record, error) {
	var out lookupResp
	if err := p.post(ctx, "/v1/transactions", lookupReq{TerminalName: terminal, TransactionIndex: index}, &out); err != nil {
		return nil, err
	}
	for i := range out.Transactions {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(out.Transactions[i].Index)), 10, 64); err == nil && n == index {
			return &out.Transactions[i], nil
		}
	}
	return nil, fmt.Errorf("tranzila: transaction %d not found (code %d): %s", index, out.ErrorCode, safe(out.Message))
}

// ParseWebhook verifies a notify call by looking the transaction up and maps the record: approved →
// checkout.succeeded (ProviderRef = Ref with the token); declined → ErrIgnored (the customer may
// retry on the page). It makes an outbound call with the request's context.
func (p *Provider) ParseWebhook(r *http.Request) (payment.Event, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		return payment.Event{}, fmt.Errorf("tranzila: unreadable notify")
	}
	idx := strings.TrimSpace(r.Form.Get("index"))
	if idx == "" {
		idx = strings.TrimSpace(r.Form.Get("transaction_id"))
	}
	index, err := strconv.ParseInt(idx, 10, 64)
	if err != nil || index <= 0 {
		return payment.Event{}, fmt.Errorf("tranzila: the notify has no transaction index")
	}
	rec, err := p.lookupIndex(r.Context(), p.cfg.Terminal, index)
	if err != nil {
		return payment.Event{}, fmt.Errorf("tranzila: could not verify the notify: %w", err)
	}
	dc := strings.TrimSpace(string(rec.UserDefined20))
	if dc == "" {
		return payment.Event{}, fmt.Errorf("tranzila: transaction %d has no lnk.by reference (is terminal field 20 defined as DCdisable?)", index)
	}
	if claimed := strings.TrimSpace(r.Form.Get("DCdisable")); claimed != "" && claimed != dc {
		return payment.Event{}, fmt.Errorf("tranzila: the notify's reference does not match the transaction's")
	}
	pid, want, err := p.parseCheckoutRef(dc)
	if err != nil {
		return payment.Event{}, err
	}
	if !isApproved(rec.ProcessorResponseCode) {
		return payment.Event{}, fmt.Errorf("%w (payment %v: attempt declined, code %s)", ErrIgnored, pid, safe(string(rec.ProcessorResponseCode)))
	}
	got, ok := minor(string(rec.Amount), want.Currency)
	if !ok || got != want.AmountMinor || !sameCurrency(string(rec.Currency), want.Currency) {
		// money was taken, but not what lnk.by asked for (an edited page URL): refund it by hand
		return payment.Event{}, fmt.Errorf("tranzila: transaction %d for payment %v is %s %s, not %s; refund it in my.tranzila",
			index, pid, safe(string(rec.Amount)), safe(string(rec.Currency)), want.Format())
	}
	m, _ := strconv.Atoi(strings.TrimSpace(string(rec.ExpirationMonth)))
	y, _ := strconv.Atoi(strings.TrimSpace(string(rec.ExpirationYear)))
	ref := Ref{Token: strings.TrimSpace(string(rec.Token)), Exp: mmyy(m, y), Tran: index,
		Auth: strings.TrimSpace(string(rec.AuthorizationNumber)), Terminal: p.cfg.Terminal}
	if ref.Token == "" || ref.Exp == "" {
		return payment.Event{}, fmt.Errorf("tranzila: transaction %d for payment %v has no card token (is tranmode AK / the token module enabled?)", index, pid)
	}
	return payment.Event{Type: payment.CheckoutSucceeded, PaymentID: pid, ProviderRef: ref.String()}, nil
}

// Charge charges the saved token. DCdisable = the idempotency key, so Tranzila refuses a second
// charge with the same key for 24 hours; after a network error, or when Tranzila reports the
// duplicate, the adapter searches the last two days' transactions for that key.
func (p *Provider) Charge(ctx context.Context, req payment.ChargeRequest) (payment.Result, error) {
	if req.IdempotencyKey == "" {
		return payment.Result{}, fmt.Errorf("tranzila: charge: idempotency key is required")
	}
	a, err := decimal(req.Amount)
	if err != nil {
		return payment.Result{}, err
	}
	saved, err := ParseRef(req.ProviderRef)
	if err != nil {
		return payment.Result{}, err
	}
	month, year, ok := expiry(saved.Exp)
	if saved.Token == "" || !ok {
		return payment.Result{}, fmt.Errorf("tranzila: charge: no saved card for this subscription")
	}
	dc := dcValue("c", req.IdempotencyKey)
	in := txnReq{
		TerminalName: p.cfg.TokenTerminal, TxnType: "debit", TxnCurrencyCode: strings.ToUpper(req.Amount.Currency),
		CardNumber: saved.Token, ExpireMonth: month, ExpireYear: year,
		Items:             []item{{Name: itemName(req.Description), Type: "I", UnitPrice: a, UnitsNumber: 1, PriceType: "G"}},
		UserDefinedFields: []udf{{Name: "DCdisable", Value: dc}},
		ResponseLanguage:  "english", CreatedBySystem: "lnk.by",
	}
	card := Ref{Token: saved.Token, Exp: saved.Exp, Terminal: p.cfg.TokenTerminal}
	var out txnResp
	if err := p.post(ctx, "/v1/transaction/credit_card/create", in, &out); err != nil {
		if !errors.Is(err, errAmbiguous) {
			return payment.Result{}, err
		}
		if r, ok := p.findByDC(ctx, dc, card); ok {
			return r, nil
		}
		return payment.Result{}, err
	}
	if out.ErrorCode == 0 && out.TransactionResult != nil && isApproved(out.TransactionResult.ProcessorResponseCode) {
		card.Tran, _ = strconv.ParseInt(strings.TrimSpace(string(out.TransactionResult.TransactionID)), 10, 64)
		card.Auth = strings.TrimSpace(string(out.TransactionResult.AuthNumber))
		return payment.Result{Status: payment.StatusSucceeded, ProviderRef: card.String()}, nil
	}
	if duplicate(out.Message) {
		if r, ok := p.findByDC(ctx, dc, card); ok {
			return r, nil
		}
	}
	code := strconv.Itoa(out.ErrorCode)
	if out.TransactionResult != nil && out.ErrorCode == 0 {
		code = string(out.TransactionResult.ProcessorResponseCode)
	}
	return payment.Result{Status: payment.StatusFailed, Message: failMessage(code, out.Message)}, nil
}

// duplicate recognizes Tranzila's DCdisable answer ("This payment has already been made, please
// contact the business" / "This payment has already been paid…"). Its error code is not documented.
func duplicate(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "already been made") || strings.Contains(m, "already been paid")
}

// findByDC searches yesterday's and today's transactions of the token terminal for an approved one
// with DCdisable = dc (the lookup has no search by field, so it pages through dates; at most 5 pages
// of 1000 rows). ok=false: not found or no answer.
func (p *Provider) findByDC(ctx context.Context, dc string, card Ref) (payment.Result, bool) {
	now := p.cfg.Now().UTC()
	q := lookupReq{TerminalName: p.cfg.TokenTerminal, StartDate: now.AddDate(0, 0, -1).Format("2006-01-02"), EndDate: now.AddDate(0, 0, 1).Format("2006-01-02")}
	for page := 1; page <= 5; page++ {
		q.Page = page
		var out lookupResp
		if err := p.post(ctx, "/v1/transactions", q, &out); err != nil {
			return payment.Result{}, false
		}
		for _, rec := range out.Transactions {
			if strings.TrimSpace(string(rec.UserDefined20)) != dc || !isApproved(rec.ProcessorResponseCode) {
				continue
			}
			card.Tran, _ = strconv.ParseInt(strings.TrimSpace(string(rec.Index)), 10, 64)
			card.Auth = strings.TrimSpace(string(rec.AuthorizationNumber))
			return payment.Result{Status: payment.StatusSucceeded, ProviderRef: card.String()}, true
		}
		if len(out.Transactions) < 1000 {
			break
		}
	}
	return payment.Result{}, false
}

// Refund credits (part of) a transaction: txn_type credit with reference_txn_id and
// authorization_number, on the terminal of the original transaction. DCdisable carries the
// idempotency key; whether Tranzila applies its duplicate guard to credits is not documented
// (TODO(sandbox)), so a refund is never retried here.
func (p *Provider) Refund(ctx context.Context, req payment.RefundRequest) (string, error) {
	if req.IdempotencyKey == "" {
		return "", fmt.Errorf("tranzila: refund: idempotency key is required")
	}
	a, err := decimal(req.Amount)
	if err != nil {
		return "", err
	}
	ref, err := ParseRef(req.PaymentRef)
	if err != nil {
		return "", err
	}
	month, year, ok := expiry(ref.Exp)
	if ref.Tran == 0 || ref.Auth == "" || ref.Token == "" || !ok {
		return "", fmt.Errorf("tranzila: refund: the payment's reference lacks the transaction or card Tranzila needs for a credit")
	}
	terminal := ref.Terminal
	if terminal == "" {
		terminal = p.cfg.TokenTerminal
	}
	var out txnResp
	if err := p.post(ctx, "/v1/transaction/credit_card/create", txnReq{
		TerminalName: terminal, TxnType: "credit", TxnCurrencyCode: strings.ToUpper(req.Amount.Currency),
		CardNumber: ref.Token, ExpireMonth: month, ExpireYear: year,
		ReferenceTxnID: ref.Tran, AuthorizationNum: ref.Auth,
		Items:             []item{{Name: "Refund", Type: "I", UnitPrice: a, UnitsNumber: 1, PriceType: "G"}},
		UserDefinedFields: []udf{{Name: "DCdisable", Value: dcValue("r", req.IdempotencyKey)}},
		ResponseLanguage:  "english", CreatedBySystem: "lnk.by",
	}, &out); err != nil {
		return "", err
	}
	if out.ErrorCode != 0 || out.TransactionResult == nil || !isApproved(out.TransactionResult.ProcessorResponseCode) {
		code := strconv.Itoa(out.ErrorCode)
		if out.ErrorCode == 0 && out.TransactionResult != nil {
			code = string(out.TransactionResult.ProcessorResponseCode)
		}
		return "", fmt.Errorf("tranzila: refund refused: %s", failMessage(code, out.Message))
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(out.TransactionResult.TransactionID)), 10, 64)
	return Ref{Tran: n, Auth: strings.TrimSpace(string(out.TransactionResult.AuthNumber)), Terminal: terminal}.String(), nil
}

// --- helpers ---

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

func truncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n])
	}
	return string(r)
}

func itemName(desc string) string {
	if d := truncate(desc, 100); d != "" {
		return d
	}
	return "lnk.by subscription"
}

var digitRun = regexp.MustCompile(`\d[\d \-]{6,}\d`)

// safe makes provider text fit to show and store: no long digit runs (card numbers), short.
func safe(s string) string {
	return truncate(digitRun.ReplaceAllString(s, "…"), 200)
}

func failMessage(code, msg string) string {
	m := safe(msg)
	if m == "" || strings.EqualFold(m, "success") {
		m = "declined"
	}
	return fmt.Sprintf("Tranzila: %s (code %s)", m, safe(code))
}
