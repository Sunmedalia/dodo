package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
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
	sidebarDefaultWidth    = 24
	sidebarMinWidth        = 14
	sidebarMaxWidth        = 44
	sidebarHideThreshold   = 4
	defaultMouseFlags      = tcell.MouseButtonEvents | tcell.MouseDragEvents
	inputFrameMinInterval  = time.Second / 60
	notifyFrameMinInterval = time.Second / 30
	maxEventBatchDrain     = 64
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
	Manager  *core.WorkspaceManager
	Config   config.Config
	Screen   tcell.Screen
	Daemon   *daemon.Server
	Headless bool
	Version  string
	OnQuit   func()
}

// App is the clean presentation & input-routing shell for dodo.
type App struct {
	mgr       *core.WorkspaceManager
	cfg       config.Config
	screen    renderSurface
	rawScreen tcell.Screen // non-nil only in standalone mode
	daemon    *daemon.Server
	headless  bool
	version   string

	palette Palette
	styles  Styles
	ascii   bool
	clip    clipboard.Clipboard

	// Layout & focus state
	focus           FocusTarget
	termFocused     bool
	sidebarOpen     bool
	sidebarManual   bool
	sidebarWidth    int // 0 = auto default; >0 = user-resized width within [min, max]
	sidebarIdx      int
	sidebarExpanded map[int]bool // workspaces explicitly expanded in sidebar to show child tabs
	prefix          string       // "ctrl+space" when tmux-style fallback prefix is armed

	// Per-pane / per-workspace lightweight view state
	agentViews      map[int]*agentPaneView
	termViews       map[int]*termPaneView
	diffViews       map[int]*diffPaneView
	filesViews      map[int]*filesPaneView
	configViews     map[int]*configPaneView
	inboxViews      map[int]*inboxPaneView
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

	// Transient toast notification, history & animation
	toast             string
	toastLevel        ToastLevel
	toastAt           time.Time
	toastUntil        time.Time
	toastHistory      []toastEntry
	animFrame         int
	lastInboxNoticeID uint64
	clipSeq           atomic.Uint64
	clipWriteMu       sync.Mutex
	branchPickerSeq   uint64
	resumeSeq         uint64

	// Per-pane visual attention rings & desktop notification emitter (OSC 9/99/777)
	attention    paneAttentionTracker
	notifyWriter io.Writer // optional override for deterministic tests

	// Event loop channels & tracked background task lifecycle
	notifyCh  chan struct{}
	postCh    chan func()
	quitCh    chan struct{}
	quitOnce  sync.Once
	quitFlag  atomic.Bool
	detachReq bool

	bgMu     sync.Mutex
	bgClosed bool
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	// Active daemon attachment state
	mirror         *mirrorScreen
	nextClientID   uint64
	activeClientID uint64
	attachedCount  int
	screenMu       sync.Mutex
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

	bgCtx, bgCancel := context.WithCancel(context.Background())
	a := &App{
		mgr:             opts.Manager,
		cfg:             cfg,
		screen:          opts.Screen,
		rawScreen:       opts.Screen,
		daemon:          opts.Daemon,
		headless:        opts.Headless,
		version:         opts.Version,
		palette:         pal,
		styles:          st,
		ascii:           ascii,
		clip:            clipboard.Clipboard{},
		focus:           FocusAgentInput,
		termFocused:     true,
		sidebarOpen:     true,
		sidebarExpanded: map[int]bool{},
		agentViews:      map[int]*agentPaneView{},
		termViews:       map[int]*termPaneView{},
		diffViews:       map[int]*diffPaneView{},
		filesViews:      map[int]*filesPaneView{},
		configViews:     map[int]*configPaneView{},
		inboxViews:      map[int]*inboxPaneView{},
		notifyCh:        make(chan struct{}, 1),
		postCh:          make(chan func(), 64),
		quitCh:          make(chan struct{}),
		bgCtx:           bgCtx,
		bgCancel:        bgCancel,
	}
	if len(cfg.LoadWarnings) > 0 {
		a.ToastWithLevel(ToastWarn, "Config warning: "+cfg.LoadWarnings[0], 6*time.Second)
	}
	if opts.Manager != nil {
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

// ToastLevel classifies bottom-bar toast notifications with semantic styling.
type ToastLevel uint8

const (
	ToastInfo ToastLevel = iota
	ToastSuccess
	ToastWarn
	ToastError
)

type toastEntry struct {
	Text  string
	Level ToastLevel
	At    time.Time
}

const maxToastHistory = 50

func classifyToastLevel(msg string) ToastLevel {
	low := strings.ToLower(strings.TrimSpace(msg))
	switch {
	case strings.Contains(low, "failed"),
		strings.Contains(low, "error"),
		strings.Contains(low, "invalid"),
		strings.Contains(low, "cannot "),
		strings.HasPrefix(low, "✕ "),
		strings.HasPrefix(low, "x ["):
		return ToastError
	case strings.Contains(low, "warning"),
		strings.Contains(low, "warn"),
		strings.Contains(low, "reloading"),
		strings.Contains(low, "permission needed"),
		strings.Contains(low, "unknown prefix"),
		strings.Contains(low, "shadowed"),
		strings.Contains(low, "truncated"),
		strings.Contains(low, "internal only"),
		strings.HasPrefix(low, "⚠ "),
		strings.HasPrefix(low, "! ["):
		return ToastWarn
	case strings.HasPrefix(low, "saved"),
		strings.HasPrefix(low, "copied"),
		strings.HasPrefix(low, "accepted"),
		strings.HasPrefix(low, "rejected"),
		strings.HasPrefix(low, "refreshed"),
		strings.HasPrefix(low, "switched"),
		strings.HasPrefix(low, "resumed"),
		strings.HasPrefix(low, "installed"),
		strings.HasPrefix(low, "uninstalled"),
		strings.HasPrefix(low, "cleared"),
		strings.HasPrefix(low, "marked"),
		strings.HasPrefix(low, "focused"),
		strings.HasPrefix(low, "inserted"),
		strings.HasPrefix(low, "sent "),
		strings.HasPrefix(low, "restarted"),
		strings.HasPrefix(low, "config reloaded"),
		strings.HasPrefix(low, "created"),
		strings.HasPrefix(low, "removed"),
		strings.HasPrefix(low, "allowed"),
		strings.HasPrefix(low, "✓ "):
		return ToastSuccess
	default:
		return ToastInfo
	}
}

// ToastWithLevel records a leveled toast in history and displays it in the bottom bar.
func (a *App) ToastWithLevel(level ToastLevel, msg string, ttl time.Duration) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	if ttl <= 0 {
		ttl = 3 * time.Second
	}
	now := time.Now()
	a.toast = msg
	a.toastLevel = level
	a.toastAt = now
	a.toastUntil = now.Add(ttl)
	a.recordToastHistory(level, msg, now)
}

func (a *App) recordToastHistory(level ToastLevel, msg string, at time.Time) {
	a.toastHistory = append(a.toastHistory, toastEntry{Text: msg, Level: level, At: at})
	if len(a.toastHistory) > maxToastHistory {
		a.toastHistory = append([]toastEntry(nil), a.toastHistory[len(a.toastHistory)-maxToastHistory:]...)
	}
}

// Toast displays a brief transient message in the bottom bar, automatically
// inferring its semantic severity level and recording it in toastHistory.
func (a *App) Toast(msg string) {
	a.ToastWithLevel(classifyToastLevel(msg), msg, 3*time.Second)
}

func (a *App) ToastInfo(msg string)    { a.ToastWithLevel(ToastInfo, msg, 3*time.Second) }
func (a *App) ToastSuccess(msg string) { a.ToastWithLevel(ToastSuccess, msg, 3*time.Second) }
func (a *App) ToastWarn(msg string)    { a.ToastWithLevel(ToastWarn, msg, 4*time.Second) }
func (a *App) ToastError(msg string)   { a.ToastWithLevel(ToastError, msg, 5*time.Second) }

func (a *App) openToastHistoryModal() {
	if len(a.toastHistory) == 0 {
		a.ToastInfo("No recent notifications")
		return
	}
	items := make([]ModalItem, 0, len(a.toastHistory))
	for i := len(a.toastHistory) - 1; i >= 0; i-- {
		e := a.toastHistory[i]
		badge := "info"
		switch e.Level {
		case ToastSuccess:
			badge = "ok"
		case ToastWarn:
			badge = "warn"
		case ToastError:
			badge = "error"
		}
		txt := e.Text
		items = append(items, ModalItem{
			Label:  a.cleanASCII(txt),
			Detail: e.At.Local().Format("15:04:05"),
			Badge:  badge,
			Action: func() {
				a.copyTextAsync(txt, "Copied notification")
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Notification & Toast History",
		Placeholder: "Filter notifications" + a.ellipsis(),
		Hint:        "Enter copies entry" + a.dotSep() + "Esc closes",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

// copyTextAsync records text immediately in the process-local clipboard, emits
// OSC 52 when over SSH or when preferred, and runs platform clipboard helpers
// (pbcopy/wl-copy/xclip/xsel/Win32) off the UI thread so slow helpers never
// stall rendering for up to 1s.
func (a *App) copyTextAsync(text, label string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)
	oscSent := a.emitOSC52BestEffort(text)
	if label != "" {
		a.ToastSuccess(label)
	}
	seq := a.clipSeq.Add(1)
	go func() {
		a.clipWriteMu.Lock()
		if a.clipSeq.Load() != seq {
			a.clipWriteMu.Unlock()
			return
		}
		ok := a.clip.WritePlatformOnly(text)
		a.clipWriteMu.Unlock()
		if ok || oscSent || label == "" {
			return
		}
		a.Post(func() {
			if a.clipSeq.Load() != seq {
				return
			}
			a.ToastWarn(label + " (internal only)")
		})
	}()
}

func envIsSSH(env map[string]string) bool {
	if env == nil {
		return clipboard.IsSSHSession()
	}
	return env["SSH_CONNECTION"] != "" || env["SSH_TTY"] != "" || env["SSH_CLIENT"] != ""
}

func (a *App) emitOSC52BestEffort(text string) bool {
	if !clipboard.CanOSC52(text) {
		return false
	}
	preferLocal := clipboard.PreferOSC52()
	if a.mirror != nil {
		sent := false
		for _, c := range a.mirror.clients {
			if c == nil || c.screen == nil {
				continue
			}
			clientSSH := envIsSSH(c.clientEnv)
			hasClip := c.screen.HasClipboard()
			if !hasClip && !clientSSH && !preferLocal {
				continue
			}
			termName, _ := c.screen.Terminal()
			if termName == "" && c.clientEnv != nil {
				termName = c.clientEnv["TERM"]
			}
			if !hasClip && !clipboard.SupportsOSC52(termName) {
				continue
			}
			c.screen.SetClipboard([]byte(text))
			if hasClip || clientSSH {
				sent = true
			}
		}
		return sent
	}
	if a.rawScreen != nil && (preferLocal || a.rawScreen.HasClipboard()) {
		termName, _ := a.rawScreen.Terminal()
		if termName == "" {
			termName = os.Getenv("TERM")
		}
		if a.rawScreen.HasClipboard() || clipboard.SupportsOSC52(termName) {
			a.rawScreen.SetClipboard([]byte(text))
			return a.rawScreen.HasClipboard() || clipboard.IsSSHSession()
		}
	}
	return false
}

// RequestQuit stops the main event loop and cancels in-flight UI background tasks.
func (a *App) RequestQuit() {
	a.quitFlag.Store(true)
	a.bgMu.Lock()
	a.bgClosed = true
	cancel := a.bgCancel
	a.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.quitOnce.Do(func() { close(a.quitCh) })
}

// Close cancels all tracked App background tasks (gh/git/files/diff/config) and
// waits for them to exit cleanly so working directories and subprocesses are
// released before teardown.
func (a *App) Close() {
	a.RequestQuit()
	a.bgWG.Wait()
}

// spawnBG runs fn in a tracked goroutine bound to the App's cancellable lifecycle context.
func (a *App) spawnBG(fn func(context.Context)) {
	if fn == nil {
		return
	}
	a.bgMu.Lock()
	if a.bgClosed {
		a.bgMu.Unlock()
		return
	}
	ctx := a.bgCtx
	if ctx == nil {
		ctx = context.Background()
	}
	a.bgWG.Add(1)
	a.bgMu.Unlock()
	go func() {
		defer a.bgWG.Done()
		fn(ctx)
	}()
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
	caps := terminal.DetectCurrentIconCapabilities()
	a.ascii = config.ResolveActivityIcons(fresh.ActivityIcons, caps) == "ascii"
	a.setMouseCapture(fresh.MouseCapture)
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
	caps := terminal.DetectCurrentIconCapabilities()
	a.ascii = config.ResolveActivityIcons(mode, caps) == "ascii"
	a.mgr.UpdateConfig(a.cfg)
	return nil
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

func (a *App) persistDesktopNotifications(mode string) error {
	if !config.ValidDesktopNotificationMode(mode) {
		return config.SaveDesktopNotifications("", mode)
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if a.cfg.FilePath != "" {
		if err := config.SaveDesktopNotifications(a.cfg.FilePath, mode); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.DesktopNotifications = mode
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
			a.rawScreen.EnableMouse(defaultMouseFlags)
		} else {
			a.rawScreen.DisableMouse()
		}
	}
}

func (a *App) setClientFocused(focused bool) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.focused = focused
			return
		}
	}
	a.termFocused = focused
}

func (a *App) isTerminalFocused() bool {
	if a.mirror != nil {
		if a.mirror.count() == 0 {
			return false
		}
		for _, c := range a.mirror.clients {
			if c.focused {
				return true
			}
		}
		return false
	}
	return a.termFocused
}

func (a *App) hasActiveSpinner() bool {
	if a.mgr != nil && a.mgr.GlobalStats().RunningAgents > 0 {
		return true
	}
	if a.hasLoadingPR() || a.hasRefreshingDiff() || a.hasLoadingFiles() || a.hasLoadingConfig() || a.hasPulsingAttention() {
		return true
	}
	if a.modal != nil && a.modal.Loading {
		return true
	}
	if a.mgr != nil {
		for _, ws := range a.mgr.Workspaces() {
			if ws != nil && ws.Review != nil && ws.Review.Reloading() {
				return true
			}
		}
	}
	return false
}

func stopTimerClean(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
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
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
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

func (a *App) termView(paneID int) *termPaneView {
	if a.termViews == nil {
		a.termViews = map[int]*termPaneView{}
	}
	v, ok := a.termViews[paneID]
	if !ok {
		v = &termPaneView{}
		a.termViews[paneID] = v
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
	defer a.Close()
	if a.rawScreen == nil {
		scr, err := tcell.NewScreen()
		if err != nil {
			return err
		}
		if err := scr.Init(); err != nil {
			return err
		}
		if a.cfg.MouseCapture {
			scr.EnableMouse(defaultMouseFlags)
		}
		scr.EnablePaste()
		scr.EnableFocus()
		a.rawScreen = scr
		a.screen = scr
		defer scr.Fini()
	}

	evCh := make(chan tcell.Event, 64)
	stopPoll := make(chan struct{})
	go pollScreenEvents(a.rawScreen, evCh, stopPoll)
	defer close(stopPoll)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := reloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}

	frameTimer := time.NewTimer(time.Hour)
	stopTimerClean(frameTimer)
	defer frameTimer.Stop()
	framePending := false
	frameDeadline := time.Time{}
	lastDraw := time.Time{}

	animTimer := time.NewTimer(time.Hour)
	stopTimerClean(animTimer)
	defer animTimer.Stop()
	animArmed := false

	toastTimer := time.NewTimer(time.Hour)
	stopTimerClean(toastTimer)
	defer toastTimer.Stop()
	toastArmed := false
	toastDeadline := time.Time{}

	syncTimers := func() {
		if a.hasActiveSpinner() {
			if !animArmed {
				animTimer.Reset(80 * time.Millisecond)
				animArmed = true
			}
		} else if animArmed {
			stopTimerClean(animTimer)
			animArmed = false
		}
		if a.toast != "" && !a.toastUntil.IsZero() {
			if !toastArmed || !toastDeadline.Equal(a.toastUntil) {
				stopTimerClean(toastTimer)
				wait := time.Until(a.toastUntil)
				if wait < time.Millisecond {
					wait = time.Millisecond
				}
				toastTimer.Reset(wait)
				toastArmed = true
				toastDeadline = a.toastUntil
			}
		} else if toastArmed {
			stopTimerClean(toastTimer)
			toastArmed = false
			toastDeadline = time.Time{}
		}
	}
	drawNow := func() {
		if framePending {
			stopTimerClean(frameTimer)
			framePending = false
			frameDeadline = time.Time{}
		}
		select {
		case <-a.notifyCh:
		default:
		}
		a.Draw()
		lastDraw = time.Now()
		syncTimers()
	}
	scheduleDraw := func(minInterval time.Duration) {
		wait := minInterval - time.Since(lastDraw)
		if wait <= 0 {
			drawNow()
			return
		}
		target := time.Now().Add(wait)
		if !framePending || target.Before(frameDeadline) {
			stopTimerClean(frameTimer)
			frameTimer.Reset(wait)
			framePending = true
			frameDeadline = target
		}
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
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load(); n++ {
				select {
				case nextFn := <-a.postCh:
					nextFn()
				default:
					n = maxEventBatchDrain
				}
			}
			if !a.quitFlag.Load() {
				scheduleDraw(inputFrameMinInterval)
			}
		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			sawResize := false
			if _, isResize := ev.(*tcell.EventResize); isResize {
				sawResize = true
			}
			dirty := a.HandleEvent(ev)
			closed := false
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load(); n++ {
				select {
				case nextEv, ok := <-evCh:
					if !ok {
						closed = true
						n = maxEventBatchDrain
						break
					}
					if _, isResize := nextEv.(*tcell.EventResize); isResize {
						sawResize = true
					}
					if a.HandleEvent(nextEv) {
						dirty = true
					}
				default:
					n = maxEventBatchDrain
				}
			}
			if closed {
				return nil
			}
			if sawResize {
				drawNow()
			} else if dirty {
				scheduleDraw(inputFrameMinInterval)
			}
		case <-a.notifyCh:
			scheduleDraw(notifyFrameMinInterval)
		case <-frameTimer.C:
			framePending = false
			frameDeadline = time.Time{}
			drawNow()
		case <-toastTimer.C:
			toastArmed = false
			toastDeadline = time.Time{}
			if a.toast != "" && !time.Now().Before(a.toastUntil) {
				a.toast = ""
				drawNow()
			} else {
				syncTimers()
			}
		case <-animTimer.C:
			animArmed = false
			if a.hasActiveSpinner() {
				a.animFrame++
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
	defer a.Close()
	a.mirror = newMirrorScreen()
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
		if a.cfg.MouseCapture {
			conn.Screen.EnableMouse(defaultMouseFlags)
		}
		conn.Screen.EnablePaste()
		conn.Screen.EnableFocus()

		a.nextClientID++
		c := &attachedClient{
			id:          a.nextClientID,
			screen:      conn.Screen,
			remoteTTY:   conn.RemoteTTY,
			colorTTY:    conn.ColorTTY,
			clientEnv:   conn.ClientEnv,
			multiplexer: clipboard.ParseMultiplexer(conn.Multiplexer),
			focused:     true,
			stopPoll:    make(chan struct{}),
			pollDone:    make(chan struct{}),
		}
		a.mirror.add(c)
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

	frameTimer := time.NewTimer(time.Hour)
	stopTimerClean(frameTimer)
	defer frameTimer.Stop()
	framePending := false
	frameDeadline := time.Time{}
	lastDraw := time.Time{}

	animTimer := time.NewTimer(time.Hour)
	stopTimerClean(animTimer)
	defer animTimer.Stop()
	animArmed := false

	toastTimer := time.NewTimer(time.Hour)
	stopTimerClean(toastTimer)
	defer toastTimer.Stop()
	toastArmed := false
	toastDeadline := time.Time{}

	defer detachAllClients(daemon.DetachShutdown)

	syncTimers := func() {
		if a.screen == nil {
			if animArmed {
				stopTimerClean(animTimer)
				animArmed = false
			}
			if toastArmed {
				stopTimerClean(toastTimer)
				toastArmed = false
				toastDeadline = time.Time{}
			}
			return
		}
		if a.hasActiveSpinner() {
			if !animArmed {
				animTimer.Reset(100 * time.Millisecond)
				animArmed = true
			}
		} else if animArmed {
			stopTimerClean(animTimer)
			animArmed = false
		}
		if a.toast != "" && !a.toastUntil.IsZero() {
			if !toastArmed || !toastDeadline.Equal(a.toastUntil) {
				stopTimerClean(toastTimer)
				wait := time.Until(a.toastUntil)
				if wait < time.Millisecond {
					wait = time.Millisecond
				}
				toastTimer.Reset(wait)
				toastArmed = true
				toastDeadline = a.toastUntil
			}
		} else if toastArmed {
			stopTimerClean(toastTimer)
			toastArmed = false
			toastDeadline = time.Time{}
		}
	}
	var drawNow func()
	drawNow = func() {
		if framePending {
			stopTimerClean(frameTimer)
			framePending = false
			frameDeadline = time.Time{}
		}
		select {
		case <-a.notifyCh:
		default:
		}
		a.Draw()
		lastDraw = time.Now()
		// Prune any client whose socket failed or timed out during Show(),
		// then re-render once if remaining clients expanded to a new viewport.
		if dead := a.mirror.disconnectedIDs(); len(dead) > 0 {
			for _, id := range dead {
				detachClient(id, daemon.DetachDisconnect)
			}
			if a.screen != nil {
				a.Draw()
				lastDraw = time.Now()
			}
		}
		syncTimers()
	}
	scheduleDraw := func(minInterval time.Duration) {
		if a.screen == nil {
			return
		}
		wait := minInterval - time.Since(lastDraw)
		if wait <= 0 {
			drawNow()
			return
		}
		target := time.Now().Add(wait)
		if !framePending || target.Before(frameDeadline) {
			stopTimerClean(frameTimer)
			frameTimer.Reset(wait)
			framePending = true
			frameDeadline = target
		}
	}

	processClientEvent := func(ce clientEvent) (dirty, immediate bool) {
		c := a.mirror.find(ce.clientID)
		if c == nil {
			return false, false
		}
		if ce.closed {
			detachClient(ce.clientID, daemon.DetachDisconnect)
			return a.screen != nil, a.screen != nil
		}
		if _, isResize := ce.ev.(*tcell.EventResize); isResize {
			c.screen.Sync()
			a.mirror.recomputeSize()
			return true, true
		}
		a.activeClientID = ce.clientID
		evDirty := a.HandleEvent(ce.ev)
		a.activeClientID = 0
		if a.quitFlag.Load() {
			return false, false
		}
		if a.detachReq {
			a.detachReq = false
			detachClient(ce.clientID, daemon.DetachBackground)
			return a.screen != nil, a.screen != nil
		}
		return evDirty, false
	}

	for !a.quitFlag.Load() {
		select {
		case <-ctx.Done():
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
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load(); n++ {
				select {
				case nextFn := <-a.postCh:
					nextFn()
				default:
					n = maxEventBatchDrain
				}
			}
			if !a.quitFlag.Load() {
				scheduleDraw(inputFrameMinInterval)
			}
		case ce := <-clientEvCh:
			dirty, immediate := processClientEvent(ce)
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load(); n++ {
				select {
				case nextCE := <-clientEvCh:
					d, imm := processClientEvent(nextCE)
					if d {
						dirty = true
					}
					if imm {
						immediate = true
					}
				default:
					n = maxEventBatchDrain
				}
			}
			if a.quitFlag.Load() || a.screen == nil {
				continue
			}
			if immediate {
				drawNow()
			} else if dirty {
				scheduleDraw(inputFrameMinInterval)
			}
		case <-a.notifyCh:
			a.updateDaemonState(a.mirror.count())
			scheduleDraw(notifyFrameMinInterval)
		case <-frameTimer.C:
			framePending = false
			frameDeadline = time.Time{}
			a.updateDaemonState(a.mirror.count())
			drawNow()
		case <-toastTimer.C:
			toastArmed = false
			toastDeadline = time.Time{}
			if a.screen == nil {
				continue
			}
			if a.toast != "" && !time.Now().Before(a.toastUntil) {
				a.toast = ""
				drawNow()
			} else {
				syncTimers()
			}
		case <-animTimer.C:
			animArmed = false
			if a.screen == nil {
				continue
			}
			if a.hasActiveSpinner() {
				a.animFrame++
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
	if a.screen == nil {
		return
	}
	if a.mirror != nil {
		a.mirror.setTheme(a.styles.Surface, a.styles.Border, a.styles.Surface.Foreground(a.palette.Muted), a.ascii)
	}
	a.syncInboxNotice()
	a.reconcileFocus()
	a.syncPaneAttention()
	w, h := a.screen.Size()
	a.clicks = a.clicks[:0]
	a.screen.Fill(' ', a.styles.Base)
	a.screen.HideCursor()
	a.screen.SetCursorStyle(tcell.CursorStyleDefault, a.defaultCursorColor())

	if w < 28 || h < 8 {
		msg := "◆ dodo — enlarge terminal"
		if a.ascii {
			msg = "* dodo -- enlarge terminal"
		}
		a.put(1, 0, max(0, w-2), msg, a.styles.Accent.Bold(true))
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

	if a.modal != nil {
		a.drawModal(w, h)
	}

	a.screen.Show()
	a.pruneClosedPaneViews()
}

// pruneClosedPaneViews drops cached view state for panes that no longer exist
// in any workspace so long-running daemons do not retain stale transcript caches.
func (a *App) pruneClosedPaneViews() {
	if len(a.agentViews)+len(a.termViews)+len(a.diffViews)+len(a.filesViews)+len(a.configViews)+len(a.inboxViews)+len(a.prStates)+len(a.attention.lastState) == 0 {
		return
	}
	live := make(map[int]struct{})
	liveRoots := make(map[string]struct{})
	for _, ws := range a.mgr.Workspaces() {
		if ws.Root != "" {
			liveRoots[ws.Root] = struct{}{}
		}
		for id := range ws.Panes {
			live[id] = struct{}{}
		}
	}
	for id := range a.agentViews {
		if _, ok := live[id]; !ok {
			delete(a.agentViews, id)
		}
	}
	for id := range a.termViews {
		if _, ok := live[id]; !ok {
			delete(a.termViews, id)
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
	for root := range a.prStates {
		if _, ok := liveRoots[root]; !ok {
			delete(a.prStates, root)
		}
	}
	a.attention.prune(live)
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
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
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
		a.clicks = append(a.clicks, clickTarget{rect: r, fn: fn})
	}
}

func (a *App) drawCanvas() {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil || ws.Layout == nil {
		return
	}
	rects, divs := ws.Layout.Layout(a.canvasRect, ws.ZoomedPaneID)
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
		focused := ws.ActivePaneID == id && a.focus != FocusSidebar && a.modal == nil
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
