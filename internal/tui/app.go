package tui

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

const (
	sidebarDefaultWidth  = 24
	sidebarMinWidth      = 14
	sidebarMaxWidth      = 44
	sidebarHideThreshold = 4
)

func sidebarMaxForScreen(screenW int) int {
	byCanvas := screenW - 25 // 1 col divider + at least 24 cols for canvas
	byRatio := (screenW * 2) / 5
	lim := min(sidebarMaxWidth, byCanvas, byRatio)
	if lim < sidebarMinWidth {
		return max(8, min(sidebarMinWidth, screenW/3))
	}
	return lim
}

// FocusTarget is a strongly-typed focus enum replacing the old 20+ string focus model.
type FocusTarget uint8

const (
	FocusAgentInput FocusTarget = iota
	FocusAgentLog
	FocusTerminal
	FocusDiff
	FocusFiles
	FocusConfig
	FocusInbox
	FocusSidebar
)

func (f FocusTarget) Label() string {
	switch f {
	case FocusAgentInput:
		return "Agent"
	case FocusAgentLog:
		return "Agent (Scroll)"
	case FocusTerminal:
		return "Terminal"
	case FocusDiff:
		return "Diff Review"
	case FocusFiles:
		return "Files (RO)"
	case FocusConfig:
		return "Settings"
	case FocusInbox:
		return "Inbox"
	case FocusSidebar:
		return "Workspaces"
	default:
		return "Agent"
	}
}

type clickTarget struct {
	rect core.Rect
	fn   func()
}

// AppOptions configures a new TUI workbench instance.
type AppOptions struct {
	Manager                   *core.WorkspaceManager
	Config                    config.Config
	Screen                    tcell.Screen
	Daemon                    *daemon.Server
	Headless                  bool
	Version                   string
	SessionAutoSave           bool
	PauseAutoSaveUntilRestore bool
	StartupToast              string
	RestoreSidebarOpen        *bool
	RestoreSidebarWidth       int
	OnQuit                    func()
}

// App is the clean presentation & input-routing shell for dodo.
type App struct {
	mgr                  *core.WorkspaceManager
	cfg                  config.Config
	screen               renderSurface
	rawScreen            tcell.Screen // non-nil only in standalone mode
	daemon               *daemon.Server
	headless             bool
	version              string
	sessionAutoSave      bool
	pauseSessionAutoSave bool
	sessionSaver         *core.SessionAutoSaver
	uiStateMu            sync.RWMutex
	savedSideOpen        bool
	savedSideWidth       int

	palette Palette
	styles  Styles
	ascii   bool
	clip    clipboard.Clipboard

	// Layout & focus state
	focus         FocusTarget
	sidebarOpen   bool
	sidebarManual bool
	sidebarWidth  int // 0 = auto default; >0 = user-resized width within [min, max]
	sidebarIdx    int
	prefix        string // "ctrl+space" when tmux-style fallback prefix is armed

	// Per-pane / per-workspace lightweight view state
	agentViews      map[int]*agentPaneView
	diffViews       map[int]*diffPaneView
	filesViews      map[int]*filesPaneView
	configViews     map[int]*configPaneView
	inboxViews      map[int]*inboxPaneView
	termViews       map[int]*termPaneView
	prStates        map[string]*prState // gh pull request cache keyed by workspace root
	prSeq           uint64              // monotonic gh request id; rejects stale results
	harnessDetectFn func(config.HarnessDetectOptions) []config.ExternalHarnessStatus

	// Modal overlay (Tier 1 input) with hierarchical back stack
	modal         *Modal
	modalStack    []*Modal
	inModalAction bool

	// Per-frame geometry & mouse hitboxes
	topBarRect     core.Rect
	sidebarRect    core.Rect
	sidebarDivider core.Rect
	canvasRect     core.Rect
	bottomBarRect  core.Rect
	dividers       []core.Divider
	dragSidebar    bool
	dragDivider    *core.LayoutNode
	dragAxis       core.SplitAxis
	dragBounds     core.Rect
	dragClientID   uint64
	lastMouseBtns  tcell.ButtonMask
	clicks         []clickTarget
	popupClicks    []clickTarget
	inPopupRender  bool

	// Transient toast notification & animation
	toast             string
	toastUntil        time.Time
	animFrame         int
	lastInboxNoticeID uint64

	// Event loop channels
	notifyCh       chan struct{}
	termNotifyCh   chan struct{}
	moreTermOutput bool
	postCh         chan func()
	quitCh         chan struct{}
	quitOnce       sync.Once
	quitFlag       atomic.Bool
	detachReq      bool

	// Active daemon attachment state
	mirror         *mirrorScreen
	nextClientID   uint64
	activeClientID uint64
	attachedCount  int
	screenMu       sync.Mutex

	// Read-only view selector (used in independent multi-client mode and per-frame Draw snapshot).
	viewOverride bool
	viewWSID     int
	viewTabID    int
	curView      core.ViewSnapshot
}

// New creates a TUI App bound to opts.Manager.
func New(opts AppOptions) *App {
	cfg := opts.Config
	if cfg.Shell == "" {
		cfg = config.Default()
	}
	pal, st := buildTheme(cfg.Theme)
	caps := terminal.DetectCurrentIconCapabilities()
	ascii := config.ResolveActivityIcons(cfg.ActivityIcons, caps) == "ascii"

	sidebarOpen := true
	if opts.RestoreSidebarOpen != nil {
		sidebarOpen = *opts.RestoreSidebarOpen
	}
	a := &App{
		mgr:                  opts.Manager,
		cfg:                  cfg,
		screen:               opts.Screen,
		rawScreen:            opts.Screen,
		daemon:               opts.Daemon,
		headless:             opts.Headless,
		version:              opts.Version,
		sessionAutoSave:      opts.SessionAutoSave,
		pauseSessionAutoSave: opts.PauseAutoSaveUntilRestore,
		palette:              pal,
		styles:               st,
		ascii:                ascii,
		clip:                 clipboard.Clipboard{},
		focus:                FocusAgentInput,
		sidebarOpen:          sidebarOpen,
		sidebarWidth:         opts.RestoreSidebarWidth,
		savedSideOpen:        sidebarOpen,
		savedSideWidth:       opts.RestoreSidebarWidth,
		agentViews:           map[int]*agentPaneView{},
		diffViews:            map[int]*diffPaneView{},
		filesViews:           map[int]*filesPaneView{},
		configViews:          map[int]*configPaneView{},
		inboxViews:           map[int]*inboxPaneView{},
		termViews:            map[int]*termPaneView{},
		notifyCh:             make(chan struct{}, 1),
		termNotifyCh:         make(chan struct{}, 1),
		postCh:               make(chan func(), 64),
		quitCh:               make(chan struct{}),
	}
	if opts.StartupToast != "" {
		a.toast = opts.StartupToast
		a.toastUntil = time.Now().Add(6 * time.Second)
	}
	if len(cfg.LoadWarnings) > 0 {
		a.toast = "Config warning: " + cfg.LoadWarnings[0]
		a.toastUntil = time.Now().Add(6 * time.Second)
	}
	if opts.Manager != nil {
		opts.Manager.SetUIStateProvider(a.uiStateSnapshot)
		if latestID, _ := opts.Manager.LatestInboxNotice(); latestID > 0 {
			a.lastInboxNoticeID = latestID
		}
	}
	return a
}

// Notify signals the event loop to repaint on the next tick/iteration.
func (a *App) Notify() {
	select {
	case a.notifyCh <- struct{}{}:
	default:
	}
}

// NotifyTerm signals that a visible terminal has buffered PTY output ready for
// bounded draining on the next rendered frame. Unlike Notify, it does not write
// daemon state metadata to disk.
func (a *App) NotifyTerm() {
	select {
	case a.termNotifyCh <- struct{}{}:
	default:
	}
}

// Post schedules fn to run safely on the single UI event loop.
func (a *App) Post(fn func()) {
	if fn == nil {
		return
	}
	select {
	case a.postCh <- fn:
	case <-a.quitCh:
	}
}

// Toast displays a brief transient message in the bottom bar.
func (a *App) Toast(msg string) {
	a.toast = msg
	a.toastUntil = time.Now().Add(3 * time.Second)
}

func (a *App) syncSavedUIState() {
	a.uiStateMu.Lock()
	a.savedSideOpen = a.sidebarOpen
	a.savedSideWidth = a.sidebarWidth
	a.uiStateMu.Unlock()
}

func (a *App) uiStateSnapshot() *core.WorkbenchUIState {
	a.uiStateMu.RLock()
	open := a.savedSideOpen
	width := a.savedSideWidth
	a.uiStateMu.RUnlock()
	return &core.WorkbenchUIState{
		SidebarOpen:  &open,
		SidebarWidth: width,
	}
}

func (a *App) saveSessionSnapshotNow() {
	if a.mgr == nil {
		return
	}
	a.pauseSessionAutoSave = false
	if a.sessionSaver != nil {
		a.sessionSaver.SetPaused(false)
	}
	a.syncSavedUIState()
	path, snap, err := a.mgr.SaveWorkbenchSnapshot("", a.uiStateSnapshot())
	if err != nil {
		a.Toast("Save session failed: " + err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Saved session (%d workspace(s)) -> %s", len(snap.Workspaces), filepath.Base(path)))
}

func (a *App) restoreSessionSnapshotNow() {
	if a.mgr == nil {
		return
	}
	path := a.mgr.SessionSnapshotPath()
	snap, err := core.LoadWorkbenchSnapshot(path)
	if err != nil {
		a.Toast("No saved session: " + err.Error())
		return
	}
	res, err := a.mgr.RestoreWorkbenchSnapshot(context.Background(), snap)
	if err != nil {
		a.Toast("Restore session failed: " + err.Error())
		return
	}
	a.pauseSessionAutoSave = false
	if a.sessionSaver != nil {
		a.sessionSaver.SetPaused(false)
	}
	if res.SidebarOpen != nil {
		a.sidebarOpen = *res.SidebarOpen
	}
	if res.SidebarWidth > 0 {
		a.sidebarWidth = res.SidebarWidth
	}
	a.syncSavedUIState()
	a.SyncFocusWithActivePane()
	a.Toast(fmt.Sprintf("Restored %d workspace(s), %d tab(s), %d pane(s)", res.Workspaces, res.Tabs, res.Panes))
}

// RequestQuit stops the main event loop.
func (a *App) RequestQuit() {
	a.quitFlag.Store(true)
	a.quitOnce.Do(func() { close(a.quitCh) })
}

func (a *App) notifyConfigChanged(path string) {
	if path == "" {
		return
	}
	go func(p string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		daemon.NotifyConfigChanged(ctx, p, "")
	}(path)
}

// SetTheme applies a theme preset live and optionally persists it to config.json.
func (a *App) SetTheme(name string, persist bool) {
	preset, ok := config.FindTheme(name)
	if !ok {
		return
	}
	a.cfg.Theme = preset.Theme
	a.palette, a.styles = buildTheme(a.cfg.Theme)
	a.mgr.UpdateConfig(a.cfg)
	if persist && a.cfg.FilePath != "" {
		if err := config.SaveTheme(a.cfg.FilePath, name); err != nil {
			a.Toast("Theme save failed: " + err.Error())
			return
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.Toast("Theme: " + preset.Label)
}

// reloadConfig reloads config.json + secrets sidecar from disk and applies them live.
func (a *App) reloadConfig(announce bool) {
	if a.cfg.FilePath == "" {
		if announce {
			a.Toast("No config file path configured")
		}
		return
	}
	fresh, err := config.Load(a.cfg.FilePath)
	if err != nil {
		a.Toast("Reload config failed: " + err.Error())
		return
	}
	a.cfg = fresh
	a.palette, a.styles = buildTheme(fresh.Theme)
	a.syncEffectiveASCII()
	a.setMouseCapture(fresh.MouseCapture)
	if a.mirror != nil {
		a.mirror.setPolicy(fresh.WindowSizePolicy)
	}
	a.mgr.UpdateConfig(fresh)
	if len(fresh.LoadWarnings) > 0 {
		a.Toast("Config reloaded (warning: " + fresh.LoadWarnings[0] + ")")
	} else if announce {
		a.Toast("Config reloaded")
	}
}

// persistNativeConfig validates a mutated NativeAgentConfig copy, saves it
// atomically to config.json, and only publishes to memory / workspaces / daemons
// if both validation and disk persistence succeed.
func (a *App) persistNativeConfig(mutate func(na *config.NativeAgentConfig) error) error {
	candidate := config.CloneNativeAgentConfig(a.cfg.NativeAgent)
	if candidate.Providers == nil {
		candidate.Providers = config.DefaultNativeAgentProviders()
	}
	if err := mutate(&candidate); err != nil {
		return err
	}
	if err := config.ValidateNativeAgent(candidate); err != nil {
		return err
	}
	if a.cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.NativeAgent = candidate
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) persistActivityIcons(mode string) error {
	if !config.ValidActivityIconMode(mode) {
		return config.SaveActivityIcons("", mode)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveActivityIcons(a.cfg.FilePath, mode); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.ActivityIcons = mode
	a.syncEffectiveASCII()
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

// syncEffectiveASCII resolves a.ascii per attached client without reading a
// mutated global daemon environment. When multiple clients are attached in
// mirror mode, any ASCII-only client safely degrades the shared canvas until
// it detaches.
func (a *App) syncEffectiveASCII() {
	if a.mirror != nil && a.mirror.count() > 0 {
		for _, c := range a.mirror.clients {
			c.ascii = config.ResolveActivityIcons(a.cfg.ActivityIcons, c.iconCaps) == "ascii"
		}
		a.ascii = a.mirror.anyClientASCII()
		return
	}
	caps := terminal.DetectCurrentIconCapabilities()
	a.ascii = config.ResolveActivityIcons(a.cfg.ActivityIcons, caps) == "ascii"
}

func (a *App) persistMouseCapture(enabled bool) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveMouseCapture(a.cfg.FilePath, enabled); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.MouseCapture = enabled
	a.setMouseCapture(enabled)
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) setMouseCapture(enabled bool) {
	if a.mirror != nil {
		a.mirror.setMouseCapture(enabled)
		return
	}
	if a.rawScreen != nil {
		if enabled {
			a.rawScreen.EnableMouse()
		} else {
			a.rawScreen.DisableMouse()
		}
	}
}

func (a *App) attachedClientCount() int {
	a.screenMu.Lock()
	n := a.attachedCount
	a.screenMu.Unlock()
	return n
}

func (a *App) setAttachedClientCount(n int) {
	a.screenMu.Lock()
	a.attachedCount = n
	a.screenMu.Unlock()
}

func (a *App) persistTerminalScrollback(lines int) error {
	if lines < 500 || lines > 100000 {
		return config.SaveTerminalScrollback("", lines)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveTerminalScrollback(a.cfg.FilePath, lines); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.TerminalScrollback = lines
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) persistDefaultAgent(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	if a.cfg.FilePath != "" {
		if err := config.SaveDefaultAgent(a.cfg.FilePath, agentID); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.DefaultAgent = agentID
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) persistShell(shell string) error {
	shell = strings.TrimSpace(shell)
	if a.cfg.FilePath != "" {
		if err := config.SaveShell(a.cfg.FilePath, shell); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	if shell == "" {
		a.cfg.Shell = terminal.DefaultShell()
	} else {
		a.cfg.Shell = shell
	}
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) persistExtraPaths(paths []string) error {
	cleaned := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveExtraPaths(a.cfg.FilePath, cleaned); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.ExtraPaths = cleaned
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) persistAgentReview(review config.AgentReviewConfig) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveAgentReview(a.cfg.FilePath, review); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.AgentReview = review
	split := review.EffectiveViewMode() == "split"
	for _, dv := range a.diffViews {
		dv.sideBySide = split
	}
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) persistTrustedFolders(folders []string) error {
	cleaned := make([]string, 0, len(folders))
	seen := make(map[string]bool, len(folders))
	for _, raw := range folders {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveTrustedFolders(a.cfg.FilePath, cleaned); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.TrustedFolders = cleaned
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

func (a *App) persistAgentsConfig(mutate func(agents map[string]config.AgentConfig) error) error {
	src := a.cfg.Agents
	if len(src) == 0 {
		src = config.DefaultAgents()
	}
	candidate := make(map[string]config.AgentConfig, len(src))
	for k, v := range src {
		cp := v
		if len(v.Args) > 0 {
			cp.Args = append([]string(nil), v.Args...)
		}
		if len(v.Env) > 0 {
			cp.Env = make(map[string]string, len(v.Env))
			for ek, ev := range v.Env {
				cp.Env[ek] = ev
			}
		}
		if len(v.Hooks) > 0 {
			cp.Hooks = append([]config.AgentHookConfig(nil), v.Hooks...)
		}
		candidate[k] = cp
	}
	if err := mutate(candidate); err != nil {
		return err
	}
	if err := config.ValidateAgents(candidate); err != nil {
		return err
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveAgents(a.cfg.FilePath, candidate); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.Agents = candidate
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

// SyncFocusWithActivePane aligns a.focus with the active pane's kind whenever
// navigation/switching changes the active pane.
func (a *App) SyncFocusWithActivePane() {
	p := a.currentPane()
	if p == nil {
		return
	}
	switch p.Kind {
	case core.PaneAgent:
		a.focus = FocusAgentInput
	case core.PaneTerminal:
		a.focus = FocusTerminal
	case core.PaneDiff:
		a.focus = FocusDiff
	case core.PaneFiles:
		a.focus = FocusFiles
	case core.PaneConfig:
		a.focus = FocusConfig
	case core.PaneInbox:
		a.focus = FocusInbox
	}
}

func (a *App) agentView(paneID int) *agentPaneView {
	v, ok := a.agentViews[paneID]
	if !ok {
		v = newAgentPaneView()
		a.agentViews[paneID] = v
	}
	return v
}

func (a *App) diffView(paneID int) *diffPaneView {
	v, ok := a.diffViews[paneID]
	if !ok {
		v = &diffPaneView{
			sideBySide: a.cfg.AgentReview.EffectiveViewMode() == "split",
		}
		a.diffViews[paneID] = v
	}
	return v
}

func (a *App) filesView(paneID int) *filesPaneView {
	v, ok := a.filesViews[paneID]
	if !ok {
		v = newFilesPaneView()
		a.filesViews[paneID] = v
	}
	return v
}

func (a *App) inboxView(paneID int) *inboxPaneView {
	v, ok := a.inboxViews[paneID]
	if !ok {
		v = &inboxPaneView{}
		a.inboxViews[paneID] = v
	}
	return v
}

// Run runs the foreground interactive TUI loop until the user quits.
func (a *App) Run(ctx context.Context) error {
	if a.rawScreen == nil {
		scr, err := tcell.NewScreen()
		if err != nil {
			return err
		}
		if err := scr.Init(); err != nil {
			return err
		}
		if a.cfg.MouseCapture {
			scr.EnableMouse()
		}
		scr.EnablePaste()
		a.rawScreen = scr
		a.screen = scr
		defer scr.Fini()
	}

	evCh := make(chan tcell.Event, 64)
	stopPoll := make(chan struct{})
	go pollScreenEvents(a.rawScreen, evCh, stopPoll)
	defer close(stopPoll)

	a.mgr.SetUIAttached(true)
	defer a.mgr.SetUIAttached(false)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := reloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}

	const frameMinInterval = time.Second / 30
	frameTimer := time.NewTimer(time.Hour)
	if !frameTimer.Stop() {
		select {
		case <-frameTimer.C:
		default:
		}
	}
	defer frameTimer.Stop()
	framePending := false
	lastDraw := time.Time{}

	animTimer := time.NewTimer(time.Hour)
	if !animTimer.Stop() {
		select {
		case <-animTimer.C:
		default:
		}
	}
	defer animTimer.Stop()
	animArmed := false

	syncTimers := func() {
		stats := a.mgr.GlobalStats()
		needAnim := stats.RunningAgents > 0 || a.toast != ""
		if needAnim && !animArmed {
			animTimer.Reset(80 * time.Millisecond)
			animArmed = true
		}
	}
	drawNow := func() {
		if framePending {
			if !frameTimer.Stop() {
				select {
				case <-frameTimer.C:
				default:
				}
			}
			framePending = false
		}
		select {
		case <-a.notifyCh:
		default:
		}
		select {
		case <-a.termNotifyCh:
		default:
		}
		a.Draw()
		lastDraw = time.Now()
		if a.moreTermOutput && !framePending {
			frameTimer.Reset(frameMinInterval)
			framePending = true
		}
		syncTimers()
	}

	drawNow()
	for !a.quitFlag.Load() {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-reloadSigCh:
			a.reloadConfig(true)
			drawNow()
		case <-a.quitCh:
			return nil
		case fn := <-a.postCh:
			fn()
			drawNow()
		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			a.HandleEvent(ev)
			drawNow()
		case <-a.notifyCh:
			if wait := frameMinInterval - time.Since(lastDraw); wait <= 0 {
				drawNow()
			} else if !framePending {
				frameTimer.Reset(wait)
				framePending = true
			}
		case <-a.termNotifyCh:
			if wait := frameMinInterval - time.Since(lastDraw); wait <= 0 {
				drawNow()
			} else if !framePending {
				frameTimer.Reset(wait)
				framePending = true
			}
		case <-frameTimer.C:
			framePending = false
			drawNow()
		case <-animTimer.C:
			animArmed = false
			stats := a.mgr.GlobalStats()
			needDraw := false
			if stats.RunningAgents > 0 {
				a.animFrame++
				needDraw = true
			}
			if a.toast != "" && time.Now().After(a.toastUntil) {
				a.toast = ""
				needDraw = true
			}
			if needDraw {
				drawNow()
			} else {
				syncTimers()
			}
		}
	}
	return nil
}

// RunDaemon runs the workbench attached to a background daemon.Server, supporting
// headless startup, concurrent multi-terminal synchronized attach/detach, and live
// `dodo mux` control RPCs.
func (a *App) RunDaemon(ctx context.Context) error {
	if a.daemon == nil {
		return a.Run(ctx)
	}
	a.mirror = newMirrorScreen()
	a.mirror.setPolicy(a.cfg.WindowSizePolicy)
	a.screen = nil
	a.setAttachedClientCount(0)

	a.daemon.SetControlHandler(a.mgr.HandleControlRPC)
	a.daemon.SetSubscribeHandler(a.mgr.HandleSubscribeRPC)
	a.daemon.SetShutdownHandlerWithOptions(func(force, idleOnly bool, _ time.Duration) error {
		stats := a.mgr.GlobalStats()
		if idleOnly && !force {
			attached := a.attachedClientCount()
			if attached > 1 {
				return &daemon.ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d client terminals are currently attached", a.mgr.Root(), attached),
				}
			}
			if attached == 1 {
				return &daemon.ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: client terminal is currently attached", a.mgr.Root()),
				}
			}
			if stats.RunningAgents > 0 || stats.Terminals > 0 {
				return &daemon.ShutdownRefusedError{Message: "daemon has active agents or terminals"}
			}
		}
		a.RequestQuit()
		return nil
	})
	a.updateDaemonState(0)

	clientEvCh := make(chan clientEvent, 128)

	clearClientDrag := func(id uint64) {
		if (a.dragSidebar || a.dragDivider != nil) && a.dragClientID == id {
			a.dragSidebar = false
			a.dragDivider = nil
			a.dragClientID = 0
		}
	}

	syncSurface := func() {
		n := a.mirror.count()
		if n > 0 {
			a.screen = a.mirror
		} else {
			a.screen = nil
		}
		a.mgr.SetUIAttached(n > 0)
		a.setAttachedClientCount(n)
		a.updateDaemonState(n)
	}

	detachClient := func(id uint64, reason string) bool {
		c, _ := a.mirror.remove(id)
		if c == nil {
			return false
		}
		clearClientDrag(id)
		remaining := a.mirror.count()
		msg := a.detachNoticeText(reason, remaining)
		finalizeAttachedClient(c, reason, msg)
		a.syncVisibleViewsToManager()
		a.syncEffectiveASCII()
		syncSurface()
		if remaining > 0 {
			vw, vh := a.mirror.Size()
			a.Toast(fmt.Sprintf("Terminal detached (%d remaining · %dx%d)", remaining, vw, vh))
		}
		return true
	}

	detachAllClients := func(reason string) {
		all := a.mirror.takeAll()
		a.dragSidebar = false
		a.dragDivider = nil
		a.dragClientID = 0
		syncSurface()
		if len(all) == 0 {
			return
		}
		msg := a.detachNoticeText(reason, 0)
		var wg sync.WaitGroup
		for _, c := range all {
			wg.Add(1)
			go func(cl *attachedClient) {
				defer wg.Done()
				finalizeAttachedClient(cl, reason, msg)
			}(c)
		}
		wg.Wait()
	}

	attachClient := func(conn daemon.AttachConnection) {
		if conn.Screen == nil {
			return
		}
		if a.cfg.MouseCapture && !strings.EqualFold(strings.TrimSpace(conn.ClientEnv["TCELL_MOUSE"]), "disable") {
			conn.Screen.EnableMouse()
		}
		conn.Screen.EnablePaste()

		a.nextClientID++
		c := &attachedClient{
			id:          a.nextClientID,
			screen:      conn.Screen,
			remoteTTY:   conn.RemoteTTY,
			colorTTY:    conn.ColorTTY,
			env:         conn.ClientEnv,
			iconCaps:    conn.IconCaps,
			multiplexer: clipboard.ParseMultiplexer(conn.Multiplexer),
			ascii:       config.ResolveActivityIcons(a.cfg.ActivityIcons, conn.IconCaps) == "ascii",
			stopPoll:    make(chan struct{}),
			pollDone:    make(chan struct{}),
		}
		c.startRenderLoop()
		a.mirror.add(c)
		if a.isIndependentMultiClient() {
			a.ensureClientView(c)
			a.syncVisibleViewsToManager()
		}
		a.syncEffectiveASCII()
		go pollClientEvents(c.id, c.screen, c.remoteTTY, clientEvCh, c.stopPoll, c.pollDone)
		syncSurface()
		if n := a.mirror.count(); n > 1 {
			vw, vh := a.mirror.Size()
			a.Toast(fmt.Sprintf("Terminal attached (%d synced · %dx%d)", n, vw, vh))
		}
	}

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := reloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}
	termSigCh := make(chan os.Signal, 2)
	signal.Notify(termSigCh, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(termSigCh)

	const frameMinInterval = time.Second / 30
	frameTimer := time.NewTimer(time.Hour)
	if !frameTimer.Stop() {
		select {
		case <-frameTimer.C:
		default:
		}
	}
	defer frameTimer.Stop()
	framePending := false
	lastDraw := time.Time{}

	animTimer := time.NewTimer(time.Hour)
	if !animTimer.Stop() {
		select {
		case <-animTimer.C:
		default:
		}
	}
	defer animTimer.Stop()
	animArmed := false
	defer detachAllClients(daemon.DetachShutdown)

	if a.sessionAutoSave && a.mgr != nil {
		a.sessionSaver = core.NewSessionAutoSaver(a.mgr, a.uiStateSnapshot)
		if a.pauseSessionAutoSave {
			a.sessionSaver.SetPaused(true)
		}
		a.sessionSaver.Start()
		defer func() {
			a.syncSavedUIState()
			_ = a.sessionSaver.StopAndFlush()
		}()
	}

	syncTimers := func() {
		if a.screen == nil {
			return
		}
		stats := a.mgr.GlobalStats()
		if (stats.RunningAgents > 0 || a.toast != "") && !animArmed {
			animTimer.Reset(100 * time.Millisecond)
			animArmed = true
		}
	}
	var drawNow func()
	drawNow = func() {
		if framePending {
			if !frameTimer.Stop() {
				select {
				case <-frameTimer.C:
				default:
				}
			}
			framePending = false
		}
		select {
		case <-a.notifyCh:
		default:
		}
		select {
		case <-a.termNotifyCh:
		default:
		}
		if a.isIndependentMultiClient() {
			a.drawIndependentClients()
		} else {
			a.Draw()
		}
		lastDraw = time.Now()
		// Prune any client whose socket failed or timed out during Show(),
		// then re-render once if remaining clients expanded to a new viewport.
		if dead := a.mirror.disconnectedIDs(); len(dead) > 0 {
			for _, id := range dead {
				detachClient(id, daemon.DetachDisconnect)
			}
			if a.screen != nil {
				if a.isIndependentMultiClient() {
					a.drawIndependentClients()
				} else {
					a.Draw()
				}
				lastDraw = time.Now()
			}
		}
		if a.screen != nil && a.moreTermOutput && !framePending {
			frameTimer.Reset(frameMinInterval)
			framePending = true
		}
		syncTimers()
	}

	for !a.quitFlag.Load() {
		select {
		case <-ctx.Done():
			return nil
		case <-termSigCh:
			a.RequestQuit()
			return nil
		case <-a.daemon.ShutdownCh():
			return nil
		case <-a.quitCh:
			return nil
		case conn := <-a.daemon.AttachCh():
			attachClient(conn)
			drawNow()
		case <-a.daemon.ReloadCh():
			a.reloadConfig(false)
			drawNow()
		case <-reloadSigCh:
			a.reloadConfig(true)
			drawNow()
		case fn := <-a.postCh:
			fn()
			drawNow()
		case ce := <-clientEvCh:
			c := a.mirror.find(ce.clientID)
			if c == nil {
				continue
			}
			if ce.closed {
				detachClient(ce.clientID, daemon.DetachDisconnect)
				if a.screen != nil {
					drawNow()
				}
				continue
			}
			if resizeEv, isResize := ce.ev.(*tcell.EventResize); isResize {
				w, h := resizeEv.Size()
				if w > 0 && h > 0 {
					c.width, c.height = w, h
				}
				c.enqueueSync()
				a.mirror.recomputeSize()
				drawNow()
				continue
			}
			a.mirror.setLastActive(ce.clientID)
			a.activeClientID = ce.clientID
			if a.isIndependentMultiClient() {
				a.withClientView(c, func() {
					a.HandleEvent(ce.ev)
				})
				a.syncVisibleViewsToManager()
			} else {
				a.HandleEvent(ce.ev)
			}
			a.activeClientID = 0
			if a.quitFlag.Load() {
				continue
			}
			if a.detachReq {
				a.detachReq = false
				detachClient(ce.clientID, daemon.DetachBackground)
				if a.screen != nil {
					drawNow()
				}
				continue
			}
			drawNow()
		case <-a.notifyCh:
			a.syncSavedUIState()
			if a.sessionSaver != nil {
				a.sessionSaver.MarkDirty()
			}
			a.updateDaemonState(a.mirror.count())
			if a.screen == nil {
				continue
			}
			if wait := frameMinInterval - time.Since(lastDraw); wait <= 0 {
				drawNow()
			} else if !framePending {
				frameTimer.Reset(wait)
				framePending = true
			}
		case <-a.termNotifyCh:
			if a.screen == nil {
				continue
			}
			if wait := frameMinInterval - time.Since(lastDraw); wait <= 0 {
				drawNow()
			} else if !framePending {
				frameTimer.Reset(wait)
				framePending = true
			}
		case <-frameTimer.C:
			framePending = false
			drawNow()
		case <-animTimer.C:
			animArmed = false
			if a.screen == nil {
				continue
			}
			stats := a.mgr.GlobalStats()
			needDraw := false
			if stats.RunningAgents > 0 {
				a.animFrame++
				needDraw = true
			}
			if a.toast != "" && time.Now().After(a.toastUntil) {
				a.toast = ""
				needDraw = true
			}
			if needDraw {
				drawNow()
			} else {
				syncTimers()
			}
		}
	}
	return nil
}

func (a *App) updateDaemonState(attachedClients int) {
	if a.daemon == nil {
		return
	}
	g := a.mgr.GlobalStats()
	a.daemon.UpdateState(daemon.StateSnapshot{
		Root:               a.mgr.Root(),
		Attached:           attachedClients > 0,
		AttachedClients:    attachedClients,
		Terminals:          g.Terminals,
		ActiveAgents:       g.ActiveAgents,
		PendingPermissions: g.PendingPermissions,
		PendingReviews:     g.PendingReviews,
		WorkspaceMode:      "ade",
		ActiveLanes:        g.Workspaces,
		RunningLanes:       g.RunningAgents,
	})
}

func pollScreenEvents(scr tcell.Screen, out chan<- tcell.Event, stop <-chan struct{}) {
	defer close(out)
	for {
		ev := <-scr.EventQ()
		if ev == nil {
			return
		}
		select {
		case out <- ev:
		case <-stop:
			return
		}
	}
}

func (a *App) defaultCursorColor() tcell.Color {
	if !a.palette.FG.IsRGB() || !a.palette.BG.IsRGB() {
		return tcell.ColorReset
	}
	return a.palette.FG
}

// Draw renders the entire frame cleanly from top to bottom.
func (a *App) Draw() {
	a.moreTermOutput = false
	if a.screen == nil {
		return
	}
	if a.mirror != nil {
		a.mirror.setTheme(a.styles.Surface, a.styles.Border, a.styles.Surface.Foreground(a.palette.Muted), a.ascii)
	}
	a.syncInboxNotice()
	a.curView = a.currentView()
	a.reconcileFocus()
	w, h := a.screen.Size()
	a.clicks = a.clicks[:0]
	a.popupClicks = a.popupClicks[:0]
	a.screen.Fill(' ', a.styles.Base)
	a.screen.HideCursor()
	a.screen.SetCursorStyle(tcell.CursorStyleDefault, a.defaultCursorColor())

	if w < 28 || h < 8 {
		a.put(1, 0, max(0, w-2), "◆ dodo — enlarge terminal", a.styles.Accent.Bold(true))
		a.screen.Show()
		return
	}

	bodyY := 1
	a.syncSidebarIndex()
	a.topBarRect = core.Rect{X: 0, Y: 0, W: w, H: 1}
	a.bottomBarRect = core.Rect{X: 0, Y: h - 1, W: w, H: 1}
	bodyH := h - bodyY - 1

	sideW := 0
	a.sidebarDivider = core.Rect{}
	if a.sidebarOpen && (w >= 88 || a.sidebarManual) {
		maxW := sidebarMaxForScreen(w)
		minW := min(sidebarMinWidth, maxW)
		want := a.sidebarWidth
		if want <= 0 {
			want = min(sidebarDefaultWidth, max(8, w/4))
		}
		sideW = max(minW, min(maxW, want))
	}
	if sideW > 0 {
		a.sidebarRect = core.Rect{X: 0, Y: bodyY, W: sideW, H: bodyH}
		a.sidebarDivider = core.Rect{X: sideW, Y: bodyY, W: 1, H: bodyH}
		a.canvasRect = core.Rect{X: sideW + 1, Y: bodyY, W: w - sideW - 1, H: bodyH}
	} else {
		a.sidebarRect = core.Rect{}
		a.canvasRect = core.Rect{X: 0, Y: bodyY, W: w, H: bodyH}
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		}
	}

	a.drawTopBar()
	if sideW > 0 {
		a.drawSidebar()
		// Crisp draggable vertical divider between sidebar and canvas
		g := a.glyphs()
		divGlyph, divSt := g.v, a.styles.Border
		if a.dragSidebar {
			divGlyph, divSt = g.focusV, a.styles.BorderFocus.Bold(true)
		}
		for y := bodyY; y < h-1; y++ {
			a.put(sideW, y, 1, divGlyph, divSt)
		}
	}
	a.drawCanvas()
	a.drawBottomBar()
	a.syncSavedUIState()

	if ws := a.curView.WS; ws != nil {
		a.drawFloatingPane(ws, w, h)
	}

	if a.modal != nil {
		a.drawModal(w, h)
	}

	a.screen.Show()
	a.pruneClosedPaneViews()
}

// pruneClosedPaneViews drops cached view state for panes that no longer exist
// in any workspace so long-running daemons do not retain stale transcript caches.
func (a *App) pruneClosedPaneViews() {
	if len(a.agentViews)+len(a.diffViews)+len(a.filesViews)+len(a.configViews)+len(a.inboxViews)+len(a.termViews) == 0 {
		return
	}
	live := make(map[int]struct{})
	for _, ws := range a.mgr.Workspaces() {
		for id := range ws.Panes {
			live[id] = struct{}{}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			live[ws.Floating.Pane.ID] = struct{}{}
		}
	}
	for id := range a.termViews {
		if _, ok := live[id]; !ok {
			delete(a.termViews, id)
		}
	}
	for id := range a.agentViews {
		if _, ok := live[id]; !ok {
			delete(a.agentViews, id)
		}
	}
	for id := range a.diffViews {
		if _, ok := live[id]; !ok {
			delete(a.diffViews, id)
		}
	}
	for id := range a.filesViews {
		if _, ok := live[id]; !ok {
			delete(a.filesViews, id)
		}
	}
	for id := range a.configViews {
		if _, ok := live[id]; !ok {
			delete(a.configViews, id)
		}
	}
	for id := range a.inboxViews {
		if _, ok := live[id]; !ok {
			delete(a.inboxViews, id)
		}
	}
}

// syncSidebarIndex keeps the sidebar cursor on the active tab (when expanded)
// or active workspace unless the user is browsing the sidebar.
func (a *App) syncSidebarIndex() {
	if a.focus == FocusSidebar {
		return
	}
	entries := a.sidebarEntries()
	fallbackWS := -1
	for i, e := range entries {
		if e.isTab && e.ws.Active && e.tab.Active {
			a.sidebarIdx = i
			return
		}
		if !e.isTab && e.ws.Active {
			fallbackWS = i
		}
	}
	if fallbackWS >= 0 {
		a.sidebarIdx = fallbackWS
	}
}

// reconcileFocus keeps a.focus aligned with the active pane whenever a pane is
// closed asynchronously (e.g. shell exit or `dodo mux kill-pane`).
func (a *App) reconcileFocus() {
	if a.focus == FocusSidebar {
		return
	}
	p := a.currentPane()
	if p == nil {
		return
	}
	switch p.Kind {
	case core.PaneAgent:
		if a.focus != FocusAgentInput && a.focus != FocusAgentLog {
			a.focus = FocusAgentInput
		}
	case core.PaneTerminal:
		a.focus = FocusTerminal
	case core.PaneDiff:
		a.focus = FocusDiff
	case core.PaneFiles:
		a.focus = FocusFiles
	case core.PaneConfig:
		a.focus = FocusConfig
	case core.PaneInbox:
		a.focus = FocusInbox
	}
}

func (a *App) registerClick(r core.Rect, fn func()) {
	if r.W > 0 && r.H > 0 && fn != nil {
		if a.inPopupRender {
			a.popupClicks = append(a.popupClicks, clickTarget{rect: r, fn: fn})
		} else {
			a.clicks = append(a.clicks, clickTarget{rect: r, fn: fn})
		}
	}
}

func (a *App) drawCanvas() {
	vs := a.currentView()
	a.curView = vs
	ws := vs.WS
	if ws == nil || vs.Layout == nil {
		return
	}
	rects, divs := vs.Layout.Layout(a.canvasRect, vs.ZoomedPaneID)
	a.dividers = divs

	// Draw split dividers
	g := a.glyphs()
	for _, d := range divs {
		if d.Axis == core.SplitHorizontal {
			for y := d.Rect.Y; y < d.Rect.Y+d.Rect.H; y++ {
				a.put(d.Rect.X, y, 1, g.v, a.styles.Border)
			}
		} else {
			a.put(d.Rect.X, d.Rect.Y, d.Rect.W, strings.Repeat(g.h, d.Rect.W), a.styles.Border)
		}
	}

	// Refresh mouse hitboxes for all panes, including those hidden by zoom.
	for id, p := range ws.Panes {
		if p == nil {
			continue
		}
		r, visible := rects[id]
		p.Rect = r
		if !visible {
			continue
		}
		focused := vs.ActivePaneID == id && a.focus != FocusSidebar && a.modal == nil
		switch p.Kind {
		case core.PaneAgent:
			a.drawAgentPane(ws, p, r, focused)
		case core.PaneTerminal:
			a.drawTerminalPane(ws, p, r, focused)
		case core.PaneDiff:
			a.drawDiffPane(ws, p, r, focused)
		case core.PaneFiles:
			a.drawFilesPane(ws, p, r, focused)
		case core.PaneConfig:
			a.drawConfigPane(ws, p, r, focused)
		case core.PaneInbox:
			a.drawInboxPane(ws, p, r, focused)
		}
	}
}
