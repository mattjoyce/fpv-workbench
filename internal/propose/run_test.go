package propose

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

// A config that names an Anam address that cannot be one is the config's, and is
// found before anything is read from Anam (second round, item 4).
func TestAnAnamAddressThatCannotBeOneIsAUsageError(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "flights", "2026-01-02-site"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := Run(t.Context(), config.Config{DataRoot: data, AnamURL: "ftp://nowhere"}, "2026-01-02-site", Options{Version: "test", DryRun: true})
	if !errors.Is(err, ErrUsage) || p.Report.OK || p.Report.Error == "" {
		t.Fatalf("%v", err)
	}
}

// A name that begins with no date is refused before any folder is read, and a
// session that is not there is the caller's too.
func TestABadNameOrAMissingSessionIsAUsageErrorBeforeAnythingIsRead(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	cfg := config.Config{DataRoot: data, AnamURL: "http://127.0.0.1:1"}
	for _, name := range []string{"tomorrow", "2026-13-45-x", "2026-01-02", "../2026-01-02-x", "2026-01-02-site"} {
		_, err := Run(t.Context(), cfg, name, Options{Version: "test", DryRun: true})
		if !errors.Is(err, ErrUsage) {
			t.Errorf("%s: %v", name, err)
		}
		// A bad name says what a name looks like.
		if name != "2026-01-02-site" && !strings.Contains(err.Error(), "2026-12-12-peace-park") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
