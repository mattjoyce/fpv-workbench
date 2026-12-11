// Command workbench explores FPV flying sessions. It reads facts from Anam
// and evidence from the fpv data folder, proposes new facts, and serves the
// session explorer.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "workbench:", err)
		os.Exit(2)
	}
}

// run is the whole program, apart from the process exit, so tests can call it.
func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "version" || args[0] == "--version" {
		_, err := fmt.Fprintln(stdout, "workbench", resolveVersion())
		return err
	}
	if len(args) >= 2 && args[0] == "config" && args[1] == "check" {
		return configCheck(args[2:], stdout, stderr)
	}
	if args[0] == "cache" {
		return cacheCommand(args[1:], stdout, stderr)
	}
	return errors.New("expected version, config check or cache")
}

// resolveVersion prefers the linker-set version, then the module version
// recorded by go install, then the VCS revision, then "dev".
func resolveVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 12 {
			return "dev-" + s.Value[:12]
		}
	}
	return "dev"
}
