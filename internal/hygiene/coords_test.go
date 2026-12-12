package hygiene

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The coordinates below are invented, most of them at sea.
func TestCoordinatesPattern(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line string
		rule string // "" for no hit
	}{
		{"-12.3456 123.4567", "pair"},
		{"-12.3456, 123.4567", "pair"},
		{"[123.4567,-12.3456]", "pair"},                           // GeoJSON, longitude first
		{"2026-01-02,10:00:00.100,-12.34567 123.45678,5", "pair"}, // an EdgeTX GPS cell
		{"at -12.34567;123.4567 here", "pair"},
		{`{"lat": -12.3456, "speed": 3}`, "keyed"},
		{`"Longitude":"123.45678"`, "keyed"},
		{"lng=12.34567", "keyed"},
		{`latitude: 45.12345`, "keyed"},
		// Not coordinates.
		{"-12.345 123.456", ""},             // three decimals
		{"3.6912,4.1501,0.1234", ""},        // a row of trace values
		{"t,vbat,cur\n1,3.6912,4.1501", ""}, // two values in a longer row
		{"0.1234 0.5678", ""},               // both under 10
		{"1,3.6912,4.1501", ""},             // a voltage and a current
		{"1000,-12.3456,123.4567", "pair"},  // a GPS row: time, latitude, longitude
		{"05:37:33.4300 12.3456", ""},       // a time
		{"version 1.2.34567 12.3456", ""},   // a version
		{"1.2345e-05 12.3456", ""},          // an exponent
		{"x12.3456 123.4567", ""},           // part of a word
		{"12.3456 - 123.4567", ""},          // not a list separator
		{"12.3456,, 123.4567", ""},          // two separators
		{"95.1234 181.1234", ""},            // out of range
		{`"flat": 12.3456`, ""},             // not a key
		{`"lat": 123.4567`, ""},             // a latitude past 90
		{"sha256 48f9da6385668fe92fd4ac33df14dd6c", ""},
		// Labels where the text has them.
		{`{"lat":-12.3456,"lon":123.4567}`, "keyed"},                                    // compact JSON
		{`{"lng":123.4567}`, "keyed"},                                                   // compact JSON, one key
		{"lat,lon,altitude\n-12.3456,123.4567,234.5678", "column"},                      // a run of three, labelled
		{"Latitude;Longitude\n-12.3456;123.4567", "column"},                             // another separator
		{"GPS_Lat(deg)\tGPS_Lon(deg)\n-12.3456\t123.4567", "column"},                    // tabs, and names with units
		{"time,lat\n1,-12.3456\n2,-12.3457", "column"},                                  // one axis is enough
		{"vbat,current\n16.8123,12.4567", ""},                                           // a voltage and a current
		{"t,vbat,cur,rpm\n1,16.8123,12.4567,3", ""},                                     // the same inside a longer row
		{"Date,Time,GPS,Alt(m)\n2026-01-02,10:00:00.100,-12.34567 123.45678,5", "pair"}, // an EdgeTX GPS cell
		{"a,b\n1,2\nthe end\n-12.3456 123.4567", "pair"},                                // a line that is not a row ends the table
		{"voltage,current\n16.8123,12.4567\nlat,lon\n-12.3456,123.4567", "column"},      // a second header of the same width
		{"lat,lon\n-12.3456,123.4567\nvoltage,current\n16.8123,12.4567", "column"},      // and back
		{"16.8123,12.4567", "pair"},                                                     // unlabelled, so it may be a place
		{"lat,flat\n1,12.3456", ""},                                                     // flat is not a key
		{"lat,lon\n123.4567,-12.3456", "column"},                                        // the longitude is in range
		{"lat,n\n123.4567,1", ""},                                                       // a latitude past 90
		{"2026-12-12T05:37:33.43+11:00", ""},
	} {
		hits := Coordinates([]byte(tc.line))
		got := ""
		if len(hits) > 0 {
			got = hits[0].Rule
		}
		if got != tc.rule {
			t.Errorf("%q: rule %q, want %q", tc.line, got, tc.rule)
		}
	}
}

func TestCoordinatesNamesTheLine(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 2<<20) // a line past any scanner's buffer stops nothing
	hits := Coordinates([]byte("a\n" + long + "\n-12.3456 123.4567\n"))
	if len(hits) != 1 || hits[0] != (Hit{3, "pair"}) {
		t.Fatal(hits)
	}
}

// TestNoCoordinatesInTestdata is Matt's decision 1a: the gate fails on
// coordinate-shaped numbers under any testdata directory. It reads every file
// below a directory named testdata, gunzips a .gz first, and skips a file that
// is binary (a NUL in its first 8 KiB), which no text pattern can read. A
// directory the go tool ignores (a name starting with . or _) is skipped, as is
// the module cache. A hit names the file, the line and the rule, never the
// numbers.
func TestNoCoordinatesInTestdata(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	dirs := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && (strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_")) {
			return fs.SkipDir
		}
		if d.Name() != "testdata" {
			return nil
		}
		dirs++
		return filepath.WalkDir(path, func(file string, f fs.DirEntry, err error) error {
			if err != nil || f.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(root, file)
			hits, err := scanFile(file)
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			for _, h := range hits {
				t.Errorf("%s line %d: coordinate-shaped numbers (%s rule); testdata must not hold a place (decision 1a)", rel, h.Line, h.Rule)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if dirs == 0 {
		t.Fatal("found no testdata directory; the walk is not looking where it should")
	}
}

// moduleRoot is the directory that holds go.mod, above the test's directory.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test")
		}
		dir = parent
	}
}

// maxFile bounds what is read of one testdata file, gunzipped.
const maxFile = 64 << 20

func scanFile(path string) ([]Hit, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(path, ".gz") {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		data, err = io.ReadAll(io.LimitReader(zr, maxFile+1))
		if err = errors.Join(err, zr.Close()); err != nil {
			return nil, err
		}
		if len(data) > maxFile {
			return nil, errors.New("larger than 64 MiB gunzipped")
		}
	}
	if bytes.IndexByte(data[:min(len(data), 8<<10)], 0) >= 0 {
		return nil, nil // binary
	}
	return Coordinates(data), nil
}

func TestScanFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.json")
	if err := os.WriteFile(plain, []byte(`{"lon": 123.45678}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write([]byte("ok\n-12.3456 123.4567\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	packed := filepath.Join(dir, "rows.csv.gz")
	binary := filepath.Join(dir, "log.bbl")
	for path, data := range map[string][]byte{packed: gz.Bytes(), binary: []byte("H\x00\x01 -12.3456 123.4567\n")} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string][]Hit{plain: {{1, "keyed"}}, packed: {{2, "pair"}}, binary: nil} {
		got, err := scanFile(path)
		if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v %v, want %v", filepath.Base(path), got, err, want)
		}
	}
}
