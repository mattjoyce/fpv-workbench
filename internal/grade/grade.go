// Package grade compiles colour recipes into pure YUV plane transforms.
package grade

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
)

// ControlPoint is a normalized [0,1] -> [0,1] tone-curve knot.
type ControlPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Spec is a declarative, serializable colour-grade recipe shared identically
// by cleaning and grading operations.
// Contract: applies to scene luma/chroma ONLY; OSD glyphs are composited after grading.
// Operates on full-range 8-bit Y [0,255] and centered Cb/Cr around 128.
type Spec struct {
	ID          string         `json:"id"`
	Label       string         `json:"label"`
	Description string         `json:"description"`
	Gamma       float64        `json:"gamma,omitempty"`      // > 0, default 1.0 (applied before contrast/lift if Points empty)
	Contrast    float64        `json:"contrast,omitempty"`   // default 1.0
	Brightness  float64        `json:"brightness,omitempty"` // additive offset in [-1,1], default 0.0
	Points      []ControlPoint `json:"points,omitempty"`     // optional monotone cubic spline knots (overrides gamma/contrast/brightness if >=2)
	Saturation  float64        `json:"saturation"`           // chroma scale around 128, default 1.0
	Warmth      float64        `json:"warmth,omitempty"`     // subtle Cr shift (+warm / -cool) in [-20,20]
	Tint        float64        `json:"tint,omitempty"`       // subtle Cb shift (+blue / -yellow) in [-20,20]
	Sharpen     float64        `json:"sharpen,omitempty"`    // optional light scene-only unsharp amount [0,1]
}

// LUT is the compiled, immutable runtime form of a Spec.
type LUT struct {
	Spec     Spec
	Enabled  bool
	YLUT     [256]uint8
	SatScale float32
	CrShift  float32
	CbShift  float32
	Sharpen  float32
}

// presets is the single canonical registry of named grade recipes.
var presets = []Spec{
	{
		ID:          "none",
		Label:       "Clean (No Grade)",
		Description: "Cleaned scene with no tone or colour adjustments",
		Gamma:       1.0,
		Contrast:    1.0,
		Saturation:  1.0,
	},
	{
		ID:          "natural",
		Label:       "Natural",
		Description: "Gentle gamma lift, mild contrast, +15% saturation",
		Points: []ControlPoint{
			{0.00, 0.00},
			{0.25, 0.30},
			{0.55, 0.61},
			{0.85, 0.89},
			{1.00, 1.00},
		},
		Saturation: 1.15,
	},
	{
		ID:          "shadow",
		Label:       "Shadow Lift (Dawn)",
		Description: "Lifts dark trees/shadows while holding bright sky",
		Points: []ControlPoint{
			{0.00, 0.00},
			{0.22, 0.32},
			{0.55, 0.63},
			{0.85, 0.89},
			{1.00, 1.00},
		},
		Saturation: 1.18,
	},
	{
		ID:          "punchy",
		Label:       "Punchy + Crisp",
		Description: "S-curve depth, +14% saturation, light scene micro-contrast",
		Points: []ControlPoint{
			{0.00, 0.00},
			{0.14, 0.12},
			{0.50, 0.57},
			{0.84, 0.92},
			{1.00, 1.00},
		},
		Saturation: 1.14,
		Sharpen:    0.25,
	},
	{
		ID:          "daylight",
		Label:       "Bright & Vibrant",
		Description: "Brighter midtones, +35% saturation, mild crispness",
		Points: []ControlPoint{
			{0.00, 0.00},
			{0.25, 0.35},
			{0.55, 0.67},
			{0.85, 0.93},
			{1.00, 1.00},
		},
		Saturation: 1.35,
		Sharpen:    0.20,
	},
}

// IDs returns all canonical preset IDs in registry order.
func IDs() []string {
	ids := make([]string, len(presets))
	for i, g := range presets {
		ids[i] = g.ID
	}
	return ids
}

// Lookup resolves a preset name, inline JSON Spec, or @path/to/grade.json.
func Lookup(spec string) (Spec, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		s = "none"
	}
	if strings.HasPrefix(s, "{") {
		// A field the JSON omits keeps its default: saturation 1 leaves colour
		// alone, where 0 would turn the clip grey. An explicit 0 still does.
		g := Spec{Saturation: 1}
		if err := json.Unmarshal([]byte(s), &g); err != nil {
			return Spec{}, fmt.Errorf("parse inline grade JSON: %w", err)
		}
		if g.ID == "" {
			g.ID = "custom"
		}
		if g.Label == "" {
			g.Label = "Custom"
		}
		if err := g.Validate(); err != nil {
			return Spec{}, err
		}
		return g, nil
	}
	if strings.HasPrefix(s, "@") {
		raw, err := os.ReadFile(s[1:])
		if err != nil {
			return Spec{}, fmt.Errorf("read grade file %s: %w", s[1:], err)
		}
		// A field the JSON omits keeps its default: saturation 1 leaves colour
		// alone, where 0 would turn the clip grey. An explicit 0 still does.
		g := Spec{Saturation: 1}
		if err := json.Unmarshal(raw, &g); err != nil {
			return Spec{}, fmt.Errorf("parse grade file %s: %w", s[1:], err)
		}
		if g.ID == "" {
			g.ID = "custom"
		}
		if g.Label == "" {
			g.Label = g.ID
		}
		if err := g.Validate(); err != nil {
			return Spec{}, err
		}
		return g, nil
	}
	for _, g := range presets {
		if g.ID == s {
			return g, nil
		}
	}
	return Spec{}, fmt.Errorf("unknown grade %q (expected one of %s, JSON object, or @file.json)", s, strings.Join(IDs(), ", "))
}

// Validate checks all numeric invariants of a Spec before compilation.
func (g Spec) Validate() error {
	if g.Saturation < 0 || g.Saturation > 3.0 || math.IsNaN(g.Saturation) || math.IsInf(g.Saturation, 0) {
		return fmt.Errorf("grade %q: saturation %.3f out of range [0, 3]", g.ID, g.Saturation)
	}
	if g.Sharpen < 0 || g.Sharpen > 1.0 || math.IsNaN(g.Sharpen) || math.IsInf(g.Sharpen, 0) {
		return fmt.Errorf("grade %q: sharpen %.3f out of range [0, 1]", g.ID, g.Sharpen)
	}
	if g.Warmth < -40 || g.Warmth > 40 || math.IsNaN(g.Warmth) {
		return fmt.Errorf("grade %q: warmth %.3f out of range [-40, 40]", g.ID, g.Warmth)
	}
	if g.Tint < -40 || g.Tint > 40 || math.IsNaN(g.Tint) {
		return fmt.Errorf("grade %q: tint %.3f out of range [-40, 40]", g.ID, g.Tint)
	}
	if len(g.Points) > 0 {
		if len(g.Points) < 2 {
			return fmt.Errorf("grade %q: spline requires at least 2 control points", g.ID)
		}
		for i, p := range g.Points {
			if math.IsNaN(p.X) || math.IsNaN(p.Y) || p.X < 0 || p.X > 1 || p.Y < 0 || p.Y > 1 {
				return fmt.Errorf("grade %q: control point %d (%.3f, %.3f) out of [0,1]", g.ID, i, p.X, p.Y)
			}
			if i > 0 && p.X <= g.Points[i-1].X {
				return fmt.Errorf("grade %q: control points must have strictly increasing X (pt %d: %.4f <= %.4f)", g.ID, i, p.X, g.Points[i-1].X)
			}
		}
	} else {
		if g.Gamma < 0 || g.Gamma > 5.0 || math.IsNaN(g.Gamma) {
			return fmt.Errorf("grade %q: gamma %.3f out of range (0, 5]", g.ID, g.Gamma)
		}
		if g.Contrast < 0 || g.Contrast > 3.0 || math.IsNaN(g.Contrast) {
			return fmt.Errorf("grade %q: contrast %.3f out of range [0, 3]", g.ID, g.Contrast)
		}
		if g.Brightness < -1.0 || g.Brightness > 1.0 || math.IsNaN(g.Brightness) {
			return fmt.Errorf("grade %q: brightness %.3f out of range [-1, 1]", g.ID, g.Brightness)
		}
	}
	return nil
}

// monotoneCubicSpline implements Fritsch-Carlson monotone piecewise cubic Hermite interpolation.
// Guarantees C1 continuity with zero overshoot or banding kinks between control points.
type monotoneCubicSpline struct {
	pts []ControlPoint
	m   []float64 // tangents at each knot
}

func newMonotoneCubicSpline(pts []ControlPoint) (monotoneCubicSpline, error) {
	n := len(pts)
	if n < 2 {
		return monotoneCubicSpline{}, fmt.Errorf("spline needs >= 2 points, got %d", n)
	}
	d := make([]float64, n-1)
	dx := make([]float64, n-1)
	for i := 0; i < n-1; i++ {
		h := pts[i+1].X - pts[i].X
		if h <= 0 {
			return monotoneCubicSpline{}, fmt.Errorf("non-increasing spline knot X at index %d", i+1)
		}
		dx[i] = h
		d[i] = (pts[i+1].Y - pts[i].Y) / h
	}
	m := make([]float64, n)
	m[0] = d[0]
	m[n-1] = d[n-2]
	for i := 1; i < n-1; i++ {
		if d[i-1]*d[i] <= 0 {
			m[i] = 0
		} else {
			w1 := 2*dx[i] + dx[i-1]
			w2 := dx[i] + 2*dx[i-1]
			m[i] = (w1 + w2) / (w1/d[i-1] + w2/d[i])
		}
	}
	// Fritsch-Carlson overshoot clamp
	for i := 0; i < n-1; i++ {
		if math.Abs(d[i]) < 1e-12 {
			m[i] = 0
			m[i+1] = 0
			continue
		}
		alpha := m[i] / d[i]
		beta := m[i+1] / d[i]
		r2 := alpha*alpha + beta*beta
		if r2 > 9.0 {
			tau := 3.0 / math.Sqrt(r2)
			m[i] = tau * alpha * d[i]
			m[i+1] = tau * beta * d[i]
		}
	}
	cp := make([]ControlPoint, n)
	copy(cp, pts)
	return monotoneCubicSpline{pts: cp, m: m}, nil
}

func (s monotoneCubicSpline) eval(x float64) float64 {
	pts := s.pts
	n := len(pts)
	if x <= pts[0].X {
		return pts[0].Y
	}
	if x >= pts[n-1].X {
		return pts[n-1].Y
	}
	// Binary search for segment [i, i+1]
	lo, hi := 0, n-1
	for lo+1 < hi {
		mid := (lo + hi) >> 1
		if pts[mid].X <= x {
			lo = mid
		} else {
			hi = mid
		}
	}
	h := pts[lo+1].X - pts[lo].X
	t := (x - pts[lo].X) / h
	t2 := t * t
	t3 := t2 * t
	h00 := 2*t3 - 3*t2 + 1
	h10 := t3 - 2*t2 + t
	h01 := -2*t3 + 3*t2
	h11 := t3 - t2
	v := h00*pts[lo].Y + h10*h*s.m[lo] + h01*pts[lo+1].Y + h11*h*s.m[lo+1]
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Compile validates and compiles a Spec into a fast runtime LUT.
func (g Spec) Compile() (LUT, error) {
	if err := g.Validate(); err != nil {
		return LUT{}, err
	}
	lut := LUT{
		Spec:     g,
		SatScale: float32(g.Saturation),
		CrShift:  float32(g.Warmth),
		CbShift:  float32(g.Tint),
		Sharpen:  float32(g.Sharpen),
	}
	if g.Saturation == 0 && len(g.Points) == 0 && g.Gamma == 0 && g.Contrast == 0 && g.ID == "none" {
		lut.SatScale = 1.0
	}
	identityY := true
	if len(g.Points) >= 2 {
		sp, err := newMonotoneCubicSpline(g.Points)
		if err != nil {
			return LUT{}, err
		}
		for i := 0; i < 256; i++ {
			out := clampU8(float32(sp.eval(float64(i)/255.0) * 255.0))
			lut.YLUT[i] = out
			if int(out) != i {
				identityY = false
			}
		}
	} else {
		gamma := g.Gamma
		if gamma <= 0 {
			gamma = 1.0
		}
		contrast := g.Contrast
		if contrast == 0 {
			contrast = 1.0
		}
		for i := 0; i < 256; i++ {
			v := float64(i) / 255.0
			if gamma != 1.0 {
				v = math.Pow(v, 1.0/gamma)
			}
			v = (v-0.5)*contrast + 0.5 + g.Brightness
			out := clampU8(float32(v * 255.0))
			lut.YLUT[i] = out
			if int(out) != i {
				identityY = false
			}
		}
	}
	lut.Enabled = !identityY || lut.SatScale != 1.0 || lut.CrShift != 0 || lut.CbShift != 0 || lut.Sharpen > 0
	return lut, nil
}

// ApplyScene applies the compiled grade in-place to Y/Cb/Cr scene planes.
// Caller is responsible for compositing ungraded OSD pixels afterward.
func (g LUT) ApplyScene(y, cb, cr []uint8, w, h int, tmpY []uint8) {
	if !g.Enabled {
		return
	}
	lut := &g.YLUT
	for i := range y {
		y[i] = lut[y[i]]
	}
	if g.Sharpen > 0.001 && w >= 4 && h >= 4 {
		// Mild 3x3 cross unsharp on scene luma only (noise-gated with |detail| > 2.5)
		src := tmpY
		if len(src) < len(y) {
			src = make([]uint8, len(y))
		}
		copy(src, y)
		amt := g.Sharpen
		for yy := 1; yy < h-1; yy++ {
			row := yy * w
			up := row - w
			dn := row + w
			for xx := 1; xx < w-1; xx++ {
				i := row + xx
				blur := 0.25*float32(src[i]) + 0.1875*(float32(src[i-1])+float32(src[i+1])+float32(src[up+xx])+float32(src[dn+xx]))
				// Cross average weighted 4/16 center + 3/16 each cardinal = 1.0
				detail := float32(src[i]) - blur
				if detail > 2.5 || detail < -2.5 {
					y[i] = clampU8(float32(src[i]) + amt*detail)
				}
			}
		}
	}
	if g.SatScale != 1.0 || g.CbShift != 0 || g.CrShift != 0 {
		s := g.SatScale
		cbOff := g.CbShift
		crOff := g.CrShift
		for i := range cb {
			cb[i] = clampU8(128.0 + s*(float32(cb[i])-128.0) + cbOff)
			cr[i] = clampU8(128.0 + s*(float32(cr[i])-128.0) + crOff)
		}
	}
}

func clampU8(v float32) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v + 0.5)
}
