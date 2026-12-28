package remote

import (
	"errors"
	"reflect"
	"testing"
)

func TestBuildArgvAllowed(t *testing.T) {
	t.Parallel()
	const cfg = "/config/config.yaml"
	cases := []struct {
		name      string
		req       Request
		wantCanon Request
		wantArgv  []string
	}{
		{
			name:      "version",
			req:       Request{Command: "version"},
			wantCanon: Request{Command: "version"},
			wantArgv:  []string{"version"},
		},
		{
			name:      "doctor json",
			req:       Request{Command: "doctor", Args: []string{"--json"}},
			wantCanon: Request{Command: "doctor", Args: []string{"--json"}},
			wantArgv:  []string{"doctor", "--config", cfg, "--json"},
		},
		{
			name:      "status via session field",
			req:       Request{Command: "status", Session: "2026-12-12-peace-park", Args: []string{"--json"}},
			wantCanon: Request{Command: "status", Session: "2026-12-12-peace-park", Args: []string{"--json"}},
			wantArgv:  []string{"status", "2026-12-12-peace-park", "--config", cfg, "--json"},
		},
		{
			name:      "extract flags before and after session",
			req:       Request{Command: "extract", Args: []string{"--no-video", "2026-12-12-peace-park", "--retry", "--no-audio"}},
			wantCanon: Request{Command: "extract", Session: "2026-12-12-peace-park", Args: []string{"--no-video", "--no-audio", "--retry"}},
			wantArgv:  []string{"extract", "2026-12-12-peace-park", "--config", cfg, "--no-video", "--no-audio", "--retry"},
		},
		{
			name:      "align",
			req:       Request{Command: "align", Session: "2026-12-12-peace-park"},
			wantCanon: Request{Command: "align", Session: "2026-12-12-peace-park"},
			wantArgv:  []string{"align", "2026-12-12-peace-park", "--config", cfg},
		},
		{
			name:      "events",
			req:       Request{Command: "events", Args: []string{"2026-12-12-peace-park"}},
			wantCanon: Request{Command: "events", Session: "2026-12-12-peace-park"},
			wantArgv:  []string{"events", "2026-12-12-peace-park", "--config", cfg},
		},
		{
			name:      "quality",
			req:       Request{Command: "quality", Session: "2026-12-12-peace-park"},
			wantCanon: Request{Command: "quality", Session: "2026-12-12-peace-park"},
			wantArgv:  []string{"quality", "2026-12-12-peace-park", "--config", cfg},
		},
		{
			name:      "propose dry-run",
			req:       Request{Command: "propose", Session: "2026-12-12-peace-park", Args: []string{"--dry-run"}},
			wantCanon: Request{Command: "propose", Session: "2026-12-12-peace-park", Args: []string{"--dry-run"}},
			wantArgv:  []string{"propose", "2026-12-12-peace-park", "--config", cfg, "--dry-run"},
		},
		{
			name:      "remux clip",
			req:       Request{Command: "remux", Session: "2026-12-12-peace-park", Args: []string{"--clip", "rec:0123456789ab"}},
			wantCanon: Request{Command: "remux", Session: "2026-12-12-peace-park", Args: []string{"--clip", "rec:0123456789ab"}},
			wantArgv:  []string{"remux", "2026-12-12-peace-park", "--config", cfg, "--clip", "rec:0123456789ab"},
		},
		{
			name:      "clean list-profiles",
			req:       Request{Command: "clean", Args: []string{"--list-profiles"}},
			wantCanon: Request{Command: "clean", Args: []string{"--list-profiles"}},
			wantArgv:  []string{"clean", "--list-profiles", "--config", cfg},
		},
		{
			name:      "clean session profile and clip",
			req:       Request{Command: "clean", Session: "2026-12-12-peace-park", Args: []string{"--profile", "clean_natural", "--clip", "0123456789ab"}},
			wantCanon: Request{Command: "clean", Session: "2026-12-12-peace-park", Args: []string{"--profile", "clean_natural", "--clip", "0123456789ab"}},
			wantArgv:  []string{"clean", "2026-12-12-peace-park", "--config", cfg, "--profile", "clean_natural", "--clip", "0123456789ab"},
		},
		{
			name:      "clean session with nvenc encoder",
			req:       Request{Command: "clean", Session: "2026-12-12-peace-park", Args: []string{"--profile", "clean_natural", "--encoder", "nvenc"}},
			wantCanon: Request{Command: "clean", Session: "2026-12-12-peace-park", Args: []string{"--profile", "clean_natural", "--encoder", "nvenc"}},
			wantArgv:  []string{"clean", "2026-12-12-peace-park", "--config", cfg, "--profile", "clean_natural", "--encoder", "nvenc"},
		},
		{
			name:      "explain with session flag",
			req:       Request{Command: "explain", Args: []string{"event:abc123", "--session", "2026-12-12-peace-park"}},
			wantCanon: Request{Command: "explain", Session: "2026-12-12-peace-park", Args: []string{"event:abc123"}},
			wantArgv:  []string{"explain", "event:abc123", "--config", cfg, "--session", "2026-12-12-peace-park"},
		},
		{
			name:      "cache show json",
			req:       Request{Command: "cache", Args: []string{"show", "--json"}},
			wantCanon: Request{Command: "cache", Args: []string{"show", "--json"}},
			wantArgv:  []string{"cache", "show", "--config", cfg, "--json"},
		},
		{
			name:      "cache prune older-than",
			req:       Request{Command: "cache", Args: []string{"prune", "--older-than", "720h"}},
			wantCanon: Request{Command: "cache", Args: []string{"prune", "--older-than", "720h0m0s"}},
			wantArgv:  []string{"cache", "prune", "--config", cfg, "--older-than", "720h0m0s"},
		},
		{
			name:      "cache prune all",
			req:       Request{Command: "cache", Args: []string{"prune", "--all"}},
			wantCanon: Request{Command: "cache", Args: []string{"prune", "--all"}},
			wantArgv:  []string{"cache", "prune", "--config", cfg, "--all"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			canon, argv, err := BuildArgv(tc.req, cfg)
			if err != nil {
				t.Fatalf("BuildArgv(%+v) error: %v", tc.req, err)
			}
			if !reflect.DeepEqual(canon, tc.wantCanon) {
				t.Errorf("canon = %+v, want %+v", canon, tc.wantCanon)
			}
			if !reflect.DeepEqual(argv, tc.wantArgv) {
				t.Errorf("argv = %q, want %q", argv, tc.wantArgv)
			}
		})
	}
}

func TestBuildArgvRejectsDisallowedInputs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		req  Request
	}{
		{"empty command", Request{}},
		{"serve disallowed", Request{Command: "serve"}},
		{"config check disallowed", Request{Command: "config", Args: []string{"check"}}},
		{"unknown command", Request{Command: "sh", Args: []string{"-c", "id"}}},
		{"doctor --config rejected", Request{Command: "doctor", Args: []string{"--config", "/etc/passwd"}}},
		{"doctor override flag rejected", Request{Command: "doctor", Args: []string{"--data-root", "/etc"}}},
		{"doctor help rejected", Request{Command: "doctor", Args: []string{"--help"}}},
		{"propose --out rejected", Request{Command: "propose", Session: "2026-12-12", Args: []string{"--out", "/tmp/evil"}}},
		{"clean single-file -in rejected", Request{Command: "clean", Args: []string{"-in", "/etc/passwd", "-out", "/tmp/x.mp4"}}},
		{"clean @file profile rejected", Request{Command: "clean", Session: "2026-12-12", Args: []string{"--profile", "@/etc/passwd"}}},
		{"clean path profile rejected", Request{Command: "clean", Session: "2026-12-12", Args: []string{"--profile", "../evil"}}},
		{"clean original profile rejected", Request{Command: "clean", Session: "2026-12-12", Args: []string{"--profile", "original"}}},
		{"clean list-profiles with session rejected", Request{Command: "clean", Session: "2026-12-12", Args: []string{"--list-profiles"}}},
		{"clean bad encoder rejected", Request{Command: "clean", Session: "2026-12-12", Args: []string{"--encoder", "av1"}}},
		{"clean list-profiles with encoder rejected", Request{Command: "clean", Args: []string{"--list-profiles", "--encoder", "nvenc"}}},
		{"session path traversal", Request{Command: "extract", Session: "../etc"}},
		{"session absolute path", Request{Command: "extract", Session: "/mnt/Projects/fpv"}},
		{"session slash", Request{Command: "extract", Session: "a/b"}},
		{"session spaces", Request{Command: "extract", Session: "foo bar"}},
		{"session shell meta", Request{Command: "extract", Session: "foo;id"}},
		{"session leading dash", Request{Command: "extract", Session: "-retry"}},
		{"session duplicate", Request{Command: "extract", Session: "2026-12-12", Args: []string{"2026-12-13"}}},
		{"remux bad clip", Request{Command: "remux", Session: "2026-12-12", Args: []string{"--clip", "rec:zzzzzzzzzzzz"}}},
		{"explain path traversal", Request{Command: "explain", Args: []string{"../secret"}}},
		{"explain slash", Request{Command: "explain", Args: []string{"event:a/b"}}},
		{"cache unknown subcommand", Request{Command: "cache", Args: []string{"nuke"}}},
		{"cache prune missing selector", Request{Command: "cache", Args: []string{"prune"}}},
		{"cache prune both selectors", Request{Command: "cache", Args: []string{"prune", "--all", "--older-than", "1h"}}},
		{"cache prune negative duration", Request{Command: "cache", Args: []string{"prune", "--older-than", "-1h"}}},
		{"too many args", Request{Command: "extract", Session: "2026-12-12", Args: make([]string, 20)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := BuildArgv(tc.req, "/config/config.yaml")
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("BuildArgv(%+v) err = %v, want ErrInvalidRequest", tc.req, err)
			}
		})
	}
}

func TestParseCLI(t *testing.T) {
	t.Parallel()
	req, err := ParseCLI([]string{"--version"})
	if err != nil || req.Command != "version" {
		t.Fatalf("ParseCLI(--version) = %+v, %v", req, err)
	}
	req, err = ParseCLI([]string{"extract", "2026-12-12-peace-park", "--no-video"})
	if err != nil || req.Command != "extract" || req.Session != "2026-12-12-peace-park" || !reflect.DeepEqual(req.Args, []string{"--no-video"}) {
		t.Fatalf("ParseCLI(extract) = %+v, %v", req, err)
	}
	if _, err := ParseCLI(nil); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("ParseCLI(nil) = %v, want ErrInvalidRequest", err)
	}
}
