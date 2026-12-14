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

	"cel.dev/cel-go/cel"
	"github.com/mileusna/useragent"

	"github.com/lnk.by/shared/service/stats/maxmind"
)

// Context is the set of request signals a condition can test.
type Context struct {
	OS      string // ios | android | windows | macos | linux | other
	Device  string // mobile | tablet | desktop | bot | other
	Browser string // e.g. Chrome, Safari
	Country string // ISO-3166 alpha-2, upper-case ("" / "UNKNOWN" if not resolved)
	Lang    string // primary language subtag, lower-case ("" if unknown)
	Hour    int    // 0-23, UTC
}

func (c Context) activation() map[string]any {
	return map[string]any{
		"os": c.OS, "device": c.Device, "browser": c.Browser,
		"country": c.Country, "lang": c.Lang, "hour": c.Hour,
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
		cel.Variable("hour", cel.IntType),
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

// BuildContext derives the evaluation context from an incoming request's signals.
func BuildContext(ctx context.Context, userAgent, ip, acceptLanguage string, now time.Time) Context {
	ua := useragent.Parse(userAgent)
	return Context{
		OS:      osOf(ua),
		Device:  deviceOf(ua),
		Browser: ua.Name,
		Country: strings.ToUpper(maxmind.IPToCountry(ctx, ip)),
		Lang:    primaryLang(acceptLanguage),
		Hour:    now.UTC().Hour(),
	}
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

// primaryLang extracts the primary subtag of the first Accept-Language entry, e.g.
// "en-US,fr;q=0.8" -> "en".
func primaryLang(accept string) string {
	first := strings.TrimSpace(accept)
	if first == "" {
		return ""
	}
	for _, sep := range []byte{',', ';', '-'} {
		if i := strings.IndexByte(first, sep); i >= 0 {
			first = first[:i]
		}
	}
	return strings.ToLower(strings.TrimSpace(first))
}
