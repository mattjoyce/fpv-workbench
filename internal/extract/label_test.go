//go:build darwin || linux

package extract

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

// git runs git in dir with a fixed identity, so the test needs no user config.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...) //nolint:gosec,nolintlint // A test's own repo.
	// A hook runs the tests with GIT_DIR set to the workbench's own repository.
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// A decoder fact names its source revision and not its build. Two builds of the
// same revision have different build stamps, which are the cache key, and the
// same label, which is what a fact says (review 3.3 second round, item 1).
func TestTheDecoderLabelIsTheSourceRevisionAndNotTheBuild(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	git(t, repo, "init", "-q")
	script, err := os.ReadFile(fakedecoder.New(t, fakedecoder.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	var tools []string
	for i, dir := range []string{"obj", "obj2"} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		tool := filepath.Join(repo, dir, "blackbox_decode")
		// Another build of the same source: the same script and another comment.
		if err := os.WriteFile(tool, append(script, []byte("# build "+strings.Repeat("x", i+1)+"\n")...), 0o755); err != nil { //nolint:gosec,nolintlint // A test's own executable.
			t.Fatal(err)
		}
		if err := fakedecoder.Warm(tool, "--help"); err != nil {
			t.Fatal(err)
		}
		tools = append(tools, tool)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "one")
	rev := git(t, repo, "rev-parse", "--short", "HEAD")
	var labels, versions []string
	for _, tool := range tools {
		tr := &Traces{cfg: config.Config{BlackboxDecode: tool}}
		label, err := tr.DecoderLabel(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		version, err := tr.tool(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		labels, versions = append(labels, label), append(versions, version)
	}
	if versions[0] == versions[1] {
		t.Fatalf("the two builds have the same stamp %q", versions[0])
	}
	if labels[0] != labels[1] || labels[0] != "blackbox-tools "+rev {
		t.Fatalf("%q, %q for revision %s", labels[0], labels[1], rev)
	}
	// The label does not carry the stamp.
	if strings.Contains(labels[0], "built") || strings.Contains(labels[0], "sha256") {
		t.Fatal(labels[0])
	}
}

// The machine config can name the label, for a binary that is not built from a
// checkout, and a binary with no checkout and no label has none.
func TestTheDecoderLabelCanBeNamedAndIsAbsentWithoutACheckout(t *testing.T) {
	t.Parallel()
	tool := fakedecoder.New(t, fakedecoder.Options{})
	got, err := (&Traces{cfg: config.Config{BlackboxDecode: tool, BlackboxDecodeLabel: "blackbox-tools 49e18ca"}}).DecoderLabel(t.Context())
	if err != nil || got != "blackbox-tools 49e18ca" {
		t.Fatal(got, err)
	}
	if got, err := (&Traces{cfg: config.Config{BlackboxDecode: tool}}).DecoderLabel(t.Context()); err == nil {
		t.Fatalf("a label %q from a folder that is no checkout", got)
	}
}

// A pre-push hook runs with GIT_DIR and its kin set to the workbench's own
// repository, and the label must still be the decoder's checkout's.
func TestTheDecoderLabelIgnoresTheGitVariablesOfAHook(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo, other := t.TempDir(), t.TempDir()
	git(t, repo, "init", "-q")
	git(t, other, "init", "-q")
	if err := os.WriteFile(filepath.Join(other, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, other, "add", "-A")
	git(t, other, "commit", "-q", "-m", "other")
	if err := os.MkdirAll(filepath.Join(repo, "obj"), 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(repo, "obj", "blackbox_decode")
	script, err := os.ReadFile(fakedecoder.New(t, fakedecoder.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tool, script, 0o755); err != nil { //nolint:gosec,nolintlint // A test's own executable.
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "one")
	want := "blackbox-tools " + git(t, repo, "rev-parse", "--short", "HEAD")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	got, err := (&Traces{cfg: config.Config{BlackboxDecode: tool}}).DecoderLabel(t.Context())
	if err != nil || got != want {
		t.Fatalf("%q, %v, want %q", got, err, want)
	}
}
