// Package wav reads the header and the samples of a WAV file as a stream, so a
// recording of a gigabyte is read once, in order, with memory that does not
// depend on its length.
//
// Provenance. The chunk walk, the `bext` field offsets, the `ds64` and
// extensible-format handling, the Zoom hints read from `bext` and `iXML`, the
// clamp of a data size that runs past the end of the file and the 24-bit sign
// extension are those of fpv's tested reference reader,
// `ambisonic-explorer-spec/examples/go/ambi/wav.go` (read on the ThinkPad on
// 20 December 2026, never edited there). That reader opens a file and reads it
// by offset. This one takes an io.Reader, since the caller hashes the same
// bytes as they stream past, and it keeps what the workbench needs.
package wav

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Info is what a file says about itself.
type Info struct {
	SampleRate    int  `json:"sample_rate"`
	Channels      int  `json:"channels"`
	BitsPerSample int  `json:"bits_per_sample"`
	Float         bool `json:"float,omitempty"`
	// BlockAlign is the bytes in one frame, all channels.
	BlockAlign int `json:"block_align"`
	// DataOffset is the byte offset of the first sample, and Frames the sample
	// frames the data chunk holds, clamped to the file.
	DataOffset int64 `json:"data_offset"`
	Frames     int64 `json:"frames"`

	// The broadcast-wave fields. A Zoom writes them. Date and Time are the
	// recorder's own clock, and TimeReference is the first sample's time since
	// midnight on that clock, in samples.
	Description   string `json:"description,omitempty"`
	Originator    string `json:"originator,omitempty"`
	Date          string `json:"bext_date,omitempty"`
	Time          string `json:"bext_time,omitempty"`
	TimeReference uint64 `json:"time_reference,omitempty"`
	CodingHistory string `json:"coding_history,omitempty"`

	// TrackNames are the channels' names from the `bext` description or the
	// iXML, and RecMode and MicPosition the recorder's own words for how it was
	// set.
	TrackNames  []string `json:"track_names,omitempty"`
	RecMode     string   `json:"rec_mode,omitempty"`
	MicPosition string   `json:"mic_position,omitempty"`

	// Notes say what the reader did that a user of the numbers must know.
	Notes []string `json:"notes,omitempty"`

	// ixml is the iXML text, kept until the hints are read, since its chunk may
	// come before or after the broadcast extension.
	ixml string
}

// DurationS is the length of the recording in seconds.
func (i Info) DurationS() float64 {
	if i.SampleRate <= 0 {
		return 0
	}
	return float64(i.Frames) / float64(i.SampleRate)
}

// StartTime is the recorder's date and the time reference of the first sample, as
// a wall clock read as UTC, as the workbench holds the radio's. It is what the
// recorder's own clock said and is never taken for the radio's. It is false when
// the file carries no date, or a zero time reference and no time text.
func (i Info) StartTime() (time.Time, bool) {
	d, err := time.Parse("2006-01-02", i.Date)
	if err != nil || i.SampleRate <= 0 {
		return time.Time{}, false
	}
	if i.TimeReference == 0 {
		// A recorder that left the reference at zero still says the time as text.
		t, err := time.Parse("15:04:05", i.Time)
		if err != nil {
			return time.Time{}, false
		}
		return d.Add(time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second).UTC(), true
	}
	ns := float64(i.TimeReference) / float64(i.SampleRate) * 1e9
	return d.Add(time.Duration(ns)).UTC(), true
}

// IsAFormat reports whether the file declares the raw capsule layout of a Zoom
// H3-VR: four channels named FLU, FRD, BLD and BRU, in that order.
func (i Info) IsAFormat() bool {
	want := []string{"FLU", "FRD", "BLD", "BRU"}
	if i.Channels != 4 || len(i.TrackNames) != len(want) {
		return false
	}
	for k := range want {
		if i.TrackNames[k] != want[k] {
			return false
		}
	}
	return true
}

// maxChunk bounds a chunk the reader keeps, which are the format, the
// broadcast extension and the iXML. A real one is a few kilobytes.
const maxChunk = 1 << 20

// ErrNotWAV means the stream does not begin as a RIFF or RF64 WAVE file.
var ErrNotWAV = errors.New("not a WAV file")

// ReadHeader reads chunks from r up to the data chunk's header and returns what
// it found, leaving r at the first sample. size is the length of the whole
// stream, which clamps a data size that runs past its end, or a negative number
// when it is not known, and then a data size of zero or one past the end is an
// error. Every byte it consumes comes from r in order, so a reader that hashes
// what it hands out has hashed the header too.
func ReadHeader(r io.Reader, size int64) (Info, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Info{}, fmt.Errorf("%w: %w", ErrNotWAV, err)
	}
	riff := string(hdr[0:4])
	if (riff != "RIFF" && riff != "RF64") || string(hdr[8:12]) != "WAVE" {
		return Info{}, ErrNotWAV
	}
	var info Info
	var sawFmt bool
	ds64Data := int64(-1)
	pos := int64(12)
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return Info{}, fmt.Errorf("no data chunk: %w", err)
		}
		id, n := string(ch[0:4]), int64(binary.LittleEndian.Uint32(ch[4:8]))
		body := pos + 8
		if id == "data" {
			if !sawFmt {
				return Info{}, errors.New("the data chunk comes before the fmt chunk")
			}
			return finish(info, body, n, ds64Data, size)
		}
		b, consumed, err := readChunk(r, id, n)
		if err != nil {
			return Info{}, err
		}
		pos = body + consumed
		switch id {
		case "ds64": // RF64: 64-bit sizes live here
			if len(b) >= 16 {
				ds64Data = int64(binary.LittleEndian.Uint64(b[8:16])) //nolint:gosec,nolintlint // a size past int64 is clamped to the file below
			}
		case "fmt ":
			if err := readFmt(&info, b); err != nil {
				return Info{}, err
			}
			sawFmt = true
		case "bext":
			readBext(&info, b)
		case "iXML":
			info.ixml = cstr(b)
		}
	}
}

// readChunk takes a chunk's body from r and its padding byte. It keeps the body
// of the chunks the reader reads, and discards any other.
func readChunk(r io.Reader, id string, n int64) (b []byte, consumed int64, err error) {
	switch id {
	case "ds64", "fmt ", "bext", "iXML":
		if n > maxChunk {
			return nil, 0, fmt.Errorf("the %q chunk is %d bytes", id, n)
		}
		b = make([]byte, n)
		_, err = io.ReadFull(r, b)
	default:
		_, err = io.CopyN(io.Discard, r, n)
	}
	consumed = n
	if err == nil && n%2 == 1 { // chunks are word aligned
		_, err = io.CopyN(io.Discard, r, 1)
		consumed++
	}
	if err != nil {
		return nil, 0, fmt.Errorf("the %q chunk is cut short: %w", id, err)
	}
	return b, consumed, nil
}

func readFmt(info *Info, b []byte) error {
	if len(b) < 16 {
		return errors.New("the fmt chunk is too short")
	}
	tag := binary.LittleEndian.Uint16(b[0:2])
	info.Channels = int(binary.LittleEndian.Uint16(b[2:4]))
	info.SampleRate = int(binary.LittleEndian.Uint32(b[4:8]))
	info.BlockAlign = int(binary.LittleEndian.Uint16(b[12:14]))
	info.BitsPerSample = int(binary.LittleEndian.Uint16(b[14:16]))
	// 0xFFFE is WAVE_FORMAT_EXTENSIBLE: the real tag is the first two bytes of
	// the SubFormat GUID, at offset 24.
	if tag == 0xFFFE && len(b) >= 26 {
		tag = binary.LittleEndian.Uint16(b[24:26])
	}
	switch tag {
	case 1:
	case 3:
		info.Float = true
	default:
		return fmt.Errorf("unsupported WAV format tag %d", tag)
	}
	return nil
}

func readBext(info *Info, b []byte) {
	if len(b) < 602 {
		return
	}
	info.Description = cstr(b[0:256])
	info.Originator = cstr(b[256:288])
	info.Date = cstr(b[320:330])
	info.Time = cstr(b[330:338])
	info.TimeReference = uint64(binary.LittleEndian.Uint32(b[338:342])) | uint64(binary.LittleEndian.Uint32(b[342:346]))<<32
	info.CodingHistory = cstr(b[602:])
}

var (
	reTrk  = regexp.MustCompile(`zTRK(\d)=([A-Za-z0-9]+)`)
	reName = regexp.MustCompile(`<NAME>([^<]*)</NAME>`)
	reMode = regexp.MustCompile(`Rec Mode=([^;]+);`)
	reMic  = regexp.MustCompile(`Mic Position=([^;]+);`)
)

func finish(info Info, body, size, ds64Data, total int64) (Info, error) {
	switch {
	case info.Channels <= 0 || info.BlockAlign <= 0 || info.SampleRate <= 0:
		return Info{}, errors.New("the fmt chunk names no channels, sample size or rate")
	case info.BlockAlign != info.Channels*info.BitsPerSample/8 || info.BitsPerSample%8 != 0:
		return Info{}, fmt.Errorf("a frame of %d bytes is not %d channels of %d bits", info.BlockAlign, info.Channels, info.BitsPerSample)
	case info.Float || (info.BitsPerSample != 16 && info.BitsPerSample != 24):
		return Info{}, fmt.Errorf("only 16 and 24 bit PCM is read, not %d bit %s", info.BitsPerSample, map[bool]string{true: "float", false: "PCM"}[info.Float])
	}
	data := size
	if size == 0xFFFFFFFF && ds64Data >= 0 {
		data = ds64Data
	}
	info.DataOffset = body
	switch {
	case total < 0 && (data <= 0 || data == 0xFFFFFFFF):
		return Info{}, errors.New("the data chunk has no usable size and the length of the file is not known")
	case total >= 0 && (data <= 0 || body+data > total):
		// A recorder that lost power can leave a size of zero or one past the
		// end of the file. What is really there is what there is.
		was := data
		data = total - body
		info.Notes = append(info.Notes, fmt.Sprintf("the data chunk says %d bytes and the file holds %d after its header, so the data is clamped to the file", was, data))
	}
	if data < 0 {
		return Info{}, errors.New("the file ends before its data begins")
	}
	info.Frames = data / int64(info.BlockAlign)
	if rest := data % int64(info.BlockAlign); rest != 0 {
		info.Notes = append(info.Notes, fmt.Sprintf("%d bytes after the last whole frame are left out", rest))
	}
	info.readZoomHints()
	return info, nil
}

func (i *Info) readZoomHints() {
	for _, m := range reTrk.FindAllStringSubmatch(i.Description, -1) {
		i.TrackNames = append(i.TrackNames, m[2])
	}
	if len(i.TrackNames) == 0 {
		for _, m := range reName.FindAllStringSubmatch(i.ixml, -1) {
			i.TrackNames = append(i.TrackNames, strings.TrimSpace(m[1]))
		}
	}
	if m := reMode.FindStringSubmatch(i.CodingHistory); m != nil {
		i.RecMode = strings.TrimSpace(m[1])
	}
	if m := reMic.FindStringSubmatch(i.CodingHistory); m != nil {
		i.MicPosition = strings.TrimSpace(m[1])
	}
}

func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return strings.TrimSpace(string(b))
}

// SumFrames adds the channels of each whole frame in raw and writes the sums,
// scaled so that one channel at full scale is 1, to dst. It returns the number
// of frames written, the least of the frames in raw and the room in dst. The
// sum of the four capsules of an A-format recording is its omni channel.
func SumFrames(raw []byte, channels, bits int, dst []float64) int {
	width := bits / 8
	frame := channels * width
	n := min(len(raw)/frame, len(dst))
	for i := 0; i < n; i++ {
		f := raw[i*frame:]
		var s float64
		for c := 0; c < channels; c++ {
			b := f[c*width:]
			switch width {
			case 2:
				s += float64(int16(binary.LittleEndian.Uint16(b))) / 32768 //nolint:gosec,nolintlint // two's complement is the format
			case 3:
				v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16 //nolint:gosec,nolintlint // sign extension from the top byte
				s += float64(v) / 8388608
			}
		}
		dst[i] = s
	}
	return n
}
