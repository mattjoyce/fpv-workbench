package clean

import (
	"context"
	"fmt"
	"math"
	"sync"

	"github.com/mattjoyce/fpv-workbench/internal/picture"
)

// osdThresholds centralizes MAX7456 OSD pixel classification policy.
type osdThresholds struct {
	WhiteMinY      uint8
	WhiteMaxChroma int
	DarkMaxY       uint8
	DarkMaxChroma  int
}

var (
	pass0OSDThresh = osdThresholds{WhiteMinY: 195, WhiteMaxChroma: 28, DarkMaxY: 58, DarkMaxChroma: 34}
	frameOSDThresh = osdThresholds{WhiteMinY: 188, WhiteMaxChroma: 34, DarkMaxY: 64, DarkMaxChroma: 38}
)

// osdMap is an immutable Pass-0 summary of stationary MAX7456 OSD locations.
type osdMap struct {
	Grid      int
	Geom      gridGeometry
	Cells     []bool  // Grid*Grid: persistent OSD cells
	Static    []bool  // Grid*Grid: static OSD cells (labels, crosshair, icons)
	Zone      []uint8 // W*H: 1 inside OSD cells (with 2px pad)
	SeedKind  []uint8 // W*H: 0=bg, 1=white glyph core, 2=dark border (static OSD only)
	SeedY     []uint8 // W*H: consensus luma for SeedKind != 0
	SeedWhite []int   // Grid*Grid: expected white pixel count for static OSD cells
	Samples   int
	CellCount int
	StaticCnt int
}

// buildStationaryOSDMap samples up to 28 frames across clipRange in parallel and
// identifies stationary MAX7456 OSD cells while rejecting moving backlit twigs/clouds.
// Enforces a minimum decode quorum so broken inputs fail loudly with ffmpeg stderr.
func buildStationaryOSDMap(ctx context.Context, ffmpeg, inPath string, m videoMeta, r clipRange, grid int) (*osdMap, error) {
	grid = osdGrid(grid)
	samples, err := sampleOSDFrames(ctx, ffmpeg, inPath, m, osdSampleTimes(m, r))
	if err != nil {
		return nil, err
	}
	valid, err := osdQuorum(samples)
	if err != nil {
		return nil, err
	}
	return assembleOSDMap(m, grid, valid), nil
}

func osdSampleTimes(m videoMeta, r clipRange) []float64 {
	startS, endS := r.effectiveBounds(m.Duration)
	span := endS - startS
	// Sample within the selected clip range.
	numSamples := 28
	if span > 0 && span < 6.0 {
		numSamples = max(6, int(math.Round(span*4)))
	}
	if numSamples > 28 {
		numSamples = 28
	}
	// A range holds only so many frames, and a grab past the last one returns
	// nothing, so a short clip is sampled at most once per frame. The quorum is
	// min(4, samples), so what is sampled can meet it.
	if span > 0 && m.FPS > 0 {
		numSamples = max(1, min(numSamples, int(math.Round(span*m.FPS))))
	}

	times := make([]float64, numSamples)
	if span > 0.5 {
		t0 := startS + span*0.03
		t1 := startS + span*0.97
		for i := 0; i < numSamples; i++ {
			frac := float64(i) / float64(max(1, numSamples-1))
			times[i] = t0 + frac*(t1-t0)
		}
	} else {
		// The grab keeps the first frame at or after its time, and the time is
		// printed to four places, which can round it past the frame's own. So
		// each grab aims a quarter of a frame early.
		for i := 0; i < numSamples; i++ {
			times[i] = max(startS, startS+(float64(i)-0.25)/m.FPS)
		}
	}

	return times
}

type sampleFrame struct {
	y, cb, cr []uint8
	clean     bool
	err       error
}

func sampleOSDFrames(ctx context.Context, ffmpeg, inPath string, m videoMeta, times []float64) ([]sampleFrame, error) {
	samples := make([]sampleFrame, len(times))

	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, ts := range times {
		wg.Add(1)
		go func(idx int, t float64) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				samples[idx] = sampleFrame{err: ctx.Err()}
				return
			}
			y, cb, cr, err := grabYUVFrame(ctx, ffmpeg, inPath, t, m)
			if err != nil {
				samples[idx] = sampleFrame{err: err}
				return
			}
			st, err := picture.Measure(picture.Frame{Width: m.W, Height: m.H, Y: y, Cb: cb, Cr: cr}, nil)
			if err != nil {
				samples[idx] = sampleFrame{err: err}
				return
			}
			samples[idx] = sampleFrame{y: y, cb: cb, cr: cr, clean: !st.Mono && st.HF < 16.0}
		}(i, ts)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return samples, nil
}

func osdQuorum(samples []sampleFrame) ([]sampleFrame, error) {
	var firstErr error
	var decoded, cleanSamples []sampleFrame
	for _, s := range samples {
		if s.err != nil {
			if firstErr == nil {
				firstErr = s.err
			}
			continue
		}
		if s.y != nil {
			decoded = append(decoded, s)
			if s.clean {
				cleanSamples = append(cleanSamples, s)
			}
		}
	}

	minQuorum := min(4, len(samples))
	if len(decoded) < minQuorum {
		if firstErr != nil {
			return nil, fmt.Errorf("OSD map quorum not met (%d/%d frames decoded): %w", len(decoded), len(samples), firstErr)
		}
		return nil, fmt.Errorf("OSD map quorum not met (%d/%d frames decoded)", len(decoded), len(samples))
	}
	valid := cleanSamples
	if len(valid) < minQuorum {
		valid = decoded
	}

	return valid, nil
}

//nolint:funlen // Keep the prototype pixel-consensus and stationary-cell seed loops together for this import.
func assembleOSDMap(m videoMeta, grid int, valid []sampleFrame) *osdMap {
	W, H := m.W, m.H
	geom := newGridGeometry(m, grid)
	whiteHits := make([]uint16, m.N)
	rimHits := make([]uint16, m.N)
	whiteYSum := make([]uint32, m.N)
	rimYSum := make([]uint32, m.N)
	cellHits := make([]uint16, grid*grid)
	osdTmp := make([]uint8, m.N)

	for _, s := range valid {
		clear(osdTmp)
		classifyOSDPixels(s.y, s.cb, s.cr, m, nil, pass0OSDThresh, osdTmp)
		for i, k := range osdTmp {
			switch k {
			case 1:
				whiteHits[i]++
				whiteYSum[i] += uint32(s.y[i])
			case 2:
				rimHits[i]++
				rimYSum[i] += uint32(s.y[i])
			}
		}
		// A real MAX7456 glyph contributes >= 5 white core pixels in a cell.
		for gy := 0; gy < grid; gy++ {
			for gx := 0; gx < grid; gx++ {
				cnt := 0
				for y := geom.YS[gy]; y < geom.YS[gy+1] && cnt < 5; y++ {
					row := y * W
					for x := geom.XS[gx]; x < geom.XS[gx+1]; x++ {
						if osdTmp[row+x] == 1 {
							cnt++
							if cnt >= 5 {
								break
							}
						}
					}
				}
				if cnt >= 5 {
					cellHits[gy*grid+gx]++
				}
			}
		}
	}

	S := len(valid)
	minCellHits := max(min(5, S), S/4)
	staticPixThresh := uint16((S*65 + 99) / 100) //nolint:gosec // S is at most 28 sampled frames.
	rimPixThresh := uint16((S*55 + 99) / 100)    //nolint:gosec // S is at most 28 sampled frames.

	om := &osdMap{
		Grid:      grid,
		Geom:      geom,
		Cells:     make([]bool, grid*grid),
		Static:    make([]bool, grid*grid),
		Zone:      make([]uint8, m.N),
		SeedKind:  make([]uint8, m.N),
		SeedY:     make([]uint8, m.N),
		SeedWhite: make([]int, grid*grid),
		Samples:   S,
	}

	for gy := 0; gy < grid; gy++ {
		for gx := 0; gx < grid; gx++ {
			c := gy*grid + gx
			if int(cellHits[c]) < minCellHits {
				continue
			}
			om.Cells[c] = true
			om.CellCount++

			y0 := max(0, geom.YS[gy]-2)
			y1 := min(H, geom.YS[gy+1]+2)
			x0 := max(0, geom.XS[gx]-2)
			x1 := min(W, geom.XS[gx+1]+2)
			for y := y0; y < y1; y++ {
				row := y * W
				for x := x0; x < x1; x++ {
					om.Zone[row+x] = 1
				}
			}

			// Static OSD cell: >= 3 pixels white in >= 65% of clean samples.
			staticW := 0
			for y := geom.YS[gy]; y < geom.YS[gy+1]; y++ {
				row := y * W
				for x := geom.XS[gx]; x < geom.XS[gx+1]; x++ {
					if whiteHits[row+x] >= staticPixThresh {
						staticW++
					}
				}
			}
			if staticW >= 3 {
				om.Static[c] = true
				om.StaticCnt++
				om.SeedWhite[c] = staticW
				for y := geom.YS[gy]; y < geom.YS[gy+1]; y++ {
					row := y * W
					for x := geom.XS[gx]; x < geom.XS[gx+1]; x++ {
						i := row + x
						if whiteHits[i] >= staticPixThresh {
							om.SeedKind[i] = 1
							om.SeedY[i] = clampU8f32(float32(whiteYSum[i]) / float32(whiteHits[i]))
						} else if rimHits[i] >= rimPixThresh {
							om.SeedKind[i] = 2
							om.SeedY[i] = clampU8f32(float32(rimYSum[i]) / float32(rimHits[i]))
						}
					}
				}
			}
		}
	}
	return om
}

// classifyOSDPixels marks dst[i] = 1 (white glyph core) or 2 (dark border).
// If zone != nil, only pixels with zone[i] != 0 are considered.
// Precondition: dst is cleared by this function before marking.
func classifyOSDPixels(yPlane, cb, cr []uint8, m videoMeta, zone []uint8, th osdThresholds, dst []uint8) {
	clear(dst)
	W, H, CW := m.W, m.H, m.CW
	for y := 2; y < H-2; y++ {
		row := y * W
		crow := (y >> 1) * CW
		for x := 2; x < W-2; x++ {
			i := row + x
			if zone != nil && zone[i] == 0 {
				continue
			}
			if yPlane[i] <= th.WhiteMinY {
				continue
			}
			ci := crow + (x >> 1)
			if absInt(int(cb[ci])-128)+absInt(int(cr[ci])-128) >= th.WhiteMaxChroma {
				continue
			}
			if hasDarkNeighbor2(yPlane, W, x, y, th.DarkMaxY) {
				dst[i] = 1
			}
		}
	}
	for y := 2; y < H-2; y++ {
		row := y * W
		crow := (y >> 1) * CW
		for x := 2; x < W-2; x++ {
			i := row + x
			if zone != nil && zone[i] == 0 {
				continue
			}
			if dst[i] != 0 || yPlane[i] >= th.DarkMaxY {
				continue
			}
			ci := crow + (x >> 1)
			if absInt(int(cb[ci])-128)+absInt(int(cr[ci])-128) >= th.DarkMaxChroma {
				continue
			}
			if hasFlagNeighbor2(dst, W, x, y) {
				dst[i] = 2
			}
		}
	}
}

// detectFallbackStripOSD preserves the {0=bg, 1=white core, 2=dark outline} representation
// invariant when Pass-0 osdMap is disabled.
func detectFallbackStripOSD(f *frame, m videoMeta) {
	clear(f.OSD)
	W, H, CW := m.W, m.H, m.CW
	markBand := func(y0, y1, x0, x1 int) {
		y0, y1 = max(0, y0), min(H, y1)
		x0, x1 = max(0, x0), min(W, x1)
		for y := y0; y < y1; y++ {
			row := y * W
			crow := (y >> 1) * CW
			for x := x0; x < x1; x++ {
				yv := f.Y[row+x]
				if yv > 195 {
					ci := crow + (x >> 1)
					if absInt(int(f.Cb[ci])-128)+absInt(int(f.Cr[ci])-128) < 24 {
						f.OSD[row+x] = 1
					}
				} else if yv < 42 {
					ci := crow + (x >> 1)
					if absInt(int(f.Cb[ci])-128)+absInt(int(f.Cr[ci])-128) < 24 {
						f.OSD[row+x] = 2
					}
				}
			}
		}
	}
	markBand(0, H/10, 0, W)
	markBand((H*82)/100, H, 0, W)
	markBand(H/2-30, H/2+31, W/2-35, W/2+36)
}

func hasDarkNeighbor2(yPlane []uint8, width, x, y int, thresh uint8) bool {
	for dy := -2; dy <= 2; dy++ {
		row := (y + dy) * width
		for dx := -2; dx <= 2; dx++ {
			if yPlane[row+x+dx] < thresh {
				return true
			}
		}
	}
	return false
}

func hasFlagNeighbor2(mask []uint8, width, x, y int) bool {
	for dy := -2; dy <= 2; dy++ {
		row := (y + dy) * width
		for dx := -2; dx <= 2; dx++ {
			if mask[row+x+dx] == 1 {
				return true
			}
		}
	}
	return false
}
