//go:build unix

// Package sys provides platform-specific file, process, and errno helpers.
package sys

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func ReadFile(path string) ([]byte, error) {
	// Read directly via syscall to avoid registering regular files with netpoll/epoll.
	var fd int
	err := retry(func() (e error) { fd, e = syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0); return })
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	defer syscall.Close(fd)
	b := make([]byte, 0, 512)
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) == nil && st.Size > 0 && st.Size < 1<<30 {
		b = make([]byte, 0, max(int(st.Size)+1, 512))
	}
	for {
		n := 0
		err := retry(func() (e error) { n, e = syscall.Read(fd, b[len(b):cap(b)]); return })
		if err != nil {
			return b, &fs.PathError{Op: "read", Path: path, Err: err}
		}
		if n <= 0 {
			return b, nil
		}
		if b = b[:len(b)+n]; len(b) == cap(b) {
			b = append(b, 0)[:len(b)]
		}
	}
}

func retry(f func() error) error {
	for {
		if err := f(); err != syscall.EINTR {
			return err
		}
	}
}

func CPUTime() (time.Duration, bool) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0, false
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), true
}

func RemoveFile(name string) error {
	err := syscall.Unlink(name)
	if err == syscall.EISDIR {
		err = syscall.Rmdir(name)
	}
	return err
}

func RenameFile(from, to string) error { return syscall.Rename(from, to) }

func ShellCommand(prog string) *exec.Cmd { return exec.Command("/bin/sh", "-c", prog) }

func ShellCommandContext(ctx context.Context, prog string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", prog)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 200 * time.Millisecond
	return cmd
}

func HasShell() bool {
	_, err := os.Stat("/bin/sh")
	return err == nil
}

func Errno(err error) (string, int, bool) {
	var en syscall.Errno
	if !errors.As(err, &en) {
		return "", 0, false
	}
	return en.Error(), int(en), true
}
