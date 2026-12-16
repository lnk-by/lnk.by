package landingpage

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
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
	"lines": func(s string) []string {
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
	"phoneIcon": func(a string) string {
		// Emoji-presentation glyphs only (☎/✉ render as thin text or not at all on some systems). SMS
		// is the chat bubble; WhatsApp/Signal/Viber use their brand-colour dots.
		return map[string]string{"call": "📞", "sms": "💬", "whatsapp": "🟢", "signal": "🔵", "viber": "🟣", "facetime": "🎥"}[a]
	},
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

// Generate renders a page's config into a self-contained static HTML string, using the
// template for the page's type (p.Template).
func Generate(p *LandingPage) (string, error) {
	tmpl := layouts.Lookup(p.Template + ".gohtml")
	if tmpl == nil {
		return "", fmt.Errorf("%w: unknown page template %q", service.ErrValidation, p.Template)
	}
	// Hand the template the config plus pageId, so a page can resolve its router-backed buttons
	// live by id (GET /landingpages/:id/buttons) without baking the branch list into the HTML.
	data := make(map[string]any, len(p.Configuration)+1)
	for k, v := range p.Configuration {
		data[k] = v
	}
	data["pageId"] = p.ID.String()

	var b bytes.Buffer
	if err := tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("rendering page %v with template %q: %w", p.ID, p.Template, err)
	}
	return b.String(), nil
}

// BakedPath is the object-store key / static path of a page's baked HTML.
func BakedPath(id uuid.UUID) string {
	return fmt.Sprintf("landingpages/pages/%s.html", id)
}

// BakedURL is the public, root-relative URL of a page's baked HTML.
func BakedURL(id uuid.UUID) string {
	return "/" + BakedPath(id)
}

// Publish bakes the page to static HTML and writes it to the store (filesystem or S3), then
// sets the page's public URL. Served statically thereafter — no server in the view path.
func Publish(ctx context.Context, p *LandingPage) error {
	html, err := Generate(p)
	if err != nil {
		return err
	}
	if err := store.PutBytes(ctx, BakedPath(p.ID), []byte(html), "text/html; charset=utf-8"); err != nil {
		return fmt.Errorf("publishing page %v: %w", p.ID, err)
	}
	p.URL = BakedURL(p.ID)
	return nil
}

// DeleteBaked removes a page's baked HTML from the store.
func DeleteBaked(ctx context.Context, id uuid.UUID) error {
	return store.Delete(ctx, BakedPath(id))
}
