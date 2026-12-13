package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// recordedReader replays a synthetic, session-scoped timeline response.
type recordedReader []byte

func (r recordedReader) ReadSnapshot(_ context.Context, id string) (Snapshot, error) {
	var page struct {
		W       *uint64
		Entries []struct {
			Type, Status string
			Payload      json.RawMessage
		}
	}
	if err := json.Unmarshal(r, &page); err != nil {
		return Snapshot{}, err
	}
	if page.W == nil {
		return Snapshot{}, errors.New("missing watermark")
	}
	var facts []Fact
	for _, e := range page.Entries {
		if e.Status == "admitted" || e.Status == "endorsed" { // the live statuses
			facts = append(facts, Fact{e.Type, string(e.Payload)})
		}
	}
	return NewSnapshot(id, *page.W, facts), nil
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSession(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	folder := filepath.Join(root, "flights", "example")
	for name, content := range map[string]string{
		"session.yaml":                   string(readFile(t, "../../docs/session.example.yaml")),
		"evidence/group/SHA256SUMS":      strings.Repeat("AB", 32) + " *sample file.txt\n",
		"evidence/group/sample file.txt": "fixture",
		"evidence/extra.txt":             "unlisted",
	} {
		p := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := ReadFolder(root, "example")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Read(t.Context(), f, recordedReader(readFile(t, "testdata/timeline.json")))
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := s.Snapshot().Watermark(); !ok || w != 23 {
		t.Fatal(w, ok)
	}
	facts := s.Snapshot().Facts()
	if len(facts) != 2 || facts[0].Type != "media.recording" || !strings.Contains(facts[0].Payload, `"basis":"bounded"`) || !strings.Contains(facts[0].Payload, "future_field") {
		t.Fatal(facts)
	}
	files := s.Folder().Evidence()
	if len(files) != 2 || files[0].SHA256 != "" || files[1] != (Evidence{"flights/example/evidence/group/sample file.txt", strings.Repeat("ab", 32), 7}) {
		t.Fatal(files)
	}
	m, ok := s.Folder().Metadata()
	if !ok || m.Version != 1 || m.RadioUTCOffset != "+05:30" || !slices.Equal(m.PackOrder, []int{2, 1, 2}) || m.Judgement["flight:example-second"].Outcome != "landed" {
		t.Fatal(m)
	}
	m.PackOrder[0] = 0
	m.BatteryNames[0] = ""
	clear(m.Judgement)
	files[0] = Evidence{}
	facts[0] = Fact{}
	next, _ := f.Metadata()
	if next.PackOrder[0] != 2 || next.BatteryNames[0] != "Amber" || len(next.Judgement) != 1 || f.Evidence()[0].Path == "" || s.Snapshot().Facts()[0].Payload == "" {
		t.Fatal("session changed through accessor")
	}
}

func TestSnapshotBoundary(t *testing.T) {
	t.Parallel()
	f := Folder{id: "session:example"}
	facts := []Fact{{"activity.session", "{}"}}
	s := NewSnapshot(f.ID(), 0, facts)
	facts[0] = Fact{}
	if w, ok := s.Watermark(); !ok || w != 0 || s.Facts()[0].Type == "" {
		t.Fatal(s)
	}
	offline, err := Read(t.Context(), f, nil)
	if _, ok := offline.Snapshot().Watermark(); err != nil || ok {
		t.Fatal(offline, err)
	}
	if _, err := Build(Folder{id: "session:other"}, s); err == nil {
		t.Fatal("accepted a different session")
	}
	if _, err := Read(t.Context(), f, recordedReader("{")); err == nil {
		t.Fatal("lost reader error")
	}
}

func TestInvalidInputs(t *testing.T) {
	t.Parallel()
	raw := string(readFile(t, "../../docs/session.example.yaml"))
	for _, bad := range []string{strings.Replace(raw, "version: 1", "version: 2", 1), strings.Replace(raw, "+05:30", "+01:88", 1), strings.Replace(raw, "2, 1, 2", "3", 1), raw + "typo: value\n"} {
		if _, err := parseMetadata([]byte(bad)); err == nil {
			t.Fatal("accepted invalid ingest metadata")
		}
	}
	digest := strings.Repeat("a", 64)
	for _, line := range []string{"123  x", digest + "  ../escape", digest + "  x\n" + digest + "  x", digest + "  /x"} {
		if err := readSums("SHA256SUMS", []byte(line), map[string]string{}); err == nil {
			t.Fatal("accepted invalid manifest")
		}
	}
}

// sha256sum run on ./* writes names with a ./ prefix, and they name the same
// files as the plain form.
func TestManifestNamesMayStartWithDotSlash(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("a", 64)
	digests := map[string]string{}
	if err := readSums("group/SHA256SUMS", []byte(digest+"  ./one.txt\n"+digest+" *././two.txt\n"), digests); err != nil {
		t.Fatal(err)
	}
	if digests["group/one.txt"] != digest || digests["group/two.txt"] != digest || len(digests) != 2 {
		t.Fatal(digests)
	}
	// The plain form of a name already listed is a duplicate.
	if err := readSums("SHA256SUMS", []byte(digest+"  ./x\n"+digest+"  x\n"), map[string]string{}); err == nil {
		t.Fatal("accepted the same file twice")
	}
	for _, bad := range []string{digest + "  ./", digest + "  ./../x", digest + "  .//x"} {
		if err := readSums("SHA256SUMS", []byte(bad), map[string]string{}); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// writeFolder makes flights/example/evidence with the named files. A content
// that starts with -> makes a symlink to the rest of it.
func writeFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	evidence := filepath.Join(root, "flights", "example", "evidence")
	if err := os.MkdirAll(evidence, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		p := filepath.Join(evidence, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if target, ok := strings.CutPrefix(content, "->"); ok {
			if err := os.Symlink(target, p); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A manifest entry with no file is an error, and the error is the same on every
// run: it lists the missing names in order, not whichever the map gave first.
func TestManifestEntryWithoutAFile(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("a", 64)
	var sums strings.Builder
	for _, name := range []string{"present.txt", "m.txt", "z.txt", "b.txt", "k.txt", "a.txt", "c.txt", "d.txt"} {
		sums.WriteString(digest + "  ./" + name + "\n")
	}
	root := writeFolder(t, map[string]string{"SHA256SUMS": sums.String(), "present.txt": "x"})
	want := "manifest names missing evidence: a.txt, b.txt, c.txt, d.txt, k.txt and 2 more"
	for range 30 {
		if _, err := ReadFolder(root, "example"); err == nil || err.Error() != want {
			t.Fatalf("%v, want %q", err, want)
		}
	}
	// A manifest that lists a file that is there is fine, with a ./ prefix too.
	ok := writeFolder(t, map[string]string{"SHA256SUMS": digest + "  ./present.txt\n", "present.txt": "x"})
	f, err := ReadFolder(ok, "example")
	if err != nil || len(f.Evidence()) != 1 || f.Evidence()[0].SHA256 != digest {
		t.Fatal(f.Evidence(), err)
	}
}

// Dotfiles and dot directories are not evidence, so they are not listed and an
// entry in a manifest for one is missing evidence.
func TestInventorySkipsDotfiles(t *testing.T) {
	t.Parallel()
	root := writeFolder(t, map[string]string{
		"clip.mp4":          "video",
		".DS_Store":         "junk",
		"group/._clip.mp4":  "junk",
		".hidden/inner.txt": "junk",
	})
	f, err := ReadFolder(root, "example")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range f.Evidence() {
		names = append(names, e.Path)
	}
	if !slices.Equal(names, []string{"flights/example/evidence/clip.mp4"}) {
		t.Fatalf("inventory holds %v", names)
	}
	digest := strings.Repeat("a", 64)
	bad := writeFolder(t, map[string]string{".DS_Store": "junk", "SHA256SUMS": digest + "  .DS_Store\n"})
	if _, err = ReadFolder(bad, "example"); err == nil {
		t.Fatal("a manifest entry for a dotfile was accepted")
	}
}

// Evidence is regular files. A symlink, even one to a regular file, is refused.
func TestSymlinkedEvidenceIsRefused(t *testing.T) {
	t.Parallel()
	outside := filepath.Join(t.TempDir(), "real.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, files := range map[string]map[string]string{
		"file":      {"clip.mp4": "->" + outside},
		"directory": {"group/real.txt": "x", "link": "->" + filepath.Dir(outside)},
	} {
		if _, err := ReadFolder(writeFolder(t, files), "example"); err == nil {
			t.Errorf("%s: a symlink in the evidence was accepted", name)
		}
	}
}
