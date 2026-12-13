//go:build !darwin && !linux

package jobs

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

var errUnsupported = errors.New("the local job cache requires macOS or Linux")

func filesystem(*os.File) (string, error) { return "", errUnsupported }
func tryLock(*os.File) error              { return errUnsupported }

// RunTool requires Unix process groups.
func RunTool(context.Context, *exec.Cmd) error { return errUnsupported }

func releaseSlot(f *os.File, _ bool) error { return f.Close() }

func groupAlive(int, int, string) bool { return false }
