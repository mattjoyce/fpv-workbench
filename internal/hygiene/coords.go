// Package hygiene holds checks on the repository itself, run as tests so the
// quality gate runs them. The first is Matt's decision 1a (2026-12-12): no file
// under a testdata directory may hold coordinate-shaped numbers.
package hygiene

import (
	"bytes"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// A precise number has an optional minus, one to three digits, a point and four
// or more decimals: -33.8123 or 151.2093. Four decimals is about 11 m, finer
// than any place name and coarse enough that real data is rarely written with
// fewer.
var precise = regexp.MustCompile(`-?\d{1,3}\.\d{4,}`)

// A key names a latitude or a longitude: lat, latitude, lon, lng or longitude,
// in any case, followed by an optional quote, then : or =.
var keyed = regexp.MustCompile(`(?i)(lat|latitude|lon|lng|longitude)["']?\s*[:=]\s*["']?(-?\d{1,3}\.\d{4,})`)

// Hit is one coordinate-shaped finding. It never carries the numbers, so a
// report of it does not repeat the place it found.
type Hit struct {
	Line int
	Rule string // "keyed", "column" or "pair"
}

// Coordinates returns each line of text that holds a coordinate-shaped
// number. Labels are used where the text has them, and a guess only where it
// has none:
//
//   - keyed, on any line: a precise number after a latitude or longitude key,
//     within the range of that key (90 for a latitude, 180 for a longitude),
//     as in "lat": -33.8123, {"lon":151.2093} or lon=151.2093.
//   - column, in a table under a header row: a precise number in a column
//     whose header names a latitude or a longitude, within that range. A
//     header row is a line of two or more names split by commas, semicolons
//     or tabs, each with a letter and none holding a decimal number, and the
//     table is the lines below it with as many fields, up to the next header
//     row. The header is trusted: two precise numbers side by side in columns
//     it names otherwise, such as a voltage and a current, are not a hit. A
//     cell that holds two numbers, as an EdgeTX GPS cell does, is still read
//     by the pair rule.
//   - pair, on a line that no header labels: two precise numbers next to each
//     other, separated only by spaces and at most one comma or semicolon, one
//     within 90 and the other within 180 in either order (GeoJSON puts the
//     longitude first), and at least one of them 10 or more in size. A pair
//     inside a longer run of precise numbers, such as a row of trace values,
//     is not a hit. What is left to trip it by mistake is two adjacent values
//     with four decimals, one between 10 and 180, with no header above them;
//     add a header or round such a column.
//
// A number counts only when no letter, digit, point, colon or underscore
// touches it, so times (05:37:33.4300), versions (1.2.34567), exponents
// (1.2345e-05), hex and identifiers are not numbers. A keyed number may follow
// its key's colon or equals sign directly.
func Coordinates(text []byte) []Hit {
	var hits []Hit
	var t *table
	for i, raw := range bytes.Split(text, []byte{'\n'}) {
		line := strings.TrimSuffix(string(raw), "\r")
		if keyedHit(line) {
			hits = append(hits, Hit{i + 1, "keyed"})
			continue
		}
		// Any row of names is a header, a new one when a table is open, so a
		// second section of the same width is read by its own labels.
		if h := header(line); h != nil {
			t = h
			continue
		}
		if t != nil && !t.holds(line) {
			t = nil
		}
		rule := ""
		if t != nil {
			rule = t.check(line)
		} else if pairHit(line) {
			rule = "pair"
		}
		if rule != "" {
			hits = append(hits, Hit{i + 1, rule})
		}
	}
	return hits
}

// table is a header row's columns: the separator, how many fields a row has,
// and the limit of each column that names a latitude (90) or a longitude (180).
type table struct {
	sep    rune
	fields int
	limits map[int]float64
}

// decimal finds a number with a fractional part, which no header name holds.
var decimal = regexp.MustCompile(`\d\.\d`)

// header reads line as a header row, or returns nil when it is not one: two
// or more fields, each a name with a letter in it, none holding a decimal.
func header(line string) *table {
	var best *table
	var names []string
	for _, sep := range []rune{',', ';', '\t'} {
		f := split(line, sep)
		if len(f) >= 2 && (best == nil || len(f) > best.fields) {
			best, names = &table{sep: sep, fields: len(f)}, f
		}
	}
	if best == nil {
		return nil
	}
	best.limits = map[int]float64{}
	for i, name := range names {
		if name == "" || decimal.MatchString(name) || !strings.ContainsFunc(name, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) {
			return nil
		}
		if _, err := strconv.ParseFloat(name, 64); err == nil {
			return nil
		}
		if limit := axis(name); limit > 0 {
			best.limits[i] = limit
		}
	}
	return best
}

// axis is 90 for a name that says latitude, 180 for one that says longitude,
// and 0 otherwise. It reads the name's words, so GPS_Lat(deg) is a latitude
// and flat is not.
func axis(name string) float64 {
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r < 'a' || r > 'z' })
	for _, w := range words {
		switch w {
		case "lat", "latitude":
			return 90
		case "lon", "lng", "long", "longitude":
			return 180
		}
	}
	return 0
}

// holds reports whether line is a row of the table: as many fields.
func (t *table) holds(line string) bool { return len(split(line, t.sep)) == t.fields }

// check reads one row: a precise number in a latitude or longitude column, or
// a pair inside one cell.
func (t *table) check(line string) string {
	for i, cell := range split(line, t.sep) {
		if limit, ok := t.limits[i]; ok && precise.FindString(cell) == cell {
			if v, err := strconv.ParseFloat(cell, 64); err == nil && math.Abs(v) <= limit {
				return "column"
			}
		}
		if pairHit(cell) {
			return "pair"
		}
	}
	return ""
}

// split cuts a line at sep, outside double quotes, and trims each field of
// spaces and its quotes.
func split(line string, sep rune) []string {
	var fields []string
	var b strings.Builder
	quoted := false
	for _, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
		case r == sep && !quoted:
			fields = append(fields, strings.TrimSpace(b.String()))
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}
	return append(fields, strings.TrimSpace(b.String()))
}

func keyedHit(line string) bool {
	for _, m := range keyed.FindAllStringSubmatchIndex(line, -1) {
		keyStart, numEnd := m[2], m[5]
		if keyStart > 0 && isLetter(line[keyStart-1]) {
			continue // a longer word, such as "flat:" or "salon="
		}
		// The pattern put the key's colon or equals sign right before the
		// number, so only its right side can join it to a longer token.
		if numEnd < len(line) && touching(line[numEnd]) {
			continue
		}
		v, err := strconv.ParseFloat(line[m[4]:numEnd], 64)
		if err != nil {
			continue
		}
		limit := 180.0
		if strings.HasPrefix(strings.ToLower(line[m[2]:m[3]]), "lat") {
			limit = 90
		}
		if math.Abs(v) <= limit {
			return true
		}
	}
	return false
}

type number struct {
	start, end int
	v          float64
}

func pairHit(line string) bool {
	var nums []number
	for _, m := range precise.FindAllStringIndex(line, -1) {
		if !free(line, m[0], m[1]) {
			continue
		}
		v, err := strconv.ParseFloat(line[m[0]:m[1]], 64)
		if err == nil {
			nums = append(nums, number{m[0], m[1], v})
		}
	}
	adjacent := func(a, b number) bool { return separator(line[a.end:b.start]) }
	for i := 0; i+1 < len(nums); i++ {
		a, b := nums[i], nums[i+1]
		if !adjacent(a, b) || !latLon(a.v, b.v) {
			continue
		}
		if i > 0 && adjacent(nums[i-1], a) || i+2 < len(nums) && adjacent(b, nums[i+2]) {
			continue // part of a longer run
		}
		return true
	}
	return false
}

// latLon says whether two values can be a latitude and a longitude, in either
// order, with at least one of them 10 or more in size.
func latLon(a, b float64) bool {
	a, b = math.Abs(a), math.Abs(b)
	if a < 10 && b < 10 {
		return false
	}
	return a <= 90 && b <= 180 || a <= 180 && b <= 90
}

// separator is spaces with at most one comma or semicolon, and not empty.
func separator(s string) bool {
	if s == "" {
		return false
	}
	marks := 0
	for i := range len(s) {
		switch s[i] {
		case ' ', '\t':
		case ',', ';':
			marks++
		default:
			return false
		}
	}
	return marks <= 1
}

// free says nothing that would make it part of a longer token touches the
// number at line[start:end].
func free(line string, start, end int) bool {
	if start > 0 && touching(line[start-1]) {
		return false
	}
	// A minus that the pattern did not take is part of the number's left side.
	if start > 0 && line[start-1] == '-' {
		return false
	}
	return end >= len(line) || !touching(line[end])
}

// touching says whether a character next to a number makes it part of a
// longer token.
func touching(c byte) bool {
	return isLetter(c) || c >= '0' && c <= '9' || c == '.' || c == ':' || c == '_'
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
