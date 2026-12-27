package serve

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/clip"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

func TestSessionCleanedVersionsAndStreaming(t *testing.T) {
	t.Parallel()
	store, q := testStore(t)
	snap := fixture(t)
	tools := Tools{FFmpeg: Tool{Version: "invented-ffmpeg"}}
	rec, ok := snap.find(typeRecording, "rec:cccccccccccc")
	if !ok {
		t.Fatal("fixture recording missing")
	}

	profilesDir := filepath.Join(t.TempDir(), "profiles")
	custom := clean.DefaultProfileValues()
	custom.ID = "sunny-park"
	custom.Label = "Sunny Park"
	custom.Grade.ID = "sunny-park"
	custom.Grade.Contrast = 1.25
	if _, err := clean.SaveProfile(profilesDir, custom); err != nil {
		t.Fatal(err)
	}

	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: tools})
	srv := server{
		cfg:   config.Config{ProfilesDir: profilesDir},
		views: h,
		store: store,
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	// Initially, no cached cleaned versions exist so recordings omit "versions".
	if vers := fetchRecordingVersions(t, &srv, "rec:cccccccccccc"); len(vers) != 0 {
		t.Fatalf("expected no versions initially, got %+v", vers)
	}

	// Write an older custom build (stale settings digest) and a current custom build,
	// plus a built-in "natural" build and a cleaned entry for an unrelated source SHA.
	staleCustom := custom
	staleCustom.Grade.Contrast = 1.05
	gyroNone := clip.GyroDigest(nil)
	staleKey, err := clip.CleanKey(rec.SHA256, tools.FFmpeg.Version, "libx264", staleCustom.ID, staleCustom.SettingsDigest(), gyroNone)
	if err != nil {
		t.Fatal(err)
	}
	curKey, err := clip.CleanKey(rec.SHA256, tools.FFmpeg.Version, "libx264", custom.ID, custom.SettingsDigest(), gyroNone)
	if err != nil {
		t.Fatal(err)
	}
	natural, err := clean.ResolveProfile("natural", profilesDir)
	if err != nil {
		t.Fatal(err)
	}
	natKey, err := clip.CleanKey(rec.SHA256, tools.FFmpeg.Version, "libx264", natural.ID, natural.SettingsDigest(), gyroNone)
	if err != nil {
		t.Fatal(err)
	}
	otherSHA := strings.Repeat("d", 64)
	otherKey, err := clip.CleanKey(otherSHA, tools.FFmpeg.Version, "libx264", natural.ID, natural.SettingsDigest(), gyroNone)
	if err != nil {
		t.Fatal(err)
	}

	writeDummy := func(k resolver.Key, body string) jobs.Manifest {
		m, err := q.Do(context.Background(), jobs.Job{
			Key: k,
			Run: func(_ context.Context, out *os.File) error {
				_, err := io.WriteString(out, body)
				return err
			},
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	writeDummy(staleKey, "stale-custom")
	curMan := writeDummy(curKey, "fresh-custom-mp4")
	natMan := writeDummy(natKey, "natural-mp4")
	writeDummy(otherKey, "other-clip-mp4")

	natHash := mustEntryHash(t, natKey)
	curHash := mustEntryHash(t, curKey)
	otherHash := mustEntryHash(t, otherKey)

	// Session API should list built-in "natural" first, then custom "sunny-park",
	// and deduplicate "sunny-park" in favour of the active settings digest.
	vers := fetchRecordingVersions(t, &srv, "rec:cccccccccccc")
	if len(vers) != 2 {
		t.Fatalf("expected 2 versions, got %+v", vers)
	}
	if vers[0].ID != "natural" || vers[0].Label != "Natural" || vers[0].URL != "/video/cccccccccccc?clean="+natHash {
		t.Fatalf("unexpected first version: %+v", vers[0])
	}
	if vers[1].ID != "sunny-park" || vers[1].Label != "Sunny Park" || vers[1].URL != "/video/cccccccccccc?clean="+curHash {
		t.Fatalf("unexpected second version: %+v", vers[1])
	}

	// Stream the cleaned version directly from cache, including Range and ETag,
	// even while the worker holds the heavy slot.
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	busyKey := otherKey
	busyKey.Source = strings.Repeat("e", 64)
	go func() {
		_, err := q.Do(context.Background(), jobs.Job{
			Key: busyKey,
			Run: func(ctx context.Context, _ *os.File) error {
				close(entered)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		}, false)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not enter heavy slot")
	}
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Errorf("busy worker: %v", err)
		}
	}()

	req := httptest.NewRequest("GET", vers[1].URL, nil)
	recW := httptest.NewRecorder()
	srv.handler().ServeHTTP(recW, req)
	if recW.Code != 200 || recW.Body.String() != "fresh-custom-mp4" || recW.Header().Get("ETag") != `"`+curMan.OutputSHA256+`"` {
		t.Fatalf("cleaned GET: code=%d body=%q etag=%q", recW.Code, recW.Body.String(), recW.Header().Get("ETag"))
	}

	reqRange := httptest.NewRequest("GET", vers[0].URL, nil)
	reqRange.Header.Set("Range", "bytes=0-6")
	recRange := httptest.NewRecorder()
	srv.handler().ServeHTTP(recRange, reqRange)
	if recRange.Code != 206 || recRange.Body.String() != "natural" || recRange.Header().Get("ETag") != `"`+natMan.OutputSHA256+`"` {
		t.Fatalf("cleaned range GET: code=%d body=%q etag=%q", recRange.Code, recRange.Body.String(), recRange.Header().Get("ETag"))
	}

	// Reject malformed hashes, missing hashes, and hashes belonging to another clip.
	for _, tc := range []struct {
		name string
		url  string
		code int
	}{
		{"short", "/video/cccccccccccc?clean=deadbeef", 400},
		{"uppercase", "/video/cccccccccccc?clean=" + strings.Repeat("A", 64), 400},
		{"missing", "/video/cccccccccccc?clean=" + strings.Repeat("0", 64), 404},
		{"other-clip", "/video/cccccccccccc?clean=" + otherHash, 404},
	} {
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, httptest.NewRequest("GET", tc.url, nil))
		if w.Code != tc.code {
			t.Errorf("%s: got %d want %d", tc.name, w.Code, tc.code)
		}
	}
}

func mustEntryHash(t *testing.T, k resolver.Key) string {
	t.Helper()
	h, err := jobs.EntryHash(k)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func fetchRecordingVersions(t *testing.T, srv *server, recID string) []videoVersion {
	t.Helper()
	w := httptest.NewRecorder()
	srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/session?id=session:test", nil))
	if w.Code != 200 {
		t.Fatalf("session status %d: %s", w.Code, w.Body.String())
	}
	var payload struct {
		Recordings []struct {
			ID       string         `json:"id"`
			Versions []videoVersion `json:"versions"`
		} `json:"recordings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for _, r := range payload.Recordings {
		if r.ID == recID {
			return r.Versions
		}
	}
	t.Fatalf("recording %s not in session response", recID)
	return nil
}
