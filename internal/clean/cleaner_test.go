package clean

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanConfigValidate(t *testing.T) {
	t.Parallel()
	good := Config{
		Workers: 2, Mode: "full", Encoder: "x264", FocalPx: 170, Grid: 64,
		LumaLo: 2.5, LumaHi: 10.0, Grade: "natural", Timeout: time.Minute,
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("expected valid config, got: %v", err)
	}

	badCases := []struct {
		name string
		mod  func(*Config)
	}{
		{"bad mode", func(c *Config) { c.Mode = "ful" }},
		{"bad encoder", func(c *Config) { c.Encoder = "hevc" }},
		{"zero focal", func(c *Config) { c.FocalPx = 0 }},
		{"negative grid", func(c *Config) { c.Grid = -1 }},
		{"inverted thresholds", func(c *Config) { c.LumaLo = 10; c.LumaHi = 5 }},
		{"bad grade", func(c *Config) { c.Grade = "neon" }},
	}
	for _, tc := range badCases {
		c := good
		tc.mod(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected validation error, got nil", tc.name)
		}
	}
}

func TestBoxMeanTinyFrameNoPanic(t *testing.T) {
	t.Parallel()
	src := []float32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	dst := make([]float32, len(src))
	tmp := make([]float32, len(src))
	col := make([]float32, 4)
	boxMeanRowMajor(src, dst, tmp, col, 4, 4, 2)
	if dst[0] != src[0] || dst[15] != src[15] {
		t.Fatalf("expected safe passthrough on tiny frame, got %v", dst)
	}
}

func TestTemporalBlenderRejectsOutOfOrder(t *testing.T) {
	t.Parallel()
	m := videoMeta{W: 64, H: 64, CW: 32, CH: 32, N: 4096, CN: 1024}
	geom := newGridGeometry(m, 4)
	b := newTemporalAdaptiveBlender(m, geom)
	f := &frame{Idx: 2, Y: make([]uint8, m.N), Cb: make([]uint8, m.CN), Cr: make([]uint8, m.CN)}
	if _, _, err := b.Step(2, f, make([]uint8, m.N), make([]uint8, m.CN), make([]uint8, m.CN), make([]float32, 16), make([]float32, 16)); err == nil {
		t.Fatalf("expected out-of-order error when frame 2 passed before frame 0")
	}
}

func TestFallbackOSDInvariant(t *testing.T) {
	t.Parallel()
	m := videoMeta{W: 64, H: 64, CW: 32, CH: 32, N: 4096, CN: 1024}
	f := &frame{
		Y:   make([]uint8, m.N),
		OSD: make([]uint8, m.N),
		Cb:  make([]uint8, m.CN),
		Cr:  make([]uint8, m.CN),
	}
	for i := range f.Cb {
		f.Cb[i], f.Cr[i] = 128, 128
	}
	for i := range f.Y {
		f.Y[i] = 100
	}
	// Top strip white pixel and dark pixel
	f.Y[1*m.W+5] = 230
	f.Y[1*m.W+6] = 20
	detectFallbackStripOSD(f, m)
	if f.OSD[1*m.W+5] != 1 {
		t.Fatalf("expected bright OSD pixel == 1, got %d", f.OSD[1*m.W+5])
	}
	if f.OSD[1*m.W+6] != 2 {
		t.Fatalf("expected dark OSD pixel == 2 (not 1), got %d", f.OSD[1*m.W+6])
	}
}

func TestOSDCompositorProtects2pxOverhang(t *testing.T) {
	t.Parallel()
	m := videoMeta{W: 64, H: 64, CW: 32, CH: 32, N: 4096, CN: 1024}
	geom := newGridGeometry(m, 4)
	om := &osdMap{
		Grid:   4,
		Geom:   geom,
		Cells:  make([]bool, 16),
		Static: make([]bool, 16),
		Zone:   make([]uint8, m.N),
	}
	// Mark cell (0,0) only, put live OSD pixel inside 2px overhang in cell (0,1)
	om.Cells[0] = true
	cur := &frame{
		Y:   make([]uint8, m.N),
		OSD: make([]uint8, m.N),
		Cb:  make([]uint8, m.CN),
		Cr:  make([]uint8, m.CN),
	}
	overhangIdx := 2*m.W + geom.XS[1] + 1
	cur.Y[overhangIdx] = 240
	cur.OSD[overhangIdx] = 1

	dstY := make([]uint8, m.N)
	dstCb := make([]uint8, m.CN)
	dstCr := make([]uint8, m.CN)
	dstY[overhangIdx] = 150 // simulated graded value

	oc := newOSDCompositor(m, om, true)
	oc.Composite(cur, dstY, dstCb, dstCr, make([]float32, 16))
	if dstY[overhangIdx] != 240 {
		t.Fatalf("2px overhang OSD pixel leaked grade: got %d, want 240", dstY[overhangIdx])
	}
}

func TestAtomicReplaceFilePreservesExistingOnSwap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dst := filepath.Join(dir, "out.mp4")
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(dst, []byte("new-content")); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "new-content" {
		t.Fatalf("got %q err %v", string(got), err)
	}
}

func TestLoadGyroSpanRejectsBadFloatAndSorts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.csv")
	_ = os.WriteFile(badPath, []byte("time (us),gyroADC[0],gyroADC[1],gyroADC[2]\n0,1,2,3\n1000,bad,2,3\n"), 0o644)
	if _, err := loadGyroSpan(badPath, 0); err == nil {
		t.Fatalf("expected error on invalid gyro float")
	}

	unsortedPath := filepath.Join(dir, "unsorted.csv")
	_ = os.WriteFile(unsortedPath, []byte("time (us),gyroADC[0],gyroADC[1],gyroADC[2]\n2000,1,2,3\n1000,4,5,6\n3000,7,8,9\n"), 0o644)
	sp, err := loadGyroSpan(unsortedPath, 10.0)
	if err != nil {
		t.Fatalf("unsorted load failed: %v", err)
	}
	for i := 1; i < len(sp.Samples); i++ {
		if sp.Samples[i].T < sp.Samples[i-1].T {
			t.Fatalf("samples not sorted at %d", i)
		}
	}
}

func TestLimitedBufferCapsMemory(t *testing.T) {
	t.Parallel()
	b := newLimitedBuffer(8)
	_, _ = b.Write([]byte("0123456789abcdef"))
	if b.String() != "89abcdef" {
		t.Fatalf("got %q, want 89abcdef", b.String())
	}
}
