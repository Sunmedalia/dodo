package bot

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"

	"github.com/gdamore/tcell/v3"
)

var (
	_ pane.Model                   = (*Model)(nil)
	_ pane.StatusIndicatorProvider = (*Model)(nil)
)

const (
	modeBypass   = appport.BotPermBypass
	modeConfirm  = appport.BotPermConfirm
	modeReadOnly = appport.BotPermReadOnly
)

type botSnapshotMsg struct {
	botID string
	snap  appport.BotSnapshot
	err   error
}

type botActionMsg struct {
	op    string
	botID string
	res   appport.BotActionResult
	err   error
}

// Model implements pane.Model for Dodo's native Bot chat pane (`kind: "bot"`).
type Model struct {
	paneUID     string
	paneRef     string
	workspaceID int
	botID       string
	port        appport.BotPort

	snap          appport.BotSnapshot
	loaded        bool
	loading       bool
	sending       bool
	modePending   bool
	errText       string
	streamingText string
	liveToolNote  string

	boundUID string
	boundRef string

	composer *kit.MultilineComposer
	mdCache  *kit.MarkdownCache
	hits     *render.HitMap

	scroll        int // lines scrolled upward from the bottom (0 = follow latest)
	maxScroll     int
	lastWidth     int
	lastHeight    int
	txRect        layout.Rect
	sbRect        layout.Rect
	composerRect  layout.Rect
	lastMouseBtns tcell.ButtonMask
	draggingSB    bool
}

// New constructs a PaneBot view backed by appport.BotPort.
func New(paneUID string, workspaceID int, port appport.BotPort) *Model {
	id := paneUID
	if id == "" {
		id = "bot"
	}
	comp := kit.NewMultilineComposer("bot:" + id)
	comp.Prompt = "› "
	comp.Placeholder = "Ask the bot to manage workspaces, agents, groups, or commands (/help)…"
	comp.Focused = true
	comp.ZIndex = 10

	return &Model{
		paneUID:     paneUID,
		workspaceID: workspaceID,
		port:        port,
		composer:    comp,
		mdCache:     kit.NewMarkdownCache(128),
		hits:        render.NewHitMap(),
	}
}

func (m *Model) Kind() string    { return "bot" }
func (m *Model) PaneUID() string { return m.paneUID }

func (m *Model) Title() string {
	if m == nil {
		return "Bot"
	}
	if n := strings.TrimSpace(m.snap.Name); n != "" {
		return n
	}
	if m.botID != "" && m.botID != "default" {
		return m.botID
	}
	return "Dodo Bot"
}

func (m *Model) Badge() string {
	if m == nil {
		return ""
	}
	mode := modeLabelShort(m.effectivePermissionMode())
	if strings.EqualFold(m.snap.Driver, "harness") && strings.TrimSpace(m.snap.Harness) != "" {
		return m.snap.Harness + " · " + mode
	}
	return mode
}

// SetBotID selects the configured Bot profile bound to this pane.
func (m *Model) SetBotID(botID string) {
	if m == nil {
		return
	}
	next := strings.TrimSpace(botID)
	if next == m.botID {
		return
	}
	m.botID = next
	m.loaded = false
	m.loading = false
	m.sending = false
	m.modePending = false
	m.streamingText = ""
	m.liveToolNote = ""
	m.errText = ""
	m.scroll = 0
	m.boundUID = ""
	m.boundRef = ""
	if m.mdCache != nil {
		m.mdCache.Clear()
	}
}

// BotID returns the currently bound Bot ID.
func (m *Model) BotID() string {
	if m == nil {
		return ""
	}
	if m.botID != "" {
		return m.botID
	}
	return m.snap.BotID
}

// Snapshot returns the latest cached BotSnapshot for inspection or tests.
func (m *Model) Snapshot() appport.BotSnapshot {
	if m == nil {
		return appport.BotSnapshot{}
	}
	return m.snap
}

// BackingPaneUID returns the hidden backing PTY UID for harness bots when present.
func (m *Model) BackingPaneUID() string {
	if m == nil {
		return ""
	}
	return m.snap.BackingPaneUID
}

func (m *Model) effectivePermissionMode() string {
	if strings.TrimSpace(m.snap.PermissionMode) != "" {
		return appport.NormalizeBotPermissionMode(m.snap.PermissionMode)
	}
	return modeBypass
}

func modeLabelShort(mode string) string {
	switch appport.NormalizeBotPermissionMode(mode) {
	case modeConfirm:
		return "CONFIRM"
	case modeReadOnly:
		return "RO"
	default:
		return "BYPASS"
	}
}

func (m *Model) matchesBotEvent(evBotID string) bool {
	if evBotID == "" {
		return true
	}
	cur := m.BotID()
	if cur == "" {
		return strings.EqualFold(evBotID, "default")
	}
	return strings.EqualFold(evBotID, cur)
}

// StatusIndicator implements pane.StatusIndicatorProvider for multi-pane headers.
func (m *Model) StatusIndicator() pane.StatusIndicator {
	if m == nil {
		return pane.StatusIndicator{}
	}
	if m.snap.PendingConfirm != nil {
		return pane.StatusIndicator{Glyph: "⚠", Label: "confirm", Tone: "warning"}
	}
	if m.snap.Busy || m.sending {
		return pane.StatusIndicator{Glyph: "●", Label: "busy", Tone: "info"}
	}
	if strings.TrimSpace(m.errText) != "" || strings.TrimSpace(m.snap.LastError) != "" {
		return pane.StatusIndicator{Glyph: "✕", Label: "error", Tone: "error"}
	}
	return pane.StatusIndicator{Glyph: "●", Tone: "success"}
}

func (m *Model) AcceptsRawKeys() bool { return true }

func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.snap.PendingConfirm != nil && m.composer.Empty() {
		return []pane.Hint{
			{Key: "y", Label: "Allow"},
			{Key: "n", Label: "Deny"},
			{Key: "^C", Label: "Cancel"},
		}
	}
	return []pane.Hint{
		{Key: "Enter", Label: "Send"},
		{Key: "Shift+Enter", Label: "Newline"},
		{Key: "/mode", Label: "Mode"},
		{Key: "/terminal", Label: "PTY"},
		{Key: "^C", Label: "Stop"},
		{Key: "^L", Label: "Clear"},
	}
}

func (m *Model) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	if m == nil {
		return nil
	}
	if ctx.PaneUID != "" {
		m.paneUID = ctx.PaneUID
	}
	if ctx.PaneRef != "" {
		m.paneRef = ctx.PaneRef
	}
	if ctx.WorkspaceID > 0 {
		m.workspaceID = ctx.WorkspaceID
	}

	var initCmds []runtime.Cmd
	if m.port != nil {
		if m.paneUID != "" && (m.boundUID != m.paneUID || m.boundRef != m.paneRef) {
			m.boundUID = m.paneUID
			m.boundRef = m.paneRef
			initCmds = append(initCmds, m.bindPaneCmd(m.botID, m.paneUID, m.paneRef))
		}
		if !m.loaded && !m.loading {
			m.loading = true
			initCmds = append(initCmds, m.loadSnapshotCmd(m.botID))
		}
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case botSnapshotMsg:
		if m.botID == "" || ev.botID == "" || strings.EqualFold(ev.botID, m.botID) {
			m.loading = false
			m.loaded = true
			if ev.err != nil {
				m.errText = ev.err.Error()
			} else if ev.snap.Revision == 0 || ev.snap.Revision >= m.snap.Revision {
				m.errText = ""
				m.snap = ev.snap
				if m.botID == "" && ev.snap.BotID != "" {
					m.botID = ev.snap.BotID
				}
				m.streamingText = ""
				if !ev.snap.Busy {
					m.sending = false
					m.liveToolNote = ""
				}
			}
		}

	case botActionMsg:
		if ev.botID == "" || m.botID == "" || strings.EqualFold(ev.botID, m.botID) {
			if ev.op == "mode" {
				m.modePending = false
			}
			m.sending = false
			if ev.err != nil {
				m.errText = ev.err.Error()
				if ctx.Notify != nil {
					ctx.Notify("error", ev.err.Error())
				}
			} else {
				m.errText = ""
				if ev.res.Snapshot != nil {
					if ev.res.Snapshot.Revision == 0 || ev.res.Snapshot.Revision >= m.snap.Revision {
						m.snap = *ev.res.Snapshot
						m.loaded = true
						m.streamingText = ""
						if !ev.res.Snapshot.Busy {
							m.liveToolNote = ""
						}
					}
				} else if ev.op != "bind" {
					cmd = m.loadSnapshotCmd(m.botID)
				}
			}
		}

	case store.EventEnvelopeMsg:
		cmd = m.handleEventEnvelope(ev.Event, ctx)

	case pane.InsertTextMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			m.composer.Focused = true
			if ins := strings.TrimSpace(ev.Text); ins != "" {
				m.composer.Insert(ins + " ")
			}
		}

	case pane.FocusActionMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			if strings.EqualFold(ev.Action, "focus_composer") {
				m.composer.Focused = true
			}
		}

	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}

	case runtime.PasteMsg:
		m.composer.HandlePaste(ev.Text)

	case runtime.MouseMsg:
		if ev.EventMouse != nil {
			cmd = m.handleMouse(ev.EventMouse, ctx)
		}

	case runtime.ResizeMsg:
		if ev.Width > 0 {
			m.lastWidth = ev.Width
		}
		if ev.Height > 0 {
			m.lastHeight = ev.Height
		}
	}

	if len(initCmds) == 0 {
		return cmd
	}
	if cmd != nil {
		initCmds = append(initCmds, cmd)
	}
	return runtime.Batch(initCmds...)
}

func (m *Model) handleEventEnvelope(ev appport.EventEnvelope, ctx pane.Context) runtime.Cmd {
	if ev.NeedsResync() {
		return m.loadSnapshotCmd(m.botID)
	}
	if !strings.HasPrefix(ev.Type, "bot.") || !m.matchesBotEvent(ev.BotID) {
		return nil
	}
	switch ev.Type {
	case "bot.delta":
		m.snap.Busy = true
		if ev.Text != "" {
			applied := false
			if n := len(m.snap.Messages); n > 0 {
				last := &m.snap.Messages[n-1]
				if last.Role == "assistant" && !last.Finished && (ev.Detail == "" || ev.Detail == last.ID) {
					last.Text += ev.Text
					applied = true
				}
			}
			if !applied {
				m.streamingText += ev.Text
			}
		}
		return nil

	case "bot.tool":
		m.snap.Busy = true
		if ev.Detail != "" {
			m.liveToolNote = ev.Detail
		}
		return m.loadSnapshotCmd(m.botID)

	case "bot.confirm":
		if ctx.Notify != nil && !ctx.Focused {
			summary := strings.TrimSpace(ev.Text)
			if summary == "" {
				summary = "Bot action requires confirmation"
			}
			ctx.Notify("warning", summary)
		}
		return m.loadSnapshotCmd(m.botID)

	case "bot.updated":
		if ev.Detail != "started" {
			m.sending = false
		}
		if ev.Detail == "cleared" || ev.Detail == "cancelling" || ev.Detail == "restarted" {
			m.streamingText = ""
			m.liveToolNote = ""
		}
		return m.loadSnapshotCmd(m.botID)

	case "bot.done", "bot.error":
		m.sending = false
		m.streamingText = ""
		m.liveToolNote = ""
		m.snap.Busy = false
		if ev.Type == "bot.error" && strings.TrimSpace(ev.Text) != "" {
			m.errText = strings.TrimSpace(ev.Text)
		}
		return m.loadSnapshotCmd(m.botID)
	}
	return nil
}

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "bot"
	}
	return prefix + ":btn:" + name
}

func (m *Model) headerSubtitle() string {
	driver := strings.ToLower(strings.TrimSpace(m.snap.Driver))
	if driver == "harness" {
		h := strings.TrimSpace(m.snap.Harness)
		if h == "" {
			h = "harness"
		}
		if strings.TrimSpace(m.snap.BackingPaneRef) != "" {
			return fmt.Sprintf("Harness · %s (%s)", h, m.snap.BackingPaneRef)
		}
		return "Harness · " + h
	}
	if m.snap.Configured && m.snap.Model != "" {
		if m.snap.Kind != "" {
			return fmt.Sprintf("%s/%s", m.snap.Kind, m.snap.Model)
		}
		return m.snap.Model
	}
	if m.loaded && !m.snap.Configured {
		return "Setup required"
	}
	return "Operator"
}
