//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly)

package attach

import (
	"os"
	"os/signal"
)

func notifyClientSignals(ch chan<- os.Signal) {
	signal.Notify(ch, os.Interrupt)
}
