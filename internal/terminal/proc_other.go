//go:build !darwin && !linux

package terminal

func foregroundPGID(fd uintptr) int { return 0 }

func processGroupMembers(pgid int) []ProcessInfo { return nil }

func listSessionMembers(sid int) []sessionMember { return nil }

func processCWD(pid int) string { return "" }

// ParentPID returns the parent process ID of pid, or 0 if unavailable.
func ParentPID(int) int { return 0 }

// ProcessSessionID returns the POSIX session ID of pid, or 0 if unavailable.
func ProcessSessionID(int) int { return 0 }
