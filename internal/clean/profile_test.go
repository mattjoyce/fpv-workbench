package clean

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/grade"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func TestProfilesBuiltinsLoadSaveAndDigest(t *testing.T) {
	t.Parallel()
	builtins := Builtins()
	if len(builtins) != len(grade.IDs()) {
		t.Fatalf("got %d builtins, want %d", len(builtins), len(grade.IDs()))
	}
	for _, p := range builtins {
		if err := p.Validate(); err != nil {
			t.Fatalf("builtin %q invalid: %v", p.ID, err)
		}
		if _, err := p.ToConfig("x264", 2, time.Minute); err != nil {
			t.Fatalf("builtin %q ToConfig: %v", p.ID, err)
		}
	}
	// Display label/description changes must not change SettingsDigest.
	a := builtins[1]
	b := a
	b.Label = "Renamed"
	b.Description = "Different text"
	if a.SettingsDigest() != b.SettingsDigest() {
		t.Fatal("label/description changed SettingsDigest")
	}
	b.LumaLo = 3.0
	if a.SettingsDigest() == b.SettingsDigest() {
		t.Fatal("LumaLo did not change SettingsDigest")
	}

	dir := t.TempDir()
	custom := DefaultProfileValues()
	custom.ID = "dawn-custom"
	custom.Label = "Dawn Custom"
	custom.LumaLo = 3.5
	custom.OSDRestore = false
	custom.Grade = grade.Spec{ID: "dawn-custom", Label: "Dawn Custom", Gamma: 1.15, Saturation: 1.2}
	path, err := SaveProfile(dir, custom)
	if err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	// Also test overriding a built-in with partial JSON (omitted fields keep defaults).
	if err := os.WriteFile(filepath.Join(dir, "natural.json"), []byte(`{"id":"natural","label":"My Natural","luma_lo":4.0,"grade":{"gamma":1.1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadProfiles(dir)
	if err != nil {
		t.Fatalf("LoadProfiles: %v", err)
	}
	if len(loaded) != len(builtins)+1 {
		t.Fatalf("loaded %d profiles, want %d", len(loaded), len(builtins)+1)
	}
	nat, err := ResolveProfile("natural", dir)
	if err != nil {
		t.Fatalf("ResolveProfile natural: %v", err)
	}
	if nat.Label != "My Natural" || nat.LumaLo != 4.0 || !nat.OSDRestore || nat.Grade.Saturation != 1.0 {
		t.Fatalf("override natural = %+v", nat)
	}
	fromFile, err := ResolveProfile("@"+path, "")
	if err != nil || fromFile.ID != "dawn-custom" || fromFile.OSDRestore {
		t.Fatalf("ResolveProfile @file: %+v %v", fromFile, err)
	}
	// Reject reserved "original" id.
	bad := DefaultProfileValues()
	bad.ID = "original"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected original id to be rejected")
	}
}

func TestGyroSpanFromTraceAndTruncatedCSV(t *testing.T) {
	t.Parallel()
	log := traces.Log{
		Rows: 3,
		Columns: []traces.Column{
			{Name: "time_us", Unit: "us", Type: traces.I64, Data: []int64{1_000_000, 1_500_000, 2_000_000}},
			{Name: "gyro_roll", Unit: "raw", Type: traces.I32, Data: []int64{10, traces.Missing, 20}},
			{Name: "gyro_pitch", Unit: "raw", Type: traces.I32, Data: []int64{0, 0, -10}},
			{Name: "gyro_yaw", Unit: "raw", Type: traces.I32, Data: []int64{5, 5, 15}},
		},
	}
	sp, err := GyroSpanFromTrace(log, 12.5)
	if err != nil {
		t.Fatalf("GyroSpanFromTrace: %v", err)
	}
	if len(sp.inner.Samples) != 2 || sp.inner.StartT != 12.5 || sp.inner.EndT != 13.5 {
		t.Fatalf("unexpected span: %+v", sp.inner)
	}

	// Review finding #4: leading space and truncated final CSV line should not abort.
	csvPath := filepath.Join(t.TempDir(), "cut.csv")
	content := "time (us), gyroADC[0], gyroADC[1], gyroADC[2]\n1000000, 10, 0, -5\n2000000, 20, -10, 5\n3000000, 15\n"
	if err := os.WriteFile(csvPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadGyroSpan(csvPath, 1.0)
	if err != nil {
		t.Fatalf("loadGyroSpan truncated: %v", err)
	}
	if len(got.Samples) != 2 {
		t.Fatalf("got %d samples, want 2", len(got.Samples))
	}
}

func TestCleanPreservesAudioTrack(t *testing.T) {
	t.Parallel()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}
	dir := t.TempDir()
	inPath := filepath.Join(dir, "with_audio.mov")
	cmd := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=128x96:rate=30:duration=0.4",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=32000:duration=0.4",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "pcm_s16le", inPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate clip: %v: %s", err, out)
	}
	outPath := filepath.Join(dir, "cleaned.mp4")
	cfg, err := ResolveProfile("natural", "")
	if err != nil {
		t.Fatal(err)
	}
	cleanCfg, err := cfg.ToConfig("x264", 2, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := File(t.Context(), video.Tools{FFmpeg: ffmpeg, FFprobe: ffprobe}, inPath, outPath, nil, cleanCfg)
	if err != nil {
		t.Fatalf("File: %v", err)
	}
	if rep.Frames == 0 {
		t.Fatal("expected frames > 0")
	}
	probe := exec.Command(ffprobe, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "default=nw=1:nk=1", outPath)
	out, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe audio: %v: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "aac" {
		t.Fatalf("expected aac audio stream, got %q", strings.TrimSpace(string(out)))
	}
}
