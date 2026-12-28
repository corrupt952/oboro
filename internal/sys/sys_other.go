//go:build !unix && !windows

// Package sys provides platform-specific file, process, and errno helpers.
package sys

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

func CPUTime() (time.Duration, bool) { return 0, false }

func RemoveFile(name string) error     { return os.Remove(name) }
func RenameFile(from, to string) error { return os.Rename(from, to) }

func ShellCommand(prog string) *exec.Cmd { return exec.Command("/bin/sh", "-c", prog) }

func ShellCommandContext(ctx context.Context, prog string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", prog)
}

func HasShell() bool { return false }

func Errno(err error) (string, int, bool) {
	var en syscall.Errno
	if !errors.As(err, &en) {
		return "", 0, false
	}
	return en.Error(), int(en), true
}
