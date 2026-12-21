//go:build linux

package daemon

import (
	"net"

	"golang.org/x/sys/unix"
)

func connPeerPID(conn net.Conn) int {
	uc, ok := conn.(*net.UnixConn)
	if !ok || uc == nil {
		return 0
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0
	}
	var pid int
	_ = raw.Control(func(fd uintptr) {
		if ucred, gerr := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED); gerr == nil && ucred != nil && ucred.Pid > 0 {
			pid = int(ucred.Pid)
		}
	})
	return pid
}
