//go:build !darwin && !linux

package daemon

import "net"

func connPeerPID(net.Conn) int { return 0 }
