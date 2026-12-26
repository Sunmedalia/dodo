package cli

import (
	"fmt"
	"os"
	"strings"
)

// Interactive UI version constant for --ui and DODO_UI.
const (
	UIVersionV2 = "v2"
)

// ResolveUIVersion resolves and validates the interactive UI version ("v2")
// with strict precedence: --ui flag > DODO_UI env > "v2" (default).
// Legacy "v1" is explicitly rejected since internal/tui has been retired.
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
			return UIVersionV2, nil
		}
		source = "DODO_UI"
	}
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "", UIVersionV2:
		return UIVersionV2, nil
	case "v1":
		return "", fmt.Errorf("invalid %s value %q: legacy v1 UI has been retired (only %q is supported)", source, raw, UIVersionV2)
	default:
		return "", fmt.Errorf("invalid %s value %q (must be %q)", source, raw, UIVersionV2)
	}
}
