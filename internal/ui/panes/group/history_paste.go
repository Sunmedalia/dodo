package group

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

type groupHistoryRecord struct {
	Text      string `json:"text,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	TS        int64  `json:"ts,omitempty"`
}

type groupClipboardTextMsg struct {
	paneUID string
	text    string
	err     error
}

// SetHistoryScope binds group composer history to a persistent workspace UID
// (matching Agent pane's SetHistoryScope contract for app/panes_host.go).
func (m *Model) SetHistoryScope(uid string) {
	if m == nil || m.historyScope == uid {
		return
	}
	m.historyScope = uid
	m.historyLoaded = false
	m.composer.SetHistory(nil)
}

// SetHistoryPath overrides the persistent history file path (primarily for tests).
func (m *Model) SetHistoryPath(path string) {
	if m == nil {
		return
	}
	m.historyPath = path
	m.historyLoaded = false
	m.ensureHistoryLoaded()
}

// SetWorkspaceRoot sets the workspace root directory used for relative /export paths.
func (m *Model) SetWorkspaceRoot(root string) {
	if m == nil {
		return
	}
	m.workspaceRoot = strings.TrimSpace(root)
}

// SetClipboardTextReader overrides clipboard text reading (primarily for tests).
func (m *Model) SetClipboardTextReader(fn func() (string, error)) {
	if m == nil {
		return
	}
	m.clipboardTextFn = fn
}

func (m *Model) resolvedHistoryPath() string {
	if m.historyPath != "" {
		return m.historyPath
	}
	if m.historyScope == "" {
		return ""
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "dodo", "history.jsonl")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "dodo", "history.jsonl")
}

func (m *Model) ensureHistoryLoaded() {
	if m == nil || m.historyLoaded || m.composer == nil {
		return
	}
	m.historyLoaded = true
	p := m.resolvedHistoryPath()
	if p == "" {
		return
	}
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer f.Close()
	var entries []string
	wsKey := m.historyScope
	rd := bufio.NewReaderSize(f, 32*1024)
	for {
		line, readErr := rd.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && len(trimmed) <= 256*1024 {
			var rec groupHistoryRecord
			if json.Unmarshal([]byte(trimmed), &rec) == nil {
				val := strings.TrimSpace(rec.Text)
				if val == "" {
					val = strings.TrimSpace(rec.Prompt)
				}
				if val != "" && rec.Workspace == wsKey {
					entries = append(entries, val)
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	if len(entries) > 0 {
		existing := m.composer.HistoryEntries()
		if len(existing) > 0 {
			entries = append(entries, existing...)
		}
		if len(entries) > 500 {
			entries = entries[len(entries)-500:]
		}
		m.composer.SetHistory(entries)
	}
}

func (m *Model) persistPromptHistory(prompt string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	p := m.resolvedHistoryPath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	now := m.lastNow
	if now.IsZero() {
		now = time.Now()
	}
	rec := groupHistoryRecord{Text: prompt, Workspace: m.historyScope, TS: now.Unix()}
	if b, err := json.Marshal(rec); err == nil {
		_, _ = f.Write(append(b, '\n'))
	}
}

func (m *Model) openHistoryPicker(ctx pane.Context) {
	m.ensureHistoryLoaded()
	entries := m.composer.HistoryEntries()
	if len(entries) == 0 {
		m.setNotice(kit.ToneNeutral, "Group prompt history is empty", ctx)
		return
	}
	m.popupOpen = false
	p := kit.NewFuzzyPicker(m.paneUID+":history", "Prompt History (Ctrl+R)")
	p.Placeholder = "Search previous messages or commands…"
	p.EmptyText = "No matching history"
	p.Modal.WidthPct = 82
	p.Modal.HeightPct = 68
	items := make([]kit.PickerItem, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		raw := strings.TrimSpace(entries[i])
		if raw == "" || seen[raw] {
			continue
		}
		seen[raw] = true
		title := strings.ReplaceAll(raw, "\n", " ↵ ")
		items = append(items, kit.PickerItem{
			ID:       fmt.Sprintf("h:%d", i),
			Title:    title,
			Category: "History",
			Keywords: raw,
			Data:     raw,
		})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalHistory
}

func (m *Model) openPasteEditorForm(p kit.FoldedPaste) {
	m.popupOpen = false
	m.pasteEditID = p.ID
	fm := kit.NewFormModal(m.paneUID+":paste_edit", fmt.Sprintf("Edit Paste #%d (%d lines)", p.ID, p.Lines))
	fm.MultilineNewlineOnEnter = true
	fm.Open(fmt.Sprintf("Edit Paste #%d", p.ID), "Save (Ctrl+S)", []kit.FormField{
		{ID: "text", Label: "Pasted Content", Kind: kit.FieldMultiline, Value: p.Text, Placeholder: "Empty removes paste pill"},
	}, p.ID)
	fm.ExtraActions = []kit.FormAction{
		{ID: "expand", Label: "Expand Inline", Key: "ctrl+e", Tone: kit.ToneInfo},
		{ID: "remove", Label: "Remove", Key: "ctrl+d", Tone: kit.ToneError},
	}
	m.formModal = fm
	m.activeModal = modalPasteEdit
}

func (m *Model) readClipboardTextCmd() runtime.Cmd {
	paneUID := m.paneUID
	reader := m.clipboardTextFn
	return func(ctx context.Context) runtime.Msg {
		if reader != nil {
			txt, err := reader()
			return groupClipboardTextMsg{paneUID: paneUID, text: txt, err: err}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		txt, err := readSystemClipboardText(callCtx)
		return groupClipboardTextMsg{paneUID: paneUID, text: txt, err: err}
	}
}

func readSystemClipboardText(ctx context.Context) (string, error) {
	switch goruntime.GOOS {
	case "darwin":
		out, err := exec.CommandContext(ctx, "pbpaste").Output()
		return string(out), err
	case "windows":
		out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command", "Get-Clipboard -Raw").Output()
		return string(out), err
	default:
		if wl, err := exec.LookPath("wl-paste"); err == nil {
			if out, err := exec.CommandContext(ctx, wl, "--no-newline").Output(); err == nil {
				return string(out), nil
			}
		}
		if xclip, err := exec.LookPath("xclip"); err == nil {
			if out, err := exec.CommandContext(ctx, xclip, "-selection", "clipboard", "-o").Output(); err == nil {
				return string(out), nil
			}
		}
		return "", fmt.Errorf("no clipboard utility available")
	}
}
