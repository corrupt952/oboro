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

func CPUTime() (time.Duration, bool) {
	var created, exited, kernel, user syscall.Filetime
	h, err := syscall.GetCurrentProcess()
	if err != nil || syscall.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	span := func(f syscall.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration((span(kernel) + span(user)) * 100), true
}

func RemoveFile(name string) error     { return os.Remove(name) }
func RenameFile(from, to string) error { return os.Rename(from, to) }

func shellPath() string {
	if s := os.Getenv("ComSpec"); s != "" {
		return s
	}
	return "cmd.exe"
}

func ShellCommand(prog string) *exec.Cmd {
	// Pass prog verbatim; Go's default quoting does not match cmd.exe.
	cmd := exec.Command(shellPath())
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c "` + prog + `"`}
	return cmd
}

func ShellCommandContext(ctx context.Context, prog string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, shellPath())
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c "` + prog + `"`}
	return cmd
}

func HasShell() bool {
	_, err := exec.LookPath(shellPath())
	return err == nil
}

func Errno(err error) (string, int, bool) {
	var en syscall.Errno
	if !errors.As(err, &en) {
		return "", 0, false
	}
	switch en {
	case syscall.ERROR_FILE_NOT_FOUND, syscall.ERROR_PATH_NOT_FOUND:
		return "No such file or directory", 2, true
	case 6, syscall.EBADF:
		return "Bad file descriptor", 9, true
	case syscall.ERROR_ACCESS_DENIED, 32, 33, syscall.EACCES:
		return "Permission denied", 13, true
	case syscall.ERROR_FILE_EXISTS, syscall.ERROR_ALREADY_EXISTS, syscall.EEXIST:
		return "File exists", 17, true
	case 87, 123, syscall.EINVAL:
		return "Invalid argument", 22, true
	case 112, syscall.ENOSPC:
		return "No space left on device", 28, true
	case 131, syscall.ESPIPE:
		if en == 131 {
			return "Invalid argument", 22, true
		}
		return "Invalid seek", 29, true
	case syscall.ERROR_BROKEN_PIPE, 232, syscall.EPIPE:
		return "Broken pipe", 32, true
	case syscall.ERROR_DIR_NOT_EMPTY, syscall.ENOTEMPTY:
		return "Directory not empty", 41, true
	}
	return en.Error(), int(en), true
}
