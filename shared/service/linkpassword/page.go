package linkpassword

import (
	"bytes"
	"html/template"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/lnk.by/shared/service/landingpage"
)

// Server-side i18n (docs/I18N.md, phase I8) isn't built yet, so the password page carries its own
// small catalog in the languages the web app ships (en, ru, he) and picks one from Accept-Language.
// Fold it into the shared server catalog when I8 lands.

type msgKey int

const (
	msgNone msgKey = iota // no message
	msgTitle
	msgLead
	msgLabel
	msgShow
	msgSubmit
	msgWrong
	msgTooMany
)

var catalog = map[string]map[msgKey]string{
	"en": {
		msgTitle:   "Password required",
		msgLead:    "This link is password-protected. Enter the password to continue.",
		msgLabel:   "Password",
		msgShow:    "Show password",
		msgSubmit:  "Continue",
		msgWrong:   "Wrong password. Please try again.",
		msgTooMany: "Too many attempts. Please try again later.",
	},
	"ru": {
		msgTitle:   "Требуется пароль",
		msgLead:    "Эта ссылка защищена паролем. Введите пароль, чтобы продолжить.",
		msgLabel:   "Пароль",
		msgShow:    "Показать пароль",
		msgSubmit:  "Продолжить",
		msgWrong:   "Неверный пароль. Попробуйте ещё раз.",
		msgTooMany: "Слишком много попыток. Попробуйте позже.",
	},
	"he": {
		msgTitle:   "נדרשת סיסמה",
		msgLead:    "קישור זה מוגן בסיסמה. יש להזין את הסיסמה כדי להמשיך.",
		msgLabel:   "סיסמה",
		msgShow:    "הצגת הסיסמה",
		msgSubmit:  "המשך",
		msgWrong:   "סיסמה שגויה. נסו שוב.",
		msgTooMany: "יותר מדי ניסיונות. נסו שוב מאוחר יותר.",
	},
}

var rtl = map[string]bool{"he": true}

// PickLanguage returns the best supported language for an Accept-Language header ("en" by default).
// Tags are ranked by q-value (ties keep header order); only the primary subtag is matched.
func PickLanguage(acceptLanguage string) string {
	type cand struct {
		lang string
		q    float64
		pos  int
	}
	var cs []cand
	for i, part := range strings.Split(acceptLanguage, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		tag := strings.ToLower(strings.TrimSpace(fields[0]))
		if tag == "" {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			if v, ok := strings.CutPrefix(strings.TrimSpace(f), "q="); ok {
				if p, err := strconv.ParseFloat(v, 64); err == nil {
					q = p
				}
			}
		}
		primary, _, _ := strings.Cut(tag, "-")
		if primary == "iw" { // legacy code for Hebrew
			primary = "he"
		}
		cs = append(cs, cand{primary, q, i})
	}
	sort.SliceStable(cs, func(a, b int) bool { return cs[a].q > cs[b].q })
	for _, c := range cs {
		if _, ok := catalog[c.lang]; ok && c.q > 0 {
			return c.lang
		}
	}
	return "en"
}

var formTmpl = template.Must(template.New("form").Parse(`<!doctype html>
<html lang="{{.Lang}}" dir="{{.Dir}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}}</title>
<style>
  *{box-sizing:border-box}
  body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:16px;
    font:16px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif;
    background:#f1f5f9;color:#0f172a}
  main{width:100%;max-width:380px;background:#fff;border-radius:14px;padding:28px 24px;
    box-shadow:0 1px 3px rgba(15,23,42,.08),0 8px 24px rgba(15,23,42,.06)}
  .icon{font-size:32px;line-height:1;margin-bottom:12px}
  h1{font-size:20px;margin:0 0 6px}
  p{margin:0 0 18px;color:#475569;font-size:15px}
  label{display:block;font-size:14px;font-weight:600;margin-bottom:6px}
  input[type=password],input[type=text]{width:100%;font:inherit;padding:11px 12px;border:1px solid #cbd5e1;
    border-radius:10px;background:#fff;color:inherit}
  input:focus{outline:2px solid #6366f1;outline-offset:1px;border-color:#6366f1}
  .show{display:flex;align-items:center;gap:8px;margin:10px 0 18px;font-size:14px;color:#475569;font-weight:400}
  button{width:100%;font:inherit;font-weight:600;padding:11px 12px;border:0;border-radius:10px;
    background:#4f46e5;color:#fff;cursor:pointer}
  button:hover{background:#4338ca}
  .error{margin:0 0 14px;padding:10px 12px;border-radius:10px;background:#fef2f2;color:#b91c1c;font-size:14px}
  @media (prefers-color-scheme:dark){
    body{background:#0b1220;color:#e2e8f0} main{background:#111a2e;box-shadow:none}
    p,.show{color:#94a3b8} input[type=password],input[type=text]{background:#0b1220;border-color:#334155}
    .error{background:#3b0d0d;color:#fca5a5}
  }
</style>
</head>
<body>
<main>
  <div class="icon" aria-hidden="true">🔒</div>
  <h1>{{.Title}}</h1>
  <p>{{.Lead}}</p>
  {{if .Error}}<div class="error" role="alert">{{.Error}}</div>{{end}}
  <form method="post" autocomplete="off">
    <label for="pw">{{.Label}}</label>
    <input id="pw" name="password" type="password" required autofocus maxlength="200" autocomplete="current-password">
    <label class="show"><input id="show" type="checkbox"> {{.Show}}</label>
    <button type="submit">{{.Submit}}</button>
  </form>
</main>
<script>
document.getElementById("show").addEventListener("change", function (e) {
  document.getElementById("pw").type = e.target.checked ? "text" : "password";
});
</script>
</body>
</html>
`))

// FormPage renders the password form in lang (a PickLanguage result) with an optional error message.
func FormPage(lang string, errMsg msgKey) string {
	m, ok := catalog[lang]
	if !ok {
		lang, m = "en", catalog["en"]
	}
	dir := "ltr"
	if rtl[lang] {
		dir = "rtl"
	}
	data := map[string]string{
		"Lang": lang, "Dir": dir,
		"Title": m[msgTitle], "Lead": m[msgLead], "Label": m[msgLabel], "Show": m[msgShow], "Submit": m[msgSubmit],
	}
	if errMsg != msgNone {
		data["Error"] = m[errMsg]
	}
	var b bytes.Buffer
	_ = formTmpl.Execute(&b, data)
	return b.String()
}

var crawlerTmpl = template.Must(template.New("crawler").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}}</title>
<meta property="og:title" content="{{.Title}}">
<meta property="og:description" content="This link is password-protected.">
<meta property="og:type" content="website">
{{if .URL}}<meta property="og:url" content="{{.URL}}">{{end}}
{{if .Image}}<meta property="og:image" content="{{.Image}}">{{end}}
<meta name="twitter:card" content="summary">
<meta name="twitter:title" content="{{.Title}}">
<meta name="twitter:description" content="This link is password-protected.">
{{if .Image}}<meta name="twitter:image" content="{{.Image}}">{{end}}
</head><body><p>This link is password-protected.</p></body></html>
`))

// CrawlerPage is what a social/messenger preview crawler gets for a protected link: a neutral card
// with no target title, description or image, and no redirect to the target.
func CrawlerPage(shortURL string) string {
	return crawlerCard("Protected link", "", shortURL)
}

// crawlerPageFor is CrawlerPage, but for a link with a custom password page the card carries that
// page's heading and logo: the owner chose them for the protected link's public face, and neither says
// anything about the target. The description stays neutral and the target is never included.
func crawlerPageFor(custom *landingpage.LandingPage, shortURL string) string {
	if custom == nil {
		return CrawlerPage(shortURL)
	}
	title, img := landingpage.PasswordCard(custom)
	if title == "" {
		title = "Protected link"
	}
	return crawlerCard(title, absoluteURL(img, shortURL), shortURL)
}

func crawlerCard(title, image, shortURL string) string {
	var b bytes.Buffer
	_ = crawlerTmpl.Execute(&b, map[string]string{"Title": title, "Image": image, "URL": shortURL})
	return b.String()
}

// absoluteURL resolves a page image (usually a root-relative "/landingpages/images/…" path) against the
// link's public URL, as crawlers need an absolute og:image. "" when it can't.
func absoluteURL(ref, base string) string {
	if ref == "" {
		return ""
	}
	b, err := url.Parse(base)
	if err != nil || b.Host == "" {
		return ""
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	abs := b.ResolveReference(r)
	if abs.Scheme != "http" && abs.Scheme != "https" {
		return ""
	}
	return abs.String()
}
