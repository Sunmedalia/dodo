package agent

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
)

type agentFormKind uint8

const (
	formNone agentFormKind = iota
	formGoal
	formLoop
	formPasteEdit
)

type agentInfoKind uint8

const (
	infoNone agentInfoKind = iota
	infoMCP
	infoPaste
	infoHelp
	infoGoal
	infoLoop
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
	historyScope  string
	historyLoaded bool

	clipboardImageFn func() ([]byte, string, error)

	formKind        agentFormKind
	formModal       *kit.FormModal
	pasteEditID     int
	confirmModal    *kit.ConfirmModal
	pendingRewindPt appport.RewindPointInfo
	rewindCache     []appport.RewindPointInfo

	infoKind   agentInfoKind
	infoModal  *kit.Modal
	infoScroll int
	mcpServers []appport.MCPServerStatusInfo
	mcpSel     int
	controlSel int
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

type clipboardTextMsg struct {
	text string
	err  error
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
	Text      string `json:"text,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	TS        int64  `json:"ts,omitempty"`
}

// SetHistoryScope binds history to a persistent workspace UID. Numeric IDs
// are only unique within one daemon and cannot safely identify old records.
func (m *Model) SetHistoryScope(uid string) {
	if m.depth.historyScope == uid {
		return
	}
	m.depth.historyScope = uid
	m.depth.historyLoaded = false
	m.composer.SetHistory(nil)
}

func (m *Model) resolvedHistoryPath() string {
	if m.depth.historyPath != "" {
		return m.depth.historyPath
	}
	if m.depth.historyScope == "" {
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
	wsKey := m.depth.historyScope
	rd := bufio.NewReaderSize(f, 32*1024)
	for {
		line, readErr := rd.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && len(trimmed) <= 256*1024 {
			var rec historyRecord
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
		// Merge persisted entries before any in-memory entries already submitted this session.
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
	rec := historyRecord{Text: prompt, Workspace: m.depth.historyScope, TS: m.nowTime().Unix()}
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
	base := strings.TrimSpace(att.Label)
	if base == "" {
		base = fmt.Sprintf("image-%d.png", m.depth.nextImgID)
	}
	// Prefix with monotonic ID so duplicate basenames (e.g. two screen.png files)
	// never collide in composer chips or leak after deleting one chip.
	att.Label = fmt.Sprintf("#%d:%s", m.depth.nextImgID, base)
	chip := "img" + att.Label
	m.depth.pendingImages = append(m.depth.pendingImages, att)
	m.composer.AddAttachment(chip)
	m.setNotice("Attached "+base, kit.ToneSuccess, ctx)
}

func (m *Model) syncRemovedImageAttachments() {
	if len(m.depth.pendingImages) == 0 {
		return
	}
	kept := m.depth.pendingImages[:0]
	for _, img := range m.depth.pendingImages {
		if slices.Contains(m.composer.Attachments, "img"+img.Label) || slices.Contains(m.composer.Attachments, "img:"+img.Label) {
			kept = append(kept, img)
		}
	}
	m.depth.pendingImages = kept
}

func parseDroppedPathToken(tok string) (string, bool) {
	clean := strings.TrimSpace(tok)
	if clean == "" {
		return "", false
	}
	if len(clean) >= 2 && ((clean[0] == '\'' && clean[len(clean)-1] == '\'') || (clean[0] == '"' && clean[len(clean)-1] == '"')) {
		clean = clean[1 : len(clean)-1]
	}
	if strings.HasPrefix(strings.ToLower(clean), "file://") {
		if u, err := url.Parse(clean); err == nil {
			decoded, err := url.PathUnescape(u.Path)
			if err != nil {
				decoded = u.Path
			}
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				clean = `\\` + u.Host + strings.ReplaceAll(decoded, "/", `\`)
			} else if len(decoded) >= 3 && decoded[0] == '/' && ((decoded[1] >= 'A' && decoded[1] <= 'Z') || (decoded[1] >= 'a' && decoded[1] <= 'z')) && decoded[2] == ':' {
				clean = strings.ReplaceAll(decoded[1:], "/", `\`)
			} else {
				clean = decoded
			}
		}
	} else {
		clean = strings.ReplaceAll(clean, `\ `, " ")
	}
	if strings.HasPrefix(clean, "~/") || clean == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if clean == "~" {
				clean = home
			} else {
				clean = filepath.Join(home, clean[2:])
			}
		}
	}
	isWinAbs := len(clean) >= 3 && ((clean[0] >= 'A' && clean[0] <= 'Z') || (clean[0] >= 'a' && clean[0] <= 'z')) && clean[1] == ':' && (clean[2] == '\\' || clean[2] == '/')
	isUNC := strings.HasPrefix(clean, `\\`)
	if !filepath.IsAbs(clean) && !isWinAbs && !isUNC {
		return "", false
	}
	return clean, true
}

func (m *Model) tryAttachDroppedPaths(raw string, ctx pane.Context) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	var candidates []string
	if strings.ContainsRune(trimmed, '\n') {
		for _, ln := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(ln) != "" {
				candidates = append(candidates, ln)
			}
		}
	} else {
		candidates = textutil.ParseShellArgs(trimmed)
	}
	if len(candidates) == 0 {
		return false
	}
	type resolvedDrop struct {
		path  string
		isImg bool
		mime  string
		tooBg bool
	}
	var drops []resolvedDrop
	for _, cand := range candidates {
		clean, ok := parseDroppedPathToken(cand)
		if !ok {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil {
			return false
		}
		ext := strings.ToLower(filepath.Ext(clean))
		if mime, isImg := imageExts[ext]; isImg && !info.IsDir() {
			drops = append(drops, resolvedDrop{path: clean, isImg: true, mime: mime, tooBg: info.Size() > 8*1024*1024})
		} else {
			drops = append(drops, resolvedDrop{path: clean})
		}
	}
	if len(drops) == 0 {
		return false
	}
	for _, d := range drops {
		if d.isImg {
			if d.tooBg {
				m.setNotice("Image exceeds 8MB limit: "+filepath.Base(d.path), kit.ToneWarning, ctx)
				continue
			}
			data, err := os.ReadFile(d.path)
			if err != nil {
				continue
			}
			m.addImageAttachment(appport.PromptAttachment{
				MimeType: d.mime,
				Data:     base64.StdEncoding.EncodeToString(data),
				Path:     d.path,
				Label:    filepath.Base(d.path),
			}, ctx)
			continue
		}
		m.composer.AddAttachment(d.path)
	}
	if len(drops) == 1 && !drops[0].isImg {
		m.setNotice("Attached "+filepath.Base(drops[0].path), kit.ToneInfo, ctx)
	} else if len(drops) > 1 {
		m.setNotice(fmt.Sprintf("Attached %d dropped files", len(drops)), kit.ToneInfo, ctx)
	}
	return true
}

func (m *Model) readClipboardImageCmd() uirt.Cmd {
	reader := m.depth.clipboardImageFn
	return func(ctx context.Context) uirt.Msg {
		var (
			data []byte
			mime string
			err  error
		)
		if reader != nil {
			data, mime, err = reader()
		} else {
			if ctx == nil {
				ctx = context.Background()
			}
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			data, mime, err = readSystemClipboardImage(callCtx)
			if err != nil || len(data) == 0 {
				if txt, terr := readSystemClipboardText(callCtx); terr == nil && strings.TrimSpace(txt) != "" {
					return clipboardTextMsg{text: txt}
				}
			}
		}
		if err != nil {
			return clipboardImageMsg{err: err}
		}
		if len(data) == 0 {
			return clipboardImageMsg{err: fmt.Errorf("clipboard does not contain an image")}
		}
		if len(data) > 8*1024*1024 {
			return clipboardImageMsg{err: fmt.Errorf("clipboard image exceeds 8MB limit")}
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

func readSystemClipboardText(ctx context.Context) (string, error) {
	switch runtime.GOOS {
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
		return "", fmt.Errorf("no clipboard text utility found")
	}
}

func readSystemClipboardImage(ctx context.Context) ([]byte, string, error) {
	switch runtime.GOOS {
	case "darwin":
		if pngpaste, err := exec.LookPath("pngpaste"); err == nil {
			out, err := exec.CommandContext(ctx, pngpaste, "-").Output()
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
		if err := exec.CommandContext(ctx, "osascript", "-e", script).Run(); err != nil {
			return nil, "", fmt.Errorf("no PNG image in clipboard")
		}
		data, err := os.ReadFile(tmpPath)
		return data, "image/png", err
	case "windows":
		tmp, err := os.CreateTemp("", "dodo-clip-*.png")
		if err != nil {
			return nil, "", err
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(tmpPath)
		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; $img = [Windows.Forms.Clipboard]::GetImage(); if ($img -eq $null) { exit 1 }; $img.Save('%s', [System.Drawing.Imaging.ImageFormat]::Png)`, strings.ReplaceAll(tmpPath, "'", "''"))
		if err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", ps).Run(); err != nil {
			return nil, "", fmt.Errorf("no PNG image in clipboard")
		}
		data, err := os.ReadFile(tmpPath)
		return data, "image/png", err
	default:
		if wl, err := exec.LookPath("wl-paste"); err == nil {
			if out, err := exec.CommandContext(ctx, wl, "--type", "image/png").Output(); err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		if xclip, err := exec.LookPath("xclip"); err == nil {
			if out, err := exec.CommandContext(ctx, xclip, "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		return nil, "", fmt.Errorf("no clipboard image utility found")
	}
}
