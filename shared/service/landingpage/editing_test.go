package landingpage

import (
	"strings"
	"testing"

	"github.com/gofrs/uuid"
)

// editingMarks are the attributes and classes only the editor's preview (GenerateEditing) may emit.
var editingMarks = []string{
	"data-list", "data-index", "data-item-field", "data-item-image", "data-image-field", "data-url-field",
	"data-type-field", "data-cats-field", "data-choice", "data-lnkby-add", "data-optional", "lnkby-ch", "contenteditable",
}

func configs(info TemplateInfo) map[string]Config {
	withDefaults := Config{"languages": []any{"en", "he"}}
	for k, v := range info.Defaults {
		withDefaults[k] = v
	}
	// a config trying to switch the editing mode on by itself must not get it
	sneaky := Config{"editing": true}
	for k, v := range withDefaults {
		sneaky[k] = v
	}
	return map[string]Config{"defaults": withDefaults, "empty": {}, "sneaky": sneaky}
}

func TestPublishedPagesHaveNoEditingMarks(t *testing.T) {
	for _, info := range Templates {
		for name, cfg := range configs(info) {
			for _, lang := range []string{"en", "he"} {
				html, err := GenerateLang(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: info.Name, Configuration: cfg}, lang)
				if err != nil {
					t.Fatalf("%s/%s/%s: %v", info.Name, name, lang, err)
				}
				for _, mark := range editingMarks {
					if strings.Contains(html, mark) {
						t.Errorf("%s/%s/%s: published page contains the editor mark %q", info.Name, name, lang, mark)
					}
				}
			}
		}
	}
}

func TestEditingPreviewMarksListsAndEmptyFields(t *testing.T) {
	want := map[string][]string{
		"menu":       {`data-list-box="items"`, `data-list="items" data-index="1"`, `data-item-field="title"`, `data-item-field="text"`, `data-url-field="href"`, `data-cats-field="categories"`, `data-field="subtitle"`},
		"form":       {`data-list-box="questions"`, `data-list="questions" data-index="3"`, `data-item-field="label"`, `data-choices="options"`, `data-choice>A friend<`, `data-type="radio"`, `data-field="submitLabel"`, `data-field="subtitle"`},
		"visit-card": {`data-list-box="channels"`, `data-list="channels" data-index="1"`, `data-item-field="value"`, `data-item-field="label"`},
		"links":      {`data-list-box="links"`, `data-list="links" data-index="2"`, `data-url="mailto:you@example.com"`, `data-item-field="label"`},
		"languages":  {`data-list-box="items"`, `data-list="items" data-index="2"`, `data-url-field="href"`, `data-field="logo"`, `data-field="subtitle"`},
		"linkhub":    {`data-lnkby-add="links"`, `data-field="avatar"`},
		"splash":     {`data-field="logo"`},
	}
	for _, info := range Templates {
		cfg := Config{}
		for k, v := range info.Defaults {
			cfg[k] = v
		}
		delete(cfg, "subtitle") // an empty optional field still renders, as a placeholder
		html, err := GenerateEditing(&LandingPage{Template: info.Name, Configuration: cfg}, "")
		if err != nil {
			t.Fatalf("%s: %v", info.Name, err)
		}
		for _, w := range want[info.Name] {
			if !strings.Contains(html, w) {
				t.Errorf("%s: editing preview lacks %q", info.Name, w)
			}
		}
	}
	// a blank list item (just added in the editor) still renders, so it can be typed into
	html, err := GenerateEditing(&LandingPage{Template: "menu", Configuration: Config{"items": []any{map[string]any{}}}}, "")
	if err != nil || !strings.Contains(html, `data-list="items" data-index="0"`) {
		t.Errorf("a blank menu item is not shown in the editor: %v", err)
	}
	// a choice question without choices yet (just switched to radio) renders one empty choice to type into
	html, err = GenerateEditing(&LandingPage{Template: "form", Configuration: Config{"questions": []any{map[string]any{"label": "Q", "type": "checkbox"}}}}, "")
	if err != nil || !strings.Contains(html, `<span dir="auto" data-choice></span>`) {
		t.Errorf("a choice question without choices: %v", err)
	}
	if _, err := GenerateLang(&LandingPage{Template: "form", Configuration: Config{"questions": []any{map[string]any{"label": "Q", "type": "radio"}}}}, ""); err != nil {
		t.Errorf("a published radio question without choices: %v", err)
	}
	// the language chooser shows every item in order (no visitor-side rearranging) while editing
	html, err = GenerateEditing(&LandingPage{Template: "languages", Configuration: Config{"items": []any{map[string]any{"lang": "fr"}}}}, "")
	if err != nil || strings.Contains(html, "lnkbyLangs") || !strings.Contains(html, "Français") {
		t.Errorf("language chooser editing preview: %v", err)
	}
}

func TestMenuCategoryFilter(t *testing.T) {
	menu, _ := TemplateByName("menu")
	cfg := Config{"languages": []any{"en", "he"}}
	for k, v := range menu.Defaults {
		cfg[k] = v
	}
	html, err := GenerateLang(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "menu", Configuration: cfg}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`class="m-filters"`, `data-cat="appetizers"`, `data-cat="mains"`, `data-cat="meat"`, `data-cat="vegetarian"`,
		`data-cats="appetizers vegetarian"`, `aria-label="Course"`, `>All<`, `aria-pressed="false"`} {
		if !strings.Contains(html, w) {
			t.Errorf("menu with categories lacks %q", w)
		}
	}
	// categories (and groups) no dish uses are not offered
	for _, w := range []string{`data-cat="soups"`, `data-cat="vegan"`} {
		if strings.Contains(html, w) {
			t.Errorf("menu offers the unused category %q", w)
		}
	}

	// names translate like other texts; built-in texts are in the page language
	groups := cfg["categoryGroups"].([]any)
	course := groups[0].(map[string]any)
	tr := map[string]any{}
	for k, v := range course {
		tr[k] = v
	}
	tr["name@he"] = "מנה"
	cfg["categoryGroups"] = []any{tr, groups[1]}
	he, err := GenerateLang(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "menu", Configuration: cfg}, "he")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`aria-label="מנה"`, ">הכול<"} {
		if !strings.Contains(he, w) {
			t.Errorf("Hebrew menu lacks %q", w)
		}
	}

	// a group whose categories no dish uses is hidden
	cfg["items"] = []any{map[string]any{"title": "Soup", "categories": []any{"soups"}}}
	html, err = GenerateLang(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "menu", Configuration: cfg}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `data-cat="soups"`) || strings.Contains(html, `aria-label="Diet"`) {
		t.Error("only the used group and category should be offered")
	}

	// a menu without categories renders no filter at all (as before categories existed)
	plain := Config{"name": "Menu", "items": []any{map[string]any{"title": "Soup", "price": "$5"}}}
	html, err = GenerateLang(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "menu", Configuration: plain}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"m-filters", "m-chip", "data-cats", "<script>\n  // Category"} {
		if strings.Contains(html, w) {
			t.Errorf("a menu without categories contains %q", w)
		}
	}
}

func TestMenuFiltersSkipsHiddenDishes(t *testing.T) {
	data := map[string]any{
		"items":          []any{map[string]any{"categories": []any{"soups"}}}, // no title/text/image: not shown
		"categoryGroups": []any{map[string]any{"id": "course", "name": "Course", "categories": []any{map[string]any{"id": "soups", "name": "Soups"}}}},
	}
	if got := menuFilters(data, false); got != nil {
		t.Errorf("published filter offers the category of a hidden dish: %+v", got)
	}
	if got := menuFilters(data, true); len(got) != 1 || got[0].Cats[0].ID != "soups" {
		t.Errorf("editing filter: %+v", got)
	}
	if got := catIDs([]any{"a", "", "b c", "d"}); got != "a d" {
		t.Errorf("catIDs = %q", got)
	}
}
