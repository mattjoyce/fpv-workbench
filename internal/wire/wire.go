// Package wire is the one place a number or a payload takes the form Anam
// stores. Anam decides that a resend is unchanged by the SHA-256 of a canonical
// JSON form that sorts keys and drops whitespace but keeps every number as the
// lexeme it was written in, so `5.0` and `5` are two different facts. The
// submitter, anam_submit.py, reads each line with Python and sends it again with
// Python, so a number reaches Anam spelled as Python's repr, whatever the file
// said. This package spells every number that way, once, at the boundary, and
// rounds as Python's round does, so a fact the Python producer already sent is
// the same fact when this one sends it again.
//
// The rule is the review's recommendation for open question 1 of rung 3.3,
// which Matt took on 2026-12-13.
package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// Num is a number in a payload, spelled once. It is the only type a payload
// uses for a number: a plain float64 in a payload would be spelled by the JSON
// encoder, which writes 5 where Python writes 5.0. The zero Num is absent, so
// `omitzero` leaves it out. A Num is made by Int, Fixed or Exact and by nothing
// else.
type Num struct {
	s   string
	bad error
}

// IsZero says the number is absent.
func (n Num) IsZero() bool { return n.s == "" && n.bad == nil }

// String is the spelling.
func (n Num) String() string { return n.s }

// MarshalJSON writes the spelling. A number made from NaN or an infinity cannot
// be written, and says so here, where the whole payload is encoded, not at each
// field.
func (n Num) MarshalJSON() ([]byte, error) {
	if n.bad != nil {
		return nil, n.bad
	}
	if n.s == "" {
		return nil, errors.New("wire: an absent number was written")
	}
	return []byte(n.s), nil
}

// Int is an integer field, which Python writes without a point.
func Int(n int64) Num { return Num{s: strconv.FormatInt(n, 10)} }

// Fixed is a measured value, rounded once to scale decimals as Python's
// round(x, scale) rounds it, and spelled as Python's repr of the result. A scale
// of 0 gives a float, as Python's round(x, 0) does, so 325 is written 325.0.
func Fixed(x float64, scale int) Num { return Exact(Round(x, scale)) }

// Exact is a float that is spelled as Python's repr and not rounded, for a
// value read from a text that already had its precision, such as a CSV cell.
func Exact(x float64) Num {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return Num{bad: fmt.Errorf("wire: %v has no JSON spelling", x)}
	}
	return Num{s: Repr(x)}
}

// Round is Python's round(x, scale) for a float. The decimal string of the exact
// binary value, rounded half to even, is integer arithmetic in strconv and the
// same on every machine. math.Round(x*10^n)/10^n is not the same: it rounds the
// product, which has already lost the digits that decide a tie.
func Round(x float64, scale int) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	f, err := strconv.ParseFloat(strconv.FormatFloat(x, 'f', scale, 64), 64)
	if err != nil {
		return x
	}
	return f
}

// Repr is Python's repr of a float: the shortest digits that read back to the
// same float, always with a point or an exponent, in exponent form only when the
// decimal point falls at or before four places left of the first digit or after
// the sixteenth. A negative zero is spelled 0.0, since the facts hold none.
func Repr(f float64) string {
	if f == 0 {
		return "0.0"
	}
	e := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	mant, exps, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(exps)
	decpt := exp + 1 // the point sits after this many digits
	var b strings.Builder
	if f < 0 {
		b.WriteByte('-')
	}
	switch {
	case decpt > 16 || decpt <= -4:
		b.WriteString(digits[:1])
		if len(digits) > 1 {
			b.WriteString("." + digits[1:])
		}
		sign := "+"
		if exp < 0 {
			sign = "-"
		}
		fmt.Fprintf(&b, "e%s%02d", sign, abs(exp))
	case decpt <= 0:
		b.WriteString("0." + strings.Repeat("0", -decpt) + digits)
	case decpt >= len(digits):
		b.WriteString(digits + strings.Repeat("0", decpt-len(digits)) + ".0")
	default:
		b.WriteString(digits[:decpt] + "." + digits[decpt:])
	}
	return b.String()
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// FSum is the exactly rounded sum of xs, as Python's math.fsum, which
// statistics.fmean divides by the count. It does not depend on the order of xs
// and no fused multiply-add can change it.
func FSum(xs []float64) float64 {
	var p []float64
	for _, x := range xs {
		i := 0
		for _, y := range p {
			if math.Abs(x) < math.Abs(y) {
				x, y = y, x
			}
			hi := x + y
			lo := y - (hi - x)
			if lo != 0 {
				p[i] = lo
				i++
			}
			x = hi
		}
		p = append(p[:i], x)
	}
	n := len(p)
	if n == 0 {
		return 0
	}
	n--
	hi := p[n]
	lo := 0.0
	for n > 0 {
		x := hi
		n--
		y := p[n]
		hi = x + y
		lo = y - (hi - x)
		if lo != 0 {
			break
		}
	}
	if n > 0 && (lo < 0 && p[n-1] < 0 || lo > 0 && p[n-1] > 0) {
		y := lo * 2
		x := hi + y
		if y == x-hi {
			hi = x
		}
	}
	return hi
}

// Mean is Python's statistics.fmean: the exactly rounded sum over the count.
func Mean(xs []float64) float64 { return FSum(xs) / float64(len(xs)) }

// Sum is Python's built-in sum over floats, left to right, as CPython 3.12 and
// later add them (Neumaier's compensated sum). A product that is summed is
// converted to float64 by the caller first, so that arm64 does not fuse the
// multiply and the add.
func Sum(xs []float64) float64 {
	var s, c float64
	for _, x := range xs {
		t := s + x
		if math.Abs(s) >= math.Abs(x) {
			c += (s - t) + x
		} else {
			c += (x - t) + s
		}
		s = t
	}
	if c != 0 && !math.IsInf(c, 0) && !math.IsNaN(c) {
		s += c
	}
	return s
}

// Canonical re-encodes a JSON document as Anam does before it hashes it: object
// keys in byte order, no whitespace, strings without HTML escaping, and every
// number as the lexeme it was written in.
func Canonical(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("wire: not JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("wire: more than one JSON value")
	}
	var out bytes.Buffer
	if err := canon(&out, v); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func canon(out *bytes.Buffer, v any) error {
	switch t := v.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(t))
	case json.Number:
		out.WriteString(t.String())
	case string:
		return writeString(out, t)
	case []any:
		out.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := canon(out, e); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeString(out, k); err != nil {
				return err
			}
			out.WriteByte(':')
			if err := canon(out, t[k]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	default:
		return fmt.Errorf("wire: unexpected %T", v)
	}
	return nil
}

func writeString(out *bytes.Buffer, s string) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	out.Truncate(out.Len() - 1) // Encode ends the value with a newline
	return nil
}

// Hash is the content hash Anam keeps for a payload: "sha256:" and the hex
// SHA-256 of its canonical form.
func Hash(payload []byte) (string, error) {
	c, err := Canonical(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(c)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// NoFloats reports the first float32 or float64 reachable from t through
// fields, slices, arrays, maps and pointers. A payload type that passes holds
// every number as a Num.
func NoFloats(t reflect.Type) error { return noFloats(t, t.String(), map[reflect.Type]bool{}) }

func noFloats(t reflect.Type, path string, seen map[reflect.Type]bool) error {
	if seen[t] {
		return nil
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Float32, reflect.Float64:
		return fmt.Errorf("wire: %s is a %s, and a payload number must be a wire.Num", path, t.Kind())
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return noFloats(t.Elem(), path+"[]", seen)
	case reflect.Map:
		if err := noFloats(t.Key(), path+"{key}", seen); err != nil {
			return err
		}
		return noFloats(t.Elem(), path+"{}", seen)
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Type == reflect.TypeOf(Num{}) {
				continue
			}
			if err := noFloats(f.Type, path+"."+f.Name, seen); err != nil {
				return err
			}
		}
	}
	return nil
}
