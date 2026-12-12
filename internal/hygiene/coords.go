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
	Rule string // "keyed" or "pair"
}

// Coordinates returns each line of text that holds a coordinate-shaped
// number. Two rules, chosen to keep false positives low:
//
//   - keyed: a precise number after a latitude or longitude key, within the
//     range of that key (90 for a latitude, 180 for a longitude), as in
//     "lat": -33.8123 or lon=151.2093.
//   - pair: two precise numbers next to each other, separated only by spaces
//     and at most one comma or semicolon, one within 90 and the other within
//     180 in either order (GeoJSON puts the longitude first), and at least one
//     of them 10 or more in size, which leaves out a voltage beside a current.
//     A pair inside a longer run of precise numbers, such as a row of trace
//     values, is not a hit. What is left to trip it by mistake is two adjacent
//     values with four decimals, one between 10 and 180, in a row that has no
//     third such value; rename or round such a column.
//
// A number counts only when no letter, digit, point, colon or underscore
// touches it, so times (05:37:33.4300), versions (1.2.34567), exponents
// (1.2345e-05), hex and identifiers are not numbers.
func Coordinates(text []byte) []Hit {
	var hits []Hit
	for i, raw := range bytes.Split(text, []byte{'\n'}) {
		line := string(raw)
		switch {
		case keyedHit(line):
			hits = append(hits, Hit{i + 1, "keyed"})
		case pairHit(line):
			hits = append(hits, Hit{i + 1, "pair"})
		}
	}
	return hits
}

func keyedHit(line string) bool {
	for _, m := range keyed.FindAllStringSubmatchIndex(line, -1) {
		keyStart, numStart, numEnd := m[2], m[4], m[5]
		if keyStart > 0 && isLetter(line[keyStart-1]) {
			continue // a longer word, such as "flat:" or "salon="
		}
		if !free(line, numStart, numEnd) {
			continue
		}
		v, err := strconv.ParseFloat(line[numStart:numEnd], 64)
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
	touching := func(c byte) bool { return isLetter(c) || c >= '0' && c <= '9' || c == '.' || c == ':' || c == '_' }
	if start > 0 && touching(line[start-1]) {
		return false
	}
	// A minus that the pattern did not take is part of the number's left side.
	if start > 0 && line[start-1] == '-' {
		return false
	}
	return end >= len(line) || !touching(line[end])
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
