package landingpage

// Field describes one editable property a page template exposes. Type drives which control the
// editor renders (and, for "image", wires in the upload endpoint). A "channels" field holds a list
// of contact channels; a "list" field holds a repeating group whose shape is given by Item.
type Field struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`              // text | textarea | color | url | tel | email | image | document | number | select | language | channels | list | categoryGroups | categories
	Item    []Field  `json:"item,omitempty"`    // for Type=="list": the fields of one repeated item
	Options []string `json:"options,omitempty"` // for Type=="select": the choices
}

// TemplateInfo is the editor-facing description of a page type: its layout name, the fields it lets
// a user edit, and sensible Defaults seeded into a new page's config. Defaults is map[string]any so a
// default can be a list (e.g. starter contact channels), not only a string.
type TemplateInfo struct {
	Name     string         `json:"name"`
	Label    string         `json:"label"`
	Fields   []Field        `json:"fields"`
	Defaults map[string]any `json:"defaults,omitempty"`
}

// Templates is the registry the editor reads. Each entry must stay in sync with the matching
// layouts/<name>.gohtml — the field keys are the {{.key}} placeholders in that template.
var Templates = []TemplateInfo{
	{
		Name:  "landing",
		Label: "Landing page",
		Fields: []Field{
			{Key: "headline", Label: "Headline", Type: "text"},
			{Key: "subtitle", Label: "Sub-text", Type: "textarea"},
			{Key: "buttonLabel", Label: "Button label", Type: "text"},
			{Key: "buttonHref", Label: "Button link (blank = inherit the short link's target)", Type: "url"},
			{Key: "autoRedirectSeconds", Label: "Auto-redirect after (seconds, 0 = let visitor click)", Type: "number"},
			{Key: "footer", Label: "Footer", Type: "text"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "headerColor", Label: "Text color", Type: "color"},
			{Key: "buttonBg", Label: "Button color", Type: "color"},
			{Key: "buttonColor", Label: "Button text color", Type: "color"},
		},
		Defaults: map[string]any{
			"headline": "Welcome", "subtitle": "A short sentence about what this page is for.",
			"buttonLabel": "Get started", "autoRedirectSeconds": "0",
			"bg": "#ffffff", "headerColor": "#15171c", "buttonBg": "#1b35e0", "buttonColor": "#ffffff",
		},
	},
	{
		Name:  "visit-card",
		Label: "Visit card",
		Fields: []Field{
			{Key: "name", Label: "Name", Type: "text"},
			{Key: "title", Label: "Job title", Type: "text"},
			{Key: "company", Label: "Company", Type: "text"},
			{Key: "subtitle", Label: "Tagline", Type: "textarea"},
			{Key: "photo", Label: "Photo", Type: "image"},
			{Key: "channels", Label: "Contact channels", Type: "channels"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "accent", Label: "Accent", Type: "color"},
		},
		Defaults: map[string]any{
			"name": "Your name", "title": "Job title", "company": "Company",
			"subtitle": "A short tagline about what you do.",
			// Starter channels. One phone number drives several actions (Call / SMS / WhatsApp / …);
			// edit the number + tick which actions to show in the Channels editor.
			"channels": []any{
				map[string]any{"type": "phone", "value": "+1 555 123 4567", "enabled": true, "actions": []any{"call", "sms", "whatsapp"}},
				map[string]any{"type": "email", "value": "you@example.com", "enabled": true},
			},
			"bg": "#0e1326", "textColor": "#f6f8ff", "accent": "#6e8bff",
		},
	},
	{
		Name:  "links",
		Label: "Link in bio",
		Fields: []Field{
			{Key: "avatar", Label: "Avatar", Type: "image"},
			{Key: "name", Label: "Name", Type: "text"},
			{Key: "bio", Label: "Bio", Type: "textarea"},
			{Key: "link1Label", Label: "Link 1 text", Type: "text"},
			{Key: "link1Url", Label: "Link 1 URL", Type: "url"},
			{Key: "link2Label", Label: "Link 2 text", Type: "text"},
			{Key: "link2Url", Label: "Link 2 URL", Type: "url"},
			{Key: "link3Label", Label: "Link 3 text", Type: "text"},
			{Key: "link3Url", Label: "Link 3 URL", Type: "url"},
			{Key: "link4Label", Label: "Link 4 text", Type: "text"},
			{Key: "link4Url", Label: "Link 4 URL", Type: "url"},
			{Key: "link5Label", Label: "Link 5 text", Type: "text"},
			{Key: "link5Url", Label: "Link 5 URL", Type: "url"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "buttonBg", Label: "Button color", Type: "color"},
			{Key: "buttonColor", Label: "Button text color", Type: "color"},
		},
		Defaults: map[string]any{
			// Starter links so the template is usable out of the box. To change where a button goes,
			// edit its "Link N URL" field (the inline text is only its label). A link renders once
			// it has a URL (see links.gohtml), so clearing a URL removes that button.
			"name": "Your name", "bio": "Everything in one place.",
			"link1Label": "Website", "link1Url": "https://example.com",
			"link2Label": "Instagram", "link2Url": "https://instagram.com/",
			"link3Label": "Contact", "link3Url": "mailto:you@example.com",
			"bg": "#0f1220", "textColor": "#f5f6ff", "buttonBg": "#6e8bff", "buttonColor": "#0f1220",
		},
	},
	{
		Name:  "event",
		Label: "Event",
		Fields: []Field{
			{Key: "title", Label: "Event title", Type: "text"},
			{Key: "date", Label: "Date & time", Type: "text"},
			{Key: "location", Label: "Location", Type: "text"},
			{Key: "description", Label: "Description", Type: "textarea"},
			{Key: "buttonLabel", Label: "Button label", Type: "text"},
			{Key: "buttonHref", Label: "Button link (blank = inherit the short link's target)", Type: "url"},
			{Key: "autoRedirectSeconds", Label: "Auto-redirect after (seconds, 0 = let visitor click)", Type: "number"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "accent", Label: "Accent", Type: "color"},
		},
		Defaults: map[string]any{
			"title": "Event name", "date": "Fri, 1 Aug · 7:00 PM", "location": "Venue, City",
			"description": "A sentence or two about the event.",
			"buttonLabel": "RSVP", "buttonHref": "https://example.com", "autoRedirectSeconds": "0",
			"bg": "#fff7f2", "textColor": "#1c1205", "accent": "#ff6a3d",
		},
	},
	{
		Name:  "linkhub",
		Label: "Link hub (router)",
		Fields: []Field{
			{Key: "name", Label: "Name", Type: "text"},
			{Key: "bio", Label: "Bio", Type: "textarea"},
			{Key: "avatar", Label: "Avatar", Type: "image"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "buttonBg", Label: "Button color", Type: "color"},
			{Key: "buttonColor", Label: "Button text color", Type: "color"},
		},
		Defaults: map[string]any{
			"name": "Your name", "bio": "A short line about you.",
			"bg": "#0e0f13", "textColor": "#e9ebef", "buttonBg": "#5c78ff", "buttonColor": "#ffffff",
		},
	},
	{
		// A brochure: an uploaded PDF (one per language) shown as images of its pages (docs/BROCHURE.md).
		Name:  "brochure",
		Label: "Brochure (PDF)",
		Fields: []Field{
			{Key: "title", Label: "Title", Type: "text"},
			{Key: "document", Label: "PDF", Type: "document"},
			// pdfDownload: "on" keeps the uploaded PDF so visitors can download it; "off" (the default) stores only
			// the page images, which takes much less storage (docs/BROCHURE.md, "PDF size").
			{Key: "pdfDownload", Label: "Let visitors download the PDF (uses more storage)", Type: "checkbox"},
			{Key: "downloadLabel", Label: "Download button (blank = no download)", Type: "text"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "accent", Label: "Accent", Type: "color"},
		},
		Defaults: map[string]any{
			"title": "Our brochure", "pdfDownload": "off", "downloadLabel": "Download PDF",
			"bg": "#f3f1ec", "textColor": "#1d1d1f", "accent": "#1b35e0",
		},
	},
	{
		Name:  "splash",
		Label: "Splash / redirect",
		Fields: []Field{
			{Key: "message", Label: "Message", Type: "text"},
			{Key: "logo", Label: "Logo", Type: "image"},
			{Key: "buttonLabel", Label: "Fallback link text", Type: "text"},
			{Key: "buttonHref", Label: "Destination (blank = inherit the short link's target)", Type: "url"},
			{Key: "autoRedirectSeconds", Label: "Auto-redirect after (seconds)", Type: "number"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "accent", Label: "Accent", Type: "color"},
		},
		Defaults: map[string]any{
			"message": "Taking you there…", "buttonLabel": "Continue", "autoRedirectSeconds": "3",
			"bg": "#0e0f13", "textColor": "#e9ebef", "accent": "#5c78ff",
		},
	},
	{
		Name:  "menu",
		Label: "Menu / list",
		Fields: []Field{
			{Key: "name", Label: "Title", Type: "text"},
			{Key: "subtitle", Label: "Sub-text", Type: "textarea"},
			{Key: "items", Label: "Items", Type: "list", Item: []Field{
				{Key: "image", Label: "Picture", Type: "image"},
				{Key: "title", Label: "Name", Type: "text"},
				{Key: "text", Label: "Description", Type: "textarea"},
				{Key: "price", Label: "Price / note", Type: "text"},
				{Key: "href", Label: "Link (optional)", Type: "url"},
				// the ids of the item's categories (see categories.go)
				{Key: "categories", Label: "Categories", Type: "categories"},
			}},
			// the category groups dishes can be filtered by: [{id, name, categories: [{id, name}]}]
			{Key: "categoryGroups", Label: "Categories", Type: "categoryGroups"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "accent", Label: "Accent", Type: "color"},
		},
		Defaults: map[string]any{
			"name": "Our menu",
			"items": []any{
				map[string]any{"title": "Dish one", "text": "A short, tasty description.", "price": "$12", "categories": []any{"appetizers", "vegetarian"}},
				map[string]any{"title": "Dish two", "text": "A short, tasty description.", "price": "$14", "categories": []any{"mains", "meat"}},
			},
			"categoryGroups": []any{
				categoryGroup("course", "Course", "appetizers", "Appetizers", "soups", "Soups", "salads", "Salads", "mains", "Main dishes",
					"desserts", "Desserts", "cold-drinks", "Cold drinks", "hot-drinks", "Hot drinks", "alcohol", "Alcohol"),
				categoryGroup("diet", "Diet", "meat", "Meat", "fish", "Fish", "vegetarian", "Vegetarian", "vegan", "Vegan", "spicy", "Spicy"),
			},
			"bg": "#fffdf8", "textColor": "#201a12", "accent": "#c2410c",
		},
	},
	{
		Name:  "form",
		Label: "Form / survey",
		Fields: []Field{
			{Key: "name", Label: "Title", Type: "text"},
			{Key: "subtitle", Label: "Intro text", Type: "textarea"},
			{Key: "questions", Label: "Questions", Type: "list", Item: []Field{
				{Key: "label", Label: "Question", Type: "text"},
				{Key: "type", Label: "Answer type", Type: "select", Options: []string{"text", "textarea", "radio", "checkbox"}},
				{Key: "options", Label: "Choices (one per line, for radio/checkbox)", Type: "textarea"},
			}},
			{Key: "submitLabel", Label: "Submit button", Type: "text"},
			// Where answers go, besides being stored (Submissions). Blank = only stored. The URL is called server-side, so headers
			// (e.g. an API key) stay off the page and there's no CORS to deal with.
			{Key: "action", Label: "Send answers to (URL — blank = only stored)", Type: "url"},
			{Key: "method", Label: "HTTP method", Type: "select", Options: []string{"POST", "GET"}},
			{Key: "headers", Label: "Request headers (one per line, Key: Value — e.g. Authorization: Bearer …)", Type: "textarea"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "accent", Label: "Accent", Type: "color"},
			{Key: "buttonBg", Label: "Button color", Type: "color"},
			{Key: "buttonColor", Label: "Button text color", Type: "color"},
		},
		Defaults: map[string]any{
			"name": "Quick survey", "subtitle": "We'd love your feedback.", "submitLabel": "Submit", "method": "POST",
			"questions": []any{
				map[string]any{"label": "Your name", "type": "text"},
				map[string]any{"label": "How did you hear about us?", "type": "radio", "options": "Search\nA friend\nSocial media"},
				map[string]any{"label": "What are you interested in?", "type": "checkbox", "options": "Updates\nEvents\nOffers"},
				map[string]any{"label": "Anything else?", "type": "textarea"},
			},
			"bg": "#ffffff", "textColor": "#15171c", "accent": "#1b35e0", "buttonBg": "#1b35e0", "buttonColor": "#ffffff",
		},
	},
	{
		// A first screen where visitors pick their language; each language opens its own page or link.
		// For one page in several languages a polyglot page (config "languages") is the better fit.
		Name:  "languages",
		Label: "Language chooser",
		Fields: []Field{
			{Key: "logo", Label: "Logo", Type: "image"},
			{Key: "name", Label: "Title", Type: "text"},
			{Key: "subtitle", Label: "Sub-text", Type: "textarea"},
			{Key: "items", Label: "Languages", Type: "list", Item: []Field{
				{Key: "lang", Label: "Language", Type: "language"},
				{Key: "href", Label: "Opens (your short link or any URL)", Type: "url"},
			}},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "buttonBg", Label: "Button color", Type: "color"},
			{Key: "buttonColor", Label: "Button text color", Type: "color"},
		},
		Defaults: map[string]any{
			"name": "Welcome",
			"items": []any{
				map[string]any{"lang": "en", "href": "https://example.com/en"},
				map[string]any{"lang": "es", "href": "https://example.com/es"},
				map[string]any{"lang": "fr", "href": "https://example.com/fr"},
			},
			"bg": "#f7f5f0", "textColor": "#1d1b16", "buttonBg": "#1d1b16", "buttonColor": "#ffffff",
		},
	},
	{
		// A custom password page for password-protected links (docs/LINK_PASSWORD.md): rendered by the
		// password gate per visit, not served as a static page. The password field, the submit button and
		// the error message are fixed parts of the layout; everything else is the owner's.
		Name:  PasswordTemplate,
		Label: "Password page",
		Fields: []Field{
			{Key: "logo", Label: "Logo", Type: "image"},
			{Key: "headline", Label: "Headline", Type: "text"},
			{Key: "subtitle", Label: "Sub-text", Type: "textarea"},
			{Key: "buttonLabel", Label: "Button label", Type: "text"},
			{Key: "footer", Label: "Footer", Type: "text"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "cardBg", Label: "Card color", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "buttonBg", Label: "Button color", Type: "color"},
			{Key: "buttonColor", Label: "Button text color", Type: "color"},
		},
		Defaults: map[string]any{
			"headline": "Password required", "subtitle": "This link is password-protected. Enter the password to continue.",
			"buttonLabel": "Continue",
			"bg":          "#f1f5f9", "cardBg": "#ffffff", "textColor": "#0f172a", "buttonBg": "#4f46e5", "buttonColor": "#ffffff",
		},
	},
}

// categoryGroup builds a default menu category group from its id, name and (id, name) pairs.
func categoryGroup(id, name string, cats ...string) map[string]any {
	list := make([]any, 0, len(cats)/2)
	for i := 0; i+1 < len(cats); i += 2 {
		list = append(list, map[string]any{"id": cats[i], "name": cats[i+1]})
	}
	return map[string]any{"id": id, "name": name, "categories": list}
}

// TemplateByName returns the registry entry for a template name.
func TemplateByName(name string) (TemplateInfo, bool) {
	for _, t := range Templates {
		if t.Name == name {
			return t, true
		}
	}
	return TemplateInfo{}, false
}
