package landingpage

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
)

// Each page type is a plain HTML template with flat {{.field}} placeholders and no logic —
// the placeholders are the editable fields. A page's config (a flat JSON map of field ->
// value) is substituted into its template to produce the baked static HTML. New page types
// are new files in layouts/; nothing else changes.
//
//go:embed layouts/*.gohtml
var layoutsFS embed.FS

// missingkey=zero so a field a template references but the config omits renders empty,
// rather than "<no value>". html/template still escapes every value per context (HTML text,
// attribute, URL, CSS), so untrusted config can't inject markup, scripts or styles.
// lines splits a textarea value into trimmed, non-empty lines — used by the form template to turn a
// question's options (one per line) into radio/checkbox choices.
var layoutFuncs = template.FuncMap{
	// t translates a built-in text of the layout into the page language being rendered; bound per render
	// (see render), this placeholder only lets the layouts parse.
	"t": func(s string) string { return s },
	// editing is true only in the page editor's preview (see GenerateEditing): layouts then render empty
	// optional fields as clickable placeholders and mark list items for in-place editing. Bound per
	// render, never from the page's config, so a published page can't switch it on.
	"editing": func() bool { return false },
	// gate is the password gate's state (see RenderPasswordGate): non-nil only when the gate renders a
	// Password page for a visitor. Bound per render, never from the page's config.
	"gate": func() *GateState { return nil },
	// retryIn fills a "{n}" (minutes) into a translated text.
	"retryIn": func(s string, n int) string { return strings.ReplaceAll(s, "{n}", strconv.Itoa(n)) },
	// catIDs joins a menu item's category ids ("soups vegan") for its data-cats attribute.
	"catIDs": catIDs,
	// linkSlots lists a link-in-bio page's used link slots (link1..link5), for the editor preview.
	"linkSlots": linkSlots,
	// menuFilters is the menu's category filter (see categories.go); bound per render.
	"menuFilters": func(map[string]any) []FilterGroup { return nil },
	// brochure prepares a page's document (an uploaded PDF, document.go) for the brochure layout.
	"brochure": brochureView,
	// nativeName is a language's own name ("Русский"), for the language chooser's buttons.
	"nativeName": NativeName,
	// Takes any value: a question without choices yet has no "options" key at all.
	"lines": func(v any) []string {
		s, _ := v.(string)
		var out []string
		for _, ln := range strings.Split(s, "\n") {
			if t := strings.TrimSpace(ln); t != "" {
				out = append(out, t)
			}
		}
		return out
	},
	// digits keeps only 0-9 — for a WhatsApp wa.me / Viber link, which want the number without +,
	// spaces or dashes.
	"digits": digitsOnly,
	// e164 is the normalized "+<digits>" form, for a legacy single tel: link.
	"e164": func(s string) string { return "+" + digitsOnly(s) },
	// phoneURL is the exact deep link for a phone action. template.URL keeps html/template from
	// re-escaping the + (which breaks signal.me's #p/+… fragment) or filtering the viber:/facetime:
	// schemes; safe because the number is reduced to digits and the scheme is a fixed literal.
	"phoneURL": func(action, value string) template.URL {
		d := digitsOnly(value)
		switch action {
		case "call":
			return template.URL("tel:+" + d)
		case "sms":
			return template.URL("sms:+" + d)
		case "whatsapp":
			return template.URL("https://wa.me/" + d)
		case "signal":
			return template.URL("https://signal.me/#p/+" + d)
		case "viber":
			return template.URL("viber://chat?number=" + d)
		case "facetime":
			return template.URL("facetime:+" + d)
		}
		return template.URL("#")
	},
	"phoneLabel": func(a string) string {
		return map[string]string{"call": "Call", "sms": "Text message", "whatsapp": "WhatsApp", "signal": "Signal", "viber": "Viber", "facetime": "FaceTime"}[a]
	},
	// phoneColor is the colour of an action's round button: the messengers' real brand colours (so the
	// glyph reads as that app), the card accent for the native call/sms/FaceTime actions. template.CSS so
	// html/template's style-attribute sanitizer passes the var(); every value is a fixed literal.
	"phoneColor": func(a string) template.CSS {
		switch a {
		case "whatsapp":
			return "#25D366"
		case "signal":
			return "#3A76F0"
		case "viber":
			return "#7360F2"
		}
		return "var(--accent, #6e8bff)"
	},
	// phoneSVG is the action's glyph as a white 24×24 mark sitting on the phoneColor disc — the real app
	// logo for the messengers (WhatsApp/Signal/Viber from Simple Icons, CC0) so it's recognisable without
	// a tooltip, and a neutral Material glyph for call/sms/FaceTime. template.HTML is safe: fixed literals.
	"phoneSVG": func(a string) template.HTML {
		d := phoneGlyphs[a]
		if d == "" {
			return ""
		}
		return template.HTML(`<svg viewBox="0 0 24 24" width="22" height="22" fill="#fff" aria-hidden="true"><path d="` + d + `"/></svg>`)
	},
}

// phoneGlyphs maps a phone action to its SVG path (24×24 viewBox). Brand marks are Simple Icons (CC0);
// call/sms/facetime are Material-style glyphs.
var phoneGlyphs = map[string]string{
	"call":     "M6.62 10.79c1.44 2.83 3.76 5.14 6.59 6.59l2.2-2.2c.27-.27.67-.36 1.02-.24 1.12.37 2.33.57 3.57.57.55 0 1 .45 1 1V20c0 .55-.45 1-1 1-9.39 0-17-7.61-17-17 0-.55.45-1 1-1h3.5c.55 0 1 .45 1 1 0 1.25.2 2.45.57 3.57.11.35.03.74-.25 1.02l-2.2 2.2z",
	"sms":      "M20 2H4c-1.1 0-1.99.9-1.99 2L2 22l4-4h14c1.1 0 2-.9 2-2V4c0-1.1-.9-2-2-2z",
	"facetime": "M17 10.5V7c0-.55-.45-1-1-1H4c-.55 0-1 .45-1 1v10c0 .55.45 1 1 1h12c.55 0 1-.45 1-1v-3.5l4 4v-11l-4 4z",
	"whatsapp": "M17.472 14.382c-.297-.149-1.758-.867-2.03-.967-.273-.099-.471-.148-.67.15-.197.297-.767.966-.94 1.164-.173.199-.347.223-.644.075-.297-.15-1.255-.463-2.39-1.475-.883-.788-1.48-1.761-1.653-2.059-.173-.297-.018-.458.13-.606.134-.133.298-.347.446-.52.149-.174.198-.298.298-.497.099-.198.05-.371-.025-.52-.075-.149-.669-1.612-.916-2.207-.242-.579-.487-.5-.669-.51-.173-.008-.371-.01-.57-.01-.198 0-.52.074-.792.372-.272.297-1.04 1.016-1.04 2.479 0 1.462 1.065 2.875 1.213 3.074.149.198 2.096 3.2 5.077 4.487.709.306 1.262.489 1.694.625.712.227 1.36.195 1.871.118.571-.085 1.758-.719 2.006-1.413.248-.694.248-1.289.173-1.413-.074-.124-.272-.198-.57-.347m-5.421 7.403h-.004a9.87 9.87 0 01-5.031-1.378l-.361-.214-3.741.982.998-3.648-.235-.374a9.86 9.86 0 01-1.51-5.26c.001-5.45 4.436-9.884 9.888-9.884 2.64 0 5.122 1.03 6.988 2.898a9.825 9.825 0 012.893 6.994c-.003 5.45-4.437 9.884-9.885 9.884m8.413-18.297A11.815 11.815 0 0012.05 0C5.495 0 .16 5.335.157 11.892c0 2.096.547 4.142 1.588 5.945L.057 24l6.305-1.654a11.882 11.882 0 005.683 1.448h.005c6.554 0 11.89-5.335 11.893-11.893a11.821 11.821 0 00-3.48-8.413Z",
	"signal":   "M12 0q-.934 0-1.83.139l.17 1.111a11 11 0 0 1 3.32 0l.172-1.111A12 12 0 0 0 12 0M9.152.34A12 12 0 0 0 5.77 1.742l.584.961a10.8 10.8 0 0 1 3.066-1.27zm5.696 0-.268 1.094a10.8 10.8 0 0 1 3.066 1.27l.584-.962A12 12 0 0 0 14.848.34M12 2.25a9.75 9.75 0 0 0-8.539 14.459c.074.134.1.292.064.441l-1.013 4.338 4.338-1.013a.62.62 0 0 1 .441.064A9.7 9.7 0 0 0 12 21.75c5.385 0 9.75-4.365 9.75-9.75S17.385 2.25 12 2.25m-7.092.068a12 12 0 0 0-2.59 2.59l.909.664a11 11 0 0 1 2.345-2.345zm14.184 0-.664.909a11 11 0 0 1 2.345 2.345l.909-.664a12 12 0 0 0-2.59-2.59M1.742 5.77A12 12 0 0 0 .34 9.152l1.094.268a10.8 10.8 0 0 1 1.269-3.066zm20.516 0-.961.584a10.8 10.8 0 0 1 1.27 3.066l1.093-.268a12 12 0 0 0-1.402-3.383M.138 10.168A12 12 0 0 0 0 12q0 .934.139 1.83l1.111-.17A11 11 0 0 1 1.125 12q0-.848.125-1.66zm23.723.002-1.111.17q.125.812.125 1.66c0 .848-.042 1.12-.125 1.66l1.111.172a12.1 12.1 0 0 0 0-3.662M1.434 14.58l-1.094.268a12 12 0 0 0 .96 2.591l-.265 1.14 1.096.255.36-1.539-.188-.365a10.8 10.8 0 0 1-.87-2.35m21.133 0a10.8 10.8 0 0 1-1.27 3.067l.962.584a12 12 0 0 0 1.402-3.383zm-1.793 3.848a11 11 0 0 1-2.345 2.345l.664.909a12 12 0 0 0 2.59-2.59zm-19.959 1.1L.357 21.48a1.8 1.8 0 0 0 2.162 2.161l1.954-.455-.256-1.095-1.953.455a.675.675 0 0 1-.81-.81l.454-1.954zm16.832 1.769a10.8 10.8 0 0 1-3.066 1.27l.268 1.093a12 12 0 0 0 3.382-1.402zm-10.94.213-1.54.36.256 1.095 1.139-.266c.814.415 1.683.74 2.591.961l.268-1.094a10.8 10.8 0 0 1-2.35-.869zm3.634 1.24-.172 1.111a12.1 12.1 0 0 0 3.662 0l-.17-1.111q-.812.125-1.66.125a11 11 0 0 1-1.66-.125",
	"viber":    "M11.4 0C9.473.028 5.333.344 3.02 2.467 1.302 4.187.696 6.7.633 9.817.57 12.933.488 18.776 6.12 20.36h.003l-.004 2.416s-.037.977.61 1.177c.777.242 1.234-.5 1.98-1.302.407-.44.972-1.084 1.397-1.58 3.85.326 6.812-.416 7.15-.525.776-.252 5.176-.816 5.892-6.657.74-6.02-.36-9.83-2.34-11.546-.596-.55-3.006-2.3-8.375-2.323 0 0-.395-.025-1.037-.017zm.058 1.693c.545-.004.88.017.88.017 4.542.02 6.717 1.388 7.222 1.846 1.675 1.435 2.53 4.868 1.906 9.897v.002c-.604 4.878-4.174 5.184-4.832 5.395-.28.09-2.882.737-6.153.524 0 0-2.436 2.94-3.197 3.704-.12.12-.26.167-.352.144-.13-.033-.166-.188-.165-.414l.02-4.018c-4.762-1.32-4.485-6.292-4.43-8.895.054-2.604.543-4.738 1.996-6.173 1.96-1.773 5.474-2.018 7.11-2.03zm.38 2.602c-.167 0-.303.135-.304.302 0 .167.133.303.3.305 1.624.01 2.946.537 4.028 1.592 1.073 1.046 1.62 2.468 1.633 4.334.002.167.14.3.307.3.166-.002.3-.138.3-.304-.014-1.984-.618-3.596-1.816-4.764-1.19-1.16-2.692-1.753-4.447-1.765zm-3.96.695c-.19-.032-.4.005-.616.117l-.01.002c-.43.247-.816.562-1.146.932-.002.004-.006.004-.008.008-.267.323-.42.638-.46.948-.008.046-.01.093-.007.14 0 .136.022.27.065.4l.013.01c.135.48.473 1.276 1.205 2.604.42.768.903 1.5 1.446 2.186.27.344.56.673.87.984l.132.132c.31.308.64.6.984.87.686.543 1.418 1.027 2.186 1.447 1.328.733 2.126 1.07 2.604 1.206l.01.014c.13.042.265.064.402.063.046.002.092 0 .138-.008.31-.036.627-.19.948-.46.004 0 .003-.002.008-.005.37-.33.683-.72.93-1.148l.003-.01c.225-.432.15-.842-.18-1.12-.004 0-.698-.58-1.037-.83-.36-.255-.73-.492-1.113-.71-.51-.285-1.032-.106-1.248.174l-.447.564c-.23.283-.657.246-.657.246-3.12-.796-3.955-3.955-3.955-3.955s-.037-.426.248-.656l.563-.448c.277-.215.456-.737.17-1.248-.217-.383-.454-.756-.71-1.115-.25-.34-.826-1.033-.83-1.035-.137-.165-.31-.265-.502-.297zm4.49.88c-.158.002-.29.124-.3.282-.01.167.115.312.282.324 1.16.085 2.017.466 2.645 1.15.63.688.93 1.524.906 2.57-.002.168.13.306.3.31.166.003.305-.13.31-.297.025-1.175-.334-2.193-1.067-2.994-.74-.81-1.777-1.253-3.05-1.346h-.024zm.463 1.63c-.16.002-.29.127-.3.287-.008.167.12.31.288.32.523.028.875.175 1.113.422.24.245.388.62.416 1.164.01.167.15.295.318.287.167-.008.295-.15.287-.317-.03-.644-.215-1.178-.58-1.557-.367-.378-.893-.574-1.52-.607h-.018z",
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var layouts = template.Must(
	template.New("layouts").Option("missingkey=zero").Funcs(layoutFuncs).ParseFS(layoutsFS, "layouts/*.gohtml"),
)

// Generate renders a page's default language into a self-contained static HTML string.
func Generate(p *LandingPage) (string, error) {
	return GenerateLang(p, "")
}

// GenerateLang renders one language of a page (its default when lang is "" or not one of the page's
// languages), using the template for the page's type (p.Template). The page's values for that language
// replace the default ones (see Localize); a page with several languages gets a language bar.
func GenerateLang(p *LandingPage, lang string) (string, error) {
	return render(p, lang, false, nil)
}

// GenerateEditing renders a language of a page for the editor's preview: like GenerateLang, but empty
// optional fields render as clickable placeholders and list items carry data-list / data-index /
// data-item-field marks the editor uses to edit them in place. Never published.
func GenerateEditing(p *LandingPage, lang string) (string, error) {
	return render(p, lang, true, nil)
}

func render(p *LandingPage, lang string, editing bool, gate *GateState) (string, error) {
	langs := Languages(p.Configuration)
	if !slices.Contains(langs, lang) {
		lang = langs[0]
	}
	if layouts.Lookup(p.Template+".gohtml") == nil {
		return "", fmt.Errorf("%w: unknown page template %q", service.ErrValidation, p.Template)
	}
	// Each render works on a clone with t bound to this language; the parsed set itself is never
	// executed (html/template can't clone a set after executing it).
	set, err := layouts.Clone()
	if err != nil {
		return "", fmt.Errorf("cloning page templates: %w", err)
	}
	set.Funcs(template.FuncMap{
		"t":           func(s string) string { return translate(lang, s) },
		"editing":     func() bool { return editing },
		"gate":        func() *GateState { return gate },
		"menuFilters": func(data map[string]any) []FilterGroup { return menuFilters(data, editing) },
	})

	// Hand the template the config plus pageId, so a page can resolve its router-backed buttons
	// live by id (GET /landingpages/:id/buttons) without baking the branch list into the HTML.
	data := Localize(p.Configuration, lang)
	data["pageId"] = p.ID.String()
	data["lang"] = lang
	data["dir"] = Dir(lang)
	if len(langs) > 1 {
		type choice struct {
			Code, Name, Href string
			Current          bool
		}
		bar := make([]choice, len(langs))
		for i, l := range langs {
			bar[i] = choice{Code: l, Name: NativeName(l), Href: variantFile(p.ID, l, i == 0), Current: l == lang}
		}
		data["langBar"] = bar
		data["langData"] = map[string]any{"id": p.ID.String(), "langs": langs, "files": variantFiles(p.ID, langs), "current": lang}
	}

	var b bytes.Buffer
	if err := set.ExecuteTemplate(&b, p.Template+".gohtml", data); err != nil {
		return "", fmt.Errorf("rendering page %v with template %q: %w", p.ID, p.Template, err)
	}
	if editing {
		return b.String(), nil
	}
	// Every published page tracks its exits (docs/FLOWS.md): one script, added before </body>.
	data["shortBases"] = shortBases()
	var flow bytes.Buffer
	if err := set.ExecuteTemplate(&flow, "flow", data); err != nil {
		return "", fmt.Errorf("rendering the exit tracking of page %v: %w", p.ID, err)
	}
	return insertBeforeBodyEnd(b.String(), flow.String()), nil
}

// shortBases are the address prefixes of our short links besides the same-origin /go/ (which the page
// script always knows): SHORT_URL_BASE when the redirect has its own domain. A page links a short link
// by its public address, so this is how its script recognises one.
func shortBases() []string {
	out := []string{}
	if b := strings.TrimRight(strings.TrimSpace(os.Getenv("SHORT_URL_BASE")), "/"); b != "" {
		out = append(out, b)
	}
	return out
}

// insertBeforeBodyEnd puts snippet just before the last </body> (or at the end when there is none).
func insertBeforeBodyEnd(html, snippet string) string {
	i := strings.LastIndex(html, "</body>")
	if i < 0 {
		return html + snippet
	}
	return html[:i] + snippet + "\n" + html[i:]
}

// variantFile is the file name of one language of a page: the default language keeps "<id>.html",
// others are "<id>.<lang>.html", side by side, so the language bar links relatively.
func variantFile(id uuid.UUID, lang string, isDefault bool) string {
	if isDefault {
		return id.String() + ".html"
	}
	return id.String() + "." + lang + ".html"
}

func variantFiles(id uuid.UUID, langs []string) map[string]string {
	m := make(map[string]string, len(langs))
	for i, l := range langs {
		m[l] = variantFile(id, l, i == 0)
	}
	return m
}

// BakedPath is the object-store key / static path of a page's baked HTML.
func BakedPath(id uuid.UUID) string {
	return pagesDir + id.String() + ".html"
}

// BakedURL is the public, root-relative URL of a page's baked HTML.
func BakedURL(id uuid.UUID) string {
	return "/" + BakedPath(id)
}

// Publish bakes every language of the page to static HTML and writes it to the store (filesystem or
// S3), in public or private storage as its links need (placement.go), removes the files of languages
// the page no longer has and any copy left in the other storage, records the placement, then sets
// the page's public URL (its default language). A public page is served statically thereafter — no
// server in the view path.
func Publish(ctx context.Context, p *LandingPage) error {
	private, err := mustBePrivate(ctx, p.ID)
	if err != nil {
		return err
	}
	dir := dirOf(private)
	langs := Languages(p.Configuration)
	written := make(map[string]bool, len(langs))
	for i, lang := range langs {
		html, err := GenerateLang(p, lang)
		if err != nil {
			return err
		}
		key := dir + variantFile(p.ID, lang, i == 0)
		if err := store.PutBytes(ctx, key, []byte(html), "text/html; charset=utf-8"); err != nil {
			return fmt.Errorf("publishing page %v (%s): %w", p.ID, lang, err)
		}
		written[key] = true
	}
	var stale []string
	for _, d := range []string{pagesDir, privateDir} {
		keys, err := filesIn(ctx, d, p.ID)
		if err != nil {
			return err
		}
		stale = append(stale, keys...)
	}
	for _, key := range stale {
		if !written[key] {
			if err := store.Delete(ctx, key); err != nil {
				return fmt.Errorf("removing a stale file of page %v: %w", p.ID, err)
			}
		}
	}
	if err := setPrivate(ctx, p.ID, private); err != nil {
		return err
	}
	p.Private = private
	p.URL = BakedURL(p.ID)
	return nil
}

// DeleteBaked removes a page's baked HTML, every language, from the store (public and private).
func DeleteBaked(ctx context.Context, id uuid.UUID) error {
	keys := []string{BakedPath(id), privateDir + id.String() + ".html"}
	for _, d := range []string{pagesDir, privateDir} {
		k, err := filesIn(ctx, d, id)
		if err != nil {
			return err
		}
		keys = append(keys, k...)
	}
	for _, key := range keys {
		if err := store.Delete(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

const pagesDir = "landingpages/pages/"
