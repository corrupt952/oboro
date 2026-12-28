//go:build unix

package main

import (
	"os"
	"syscall"
)

func dieInterrupted() { _ = syscall.Kill(os.Getpid(), syscall.SIGINT) }
