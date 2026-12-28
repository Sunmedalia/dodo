//go:build !windows

package hostexec

func systemCodePages() (consoleCP, oemCP, acp uint32) {
	return 65001, 65001, 65001
}
