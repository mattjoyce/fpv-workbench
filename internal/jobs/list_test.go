package jobs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

func TestStoreListJobAndOpenByHash(t *testing.T) {
	t.Parallel()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	q, err := NewQueue(s, Policy{Timeout: 5 * time.Second, Restarts: 1, Window: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	k1 := resolver.Key{Source: strings.Repeat("a", 64), Job: "clip-clean", Version: "1", Tools: map[string]string{"profile": "natural"}}
	k2 := resolver.Key{Source: strings.Repeat("a", 64), Job: "clip-clean", Version: "1", Tools: map[string]string{"profile": "punchy"}}
	kFail := resolver.Key{Source: strings.Repeat("b", 64), Job: "clip-clean", Version: "1", Tools: map[string]string{"profile": "bad"}}

	if m, err := q.Do(context.Background(), Job{Key: k1, Run: func(_ context.Context, out *os.File) error {
		_, err := out.WriteString("clean-natural")
		return err
	}}, false); err != nil || m.Result != "ok" {
		t.Fatalf("k1: %+v %v", m, err)
	}
	if m, err := q.Do(context.Background(), Job{Key: k2, Run: func(_ context.Context, out *os.File) error {
		_, err := out.WriteString("clean-punchy")
		return err
	}}, false); err != nil || m.Result != "ok" {
		t.Fatalf("k2: %+v %v", m, err)
	}
	if _, err := q.Do(context.Background(), Job{Key: kFail, Run: func(context.Context, *os.File) error {
		return errors.New("boom")
	}}, false); err != nil {
		t.Fatalf("kFail: %v", err)
	}
	// A missing job returns empty without error.
	empty, err := s.ListJob("clip-remux")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty list: %+v %v", empty, err)
	}
	entries, err := s.ListJob("clip-clean")
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries: %d %v", len(entries), err)
	}
	h1, err := EntryHash(k1)
	if err != nil {
		t.Fatal(err)
	}
	f, m, err := s.OpenByHash("clip-clean", h1)
	if err != nil {
		t.Fatalf("OpenByHash: %v", err)
	}
	body, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(body) != "clean-natural" || m.Tools["profile"] != "natural" {
		t.Fatalf("got %q %+v %v", body, m, err)
	}
	// Invalid hashes and wrong jobs return ErrNotExist.
	if _, _, err := s.OpenByHash("clip-clean", "../escape"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bad hash err = %v", err)
	}
	if _, _, err := s.OpenByHash("clip-remux", h1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wrong job err = %v", err)
	}
	// Truncating the output makes ListJob skip it and OpenByHash refuse it.
	p2, _ := k2.Path()
	if err := s.root.WriteFile(filepath.Join(p2, "output"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err = s.ListJob("clip-clean")
	if err != nil || len(entries) != 1 || entries[0].Hash != h1 {
		t.Fatalf("after truncate: %+v %v", entries, err)
	}
}
