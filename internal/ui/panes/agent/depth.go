package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
)

const (
	maxPersistedHistory   = 500
	maxComposerImages     = 4
	maxAttachmentImgBytes = 10 * 1024 * 1024
)

type agentFormKind uint8

const (
	formNone agentFormKind = iota
	formGoal
	formLoop
	formPasteEdit
	formSessionSearch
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
	plan             []appport.PlanEntryInfo
	planExpanded     bool
	planManualToggle bool
	goal             *appport.GoalModeInfo
	loop             *appport.LoopModeInfo
	verification     string
	autoVerify       string
	goalMaxIters     int
	loopMaxIters     int
	thinkingDisplay  string
	turnStartedAt    time.Time
	draft            string
	draftPending     bool
	restoredDraft    string
	workspaceRoot    string

	pendingImages []appport.PromptAttachment
	nextImgID     int

	dynamicSlash []slashCommandSpec
	slashFetched bool
	lastEscAt    time.Time

	historyPath   string
	historyScope  string
	historyLoaded bool
	allHistory    []historyRecord

	clipboardImageFn func() ([]byte, string, error)

	formKind            agentFormKind
	formModal           *kit.FormModal
	pasteEditID         int
	confirmModal        *kit.ConfirmModal
	pendingRewindPt     appport.RewindPointInfo
	pendingRewindPrompt string
	rewindCache         []appport.RewindPointInfo

	infoKind   agentInfoKind
	infoModal  *kit.Modal
	infoScroll int
	mcpServers []appport.MCPServerStatusInfo
	mcpSel     int
	pasteSel   int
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

// SetWorkspaceRoot informs the pane of the workspace root path for workspace-relative
// drag-and-drop @mentions and legacy history matching.
func (m *Model) SetWorkspaceRoot(root string) {
	if m == nil {
		return
	}
	clean := strings.TrimSpace(root)
	if clean != "" {
		clean = filepath.Clean(clean)
	}
	if m.depth.workspaceRoot == clean {
		return
	}
	m.depth.workspaceRoot = clean
	m.depth.historyLoaded = false
}

func (m *Model) isCurrentWorkspaceHistory(recWS string) bool {
	recWS = strings.TrimSpace(recWS)
	if recWS == "" {
		return true
	}
	if m.depth.historyScope != "" && recWS == m.depth.historyScope {
		return true
	}
	if m.depth.workspaceRoot != "" && filepath.Clean(recWS) == filepath.Clean(m.depth.workspaceRoot) {
		return true
	}
	return false
}

func (m *Model) ensureHistoryLoaded() {
	if m.depth.historyLoaded || m.composer == nil {
		return
	}
	m.depth.historyLoaded = true
	m.depth.allHistory = nil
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
	var allRecs []historyRecord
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
				if val != "" {
					rec.Text = val
					allRecs = append(allRecs, rec)
					if m.isCurrentWorkspaceHistory(rec.Workspace) {
						entries = append(entries, val)
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	if len(allRecs) > maxPersistedHistory {
		allRecs = allRecs[len(allRecs)-maxPersistedHistory:]
	}
	m.depth.allHistory = allRecs
	if len(entries) > 0 {
		// Merge persisted entries before any in-memory entries already submitted this session.
		existing := m.composer.HistoryEntries()
		if len(existing) > 0 {
			entries = append(entries, existing...)
		}
		if len(entries) > maxPersistedHistory {
			entries = entries[len(entries)-maxPersistedHistory:]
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
	m.ensureHistoryLoaded()
	wsTag := m.depth.historyScope
	if wsTag == "" && m.depth.workspaceRoot != "" {
		wsTag = filepath.Clean(m.depth.workspaceRoot)
	}
	if n := len(m.depth.allHistory); n > 0 && m.depth.allHistory[n-1].Text == prompt && m.depth.allHistory[n-1].Workspace == wsTag {
		return
	}
	m.depth.allHistory = append(m.depth.allHistory, historyRecord{
		Text:      prompt,
		Workspace: wsTag,
		TS:        m.nowTime().Unix(),
	})
	if len(m.depth.allHistory) > maxPersistedHistory {
		m.depth.allHistory = m.depth.allHistory[len(m.depth.allHistory)-maxPersistedHistory:]
	}
	dir := filepath.Dir(p)
	_ = os.MkdirAll(dir, 0o700)
	var buf strings.Builder
	for _, rec := range m.depth.allHistory {
		if b, err := json.Marshal(rec); err == nil {
			buf.Write(b)
			buf.WriteByte('\n')
		}
	}
	tmp, err := os.CreateTemp(dir, ".history-*.tmp")
	if err != nil {
		_ = os.WriteFile(p, []byte(buf.String()), 0o600)
		return
	}
	tmpPath := tmp.Name()
	_, werr := tmp.WriteString(buf.String())
	_ = tmp.Chmod(0o600)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Rename(tmpPath, p)
}

// --- History Reverse Search (Ctrl+R) ---

func (m *Model) openHistoryPicker(ctx pane.Context) {
	m.ensureHistoryLoaded()
	type histCand struct {
		text   string
		sameWS bool
	}
	seen := make(map[string]int)
	var all []histCand
	add := func(raw string, sameWS bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if idx, ok := seen[raw]; ok {
			if sameWS {
				all[idx].sameWS = true
			}
			// Move to newest position.
			item := all[idx]
			all = append(all[:idx], all[idx+1:]...)
			all = append(all, item)
			for i := idx; i < len(all); i++ {
				seen[all[i].text] = i
			}
			return
		}
		seen[raw] = len(all)
		all = append(all, histCand{text: raw, sameWS: sameWS})
	}
	for _, rec := range m.depth.allHistory {
		add(rec.Text, m.isCurrentWorkspaceHistory(rec.Workspace))
	}
	for _, raw := range m.composer.HistoryEntries() {
		add(raw, true)
	}
	if len(all) == 0 {
		m.setNotice("Prompt history is empty", kit.ToneNeutral, ctx)
		return
	}
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerHistory
	m.pickerBusy = false
	p := kit.NewFuzzyPicker("agent-history:"+m.paneUID, "Prompt History (Ctrl+R)")
	p.Placeholder = "Search previous prompts across workspaces…"
	p.EmptyText = "No matching prompts"
	p.Modal.WidthPct = 82
	p.Modal.HeightPct = 68
	// Place same-workspace entries before cross-workspace entries (both newest-first).
	items := make([]kit.PickerItem, 0, len(all))
	for _, wantSameWS := range []bool{true, false} {
		for i := len(all) - 1; i >= 0; i-- {
			if all[i].sameWS != wantSameWS {
				continue
			}
			raw := all[i].text
			title := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\n", " ↵ ")
			cat := "History"
			tone := kit.ToneNeutral
			if all[i].sameWS {
				cat = "Workspace"
				tone = kit.ToneAccent
			}
			items = append(items, kit.PickerItem{
				ID:           fmt.Sprintf("h:%d", len(items)),
				Title:        title,
				Category:     cat,
				CategoryTone: tone,
				Data:         raw,
			})
		}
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
