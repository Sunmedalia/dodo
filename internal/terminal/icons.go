package terminal

import "dodo/internal/toolpath"

// IconCapabilities describes what icon glyphs the host terminal is expected to
// render reliably without missing-glyph tofu boxes.
type IconCapabilities = toolpath.IconCapabilities

// DetectCurrentIconCapabilities inspects the active process environment.
func DetectCurrentIconCapabilities() IconCapabilities {
	return toolpath.DetectCurrentIconCapabilities()
}

// DetectIconCapabilities computes conservative, zero-I/O terminal icon defaults.
func DetectIconCapabilities(getenv func(string) string, goos string) IconCapabilities {
	return toolpath.DetectIconCapabilities(getenv, goos)
}
