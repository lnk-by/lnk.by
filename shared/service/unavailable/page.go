package unavailable

import (
	"bytes"
	"html/template"
	"time"

	"github.com/lnk.by/shared/service/visitorlang"
)

// text is one reason's wording. A reason with an instant reads Lead, then Before + <time> + After.
type text struct {
	Title, Lead, Before, After string
}

// strings of one language: the reasons and the footer (FooterLead + a link to the app).
type strs struct {
	reasons    map[Reason]text
	footerLead string
}

// catalog of the visitor page in the languages the web app ships (visitorlang.Supported). Fold it into
// the shared server catalog when server-side i18n (docs/I18N.md, phase I8) lands.
var catalog = map[string]strs{
	"en": {
		reasons: map[Reason]text{
			NotFound:    {Title: "Link not found", Lead: "There is no link at this address. Check that it was typed correctly."},
			Expired:     {Title: "This link has expired", Lead: "It is no longer available."},
			NotYet:      {Title: "This link isn't active yet", Before: "It will start working at ", After: "."},
			Disabled:    {Title: "This link is unavailable", Lead: "It has been turned off and can't be opened."},
			HourLimit:   {Title: "This link has reached its hourly click limit", Before: "It will work again at ", After: "."},
			DayLimit:    {Title: "This link has reached its daily click limit", Before: "It will work again at ", After: "."},
			Exhausted:   {Title: "This link has reached its click limit", Lead: "It can't be opened any more."},
			ServerError: {Title: "Something went wrong", Lead: "Something went wrong on our side. Please try again."},
			TargetDown:  {Title: "This page is temporarily unavailable", Lead: "The site this link leads to isn't responding right now. Please try again a little later."},
		},
		footerLead: "Make your own short links free —",
	},
	"ru": {
		reasons: map[Reason]text{
			NotFound:    {Title: "Ссылка не найдена", Lead: "По этому адресу нет ссылки. Проверьте, правильно ли он набран."},
			Expired:     {Title: "Срок действия ссылки истёк", Lead: "Она больше недоступна."},
			NotYet:      {Title: "Ссылка ещё не активна", Before: "Начнёт работать: ", After: ""},
			Disabled:    {Title: "Ссылка недоступна", Lead: "Она отключена и не может быть открыта."},
			HourLimit:   {Title: "Лимит переходов по ссылке на этот час исчерпан", Before: "Снова заработает: ", After: ""},
			DayLimit:    {Title: "Лимит переходов по ссылке на сегодня исчерпан", Before: "Снова заработает: ", After: ""},
			Exhausted:   {Title: "Лимит переходов по ссылке исчерпан", Lead: "Её больше нельзя открыть."},
			ServerError: {Title: "Что-то пошло не так", Lead: "Что-то пошло не так на нашей стороне. Попробуйте ещё раз."},
			TargetDown:  {Title: "Страница временно недоступна", Lead: "Сайт, на который ведёт ссылка, сейчас не отвечает. Попробуйте немного позже."},
		},
		footerLead: "Создайте свои короткие ссылки бесплатно —",
	},
	"he": {
		reasons: map[Reason]text{
			NotFound:    {Title: "הקישור לא נמצא", Lead: "אין קישור בכתובת הזו. כדאי לבדוק שהיא הוקלדה נכון."},
			Expired:     {Title: "תוקף הקישור פג", Lead: "הוא כבר אינו זמין."},
			NotYet:      {Title: "הקישור עדיין לא פעיל", Before: "יתחיל לפעול: ", After: ""},
			Disabled:    {Title: "הקישור אינו זמין", Lead: "הקישור הושבת ולא ניתן לפתוח אותו."},
			HourLimit:   {Title: "הקישור הגיע למכסת הכניסות השעתית", Before: "יחזור לפעול: ", After: ""},
			DayLimit:    {Title: "הקישור הגיע למכסת הכניסות היומית", Before: "יחזור לפעול: ", After: ""},
			Exhausted:   {Title: "הקישור הגיע למכסת הכניסות", Lead: "לא ניתן לפתוח אותו יותר."},
			ServerError: {Title: "משהו השתבש", Lead: "משהו השתבש אצלנו. נסו שוב."},
			TargetDown:  {Title: "הדף אינו זמין כרגע", Lead: "האתר שהקישור מוביל אליו אינו מגיב כרגע. נסו שוב בעוד זמן מה."},
		},
		footerLead: "צרו קישורים מקוצרים משלכם בחינם —",
	},
}

var icons = map[Reason]string{
	NotFound: "🔍", Expired: "⌛", NotYet: "🕒", Disabled: "🚫", HourLimit: "⏳", DayLimit: "⏳", Exhausted: "🔚", ServerError: "⚠️", TargetDown: "🛠️",
}

// brand is the footer link's text.
const brand = "lnk.by"

// The page is self-contained: inline CSS (light + dark), no external assets. The only script formats
// the <time> in the visitor's time zone and the page language (Intl.DateTimeFormat); without it the
// UTC fallback text stays. It reads nothing from the template, so no data ever lands in a script.
var pageTmpl = template.Must(template.New("unavailable").Parse(`<!doctype html>
<html lang="{{.Lang}}" dir="{{.Dir}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>{{.Title}}</title>
<style>
  *{box-sizing:border-box}
  body{margin:0;min-height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center;padding:16px;
    font:16px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif;
    background:#f1f5f9;color:#0f172a}
  main{width:100%;max-width:420px;background:#fff;border-radius:14px;padding:28px 24px;text-align:center;
    box-shadow:0 1px 3px rgba(15,23,42,.08),0 8px 24px rgba(15,23,42,.06)}
  .icon{font-size:36px;line-height:1;margin-bottom:12px}
  h1{font-size:20px;margin:0 0 8px}
  p{margin:0;color:#475569;font-size:15px}
  time{font-weight:600;color:#0f172a;unicode-bidi:isolate}
  footer{margin-top:20px;font-size:13px;color:#64748b}
  footer a{color:#4f46e5;font-weight:600;text-decoration:none}
  footer a:hover{text-decoration:underline}
  @media (prefers-color-scheme:dark){
    body{background:#0b1220;color:#e2e8f0} main{background:#111a2e;box-shadow:none}
    p,footer{color:#94a3b8} time{color:#e2e8f0} footer a{color:#a5b4fc}
  }
</style>
</head>
<body>
<main>
  <div class="icon" aria-hidden="true">{{.Icon}}</div>
  <h1>{{.Title}}</h1>
  {{if .Lead}}<p>{{.Lead}}</p>{{end}}
  {{if .ISO}}<p>{{.Before}}<time datetime="{{.ISO}}">{{.UTC}}</time>{{.After}}</p>{{end}}
</main>
{{if .AppBase}}<footer>{{.FooterLead}} <a href="{{.AppBase}}">{{.Brand}}</a></footer>{{end}}
{{if .ISO}}<script>
(function () {
  var el = document.querySelector("time[datetime]");
  if (!el || !window.Intl) return;
  try {
    var d = new Date(el.getAttribute("datetime"));
    var opts = d.toDateString() === new Date().toDateString()
      ? { hour: "numeric", minute: "2-digit" }
      : { dateStyle: "medium", timeStyle: "short" };
    el.textContent = new Intl.DateTimeFormat(document.documentElement.lang, opts).format(d);
  } catch (e) {}
})();
</script>{{end}}
</body>
</html>
`))

// Render is the visitor page for reason in lang (a visitorlang.Pick result; unknown → en). at is the
// instant the reason names (when a not-yet-active link starts, when an hourly or daily limit resets); it is shown
// only for those reasons. appBase is the footer's link ("" = no footer). Everything is HTML-escaped.
func Render(reason Reason, at time.Time, lang, appBase string) string {
	c, ok := catalog[lang]
	if !ok {
		lang, c = "en", catalog["en"]
	}
	t, ok := c.reasons[reason]
	if !ok {
		reason, t = ServerError, c.reasons[ServerError]
	}
	data := map[string]string{
		"Lang": lang, "Dir": visitorlang.Dir(lang), "Icon": icons[reason],
		"Title": t.Title, "Lead": t.Lead, "Before": t.Before, "After": t.After,
		"FooterLead": c.footerLead, "Brand": brand, "AppBase": appBase,
	}
	if t.Before != "" && !at.IsZero() {
		u := at.UTC()
		data["ISO"] = u.Format(time.RFC3339)
		data["UTC"] = u.Format("2006-01-02 15:04") + " UTC"
	}
	var b bytes.Buffer
	_ = pageTmpl.Execute(&b, data)
	return b.String()
}
