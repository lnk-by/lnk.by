package routing

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompileAndEval(t *testing.T) {
	prg, err := Compile(`os == "ios"`)
	require.NoError(t, err)
	ok, err := Eval(prg, Context{OS: "ios"})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, _ = Eval(prg, Context{OS: "android"})
	assert.False(t, ok)

	prg, err = Compile(`country == "DE" && lang.startsWith("de") && hour >= 9`)
	require.NoError(t, err)
	ok, _ = Eval(prg, Context{Country: "DE", Lang: "de", Hour: 10})
	assert.True(t, ok)
	ok, _ = Eval(prg, Context{Country: "DE", Lang: "de", Hour: 8})
	assert.False(t, ok)

	assert.NoError(t, Validate(`device in ["mobile", "tablet"]`))
	assert.Error(t, Validate(`os`))        // string, not bool
	assert.Error(t, Validate(`os ==`))     // syntax error
	assert.Error(t, Validate(`nope == 1`)) // unknown variable
}

func TestBuildContext(t *testing.T) {
	ctx := context.Background()

	iphone := BuildContext(ctx,
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15",
		"", "en-US,en;q=0.9", time.Date(2026, 1, 1, 14, 0, 0, 0, time.UTC))
	assert.Equal(t, "ios", iphone.OS)
	assert.Equal(t, "mobile", iphone.Device)
	assert.Equal(t, "en", iphone.Lang)
	assert.Equal(t, []string{"en"}, iphone.Langs)
	assert.Equal(t, 14, iphone.Hour)
	assert.Equal(t, "", iphone.Country) // no geoip db in tests → unknown

	android := BuildContext(ctx, "Mozilla/5.0 (Linux; Android 14; Pixel) AppleWebKit/537.36", "", "de", time.Now())
	assert.Equal(t, "android", android.OS)
	assert.Equal(t, "de", android.Lang)

	// device == "bot" follows botua.IsBot: crawlers, link-preview fetchers, scripts and an empty UA
	for _, ua := range []string{"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
		"WhatsApp/2.23.20.0", "curl/8.4.0", ""} {
		assert.Equal(t, "bot", BuildContext(ctx, ua, "", "", time.Now()).Device, ua)
	}
}
