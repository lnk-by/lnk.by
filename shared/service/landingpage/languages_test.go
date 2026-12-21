package landingpage

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
)

func TestLanguages(t *testing.T) {
	cases := []struct {
		cfg  Config
		want []string
	}{
		{Config{}, []string{"en"}},
		{Config{"language": "ru"}, []string{"ru"}},
		{Config{"languages": []any{"he", "EN", "he", "../x", "", "pt-BR"}}, []string{"he", "en", "pt-br"}},
		{Config{"languages": []any{}, "language": "de"}, []string{"de"}},
	}
	for _, c := range cases {
		if got := Languages(c.cfg); !slices.Equal(got, c.want) {
			t.Errorf("Languages(%v) = %v, want %v", c.cfg, got, c.want)
		}
	}
}

func TestLocalize(t *testing.T) {
	cfg := Config{
		"name": "Menu", "name@he": "תפריט", "subtitle": "Fresh", "subtitle@he": "  ",
		"bg": "#fff",
		"items": []any{
			map[string]any{"title": "Soup", "title@he": "מרק", "price": "5"},
			map[string]any{"title": "Bread"},
		},
	}
	he := Localize(cfg, "he")
	if he["name"] != "תפריט" || he["subtitle"] != "Fresh" || he["bg"] != "#fff" {
		t.Fatalf("top level: %v", he)
	}
	items := he["items"].([]any)
	if items[0].(map[string]any)["title"] != "מרק" || items[0].(map[string]any)["price"] != "5" || items[1].(map[string]any)["title"] != "Bread" {
		t.Fatalf("items: %v", items)
	}
	if cfg["name"] != "Menu" || cfg["items"].([]any)[0].(map[string]any)["title"] != "Soup" {
		t.Fatal("Localize changed the config")
	}
	if en := Localize(cfg, "en"); en["name"] != "Menu" {
		t.Fatalf("default language: %v", en["name"])
	}
}

func TestGenerateLang(t *testing.T) {
	id := uuid.Must(uuid.NewV4())
	p := &LandingPage{ID: id, Template: "form", Configuration: Config{
		"languages": []any{"en", "he"},
		"name":      "Sign up", "name@he": "הרשמה",
	}}
	he, err := GenerateLang(p, "he")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`lang="he" dir="rtl"`, "הרשמה", "שליחה", `class="lnkby-langs"`, `href="` + id.String() + `.html"`, `aria-current="true">עברית`} {
		if !strings.Contains(he, want) {
			t.Errorf("Hebrew page lacks %q", want)
		}
	}
	en, err := GenerateLang(p, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`lang="en" dir="ltr"`, "Sign up", ">Submit<", `href="` + id.String() + `.he.html"`} {
		if !strings.Contains(en, want) {
			t.Errorf("default page lacks %q", want)
		}
	}
	// Rendering twice works (the parsed set is cloned per render, never executed itself).
	if again, err := GenerateLang(p, "he"); err != nil || again != he {
		t.Fatalf("second render differs: %v", err)
	}

	single, err := Generate(&LandingPage{ID: id, Template: "form", Configuration: Config{"name": "Hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(single, "lnkby-langs") || !strings.Contains(single, `lang="en"`) {
		t.Error("a one-language page has no language bar")
	}
}

func TestEveryLayoutRendersInEveryLanguage(t *testing.T) {
	for _, info := range Templates {
		if info.Name == "languages" {
			continue // the language chooser is itself the language choice: no bar (TestLanguageChooser)
		}
		// The password gate picks a Password page's language server-side (PickPageLanguage): its baked
		// variants' bar would lead away from the link's address, so the layout has none.
		wantBar := info.Name != PasswordTemplate
		cfg := Config{"languages": []any{"en", "ru", "he"}}
		for k, v := range info.Defaults {
			cfg[k] = v
		}
		for _, lang := range []string{"en", "ru", "he"} {
			html, err := GenerateLang(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: info.Name, Configuration: cfg}, lang)
			if err != nil {
				t.Fatalf("%s/%s: %v", info.Name, lang, err)
			}
			if !strings.Contains(html, `lang="`+lang+`" dir="`+Dir(lang)+`"`) || strings.Contains(html, "lnkby-langs") != wantBar {
				t.Errorf("%s/%s: missing lang/dir or language bar", info.Name, lang)
			}
		}
	}
}

func TestPublishLanguages(t *testing.T) {
	dir := t.TempDir()
	defer SetStore(SetStore(NewFileStore(dir)))
	ctx := context.Background()
	id := uuid.Must(uuid.NewV4())
	other := uuid.Must(uuid.NewV4())
	file := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, "landingpages", "pages", name))
		return err == nil
	}

	if err := Publish(ctx, &LandingPage{ID: other, Template: "landing", Configuration: Config{"languages": []any{"en", "ru"}}}); err != nil {
		t.Fatal(err)
	}
	p := &LandingPage{ID: id, Template: "landing", Configuration: Config{"languages": []any{"en", "he", "ru"}}}
	if err := Publish(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{id.String() + ".html", id.String() + ".he.html", id.String() + ".ru.html"} {
		if !file(f) {
			t.Errorf("%s not written", f)
		}
	}
	if p.URL != BakedURL(id) {
		t.Errorf("URL = %q", p.URL)
	}

	p.Configuration["languages"] = []any{"he", "en"} // Hebrew becomes the default; Russian is dropped
	if err := Publish(ctx, p); err != nil {
		t.Fatal(err)
	}
	if !file(id.String()+".html") || !file(id.String()+".en.html") || file(id.String()+".ru.html") || file(id.String()+".he.html") {
		t.Error("republishing didn't replace the language files")
	}
	if !file(other.String() + ".ru.html") {
		t.Error("another page's files were touched")
	}

	if err := DeleteBaked(ctx, id); err != nil {
		t.Fatal(err)
	}
	if file(id.String()+".html") || file(id.String()+".en.html") {
		t.Error("DeleteBaked left files behind")
	}
	if !file(other.String() + ".html") {
		t.Error("DeleteBaked removed another page")
	}
}

func TestLanguageChooser(t *testing.T) {
	cfg := Config{"name": "Café", "items": []any{
		map[string]any{"lang": "he", "href": "https://lnk.by/menu-he"},
		map[string]any{"lang": "ru", "href": "https://lnk.by/menu-ru"},
		map[string]any{"lang": "de", "href": ""},                    // no destination: not shown
		map[string]any{"lang": "", "href": "https://example.com/x"}, // no language: not shown
		map[string]any{"lang": "en", "href": "javascript:alert(1)"}, // unsafe: neutralised by html/template
	}}
	html, err := Generate(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "languages", Configuration: cfg})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<a href="https://lnk.by/menu-he" data-lang="he" lang="he" hreflang="he" dir="auto">עברית</a>`,
		`<a href="https://lnk.by/menu-ru" data-lang="ru" lang="ru" hreflang="ru" dir="auto">Русский</a>`,
		`window.lnkbyLangs`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(html, "Deutsch") || strings.Contains(html, "example.com/x") || strings.Contains(html, "javascript:") {
		t.Error("an item without a language or destination, or an unsafe link, was rendered")
	}
	if strings.Contains(html, "lnkby-langs") {
		t.Error("the chooser has no language bar")
	}
}
