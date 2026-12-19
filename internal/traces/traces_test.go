package traces

import (
	"bytes"
	"compress/gzip"
	"math"
	"reflect"
	"strings"
	"testing"
)

func sample() File {
	return File{Kind: KindBlackbox, Logs: []Log{
		{
			Index: 1, Rows: 3, DurationUs: 2000, Info: map[string]string{"b": "2", "a": "1"}, Notes: []string{"n"},
			Columns: []Column{
				{Name: "time_us", Unit: "us", Type: I64, Data: []int64{1 << 40, 1<<40 + 1000, 1<<40 + 2000}},
				{Name: "vbat", Unit: "V", Type: I32, Decimals: 3, Data: []int64{4150, Missing, 3690}},
				{Name: "mode", Type: I32, Strings: []string{"a", "b"}, Data: []int64{0, 1, 1}},
			},
		},
		{Index: 2, Rows: 0, Columns: []Column{{Name: "time_us", Type: I64, Data: []int64{}}}},
	}}
}

func encode(t *testing.T, f File) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Write(&b, f); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()
	got, err := Read(bytes.NewReader(encode(t, sample())))
	if err != nil {
		t.Fatal(err)
	}
	want := sample()
	want.Schema = Schema
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the file:\n got %+v\nwant %+v", got, want)
	}
	c, ok := got.Logs[0].Column("vbat")
	if !ok || c.Data[1] != Missing {
		t.Fatal("a missing cell did not survive")
	}
}

func TestSameInputSameBytes(t *testing.T) {
	t.Parallel()
	if !bytes.Equal(encode(t, sample()), encode(t, sample())) {
		t.Fatal("two writes of the same file differ, so the cache entry is not reproducible")
	}
}

func TestHeaderOnlyRead(t *testing.T) {
	t.Parallel()
	h, err := ReadHeader(bytes.NewReader(encode(t, sample())))
	if err != nil {
		t.Fatal(err)
	}
	if h.Schema != Schema || h.Kind != KindBlackbox || len(h.Logs) != 2 || h.Logs[0].Rows != 3 || h.Logs[0].Columns[0].Data != nil {
		t.Fatalf("header %+v", h)
	}
}

func TestWriteRefusesBadInput(t *testing.T) {
	t.Parallel()
	short := sample()
	short.Logs[0].Columns[1].Data = []int64{1}
	wide := sample()
	wide.Logs[0].Columns[1].Data[0] = math.MaxInt32 + 1
	untyped := sample()
	untyped.Logs[0].Columns[1].Type = "f64"
	for name, f := range map[string]File{"short column": short, "value too wide for i32": wide, "unknown type": untyped} {
		if err := Write(&bytes.Buffer{}, f); err == nil {
			t.Errorf("%s was written", name)
		}
	}
}

func TestReadRefusesDamage(t *testing.T) {
	t.Parallel()
	whole := encode(t, sample())
	zr, err := gzip.NewReader(bytes.NewReader(whole))
	if err != nil {
		t.Fatal(err)
	}
	var plain bytes.Buffer
	if _, err := plain.ReadFrom(zr); err != nil {
		t.Fatal(err)
	}
	pack := func(b []byte) []byte {
		var out bytes.Buffer
		w := gzip.NewWriter(&out)
		_, _ = w.Write(b)
		_ = w.Close()
		return out.Bytes()
	}
	for name, data := range map[string][]byte{
		"not gzip":       []byte("hello"),
		"truncated data": pack(plain.Bytes()[:plain.Len()-3]),
		"trailing bytes": pack(append(bytes.Clone(plain.Bytes()), 0)),
		"other schema":   pack([]byte(strings.Replace(plain.String(), Schema, "workbench.traces/9", 1))),
		"no header":      pack([]byte("{}")),
	} {
		if _, err := Read(bytes.NewReader(data)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestColumnsAreCompact(t *testing.T) {
	t.Parallel()
	const rows = 20000
	f := File{Kind: KindBlackbox, Logs: []Log{{Index: 1, Rows: rows, Columns: []Column{{Name: "time_us", Type: I64}, {Name: "x", Type: I32}}}}}
	for i := range rows {
		f.Logs[0].Columns[0].Data = append(f.Logs[0].Columns[0].Data, int64(i)*4600)
		f.Logs[0].Columns[1].Data = append(f.Logs[0].Columns[1].Data, int64(i%50))
	}
	if n := len(encode(t, f)); n > rows*12/5 {
		t.Fatalf("%d bytes for %d rows of a clock and a slow counter", n, rows)
	}
}

// A damaged gzip trailer is reported as that, and extra bytes as extra bytes.
func TestReadSaysWhatIsWrongAtTheEnd(t *testing.T) {
	t.Parallel()
	whole := encode(t, sample())
	flipped := bytes.Clone(whole)
	flipped[len(flipped)-5] ^= 0xff // the CRC32 is the four bytes before the length
	zr, err := gzip.NewReader(bytes.NewReader(whole))
	if err != nil {
		t.Fatal(err)
	}
	var plain bytes.Buffer
	if _, err := plain.ReadFrom(zr); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(append(bytes.Clone(plain.Bytes()), 0))
	_ = w.Close()
	for name, tc := range map[string]struct {
		data []byte
		want string
		not  string
	}{
		"bad checksum":   {flipped, gzip.ErrChecksum.Error(), "trailing bytes"},
		"short trailer":  {whole[:len(whole)-4], "trace trailer", "trailing bytes"},
		"trailing bytes": {out.Bytes(), "trailing bytes after the last column", "trace trailer"},
	} {
		_, err := Read(bytes.NewReader(tc.data))
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), tc.not) {
			t.Errorf("%s: got %v, want %q and not %q", name, err, tc.want, tc.not)
		}
	}
}
