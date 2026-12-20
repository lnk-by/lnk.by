package shorturl

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseImportCSVBasic(t *testing.T) {
	p, err := ParseImportCSV([]byte("target,key,campaign\nhttps://a.example/x,ax,Spring\nhttps://b.example/,,\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 2)
	assert.Empty(t, p.Warnings)
	assert.Equal(t, ImportRow{Line: 2, Target: "https://a.example/x", Key: "ax", Campaign: "Spring"}, p.Rows[0])
	assert.Equal(t, ImportRow{Line: 3, Target: "https://b.example/"}, p.Rows[1])
}

func TestParseImportCSVDelimitersBOMAndQuotes(t *testing.T) {
	for name, in := range map[string]string{
		"comma":     "target,key\n\"https://a.example/?q=1,2\",k1\n",
		"semicolon": "\xef\xbb\xbftarget;key\n\"https://a.example/?q=1,2\";k1\n",
		"tab":       "target\tkey\r\n\"https://a.example/?q=1,2\"\tk1\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			p, err := ParseImportCSV([]byte(in), nil)
			require.NoError(t, err)
			require.Len(t, p.Rows, 1)
			assert.Equal(t, "https://a.example/?q=1,2", p.Rows[0].Target)
			assert.Equal(t, "k1", p.Rows[0].Key)
		})
	}
	// an escaped quote and an embedded newline inside a quoted field
	p, err := ParseImportCSV([]byte("key,target\n\"a\"\"b\",\"https://x.example/\n\"\nk2,https://y.example/\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 2)
	assert.Equal(t, `a"b`, p.Rows[0].Key)
	assert.Equal(t, 4, p.Rows[1].Line, "line numbers count physical lines")
}

func TestParseImportCSVHeaders(t *testing.T) {
	// case-insensitive, order-free, aliases, unknown columns warned and ignored
	p, err := ParseImportCSV([]byte("Title,Valid Until,URL,Back-Half,DAILY_LIMIT,tags\nHello,2027-01-31,https://a.example/,hi,5,x\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 1)
	r := p.Rows[0]
	assert.Equal(t, "https://a.example/", r.Target)
	assert.Equal(t, "hi", r.Key)
	assert.Equal(t, 5, r.DailyLimit)
	assert.Equal(t, time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC), r.ValidUntil)
	assert.Equal(t, []string{`column "Title" is not supported and was ignored`, `column "tags" is not supported and was ignored`}, p.Warnings)

	// missing target column / duplicated column
	_, err = ParseImportCSV([]byte("key,campaign\nk,c\n"), nil)
	assert.ErrorIs(t, err, ErrImportFile)
	assert.ErrorContains(t, err, `"target" is missing`)
	_, err = ParseImportCSV([]byte("url,target\nhttps://a.example,https://b.example\n"), nil)
	assert.ErrorContains(t, err, "more than once")
}

func TestParseImportCSVHeaderless(t *testing.T) {
	p, err := ParseImportCSV([]byte("https://a.example/\nhttps://b.example/,bee\n\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 2)
	assert.Equal(t, ImportRow{Line: 1, Target: "https://a.example/"}, p.Rows[0])
	assert.Equal(t, ImportRow{Line: 2, Target: "https://b.example/", Key: "bee"}, p.Rows[1])
}

func TestParseImportCSVCellErrorsAndDates(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	p, err := ParseImportCSV([]byte("target,validFrom,validUntil,totalLimit,hourlyLimit\n"+
		"https://a.example/,2027-06-01 10:00,2027-06-02T10:00:00Z,,\n"+
		"https://b.example/,tomorrow,,-1,x\n"), berlin)
	require.NoError(t, err)
	require.Len(t, p.Rows, 2)
	assert.NoError(t, p.Rows[0].Err)
	assert.Equal(t, time.Date(2027, 6, 1, 8, 0, 0, 0, time.UTC), p.Rows[0].ValidFrom, "a zone-less date is read in the given zone")
	assert.Equal(t, time.Date(2027, 6, 2, 10, 0, 0, 0, time.UTC), p.Rows[0].ValidUntil)
	require.Error(t, p.Rows[1].Err)
	for _, want := range []string{"validFrom", "totalLimit", "hourlyLimit"} {
		assert.Contains(t, p.Rows[1].Err.Error(), want)
	}
}

func TestParseImportCSVLimits(t *testing.T) {
	_, err := ParseImportCSV([]byte(""), nil)
	assert.ErrorIs(t, err, ErrImportFile)
	_, err = ParseImportCSV([]byte("target\n\n"), nil)
	assert.ErrorContains(t, err, "no rows")

	var b strings.Builder
	b.WriteString("target\n")
	for range MaxImportRows {
		b.WriteString("https://a.example/\n")
	}
	p, err := ParseImportCSV([]byte(b.String()), nil)
	require.NoError(t, err)
	assert.Len(t, p.Rows, MaxImportRows)

	b.WriteString("https://one-too-many.example/\n")
	_, err = ParseImportCSV([]byte(b.String()), nil)
	assert.ErrorContains(t, err, "more than 1000 rows")

	big := "target\nhttps://a.example/" + strings.Repeat("x", MaxImportBytes) + "\n"
	_, err = ParseImportCSV([]byte(big), nil)
	assert.ErrorContains(t, err, "larger than")
}

func TestImportTemplateParses(t *testing.T) {
	p, err := ParseImportCSV(ImportTemplateCSV(), nil)
	require.NoError(t, err)
	assert.Empty(t, p.Warnings)
	require.Len(t, p.Rows, 2)
	for _, r := range p.Rows {
		assert.NoError(t, r.Err)
	}
}

func TestValidateKeyRules(t *testing.T) {
	assert.NoError(t, (&ShortURL{Target: "https://a.example", Key: "Spring-Sale_2027"}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example", Key: "has space"}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example", Key: "a/b"}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example", Key: strings.Repeat("k", MaxKeyLen+1)}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example/" + strings.Repeat("p", MaxTargetLen)}).Validate())
}
