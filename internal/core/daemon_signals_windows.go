//go:build windows

package core

import "os"

func daemonReloadSignals() []os.Signal {
	return nil
}
