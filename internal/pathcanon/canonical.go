package pathcanon

import "path/filepath"

// Canonical returns an absolute, clean path with symlinks and (on macOS)
// on-disk canonical casing resolved on the longest existing prefix so symlink
// aliases (/tmp vs /private/tmp) and case-insensitive aliases (/volumes/... vs
// /Volumes/...) always compare equal. Filesystem whitespace is preserved
// verbatim.
func Canonical(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return resolvePrefix(filepath.Clean(path))
}

// Resolve cleans path and resolves symlinks and (on macOS) on-disk canonical
// casing on the longest existing prefix for absolute paths, while keeping
// relative paths relative.
func Resolve(path string) string {
	if path == "" {
		return ""
	}
	clean := filepath.Clean(path)
	if filepath.IsAbs(clean) {
		return resolvePrefix(clean)
	}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(real)
	}
	return clean
}

func resolvePrefix(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return canonicalExistingCase(filepath.Clean(real))
	}
	// Resolve symlinks and canonical case on the longest existing ancestor when
	// the leaf does not exist yet.
	cur := path
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			real = canonicalExistingCase(filepath.Clean(real))
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
}
