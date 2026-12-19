//go:build oraclecache

package quality

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"

	picturestats "github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

var oracleCache = flag.String("oracle-cache", "", "read-only cache containing index.json")
var oracleOutput = flag.String("oracle-output", "", "write full replay JSON here")
var oracleFlags = flag.String("oracle-flags", "", "write regional and row-shift flagged frame details")

var oracleFrames = flag.String("oracle-frames", "", "write adapted full-clip measures here")

var oracleRegenerate = flag.Bool("oracle-regenerate", false, "replace committed oracle fixture and baselines")

// TestReplayCache never decodes media. It reads and verifies one cache output
// at a time, then uses the production adapter and complete-session analysis.
func TestReplayCache(t *testing.T) {
	if *oracleCache == "" {
		t.Skip("supply -oracle-cache")
	}
	var index []struct {
		Job, File, SHA256 string
		Entry             string `json:"cache_entry"`
	}
	readOracleJSON(t, filepath.Join(*oracleCache, "index.json"), &index)
	logs := map[string]map[string]traces.Log{}
	hashes := map[string]string{}
	for _, e := range index {
		dir := filepath.Join(*oracleCache, e.Entry)
		var manifest struct {
			JobVersion   string `json:"job_version"`
			Result       string
			OutputSHA256 string `json:"output_sha256"`
			SourceSHA256 string `json:"source_sha256"`
		}
		readOracleJSON(t, filepath.Join(dir, "manifest.json"), &manifest)
		if e.Job == "picture-stats" && manifest.JobVersion != picturestats.Version {
			t.Fatalf("stale picture version %s, need %s", manifest.JobVersion, picturestats.Version)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "output"))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if manifest.Result != "ok" || hex.EncodeToString(sum[:]) != manifest.OutputSHA256 || manifest.SourceSHA256 != e.SHA256 {
			t.Fatalf("unverified %s", e.Entry)
		}
		f, err := os.Open(filepath.Join(dir, "output"))
		if err != nil {
			t.Fatal(err)
		}
		data, err := traces.Read(f)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		if len(data.Logs) != 1 {
			t.Fatal("expected one cache log")
		}
		if logs[e.File] == nil {
			logs[e.File] = map[string]traces.Log{}
		}
		logs[e.File][e.Job] = data.Logs[0]
		hashes[e.File] = e.SHA256
	}
	var clips []Clip
	for file, jobs := range logs {
		motion := jobs["camera-motion"]
		c, err := PictureClip(file, jobs["picture-stats"], &motion)
		if err != nil {
			t.Fatal(err)
		}
		clips = append(clips, c)
	}
	slices.SortFunc(clips, func(a, b Clip) int { return cmp.Compare(a.ID, b.ID) })
	if *oracleFrames != "" {
		writeOracleJSON(t, *oracleFrames, clips)
	}
	results, err := Analyze(clips, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	if *oracleFlags != "" {
		var flags []struct {
			File                           string
			Frame                          int
			Burst                          *float64
			Match                          *float64
			ColourNoise, Tearing, RowShift bool
		}
		for _, c := range clips {
			var b *Baseline
			for _, r := range results {
				if r.ID == c.ID {
					b = r.Baseline
				}
			}
			for i, f := range c.Frames {
				sig := signatures(f, frameBaseline(c, i, b, DefaultParams()), DefaultParams())
				if sig.regional || sig.rowShift {
					flags = append(flags, struct {
						File                           string
						Frame                          int
						Burst                          *float64
						Match                          *float64
						ColourNoise, Tearing, RowShift bool
					}{c.ID, i, f.ChromaBurst, f.Match, sig.colourNoise, sig.tearing, sig.rowShift})
				}
			}
		}
		writeOracleJSON(t, *oracleFlags, flags)
	}
	for _, c := range clips {
		match := []float64{}
		for _, f := range c.Frames {
			if f.Match != nil {
				match = append(match, *f.Match)
			}
		}
		t.Logf("%s clip match median %.3f", c.ID, middle(match))
		seconds := []int{}
		switch c.ID {
		case "VID00002.mov":
			seconds = []int{244, 245, 257}
		case "VID00003.mov":
			seconds = []int{61, 62, 63, 64, 113, 166}
		case "VID00004.mov":
			seconds = []int{221, 235, 298, 299, 300, 301}
		case "VID00005.mov":
			seconds = []int{25, 30, 87, 133, 166, 246}
		case "VID00006.mov":
			seconds = []int{27, 76, 140, 158, 258}
		}
		for _, n := range seconds {
			matches, rows, excess, chroma := []float64{}, []float64{}, []float64{}, []float64{}
			low := 0
			for i, f := range c.Frames {
				if int(int64(i)*int64(c.FPSDen)/int64(c.FPSNum)) != n {
					continue
				}
				if f.Match != nil {
					matches = append(matches, *f.Match)
					if *f.Match < DefaultParams().MatchMax {
						low++
					}
				}
				rows = append(rows, f.RowJit)
				excess = append(excess, f.HFExc)
				chroma = append(chroma, f.ChromaHF)
			}
			t.Logf("%s s%d medians match %.3f rowjit %.4f excess %.4f chroma %.4f low-match %d/%d", c.ID, n, middle(matches), middle(rows), middle(excess), middle(chroma), low, len(matches))
		}
	}
	if *oracleOutput != "" {
		writeOracleJSON(t, *oracleOutput, results)
	}
	if !*oracleRegenerate {
		return
	}
	var labels struct {
		Labels []oracleLabel
		Eye    struct {
			Labels []struct {
				File     string
				From, To int
				Label    string
			}
		} `json:"eye_checked_by_claude"`
	}
	readOracleJSON(t, "testdata/labels-2026-12-12.json", &labels)
	selected := map[string]map[int]bool{}
	add := func(file string, n int) {
		if selected[file] == nil {
			selected[file] = map[int]bool{}
		}
		selected[file][n] = true
	}
	for _, l := range labels.Labels {
		add(l.File, l.Second)
	}
	for _, l := range labels.Eye.Labels {
		for n := l.From; n <= l.To; n++ {
			add(l.File, n)
		}
	}
	fixture := traces.File{Kind: traces.KindPicture}
	references := struct {
		PictureVersion string         `json:"picture_version"`
		Params         Params         `json:"params"`
		Clips          map[string]any `json:"clips"`
	}{picturestats.Version, DefaultParams(), map[string]any{}}
	for _, result := range results {
		file := result.ID
		references.Clips[file] = struct {
			Baseline *Baseline `json:"baseline"`
			Source   string    `json:"source_sha256"`
		}{result.Baseline, hashes[file]}
		p := logs[file]["picture-stats"]
		motion := logs[file]["camera-motion"]
		c, err := PictureClip(file, p, &motion)
		if err != nil {
			t.Fatal(err)
		}
		for second := range result.Seconds {
			if !selected[file][second] {
				continue
			}
			start, end := -1, 0
			for i := range c.Frames {
				if int(int64(i)*int64(c.FPSDen)/int64(c.FPSNum)) == second {
					if start < 0 {
						start = i
					}
					end = i + 1
				}
			}
			if start < 0 {
				t.Fatal("label outside clip")
			}

			// Preserve one second on either side so local regional baselines
			// replay identically to the full clip. The 12-12 recorder is 60 Hz.
			if c.FPSNum != 60*c.FPSDen {
				t.Fatal("context fixture requires the 12-12 60 Hz clock")
			}
			targetStart := start
			start = max(0, start-60)
			end = min(len(c.Frames), end+60)
			l := traces.Log{Index: len(fixture.Logs) + 1, Rows: end - start, Info: map[string]string{}}
			for k, v := range p.Info {
				l.Info[k] = v
			}
			l.Info["file"] = file
			l.Info["second"] = strconv.Itoa(second)
			l.Info["target_bin"] = strconv.Itoa((targetStart - start) / 60)
			for _, col := range p.Columns {
				col.Data = col.Data[start:end]
				l.Columns = append(l.Columns, col)
			}
			match := traces.Column{Name: "incoming_match", Type: traces.I32, Decimals: 3}
			for _, f := range c.Frames[start:end] {
				v := int64(traces.Missing)
				if f.Match != nil {
					v = int64(math.Round(*f.Match * 1000))
				}
				match.Data = append(match.Data, v)
			}
			l.Columns = append(l.Columns, match)
			if got := replayOracleLog(t, l, result.Baseline); !reflect.DeepEqual(got, result.Seconds[second]) {
				t.Fatalf("context replay differs for %s/%d, got %+v want %+v", file, second, got, result.Seconds[second])
			}
			fixture.Logs = append(fixture.Logs, l)
		}
	}
	f, err := os.Create("testdata/labelled-frames-2026-12-12.traces.gz")
	if err != nil {
		t.Fatal(err)
	}
	err = traces.Write(f, fixture)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	writeOracleJSON(t, "testdata/labelled-baselines-2026-12-12.json", references)
}

func writeOracleJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, append(b, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}
