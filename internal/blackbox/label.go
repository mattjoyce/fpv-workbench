package blackbox

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

var shortRev = regexp.MustCompile(`^[0-9a-f]{4,40}$`)

// Label names a decoder by the source it was built from, "blackbox-tools
// <short revision>", which is the same on every machine and after every rebuild.
// The build time and the binary's digest that Version gives are a cache key and
// differ from one build to the next, so a fact never names them.
//
// The revision is read from the git checkout one folder above the folder of the
// binary (blackbox_decode is built in <checkout>/obj), with a read-only
// `git rev-parse --short HEAD` that stops after ten seconds. A binary that is not
// built from a checkout has no label here, and the machine config names one.
func Label(ctx context.Context, tool string) (string, error) {
	path, err := exec.LookPath(tool)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out, errb head
	cmd := exec.Command("git", "-C", filepath.Dir(filepath.Dir(path)), "rev-parse", "--short", "HEAD") //nolint:gosec,nolintlint // The arguments are fixed and the folder is the decoder's.
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.Env = append(withoutGitEnv(cmd.Environ()), "GIT_OPTIONAL_LOCKS=0")
	if err := jobs.RunTool(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git did not answer for %s: %w", path, ctx.Err())
		}
		return "", fmt.Errorf("%s is not in a git checkout, so its revision is unknown: %s", path, strings.TrimSpace(string(errb.b)))
	}
	rev := strings.TrimSpace(string(out.b))
	if !shortRev.MatchString(rev) {
		return "", fmt.Errorf("git gave %q for the revision of %s", truncate(rev, 40), path)
	}
	return "blackbox-tools " + rev, nil
}

// withoutGitEnv drops the variables that point git at a repository other than the
// one the folder names. A hook, such as the pre-push gate, runs with GIT_DIR set
// to the workbench's own repository, and the decoder's revision must not be that.
func withoutGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, "GIT_") {
			out = append(out, e)
		}
	}
	return out
}
