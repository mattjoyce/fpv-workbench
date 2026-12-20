package wav

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/testutil/audiotest"
)

// The real first 32768 bytes of a Zoom H3-VR recording (261206_001.WAV), whose
// sizes still describe the whole 1.28 GB file. It holds no samples.
func TestTheRealZoomHeaderIsRead(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/zoom_h3vr_header_32k.bin")
	if err != nil {
		t.Fatal(err)
	}
	r := bytes.NewReader(raw)
	info, err := ReadHeader(r, int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if info.Channels != 4 || info.SampleRate != 48000 || info.BitsPerSample != 24 || info.DataOffset != 32768 || !info.IsAFormat() {
		t.Fatalf("%+v", info)
	}
	if info.Date != "2026-12-06" || info.Time != "07:07:35" || info.TimeReference != 1231440000 || info.MicPosition != "Upright" || info.RecMode != "Ambisonics A" {
		t.Fatalf("%+v", info)
	}
	// The recorder's own clock, 07:07:35 on 6 December, is the time reference over the rate.
	if got, ok := info.StartTime(); !ok || got.Format("2006-01-02T15:04:05.000") != "2026-12-06T07:07:35.000" {
		t.Fatalf("%v %v", got, ok)
	}
	// The sizes describe the whole file and the bytes are the first 32 KB, so the
	// data is clamped to what is there, which is none.
	if info.Frames != 0 || len(info.Notes) != 1 || !strings.Contains(info.Notes[0], "clamped") {
		t.Fatalf("%d frames, notes %v", info.Frames, info.Notes)
	}
	if r.Len() != 0 {
		t.Fatalf("%d bytes left in the stream", r.Len())
	}
}

func TestASyntheticFileIsReadAndItsSamplesSum(t *testing.T) {
	t.Parallel()
	spec := audiotest.Spec{Seconds: 0.5, Date: "2026-12-12", TimeRef: 964800000, Padding: 100,
		Signal: func(t float64) float64 { return 0.5 * math.Sin(2*math.Pi*1000*t) }}
	raw := spec.Bytes()
	r := bytes.NewReader(raw)
	info, err := ReadHeader(r, int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if info.Frames != 24000 || !info.IsAFormat() || info.DataOffset != int64(len(raw))-24000*12 || len(info.Notes) != 0 {
		t.Fatalf("%+v", info)
	}
	if got, _ := info.StartTime(); got.Format("15:04:05.000") != "05:35:00.000" {
		t.Fatal(got)
	}
	// The sum of the four capsules is the omni signal.
	body := make([]byte, 24000*12)
	if _, err := io.ReadFull(r, body); err != nil {
		t.Fatal(err)
	}
	sums := make([]float64, 24000)
	if n := SumFrames(body, 4, 24, sums); n != 24000 {
		t.Fatal(n)
	}
	for _, i := range []int{0, 7, 1234, 23999} {
		want := 0.5 * math.Sin(2*math.Pi*1000*float64(i)/48000)
		if math.Abs(sums[i]-want) > 1e-5 {
			t.Fatalf("frame %d is %v, not %v", i, sums[i], want)
		}
	}
}

func TestSixteenBitSamplesAreRead(t *testing.T) {
	t.Parallel()
	spec := audiotest.Spec{Seconds: 0.1, Bits: 16, Signal: func(float64) float64 { return 0.25 }}
	raw := spec.Bytes()
	r := bytes.NewReader(raw)
	info, err := ReadHeader(r, int64(len(raw)))
	if err != nil || info.BitsPerSample != 16 || info.Frames != 4800 {
		t.Fatalf("%+v %v", info, err)
	}
	body := make([]byte, 4800*8)
	_, _ = io.ReadFull(r, body)
	sums := make([]float64, 4800)
	SumFrames(body, 4, 16, sums)
	if math.Abs(sums[100]-0.25) > 1e-3 {
		t.Fatal(sums[100])
	}
}

func TestADataSizePastTheEndIsClampedAndSaysSo(t *testing.T) {
	t.Parallel()
	spec := audiotest.Spec{Seconds: 0.25, DataSizeField: 0x7fffffff}
	raw := spec.Bytes()
	info, err := ReadHeader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || info.Frames != 12000 || len(info.Notes) != 1 {
		t.Fatalf("%+v %v", info, err)
	}
	// With the length unknown, a size that cannot be believed has nothing to be clamped to.
	if _, err := ReadHeader(bytes.NewReader(raw), -1); err != nil {
		t.Fatalf("a large size is believed when the length is unknown: %v", err)
	}
}

func TestWhatIsNotReadableIsRefusedBeforeAnySample(t *testing.T) {
	t.Parallel()
	good := audiotest.Spec{Seconds: 0.1}.Bytes()
	for name, c := range map[string]struct {
		raw  []byte
		want string
	}{
		"not a wav":    {[]byte("this is not a sound file at all"), "not a WAV"},
		"empty":        {nil, "not a WAV"},
		"cut in fmt":   {good[:80], "cut short"},
		"no data":      {good[:len(good)-int(audiotest.Spec{Seconds: 0.1}.Frames())*12-8], "no data chunk"},
		"no tracks":    {audiotest.Spec{Seconds: 0.1, Tracks: []string{}}.Bytes(), ""},
		"float format": {floatFormat(good), "unsupported WAV format tag 6"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			info, err := ReadHeader(bytes.NewReader(c.raw), int64(len(c.raw)))
			if name == "no tracks" {
				// It reads, but is not a layout the workbench can sum.
				if err != nil || info.IsAFormat() {
					t.Fatalf("%+v %v", info, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
	if _, err := ReadHeader(bytes.NewReader(nil), 0); !errors.Is(err, ErrNotWAV) {
		t.Fatal(err)
	}
}

// floatFormat changes the format tag of the fmt chunk to one the reader does not know.
func floatFormat(b []byte) []byte {
	out := append([]byte(nil), b...)
	i := bytes.Index(out, []byte("fmt "))
	out[i+8] = 6
	return out
}

func TestStartTimeNeedsADate(t *testing.T) {
	t.Parallel()
	if _, ok := (Info{SampleRate: 48000, TimeReference: 5}).StartTime(); ok {
		t.Fatal("no date")
	}
	got, ok := Info{SampleRate: 48000, Date: "2026-12-12", TimeReference: 48000 * 90}.StartTime()
	if !ok || !got.Equal(time.Date(2026, 12, 12, 0, 1, 30, 0, time.UTC)) {
		t.Fatal(got)
	}
}

func TestAZeroTimeReferenceReadsTheTimeText(t *testing.T) {
	t.Parallel()
	got, ok := Info{SampleRate: 48000, Date: "2026-12-12", Time: "05:35:07"}.StartTime()
	if !ok || got.Format("2006-01-02T15:04:05") != "2026-12-12T05:35:07" {
		t.Fatalf("%v %v", got, ok)
	}
	if _, ok := (Info{SampleRate: 48000, Date: "2026-12-12"}).StartTime(); ok {
		t.Fatal("a recording with no time reference and no time is not at midnight")
	}
}
