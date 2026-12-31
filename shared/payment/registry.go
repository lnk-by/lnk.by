package payment

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// Info describes a provider to customers and superadmins: its display name and the payment methods it
// typically offers. Known names have a built-in description; a provider may override it with Describe or
// by implementing Describer.
type Info struct {
	DisplayName string   `json:"displayName"`
	Methods     []string `json:"methods"`
}

var (
	infoMu sync.RWMutex
	infos  = map[string]Info{
		FakeName:   {DisplayName: "Test payments", Methods: []string{"Test card"}},
		"paddle":   {DisplayName: "Paddle", Methods: []string{"Card", "PayPal", "Apple Pay", "Google Pay"}},
		"paypal":   {DisplayName: "PayPal", Methods: []string{"PayPal", "Card"}},
		"cardcom":  {DisplayName: "Cardcom", Methods: []string{"Card", "Bit", "Apple Pay", "Google Pay"}},
		"tranzila": {DisplayName: "Tranzila", Methods: []string{"Card", "Bit", "Apple Pay", "Google Pay"}},
	}
)

// Describe sets the description of a provider name (shown before the provider is configured, too).
func Describe(name string, info Info) {
	infoMu.Lock()
	defer infoMu.Unlock()
	infos[strings.ToLower(name)] = info
}

// InfoOf returns the description of a provider name (its name and no methods when unknown).
func InfoOf(name string) Info {
	infoMu.RLock()
	defer infoMu.RUnlock()
	if i, ok := infos[strings.ToLower(name)]; ok {
		return i
	}
	return Info{DisplayName: name, Methods: []string{}}
}

// infoOfProvider prefers the provider's own description.
func infoOfProvider(p Provider) Info {
	if d, ok := p.(Describer); ok {
		return Info{DisplayName: d.DisplayName(), Methods: d.Methods()}
	}
	return InfoOf(p.Name())
}

// Known returns every registered provider name, sorted.
func Known() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(factories))
	for k := range factories {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Names returns every provider name lnk.by knows: the registered ones and the described ones (a provider
// whose package is not built into this binary still has a description), sorted.
func Names() []string {
	seen := map[string]bool{}
	for _, k := range Known() {
		seen[k] = true
	}
	infoMu.RLock()
	for k := range infos {
		seen[k] = true
	}
	infoMu.RUnlock()
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ProviderStatus is what superadmins see about a registered provider.
type ProviderStatus struct {
	Name string `json:"name"`
	Info
	Configured bool   `json:"configured"`
	Test       bool   `json:"test"`
	Default    bool   `json:"default"`
	Note       string `json:"note,omitempty"` // why it is not available (never a secret)
}

// Registry holds the providers built at startup, by name, and the default one (PAYMENT_PROVIDER).
type Registry struct {
	providers map[string]Provider
	statuses  map[string]ProviderStatus
	def       string
}

// NewRegistry is a registry of the given providers; def names the default ("" = the first). For tests
// and for BuildRegistry.
func NewRegistry(def string, ps ...Provider) *Registry {
	r := &Registry{providers: map[string]Provider{}, statuses: map[string]ProviderStatus{}, def: strings.ToLower(def)}
	for _, p := range ps {
		r.add(p)
		if r.def == "" {
			r.def = p.Name()
		}
	}
	return r
}

func (r *Registry) add(p Provider) {
	name := strings.ToLower(p.Name())
	r.providers[name] = p
	r.statuses[name] = ProviderStatus{Name: name, Info: infoOfProvider(p), Configured: true, Test: p.Test()}
}

// With returns a copy of r with p added (replacing a provider of the same name); def != "" also makes it
// the default.
func (r *Registry) With(p Provider, def bool) *Registry {
	c := &Registry{providers: map[string]Provider{}, statuses: map[string]ProviderStatus{}, def: r.def}
	for k, v := range r.providers {
		c.providers[k] = v
	}
	for k, v := range r.statuses {
		c.statuses[k] = v
	}
	c.add(p)
	if def || c.def == "" {
		c.def = strings.ToLower(p.Name())
	}
	return c
}

// Get returns a configured provider by name.
func (r *Registry) Get(name string) (Provider, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.providers[strings.ToLower(strings.TrimSpace(name))]
	return p, ok
}

// DefaultName is the default provider's name (PAYMENT_PROVIDER, or fake when not live).
func (r *Registry) DefaultName() string {
	if r == nil {
		return ""
	}
	return r.def
}

// Default returns the default provider.
func (r *Registry) Default() (Provider, error) {
	if r == nil || r.def == "" {
		return nil, fmt.Errorf("no default payment provider: set PAYMENT_PROVIDER")
	}
	p, ok := r.providers[r.def]
	if !ok {
		return nil, fmt.Errorf("the default payment provider %q is not configured", r.def)
	}
	return p, nil
}

// Configured returns the configured providers' names, sorted.
func (r *Registry) Configured() []string {
	out := []string{}
	if r == nil {
		return out
	}
	for k := range r.providers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Status returns the status of one known provider.
func (r *Registry) Status(name string) (ProviderStatus, bool) {
	for _, s := range r.Statuses() {
		if s.Name == strings.ToLower(name) {
			return s, true
		}
	}
	return ProviderStatus{}, false
}

// Statuses returns every known provider (registered or configured), sorted by name.
func (r *Registry) Statuses() []ProviderStatus {
	seen := map[string]bool{}
	out := []ProviderStatus{}
	add := func(s ProviderStatus) {
		if seen[s.Name] {
			return
		}
		seen[s.Name] = true
		s.Default = r != nil && s.Name == r.def
		if s.Methods == nil {
			s.Methods = []string{}
		}
		out = append(out, s)
	}
	if r != nil {
		for _, s := range r.statuses {
			add(s)
		}
	}
	registered := map[string]bool{}
	for _, name := range Known() {
		registered[name] = true
	}
	for _, name := range Names() {
		note := "not configured"
		if !registered[name] {
			note = "not built into this server"
		}
		add(ProviderStatus{Name: name, Info: InfoOf(name), Note: note})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// BuildRegistry builds every registered provider whose configuration is present. A Factory returning
// ErrNotConfigured is skipped; any other error is a misconfiguration and fails. The fake provider is
// available unless BILLING_LIVE=true. With BILLING_LIVE=true, a real provider in test (sandbox) mode
// refuses to start, and so does a deployment whose default provider (PAYMENT_PROVIDER, required) is not
// a configured live provider. PAYMENT_PROVIDER empty means fake when not live.
func BuildRegistry() (*Registry, error) {
	live := Live()
	mu.RLock()
	fs := make(map[string]Factory, len(factories))
	for k, v := range factories {
		fs[k] = v
	}
	mu.RUnlock()
	names := make([]string, 0, len(fs))
	for k := range fs {
		names = append(names, k)
	}
	sort.Strings(names)

	r := &Registry{providers: map[string]Provider{}, statuses: map[string]ProviderStatus{}}
	var errs []error
	for _, name := range names {
		if name == FakeName && live {
			r.statuses[name] = ProviderStatus{Name: name, Info: InfoOf(name), Test: true, Note: "off when BILLING_LIVE=true"}
			continue
		}
		p, err := fs[name]()
		switch {
		case errors.Is(err, ErrNotConfigured):
			r.statuses[name] = ProviderStatus{Name: name, Info: InfoOf(name), Note: "not configured"}
			continue
		case err != nil:
			r.statuses[name] = ProviderStatus{Name: name, Info: InfoOf(name), Note: "misconfigured"}
			errs = append(errs, fmt.Errorf("payment provider %q: %w", name, err))
			continue
		case live && p.Test():
			r.statuses[name] = ProviderStatus{Name: name, Info: infoOfProvider(p), Test: true, Note: "test mode refused when BILLING_LIVE=true"}
			errs = append(errs, fmt.Errorf("payment provider %q is in test (sandbox) mode and refuses to start when BILLING_LIVE=true", name))
			continue
		}
		r.add(p)
	}

	def := strings.ToLower(strings.TrimSpace(os.Getenv("PAYMENT_PROVIDER")))
	switch {
	case def == "" && live:
		errs = append(errs, fmt.Errorf("BILLING_LIVE=true: set PAYMENT_PROVIDER to a live real payment provider (known: %s)", strings.Join(names, ", ")))
	case def == "":
		def = FakeName
	}
	if def != "" {
		if _, ok := fs[def]; !ok {
			errs = append(errs, fmt.Errorf("unknown PAYMENT_PROVIDER %q (known: %s)", def, strings.Join(names, ", ")))
		} else if _, ok := r.providers[def]; !ok {
			if def == FakeName && live {
				errs = append(errs, fmt.Errorf("payment provider %q moves no real money and refuses to start when BILLING_LIVE=true; set PAYMENT_PROVIDER to a real provider", def))
			} else if s := r.statuses[def]; s.Note == "not configured" {
				errs = append(errs, fmt.Errorf("PAYMENT_PROVIDER %q is not configured (see docs/BILLING.md, \"Payment providers\")", def))
			}
		}
		r.def = def
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return r, nil
}
