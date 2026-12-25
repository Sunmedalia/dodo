package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/tui/tty"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

const maxOSC52Bytes = 100 * 1024

// ProjectEntry summarizes one discovered Dodo project for the multi-project switcher.
type ProjectEntry struct {
	Name               string
	Root               string
	Running            bool
	Active             bool
	ActiveAgents       int
	PendingPermissions int
	AgentErrors        int
	PendingReviews     int
}

// Options configures the next-generation MVU workbench shell.
type Options struct {
	Client               appport.WorkbenchClient
	PaneFactory          pane.Factory
	ThemeName            string
	ModeLabel            string
	ClientID             string
	ClipboardCopy        func(string) error
	OSC52Writer          io.Writer
	OnShutdownDaemon     func(ctx context.Context, force bool) error
	ListProjects         func() []ProjectEntry
	Version              string
	Keybindings          map[string]string
	DesktopNotifications string
	InitialFile          string
	ASCII                bool
}

// Run constructs a WorkbenchModel and runs it on screen until QuitMsg, screen
// closure, or ctx cancellation.
func Run(ctx context.Context, screen tcell.Screen, opts Options) error {
	_, err := RunWithReason(ctx, screen, opts)
	return err
}

// RunWithReason runs the workbench shell on screen and returns the recorded
// exit reason (such as "detach", "shutdown", or "screen closed") alongside any error.
func RunWithReason(ctx context.Context, screen tcell.Screen, opts Options) (string, error) {
	model := New(opts)
	var colorTty *tty.ColorTty
	if screen != nil {
		if rawTty, ok := screen.Tty(); ok {
			if ct, ok := rawTty.(*tty.ColorTty); ok {
				colorTty = ct
			}
		}
		if colorTty != nil {
			if isLight, known := tty.DetectedLightMode(colorTty.ColorScheme(), colorTty.DefaultColors(), tty.ColorsFromEnv()); known {
				model.setTerminalLight(isLight)
			}
		} else {
			if isLight, known := tty.DetectedLightMode(tty.ColorSchemeUnknown, tty.DefaultColors{}, tty.ColorsFromEnv()); known {
				model.setTerminalLight(isLight)
			}
		}
	}
	prog := runtime.NewProgram(screen, model, runtime.Options{
		ColorTty: colorTty,
	})
	err := prog.Run(ctx)
	return prog.ExitReason(), err
}

// EncodeOSC52 encodes text into a standard OSC 52 clipboard escape sequence
// (wrapped in tmux DCS passthrough when TMUX is set). Returns "" when text is
// empty or exceeds maxOSC52Bytes.
func EncodeOSC52(text string) string {
	if text == "" || len(text) > maxOSC52Bytes {
		return ""
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	if strings.TrimSpace(os.Getenv("TMUX")) != "" {
		return "\x1bPtmux;\x1b\x1b]52;c;" + encoded + "\x07\x1b\\"
	}
	return "\x1b]52;c;" + encoded + "\x07"
}

// WriteOSC52 writes the OSC 52 clipboard escape sequence for text to w.
func WriteOSC52(w io.Writer, text string) error {
	if text == "" {
		return nil
	}
	if w == nil {
		return fmt.Errorf("osc52 writer unavailable")
	}
	seq := EncodeOSC52(text)
	if seq == "" {
		return fmt.Errorf("clipboard text exceeds %d bytes", maxOSC52Bytes)
	}
	_, err := io.WriteString(w, seq)
	return err
}
