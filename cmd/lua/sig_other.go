//go:build !unix

package main

import (
	"os"
	"runtime"
)

func dieInterrupted() {
	if runtime.GOOS == "windows" {
		code := uint32(0xC000013A)
		os.Exit(int(code))
	}
	os.Exit(130)
}
