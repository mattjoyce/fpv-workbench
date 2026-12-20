package events

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
)

// record answers for a definition, or fails.
type record struct {
	def anam.Definition
	err error
}

func (r record) Definition(context.Context, string) (anam.Definition, error) { return r.def, r.err }

func emptyData(t *testing.T, session string) config.Config {
	t.Helper()
	root := t.TempDir()
	if session != "" {
		if err := os.MkdirAll(filepath.Join(root, "flights", session, "evidence"), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	return config.Config{DataRoot: root, CacheDir: filepath.Join(t.TempDir(), "cache")}
}

func TestWithAnamDownNothingIsReportedAndTheExitIsThree(t *testing.T) {
	t.Parallel()
	r := Run(t.Context(), emptyData(t, "2026-01-02-site"), "2026-01-02-site", Options{Version: "test", Record: record{err: errors.New("connection refused")}})
	if r.ExitCode() != exitDependency || r.OK || !strings.Contains(r.Error, "live definition") || len(r.Events) != 0 {
		t.Errorf("exit %d ok %v error %q events %d", r.ExitCode(), r.OK, r.Error, len(r.Events))
	}
}

func TestATableThatDoesNotMatchTheDefinitionIsDataAndNothingIsReported(t *testing.T) {
	t.Parallel()
	d := anam.Definition{Type: Type, Version: 2, Schema: []byte(`{"properties":{"kind":{"enum":["crash"]},"severity":{"enum":["info"]}}}`)}
	r := Run(t.Context(), emptyData(t, "2026-01-02-site"), "2026-01-02-site", Options{Version: "test", Record: record{def: d}})
	if r.ExitCode() != exitData || r.OK || !strings.Contains(r.Error, "does not match the definition") || !strings.Contains(r.Error, "version 2") {
		t.Errorf("exit %d ok %v error %q", r.ExitCode(), r.OK, r.Error)
	}
}

func TestASessionThatIsNotThereIsTheCallersMistake(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	r := Run(t.Context(), emptyData(t, ""), "2026-01-02-site", Options{Version: "test", Record: record{def: anam.Definition{Type: Type, Version: version, Schema: schema}}})
	if r.ExitCode() != exitUsage || r.OK || r.Error == "" {
		t.Errorf("exit %d ok %v error %q", r.ExitCode(), r.OK, r.Error)
	}
}

func TestThresholdsThatCannotWorkAreAUsageError(t *testing.T) {
	t.Parallel()
	p := DefaultParams()
	p.CountsPerG = -1
	version, schema, _ := definitionCopy(t)
	r := Run(t.Context(), emptyData(t, "2026-01-02-site"), "2026-01-02-site", Options{Version: "test", Params: p, Record: record{def: anam.Definition{Type: Type, Version: version, Schema: schema}}})
	if r.ExitCode() != exitUsage {
		t.Errorf("exit %d: %s", r.ExitCode(), r.Error)
	}
}

func TestAnEmptySessionThatWasNotExtractedIsAMissedStepAndNotAnEmptyReport(t *testing.T) {
	t.Parallel()
	// A session with a blackbox file and no cache: align says extract has not run.
	cfg := emptyData(t, "2026-01-02-site")
	dir := filepath.Join(cfg.DataRoot, "flights", "2026-01-02-site", "evidence", "RadioLogs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Model-2026-01-02-100000.csv"), []byte("Date,Time\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	version, schema, _ := definitionCopy(t)
	r := Run(t.Context(), cfg, "2026-01-02-site", Options{Version: "test", Record: record{def: anam.Definition{Type: Type, Version: version, Schema: schema}}})
	if r.ExitCode() != exitUsage || r.OK || !strings.Contains(r.Error, "extract") {
		t.Errorf("exit %d ok %v error %q", r.ExitCode(), r.OK, r.Error)
	}
}

// Events never uses sound, so a recording that extract has not reached, or that
// has no digest in a manifest, neither stops it nor is read off the share.
func TestAnUnextractedRecordingDoesNotStopEvents(t *testing.T) {
	t.Parallel()
	cfg := emptyData(t, "2026-01-02-site")
	dir := filepath.Join(cfg.DataRoot, "flights", "2026-01-02-site", "evidence", "audio")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "261212_001.WAV"), []byte("not read"), 0o600); err != nil {
		t.Fatal(err)
	}
	version, schema, _ := definitionCopy(t)
	r := Run(t.Context(), cfg, "2026-01-02-site", Options{Version: "test", Record: record{def: anam.Definition{Type: Type, Version: version, Schema: schema}}})
	if r.ExitCode() != 0 || !r.OK || strings.Contains(r.Error, "recording") || strings.Contains(r.Error, "WAV") {
		t.Errorf("exit %d ok %v error %q", r.ExitCode(), r.OK, r.Error)
	}
}
