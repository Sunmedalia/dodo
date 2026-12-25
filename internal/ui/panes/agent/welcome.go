package agent

import (
	"os/exec"
	"strings"
	"sync"
)

type detectedCLI struct {
	id    string
	label string
}

var (
	detectCLIsOnce sync.Once
	cachedCLIs     []detectedCLI
)

func detectInstalledCLIs() []detectedCLI {
	detectCLIsOnce.Do(func() {
		candidates := []struct {
			id, bin, label string
		}{
			{"claude", "claude", "Claude Code"},
			{"codex", "codex", "Codex"},
			{"gemini", "gemini", "Gemini CLI"},
			{"opencode", "opencode", "OpenCode"},
			{"pi", "pi", "Pi"},
		}
		for _, c := range candidates {
			if _, err := exec.LookPath(c.bin); err == nil {
				cachedCLIs = append(cachedCLIs, detectedCLI{id: c.id, label: c.label})
			}
		}
	})
	return cachedCLIs
}

func formatDetectedCLILine() string {
	clis := detectInstalledCLIs()
	if len(clis) == 0 {
		return ""
	}
	names := make([]string, 0, len(clis))
	for _, c := range clis {
		names = append(names, c.label)
	}
	return "Detected local CLIs: " + strings.Join(names, " · ") + "  (^B v to launch in split terminal)"
}
