package shorturl

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Bulk-import limits (see docs/CSV_IMPORT.md). One import is one synchronous request, so the caps keep
// it well inside an API-gateway timeout.
const (
	MaxImportRows  = 1000    // data rows per import (the header and blank lines don't count)
	MaxImportBytes = 1 << 20 // 1 MiB of CSV
)

// ImportColumns are the canonical CSV columns, in template order. Only target is required. They
// mirror the create input of POST /shorturls (campaign takes a campaign name or id instead of an id).
var ImportColumns = []string{"target", "key", "campaign", "validFrom", "validUntil", "totalLimit", "dailyLimit", "hourlyLimit"}

// columnAliases maps a normalized header (lowercase, without spaces, '_' and '-') to its canonical column.
var columnAliases = map[string]string{
	"target": "target", "url": "target", "destination": "target", "longurl": "target", "link": "target",
	"key": "key", "backhalf": "key", "shortcode": "key", "code": "key", "slug": "key", "alias": "key",
	"campaign": "campaign", "campaignid": "campaign", "campaignname": "campaign",
	"validfrom": "validFrom", "start": "validFrom", "starts": "validFrom", "from": "validFrom",
	"validuntil": "validUntil", "end": "validUntil", "expires": "validUntil", "expiry": "validUntil", "until": "validUntil",
	"totallimit": "totalLimit", "limit": "totalLimit", "clicklimit": "totalLimit",
	"dailylimit":  "dailyLimit",
	"hourlylimit": "hourlyLimit",
}

// ImportRow is one data row of an import file. Line is its line number in the file (1 = header), so
// errors point at what the user sees in their editor. Err is a problem found while parsing the row
// (bad date or number); such a row is reported and never created.
type ImportRow struct {
	Line        int
	Target      string
	Key         string
	Campaign    string
	ValidFrom   time.Time
	ValidUntil  time.Time
	TotalLimit  int
	DailyLimit  int
	HourlyLimit int
	Err         error
}

// ParsedImport is a parsed import file: its rows plus file-level warnings (ignored columns…).
type ParsedImport struct {
	Rows     []ImportRow
	Warnings []string
}

// ErrImportFile is a problem with the file as a whole (no target column, too many rows, not CSV…).
var ErrImportFile = errors.New("invalid import file")

// ParseImportCSV parses an import file: UTF-8 with or without a BOM, comma-, semicolon- or tab-
// separated (sniffed from the header line), RFC 4180 quoting. The header names the columns, matched
// case-insensitively in any order; unknown columns are ignored with a warning. A file whose first line
// is a URL is a headerless list: one URL per line, the whole line (a comma is legal in a URL), or
// "target<TAB>key" when pasted from two spreadsheet columns. Dates without a zone are read in loc (UTC
// when nil).
//
// A comma inside an unquoted URL splits it into cells. That is caught where it can be: a row with more
// cells than the header is an error, a key cell holding URL characters is an error that says why, and
// a destination ending in a number followed by a number-like cell is warned about (it may be valid).
func ParseImportCSV(data []byte, loc *time.Location) (*ParsedImport, error) {
	if len(data) > MaxImportBytes {
		return nil, fmt.Errorf("%w: the file is larger than %d KiB", ErrImportFile, MaxImportBytes/1024)
	}
	if loc == nil {
		loc = time.UTC
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: the file is empty", ErrImportFile)
	}

	if first := firstLine(data); looksLikeURL(unquote(first)) {
		return parseURLList(data)
	}

	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = sniffDelimiter(data)
	r.FieldsPerRecord = -1 // ragged rows are fine: missing trailing cells are empty
	r.LazyQuotes = true    // a stray quote inside a field is kept, not a fatal error
	r.TrimLeadingSpace = true

	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImportFile, err)
	}
	out := &ParsedImport{}
	cols, err := mapHeader(header, out)
	if err != nil {
		return nil, err
	}

	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrImportFile, err)
		}
		if blank(rec) {
			continue
		}
		if len(out.Rows) >= MaxImportRows {
			return nil, fmt.Errorf("%w: more than %d rows; split the file", ErrImportFile, MaxImportRows)
		}
		line, _ := r.FieldPos(0)
		row := buildRow(rec, cols, line, loc)
		checkSplit(&row, rec, cols, r.Comma, out)
		out.Rows = append(out.Rows, row)
	}
	if len(out.Rows) == 0 {
		return nil, fmt.Errorf("%w: no rows to import", ErrImportFile)
	}
	return out, nil
}

// sniffDelimiter picks the separator from the header line: whichever of ',', ';' and TAB occurs most
// outside quotes (a spreadsheet paste is tab-separated, a European Excel export semicolon-separated).
func sniffDelimiter(data []byte) rune {
	counts := map[rune]int{}
	inQuotes := false
	for _, c := range string(data) {
		if c == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && (c == '\n' || c == '\r') {
			break
		}
		if !inQuotes && (c == ',' || c == ';' || c == '\t') {
			counts[c]++
		}
	}
	best := ','
	for _, c := range []rune{';', '\t'} {
		if counts[c] > counts[best] {
			best = c
		}
	}
	return best
}

func normalizeHeader(h string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '_' || r == '-' {
			return -1
		}
		return unicode.ToLower(r)
	}, h)
}

// mapHeader resolves each header cell to a canonical column ("" = ignored).
func mapHeader(header []string, out *ParsedImport) (cols []string, err error) {
	cols = make([]string, len(header))
	seen := map[string]bool{}
	known := 0
	for i, h := range header {
		name := strings.TrimSpace(h)
		c, ok := columnAliases[normalizeHeader(name)]
		if !ok {
			continue
		}
		if seen[c] {
			return nil, fmt.Errorf("%w: column %q appears more than once", ErrImportFile, c)
		}
		seen[c] = true
		cols[i] = c
		known++
	}
	if !seen["target"] {
		return nil, fmt.Errorf("%w: the required column \"target\" is missing (the first line must be a header)", ErrImportFile)
	}
	for i, h := range header {
		if cols[i] == "" {
			name := strings.TrimSpace(h)
			if name == "" {
				continue // an unnamed (usually trailing, empty) column
			}
			out.Warnings = append(out.Warnings, fmt.Sprintf("column %q is not supported and was ignored", name))
		}
	}
	return cols, nil
}

// quoteHint ends every message about a URL split at a comma.
const quoteHint = "if the destination contains commas, put it in double quotes"

// keyURLChars are characters a key can't hold but the rest of a split URL usually does.
const keyURLChars = "/?#%=&"

// splitTail matches a cell that looks like the continuation of a URL cut at a comma after a number:
// "34.78", "15z", "-0.12" (map coordinates, sizes, ranges).
var splitTail = regexp.MustCompile(`^[-+]?\d+(\.\d+)?[a-zA-Z]{0,2}$`)

// checkSplit catches an unquoted comma that split a destination into cells (comma-separated files
// only): more non-empty cells than the header names is an error; a key that holds URL characters is
// an error saying why; a destination ending in a digit followed by a number-like cell is a warning,
// since "https://a.example/1" with code "2" is a valid row.
func checkSplit(row *ImportRow, rec, cols []string, comma rune, out *ParsedImport) {
	if comma != ',' || row.Err != nil {
		return
	}
	for i := len(cols); i < len(rec); i++ {
		if strings.TrimSpace(rec[i]) != "" {
			row.Err = fmt.Errorf("this row has %d cells but the header names %d; %s", len(rec), len(cols), quoteHint)
			return
		}
	}
	for i, c := range cols {
		if c != "target" || i+1 >= len(rec) {
			continue
		}
		next := strings.TrimSpace(rec[i+1])
		target := strings.TrimSpace(rec[i])
		if cols[i+1] == "key" && strings.ContainsAny(next, keyURLChars) {
			row.Err = fmt.Errorf("key %q looks like the rest of a URL; %s", next, quoteHint)
			return
		}
		if target != "" && next != "" && target[len(target)-1] >= '0' && target[len(target)-1] <= '9' && splitTail.MatchString(next) {
			out.Warnings = append(out.Warnings, fmt.Sprintf("line %d: the destination may have been cut at a comma (%q, then %q); %s", row.Line, target, next, quoteHint))
		}
	}
}

// parseURLList reads a headerless list: each non-blank line is one destination, the whole line —
// commas and semicolons are legal in a URL — except that a TAB (two spreadsheet columns pasted)
// separates the destination from a key. A fully quoted line is unquoted.
func parseURLList(data []byte) (*ParsedImport, error) {
	out := &ParsedImport{}
	for n, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if len(out.Rows) >= MaxImportRows {
			return nil, fmt.Errorf("%w: more than %d rows; split the file", ErrImportFile, MaxImportRows)
		}
		row := ImportRow{Line: n + 1}
		target, key, _ := strings.Cut(line, "\t")
		row.Target = unquote(strings.TrimSpace(target))
		if k, _, _ := strings.Cut(key, "\t"); strings.TrimSpace(k) != "" {
			row.Key = unquote(strings.TrimSpace(k))
		}
		out.Rows = append(out.Rows, row)
	}
	if len(out.Rows) == 0 {
		return nil, fmt.Errorf("%w: no rows to import", ErrImportFile)
	}
	return out, nil
}

// firstLine returns the first non-blank line of data.
func firstLine(data []byte) string {
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// unquote strips one pair of surrounding double quotes and undoes "" escapes.
func unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	return s
}

func looksLikeURL(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func blank(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

func buildRow(rec, cols []string, line int, loc *time.Location) ImportRow {
	row := ImportRow{Line: line}
	var errs []string
	for i, c := range cols {
		if c == "" || i >= len(rec) {
			continue
		}
		v := strings.TrimSpace(rec[i])
		if v == "" {
			continue
		}
		var err error
		switch c {
		case "target":
			row.Target = v
		case "key":
			row.Key = v
		case "campaign":
			row.Campaign = v
		case "validFrom":
			row.ValidFrom, err = parseImportTime(v, loc, false)
		case "validUntil":
			row.ValidUntil, err = parseImportTime(v, loc, true)
		case "totalLimit":
			row.TotalLimit, err = parseLimit(v)
		case "dailyLimit":
			row.DailyLimit, err = parseLimit(v)
		case "hourlyLimit":
			row.HourlyLimit, err = parseLimit(v)
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", c, err))
		}
	}
	if len(errs) > 0 {
		row.Err = errors.New(strings.Join(errs, "; "))
	}
	return row
}

var importTimeLayouts = []string{
	"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04",
}

// parseImportTime accepts RFC 3339 (with a zone) or an ISO-like date / date-time read in loc. A date
// without a time is the start of that day, or with endOfDay (validUntil) its last second: "validUntil
// 2027-03-31" means through March 31, not until it begins.
func parseImportTime(s string, loc *time.Location, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, loc); err == nil {
		if endOfDay {
			t = time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, loc)
		}
		return t.UTC(), nil
	}
	for _, l := range importTimeLayouts {
		if t, err := time.ParseInLocation(l, s, loc); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date (use YYYY-MM-DD, YYYY-MM-DD HH:MM or RFC 3339)", s)
}

// parseLimit reads a click limit: a whole number ≥ 0 (0 or empty = unlimited).
func parseLimit(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 1<<31-1 {
		return 0, fmt.Errorf("%q is not a whole number ≥ 0", s)
	}
	return n, nil
}

// ImportTemplateCSV is the downloadable template: every column, with example rows — one with a comma
// in its destination, which the CSV writer quotes (the way to write such a URL by hand too).
func ImportTemplateCSV() []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write(ImportColumns)
	_ = w.Write([]string{"https://example.com/spring-sale", "spring-sale", "", "2027-03-01", "2027-03-31 23:59", "", "", ""})
	_ = w.Write([]string{"https://example.com/blog/hello-world", "", "", "", "", "1000", "100", "10"})
	_ = w.Write([]string{"https://www.google.com/maps/@32.0853,34.7818,15z", "office-map", "", "", "", "", "", ""})
	w.Flush()
	return b.Bytes()
}
