package clip

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/testutil/audiotest"
)

// The gains of the pan filter, out of one output channel's expression.
func gains(t *testing.T, expr string) (g [4]float64) {
	t.Helper()
	for _, term := range strings.Split(strings.ReplaceAll(expr, "-", "+-"), "+") {
		if term == "" {
			continue
		}
		v, c, ok := strings.Cut(term, "*c")
		n, err := strconv.Atoi(c)
		if !ok || err != nil {
			t.Fatalf("term %q of %q", term, expr)
		}
		if g[n], err = strconv.ParseFloat(v, 64); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

// A source at the side, as cardioid capsules on a tetrahedron hear it: it is
// all in that side's channel and none in the other, and a source ahead is in
// both alike.
func TestStereoPanIsTwoSidewaysCardioids(t *testing.T) {
	t.Parallel()
	r3 := 1 / math.Sqrt(3)
	// The capsules' directions, x ahead and y left, for FLU, FRD, BLD and BRU.
	x := [4]float64{r3, r3, -r3, -r3}
	y := [4]float64{r3, -r3, r3, -r3}
	heard := func(pan [4]float64, sx, sy float64) (v float64) {
		for i := range pan {
			v += pan[i] * 0.5 * (1 + x[i]*sx + y[i]*sy)
		}
		return v
	}
	for _, tc := range []struct {
		mic   string
		leftY float64 // which side of the mic the left channel hears
	}{
		{"Upright", 1}, {"", 1}, {"Endfire", 1}, {"Upside Down", -1}, {"Endfire Inverted", -1},
	} {
		parts := strings.Split(stereoPan(tc.mic), "|")
		if len(parts) != 3 || parts[0] != "pan=stereo" {
			t.Fatal(parts)
		}
		l, r := gains(t, strings.TrimPrefix(parts[1], "c0=")), gains(t, strings.TrimPrefix(parts[2], "c1="))
		for _, c := range []struct {
			name      string
			got, want float64
		}{
			{"left, source on its side", heard(l, 0, tc.leftY), 1},
			{"right, source on the left's side", heard(r, 0, tc.leftY), 0},
			{"left, source on the other side", heard(l, 0, -tc.leftY), 0},
			{"right, source on its side", heard(r, 0, -tc.leftY), 1},
			{"left, source ahead", heard(l, 1, 0), 0.5},
			{"right, source ahead", heard(r, 1, 0), 0.5},
		} {
			if math.Abs(c.got-c.want) > 1e-5 {
				t.Errorf("%q %s: %f, want %f", tc.mic, c.name, c.got, c.want)
			}
		}
	}
}

// A file that does not say its channels are the four capsules is not mixed, and
// no tool is run on it.
func TestMixRefusesWhatIsNotAFormat(t *testing.T) {
	t.Parallel()
	for name, spec := range map[string]audiotest.Spec{
		"other tracks": {Seconds: 0.01, Tracks: []string{"W", "Y", "Z", "X"}},
		"stereo":       {Seconds: 0.01, Tracks: []string{"L", "R"}},
		"no names":     {Seconds: 0.01, Tracks: []string{}},
	} {
		input := filepath.Join(t.TempDir(), "clip.wav")
		if err := os.WriteFile(input, spec.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		err := mix(t.Context(), "absent-ffmpeg", Staged{Input: input, Work: filepath.Dir(input)}, nil)
		if err == nil || !strings.Contains(err.Error(), "A-format") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
