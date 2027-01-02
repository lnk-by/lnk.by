package shorturl

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/clickid"
)

const chrome = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// WithConversionClickID is pure: the redirect's only lookup (RetrieveValidSQL) already carries the effective
// setting, so neither a tracked nor an untracked link costs a query here (no DB is touched: none is needed).
func TestWithConversionClickID(t *testing.T) {
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	off := &ShortURL{Target: "https://shop.example/p"}
	dest, id := off.WithConversionClickID("https://shop.example/p", chrome, now)
	assert.Equal(t, "https://shop.example/p", dest)
	assert.Zero(t, id, "untracked link")

	on := &ShortURL{Target: "https://shop.example/p", tracksConversions: true}
	dest, id = on.WithConversionClickID("https://shop.example/p?a=1#top", chrome, now)
	assert.NotZero(t, id)
	assert.Equal(t, now, clickid.Time(id))
	u, err := url.Parse(dest)
	assert.NoError(t, err)
	assert.Equal(t, clickid.Format(id), u.Query().Get(clickid.Param))
	assert.Equal(t, "1", u.Query().Get("a"))
	assert.True(t, strings.HasSuffix(dest, "#top"), "the fragment stays last")

	for name, tc := range map[string]struct {
		u    *ShortURL
		dest string
		ua   string
	}{
		"bot":           {on, "https://shop.example/p", "Googlebot/2.1 (+http://www.google.com/bot.html)"},
		"empty agent":   {on, "https://shop.example/p", ""},
		"signed target": {on, "https://b.s3.amazonaws.com/f?X-Amz-Signature=abc", chrome},
		"mailto":        {on, "mailto:a@b.c", chrome},
		"app link":      {on, "myapp://open", chrome},
		"landing page":  {&ShortURL{tracksConversions: true, LandingPageID: &uuid.Nil}, "/landingpages/pages/x.html?s=k", chrome},
		"already there": {on, "https://shop.example/p?lnk_cid=keep", chrome},
	} {
		got, id := tc.u.WithConversionClickID(tc.dest, tc.ua, now)
		assert.Equal(t, tc.dest, got, name)
		assert.Zero(t, id, name)
	}
}

func TestConversionTrackingValidate(t *testing.T) {
	u := &ShortURL{Target: "https://a.b", ConversionTracking: "sometimes"}
	assert.ErrorContains(t, u.Validate(), "conversionTracking")
}

func TestTracksConversionsAndPlanCheck(t *testing.T) {
	assert.False(t, (&ShortURL{}).TracksConversions())
	assert.True(t, (&ShortURL{tracksConversions: true}).TracksConversions())

	err := CheckConversionsAllowed(context.Background(), nil)
	assert.ErrorIs(t, err, service.ErrForbidden, "a link without an organization can't track conversions")
	assert.ErrorIs(t, ErrConversionsNotInPlan(0), service.ErrForbidden)
	assert.ErrorContains(t, ErrConversionsNotInPlan(0), "plan 0")
}
