package utm

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func q(raw string) url.Values {
	v, _ := url.ParseQuery(raw)
	return v
}

func known(refs ...string) func(string) bool {
	return func(r string) bool {
		for _, x := range refs {
			if x == r {
				return true
			}
		}
		return false
	}
}

func TestParams(t *testing.T) {
	cases := []struct {
		name, query string
		qrKnown     func(string) bool
		want        string // encoded, key-sorted
	}{
		{"utm only", "utm_source=newsletter&utm_campaign=spring", nil, "utm_campaign=spring&utm_source=newsletter"},
		{"non-utm dropped", "utm_source=fb&ref=x&via=y&foo=bar&s=abc", nil, "utm_source=fb"},
		{"bare prefix and empty values dropped", "utm_=x&utm_source=&utm_medium=+", nil, ""},
		{"first non-empty of repeated", "utm_source=&utm_source=a&utm_source=b", nil, "utm_source=a"},
		{"odd key chars dropped", "utm_source%3Cx%3E=1&utm_id=7", nil, "utm_id=7"},
		{"known qr", "qr=poster", known("poster"), "utm_medium=qr&utm_source=poster"},
		{"unknown qr: medium only", "qr=flyer", known("poster"), "utm_medium=qr"},
		{"qr with nil lookup", "qr=poster", nil, "utm_medium=qr"},
		{"request utm wins over qr", "qr=poster&utm_source=bus&utm_medium=print", known("poster"), "utm_medium=print&utm_source=bus"},
		{"empty qr ignored", "qr=", known(""), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Params(q(c.query), c.qrKnown).Encode())
		})
	}
}

func TestParamsCapsValueLength(t *testing.T) {
	got := Params(q("utm_source="+strings.Repeat("a", 1000)), nil).Get("utm_source")
	assert.Len(t, got, maxValueLen)
}

func TestMerge(t *testing.T) {
	p := q("utm_source=newsletter&utm_medium=email")
	cases := []struct{ name, target, want string }{
		{"no query", "https://example.com/p", "https://example.com/p?utm_medium=email&utm_source=newsletter"},
		{"bare host", "https://example.com", "https://example.com?utm_medium=email&utm_source=newsletter"},
		{"existing query kept verbatim", "https://example.com/p?a=1&b=%2Fx+y", "https://example.com/p?a=1&b=%2Fx+y&utm_medium=email&utm_source=newsletter"},
		{"target value wins", "https://example.com/?utm_source=site", "https://example.com/?utm_source=site&utm_medium=email"},
		{"target empty value still wins", "https://example.com/?utm_source=&utm_medium=x", "https://example.com/?utm_source=&utm_medium=x"},
		{"fragment preserved", "https://example.com/p?a=1#top", "https://example.com/p?a=1&utm_medium=email&utm_source=newsletter#top"},
		{"fragment without query", "https://example.com/p#top", "https://example.com/p?utm_medium=email&utm_source=newsletter#top"},
		{"trailing ? and &", "https://example.com/p?a=1&", "https://example.com/p?a=1&utm_medium=email&utm_source=newsletter"},
		{"empty query marker", "https://example.com/p?", "https://example.com/p?utm_medium=email&utm_source=newsletter"},
		{"landing page path", "/landingpages/pages/x.html?s=abc", "/landingpages/pages/x.html?s=abc&utm_medium=email&utm_source=newsletter"},
		{"mailto untouched", "mailto:a@b.c", "mailto:a@b.c"},
		{"tel untouched", "tel:+123", "tel:+123"},
		{"app scheme untouched", "whatsapp://send?text=hi", "whatsapp://send?text=hi"},
		{"protocol-relative untouched", "//example.com/p", "//example.com/p"},
		{"signed untouched", "https://b.s3.amazonaws.com/k?X-Amz-Signature=abc&X-Amz-Expires=60", "https://b.s3.amazonaws.com/k?X-Amz-Signature=abc&X-Amz-Expires=60"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Merge(c.target, p))
		})
	}
}

func TestMergeEncodesValues(t *testing.T) {
	got := Merge("https://example.com/", q("utm_campaign=spring+sale%26more%3D1&utm_content=%23x"))
	assert.Equal(t, "https://example.com/?utm_campaign=spring+sale%26more%3D1&utm_content=%23x", got)
	u, err := url.Parse(got)
	assert.NoError(t, err)
	assert.Equal(t, "spring sale&more=1", u.Query().Get("utm_campaign"))
	assert.Equal(t, "#x", u.Query().Get("utm_content"))
	assert.Empty(t, u.Fragment)
}

func TestMergeNothingToAdd(t *testing.T) {
	assert.Equal(t, "https://example.com/p", Merge("https://example.com/p", nil))
	assert.Equal(t, "https://example.com/p", Merge("https://example.com/p", url.Values{}))
}

func TestLooksSigned(t *testing.T) {
	signed := []string{
		"https://bucket.s3.amazonaws.com/key?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=c&X-Amz-Signature=abc",
		"https://storage.googleapis.com/b/o?X-Goog-Algorithm=GOOG4-RSA-SHA256&X-Goog-Signature=abc",
		"https://d111.cloudfront.net/v.mp4?Expires=1700000000&Signature=abc&Key-Pair-Id=K1",
		"https://d111.cloudfront.net/v.mp4?Policy=p&Key-Pair-Id=K1",
		"https://acct.blob.core.windows.net/c/b?sv=2022-11-02&se=2030-01-01&sr=b&sp=r&sig=abc",
		"https://cdn.example.com/f?sig=abc&expires=1700000000",
		"https://cdn.example.com/f?SIG=abc&Exp=1700000000#frag",
	}
	for _, s := range signed {
		assert.Truef(t, LooksSigned(s), "should look signed: %s", s)
	}
	plain := []string{
		"https://example.com/",
		"https://example.com/p?utm_source=x",
		"https://example.com/p?sig=abc",           // sig alone: too common a word to skip on
		"https://example.com/p?expires=1",         // expiry alone
		"https://example.com/p#Signature=abc",     // in the fragment, not the query
		"https://example.com/signature?page=1",    // in the path
		"https://example.com/p?designature=x&x=1", // substring only
	}
	for _, s := range plain {
		assert.Falsef(t, LooksSigned(s), "should not look signed: %s", s)
	}
}

// A utm_* key longer than 64 characters is dropped (it can't be a real UTM parameter), one of exactly 64 kept.
func TestParamsKeyLength(t *testing.T) {
	long := "utm_" + strings.Repeat("k", 61) // 65
	ok := "utm_" + strings.Repeat("k", 60)   // 64
	got := Params(q(long+"=1&"+ok+"=2&utm_source=s"), nil)
	assert.Equal(t, url.Values{ok: {"2"}, "utm_source": {"s"}}, got)
}

// A target that doesn't parse as a URL is left untouched rather than mangled.
func TestMergeUnparsableTarget(t *testing.T) {
	p := q("utm_source=newsletter")
	for _, target := range []string{"http://[::1/p", "https://exa mple.com/%zz", ":no-scheme"} {
		assert.Equal(t, target, Merge(target, p), target)
	}
}
