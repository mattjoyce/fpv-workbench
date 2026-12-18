package grade

import "testing"

func TestGradeSplineMonotoneAndValid(t *testing.T) {
	t.Parallel()
	for _, spec := range presets {
		lut, err := spec.Compile()
		if err != nil {
			t.Fatalf("presets[%q].Compile(): %v", spec.ID, err)
		}
		if spec.ID == "none" && lut.Enabled {
			t.Fatalf("none grade should not be enabled")
		}
		// Monotone non-decreasing LUT invariant across all presets
		for i := 1; i < 256; i++ {
			if lut.YLUT[i] < lut.YLUT[i-1] {
				t.Fatalf("grade %q LUT not monotone at %d: %d < %d", spec.ID, i, lut.YLUT[i], lut.YLUT[i-1])
			}
		}
	}

	// Inline JSON custom grade
	g, err := Lookup(`{"id":"test","points":[{"x":0,"y":0},{"x":0.5,"y":0.65},{"x":1,"y":1}],"saturation":1.2}`)
	if err != nil {
		t.Fatalf("inline JSON grade failed: %v", err)
	}
	lut, err := g.Compile()
	if err != nil || !lut.Enabled || lut.YLUT[128] <= 150 {
		t.Fatalf("unexpected compiled custom LUT: err=%v enabled=%v y128=%d", err, lut.Enabled, lut.YLUT[128])
	}

	// Reject duplicate X / non-monotonic X
	bad := Spec{ID: "bad", Points: []ControlPoint{{0, 0}, {0.5, 0.5}, {0.5, 0.7}, {1, 1}}, Saturation: 1.0}
	if _, err := bad.Compile(); err == nil {
		t.Fatalf("expected error on duplicate spline X")
	}
}
