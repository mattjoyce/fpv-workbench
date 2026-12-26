// Package audiotest writes synthetic Zoom H3-VR recordings for tests: a WAV with
// the chunks, the track names and the recorder's clock of the real ones, and a
// sound made from a formula. Nothing in it comes from a real flight.
package audiotest

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
)

// Rate is the sample rate of every recording made here.
const Rate = 48000

// Spec describes a recording. The zero value of a field takes the default of a
// real recording.
type Spec struct {
	// Seconds is the length of the sound.
	Seconds float64
	// Signal is the omni channel at time t in seconds, at most 1 in size. Each
	// capsule carries a quarter of it, so the four sum to it. Nil is silence.
	Signal func(t float64) float64
	// Noise is the size of each capsule's own noise, which is white.
	Noise float64
	// Seed makes the noise repeat.
	Seed uint64
	// Date is the recorder's date as "2006-01-02" and TimeRef the time of its
	// first sample, in samples since midnight on its clock.
	Date    string
	TimeRef uint64
	// Tracks names the channels. Nil is FLU, FRD, BLD and BRU, and an empty
	// non-nil slice names none, as a layout the workbench cannot read.
	Tracks []string
	// Bits is 16 or 24, and 24 when zero.
	Bits int
	// DataSizeField, when not zero, is written in the data chunk's size in place
	// of the true one, as a recorder that lost power leaves it.
	DataSizeField uint32
	// Padding is the size of the PAD chunk between the format and the data, as a
	// Zoom has, so that the samples begin on a round offset.
	Padding int
	// Gains is each capsule's share of Signal, in the order of the tracks, as a
	// source in one direction gives. Nil is an equal share each.
	Gains []float64
	// Mic is the mic position the header states. Empty is "Upright".
	Mic string
}

func (s Spec) tracks() []string {
	if s.Tracks == nil {
		return []string{"FLU", "FRD", "BLD", "BRU"}
	}
	return s.Tracks
}

func (s Spec) bits() int {
	if s.Bits == 0 {
		return 24
	}
	return s.Bits
}

// Frames is the number of sample frames of the sound.
func (s Spec) Frames() int64 { return int64(math.Round(s.Seconds * Rate)) }

func chunk(id string, body []byte) []byte {
	var b bytes.Buffer
	b.WriteString(id)
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(body))) //nolint:gosec,nolintlint // a test's small chunk
	b.Write(body)
	if len(body)%2 == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// Header is every byte of the file before its first sample.
func (s Spec) Header() []byte {
	date := s.Date
	if date == "" {
		date = "2026-01-02"
	}
	bext := make([]byte, 602)
	var desc bytes.Buffer
	desc.WriteString("\r\nzTAKE=001\r\nzSCENE=000001\r\n")
	for i, n := range s.tracks() {
		fmt.Fprintf(&desc, "zTRK%d=%s\r\n", i+1, n)
	}
	copy(bext[0:256], desc.Bytes())
	copy(bext[256:288], "ZOOM H3-VR Handy Recorder")
	copy(bext[320:330], date)
	copy(bext[330:338], "00:00:00")
	binary.LittleEndian.PutUint32(bext[338:342], uint32(s.TimeRef))     //nolint:gosec,nolintlint // low word by design
	binary.LittleEndian.PutUint32(bext[342:346], uint32(s.TimeRef>>32)) //nolint:gosec,nolintlint // high word by design
	mic := s.Mic
	if mic == "" {
		mic = "Upright"
	}
	bext = append(bext, "A=PCM,F=48000,W=24,M=multi ,T=H3-VR;Rec Mode=Ambisonics A;Mic Position="+mic+";"...)
	var ixml bytes.Buffer
	ixml.WriteString("<?xml version=\"1.0\"?><BWFXML>")
	for _, n := range s.tracks() {
		fmt.Fprintf(&ixml, "<TRACK><NAME>%s</NAME></TRACK>", n)
	}
	ixml.WriteString("</BWFXML>")
	channels := len(s.tracks())
	if channels == 0 {
		channels = 4
	}
	format := make([]byte, 16)
	binary.LittleEndian.PutUint16(format[0:], 1)
	binary.LittleEndian.PutUint16(format[2:], uint16(channels)) //nolint:gosec,nolintlint // a test's small count
	binary.LittleEndian.PutUint32(format[4:], Rate)
	binary.LittleEndian.PutUint32(format[8:], uint32(Rate*channels*s.bits()/8)) //nolint:gosec,nolintlint // a test's small rate
	binary.LittleEndian.PutUint16(format[12:], uint16(channels*s.bits()/8))     //nolint:gosec,nolintlint // a test's small size
	binary.LittleEndian.PutUint16(format[14:], uint16(s.bits()))                //nolint:gosec,nolintlint // 16 or 24
	var out bytes.Buffer
	body := slicesConcat(chunk("bext", bext), chunk("iXML", ixml.Bytes()), chunk("fmt ", format))
	if s.Padding > 0 {
		body = append(body, chunk("PAD ", make([]byte, s.Padding))...)
	}
	dataBytes := s.Frames() * int64(channels*s.bits()/8)
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(int64(4+len(body)+8)+dataBytes)) //nolint:gosec,nolintlint // a test's small file
	out.WriteString("WAVE")
	out.Write(body)
	out.WriteString("data")
	size := uint32(dataBytes) //nolint:gosec,nolintlint // a test's small file
	if s.DataSizeField != 0 {
		size = s.DataSizeField
	}
	_ = binary.Write(&out, binary.LittleEndian, size)
	return out.Bytes()
}

func slicesConcat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

// Reader streams the file without holding it, so a long recording costs no
// memory.
func (s Spec) Reader() io.Reader {
	channels := len(s.tracks())
	if channels == 0 {
		channels = 4
	}
	r := &reader{s: s, head: s.Header(), channels: channels, rng: rand.New(rand.NewPCG(s.Seed, 1))} //nolint:gosec // a test's repeatable noise
	return r
}

// Bytes is the whole file in memory.
func (s Spec) Bytes() []byte {
	b, _ := io.ReadAll(s.Reader())
	return b
}

type reader struct {
	s        Spec
	head     []byte
	channels int
	rng      *rand.Rand
	frame    int64
	pending  []byte
}

func (r *reader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		if len(r.head) > 0 {
			c := copy(p[n:], r.head)
			r.head = r.head[c:]
			n += c
			continue
		}
		if len(r.pending) > 0 {
			c := copy(p[n:], r.pending)
			r.pending = r.pending[c:]
			n += c
			continue
		}
		if r.frame >= r.s.Frames() {
			break
		}
		r.pending = r.next()
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

// next makes about a second of frames.
func (r *reader) next() []byte {
	width := r.s.bits() / 8
	n := int(min(r.s.Frames()-r.frame, 4800))
	out := make([]byte, 0, n*r.channels*width)
	for i := 0; i < n; i++ {
		t := float64(r.frame+int64(i)) / Rate
		var sig float64
		if r.s.Signal != nil {
			sig = r.s.Signal(t)
		}
		for c := 0; c < r.channels; c++ {
			share := sig / float64(r.channels)
			if c < len(r.s.Gains) {
				share = sig * r.s.Gains[c]
			}
			v := share + r.s.Noise*(2*r.rng.Float64()-1)
			out = appendSample(out, v, width)
		}
	}
	r.frame += int64(n)
	return out
}

func appendSample(b []byte, v float64, width int) []byte {
	v = math.Max(-1, math.Min(1, v))
	switch width {
	case 2:
		q := int16(math.Round(v * 32767))
		return binary.LittleEndian.AppendUint16(b, uint16(q)) //nolint:gosec,nolintlint // two's complement is the format
	default:
		q := int32(math.Round(v * 8388607))
		return append(b, byte(q), byte(q>>8), byte(q>>16)) //nolint:gosec,nolintlint // the low three bytes are the sample
	}
}
