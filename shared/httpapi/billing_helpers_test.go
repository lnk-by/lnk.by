package httpapi

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestLanguageCountry(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "",
		"he":                "IL",
		"iw":                "IL",
		"he-IL,he;q=0.9":    "IL",
		"en-US,en;q=0.8":    "US",
		"pt_br":             "BR",
		"ru":                "RU",
		"uk;q=0.9":          "UA",
		"ja":                "JP",
		"en":                "",
		"zh-Hant":           "", // a script, not a region
		" de-DE , en;q=0.5": "DE",
	} {
		assert.Equal(t, want, languageCountry(in), in)
	}
}

func TestRequestLanguageAndAPIBase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := func(lang string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "http://api.local:8080/billing/checkout", nil)
		c.Request.Header.Set("Accept-Language", lang)
		return c
	}
	for in, want := range map[string]string{"he-IL,he;q=0.9": "he", "EN_us": "en", "*": "", "": "", "x": "", "fil-PH": "fil", "abcd": ""} {
		assert.Equal(t, want, requestLanguage(ctx(in)), in)
	}

	t.Setenv("API_BASE_URL", "")
	c := ctx("")
	assert.Equal(t, "http://api.local:8080", apiBaseURL(c), "plain HTTP: the origin reached")
	c.Request.Header.Set("X-Forwarded-Proto", "https")
	assert.Equal(t, "https://api.local:8080", apiBaseURL(c), "behind a TLS proxy")
	c = ctx("")
	c.Request.TLS = &tls.ConnectionState{}
	assert.Equal(t, "https://api.local:8080", apiBaseURL(c))
	t.Setenv("API_BASE_URL", "https://api.example/")
	assert.Equal(t, "https://api.example", apiBaseURL(c), "API_BASE_URL wins")
}
