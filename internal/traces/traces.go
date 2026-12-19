// Package traces writes and reads the typed time series the extract jobs leave
// in the cache. The format is `workbench.traces/1`, described in
// docs/ARCHITECTURE.md under "Contracts".
//
// A file is gzip. Its first line is one JSON header. The rest is the column data,
// log by log and column by column in header order, little-endian, with no
// padding. A column of type i32 holds 4 bytes per row and one of type i64 holds
// 8. An i64 column is a clock, so it stores its first value and then each
// difference from the one before, which gzip packs well. The value Missing stands for a cell with no reading. A real value is the
// stored integer divided by 10 to the power of decimals. A column with strings
// stores an index into that list.
package traces

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
)

// Schema names this format. A change a reader must know about gets a new number.
const Schema = "workbench.traces/1"

// Missing marks a cell with no reading. It is the smallest int32.
const Missing = math.MinInt32

// Kind says what a file holds.
const (
	KindBlackbox = "blackbox"
	KindRadio    = "radio"
	// KindVideo is one clip's camera motion, a sample for each pair of frames.
	KindVideo = "video"
	// KindPicture holds full-size per-frame picture measurements.
	KindPicture = "picture"
)

// maxRows bounds what a reader will allocate for one log.
const maxRows = 1 << 26

// Type is the stored width of a column.
type Type string

// The column types.
const (
	I32 Type = "i32"
	I64 Type = "i64"
)

func (t Type) width() int {
	switch t {
	case I32:
		return 4
	case I64:
		return 8
	}
	return 0
}

// Column is one named series. Data is not part of the header.
type Column struct {
	Name     string   `json:"name"`
	Unit     string   `json:"unit,omitempty"`
	Type     Type     `json:"type"`
	Decimals int      `json:"decimals,omitempty"`
	Strings  []string `json:"strings,omitempty"`
	Data     []int64  `json:"-"`
}

// Log is one flight log or one radio log. Every column has Rows values.
type Log struct {
	Index      int               `json:"index"`
	Rows       int               `json:"rows"`
	DurationUs int64             `json:"duration_us"`
	Info       map[string]string `json:"info,omitempty"`
	Notes      []string          `json:"notes,omitempty"`
	Columns    []Column          `json:"columns"`
}

// Column returns the named column.
func (l Log) Column(name string) (Column, bool) {
	for _, c := range l.Columns {
		if c.Name == name {
			return c, true
		}
	}
	return Column{}, false
}

// File is the content of one cache output.
type File struct {
	Schema string `json:"schema"`
	Kind   string `json:"kind"`
	Logs   []Log  `json:"logs"`
}

func (f File) validate() error {
	if f.Schema != Schema {
		return fmt.Errorf("unsupported trace schema %q", f.Schema)
	}
	for _, l := range f.Logs {
		if l.Rows < 0 || l.Rows > maxRows {
			return fmt.Errorf("log %d: %d rows", l.Index, l.Rows)
		}
		for _, c := range l.Columns {
			if c.Type.width() == 0 || c.Name == "" {
				return fmt.Errorf("log %d column %q: bad type or name", l.Index, c.Name)
			}
		}
	}
	return nil
}

// Write encodes f. The same input gives the same bytes.
func Write(w io.Writer, f File) error {
	f.Schema = Schema
	if err := f.validate(); err != nil {
		return err
	}
	header, err := json.Marshal(f)
	if err != nil {
		return err
	}
	zw, err := gzip.NewWriterLevel(w, gzip.DefaultCompression)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(zw, 1<<16)
	_, _ = bw.Write(header)
	_ = bw.WriteByte('\n')
	var buf []byte
	for _, l := range f.Logs {
		for _, c := range l.Columns {
			if len(c.Data) != l.Rows {
				return fmt.Errorf("log %d column %q: %d values for %d rows", l.Index, c.Name, len(c.Data), l.Rows)
			}
			buf = buf[:0]
			for i, v := range c.Data {
				switch c.Type {
				case I32:
					if v < math.MinInt32 || v > math.MaxInt32 {
						return fmt.Errorf("log %d column %q: %d does not fit i32", l.Index, c.Name, v)
					}
					buf = binary.LittleEndian.AppendUint32(buf, uint32(int32(v))) //nolint:gosec,nolintlint // range checked above
				case I64:
					d := v
					if i > 0 {
						d = v - c.Data[i-1]
					}
					buf = binary.LittleEndian.AppendUint64(buf, uint64(d)) //nolint:gosec,nolintlint // two's complement is the format
				}
			}
			if _, err := bw.Write(buf); err != nil {
				return err
			}
		}
	}
	return errors.Join(bw.Flush(), zw.Close())
}

// ReadHeader decodes the header only, which is all a report needs. The columns
// have no data.
func ReadHeader(r io.Reader) (File, error) {
	_, f, err := readHeader(r)
	return f, err
}

func readHeader(r io.Reader) (*bufio.Reader, File, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, File{}, err
	}
	br := bufio.NewReaderSize(zr, 1<<16)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return nil, File{}, fmt.Errorf("trace header: %w", err)
	}
	var f File
	dec := json.NewDecoder(bytes.NewReader(line))
	if err := dec.Decode(&f); err != nil {
		return nil, File{}, fmt.Errorf("trace header: %w", err)
	}
	return br, f, f.validate()
}

// Read decodes a whole file.
func Read(r io.Reader) (File, error) {
	br, f, err := readHeader(r)
	if err != nil {
		return File{}, err
	}
	for li := range f.Logs {
		l := &f.Logs[li]
		for ci := range l.Columns {
			c := &l.Columns[ci]
			buf := make([]byte, l.Rows*c.Type.width())
			if _, err := io.ReadFull(br, buf); err != nil {
				return File{}, fmt.Errorf("log %d column %q: %w", l.Index, c.Name, err)
			}
			c.Data = make([]int64, l.Rows)
			for i := range c.Data {
				switch c.Type {
				case I32:
					c.Data[i] = int64(int32(binary.LittleEndian.Uint32(buf[i*4:]))) //nolint:gosec,nolintlint // two's complement is the format
				case I64:
					c.Data[i] = int64(binary.LittleEndian.Uint64(buf[i*8:])) //nolint:gosec,nolintlint // two's complement is the format
					if i > 0 {
						c.Data[i] += c.Data[i-1]
					}
				}
			}
		}
	}
	// The gzip trailer is checked as the stream ends, so a damaged one shows
	// here as an error that is not about extra bytes.
	switch _, err := br.ReadByte(); {
	case err == nil:
		return File{}, errors.New("trailing bytes after the last column")
	case !errors.Is(err, io.EOF):
		return File{}, fmt.Errorf("trace trailer: %w", err)
	}
	return f, nil
}
