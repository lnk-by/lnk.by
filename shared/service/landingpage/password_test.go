package landingpage

import (
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
)

func passwordPage(cfg Config) *LandingPage {
	info, _ := TemplateByName(PasswordTemplate)
	c := Config{}
	for k, v := range info.Defaults {
		c[k] = v
	}
	for k, v := range cfg {
		c[k] = v
	}
	return &LandingPage{ID: uuid.Must(uuid.NewV4()), Template: PasswordTemplate, Configuration: c}
}

func TestRenderPasswordGate(t *testing.T) {
	p := passwordPage(Config{"headline": "Members only", "logo": "/landingpages/images/o/logo.png", "languages": []any{"en", "ru"}, "headline@ru": "Только для своих"})

	html, err := RenderPasswordGate(p, "en", GateState{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Members only", `name="password"`, `type="password"`, `method="post"`, `src="/landingpages/images/o/logo.png"`, "autofocus"} {
		if !strings.Contains(html, want) {
			t.Errorf("gate page lacks %q", want)
		}
	}
	for _, bad := range []string{"action=", `class="pw-error"`, "lnkby-langs", "data-placeholder"} {
		if strings.Contains(html, bad) {
			t.Errorf("gate page contains %q", bad)
		}
	}

	html, _ = RenderPasswordGate(p, "en", GateState{Error: GateWrong})
	if !strings.Contains(html, "Wrong password. Please try again.") {
		t.Error("no wrong-password message")
	}
	html, _ = RenderPasswordGate(p, "ru", GateState{Error: GateThrottled, RetryMinutes: 7})
	if !strings.Contains(html, "Повторите через 7 мин.") || !strings.Contains(html, "Только для своих") || !strings.Contains(html, `lang="ru"`) {
		t.Errorf("throttled ru page: %s", html)
	}
	// a language the page doesn't have falls back to its default
	html, _ = RenderPasswordGate(p, "fr", GateState{})
	if !strings.Contains(html, `lang="en"`) || !strings.Contains(html, "Members only") {
		t.Error("unknown language did not fall back to the default")
	}
	// an empty button label falls back to the built-in, translated
	html, _ = RenderPasswordGate(passwordPage(Config{"buttonLabel": "", "languages": []any{"he"}}), "he", GateState{})
	if !strings.Contains(html, ">המשך</button>") || !strings.Contains(html, `dir="rtl"`) {
		t.Error("the default button label is not translated")
	}
}

func TestPasswordPageEditingAndBaked(t *testing.T) {
	p := passwordPage(nil)
	html, err := GenerateEditing(p, "")
	if err != nil {
		t.Fatal(err)
	}
	// the editor shows the fixed form with a sample error, and the editable texts as fields
	for _, want := range []string{`name="password"`, `class="pw-error"`, `data-field="buttonLabel"`, `data-field="headline"`, `data-field="logo"`, `data-field="footer"`, `data-editor-tip="password"`} {
		if !strings.Contains(html, want) {
			t.Errorf("editing preview lacks %q", want)
		}
	}
	// a config can't switch the gate state on in a baked page
	p.Configuration["gate"] = map[string]any{"Error": "wrong"}
	html, err = Generate(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, `class="pw-error"`) || strings.Contains(html, "autofocus") {
		t.Error("a baked password page shows the gate state")
	}
}

func TestPickPageLanguage(t *testing.T) {
	cfg := Config{"languages": []any{"en-gb", "ru", "he"}}
	for al, want := range map[string]string{
		"":                      "en-gb",
		"ru-RU,ru;q=0.9":        "ru",
		"fr,he;q=0.5":           "he",
		"en-US,ru;q=0.9":        "en-gb",
		"iw":                    "he",
		"de, ru;q=0":            "en-gb",
		"ru;q=0.4, en-GB;q=0.8": "en-gb",
		"*":                     "en-gb",
	} {
		if got := PickPageLanguage(cfg, al); got != want {
			t.Errorf("PickPageLanguage(%q) = %q, want %q", al, got, want)
		}
	}
}

func TestRetryMinutes(t *testing.T) {
	for d, want := range map[time.Duration]int{0: 1, time.Second: 1, time.Minute: 1, time.Minute + time.Second: 2, 15 * time.Minute: 15} {
		if got := RetryMinutes(d); got != want {
			t.Errorf("RetryMinutes(%v) = %d, want %d", d, got, want)
		}
	}
}
