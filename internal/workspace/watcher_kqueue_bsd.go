//go:build freebsd || openbsd || netbsd || dragonfly

package workspace

import "golang.org/x/sys/unix"

const kqueueOpenMode = unix.O_NONBLOCK | unix.O_RDONLY | unix.O_CLOEXEC
