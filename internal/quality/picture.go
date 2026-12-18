package quality

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// PictureClip adapts only picture and camera-motion traces. Motion's sample at
// frame i measures i -> i+1, so its match belongs to picture frame i+1. Missing
// motion or Missing cells leave match nil. Both jobs use the same clip clock.
func PictureClip(id string, picture traces.Log, motion *traces.Log) (Clip, error) {
	c := Clip{ID: id}
	num, den, ok := strings.Cut(picture.Info["fps"], "/")
	if !ok {
		return c, fmt.Errorf("picture trace has no rational fps")
	}
	var err error
	c.FPSNum, err = strconv.Atoi(num)
	if err != nil {
		return c, err
	}
	c.FPSDen, err = strconv.Atoi(den)
	if err != nil {
		return c, err
	}
	width, werr := strconv.Atoi(picture.Info["width"])
	height, herr := strconv.Atoi(picture.Info["height"])
	if werr == nil && herr == nil && width > 0 && height > 0 {
		c.Recorder = picture.Info["width"] + "x" + picture.Info["height"] + "@" + picture.Info["fps"]
	}
	times, ok := picture.Column("time_us")
	if !ok {
		return c, fmt.Errorf("picture trace has no clock")
	}
	if _, err := clockBins(times.Data, 1000000); err != nil {
		return c, err
	}
	c.Frames = make([]Frame, len(times.Data))
	if err := readPictureColumns(&c, picture); err != nil {
		return c, err
	}
	if err := validateClip(c); err != nil {
		return c, err
	}
	if motion != nil {
		if err := attachMatches(&c, times.Data, *motion); err != nil {
			return c, err
		}
	}
	return c, nil
}

func readPictureColumns(c *Clip, picture traces.Log) error {
	names := []string{"sat", "rowjit", "hf_exc", "luma_mean", "luma_sd", "hf", "chroma_hf", "diff_prev", "band_rowjit", "band_chroma_hf", "chroma_burst", "row_shift"}
	for _, name := range names {
		col, ok := picture.Column(name)
		if !ok || len(col.Data) != len(c.Frames) {
			return fmt.Errorf("picture column %s absent or has wrong length", name)
		}
		for i, raw := range col.Data {
			if raw == traces.Missing {
				if name == "diff_prev" || name == "chroma_burst" || name == "row_shift" {
					continue
				}
				return fmt.Errorf("picture column %s has missing measure", name)
			}
			v := float64(raw) / math.Pow10(col.Decimals)
			f := &c.Frames[i]
			switch name {
			case "sat":
				f.Sat = v
			case "rowjit":
				f.RowJit = v
			case "hf_exc":
				f.HFExc = v
			case "luma_mean":
				f.LumaMean = v
			case "luma_sd":
				f.LumaSD = v
			case "hf":
				f.HF = v
			case "chroma_hf":
				f.ChromaHF = v
			case "band_rowjit":
				f.BandRowJit = v
			case "band_chroma_hf":
				f.BandChromaHF = v
			case "row_shift":
				f.RowShift = &v
			case "chroma_burst":
				f.ChromaBurst = &v
			case "diff_prev":
				f.DiffPrev = &v
			}
		}
	}
	return nil
}

func attachMatches(c *Clip, times []int64, motion traces.Log) error {
	mt, ok := motion.Column("time_us")
	if !ok {
		return fmt.Errorf("motion trace has no clock")
	}
	if _, err := clockBins(mt.Data, 1000000); err != nil {
		return err
	}
	match, ok := motion.Column("quality")
	if !ok || len(match.Data) != len(mt.Data) {
		return fmt.Errorf("motion trace has no matching quality column")
	}
	j := 0
	for i := 1; i < len(c.Frames); i++ {
		for j < len(mt.Data) && mt.Data[j] < times[i-1] {
			j++
		}
		if j < len(mt.Data) && mt.Data[j] == times[i-1] && match.Data[j] != traces.Missing {
			v := float64(match.Data[j]) / math.Pow10(match.Decimals)
			c.Frames[i].Match = &v
		}
	}
	return nil
}
