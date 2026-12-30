package sha256sidecar

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

func TestSidecarLookupWriteAndVerify(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	sidecars := filepath.Join(dir, "sha256")
	rel := "flights/2026-12-30-test/evidence/video/VID00001.mov"
	evPath := filepath.Join(data, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(evPath), 0o750); err != nil {
		t.Fatal(err)
	}
	payload := []byte("hello fpv evidence bytes")
	if err := os.WriteFile(evPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	// Cold lookup misses.
	if _, ok, err := Lookup(sidecars, data, rel); err != nil || ok {
		t.Fatalf("cold Lookup = (%v, %v), want miss", ok, err)
	}

	// HashFile computes digest and writes sidecar.
	r1 := HashFile(context.Background(), sidecars, data, rel, "", false)
	if r1.Status != "hashed" || r1.SHA256 != wantHex {
		t.Fatalf("r1 = %+v, want hashed %s", r1, wantHex)
	}

	// Second non-verify call hits sidecar.
	r2 := HashFile(context.Background(), sidecars, data, rel, "", false)
	if r2.Status != "cached" || r2.SHA256 != wantHex {
		t.Fatalf("r2 = %+v, want cached %s", r2, wantHex)
	}

	// Verify re-reads bytes and passes.
	r3 := HashFile(context.Background(), sidecars, data, rel, wantHex, true)
	if r3.Status != "verified" || r3.SHA256 != wantHex {
		t.Fatalf("r3 = %+v, want verified", r3)
	}

	// Changing file content + mtime invalidates sidecar automatically.
	updated := []byte("different evidence bytes!!")
	if err := os.WriteFile(evPath, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(evPath, future, future); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := Lookup(sidecars, data, rel); ok {
		t.Fatal("expected stale sidecar to miss after file change")
	}

	// Session pass hashes the whole session folder.
	cfg := config.Config{DataRoot: data, SHA256Dir: sidecars}
	rep, err := HashSession(context.Background(), cfg, "2026-12-30-test", false)
	if err != nil {
		t.Fatalf("HashSession: %v", err)
	}
	if rep.Summary.Total != 1 || rep.Summary.Hashed != 1 || rep.Summary.Mismatch != 0 {
		t.Fatalf("unexpected summary: %+v", rep.Summary)
	}
	// Second session pass is 100% cached.
	rep2, err := HashSession(context.Background(), cfg, "2026-12-30-test", false)
	if err != nil {
		t.Fatalf("HashSession second: %v", err)
	}
	if rep2.Summary.Cached != 1 {
		t.Fatalf("expected cached=1, got %+v", rep2.Summary)
	}
}

func TestSidecarVerifyDetectsBitrot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	sidecars := filepath.Join(dir, "sha256")
	rel := "flights/2026-12-30-rot/evidence/video/clip.mov"
	evPath := filepath.Join(data, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(evPath), 0o750); err != nil {
		t.Fatal(err)
	}
	orig := []byte("abcd1234")
	if err := os.WriteFile(evPath, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(evPath)
	if err != nil {
		t.Fatal(err)
	}
	r1 := HashFile(context.Background(), sidecars, data, rel, "", false)
	if r1.Status != "hashed" {
		t.Fatalf("initial hash failed: %+v", r1)
	}
	// Simulate silent corruption: same size and restored mtime, flipped byte.
	if err := os.WriteFile(evPath, []byte("abcd1235"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(evPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	r2 := HashFile(context.Background(), sidecars, data, rel, "", true)
	if r2.Status != "mismatch" {
		t.Fatalf("expected mismatch on silent bitrot, got %+v", r2)
	}
}
