//go:build darwin

package terminal

import (
	"context"
	"encoding/binary"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	darwinProcInfoCallPIDFDInfo = 3 // PROC_INFO_CALL_PIDFDINFO
	darwinProcPIDListFDs        = 1 // PROC_PIDLISTFDS
	darwinProcPIDFDSocketInfo   = 3 // PROC_PIDFDSOCKETINFO
	darwinProxFDTypeSocket      = 2 // PROX_FDTYPE_SOCKET

	darwinProcFDInfoSize   = 8
	darwinSocketFDInfoSize = 792 // sizeof(struct socket_fdinfo) on darwin arm64/amd64
	darwinOffSoiFamily     = 184 // offsetof(struct socket_fdinfo, psi.soi_family)
	darwinOffSoiKind       = 256 // offsetof(struct socket_fdinfo, psi.soi_kind)
	darwinOffInsiLPort     = 268 // offsetof(struct socket_fdinfo, psi.soi_proto.pri_tcp.tcpsi_ini.insi_lport)
	darwinOffInsiVFlag     = 288 // offsetof(struct socket_fdinfo, psi.soi_proto.pri_tcp.tcpsi_ini.insi_vflag)
	darwinOffInsiLAddr     = 312 // offsetof(struct socket_fdinfo, psi.soi_proto.pri_tcp.tcpsi_ini.insi_laddr)
	darwinOffTcpsiState    = 344 // offsetof(struct socket_fdinfo, psi.soi_proto.pri_tcp.tcpsi_state)
	darwinSockInfoTCP      = 2   // SOCKINFO_TCP
	darwinTCPSListen       = 1   // TSI_S_LISTEN
	darwinIniIPv4          = 1
	darwinIniIPv6          = 2
	darwinAFInet           = 2
	darwinAFInet6          = 30
)

func listeningPortsForPIDTreesOS(rootPIDs []int) map[int][]ListeningPort {
	childrenByPPID, commByPID := readDarwinProcessTree()
	pidOwners := expandPIDTrees(rootPIDs, childrenByPPID)
	if len(pidOwners) == 0 {
		return nil
	}

	res := make(map[int][]ListeningPort)
	syscallOK := false
	for pid, roots := range pidOwners {
		ports, ok := darwinListeningPortsForPID(pid, commByPID[pid])
		if ok {
			syscallOK = true
		}
		for _, lp := range ports {
			for _, r := range roots {
				res[r] = append(res[r], lp)
			}
		}
	}
	if syscallOK {
		return res
	}

	// Fallback: targeted lsof only for the exact PIDs in dodo's terminal trees.
	pidList := make([]string, 0, len(pidOwners))
	for pid := range pidOwners {
		pidList = append(pidList, strconv.Itoa(pid))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-p", strings.Join(pidList, ","), "-iTCP", "-sTCP:LISTEN", "-F", "pcn").Output()
	if err != nil && len(out) == 0 {
		return res
	}
	for _, lp := range parseLsofListeningOutput(string(out)) {
		for _, r := range pidOwners[lp.PID] {
			res[r] = append(res[r], lp)
		}
	}
	return res
}

func readDarwinProcessTree() (map[int][]int, map[int]string) {
	children := make(map[int][]int)
	comms := make(map[int]string)
	kprocs, err := unix.SysctlKinfoProcSlice("kern.proc.all", 0)
	if err != nil {
		return children, comms
	}
	for _, kp := range kprocs {
		pid := int(kp.Proc.P_pid)
		ppid := int(kp.Eproc.Ppid)
		if pid <= 0 {
			continue
		}
		comms[pid] = darwinCString(kp.Proc.P_comm[:])
		if ppid > 0 {
			children[ppid] = append(children[ppid], pid)
		}
	}
	return children, comms
}

func darwinListeningPortsForPID(pid int, procName string) ([]ListeningPort, bool) {
	// 1. Query required buffer size for PROC_PIDLISTFDS.
	r1, _, errno := unix.Syscall6(
		unix.SYS_PROC_INFO,
		darwinProcInfoCallPID,
		uintptr(pid),
		darwinProcPIDListFDs,
		0,
		0,
		0,
	)
	if errno != 0 || int(r1) <= 0 {
		return nil, false
	}
	bufSize := int(r1) + 64*darwinProcFDInfoSize
	if bufSize > 2<<20 {
		bufSize = 2 << 20
	}
	fdBuf := make([]byte, bufSize)
	r2, _, errno := unix.Syscall6(
		unix.SYS_PROC_INFO,
		darwinProcInfoCallPID,
		uintptr(pid),
		darwinProcPIDListFDs,
		0,
		uintptr(unsafe.Pointer(&fdBuf[0])),
		uintptr(len(fdBuf)),
	)
	if errno != 0 || int(r2) < 0 {
		return nil, false
	}
	nFDs := int(r2) / darwinProcFDInfoSize

	var ports []ListeningPort
	var sockBuf [darwinSocketFDInfoSize]byte
	for i := 0; i < nFDs; i++ {
		off := i * darwinProcFDInfoSize
		fd := int32(binary.LittleEndian.Uint32(fdBuf[off : off+4]))
		fdType := binary.LittleEndian.Uint32(fdBuf[off+4 : off+8])
		if fdType != darwinProxFDTypeSocket {
			continue
		}
		sr, _, sErr := unix.Syscall6(
			unix.SYS_PROC_INFO,
			darwinProcInfoCallPIDFDInfo,
			uintptr(pid),
			darwinProcPIDFDSocketInfo,
			uintptr(fd),
			uintptr(unsafe.Pointer(&sockBuf[0])),
			uintptr(len(sockBuf)),
		)
		if sErr != 0 || int(sr) < darwinOffTcpsiState+4 {
			continue
		}
		family := int32(binary.LittleEndian.Uint32(sockBuf[darwinOffSoiFamily : darwinOffSoiFamily+4]))
		if family != darwinAFInet && family != darwinAFInet6 {
			continue
		}
		kind := int32(binary.LittleEndian.Uint32(sockBuf[darwinOffSoiKind : darwinOffSoiKind+4]))
		if kind != darwinSockInfoTCP {
			continue
		}
		tcpState := int32(binary.LittleEndian.Uint32(sockBuf[darwinOffTcpsiState : darwinOffTcpsiState+4]))
		if tcpState != darwinTCPSListen {
			continue
		}
		// insi_lport holds the port in network byte order in the low 16 bits.
		rawPort := binary.BigEndian.Uint16(sockBuf[darwinOffInsiLPort : darwinOffInsiLPort+2])
		if rawPort == 0 {
			continue
		}
		vflag := sockBuf[darwinOffInsiVFlag]
		proto := "tcp"
		addr := "0.0.0.0"
		if family == darwinAFInet6 || (vflag&darwinIniIPv6) != 0 {
			proto = "tcp6"
			ip := net.IP(append([]byte(nil), sockBuf[darwinOffInsiLAddr:darwinOffInsiLAddr+16]...))
			addr = ip.String()
		} else {
			ip := net.IPv4(
				sockBuf[darwinOffInsiLAddr+12],
				sockBuf[darwinOffInsiLAddr+13],
				sockBuf[darwinOffInsiLAddr+14],
				sockBuf[darwinOffInsiLAddr+15],
			)
			addr = ip.String()
		}
		ports = append(ports, ListeningPort{
			Proto:   proto,
			Address: addr,
			Port:    int(rawPort),
			PID:     pid,
			Process: procName,
			URL:     FormatPortURL(addr, int(rawPort)),
		})
	}
	return ports, true
}
