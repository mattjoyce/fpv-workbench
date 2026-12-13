package wire

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func bitsOf(t *testing.T, s string) float64 {
	t.Helper()
	u, err := strconv.ParseUint(s, 16, 64)
	if err != nil {
		t.Fatal(err)
	}
	return math.Float64frombits(u)
}

func table(t *testing.T, name string) [][]string {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var rows [][]string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if line := sc.Text(); !strings.HasPrefix(line, "#") && line != "" {
			rows = append(rows, strings.Split(line, "\t"))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

// Fixed is spelled as Python's repr of round(x, n), on every case CPython
// gave: ties, floats an integer apart, exponent forms, negative zero.
func TestFixedSpellsAsPythonsReprOfRound(t *testing.T) {
	t.Parallel()
	rows := table(t, "spell.tsv")
	if len(rows) < 400 {
		t.Fatal(len(rows))
	}
	for _, r := range rows {
		scale, _ := strconv.Atoi(r[1])
		x := bitsOf(t, r[0])
		if got := Fixed(x, scale).String(); got != r[2] {
			t.Errorf("Fixed(%v, %d) = %s, Python says %s", x, scale, got, r[2])
		}
	}
}

// The five cases the review found math.Round differs on, in three of five.
func TestRoundIsPythonsAndMathRoundIsNot(t *testing.T) {
	t.Parallel()
	cases := []struct {
		x     float64
		scale int
		want  float64
	}{{2.675, 2, 2.67}, {4.35, 1, 4.3}, {0.125, 2, 0.12}, {0.5, 0, 0}, {2.5, 0, 2}}
	differ := 0
	scaleBy := func(n int) float64 { return math.Pow10(n) }
	for _, c := range cases {
		if got := Round(c.x, c.scale); got != c.want {
			t.Errorf("Round(%v, %d) = %v, want %v", c.x, c.scale, got, c.want)
		}
		if math.Round(c.x*scaleBy(c.scale))/scaleBy(c.scale) != c.want {
			differ++
		}
	}
	if differ == 0 {
		t.Fatal("math.Round agrees on every case, so the test no longer shows why Round is not it")
	}
}

func TestExponentFormsAndWholeNumbers(t *testing.T) {
	t.Parallel()
	for in, want := range map[float64]string{
		5: "5.0", -87: "-87.0", 0.1: "0.1", 0.0001: "0.0001", 0.00001: "1e-05", 1e16: "1e+16", 1e15: "1000000000000000.0",
		1.5e-7: "1.5e-07", 123456.789: "123456.789", 0: "0.0", math.Copysign(0, -1): "0.0", 1e22: "1e+22",
	} {
		if got := Exact(in).String(); got != want {
			t.Errorf("Exact(%v) = %s, want %s", in, got, want)
		}
	}
}

func TestIntegersHaveOneSpelling(t *testing.T) {
	t.Parallel()
	if Int(-3).String() != "-3" || Int(0).String() != "0" {
		t.Fatal(Int(-3), Int(0))
	}
}

type probe struct {
	A Num `json:"a,omitzero"`
	B Num `json:"b,omitzero"`
	C Num `json:"c,omitzero"`
}

func TestNumberInAPayloadIsItsSpellingAndAbsentWhenZero(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(probe{A: Fixed(325, 0), C: Int(7)})
	if err != nil || string(b) != `{"a":325.0,"c":7}` {
		t.Fatal(string(b), err)
	}
}

func TestANumberWithNoSpellingStopsTheEncoding(t *testing.T) {
	t.Parallel()
	for _, n := range []Num{Fixed(math.NaN(), 1), Exact(math.Inf(1))} {
		if _, err := json.Marshal(probe{A: n}); err == nil {
			t.Fatal("encoded a number that has no JSON spelling")
		}
	}
}

// FSum, Sum and Mean agree with CPython's math.fsum, sum and statistics.fmean to
// the bit.
func TestSumsAreBitIdenticalToCPython(t *testing.T) {
	t.Parallel()
	for i, r := range table(t, "sums.tsv") {
		var xs []float64
		for _, h := range strings.Split(r[0], ",") {
			xs = append(xs, bitsOf(t, h))
		}
		if got, want := math.Float64bits(FSum(xs)), math.Float64bits(bitsOf(t, r[1])); got != want {
			t.Errorf("row %d: FSum %016x, math.fsum %016x", i, got, want)
		}
		if got, want := math.Float64bits(Mean(xs)), math.Float64bits(bitsOf(t, r[3])); got != want {
			t.Errorf("row %d: Mean %016x, fmean %016x", i, got, want)
		}
		if got, want := math.Float64bits(Sum(xs)), math.Float64bits(bitsOf(t, r[2])); got != want {
			t.Errorf("row %d: Sum %016x, sum %016x", i, got, want)
		}
	}
}

// Anam's canonical form: keys by byte order, no whitespace, strings without
// HTML escaping, numbers as written.
func TestCanonicalKeepsNumbersAsWrittenAndSortsKeys(t *testing.T) {
	t.Parallel()
	in := " {\"b\": [1.50, 5.0, 5, 1e+16], \"a\": {\"z\": \"<&>é\", \"y\": null, \"x\": true}} "
	got, err := Canonical([]byte(in))
	want := `{"a":{"x":true,"y":null,"z":"<&>é"},"b":[1.50,5.0,5,1e+16]}`
	if err != nil || string(got) != want {
		t.Fatal(string(got), err)
	}
}

func TestSpellingChangesTheHash(t *testing.T) {
	t.Parallel()
	a, _ := Hash([]byte(`{"x":5.0}`))
	b, _ := Hash([]byte(`{"x":5}`))
	c, _ := Hash([]byte(`{ "x" : 5.0 }`))
	if a == b || a != c || !strings.HasPrefix(a, "sha256:") || len(a) != 7+64 {
		t.Fatal(a, b, c)
	}
}

func TestCanonicalRefusesWhatIsNotOneJSONValue(t *testing.T) {
	t.Parallel()
	for _, in := range []string{``, `{`, `{} {}`, `nope`} {
		if _, err := Canonical([]byte(in)); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}

// Payload structs hold no float: a float would be spelled by the JSON encoder,
// not by this package (review H1). The check is a reflection over any struct a
// caller hands in, and the proposal's own payload types run it too.
func TestNoFloatFieldIn(t *testing.T) {
	t.Parallel()
	if err := NoFloats(reflect.TypeOf(probe{})); err != nil {
		t.Fatal(err)
	}
	type bad struct {
		Inner struct{ F []map[string]float32 }
	}
	if NoFloats(reflect.TypeOf(bad{})) == nil {
		t.Fatal("a float32 nested in a slice of maps was not found")
	}
}
