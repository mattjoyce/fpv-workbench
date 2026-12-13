//go:build darwin || linux

package extract

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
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

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
}

// checkout makes a git repository in a folder called name with a decoder built in
// its obj folder, committed, and returns the folder and the binary. Each call
// writes the same script with the comment given, so two builds have two stamps.
func checkout(t *testing.T, name, build string) (repo, tool string) {
	t.Helper()
	repo = filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(filepath.Join(repo, "obj"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q")
	script, err := os.ReadFile(fakedecoder.New(t, fakedecoder.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	tool = filepath.Join(repo, "obj", "blackbox_decode")
	if err := os.WriteFile(tool, append(script, []byte("# build "+build+"\n")...), 0o755); err != nil { //nolint:gosec,nolintlint // A test's own executable.
		t.Fatal(err)
	}
	if err := fakedecoder.Warm(tool, "--help"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("obj\n"), 0o644); err != nil { //nolint:gosec,nolintlint // A test's own file.
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "source.c"), []byte("int main;\n"), 0o644); err != nil { //nolint:gosec,nolintlint // A test's own file.
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "one")
	return repo, tool
}

func labelOf(t *testing.T, tool string) (string, error) {
	t.Helper()
	return (&Traces{cfg: config.Config{BlackboxDecode: tool}}).DecoderLabel(t.Context())
}

// A decoder fact names its source revision and not its build. Two builds of the
// same revision have different build stamps, which are the cache key, and the
// same label, which is what a fact says. The label is the first seven characters
// of the full hash (second round, item 1; third round, S2).
func TestTheDecoderLabelIsTheSourceRevisionAndNotTheBuild(t *testing.T) {
	t.Parallel()
	needGit(t)
	repo, tool1 := checkout(t, "blackbox-tools", "a")
	// Another build of the same source: the same script and another comment, which
	// the checkout ignores, as it ignores obj.
	script, err := os.ReadFile(tool1)
	if err != nil {
		t.Fatal(err)
	}
	tool2 := filepath.Join(repo, "obj", "other_decode")
	if err := os.WriteFile(tool2, append(script, []byte("# and another\n")...), 0o755); err != nil { //nolint:gosec,nolintlint // A test's own executable.
		t.Fatal(err)
	}
	if err := fakedecoder.Warm(tool2, "--help"); err != nil {
		t.Fatal(err)
	}
	full := git(t, repo, "rev-parse", "HEAD")
	var labels, versions []string
	for _, tool := range []string{tool1, tool2} {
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
	if labels[0] != labels[1] || labels[0] != "blackbox-tools "+full[:7] {
		t.Fatalf("%q, %q for revision %s", labels[0], labels[1], full)
	}
}

// A tree with a change git does not ignore is "-dirty", and a build in the ignored
// obj folder is not a change.
func TestADirtyTreeAddsDirty(t *testing.T) {
	t.Parallel()
	needGit(t)
	repo, tool := checkout(t, "blackbox-tools", "a")
	clean, err := labelOf(t, tool)
	if err != nil || strings.HasSuffix(clean, "-dirty") {
		t.Fatal(clean, err)
	}
	if err := os.WriteFile(filepath.Join(repo, "source.c"), []byte("int main; // edited\n"), 0o644); err != nil { //nolint:gosec,nolintlint // A test's own file.
		t.Fatal(err)
	}
	if got, err := labelOf(t, tool); err != nil || got != clean+"-dirty" {
		t.Fatalf("%q, %v", got, err)
	}
}

// The binary's symlinks are followed first: a link from anywhere to a decoder
// built in the checkout has the checkout's label, and a link from a checkout to a
// binary elsewhere has none.
func TestTheBinarysSymlinksAreFollowedBeforeGitIsAsked(t *testing.T) {
	t.Parallel()
	needGit(t)
	_, tool := checkout(t, "blackbox-tools", "a")
	want, err := labelOf(t, tool)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "blackbox_decode")
	if err := os.Symlink(tool, link); err != nil {
		t.Skip(err)
	}
	if got, err := labelOf(t, link); err != nil || got != want {
		t.Fatalf("%q, %v, want %q", got, err, want)
	}
	// A link inside a checkout to a decoder that is built elsewhere.
	repo, _ := checkout(t, "blackbox-tools", "b")
	elsewhere := fakedecoder.New(t, fakedecoder.Options{})
	inside := filepath.Join(repo, "obj", "linked_decode")
	if err := os.Symlink(elsewhere, inside); err != nil {
		t.Skip(err)
	}
	if got, err := labelOf(t, inside); !errors.Is(err, blackbox.ErrNotCheckout) {
		t.Fatalf("%q, %v", got, err)
	}
}

// Git can answer from the wrong repository: a decoder in a repository that is not
// blackbox-tools, or in none, has no label and is not guessed at. Git did answer,
// so it is ErrNotCheckout and not a git that could not be asked.
func TestADecoderThatIsNotFromABlackboxToolsCheckoutHasNoLabel(t *testing.T) {
	t.Parallel()
	needGit(t)
	_, other := checkout(t, "somewhere-else", "a")
	if got, err := labelOf(t, other); !errors.Is(err, blackbox.ErrNotCheckout) || errors.Is(err, blackbox.ErrGitUnavailable) {
		t.Fatalf("%q, %v", got, err)
	}
	// In no repository at all.
	none := fakedecoder.New(t, fakedecoder.Options{})
	_, err := labelOf(t, none)
	if !errors.Is(err, blackbox.ErrNotCheckout) || errors.Is(err, blackbox.ErrGitUnavailable) || strings.Contains(err.Error(), "not in a git checkout") {
		t.Fatalf("%v", err)
	}
}

// stubGit puts a git on the PATH that runs script, and returns its folder.
func stubGit(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil { //nolint:gosec,nolintlint // A test's own executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin:/bin")
}

// A git that could not be asked is a stop and not a missing label, and it is not
// remembered: a refusal such as dubious ownership, a git that is not there, and a
// git that does not answer in time. These change the PATH, so they are not parallel.
func TestAGitThatCouldNotBeAskedIsNotALabelAndIsNotRemembered(t *testing.T) {
	needGit(t)
	_, tool := checkout(t, "blackbox-tools", "a")
	realPath := os.Getenv("PATH")
	want, err := labelOf(t, tool)
	if err != nil {
		t.Fatal(err)
	}
	tr := &Traces{cfg: config.Config{BlackboxDecode: tool}}
	for name, run := range map[string]func(){
		"a refusal":      func() { stubGit(t, `echo "fatal: detected dubious ownership in repository" >&2; exit 128`) },
		"no git on PATH": func() { t.Setenv("PATH", t.TempDir()) },
		"a git that hangs": func() {
			stubGit(t, "sleep 30")
		},
	} {
		run()
		ctx := t.Context()
		if name == "a git that hangs" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
		}
		got, err := tr.DecoderLabel(ctx)
		if !errors.Is(err, blackbox.ErrGitUnavailable) || errors.Is(err, blackbox.ErrNotCheckout) || got != "" {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
		// Nothing was remembered: with git back, the next call answers.
		t.Setenv("PATH", realPath)
		if got, err := tr.DecoderLabel(t.Context()); err != nil || got != want {
			t.Fatalf("%s: after, %q, %v", name, got, err)
		}
		tr = &Traces{cfg: config.Config{BlackboxDecode: tool}}
	}
}

// The lock is not held while git runs: something else that takes it is not kept
// waiting for a slow git.
func TestTheLockIsNotHeldWhileGitRuns(t *testing.T) {
	needGit(t)
	_, tool := checkout(t, "blackbox-tools", "a")
	stubGit(t, "sleep 3")
	tr := &Traces{cfg: config.Config{BlackboxDecode: tool}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = tr.DecoderLabel(ctx) }()
	time.Sleep(300 * time.Millisecond) // git is running now
	locked := make(chan struct{})
	go func() { tr.mu.Lock(); tr.mu.Unlock(); close(locked) }() //nolint:staticcheck // The point is to take the lock.
	select {
	case <-locked:
	case <-time.After(time.Second):
		t.Error("the lock was held while git ran")
	}
	cancel()
	wg.Wait()
}

// The machine config can name the label, for a binary that is not built from a
// checkout, and then git is not asked.
func TestTheDecoderLabelCanBeNamed(t *testing.T) {
	t.Parallel()
	tool := fakedecoder.New(t, fakedecoder.Options{})
	got, err := (&Traces{cfg: config.Config{BlackboxDecode: tool, BlackboxDecodeLabel: "blackbox-tools 49e18ca"}}).DecoderLabel(t.Context())
	if err != nil || got != "blackbox-tools 49e18ca" {
		t.Fatal(got, err)
	}
}

// A pre-push hook runs with GIT_DIR and its kin set to the workbench's own
// repository, and the label must still be the decoder's checkout's.
func TestTheDecoderLabelIgnoresTheGitVariablesOfAHook(t *testing.T) {
	needGit(t)
	_, tool := checkout(t, "blackbox-tools", "a")
	want, err := labelOf(t, tool)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	git(t, other, "init", "-q")
	if err := os.WriteFile(filepath.Join(other, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, other, "add", "-A")
	git(t, other, "commit", "-q", "-m", "other")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	if got, err := labelOf(t, tool); err != nil || got != want {
		t.Fatalf("%q, %v, want %q", got, err, want)
	}
}
