package termctrl

import (
	"context"
	"path/filepath"
	"strings"

	"dodo/internal/config"
	"dodo/internal/terminal"
)

// Starter creates integrated PTY sessions for workbench terminal panes.
type Starter interface {
	StartTerminalWithOptions(ctx context.Context, opts terminal.StartOptions) (*terminal.Session, error)
}

// StartSession launches a terminal session through starter when non-nil,
// otherwise falling back to terminal.StartWithOptions.
func StartSession(ctx context.Context, starter Starter, opts terminal.StartOptions) (*terminal.Session, error) {
	if starter != nil {
		return starter.StartTerminalWithOptions(ctx, opts)
	}
	return terminal.StartWithOptions(opts)
}

// ShellDirectCommandArgs builds shell invocation arguments to execute cmd
// directly for common Unix and Windows shells.
func ShellDirectCommandArgs(shell, cmd string) []string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.TrimSpace(shell)), ".exe"))
	base = strings.TrimPrefix(base, "-")
	switch base {
	case "cmd":
		return []string{"/C", cmd}
	case "pwsh", "powershell":
		return []string{"-NoLogo", "-Command", cmd}
	case "fish":
		return []string{"-l", "-c", cmd}
	case "zsh", "bash":
		return []string{"-lc", cmd}
	default:
		return []string{"-c", cmd}
	}
}

// ThemeColors aliases terminal.ThemeColors for embedded PTY theme sync.
type ThemeColors = terminal.ThemeColors

// ThemeColorsFromConfig converts a config.Theme into resolved terminal colors.
func ThemeColorsFromConfig(t config.Theme) ThemeColors {
	return terminal.ThemeColorsFromHex(t.Name, t.Foreground, t.Background, t.ANSI)
}

// CloneThemeColors returns a defensive copy of tc so mutations to its palette
// array cannot alias shared state.
func CloneThemeColors(tc ThemeColors) ThemeColors {
	if tc.Palette != nil {
		cp := *tc.Palette
		tc.Palette = &cp
	}
	return tc
}

// ShouldResetCustomTheme reports whether switching to theme t should clear any
// previously injected runtime custom terminal colors.
func ShouldResetCustomTheme(t config.Theme) bool {
	name := strings.ToLower(strings.TrimSpace(t.Name))
	return !t.IsAuto() && name != "terminal-default" && !t.IsTransparent()
}

// ApplySessionThemeAndScrollbackLocked updates sess theme colors and/or
// scrollback limit and clamps *scroll if scrollback shrunk. Caller holds VTMu.
func ApplySessionThemeAndScrollbackLocked(
	sess *terminal.Session,
	scroll *int,
	tc ThemeColors,
	applyTheme bool,
	scrollback int,
	applyScrollback bool,
) {
	if sess == nil {
		return
	}
	if applyTheme {
		sess.ApplyThemeColors(tc)
	}
	if applyScrollback {
		sess.SetScrollbackSize(scrollback)
		if sess.VT != nil && scroll != nil {
			if sbLen := sess.VT.ScrollbackLen(); *scroll > sbLen {
				*scroll = sbLen
			}
		}
	}
}

// ApplyThemeColors applies tc to the tab's live session under VTMu.
func (t *Tab) ApplyThemeColors(tc ThemeColors) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	ApplySessionThemeAndScrollbackLocked(t.Session, &t.Scroll, tc, true, 0, false)
	t.VTMu.Unlock()
}

// ApplyThemeAndScrollback updates theme colors and/or scrollback capacity on
// the tab's live session under VTMu.
func (t *Tab) ApplyThemeAndScrollback(tc ThemeColors, applyTheme bool, scrollback int, applyScrollback bool) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	ApplySessionThemeAndScrollbackLocked(t.Session, &t.Scroll, tc, applyTheme, scrollback, applyScrollback)
	t.VTMu.Unlock()
}
