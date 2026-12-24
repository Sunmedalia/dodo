//go:build !windows

package toolpath

import "os"

// DefaultShell returns the preferred interactive shell on Unix systems.
func DefaultShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	return "/bin/sh"
}
