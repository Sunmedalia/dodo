//go:build !windows

package main

import (
	"os"
	"syscall"
)

func standaloneReloadSignals() []os.Signal {
	return []os.Signal{syscall.SIGHUP}
}
