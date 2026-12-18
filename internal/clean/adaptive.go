package clean

import (
	"fmt"
	"math"
)

// --- Precomputed Grid Geometry (Zero Per-frame Slice Allocations) ---

type bilinearAxis struct {
	i0, i1 []int
	f1     []float32
}

func makeBilinearAxis(dstLen, gridLen int) bilinearAxis {
	a := bilinearAxis{
		i0: make([]int, dstLen),
		i1: make([]int, dstLen),
		f1: make([]float32, dstLen),
	}
	scale := float64(gridLen) / float64(dstLen)
	maxPos := float64(gridLen - 1)
	for p := 0; p < dstLen; p++ {
		pos := (float64(p)+0.5)*scale - 0.5
		if pos < 0 {
			pos = 0
		}
		if pos > maxPos {
			pos = maxPos
		}
		i0 := int(math.Floor(pos))
		i1 := i0 + 1
		if i1 >= gridLen {
			i1 = gridLen - 1
		}
		a.i0[p] = i0
		a.i1[p] = i1
		a.f1[p] = float32(pos - float64(i0))
	}
	return a
}

func gridEdges(size, g int) []int {
	e := make([]int, g+1)
	for i := 0; i <= g; i++ {
		e[i] = (i * size) / g
	}
	return e
}

// gridGeometry holds immutable precomputed cell edges and bilinear upsample tables.
type gridGeometry struct {
	G        int
	YS, XS   []int
	CYS, CXS []int
	ByY, BxY bilinearAxis
	ByC, BxC bilinearAxis
}

func newGridGeometry(m videoMeta, g int) gridGeometry {
	if g <= 0 {
		return gridGeometry{}
	}
	return gridGeometry{
		G:   g,
		YS:  gridEdges(m.H, g),
		XS:  gridEdges(m.W, g),
		CYS: gridEdges(m.CH, g),
		CXS: gridEdges(m.CW, g),
		ByY: makeBilinearAxis(m.H, g),
		BxY: makeBilinearAxis(m.W, g),
		ByC: makeBilinearAxis(m.CH, g),
		BxC: makeBilinearAxis(m.CW, g),
	}
}

// --- Pure Per-Cell RF Noise & Chroma Anomaly Scoring ---

// cellMetrics holds masked per-cell measurements before cleaner threshold mapping.
type cellMetrics struct {
	Grid       int
	CellExc    []float32 // horizontal excess HF per cell (non-OSD pixels)
	ChromaDiff []float32 // mean |Cb_o-Cb_c| + |Cr_o-Cr_c| per cell
	OrigSat    []float32 // mean orig chroma deviation per cell
	CleanSat   []float32 // mean clean chroma deviation per cell
}

//nolint:funlen // Keep the prototype cell stencil and chroma sampling loops together, preserving float32 evaluation order.
func measureCellMetrics(cur *frame, cleanCb, cleanCr []uint8, m videoMeta, geom gridGeometry) cellMetrics {
	G := geom.G
	cm := cellMetrics{
		Grid:       G,
		CellExc:    make([]float32, G*G),
		ChromaDiff: make([]float32, G*G),
		OrigSat:    make([]float32, G*G),
		CleanSat:   make([]float32, G*G),
	}
	if G <= 0 {
		return cm
	}
	W, H, CW := m.W, m.H, m.CW
	yPlane, osd := cur.Y, cur.OSD
	for gy := 0; gy < G; gy++ {
		y0, y1 := max(1, geom.YS[gy]), min(H-1, geom.YS[gy+1])
		cy0, cy1 := geom.CYS[gy], geom.CYS[gy+1]
		for gx := 0; gx < G; gx++ {
			x0, x1 := max(1, geom.XS[gx]), min(W-1, geom.XS[gx+1])
			var excSum float32
			valid := 0
			for y := y0; y < y1; y++ {
				row := y * W
				up := row - W
				dn := row + W
				for x := x0; x < x1; x++ {
					i := row + x
					if osd[i] != 0 || osd[i-1] != 0 || osd[i+1] != 0 || osd[up+x] != 0 || osd[dn+x] != 0 {
						continue
					}
					y0v := 2 * int(yPlane[i])
					hfx := float32(absInt(y0v-int(yPlane[i-1])-int(yPlane[i+1]))) * 0.5
					hfy := float32(absInt(y0v-int(yPlane[up+x])-int(yPlane[dn+x]))) * 0.5
					if exc := hfx - 2.0*hfy; exc > 0 {
						excSum += exc
					}
					valid++
				}
			}
			c := gy*G + gx
			if valid > 4 {
				cm.CellExc[c] = excSum / float32(valid)
			}

			cx0, cx1 := geom.CXS[gx], geom.CXS[gx+1]
			var cdSum, soSum, scSum int
			cnt := 0
			for cy := cy0; cy < cy1; cy++ {
				crow := cy * CW
				for cx := cx0; cx < cx1; cx++ {
					ci := crow + cx
					cbo, cro := int(cur.Cb[ci]), int(cur.Cr[ci])
					cbc, crc := int(cleanCb[ci]), int(cleanCr[ci])
					cdSum += absInt(cbo-cbc) + absInt(cro-crc)
					soSum += absInt(cbo-128) + absInt(cro-128)
					scSum += absInt(cbc-128) + absInt(crc-128)
					cnt++
				}
			}
			if cnt > 0 {
				invC := float32(1.0) / float32(cnt)
				cm.ChromaDiff[c] = float32(cdSum) * invC
				cm.OrigSat[c] = float32(soSum) * invC
				cm.CleanSat[c] = float32(scSum) * invC
			}
		}
	}
	return cm
}

// scoreCells maps physical cellMetrics into [0,1] luma and chroma blend weights.
func scoreCells(
	cur *frame,
	cleanCb, cleanCr []uint8,
	m videoMeta,
	geom gridGeometry,
	lo, hi float32,
	rawLuma, rawChroma []float32,
) {
	G := geom.G
	if G <= 0 || hi <= lo {
		return
	}
	cm := measureCellMetrics(cur, cleanCb, cleanCr, m, geom)
	mapMetricsToAlpha(cm, cur.IsMono, lo, hi, rawLuma, rawChroma)
}

func mapMetricsToAlpha(cm cellMetrics, isMono bool, lo, hi float32, rawLuma, rawChroma []float32) {
	invSpan := float32(1.0) / (hi - lo)
	for i := 0; i < cm.Grid*cm.Grid; i++ {
		al := (cm.CellExc[i] - lo) * invSpan
		if al < 0 {
			al = 0
		} else if al > 1 {
			al = 1
		}
		if isMono && al < 0.75 {
			al = 0.75
		}
		rawLuma[i] = al

		ac := (cm.ChromaDiff[i] - 1.5) * (1.0 / 4.5)
		if ac < 0 {
			ac = 0
		} else if ac > 1 {
			ac = 1
		}
		if isMono || (cm.OrigSat[i] < 3.0 && cm.CleanSat[i] > 5.0) {
			ac = 1.0
		}
		rawChroma[i] = ac
	}
}

// blendYUVWithAlpha blends orig <-> clean in-place on dstY/dstCb/dstCr using bilinearly
// upsampled GxG alpha grids. Pure & stateless (usable by both streaming and contact sheets).
func blendYUVWithAlpha(
	origY, origCb, origCr []uint8,
	dstY, dstCb, dstCr []uint8,
	m videoMeta,
	geom gridGeometry,
	alphaLuma, alphaChroma []float32,
) {
	G := geom.G
	W, H := m.W, m.H
	for y := 0; y < H; y++ {
		gy0, gy1, fy := geom.ByY.i0[y], geom.ByY.i1[y], geom.ByY.f1[y]
		fy0 := 1.0 - fy
		r0, r1 := gy0*G, gy1*G
		pRow := y * W
		for x := 0; x < W; x++ {
			gx0, gx1, fx := geom.BxY.i0[x], geom.BxY.i1[x], geom.BxY.f1[x]
			a0 := alphaLuma[r0+gx0] + fx*(alphaLuma[r0+gx1]-alphaLuma[r0+gx0])
			a1 := alphaLuma[r1+gx0] + fx*(alphaLuma[r1+gx1]-alphaLuma[r1+gx0])
			alpha := fy0*a0 + fy*a1
			if alpha <= 0.002 {
				dstY[pRow+x] = origY[pRow+x]
			} else if alpha < 0.998 {
				yo := float32(origY[pRow+x])
				yc := float32(dstY[pRow+x])
				dstY[pRow+x] = clampU8f32(yo + alpha*(yc-yo))
			}
		}
	}
	CW, CH := m.CW, m.CH
	for y := 0; y < CH; y++ {
		gy0, gy1, fy := geom.ByC.i0[y], geom.ByC.i1[y], geom.ByC.f1[y]
		fy0 := 1.0 - fy
		r0, r1 := gy0*G, gy1*G
		cRow := y * CW
		for x := 0; x < CW; x++ {
			gx0, gx1, fx := geom.BxC.i0[x], geom.BxC.i1[x], geom.BxC.f1[x]
			a0 := alphaChroma[r0+gx0] + fx*(alphaChroma[r0+gx1]-alphaChroma[r0+gx0])
			a1 := alphaChroma[r1+gx0] + fx*(alphaChroma[r1+gx1]-alphaChroma[r1+gx0])
			alpha := fy0*a0 + fy*a1
			if alpha <= 0.002 {
				dstCb[cRow+x] = origCb[cRow+x]
				dstCr[cRow+x] = origCr[cRow+x]
			} else if alpha < 0.998 {
				cbo, cbc := float32(origCb[cRow+x]), float32(dstCb[cRow+x])
				cro, crc := float32(origCr[cRow+x]), float32(dstCr[cRow+x])
				dstCb[cRow+x] = clampU8f32(cbo + alpha*(cbc-cbo))
				dstCr[cRow+x] = clampU8f32(cro + alpha*(crc-cro))
			}
		}
	}
}

// --- Stage 1 (Sequential): Temporal Cell-Adaptive Blender ---

type temporalAdaptiveBlender struct {
	m              videoMeta
	geom           gridGeometry
	emaLuma        []float32
	emaChroma      []float32
	hasEMA         bool
	expectedIdx    int
	frames         int64
	sumLumaClean   float64
	sumChromaClean float64
}

func newTemporalAdaptiveBlender(m videoMeta, geom gridGeometry) *temporalAdaptiveBlender {
	b := &temporalAdaptiveBlender{m: m, geom: geom}
	if geom.G > 0 {
		b.emaLuma = make([]float32, geom.G*geom.G)
		b.emaChroma = make([]float32, geom.G*geom.G)
	}
	return b
}

// Step enforces strict sequential frame ordering, updates fast-attack/smooth-release EMA,
// and blends orig <-> clean on dstY/dstCb/dstCr. Returns per-frame mean luma/chroma blend.
func (b *temporalAdaptiveBlender) Step(idx int, orig *frame, dstY, dstCb, dstCr []uint8, rawLuma, rawChroma []float32) (lumaMean, chromaMean float32, err error) {
	if idx != b.expectedIdx {
		return 0, 0, fmt.Errorf("temporalAdaptiveBlender: out-of-order frame %d (expected %d)", idx, b.expectedIdx)
	}
	b.expectedIdx++
	b.frames++

	G := b.geom.G
	if G <= 0 || orig == nil || len(rawLuma) != G*G {
		b.sumLumaClean += 1.0
		b.sumChromaClean += 1.0
		return 1.0, 1.0, nil
	}

	const attack = float32(0.95)
	const release = float32(0.25)
	var lSum, cSum float64
	if !b.hasEMA {
		copy(b.emaLuma, rawLuma)
		copy(b.emaChroma, rawChroma)
		b.hasEMA = true
		for i := 0; i < G*G; i++ {
			lSum += float64(b.emaLuma[i])
			cSum += float64(b.emaChroma[i])
		}
	} else {
		for i := 0; i < G*G; i++ {
			rl, el := rawLuma[i], b.emaLuma[i]
			if rl > el {
				el += attack * (rl - el)
			} else {
				el += release * (rl - el)
			}
			b.emaLuma[i] = el
			lSum += float64(el)

			rc, ec := rawChroma[i], b.emaChroma[i]
			if rc > ec {
				ec += attack * (rc - ec)
			} else {
				ec += release * (rc - ec)
			}
			b.emaChroma[i] = ec
			cSum += float64(ec)
		}
	}
	invN := 1.0 / float64(G*G)
	lm := lSum * invN
	cm := cSum * invN
	b.sumLumaClean += lm
	b.sumChromaClean += cm

	blendYUVWithAlpha(orig.Y, orig.Cb, orig.Cr, dstY, dstCb, dstCr, b.m, b.geom, b.emaLuma, b.emaChroma)
	return float32(lm), float32(cm), nil
}

// --- Stage 3 (Sequential or Stateless): OSD Compositor & Damaged-OSD Cache ---

type osdCompositor struct {
	m                videoMeta
	osdMap           *osdMap
	restore          bool
	cacheKind        []uint8
	cacheY           []uint8
	cacheValid       []bool
	cacheAge         []int
	osdRestoredCells int64
}

func newOSDCompositor(m videoMeta, om *osdMap, restore bool) *osdCompositor {
	oc := &osdCompositor{m: m, osdMap: om, restore: restore}
	if om != nil && restore {
		oc.cacheKind = make([]uint8, m.N)
		oc.cacheY = make([]uint8, m.N)
		oc.cacheValid = make([]bool, om.Grid*om.Grid)
		oc.cacheAge = make([]int, om.Grid*om.Grid)
	}
	return oc
}

// Composite stamps ungraded live OSD pixels back on top (including the 2px Zone pad!)
// and, when restore is enabled, repairs genuinely damaged OSD cells using om.Grid scores
// (independent of whether adaptive luma blending cfg.Grid is 0 or 64!).
func (oc *osdCompositor) Composite(cur *frame, dstY, dstCb, dstCr []uint8, osdScores []float32) int {
	if cur == nil {
		return 0
	}
	// 1. Always restore EVERY ungraded live OSD pixel (fixes 2px om.Zone overhang leak).
	oc.stampLiveOSD(cur, dstY, dstCb, dstCr)

	if oc.osdMap == nil || !oc.restore {
		return 0
	}
	om := oc.osdMap
	OG := om.Grid
	geom := om.Geom
	hasScores := len(osdScores) == OG*OG
	restoredThisFrame := 0

	for gy := 0; gy < OG; gy++ {
		y0, y1 := geom.YS[gy], geom.YS[gy+1]
		for gx := 0; gx < OG; gx++ {
			c := gy*OG + gx
			if !om.Cells[c] {
				continue
			}
			x0, x1 := geom.XS[gx], geom.XS[gx+1]

			liveWhite := oc.countLiveWhite(cur, x0, x1, y0, y1)
			var noiseScore float32
			if hasScores {
				noiseScore = osdScores[c]
			}
			isStatic := om.Static[c]
			damaged := osdCellDamaged(cur.IsMono, isStatic, noiseScore, liveWhite, om.SeedWhite, c)

			if !damaged {
				oc.noteHealthyCell(cur, c, x0, x1, y0, y1, liveWhite, isStatic)
				continue
			}

			if isStatic {
				oc.restoreStaticCell(dstY, dstCb, dstCr, x0, x1, y0, y1)
				restoredThisFrame++
				oc.osdRestoredCells++
			} else if oc.cacheValid[c] && oc.cacheAge[c] <= 12 {
				oc.restoreCachedCell(cur, dstY, dstCb, dstCr, x0, x1, y0, y1)
				oc.cacheAge[c]++
				restoredThisFrame++
				oc.osdRestoredCells++
			}
		}
	}
	return restoredThisFrame
}

func (oc *osdCompositor) stampLiveOSD(cur *frame, dstY, dstCb, dstCr []uint8) {
	W, H, CW := oc.m.W, oc.m.H, oc.m.CW
	for y := 0; y < H; y++ {
		row := y * W
		crow := (y >> 1) * CW
		for x := 0; x < W; x++ {
			k := cur.OSD[row+x]
			if k != 0 {
				dstY[row+x] = cur.Y[row+x]
				if k == 1 {
					ci := crow + (x >> 1)
					dstCb[ci] = 128
					dstCr[ci] = 128
				}
			}
		}
	}
}

// noteHealthyCell refreshes the per-cell glyph cache from an undamaged cell.
func (oc *osdCompositor) noteHealthyCell(cur *frame, c, x0, x1, y0, y1, liveWhite int, isStatic bool) {
	W := oc.m.W
	if liveWhite >= 3 {
		for y := y0; y < y1; y++ {
			row := y * W
			for x := x0; x < x1; x++ {
				i := row + x
				oc.cacheKind[i] = cur.OSD[i]
				oc.cacheY[i] = cur.Y[i]
			}
		}
		oc.cacheValid[c] = true
		oc.cacheAge[c] = 0
	} else if !isStatic {
		oc.cacheValid[c] = false
		oc.cacheAge[c] = 0
	}
}

func (oc *osdCompositor) restoreStaticCell(dstY, dstCb, dstCr []uint8, x0, x1, y0, y1 int) {
	om := oc.osdMap
	W, CW := oc.m.W, oc.m.CW
	for y := y0; y < y1; y++ {
		row := y * W
		crow := (y >> 1) * CW
		for x := x0; x < x1; x++ {
			i := row + x
			k := om.SeedKind[i]
			if k != 0 {
				dstY[i] = om.SeedY[i]
				if k == 1 {
					ci := crow + (x >> 1)
					dstCb[ci] = 128
					dstCr[ci] = 128
				}
			}
		}
	}
}

func (oc *osdCompositor) restoreCachedCell(cur *frame, dstY, dstCb, dstCr []uint8, x0, x1, y0, y1 int) {
	W, CW := oc.m.W, oc.m.CW
	var bgSum, bgCnt int
	for y := y0; y < y1; y++ {
		row := y * W
		for x := x0; x < x1; x++ {
			i := row + x
			if cur.OSD[i] == 0 && oc.cacheKind[i] == 0 {
				bgSum += int(dstY[i])
				bgCnt++
			}
		}
	}
	bgY := uint8(100)
	if bgCnt > 0 {
		bgY = uint8(bgSum / bgCnt) //nolint:gosec // Mean of luma bytes remains in [0,255].
	}
	for y := y0; y < y1; y++ {
		row := y * W
		crow := (y >> 1) * CW
		for x := x0; x < x1; x++ {
			i := row + x
			k := oc.cacheKind[i]
			if k != 0 {
				dstY[i] = oc.cacheY[i]
				if k == 1 {
					ci := crow + (x >> 1)
					dstCb[ci] = 128
					dstCr[ci] = 128
				}
			} else if cur.OSD[i] != 0 {
				dstY[i] = bgY
			}
		}
	}
}

func (oc *osdCompositor) countLiveWhite(cur *frame, x0, x1, y0, y1 int) int {
	n := 0
	for y := y0; y < y1; y++ {
		row := y * oc.m.W
		for x := x0; x < x1; x++ {
			if cur.OSD[row+x] == 1 {
				n++
			}
		}
	}
	return n
}

func osdCellDamaged(mono, isStatic bool, noiseScore float32, liveWhite int, seedWhite []int, c int) bool {
	if isStatic {
		return mono || noiseScore >= 0.75 || (noiseScore >= 0.40 && liveWhite*4 < seedWhite[c])
	}
	return mono || noiseScore >= 0.90
}
