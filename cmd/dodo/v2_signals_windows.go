//go:build windows

package main

import "os"

func standaloneReloadSignals() []os.Signal {
	return nil
}
