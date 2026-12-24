package terminal

import "dodo/internal/toolpath"

// DefaultShell returns the preferred interactive shell for the current OS.
func DefaultShell() string {
	return toolpath.DefaultShell()
}
