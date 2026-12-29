package bot

import (
	"fmt"
	"strings"
	"time"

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

type botListMsg struct {
	res appport.BotListResult
	err error
}

type botHarnessesMsg struct {
	ids []string
	err error
}

type botProfileSavedMsg struct {
	op          string
	targetBotID string
	harness     string
	name        string
	res         appport.BotListResult
	err         error
}

// Model implements pane.Model for Dodo's native Bot chat pane (`kind: "bot"`).
type Model struct {
	paneUID     string
	paneRef     string
	workspaceID int
	botID       string
	port        appport.BotPort
	cfgPort     appport.ConfigPort

	snap          appport.BotSnapshot
	bots          []appport.BotSummary
	hookedHarnesses []string
	hookedLoaded  bool
	loaded        bool
	loading       bool
	sending       bool
	modePending   bool
	errText       string
	streamingText string
	liveToolNote  string
	livePhase     string
	runStartedAt  time.Time
	spinIdx       int
	now           time.Time

	noticeText      string
	noticeTone      kit.BadgeTone
	noticeExpiresAt time.Time

	boundUID string
	boundRef string

	composer *kit.MultilineComposer
	mdCache  *kit.MarkdownCache
	hits     *render.HitMap

	popupOpen     bool
	popupArgMode  bool
	popupItems    []botPopupItem
	popupSelected int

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
	comp.Placeholder = "/ commands · message…"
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

// SetConfigPort attaches an optional ConfigPort so slash commands can list hooked harnesses.
func (m *Model) SetConfigPort(port appport.ConfigPort) {
	if m == nil {
		return
	}
	m.cfgPort = port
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
	m.snap = appport.BotSnapshot{}
	m.loaded = false
	m.loading = false
	m.sending = false
	m.modePending = false
	m.streamingText = ""
	m.liveToolNote = ""
	m.livePhase = ""
	m.runStartedAt = time.Time{}
	m.errText = ""
	m.noticeText = ""
	m.popupOpen = false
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

func (m *Model) isBusy() bool {
	return m != nil && (m.snap.Busy || m.sending)
}

func (m *Model) spinnerGlyph(ascii bool) string {
	if ascii {
		frames := []string{"-", "\\", "|", "/"}
		return frames[m.spinIdx%len(frames)]
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[m.spinIdx%len(frames)]
}

func (m *Model) elapsedSeconds() int {
	if m == nil {
		return 0
	}
	now := m.now
	if now.IsZero() {
		now = time.Now()
	}
	start := m.runStartedAt
	if start.IsZero() {
		for i := len(m.snap.Messages) - 1; i >= 0; i-- {
			msg := m.snap.Messages[i]
			if msg.Role == "assistant" && !msg.Finished && !msg.CreatedAt.IsZero() {
				start = msg.CreatedAt
				break
			}
		}
	}
	if start.IsZero() || !now.After(start) {
		return 0
	}
	return int(now.Sub(start).Seconds())
}

func (m *Model) activeRunPhase() string {
	if p := strings.TrimSpace(m.livePhase); p != "" {
		return p
	}
	if t := strings.TrimSpace(m.liveToolNote); t != "" {
		return "Tool: " + t
	}
	if strings.EqualFold(strings.TrimSpace(m.snap.Driver), "harness") && strings.TrimSpace(m.snap.Harness) != "" {
		return "Running " + strings.TrimSpace(m.snap.Harness) + "…"
	}
	return "Running…"
}

func (m *Model) busyBadgeLabel() string {
	if sec := m.elapsedSeconds(); sec > 0 {
		return fmt.Sprintf("running %ds", sec)
	}
	return "running"
}

func (m *Model) syncRunTimingFromSnapshot() {
	if !m.snap.Busy {
		if !m.sending {
			m.runStartedAt = time.Time{}
			m.livePhase = ""
		}
		return
	}
	if m.runStartedAt.IsZero() {
		for i := len(m.snap.Messages) - 1; i >= 0; i-- {
			msg := m.snap.Messages[i]
			if msg.Role == "assistant" && !msg.Finished && !msg.CreatedAt.IsZero() {
				m.runStartedAt = msg.CreatedAt
				break
			}
		}
		if m.runStartedAt.IsZero() {
			m.runStartedAt = time.Now()
		}
	}
}

func (m *Model) setNotice(tone kit.BadgeTone, text string) {
	m.noticeTone = tone
	m.noticeText = strings.TrimSpace(text)
	if m.noticeText == "" {
		m.noticeExpiresAt = time.Time{}
		return
	}
	now := m.now
	if now.IsZero() {
		now = time.Now()
	}
	m.noticeExpiresAt = now.Add(4 * time.Second)
}

// StatusIndicator implements pane.StatusIndicatorProvider for multi-pane headers.
func (m *Model) StatusIndicator() pane.StatusIndicator {
	if m == nil {
		return pane.StatusIndicator{}
	}
	if m.snap.PendingConfirm != nil {
		return pane.StatusIndicator{Glyph: "⚠", Label: "confirm", Tone: "warning"}
	}
	if m.isBusy() {
		return pane.StatusIndicator{Glyph: m.spinnerGlyph(false), Label: m.busyBadgeLabel(), Tone: "info"}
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
		{Key: "/", Label: "Commands"},
		{Key: "Enter", Label: "Send"},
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
			initCmds = append(initCmds, m.loadSnapshotCmd(m.botID), m.listBotsCmd(), m.loadHookedHarnessesCmd())
		}
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case runtime.FrameTickMsg:
		m.spinIdx++
		m.now = ev.Now
		if m.noticeText != "" && !m.noticeExpiresAt.IsZero() && !ev.Now.Before(m.noticeExpiresAt) {
			m.noticeText = ""
			m.noticeExpiresAt = time.Time{}
		}

	case botListMsg:
		if ev.err == nil {
			m.bots = append([]appport.BotSummary(nil), ev.res.Bots...)
			if m.popupOpen {
				m.syncSlashPopup()
			}
		}

	case botHarnessesMsg:
		if ev.err == nil {
			m.hookedHarnesses = append([]string(nil), ev.ids...)
			m.hookedLoaded = true
			if m.popupOpen {
				m.syncSlashPopup()
			}
		}

	case botProfileSavedMsg:
		if ev.err != nil {
			m.errText = ev.err.Error()
			m.setNotice(kit.ToneError, ev.err.Error())
		} else {
			m.errText = ""
			m.bots = append([]appport.BotSummary(nil), ev.res.Bots...)
			switch ev.op {
			case "new_bot":
				newID := ""
				for i := len(ev.res.Bots) - 1; i >= 0; i-- {
					b := ev.res.Bots[i]
					if strings.EqualFold(b.Harness, ev.harness) && strings.EqualFold(b.Name, ev.name) {
						newID = b.ID
						break
					}
				}
				if newID == "" && len(ev.res.Bots) > 0 {
					newID = ev.res.Bots[len(ev.res.Bots)-1].ID
				}
				if newID != "" {
					m.SetBotID(newID)
					m.setNotice(kit.ToneSuccess, "Switched to "+newID)
					cmd = runtime.Batch(m.loadSnapshotCmd(newID), m.bindPaneCmd(newID, m.paneUID, m.paneRef))
				}
			case "delete_bot":
				m.setNotice(kit.ToneSuccess, "Deleted "+ev.targetBotID)
				if strings.EqualFold(m.BotID(), ev.targetBotID) {
					nextID := nonEmpty(ev.res.DefaultBotID, "default")
					m.SetBotID(nextID)
					cmd = runtime.Batch(m.loadSnapshotCmd(nextID), m.bindPaneCmd(nextID, m.paneUID, m.paneRef))
				}
			default:
				m.setNotice(kit.ToneSuccess, "Saved Bot profile")
				cmd = m.loadSnapshotCmd(m.botID)
			}
		}

	case botSnapshotMsg:
		if m.botID == "" || ev.botID == "" || strings.EqualFold(ev.botID, m.botID) {
			m.loading = false
			m.loaded = true
			if ev.err != nil {
				m.errText = ev.err.Error()
			} else if (ev.snap.BotID == "" || m.matchesBotEvent(ev.snap.BotID)) && (ev.snap.Revision == 0 || ev.snap.Revision >= m.snap.Revision) {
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
				m.syncRunTimingFromSnapshot()
			}
		}

	case botActionMsg:
		if ev.botID == "" || m.botID == "" || strings.EqualFold(ev.botID, m.botID) {
			if ev.op == "mode" {
				m.modePending = false
			}
			turnOp := ev.op == "send" || ev.op == "cancel" || ev.op == "clear" || ev.op == "restart"
			if turnOp {
				m.sending = false
			}
			if ev.err != nil {
				m.errText = ev.err.Error()
				if !m.isBusy() {
					m.livePhase = ""
					m.runStartedAt = time.Time{}
				}
				if ctx.Notify != nil {
					ctx.Notify("error", ev.err.Error())
				}
			} else {
				m.errText = ""
				if ev.res.Snapshot != nil {
					if (ev.res.Snapshot.BotID == "" || m.matchesBotEvent(ev.res.Snapshot.BotID)) && (ev.res.Snapshot.Revision == 0 || ev.res.Snapshot.Revision >= m.snap.Revision) {
						m.snap = *ev.res.Snapshot
						m.loaded = true
						m.streamingText = ""
						if !ev.res.Snapshot.Busy {
							m.liveToolNote = ""
						}
						m.syncRunTimingFromSnapshot()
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
		if m.composer.HandlePaste(ev.Text).Changed {
			m.syncSlashPopup()
		}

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
		if m.runStartedAt.IsZero() {
			m.runStartedAt = time.Now()
		}
		if ev.Detail != "" {
			m.liveToolNote = ev.Detail
			m.livePhase = "Tool: " + ev.Detail
		}
		return m.loadSnapshotCmd(m.botID)

	case "bot.confirm":
		m.livePhase = "Waiting confirmation"
		if ctx.Notify != nil && !ctx.Focused {
			summary := strings.TrimSpace(ev.Text)
			if summary == "" {
				summary = "Bot action requires confirmation"
			}
			ctx.Notify("warning", summary)
		}
		return m.loadSnapshotCmd(m.botID)

	case "bot.updated":
		if strings.HasPrefix(ev.Detail, "phase:") {
			m.snap.Busy = true
			if m.runStartedAt.IsZero() {
				m.runStartedAt = time.Now()
			}
			if txt := strings.TrimSpace(ev.Text); txt != "" {
				m.livePhase = txt
			}
			return nil
		}
		if ev.Detail == "streaming" {
			m.snap.Busy = true
			if m.runStartedAt.IsZero() {
				m.runStartedAt = time.Now()
			}
			return m.loadSnapshotCmd(m.botID)
		}
		if ev.Detail != "started" {
			m.sending = false
		}
		if ev.Detail == "cleared" || ev.Detail == "cancelling" || ev.Detail == "restarted" {
			m.streamingText = ""
			m.liveToolNote = ""
			m.livePhase = ""
		}
		if strings.HasPrefix(ev.Detail, "profile_") {
			return runtime.Batch(m.loadSnapshotCmd(m.botID), m.listBotsCmd())
		}
		return m.loadSnapshotCmd(m.botID)

	case "bot.done", "bot.error":
		m.sending = false
		m.streamingText = ""
		m.liveToolNote = ""
		m.livePhase = ""
		m.runStartedAt = time.Time{}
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
