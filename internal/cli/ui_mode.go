package cli

import (
	"fmt"
	"os"
	"strings"
)

// Interactive UI version constants for --ui and DODO_UI.
const (
	UIVersionV1 = "v1"
	UIVersionV2 = "v2"
)

// ResolveUIVersion resolves and validates the interactive UI version ("", "v1",
// or "v2") with strict precedence: --ui flag > DODO_UI env > "" (legacy default).
func ResolveUIVersion(flagVal string, flagSet bool, getenv func(string) string) (string, error) {
	source := "--ui"
	raw := flagVal
	if !flagSet {
		if getenv != nil {
			raw = getenv("DODO_UI")
		} else {
			raw = os.Getenv("DODO_UI")
		}
		if strings.TrimSpace(raw) == "" {
			return "", nil
		}
		source = "DODO_UI"
	}
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "", UIVersionV1, UIVersionV2:
		return norm, nil
	default:
		return "", fmt.Errorf("invalid %s value %q (must be %q or %q)", source, raw, UIVersionV1, UIVersionV2)
	}
}
