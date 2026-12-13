package resolver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvidence(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	for _, dir := range []string{root, outside} {
		if err := os.WriteFile(filepath.Join(dir, "log.bbl"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"inside": "log.bbl", "outside": outside, "leak": filepath.Join(outside, "log.bbl")} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	canonical, err := filepath.EvalSymlinks(filepath.Join(root, "log.bbl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path  string
		valid bool
	}{
		{"log.bbl", true}, {"inside", true}, {"outside/log.bbl", false}, {"leak", false}, {"../log.bbl", false}, {"a/../log.bbl", false},
		{canonical, false}, {`C:\log.bbl`, false}, {`\\host\share`, false}, {"missing", false}, {".", false}, {"", false},
	} {
		got, err := Evidence(root, tc.path)
		if (err == nil) != tc.valid || (tc.valid && got != canonical) {
			t.Errorf("Evidence(%q) = %q, %v", tc.path, got, err)
		}
	}
}

// The job and its version are path components, so each is checked.
func TestKeyPathChecksNames(t *testing.T) {
	t.Parallel()
	hash := strings.Repeat("AD", 32)
	for _, tc := range []struct {
		hash, job, version string
		valid              bool
	}{
		{hash, "decode", "v1.2", true}, {hash, "align", "2", true}, {"00", "decode", "1", false},
		{strings.Repeat("G0", 32), "decode", "1", false}, {hash, "../decode", "1", false}, {hash, "decode", "..", false},
		{hash, "decode", "a/b", false}, {hash, "", "1", false}, {hash, "decode", "", false},
	} {
		got, err := Key{Source: tc.hash, Job: tc.job, Version: tc.version}.Path()
		if (err == nil) != tc.valid || (tc.valid && !strings.HasPrefix(got, filepath.Join("v1", tc.job)+string(filepath.Separator))) {
			t.Errorf("Key(%+v).Path() = %q, %v", tc, got, err)
		}
	}
}
