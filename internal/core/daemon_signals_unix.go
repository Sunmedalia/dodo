//go:build !windows

package core

import (
	"os"
	"syscall"
)

func daemonReloadSignals() []os.Signal {
	return []os.Signal{syscall.SIGHUP}
}
