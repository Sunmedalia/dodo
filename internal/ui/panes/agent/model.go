package agent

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
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

var _ pane.Model = (*Model)(nil)

var spinnerFrames = [...]string{"◐", "◓", "◑", "◒"}

const (
	defaultNoticeDuration = 3500 * time.Millisecond
	spinnerTickInterval   = 120 * time.Millisecond
	wheelScrollStep       = 3
	defaultPermGrace      = 400 * time.Millisecond
)

type pickerMode uint8

const (
	pickerNone pickerMode = iota
	pickerRewind
	pickerResume
	pickerHistory
	pickerSessionSearch
	pickerVerify
	pickerThinking
	pickerModel
)

type statusNotice struct {
	text      string
	tone      kit.BadgeTone
	expiresAt time.Time
}

type toggleCardHit struct {
	itemID  string
	itemIdx int
}

type openFileHit struct {
	path string
	line int
}

type copyCodeHit struct {
	text string
}

type approvalButtonHit struct {
	permissionID string
	decision     string
}

type permDetailActionHit struct {
	action string // "open" | "close" | "copy"
}

type jumpLatestHit struct{}

type searchActionHit struct {
	action string // "prev" | "next" | "close"
}

type atPopupHit struct {
	index int
}

type slashPopupHit struct {
	index int
}

type composerAreaHit struct{}

// Model implements pane.Model for the modern streaming Agent conversation pane.
// All state is owned exclusively by the MVU UI loop; async port I/O runs inside
// runtime.Cmd closures capturing immutable inputs.
type Model struct {
	paneUID     string
	workspaceID int

	agent     appport.AgentSessionPort
	approvals appport.ApprovalPort
	files     appport.FilesPort
	config    appport.ConfigPort

	// Canonical agent transcript and telemetry state.
	hasSnapshot           bool
	snapshotFetched       bool
	snapshotLoading       bool
	resyncPending         bool
	resyncQueued          bool
	revision              uint64
	snapshotRevision      uint64
	lastMouseBtns         tcell.ButtonMask
	sessionID             string
	agentID               string
	isNative              bool
	providerID            string
	model                 string
	mode                  string
	reasoningEffort       string
	state                 string
	turnActive            bool
	lastError             string
	inputTokens           int
	outputTokens          int
	lastPromptTokens      int
	contextWindow         int
	fallbackWindow        int
	promptEstimated       bool
	lastCacheRead         int
	hasPricing            bool
	costUSD               float64
	outputTokensPerSecond float64
	speedEstimated        bool

	items         []appport.TranscriptItem
	itemIndexByID map[string]int
	permissions   []appport.PermissionItem

	// Interactive client-local view state.
	composer           *kit.MultilineComposer
	composerFocused    bool
	mdCache            *kit.MarkdownCache
	expandedItems      map[string]bool
	toolDiffs          map[string]*kit.DiffView
	cards              []cardLayout
	cardOffsets        []int
	totalRows          int
	selectedItem       int
	selectedTarget     string
	visibleAssistantID string
	visibleCodeTarget  string

	scrollOffset int
	followBottom bool

	// Animation and transient feedback.
	spinIdx          int
	lastTickAt       time.Time
	notice           *statusNotice
	queuedCount      int
	queuedTexts      []string
	showToolArgs     bool
	showTimestamps   bool
	showTokenSpeed   bool
	ecoLoaded        bool
	resolvingPermID  string
	permSeenAt       map[string]time.Time
	permGrace        time.Duration
	now              func() time.Time
	permDetailOpen   bool
	permDetailID     string
	permDetailScroll int
	permCache        permFormatCache
	welcomeChoice    string
	welcomeTools     []welcomeTool
	welcomeChecked   bool
	welcomeLoading   bool

	// Overlays: search bar, @file popup, /slash popup, inline rewind/resume pickers, footer dropdowns.
	search              searchState
	atPopup             atPopupState
	slashPopup          slashPopupState
	activePicker        pickerMode
	picker              *kit.FuzzyPicker
	pickerBusy          bool
	dropdownKind        headerDropdownKind
	dropdown            *kit.ContextMenu
	dropdownWaitRelease bool
	cachedModels        []appport.ModelSummary
	modelMRU            []string
	modelMRULoaded      bool
	modelPickerProvTabs []string
	mruFiles            map[string]int
	mruSeq              int
	pendingSendDraft    *kit.ComposerDraft
	pendingSendImages   []appport.PromptAttachment
	depth               depthState
	cfgOverlay          agentCfgState

	// Cached geometry & hit-testing from latest View pass.
	lastBounds       layout.Rect
	lastViewportRect layout.Rect
	lastComposerRect layout.Rect
	lastModelRect    layout.Rect
	lastModeRect     layout.Rect
	lastEffortRect   layout.Rect
	lastUsageRect    layout.Rect
	lastCardWidth    int
	lastASCII        bool
	lastTheme        theme.Theme
	lastThemeFP      uint64
	lastHits         *render.HitMap
}

// New constructs a streaming Agent pane bound strictly to narrow application ports.
func New(
	paneUID string,
	workspaceID int,
	agent appport.AgentSessionPort,
	approvals appport.ApprovalPort,
	files appport.FilesPort,
) *Model {
	comp := kit.NewMultilineComposer("agent-composer:" + paneUID)
	comp.Prompt = "❯ "
	comp.Placeholder = defaultComposerPlaceholder
	comp.Focused = true
	comp.ZIndex = 10

	return &Model{
		paneUID:         paneUID,
		workspaceID:     workspaceID,
		agent:           agent,
		approvals:       approvals,
		files:           files,
		composer:        comp,
		composerFocused: true,
		showToolArgs:    true,
		showTimestamps:  true,
		showTokenSpeed:  true,
		mdCache:         kit.NewMarkdownCache(512),
		itemIndexByID:   make(map[string]int),
		expandedItems:   make(map[string]bool),
		toolDiffs:       make(map[string]*kit.DiffView),
		permSeenAt:      make(map[string]time.Time),
		permGrace:       defaultPermGrace,
		now:             time.Now,
		selectedItem:    -1,
		followBottom:    true,
		lastHits:        render.NewHitMap(),
	}
}

func (m *Model) nowTime() time.Time {
	if m != nil && m.now != nil {
		return m.now()
	}
	return time.Now()
}

// InitCmd returns the initial fallback snapshot fetch command if no snapshot has loaded yet.
func (m *Model) InitCmd() runtime.Cmd {
	if m == nil {
		return nil
	}
	var cmds []runtime.Cmd
	if m.agent != nil && !m.hasSnapshot && !m.snapshotLoading {
		m.snapshotLoading = true
		m.snapshotFetched = true
		cmds = append(cmds, m.fetchSnapshotCmd())
	}
	if wcmd := m.maybeFetchWelcomeTools(); wcmd != nil {
		cmds = append(cmds, wcmd)
	}
	return runtime.Batch(cmds...)
}

// Kind implements pane.Model.
func (m *Model) Kind() string { return "agent" }

// PaneUID implements pane.Model.
func (m *Model) PaneUID() string {
	if m == nil {
		return ""
	}
	return m.paneUID
}

// Title implements pane.Model.
func (m *Model) Title() string {
	if m == nil {
		return "Agent"
	}
	if name := strings.TrimSpace(m.agentID); name != "" {
		return name
	}
	if mod := strings.TrimSpace(m.model); mod != "" {
		return mod
	}
	return "Agent"
}

// Badge implements pane.Model.
func (m *Model) Badge() string {
	if m == nil {
		return ""
	}
	if len(m.permissions) > 0 {
		return fmt.Sprintf("⚠ %d", len(m.permissions))
	}
	if m.turnActive {
		return m.spinnerGlyph() + " thinking"
	}
	if m.lastError != "" {
		return "✗ error"
	}
	return ""
}

// StatusIndicator implements pane.StatusIndicatorProvider so the workbench
// multi-pane header bar shows a clean colored status light (green dot only
// when idle, without noisy "idle" text).
func (m *Model) StatusIndicator() pane.StatusIndicator {
	if m == nil {
		return pane.StatusIndicator{Glyph: "●", Tone: "success"}
	}
	if len(m.permissions) > 0 {
		lbl := "approval"
		if len(m.permissions) > 1 {
			lbl = fmt.Sprintf("approval (%d)", len(m.permissions))
		}
		return pane.StatusIndicator{Glyph: "⚠", Label: lbl, Tone: "warning"}
	}
	if m.turnActive {
		lbl := strings.TrimSpace(m.state)
		if lbl == "" || strings.EqualFold(lbl, "idle") || strings.EqualFold(lbl, "running") || strings.EqualFold(lbl, "active") {
			lbl = "thinking"
		}
		if el := m.turnElapsedLabel(); el != "" {
			lbl += " " + el
		}
		if m.queuedCount > 0 {
			lbl = fmt.Sprintf("%s · ◷ %d", lbl, m.queuedCount)
		}
		return pane.StatusIndicator{Glyph: m.spinnerGlyph(), Label: lbl, Tone: "info"}
	}
	if m.depth.goal != nil && m.depth.goal.Active {
		return pane.StatusIndicator{Glyph: "◎", Label: fmt.Sprintf("goal %d/%d", m.depth.goal.Iteration, m.depth.goal.MaxIterations), Tone: "accent"}
	}
	if m.depth.loop != nil && m.depth.loop.Active {
		return pane.StatusIndicator{Glyph: "↻", Label: fmt.Sprintf("loop #%d", m.depth.loop.Iteration), Tone: "info"}
	}
	if m.lastError != "" {
		return pane.StatusIndicator{Glyph: "✗", Label: "error", Tone: "error"}
	}
	if v := strings.ToLower(strings.TrimSpace(m.depth.verification)); v == "failed" || v == "unverified" {
		return pane.StatusIndicator{Glyph: "!", Label: v, Tone: "warning"}
	}
	if m.queuedCount > 0 {
		qLbl := "Queued"
		if m.queuedCount > 1 {
			qLbl = fmt.Sprintf("Queued %d", m.queuedCount)
		}
		return pane.StatusIndicator{Glyph: "●", Label: qLbl, Tone: "success"}
	}
	return pane.StatusIndicator{Glyph: "●", Tone: "success"}
}

// AcceptsRawKeys implements pane.Model.
// Returns true while the composer, inline search bar, or an inline picker is active
// so typing, Ctrl+C, Esc, and shortcuts flow directly into the pane while Ctrl+B
// remains intercepted at the workbench shell level.
func (m *Model) AcceptsRawKeys() bool {
	if m == nil {
		return false
	}
	if m.activePicker != pickerNone || m.dropdownKind != dropdownNone || m.search.active || m.atPopup.open || m.slashPopup.open || m.hasDepthModal() || m.hasAgentCfgOverlay() || (m.permDetailOpen && len(m.permissions) > 0) {
		return true
	}
	return m.composerFocused
}

// FooterHints implements pane.Model.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.activePicker != pickerNone {
		return []pane.Hint{
			{Key: "↑/↓", Label: "Navigate"},
			{Key: "Enter", Label: "Select"},
			{Key: "Esc", Label: "Cancel"},
		}
	}
	if m.search.active {
		return []pane.Hint{
			{Key: "n/N", Label: "Next/Prev"},
			{Key: "Enter", Label: "Find"},
			{Key: "Esc", Label: "Close Search"},
		}
	}
	if len(m.permissions) > 0 {
		return []pane.Hint{
			{Key: "1/a", Label: "Allow"},
			{Key: "2/A", Label: "Always"},
			{Key: "3/r", Label: "Reject"},
			{Key: "4/c", Label: "Cancel"},
		}
	}
	if m.composerFocused {
		sendLabel := "Send"
		cancelLabel := "Clear"
		if m.turnActive {
			sendLabel = "Queue"
			cancelLabel = "Stop"
		}
		return []pane.Hint{
			{Key: "Enter", Label: sendLabel},
			{Key: "⇧↵", Label: "Newline"},
			{Key: "Ctrl+C", Label: cancelLabel},
			{Key: "PgUp/Dn", Label: "Scroll"},
			{Key: "Esc", Label: "Browse"},
		}
	}
	return []pane.Hint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "[/]", Label: "Cards"},
		{Key: "y/Y", Label: "Yank"},
		{Key: "/", Label: "Search"},
		{Key: "i", Label: "Composer"},
	}
}

// ClaimsCtrlP reports whether the Agent pane currently owns Ctrl+P for inline
// search or an active popup/picker modal (so shell Quick Open yields to it).
func (m *Model) ClaimsCtrlP() bool {
	if m == nil {
		return false
	}
	return m.search.active || m.activePicker != pickerNone || m.atPopup.open || m.slashPopup.open || m.cfgOverlay.open
}

// SelectionViewport returns the transcript viewport bounds above the composer
// and footer so shell mouse drag-selection clips cleanly to transcript rows.
func (m *Model) SelectionViewport() layout.Rect {
	if m == nil {
		return layout.Rect{}
	}
	return m.lastViewportRect
}

// Update implements pane.Model.
func (m *Model) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	if m == nil || msg == nil {
		return nil
	}

	var initCmd runtime.Cmd
	if _, isStream := msg.(store.AgentStreamMsg); !isStream {
		if _, isSnap := msg.(agentSnapshotMsg); !isSnap {
			initCmd = m.maybeInitialFetch()
		}
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case store.AgentStreamMsg:
		cmd = m.handleStreamMsg(ev, ctx)
	case agentSnapshotMsg:
		cmd = m.handleSnapshotMsg(ev, ctx)
	case agentActionMsg:
		cmd = m.handleActionMsg(ev, ctx)
	case takeDraftMsg:
		if ev.err == nil && ev.draft != "" {
			m.depth.draft = ""
		}
	case approvalResolvedMsg:
		cmd = m.handleApprovalResolvedMsg(ev, ctx)
	case rewindPointsMsg:
		m.handleRewindPointsMsg(ev, ctx)
	case agentSessionsMsg:
		m.handleAgentSessionsMsg(ev, ctx)
	case fileTreeMsg:
		m.handleFileTreeMsg(ev)
	case configLoadedMsg:
		m.handleConfigLoaded(ev, ctx)
	case welcomeToolsLoadedMsg:
		m.handleWelcomeToolsMsg(ev)
	case effortUpdatedMsg:
		m.handleEffortUpdated(ev, ctx)
	case store.EventEnvelopeMsg:
		if ev.Event.NeedsResync() || strings.HasPrefix(ev.Event.Type, "config.") {
			m.cachedModels = nil
			m.welcomeChecked = false
			var cmds []runtime.Cmd
			if m.cfgOverlay.open {
				if c := m.reloadAgentCfgCmd("load"); c != nil {
					cmds = append(cmds, c)
				}
			}
			if c := m.maybeFetchWelcomeTools(); c != nil {
				cmds = append(cmds, c)
			}
			cmd = runtime.Batch(cmds...)
		}
	case pane.FocusActionMsg:
		cmd = m.handleFocusAction(ev, ctx)
	case pane.InsertTextMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			m.search.active = false
			m.search.editing = false
			m.activePicker = pickerNone
			m.composerFocused = true
			m.composer.Focused = true
			ins := strings.TrimSpace(ev.Text)
			if ins != "" {
				cur := m.composer.FullText()
				if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
					ins = " " + ins
				}
				m.composer.Insert(ins + " ")
				cmd = m.syncComposerTriggers()
			}
		}
	case runtime.FrameTickMsg:
		m.handleFrameTick(ev.Now)
	case runtime.FocusMsg:
		if !ev.Focused {
			m.lastMouseBtns = 0
		}
	case runtime.ResizeMsg:
		if ev.Width > 0 && ev.Height > 0 {
			m.lastBounds = layout.Rect{X: 0, Y: 0, W: ev.Width, H: ev.Height}
		}
	case runtime.PasteMsg:
		cmd = m.handlePaste(ev.Text, ctx)
	case runtime.PasteOverflowMsg:
		if ev.Bytes > 0 {
			m.setNotice(fmt.Sprintf("Paste too large (%d KiB); truncated/dropped", ev.Bytes/1024), kit.ToneWarning, ctx)
		} else {
			m.setNotice("Paste exceeded size limit", kit.ToneWarning, ctx)
		}
	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}
	case runtime.MouseMsg:
		if ev.EventMouse != nil {
			cmd = m.handleMouse(ev.EventMouse, ctx)
		}
	default:
		if ccmd, handled := m.handleAgentCfgMsg(msg, ctx); handled {
			cmd = ccmd
		} else if dcmd, handled := m.handleDepthMsg(msg, ctx); handled {
			cmd = dcmd
		}
	}

	return runtime.Batch(initCmd, cmd)
}

func (m *Model) maybeInitialFetch() runtime.Cmd {
	if m == nil {
		return nil
	}
	var cmds []runtime.Cmd
	if m.agent != nil && !m.hasSnapshot && !m.snapshotFetched && !m.snapshotLoading {
		m.snapshotLoading = true
		m.snapshotFetched = true
		cmds = append(cmds, m.fetchSnapshotCmd())
	}
	if wcmd := m.maybeFetchWelcomeTools(); wcmd != nil {
		cmds = append(cmds, wcmd)
	}
	return runtime.Batch(cmds...)
}

func (m *Model) handleFrameTick(now time.Time) {
	if m.notice != nil && !m.notice.expiresAt.IsZero() && !now.Before(m.notice.expiresAt) {
		m.notice = nil
	}
	if !m.turnActive && !m.hasRunningTool() {
		return
	}
	if m.lastTickAt.IsZero() || now.Sub(m.lastTickAt) >= spinnerTickInterval {
		m.lastTickAt = now
		m.spinIdx = (m.spinIdx + 1) % len(spinnerFrames)
		// Invalidate currently running tool cards and unfinished streaming cards
		// so spinner glyphs animate smoothly while historical cards stay cached.
		for i, it := range m.items {
			if (it.Kind == "tool" && isToolRunning(it)) ||
				(m.turnActive && !it.Finished && (it.Kind == "assistant" || it.Kind == "thinking")) {
				m.invalidateCard(i)
			}
		}
	}
}

func (m *Model) hasRunningTool() bool {
	for _, it := range m.items {
		if it.Kind == "tool" && isToolRunning(it) {
			return true
		}
	}
	return false
}

func (m *Model) spinnerGlyph() string {
	return spinnerFrames[m.spinIdx%len(spinnerFrames)]
}

func (m *Model) handleFocusAction(msg pane.FocusActionMsg, ctx pane.Context) runtime.Cmd {
	if msg.PaneUID != "" && m.paneUID != "" && msg.PaneUID != m.paneUID {
		return nil
	}
	act := strings.TrimSpace(msg.Action)
	switch act {
	case "search":
		m.openSearch()
		return nil
	case "focus_composer":
		m.search.active = false
		m.search.editing = false
		m.activePicker = pickerNone
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	case "literal_ctrl_b":
		m.composerFocused = true
		m.composer.Focused = true
		m.composer.MoveLeft()
		return m.syncComposerTriggers()
	case "toggle_thinking", "agent.toggle_thinking":
		return m.toggleLatestThinkingCmd(ctx)
	case "open_agent_config", "agent_config":
		return m.OpenConfigTab("")
	}
	for _, prefix := range []string{"open_agent_config:", "agent_config:", "section:"} {
		if rest, ok := strings.CutPrefix(strings.ToLower(act), prefix); ok {
			return m.OpenConfigTab(rest)
		}
	}
	return nil
}

// OpenConfigTab opens the Agent Configuration overlay on the named tab
// ("providers", "models", "apikeys", "mcp", "skills", "safety").
func (m *Model) OpenConfigTab(tab string) runtime.Cmd {
	if m == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(tab)) {
	case "", "providers", "provider":
		return m.openAgentConfigOverlay(agentCfgProviders)
	case "models", "model":
		return m.openAgentConfigOverlay(agentCfgModels)
	case "apikey", "apikeys", "keys":
		return m.openAgentConfigOverlay(agentCfgAPIKeys)
	case "mcp":
		return m.openAgentConfigOverlay(agentCfgMCP)
	case "skills", "skill":
		return m.openAgentConfigOverlay(agentCfgSkills)
	case "safety", "agent-settings", "settings":
		return m.openAgentConfigOverlay(agentCfgSafety)
	default:
		return m.openAgentConfigOverlay(agentCfgProviders)
	}
}

func (m *Model) setNotice(text string, tone kit.BadgeTone, ctx pane.Context) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.notice = &statusNotice{
		text:      text,
		tone:      tone,
		expiresAt: time.Now().Add(defaultNoticeDuration),
	}
	if ctx.Notify != nil {
		kind := "info"
		switch tone {
		case kit.ToneSuccess:
			kind = "success"
		case kit.ToneWarning:
			kind = "warning"
		case kit.ToneError:
			kind = "error"
		}
		ctx.Notify(kind, text)
	}
}

func (m *Model) clampSelection() {
	if len(m.items) == 0 {
		m.selectedItem = -1
		return
	}
	if m.selectedItem >= len(m.items) {
		m.selectedItem = len(m.items) - 1
	}
}

func (m *Model) hasOverlayFocus() bool {
	return m.activePicker != pickerNone || m.dropdownKind != dropdownNone || m.search.active || m.hasDepthModal() || m.hasAgentCfgOverlay() || (m.permDetailOpen && len(m.permissions) > 0)
}

// MarkdownCacheStats exposes cache hit/miss/incremental telemetry for diagnostics and tests.
func (m *Model) MarkdownCacheStats() kit.MarkdownCacheStats {
	if m == nil || m.mdCache == nil {
		return kit.MarkdownCacheStats{}
	}
	return m.mdCache.Stats()
}

func resolveTheme(th theme.Theme) theme.Theme {
	if th.Name == "" && !th.IsDark {
		return theme.DarkTheme()
	}
	return th
}

func itemKey(idx int, item appport.TranscriptItem) string {
	if item.ID != "" {
		return item.ID
	}
	return fmt.Sprintf("#%d:%s", idx, item.Kind)
}

func isToolRunning(item appport.TranscriptItem) bool {
	st := strings.ToLower(strings.TrimSpace(item.ToolStatus))
	if st == "running" || st == "pending" || st == "in_progress" {
		return true
	}
	return st == "" && !item.Finished
}

func (m *Model) toggleItemExpanded(key string) bool {
	if key == "" {
		return false
	}
	rawKey := strings.TrimPrefix(key, "group:")
	isGroup := strings.HasPrefix(key, "group:")

	targetIdx := -1
	for i, it := range m.items {
		if itemKey(i, it) == rawKey {
			targetIdx = i
			break
		}
	}

	// Capture screen Y anchor before toggling so expanding/collapsing keeps
	// the toggled header pinned in place instead of snapping to bottom.
	anchorValid := false
	anchorScreenY := 0
	if targetIdx >= 0 && m.lastCardWidth > 0 && targetIdx+1 < len(m.cardOffsets) {
		viewH := m.viewportHeight()
		curScroll := m.scrollOffset
		if m.followBottom {
			curScroll = m.maxScroll(viewH)
		}
		sy := m.cardOffsets[targetIdx] - curScroll
		if sy >= 0 && sy < viewH {
			anchorValid = true
			anchorScreenY = sy
		}
	}

	cur, hasManual := m.expandedItems[key]
	if !hasManual && !isGroup && targetIdx >= 0 {
		it := m.items[targetIdx]
		switch it.Kind {
		case "thinking":
			cur = m.isThinkingExpanded(targetIdx, it)
		case "tool":
			cur = !it.Collapsed
		}
	}
	if targetIdx >= 0 {
		m.invalidateItemAndExploratoryNeighbors(targetIdx)
	}
	m.expandedItems[key] = !cur
	if targetIdx >= 0 {
		m.invalidateItemAndExploratoryNeighbors(targetIdx)
	}
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
	if anchorValid && targetIdx >= 0 {
		m.ensureLayoutReady()
		if targetIdx+1 < len(m.cardOffsets) {
			viewH := m.viewportHeight()
			maxOff := m.maxScroll(viewH)
			nextScroll := m.cardOffsets[targetIdx] - anchorScreenY
			if nextScroll < 0 {
				nextScroll = 0
			}
			if nextScroll > maxOff {
				nextScroll = maxOff
			}
			m.scrollOffset = nextScroll
			m.followBottom = m.scrollOffset >= maxOff
		}
	}
	return m.expandedItems[key]
}
