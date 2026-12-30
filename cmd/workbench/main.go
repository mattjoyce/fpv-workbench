// Command workbench explores FPV flying sessions. It reads facts from Anam
// and evidence from the fpv data folder, proposes new facts, and serves the
// session explorer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/remote"
	"github.com/mattjoyce/fpv-workbench/internal/serve"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func main() {
	// Ctrl-C and a kill cancel the context. A command that runs a tool closes its
	// queue on the way out, which stops the tool's process group. A second signal
	// takes the default action.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() { <-ctx.Done(); stop() }()
	err := runContext(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	code := exitCode(err)
	if code != 0 && !isSilentExit(err) {
		fmt.Fprintln(os.Stderr, "workbench:", err)
	}
	os.Exit(code)
}

// Exit codes from the CLI contract in docs/ARCHITECTURE.md. Code 1, some jobs
// failed in a valid report, belongs to the job commands.
const (
	exitUsage      = 2 // usage or config
	exitDependency = 3 // data root, Anam, a tool, the heavy slot or the listen address is not answering, or a run timed out
)

// exitError carries the exit code for an error the command already explained.
type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string { return e.err.Error() }
func (e exitError) Unwrap() error { return e.err }

// silentExitError carries an exit code whose stderr output was already printed
// (such as a remote workbench command whose stderr stream was forwarded).
type silentExitError struct {
	code int
	err  error
}

func (e silentExitError) Error() string { return e.err.Error() }
func (e silentExitError) Unwrap() error { return e.err }

func isSilentExit(err error) bool {
	var silent silentExitError
	return errors.As(err, &silent)
}

func exitCode(err error) int {
	var coded exitError
	var silent silentExitError
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, &coded):
		return coded.code
	case errors.As(err, &silent):
		return silent.code
	case errors.Is(err, serve.ErrTailnet), errors.Is(err, serve.ErrListen), errors.Is(err, serve.ErrShutdown),
		errors.Is(err, config.ErrNotAnswering), errors.Is(err, config.ErrCacheUnproven),
		errors.Is(err, jobs.ErrBusy), errors.Is(err, jobs.ErrWedged), errors.Is(err, jobs.ErrDown),
		errors.Is(err, remote.ErrTokenMissing), errors.Is(err, remote.ErrTokenRefused),
		errors.Is(err, remote.ErrUnavailable), errors.Is(err, remote.ErrTooManyJobs),
		errors.Is(err, remote.ErrNotAnswering), errors.Is(err, remote.ErrUnexpected),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return exitDependency
	}
	return exitUsage
}

const usage = `usage: workbench [--remote url] [--remote-token-file file] <command>

  --remote url             run an allow-listed command on a remote workbench serve
                           instance over /api/v2/jobs (default token file:
                           ~/.config/secrets/fpv-workbench/jobs.token)

  clean <session> [--profile id|@file.json] [--clip rec:<id>] [--config file]
                           clean and grade a session's clips into the cache using a profile,
                           one clip at a time through the heavy slot (needs Anam; posts nothing)
  clean -in clip -out file [-profile id|@file.json] [--config file]
                           clean and grade one clip outside the data root
  clean --list-profiles [--config file]
                           list built-in and configured cleaner profiles (JSON)
  serve [--config file]    serve the explorer
  version                  print the version
  doctor [--json]          check every dependency: data root, Anam and its token,
                           ffmpeg, ffprobe and blackbox_decode with versions, the cache
  status <session> [--json]
                           per file: extracted, aligned, on Anam; per session:
                           proposals waiting for fpv
  config check [--json]    check the machine config and its dependencies
  cache show [--json]      show the size, entries and failures of the cache
  cache prune              remove cache entries (--all or --older-than), JSON report on stdout
  extract <session>        decode blackbox logs and parse radio logs into the cache
                           (JSON report on stdout, --retry reruns cached failures,
                           --no-video extracts logs only)
  align <session>          place blackbox logs on the radio clock by throttle fit and find
                           the packs (JSON report on stdout; reads the cache extract filled)
  events <session>         find the session's arms, disarms, crashes, knocks, pulls, turtles,
                           turtle flips, blocked arms and mode changes in the cache, with each one's clip and clip time
                           (needs Anam for the definition the kinds are checked against;
                           posts nothing; JSON report on stdout)
  propose <session> [--out folder] [--dry-run]
                           write the session's measured facts and placements as a facts
                           file for anam_submit.py, and report what each would do to Anam
                           (needs Anam; posts nothing; JSON report on stdout)
                           the flights and events go in a second file, for fpv-records
  hash <session> [--verify] [--config file]
                           compute or verify SHA-256 sidecars in sha256_dir (JSON report on stdout)
  remux <session> [--clip rec:<id>] [--config file]
                           make the explorer's remuxed copy of each clip of the session in the
                           cache, so serve opens it at once; one clip at a time, through the
                           heavy slot, so it runs beside serve; a clip already made is skipped;
                           one line per clip (made, cached or failed with the reason), and
                           exit 1 if any failed (needs Anam for the clips; posts nothing)
  quality <session> [--config file]
                           report breakup from cached picture and motion traces (JSON)
  explain <id> [--session name]
                           the evidence behind one event, flight or placement: what propose
                           would write for it now, why, what Anam holds (needs Anam; writes
                           nothing; JSON report on stdout)

Exit codes: 0 ok, 1 some jobs failed, 2 usage or config, 3 a dependency is not answering.
`

// run is the whole program, apart from the process exit, so tests can call it.
func run(args []string, stdout, stderr io.Writer) error {
	return runContext(context.Background(), args, stdout, stderr)
}

func runContext(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	remoteURL, tokenFile, rest, hasRemote, err := parseRemoteFlags(args)
	if err != nil {
		return err
	}
	if hasRemote {
		return remoteCommand(ctx, remoteURL, tokenFile, rest, stdout, stderr)
	}
	args = rest
	if len(args) == 0 {
		_, err := fmt.Fprintln(stdout, "workbench", resolveVersion())
		return err
	}
	return dispatchCommand(ctx, args, stdout, stderr)
}

func dispatchCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	switch args[0] {
	case "help", "-h", "--help":
		_, err := io.WriteString(stdout, usage)
		return err
	case "version", "--version":
		_, err := fmt.Fprintln(stdout, "workbench", resolveVersion())
		return err
	case "config":
		if len(args) >= 2 && args[1] == "check" {
			return configCheck(args[2:], stdout, stderr)
		}
	case "serve":
		return serveCommand(ctx, args[1:], stderr)
	case "clean":
		return cleanCommand(ctx, args[1:], stdout, stderr)
	case "extract":
		return extractCommand(ctx, args[1:], stdout, stderr)
	case "ductile-plugin":
		return runDuctilePluginStdin(ctx, args[1:], stdout)
	case "hash":
		return hashCommand(ctx, args[1:], stdout, stderr)
	case "remux":
		return remuxCommand(ctx, args[1:], stdout, stderr)
	case "quality":
		return qualityCommand(ctx, args[1:], stdout, stderr)
	case "align":
		return alignCommand(ctx, args[1:], stdout, stderr)
	case "events":
		return eventsCommand(ctx, args[1:], stdout, stderr)
	case "propose":
		return proposeCommand(ctx, args[1:], stdout, stderr)
	case "explain":
		return explainCommand(ctx, args[1:], stdout, stderr)
	case "cache":
		return cacheCommand(args[1:], stdout, stderr)
	case "doctor":
		return doctorCommand(ctx, args[1:], stdout, stderr)
	case "status":
		return statusCommand(ctx, args[1:], stdout, stderr)
	}
	_, _ = io.WriteString(stderr, usage)
	return errors.New("unknown command")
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
