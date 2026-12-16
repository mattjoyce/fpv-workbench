package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

func TestExtractNoVideo(t *testing.T) {
	// commandMachine changes the process environment.
	for _, before := range []bool{false, true} {
		path := commandMachine(t)
		evidence := filepath.Join(filepath.Dir(path), "data", "flights", "2026-01-02-site", "evidence")
		for rel, body := range map[string]string{
			"video/clip.mov":      "invented clip",
			"RadioLogs/radio.csv": "Date,Time,1RSS(dBm),RQly(%)\n2026-01-02,10:00:00.125,-50,100\n",
		} {
			name := filepath.Join(evidence, rel)
			if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFixture(t, name, body)
		}
		args := []string{"extract", "2026-01-02-site", "--config", path, "--no-video"}
		if before {
			args = []string{"extract", "--no-video", "--config", path, "2026-01-02-site"}
		}
		var out bytes.Buffer
		if err := run(args, &out, io.Discard); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, &out)
		}
		var report extract.Report
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Results) != 1 || report.Results[0].Job != extract.RadioJob || report.Results[0].Status != extract.StatusOK {
			t.Fatalf("logs only: %+v", report)
		}
	}
}
