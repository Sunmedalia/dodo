//go:build !windows

package server

import (
	"os"
	"syscall"
)

func daemonReloadSignals() []os.Signal {
	return []os.Signal{syscall.SIGHUP}
}
