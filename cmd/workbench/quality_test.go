package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/quality"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func TestQualityCommandUsageAndConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		args   []string
		report bool
	}{
		{"no session", []string{"quality"}, false},
		{"two sessions", []string{"quality", "a", "b"}, false},
		{"bad config", []string{"quality", "example", "--config", "absent-config.yaml"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out, logs bytes.Buffer
			err := run(tc.args, &out, &logs)
			if exitCode(err) != 2 {
				t.Fatal(err)
			}
			if tc.report {
				var r quality.Report
				if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Schema != quality.ReportSchema || r.OK || r.Error == "" {
					t.Fatal(out.String(), err)
				}
			} else if out.Len() != 0 {
				t.Fatal(out.String())
			}
		})
	}
}

// Use a real store and real version query. The evidence is deliberately not a
// movie, so any accidental decode would fail. No Anam listener is running.
func TestQualityCommandOfflineReadOnly(t *testing.T) {
	t.Parallel()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	_, toolVersion, err := video.Version(t.Context(), ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name              string
		picture, motion   bool
		code              int
		failed, retryable bool
	}{
		{"complete", true, true, 0, false, false},
		{"missing match", true, false, 2, false, false},
		{"missing picture", false, true, 2, false, false},
		{"unmade cache", false, false, 2, false, false},
		{"failed picture", true, false, 1, true, false},
		{"retryable picture failure", true, false, 3, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			root := filepath.Join(dir, "data")
			cache := filepath.Join(dir, "cache")
			evidence := filepath.Join(root, "flights", "example", "evidence", "video")
			if err := os.MkdirAll(evidence, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(evidence, "clip.mov"), []byte("not a movie"), 0o600); err != nil {
				t.Fatal(err)
			}
			digest := strings.Repeat("a", 64)
			if err := os.WriteFile(filepath.Join(evidence, "SHA256SUMS"), []byte(digest+"  clip.mov\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := filepath.Join(dir, "config.yaml")
			body := fmt.Sprintf("data_root: %s\nanam_url: http://127.0.0.1:1\ntoken_file: %s\ncache_dir: %s\nffmpeg: %s\n", root, filepath.Join(dir, "unread-token"), cache, ffmpeg)
			if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.picture || tc.motion {
				store, err := jobs.Open(cache)
				if err != nil {
					t.Fatal(err)
				}
				q, err := jobs.NewQueue(store, jobs.Policy{Timeout: time.Second, Restarts: 1, Window: time.Minute})
				if err != nil {
					t.Fatal(err)
				}
				p := picture.NewLog(720, 480, 60, 1)
				for i := range 60 {
					diff := 2.0
					s := picture.Stats{LumaMean: 100, LumaSD: 30, Sat: 20, HFExc: 3, RowJit: 2, DiffPrev: &diff}
					if i == 0 {
						s.DiffPrev = nil
					}
					if i >= 40 && i < 57 {
						s.Sat = 1
					}
					picture.Append(&p, int64(i)*1000000/60, s)
				}
				m := traces.Log{Index: 1, Rows: 59, Columns: []traces.Column{{Name: "time_us", Type: traces.I64}, {Name: "quality", Type: traces.I32, Decimals: 3}}}
				for i := range 59 {
					m.Columns[0].Data = append(m.Columns[0].Data, int64(i)*1000000/60)
					m.Columns[1].Data = append(m.Columns[1].Data, 500)
				}
				for _, entry := range []struct {
					enabled bool
					kind    string
					log     traces.Log
				}{{tc.picture, traces.KindPicture, p}, {tc.motion, traces.KindVideo, m}} {
					if !entry.enabled {
						continue
					}
					manifest, err := q.Do(t.Context(), jobs.Job{Key: extract.TraceKey(entry.kind, digest, toolVersion), Run: func(_ context.Context, f *os.File) error {
						if tc.failed && entry.kind == traces.KindPicture {
							failure := errors.New("made picture failure")
							if tc.retryable {
								return jobs.Transient(failure)
							}
							return failure
						}
						return traces.Write(f, traces.File{Kind: entry.kind, Logs: []traces.Log{entry.log}})
					}}, false)
					want := "ok"
					if tc.failed && entry.kind == traces.KindPicture {
						want = "failed"
					}
					if err != nil || manifest.Result != want {
						t.Fatal(manifest, err)
					}
				}
				q.Close()
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
			}
			before := cacheFiles(t, cache)
			var first, second, logs bytes.Buffer
			args := []string{"quality", "example", "--config", cfg}
			err := run(args, &first, &logs)
			if exitCode(err) != tc.code {
				t.Fatalf("exit %d: %v\n%s", exitCode(err), err, first.String())
			}
			again := run(args, &second, &logs)
			if exitCode(again) != tc.code || !bytes.Equal(first.Bytes(), second.Bytes()) || logs.Len() != 0 {
				t.Fatalf("rerun differs or logged: %v %s", again, logs.String())
			}
			if after := cacheFiles(t, cache); !reflect.DeepEqual(before, after) {
				t.Fatal("quality changed cache")
			}
			var r quality.Report
			if err := json.Unmarshal(first.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if r.Schema != quality.ReportSchema || r.Params != quality.DefaultParams() {
				t.Fatal(r)
			}
			if tc.picture && !tc.failed && (len(r.Clips) != 1 || r.Clips[0].Seconds[0].ColourLoss != 17.0/60) {
				t.Fatal(r.Clips)
			}
		})
	}
}

func cacheFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return files
	}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
