package landingpage

// Field describes one editable property a page template exposes. Type drives which control
// the editor renders (and, for "image", wires in the upload endpoint).
type Field struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"` // text | textarea | color | url | tel | email | image
}

// TemplateInfo is the editor-facing description of a page type: its layout name and the
// fields it lets a user edit. It is the schema the editor builds its form from.
type TemplateInfo struct {
	Name   string  `json:"name"`
	Label  string  `json:"label"`
	Fields []Field `json:"fields"`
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
			{Key: "buttonHref", Label: "Button link", Type: "url"},
			{Key: "footer", Label: "Footer", Type: "text"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "headerColor", Label: "Text color", Type: "color"},
			{Key: "buttonBg", Label: "Button color", Type: "color"},
			{Key: "buttonColor", Label: "Button text color", Type: "color"},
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
			{Key: "phone", Label: "Phone", Type: "tel"},
			{Key: "email", Label: "Email", Type: "email"},
			{Key: "photo", Label: "Photo", Type: "image"},
			{Key: "bg", Label: "Background", Type: "color"},
			{Key: "textColor", Label: "Text color", Type: "color"},
			{Key: "accent", Label: "Accent", Type: "color"},
		},
	},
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
