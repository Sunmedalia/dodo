package agent

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
)

type agentFormKind uint8

const (
	formNone agentFormKind = iota
	formGoal
	formLoop
)

type agentInfoKind uint8

const (
	infoNone agentInfoKind = iota
	infoMCP
	infoPaste
	infoHelp
)

type depthState struct {
	plan            []appport.PlanEntryInfo
	planExpanded    bool
	goal            *appport.GoalModeInfo
	loop            *appport.LoopModeInfo
	verification    string
	thinkingDisplay string
	turnStartedAt   time.Time
	draft           string

	pendingImages []appport.PromptAttachment
	nextImgID     int

	dynamicSlash []slashCommandSpec
	slashFetched bool
	lastEscAt    time.Time

	historyPath   string
	historyLoaded bool

	clipboardImageFn func() ([]byte, string, error)

	formKind        agentFormKind
	formModal       *kit.FormModal
	confirmModal    *kit.ConfirmModal
	pendingRewindPt appport.RewindPointInfo
	rewindCache     []appport.RewindPointInfo

	infoKind   agentInfoKind
	infoModal  *kit.Modal
	infoScroll int
	mcpServers []appport.MCPServerStatusInfo
	mcpSel     int
}

// Hit data types for depth bars & controls.
type planToggleHit struct{}
type runModeBtnHit struct {
	kind   string
	action string
}

// Async messages for Wave C2 depth workflows.
type slashCommandsMsg struct {
	cmds []appport.SlashCommandInfo
	err  error
}

type sessionSearchMsg struct {
	query string
	hits  []appport.AgentSessionSearchHit
	err   error
}

type mcpStatusMsg struct {
	servers []appport.MCPServerStatusInfo
	err     error
}

type clipboardImageMsg struct {
	att appport.PromptAttachment
	err error
}

// SetHistoryPath overrides the persistent history file path (primarily for tests).
func (m *Model) SetHistoryPath(path string) {
	if m == nil {
		return
	}
	m.depth.historyPath = path
	m.depth.historyLoaded = false
	m.ensureHistoryLoaded()
}

// SetClipboardImageReader overrides clipboard image reading (primarily for tests).
func (m *Model) SetClipboardImageReader(fn func() ([]byte, string, error)) {
	if m == nil {
		return
	}
	m.depth.clipboardImageFn = fn
}

func (m *Model) advPort() appport.AgentAdvancedPort {
	if m == nil || m.agent == nil {
		return nil
	}
	adv, _ := m.agent.(appport.AgentAdvancedPort)
	return adv
}

func (m *Model) hasDepthModal() bool {
	return m.depth.formKind != formNone || m.depth.confirmModal != nil || m.depth.infoKind != infoNone
}

// --- Persistent Prompt History (~/.config/dodo/history.jsonl) ---

type historyRecord struct {
	Prompt string `json:"prompt"`
	TS     int64  `json:"ts,omitempty"`
}

func (m *Model) resolvedHistoryPath() string {
	if m.depth.historyPath != "" {
		return m.depth.historyPath
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "dodo", "history.jsonl")
}

func (m *Model) ensureHistoryLoaded() {
	if m.depth.historyLoaded || m.composer == nil {
		return
	}
	m.depth.historyLoaded = true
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
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec historyRecord
		if json.Unmarshal([]byte(line), &rec) == nil && strings.TrimSpace(rec.Prompt) != "" {
			entries = append(entries, rec.Prompt)
		}
	}
	if len(entries) > 0 {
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
	rec := historyRecord{Prompt: prompt, TS: m.nowTime().Unix()}
	if b, err := json.Marshal(rec); err == nil {
		_, _ = f.Write(append(b, '\n'))
	}
}

// --- History Reverse Search (Ctrl+R) ---

func (m *Model) openHistoryPicker(ctx pane.Context) {
	m.ensureHistoryLoaded()
	entries := m.composer.HistoryEntries()
	if len(entries) == 0 {
		m.setNotice("Prompt history is empty", kit.ToneNeutral, ctx)
		return
	}
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerHistory
	m.pickerBusy = false
	p := kit.NewFuzzyPicker("agent-history:"+m.paneUID, "Prompt History (Ctrl+R)")
	p.Placeholder = "Search previous prompts…"
	p.EmptyText = "No matching prompts"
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
			Data:     raw,
		})
	}
	p.SetItems(items)
	m.picker = p
}

// --- Session Full-Text Search (/search) ---

func (m *Model) openSearchSessionsPicker(query string) uirt.Cmd {
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerSessionSearch
	m.pickerBusy = true
	p := kit.NewFuzzyPicker("agent-sess-search:"+m.paneUID, "Search Saved Sessions")
	p.Placeholder = "Filter matches…"
	p.EmptyText = "Searching sessions…"
	p.Modal.WidthPct = 86
	p.Modal.HeightPct = 74
	m.picker = p
	return m.searchSessionsCmd(query, true)
}

func (m *Model) handleSessionSearchMsg(msg sessionSearchMsg, ctx pane.Context) {
	if m.activePicker != pickerSessionSearch || m.picker == nil {
		return
	}
	m.pickerBusy = false
	if msg.err != nil {
		m.activePicker = pickerNone
		m.setNotice("Session search failed: "+msg.err.Error(), kit.ToneError, ctx)
		return
	}
	items := make([]kit.PickerItem, 0, len(msg.hits))
	for _, h := range msg.hits {
		title := strings.TrimSpace(h.Title)
		if title == "" {
			title = h.SessionID
		}
		det := strings.TrimSpace(h.Snippet)
		if h.UpdatedAt != "" {
			if det != "" {
				det += " · " + h.UpdatedAt
			} else {
				det = h.UpdatedAt
			}
		}
		items = append(items, kit.PickerItem{
			ID:           h.SessionID,
			Title:        title,
			Category:     "Session",
			CategoryTone: kit.ToneAccent,
			Detail:       det,
			Keywords:     h.Snippet + " " + h.SessionID,
		})
	}
	m.picker.EmptyText = "No matching sessions found"
	m.picker.SetItems(items)
}

// --- Clipboard Image & Drag-Drop File Attachment ---

var imageExts = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
}

func (m *Model) addImageAttachment(att appport.PromptAttachment, ctx pane.Context) {
	m.depth.nextImgID++
	if strings.TrimSpace(att.Label) == "" {
		att.Label = fmt.Sprintf("image-%d.png", m.depth.nextImgID)
	}
	chip := "img:" + att.Label
	m.depth.pendingImages = append(m.depth.pendingImages, att)
	m.composer.AddAttachment(chip)
	m.setNotice("Attached "+att.Label, kit.ToneSuccess, ctx)
}

func (m *Model) syncRemovedImageAttachments() {
	if len(m.depth.pendingImages) == 0 {
		return
	}
	kept := m.depth.pendingImages[:0]
	for _, img := range m.depth.pendingImages {
		if slices.Contains(m.composer.Attachments, "img:"+img.Label) {
			kept = append(kept, img)
		}
	}
	m.depth.pendingImages = kept
}

func (m *Model) tryAttachDroppedPaths(raw string, ctx pane.Context) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(trimmed, '\n') {
		return false
	}
	clean := trimmed
	if len(clean) >= 2 && ((clean[0] == '\'' && clean[len(clean)-1] == '\'') || (clean[0] == '"' && clean[len(clean)-1] == '"')) {
		clean = clean[1 : len(clean)-1]
	}
	clean = strings.ReplaceAll(clean, `\ `, " ")
	if !filepath.IsAbs(clean) {
		return false
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
		return false
	}
	ext := strings.ToLower(filepath.Ext(clean))
	if mime, isImg := imageExts[ext]; isImg {
		if info.Size() > 8*1024*1024 {
			m.setNotice("Image exceeds 8MB limit", kit.ToneWarning, ctx)
			return true
		}
		data, err := os.ReadFile(clean)
		if err != nil {
			return false
		}
		m.addImageAttachment(appport.PromptAttachment{
			MimeType: mime,
			Data:     base64.StdEncoding.EncodeToString(data),
			Path:     clean,
			Label:    filepath.Base(clean),
		}, ctx)
		return true
	}
	m.composer.AddAttachment(clean)
	m.setNotice("Attached "+filepath.Base(clean), kit.ToneInfo, ctx)
	return true
}

func (m *Model) readClipboardImageCmd() uirt.Cmd {
	reader := m.depth.clipboardImageFn
	if reader == nil {
		reader = readSystemClipboardImage
	}
	return func(context.Context) uirt.Msg {
		data, mime, err := reader()
		if err != nil {
			return clipboardImageMsg{err: err}
		}
		if len(data) == 0 {
			return clipboardImageMsg{err: fmt.Errorf("clipboard does not contain an image")}
		}
		if mime == "" {
			mime = "image/png"
		}
		return clipboardImageMsg{
			att: appport.PromptAttachment{
				MimeType: mime,
				Data:     base64.StdEncoding.EncodeToString(data),
			},
		}
	}
}

func readSystemClipboardImage() ([]byte, string, error) {
	switch runtime.GOOS {
	case "darwin":
		if pngpaste, err := exec.LookPath("pngpaste"); err == nil {
			out, err := exec.Command(pngpaste, "-").Output()
			if err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		tmp, err := os.CreateTemp("", "dodo-clip-*.png")
		if err != nil {
			return nil, "", err
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(tmpPath)
		script := fmt.Sprintf(`try
set f to open for access POSIX file %q with write permission
write (the clipboard as «class PNGf») to f
close access f
on error errMsg
error errMsg
end try`, tmpPath)
		if err := exec.Command("osascript", "-e", script).Run(); err != nil {
			return nil, "", fmt.Errorf("no PNG image in clipboard")
		}
		data, err := os.ReadFile(tmpPath)
		return data, "image/png", err
	default:
		if wl, err := exec.LookPath("wl-paste"); err == nil {
			if out, err := exec.Command(wl, "--type", "image/png").Output(); err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		if xclip, err := exec.LookPath("xclip"); err == nil {
			if out, err := exec.Command(xclip, "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		return nil, "", fmt.Errorf("no clipboard image utility found")
	}
}
