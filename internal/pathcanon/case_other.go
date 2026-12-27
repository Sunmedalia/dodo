//go:build !darwin

package pathcanon

// canonicalExistingCase is a no-op outside macOS: Windows filepath.EvalSymlinks
// already normalizes on-disk casing via Win32 FindFirstFile, and POSIX Unix
// filesystems are case-sensitive.
func canonicalExistingCase(path string) string {
	return path
}
