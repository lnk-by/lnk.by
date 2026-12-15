// Package routing evaluates router branch conditions against the signals of an incoming request
// (OS, device, browser, country, language, hour). Conditions are CEL expressions, so a simple
// rule UI and a raw-CEL power mode share one engine. Compiled programs are cached (conditions
// change rarely, redirects are hot).
package routing

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // embed the IANA zone DB as a fallback so now.getHours("Europe/Berlin") et al.
	// resolve even on minimal images (e.g. Lambda) that ship no system zoneinfo.

	"cel.dev/cel-go/cel"
	"github.com/mileusna/useragent"

	"github.com/lnk.by/shared/service/stats/maxmind"
)

// Context is the set of request signals a condition can test.
type Context struct {
	OS      string   // ios | android | windows | macos | linux | other
	Device  string   // mobile | tablet | desktop | bot | other
	Browser string   // e.g. Chrome, Safari
	Country string   // ISO-3166 alpha-2, upper-case ("" / "UNKNOWN" if not resolved)
	Lang    string    // primary (most-preferred) language subtag, lower-case ("" if unknown)
	Langs   []string  // all accepted language subtags, most-preferred first (from Accept-Language)
	Hour    int       // 0-23, UTC (shorthand for now.getHours())
	Now     time.Time // request time; exposed as a CEL timestamp for now.getDayOfWeek() etc.
	TZ      string    // visitor's IANA zone, approximated from country ("" -> UTC); for now.getHours(tz)
}

func (c Context) activation() map[string]any {
	return map[string]any{
		"os": c.OS, "device": c.Device, "browser": c.Browser,
		"country": c.Country, "lang": c.Lang, "langs": c.Langs,
		"hour": c.Hour, "now": c.Now, "tz": c.TZ,
	}
}

// celEnv declares the variables a condition may reference. Built once.
var celEnv = sync.OnceValues(func() (*cel.Env, error) {
	return cel.NewEnv(
		cel.Variable("os", cel.StringType),
		cel.Variable("device", cel.StringType),
		cel.Variable("browser", cel.StringType),
		cel.Variable("country", cel.StringType),
		cel.Variable("lang", cel.StringType),
		cel.Variable("langs", cel.ListType(cel.StringType)),
		cel.Variable("hour", cel.IntType),
		cel.Variable("now", cel.TimestampType),
		cel.Variable("tz", cel.StringType),
	)
})

var (
	cacheMu sync.RWMutex
	cache   = map[string]cel.Program{}
)

// Compile returns a cached, type-checked CEL program for a boolean condition expression.
func Compile(expr string) (cel.Program, error) {
	cacheMu.RLock()
	prg, ok := cache[expr]
	cacheMu.RUnlock()
	if ok {
		return prg, nil
	}

	env, err := celEnv()
	if err != nil {
		return nil, fmt.Errorf("failed to build CEL env: %w", err)
	}
	ast, iss := env.Compile(expr)
	if iss != nil && iss.Err() != nil {
		return nil, fmt.Errorf("invalid condition %q: %w", expr, iss.Err())
	}
	if ast.OutputType() != cel.BoolType {
		return nil, fmt.Errorf("condition %q must evaluate to true/false", expr)
	}
	prg, err = env.Program(ast)
	if err != nil {
		return nil, fmt.Errorf("failed to build program for %q: %w", expr, err)
	}

	cacheMu.Lock()
	cache[expr] = prg
	cacheMu.Unlock()
	return prg, nil
}

// Validate type-checks a condition expression (used by the API before a router is saved).
func Validate(expr string) error {
	_, err := Compile(expr)
	return err
}

// Eval runs a compiled condition against a context, returning its boolean result.
func Eval(prg cel.Program, c Context) (bool, error) {
	out, _, err := prg.Eval(c.activation())
	if err != nil {
		return false, fmt.Errorf("failed to evaluate condition: %w", err)
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("condition did not return true/false")
	}
	return b, nil
}

// BuildContext derives the evaluation context from an incoming request's signals. tzHint is an
// optional browser-reported IANA zone (e.g. a ?tz= query param an interstitial page appends from
// Intl.DateTimeFormat); when it names a real zone it wins over the country approximation, otherwise
// it is ignored (a bogus or spoofed value must not break time-based conditions).
func BuildContext(ctx context.Context, userAgent, ip, acceptLanguage, tzHint string, now time.Time) Context {
	ua := useragent.Parse(userAgent)
	langs := langsOf(acceptLanguage)
	lang := ""
	if len(langs) > 0 {
		lang = langs[0]
	}
	country := strings.ToUpper(maxmind.IPToCountry(ctx, ip))
	tz := tzForCountry(country)
	if hint := validTZ(tzHint); hint != "" {
		tz = hint
	}
	return Context{
		OS:      osOf(ua),
		Device:  deviceOf(ua),
		Browser: ua.Name,
		Country: country,
		Lang:    lang,
		Langs:   langs,
		Hour:    now.UTC().Hour(),
		Now:     now,
		TZ:      tz,
	}
}

// validTZ returns name if it is a real IANA zone, else "" — so a bogus or hand-edited ?tz= value is
// ignored (falling back to the country approximation) rather than erroring every now.getHours(tz).
func validTZ(name string) string {
	if name == "" || name == "Local" {
		return ""
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ""
	}
	return name
}

func osOf(ua useragent.UserAgent) string {
	switch {
	case ua.IsIOS():
		return "ios"
	case ua.IsAndroid():
		return "android"
	case ua.IsWindows():
		return "windows"
	case ua.IsMacOS():
		return "macos"
	case ua.IsLinux():
		return "linux"
	default:
		return "other"
	}
}

func deviceOf(ua useragent.UserAgent) string {
	switch {
	case ua.Bot:
		return "bot"
	case ua.Tablet:
		return "tablet"
	case ua.Mobile:
		return "mobile"
	case ua.Desktop:
		return "desktop"
	default:
		return "other"
	}
}

// langsOf extracts the primary subtag of every Accept-Language entry, lower-cased, in the header's
// order (which is the client's preference order), e.g. "en-US,en;q=0.9,fr;q=0.8" -> ["en", "fr"].
// Duplicates (e.g. en-US and en both reducing to "en") are collapsed, keeping the first occurrence.
// Quality values are not sorted on: browsers already list entries most-preferred first.
func langsOf(accept string) []string {
	var out []string
	seen := map[string]bool{}
	for _, entry := range strings.Split(accept, ",") {
		tag := strings.TrimSpace(entry)
		for _, sep := range []byte{';', '-'} { // drop ";q=0.8" weight and the region subtag
			if i := strings.IndexByte(tag, sep); i >= 0 {
				tag = tag[:i]
			}
		}
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || tag == "*" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}
