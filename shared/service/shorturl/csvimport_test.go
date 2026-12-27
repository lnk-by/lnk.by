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
	assert.Equal(t, time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC), r.ValidUntil, "a date-only validUntil lasts through that day")
	assert.Equal(t, []string{`column "Title" is not supported and was ignored`, `column "tags" is not supported and was ignored`}, p.Warnings)

	// missing target column / duplicated column
	_, err = ParseImportCSV([]byte("key,campaign\nk,c\n"), nil)
	assert.ErrorIs(t, err, ErrImportFile)
	assert.ErrorContains(t, err, `"target" is missing`)
	_, err = ParseImportCSV([]byte("url,target\nhttps://a.example,https://b.example\n"), nil)
	assert.ErrorContains(t, err, "more than once")
}

func TestParseImportCSVHeaderless(t *testing.T) {
	// a comma doesn't split a headerless line (it's legal in a URL); a TAB adds a key
	p, err := ParseImportCSV([]byte("https://a.example/\nhttps://b.example/,bee\nhttps://c.example/\tcee\n\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 3)
	assert.Equal(t, ImportRow{Line: 1, Target: "https://a.example/"}, p.Rows[0])
	assert.Equal(t, ImportRow{Line: 2, Target: "https://b.example/,bee"}, p.Rows[1])
	assert.Equal(t, ImportRow{Line: 3, Target: "https://c.example/", Key: "cee"}, p.Rows[2])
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

// A date-only validFrom is the start of the day and a date-only validUntil its last second, both in the
// given zone (the web app sends the browser's); a time or an explicit zone is taken as written.
func TestParseImportCSVDateOnlyBounds(t *testing.T) {
	jerusalem, err := time.LoadLocation("Asia/Jerusalem")
	require.NoError(t, err)
	p, err := ParseImportCSV([]byte("target,validFrom,validUntil\n"+
		"https://a.example/,2027-03-01,2027-03-31\n"+ // date only: whole days, Jerusalem time (UTC+2, then UTC+3 from 26 March)
		"https://b.example/,2027-03-01 09:00,2027-03-31 12:00\n"+ // a time: as written
		"https://c.example/,2027-03-01T00:00:00Z,2027-03-31T00:00:00Z\n"), jerusalem) // a zone: as written
	require.NoError(t, err)
	require.Len(t, p.Rows, 3)
	for _, r := range p.Rows {
		require.NoError(t, r.Err)
	}
	assert.Equal(t, time.Date(2027, 3, 1, 0, 0, 0, 0, jerusalem).UTC(), p.Rows[0].ValidFrom)
	assert.Equal(t, time.Date(2027, 3, 31, 23, 59, 59, 0, jerusalem).UTC(), p.Rows[0].ValidUntil)
	assert.Equal(t, time.Date(2027, 3, 31, 20, 59, 59, 0, time.UTC), p.Rows[0].ValidUntil, "summer time already applies on 31 March")
	assert.Equal(t, time.Date(2027, 3, 1, 7, 0, 0, 0, time.UTC), p.Rows[1].ValidFrom)
	assert.Equal(t, time.Date(2027, 3, 31, 9, 0, 0, 0, time.UTC), p.Rows[1].ValidUntil)
	assert.Equal(t, time.Date(2027, 3, 31, 0, 0, 0, 0, time.UTC), p.Rows[2].ValidUntil)

	// the same day as both bounds is a valid one-day window
	p, err = ParseImportCSV([]byte("target,validFrom,validUntil\nhttps://a.example/,2027-03-31,2027-03-31\n"), nil)
	require.NoError(t, err)
	assert.True(t, p.Rows[0].ValidUntil.After(p.Rows[0].ValidFrom))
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
	require.Len(t, p.Rows, 3)
	for _, r := range p.Rows {
		assert.NoError(t, r.Err)
	}
	assert.Equal(t, "https://www.google.com/maps/@32.0853,34.7818,15z", p.Rows[2].Target, "a quoted comma stays in the URL")
	assert.Contains(t, string(ImportTemplateCSV()), `"https://www.google.com/maps/@32.0853,34.7818,15z"`)
}

// A comma is legal in a URL. Quoted, it stays in the destination; unquoted, it splits the URL into
// cells, which is caught where possible (docs/CSV_IMPORT.md).
func TestParseImportCSVCommaInURL(t *testing.T) {
	const maps = "https://maps.example/@32.07,34.78,15z"

	// quoted: the whole URL, no error, no warning
	p, err := ParseImportCSV([]byte("target,key\n\""+maps+"\",office\n"), nil)
	require.NoError(t, err)
	assert.Equal(t, maps, p.Rows[0].Target)
	assert.Equal(t, "office", p.Rows[0].Key)
	assert.NoError(t, p.Rows[0].Err)
	assert.Empty(t, p.Warnings)

	// unquoted, more cells than the header: a row error, the other rows unaffected
	p, err = ParseImportCSV([]byte("key,target\noffice,"+maps+"\nok,https://a.example/\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 2)
	require.Error(t, p.Rows[0].Err)
	assert.Contains(t, p.Rows[0].Err.Error(), "double quotes")
	assert.NoError(t, p.Rows[1].Err)

	// trailing empty cells (Excel's stray separators) are not "more cells"
	p, err = ParseImportCSV([]byte("target,key\nhttps://a.example/,k,,\n"), nil)
	require.NoError(t, err)
	assert.NoError(t, p.Rows[0].Err)

	// unquoted, the rest of the URL landed in the key: an error that says why
	p, err = ParseImportCSV([]byte("target,key\nhttps://cdn.example/w_400,h_300/img.jpg\n"), nil)
	require.NoError(t, err)
	require.Error(t, p.Rows[0].Err)
	assert.Contains(t, p.Rows[0].Err.Error(), "rest of a URL")

	// unquoted, a number after a number: possibly valid, so a warning naming the line
	p, err = ParseImportCSV([]byte("target,key\nhttps://a.example/x,k\nhttps://maps.example/@32.07,34.78\n"), nil)
	require.NoError(t, err)
	assert.NoError(t, p.Rows[1].Err)
	require.Len(t, p.Warnings, 1)
	assert.Contains(t, p.Warnings[0], "line 3")

	// none of this applies to semicolon- or tab-separated files: the comma is just part of the URL
	p, err = ParseImportCSV([]byte("target;key\n"+maps+";office\n"), nil)
	require.NoError(t, err)
	assert.Equal(t, maps, p.Rows[0].Target)
	assert.NoError(t, p.Rows[0].Err)
	assert.Empty(t, p.Warnings)
}

// A headerless list is one URL per line, the whole line; a TAB (two pasted spreadsheet columns) adds a key.
func TestParseImportCSVURLList(t *testing.T) {
	p, err := ParseImportCSV([]byte("https://maps.example/@32.07,34.78,15z\r\n\n\"https://a.example/a,b\"\nhttps://b.example/;x=1\tmykey\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 3)
	assert.Equal(t, ImportRow{Line: 1, Target: "https://maps.example/@32.07,34.78,15z"}, p.Rows[0])
	assert.Equal(t, ImportRow{Line: 3, Target: "https://a.example/a,b"}, p.Rows[1])
	assert.Equal(t, ImportRow{Line: 4, Target: "https://b.example/;x=1", Key: "mykey"}, p.Rows[2])
	assert.Empty(t, p.Warnings)
}

func TestValidateKeyRules(t *testing.T) {
	assert.NoError(t, (&ShortURL{Target: "https://a.example", Key: "Spring-Sale_2027"}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example", Key: "has space"}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example", Key: "a/b"}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example", Key: strings.Repeat("k", MaxKeyLen+1)}).Validate())
	assert.Error(t, (&ShortURL{Target: "https://a.example/" + strings.Repeat("p", MaxTargetLen)}).Validate())
}
