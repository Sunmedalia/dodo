//go:build windows

package ports

import "syscall"

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	res, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && res == uint32(syscall.WAIT_TIMEOUT)
}
