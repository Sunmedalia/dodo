//go:build windows

package server

import "os"

func daemonReloadSignals() []os.Signal {
	return nil
}
