package landingpage

import "strings"

// PreviewContent extracts the title, description and hero-image path used to render a short link's
// preview card from a landing page's own config — so a shared page link previews richly without the
// preview pipeline having to fetch anything. The field names are per-template (the editor's slots);
// an unknown template falls back to the page's name.
func PreviewContent(p *LandingPage) (title, description, image string) {
	get := func(k string) string {
		s, _ := p.Configuration[k].(string)
		return strings.TrimSpace(s)
	}
	switch p.Template {
	case "visit-card":
		return firstOf(get("name"), p.Name), joinDot(get("title"), get("company")), get("photo")
	case "linkhub", "links":
		return firstOf(get("name"), p.Name), get("bio"), get("avatar")
	case "splash":
		return firstOf(get("message"), p.Name), "", get("logo")
	case "event":
		return firstOf(get("title"), p.Name), joinDot(get("date"), get("location"), get("description")), ""
	case "brochure":
		img := ""
		if d := ParseDocument(p.Configuration["document"]); d != nil {
			img = d.FirstPageImage()
		}
		return firstOf(get("title"), p.Name), "", img
	case "landing":
		return firstOf(get("headline"), p.Name), get("subtitle"), ""
	default:
		return p.Name, "", ""
	}
}

// PreviewTheme returns the page's background, text and accent colours (hex "#rrggbb") so its preview
// card can look like the real page instead of a generic dark card. Field names vary by template; a
// missing field returns "" and the card falls back to its default palette.
func PreviewTheme(p *LandingPage) (bg, text, accent string) {
	get := func(k string) string {
		s, _ := p.Configuration[k].(string)
		return strings.TrimSpace(s)
	}
	return get("bg"), firstOf(get("textColor"), get("headerColor")), firstOf(get("accent"), get("buttonBg"))
}

func firstOf(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// joinDot joins non-empty parts with " · " for a compact one-line description.
func joinDot(parts ...string) string {
	var nonEmpty []string
	for _, s := range parts {
		if strings.TrimSpace(s) != "" {
			nonEmpty = append(nonEmpty, s)
		}
	}
	return strings.Join(nonEmpty, " · ")
}
