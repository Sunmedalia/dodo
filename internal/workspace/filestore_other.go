//go:build !unix && !windows

package workspace

import "os"

func fileIdentity(_ os.FileInfo) (dev, ino uint64, ok bool) {
	return 0, 0, false
}
