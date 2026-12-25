//go:build darwin

package workspace

import "golang.org/x/sys/unix"

const kqueueOpenMode = unix.O_EVTONLY | unix.O_CLOEXEC
