package landingpage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := db.Start(context.Background())
			defer stop()

			return m.Run()
		}(),
	)
}

// fakeStore is an in-memory Store for tests.
type fakeStore struct {
	data                            map[string]string
	list                            []string
	getErr, putErr, delErr, listErr error
}

func newFakeStore() *fakeStore { return &fakeStore{data: map[string]string{}} }

func (f *fakeStore) GetString(ctx context.Context, path string) (string, error) {
	if f.getErr != nil {
		return "", f.getErr
	}
	v, ok := f.data[path]
	if !ok {
		return "", fmt.Errorf("object %q not found", path)
	}
	return v, nil
}

func (f *fakeStore) PutString(ctx context.Context, path string, content string) error {
	if f.putErr != nil {
		return f.putErr
	}
	f.data[path] = content
	return nil
}

func (f *fakeStore) GetBytes(ctx context.Context, path string) ([]byte, error) {
	s, err := f.GetString(ctx, path)
	return []byte(s), err
}

func (f *fakeStore) PutBytes(ctx context.Context, path string, content []byte, _ string) error {
	return f.PutString(ctx, path, string(content))
}

func (f *fakeStore) Delete(ctx context.Context, path string) error {
	if f.delErr != nil {
		return f.delErr
	}
	delete(f.data, path)
	return nil
}

func (f *fakeStore) List(ctx context.Context, prefix string, extension string) ([]string, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.list, nil
}

func withStore(t *testing.T, s Store) {
	prev := SetStore(s)
	t.Cleanup(func() { SetStore(prev) })
}

// ---- pure logic ----

func TestValidate(t *testing.T) {
	assert.ErrorIs(t, (&LandingPage{}).Validate(), service.ErrNameRequired)
	assert.ErrorIs(t, (&LandingPage{Name: "X", ID: service.UUID()}).Validate(), service.ErrIDManagedByServer)
	assert.Error(t, (&LandingPage{Name: "X"}).Validate()) // template required
	assert.NoError(t, (&LandingPage{Name: "X", Template: "t"}).Validate())
}

func TestGenerate(t *testing.T) {
	p := &LandingPage{}
	p.Generate()
	assert.NotEqual(t, uuid.Nil, p.ID)
	assert.Equal(t, utils.StatusActive, p.Status)

	preset := &LandingPage{Status: utils.StatusCancelled}
	preset.Generate()
	assert.Equal(t, utils.StatusCancelled, preset.Status)
}

func TestParseIDAndWithID(t *testing.T) {
	id := service.UUID()
	p := &LandingPage{}

	parsed, err := p.ParseID(id.String())
	require.NoError(t, err)
	assert.Equal(t, id, parsed)

	_, err = p.ParseID("not-a-uuid")
	assert.Error(t, err)

	p.WithID(id)
	assert.Equal(t, id, p.ID)
}

func TestPaths(t *testing.T) {
	id := service.UUID()
	assert.Equal(t, "landingpages/pages/"+id.String()+".html", BakedPath(id))
	assert.Equal(t, "/landingpages/pages/"+id.String()+".html", BakedURL(id))
	assert.Equal(t, "landingpages/templates/simple.json", getFilePath("simple", "json"))
}

// ---- generate + publish ----

func TestGenerateAndPublish(t *testing.T) {
	fake := newFakeStore()
	withStore(t, fake)
	ctx := context.Background()

	page := &LandingPage{
		ID:       service.UUID(),
		Name:     "Promo",
		Template: "landing",
		Configuration: Config{
			"headline":    "Big Sale",
			"subtitle":    "Ends soon",
			"buttonLabel": "Shop",
			"buttonHref":  "https://store.example.com",
			"footer":      "© Acme",
			"bg":          "#101010",
			"buttonBg":    "#ff0000",
		},
	}

	html, err := Generate(page)
	require.NoError(t, err)
	assert.Contains(t, html, "Big Sale")
	assert.Contains(t, html, "Ends soon")
	assert.Contains(t, html, "https://store.example.com")
	assert.Contains(t, html, "#101010")
	assert.Contains(t, html, "#ff0000")

	// a different page type uses a different template with its own fields
	card, err := Generate(&LandingPage{ID: service.UUID(), Name: "Me", Template: "visit-card", Configuration: Config{
		"name": "Ada Lovelace", "title": "Engineer",
		"channels": []any{
			// one phone number drives several actions; a different identifier for email
			map[string]any{"type": "phone", "value": "+1 (555) 123-4567", "enabled": true, "actions": []any{"call", "sms", "whatsapp", "signal", "facetime"}},
			map[string]any{"type": "email", "value": "ada@example.com", "enabled": true},
		},
	}})
	require.NoError(t, err)
	assert.Contains(t, card, "Ada Lovelace")
	assert.Contains(t, card, `href="mailto:ada@example.com"`)
	assert.Contains(t, card, `data-act="call"`)
	// wa.me / viber want digits only; tel:/sms:/signal/facetime keep the + (as &#43;, which the browser
	// decodes). The +, spaces, parens and dashes are normalized away.
	assert.Contains(t, card, `href="https://wa.me/15551234567"`)
	assert.Contains(t, card, `href="tel:&#43;15551234567"`)
	assert.Contains(t, card, `href="https://signal.me/#p/&#43;15551234567"`)
	assert.Contains(t, card, `data-act="facetime"`)

	// unknown template is a validation error
	_, err = Generate(&LandingPage{Template: "nope"})
	assert.ErrorIs(t, err, service.ErrValidation)

	// untrusted input is escaped or dropped by html/template's contextual escaping
	bad := &LandingPage{ID: service.UUID(), Name: "x", Template: "landing", Configuration: Config{
		"headline":   `<script>alert(1)</script>`,
		"buttonHref": "javascript:alert(1)",
		"bg":         "red; } body{display:none",
	}}
	badHTML, err := Generate(bad)
	require.NoError(t, err)
	assert.NotContains(t, badHTML, "<script>alert(1)</script>") // headline escaped
	assert.NotContains(t, badHTML, "javascript:alert(1)")       // href rejected
	assert.NotContains(t, badHTML, "display:none")              // CSS injection blocked

	// Publish writes the baked HTML and sets the public URL
	require.NoError(t, Publish(ctx, page))
	assert.Equal(t, BakedURL(page.ID), page.URL)
	stored, ok := fake.data[BakedPath(page.ID)]
	require.True(t, ok)
	assert.Contains(t, stored, "Big Sale")

	require.NoError(t, DeleteBaked(ctx, page.ID))
	_, ok = fake.data[BakedPath(page.ID)]
	assert.False(t, ok)
}

// ---- templates (fake store) ----

func TestRetrieveLandingPageTemplate(t *testing.T) {
	fake := newFakeStore()
	fake.data[getFilePath("simple", "json")] = `{"title":"Hello"}`
	fake.list = []string{"landingpages/templates/black.css", "landingpages/templates/white.css"}
	withStore(t, fake)

	tpl, err := RetrieveLandingPageTemplate(context.Background(), "simple")
	require.NoError(t, err)
	assert.Equal(t, "simple", tpl.Name)
	assert.Equal(t, "Hello", tpl.Configuration["title"])
	assert.Equal(t, fake.list, tpl.Style)
}

func TestRetrieveLandingPageTemplateGetError(t *testing.T) {
	fake := newFakeStore()
	fake.getErr = errors.New("no such key")
	withStore(t, fake)

	_, err := RetrieveLandingPageTemplate(context.Background(), "missing")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "loading template")
}

// ---- CreateLandingPage (DB + fake store) ----

func TestCreateLandingPage(t *testing.T) {
	fake := newFakeStore()
	withStore(t, fake)

	db.WithTable(t, "landingpage", func() {
		body := `{"name":"Promo","template":"landing","style":"","configuration":{"headline":"Hi"}}`
		page, err := CreateLandingPage(context.Background(), body, nil, nil)
		require.NoError(t, err)

		assert.Equal(t, "Promo", page.Name)
		assert.NotEqual(t, uuid.Nil, page.ID)
		assert.Equal(t, utils.StatusActive, page.Status)
		assert.Equal(t, BakedURL(page.ID), page.URL)

		// the baked HTML was written to the store
		stored, ok := fake.data[BakedPath(page.ID)]
		require.True(t, ok)
		assert.Contains(t, stored, "Hi")

		// the row — including its config — round-trips from the DB (exercises the JSONB codec)
		got, err := service.Retrieve(context.Background(), RetrieveSQL, page.ID.String(), nil, func(p *LandingPage) (*LandingPage, error) { return p, nil })
		require.NoError(t, err)
		assert.Equal(t, "Promo", got.Name)
		assert.Equal(t, "Hi", got.Configuration["headline"])
	})
}

// The page editor's PUT carries no status; the update must preserve the existing one rather
// than write an empty status (which violates the status CHECK constraint). Regression for the
// landingpage_status_check 23514 error.
func TestUpdateLandingPagePreservesStatus(t *testing.T) {
	withStore(t, newFakeStore())

	db.WithTable(t, "landingpage", func() {
		ctx := context.Background()
		page, err := CreateLandingPage(ctx, `{"name":"Card","template":"landing","style":"","configuration":{"name":"Alex"}}`, nil, nil)
		require.NoError(t, err)
		require.Equal(t, utils.StatusActive, page.Status)

		body := `{"name":"Card v2","template":"landing","style":"","configuration":{"name":"Alex R"}}` // no status
		updated, err := service.UpdateOwned(ctx, RetrieveSQL, UpdateSQL, page.ID.String(), []byte(body), nil,
			func(id uuid.UUID, p *LandingPage) error { return nil })
		require.NoError(t, err)
		assert.Equal(t, "Card v2", updated.Name)

		got, err := service.Retrieve(ctx, RetrieveSQL, page.ID.String(), nil, func(p *LandingPage) (*LandingPage, error) { return p, nil })
		require.NoError(t, err)
		assert.Equal(t, utils.StatusActive, got.Status) // preserved, not blanked
		assert.Equal(t, "Alex R", got.Configuration["name"])
	})
}

// A new page is seeded with its template's defaults for any key the request didn't set, so it
// renders styled (colours in particular) instead of blank — but request values win.
func TestCreateSeedsTemplateDefaults(t *testing.T) {
	withStore(t, newFakeStore())
	db.WithTable(t, "landingpage", func() {
		page, err := CreateLandingPage(context.Background(), `{"name":"Card","template":"visit-card","configuration":{"name":"Alex"}}`, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "Alex", page.Configuration["name"])     // request value kept, not overwritten
		assert.Equal(t, "#0e1326", page.Configuration["bg"])    // colour default seeded
		assert.Equal(t, "#6e8bff", page.Configuration["accent"]) // colour default seeded
	})
}

func TestCreateLandingPageValidationError(t *testing.T) {
	withStore(t, newFakeStore())
	_, err := CreateLandingPage(context.Background(), `{"template":"simple"}`, nil, nil) // no name
	assert.ErrorIs(t, err, service.ErrValidation)
}

func TestCreateLandingPageStoreFailure(t *testing.T) {
	fake := newFakeStore()
	fake.putErr = errors.New("s3 unavailable")
	withStore(t, fake)

	db.WithTable(t, "landingpage", func() {
		_, err := CreateLandingPage(context.Background(), `{"name":"X","template":"landing"}`, nil, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "publishing page")
	})
}
