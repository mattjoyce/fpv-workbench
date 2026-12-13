package blackbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

var (
	// ErrGitUnavailable means git could not be asked: it is not on the PATH, it did
	// not answer in time, or it refused (a checkout owned by another user is
	// "dubious ownership"). Nothing is known of the decoder's source, and a retry
	// or a fixed machine may change that.
	ErrGitUnavailable = errors.New("git could not be asked")
	// ErrNotCheckout means git answered and the decoder is not built from a
	// checkout of blackbox-tools: it is in no repository, or in another one. The
	// machine config names its label.
	ErrNotCheckout = errors.New("the decoder is not in a checkout of blackbox-tools")
)

var fullRev = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Label names a decoder by the source it was built from, "blackbox-tools
// <revision>", which is the same on every machine and after every rebuild. The
// build time and the binary's digest that Version gives are a cache key and differ
// from one build to the next, so a fact never names them.
//
// The binary's symlinks are followed first. The checkout is the git repository
// that holds the binary, and it must be the one that is called blackbox-tools,
// built in its obj folder: git's answer for any other repository, which a
// misplaced binary could name, is not the decoder's source. The revision is the
// first seven characters of the full hash of HEAD, and a tree with changes or
// files that git does not ignore adds "-dirty". Every call is read-only, under one
// deadline of ten seconds, with no GIT_ variable from the caller.
//
// An error says whether git could not be asked (ErrGitUnavailable, a retryable
// stop) or answered that the decoder is not from a checkout (ErrNotCheckout).
func Label(ctx context.Context, tool string) (string, error) {
	path, err := exec.LookPath(tool)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrGitUnavailable, err)
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", fmt.Errorf("%w: %w", ErrGitUnavailable, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	dir := filepath.Dir(path)
	top, err := gitOut(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("for %s: %w", path, err)
	}
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	if rel, err := filepath.Rel(top, dir); err != nil || strings.HasPrefix(rel, "..") || filepath.Base(top) != "blackbox-tools" {
		return "", fmt.Errorf("%w: git says %s is in the repository %s", ErrNotCheckout, path, top)
	}
	rev, err := gitOut(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("for %s: %w", path, err)
	}
	if !fullRev.MatchString(rev) {
		return "", fmt.Errorf("%w: git gave %q for the revision of %s", ErrGitUnavailable, truncate(rev, 40), path)
	}
	dirty, err := gitOut(ctx, dir, "status", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("for %s: %w", path, err)
	}
	label := "blackbox-tools " + rev[:7]
	if dirty != "" {
		label += "-dirty"
	}
	return label, nil
}

// gitOut runs git in dir and returns what it printed with the ends trimmed. A git
// that is not in a repository is ErrNotCheckout, and every other failure, a git
// that is not there, did not answer in time, or refused, is ErrGitUnavailable.
func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	var out, errb head
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec,nolintlint // The arguments are fixed and the folder is the decoder's.
	cmd.Stdout, cmd.Stderr = &out, &errb
	// Messages in one language, so that "not a git repository" can be told from a refusal.
	cmd.Env = append(withoutGitEnv(cmd.Environ()), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	if err := jobs.RunTool(ctx, cmd); err != nil {
		switch msg := strings.TrimSpace(string(errb.b)); {
		case ctx.Err() != nil:
			return "", fmt.Errorf("%w: git stopped: %w", ErrGitUnavailable, ctx.Err())
		case strings.Contains(msg, "not a git repository"):
			return "", fmt.Errorf("%w: %s", ErrNotCheckout, msg)
		default:
			return "", fmt.Errorf("%w: git %s: %w: %s", ErrGitUnavailable, args[0], err, msg)
		}
	}
	return strings.TrimSpace(string(out.b)), nil
}

// withoutGitEnv drops the variables that point git at a repository other than the
// one the folder names. A hook, such as the pre-push gate, runs with GIT_DIR set
// to the workbench's own repository, and the decoder's revision must not be that.
func withoutGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, "GIT_") && !strings.HasPrefix(e, "LC_ALL=") {
			out = append(out, e)
		}
	}
	return out
}
