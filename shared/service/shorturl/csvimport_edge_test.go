package shorturl

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Spreadsheet exports in the wild: quoted header cells (a delimiter inside one must not sway the
// sniffing), blank and separator-only lines, an unnamed trailing column, a BOM before a headerless list.
func TestParseImportCSVEdgeFiles(t *testing.T) {
	// semicolons win although the quoted header cell holds commas; its column is warned and ignored
	p, err := ParseImportCSV([]byte("\"Notes, misc, more\";\"Target\";\"Key\"\nhello, world;https://a.example/;ka\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 1)
	assert.Equal(t, "https://a.example/", p.Rows[0].Target)
	assert.Equal(t, "ka", p.Rows[0].Key)
	assert.Equal(t, []string{`column "Notes, misc, more" is not supported and was ignored`}, p.Warnings)

	// a trailing unnamed column (Excel's stray separator) is not warned about; lines with only
	// separators or whitespace are skipped and the line numbers still match the file
	p, err = ParseImportCSV([]byte("target,key,\n,,\nhttps://a.example/,k1,\n   ,  ,\n\nhttps://b.example/,k2,\n"), nil)
	require.NoError(t, err)
	assert.Empty(t, p.Warnings)
	require.Len(t, p.Rows, 2)
	assert.Equal(t, 3, p.Rows[0].Line)
	assert.Equal(t, 6, p.Rows[1].Line)

	// a BOM before a headerless list; a wide headerless file reads target and key only, with a warning
	p, err = ParseImportCSV([]byte("\xef\xbb\xbfhttps://a.example/,k1,extra1,extra2\nhttps://b.example/\n"), nil)
	require.NoError(t, err)
	require.Len(t, p.Rows, 2)
	assert.Equal(t, ImportRow{Line: 1, Target: "https://a.example/", Key: "k1"}, p.Rows[0])
	assert.Equal(t, ImportRow{Line: 2, Target: "https://b.example/"}, p.Rows[1])
	require.Len(t, p.Warnings, 1)
	assert.Contains(t, p.Warnings[0], "2 more ignored")

	// header only, only blank rows, only a BOM: nothing to import
	for _, in := range []string{"target,key\n", "target\n,\n  \n", "\xef\xbb\xbf  \n"} {
		_, err := ParseImportCSV([]byte(in), nil)
		assert.ErrorIs(t, err, ErrImportFile, "%q", in)
	}

	// a first line that is neither a header nor a URL
	_, err = ParseImportCSV([]byte("hello,world\nhttps://a.example/,k\n"), nil)
	require.ErrorIs(t, err, ErrImportFile)
	assert.True(t, strings.Contains(err.Error(), "target"), err.Error())
}
