//go:build darwin

package pathcanon

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// canonicalExistingCase resolves the on-disk canonical casing of an existing,
// symlink-resolved absolute path on macOS using getattrlist(ATTR_CMN_FULLPATH).
// Using getattrlist avoids opening the path (so it works on 0000-mode files and
// Unix domain sockets, and never blocks on FIFOs) while respecting case-sensitive
// APFS volumes.
func canonicalExistingCase(path string) string {
	if path == "" || !filepath.IsAbs(path) {
		return path
	}
	got, ok := darwinFullPath(path)
	if !ok {
		return path
	}
	// Guard against hard-linked regular files where the kernel vnode name cache
	// may return a sibling hard link's basename instead of the requested path.
	if got != path && !strings.EqualFold(filepath.Base(got), filepath.Base(path)) {
		if st, err := os.Lstat(path); err == nil && !st.IsDir() {
			parent := filepath.Dir(path)
			if parent != path {
				if canonParent, ok := darwinFullPath(parent); ok {
					return filepath.Clean(filepath.Join(canonParent, canonicalEntryName(canonParent, filepath.Base(path))))
				}
			}
			return path
		}
	}
	return got
}

func darwinFullPath(path string) (string, bool) {
	cpath, err := unix.BytePtrFromString(path)
	if err != nil {
		return "", false
	}
	attrList := unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr:  unix.ATTR_CMN_FULLPATH,
	}
	var buf [12 + 4096]byte
	_, _, errno := unix.Syscall6(
		unix.SYS_GETATTRLIST,
		uintptr(unsafe.Pointer(cpath)),
		uintptr(unsafe.Pointer(&attrList)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		0,
		0,
	)
	if errno != 0 {
		return "", false
	}
	totalLen := int(binary.LittleEndian.Uint32(buf[0:4]))
	if totalLen < 12 || totalLen > len(buf) {
		return "", false
	}
	dataOff := int(int32(binary.LittleEndian.Uint32(buf[4:8])))
	dataLen := int(binary.LittleEndian.Uint32(buf[8:12]))
	start := 4 + dataOff
	end := start + dataLen
	if dataOff < 8 || dataLen <= 0 || start < 12 || end > totalLen || end > len(buf) {
		return "", false
	}
	raw := buf[start:end]
	if nul := bytes.IndexByte(raw, 0); nul >= 0 {
		raw = raw[:nul]
	}
	if len(raw) == 0 || raw[0] != '/' {
		return "", false
	}
	return filepath.Clean(string(raw)), true
}

func canonicalEntryName(dir, base string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return base
	}
	folded := ""
	for _, entry := range entries {
		name := entry.Name()
		if name == base {
			return name
		}
		if folded == "" && strings.EqualFold(name, base) {
			folded = name
		}
	}
	if folded != "" {
		return folded
	}
	return base
}
