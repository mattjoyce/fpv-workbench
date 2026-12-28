package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/remote"
)

const remoteUsage = "usage: workbench --remote <url> [--remote-token-file file] <command> [args...]"

// parseRemoteFlags extracts leading --remote and --remote-token-file flags
// placed before the subcommand. Other arguments (including -h / --version) are
// left untouched for normal local dispatch.
func parseRemoteFlags(args []string) (remoteURL, tokenFile string, rest []string, hasRemote bool, err error) {
	var sawToken bool
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--remote" || a == "-remote":
			if i+1 >= len(args) {
				return "", "", nil, false, errors.New("--remote requires a URL")
			}
			remoteURL = args[i+1]
			hasRemote = true
			i += 2
		case strings.HasPrefix(a, "--remote="):
			remoteURL = strings.TrimPrefix(a, "--remote=")
			hasRemote = true
			i++
		case strings.HasPrefix(a, "-remote="):
			remoteURL = strings.TrimPrefix(a, "-remote=")
			hasRemote = true
			i++
		case a == "--remote-token-file" || a == "-remote-token-file":
			if i+1 >= len(args) {
				return "", "", nil, false, errors.New("--remote-token-file requires a path")
			}
			tokenFile = args[i+1]
			sawToken = true
			i += 2
		case strings.HasPrefix(a, "--remote-token-file="):
			tokenFile = strings.TrimPrefix(a, "--remote-token-file=")
			sawToken = true
			i++
		case strings.HasPrefix(a, "-remote-token-file="):
			tokenFile = strings.TrimPrefix(a, "-remote-token-file=")
			sawToken = true
			i++
		default:
			goto done
		}
	}
done:
	if sawToken && !hasRemote {
		return "", "", nil, false, errors.New("--remote-token-file requires --remote <url>")
	}
	if hasRemote && strings.TrimSpace(remoteURL) == "" {
		return "", "", nil, false, errors.New("--remote requires a non-empty URL")
	}
	return remoteURL, tokenFile, args[i:], hasRemote, nil
}

func resolveRemoteTokenFile(explicit string) (string, error) {
	if explicit != "" {
		return remote.ExpandPath(explicit)
	}
	if env := os.Getenv("FPV_WORKBENCH_REMOTE_TOKEN_FILE"); env != "" {
		return remote.ExpandPath(env)
	}
	if env := os.Getenv("FPV_WORKBENCH_JOBS_TOKEN_FILE"); env != "" {
		return remote.ExpandPath(env)
	}
	return remote.DefaultTokenPath()
}

func remoteCommand(ctx context.Context, remoteURL, tokenFile string, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(remoteUsage)
	}
	req, err := remote.ParseCLI(args)
	if err != nil {
		return err
	}
	tokPath, err := resolveRemoteTokenFile(tokenFile)
	if err != nil {
		return err
	}
	client, err := remote.New(remoteURL, tokPath, remote.Options{})
	if err != nil {
		return err
	}
	defer client.Close()
	code, err := client.Run(ctx, req, stdout, stderr)
	if err != nil {
		return err
	}
	if code != 0 {
		return silentExitError{code: code, err: fmt.Errorf("remote %s exited %d", req.Command, code)}
	}
	return nil
}
