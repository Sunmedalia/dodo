//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows)

package ports

func processAlive(int) bool { return false }
