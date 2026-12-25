package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
)

func (a *App) drainPendingClipboard() {
	a.pendingClipMu.Lock()
	if !a.hasPendingClip {
		a.pendingClipMu.Unlock()
		return
	}
	text := a.pendingClipText
	a.pendingClipText = ""
	a.hasPendingClip = false
	a.pendingClipMu.Unlock()
	if text != "" {
		a.HandleTerminalClipboard(text)
	}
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

// PostNonBlocking enqueues fn on the UI event loop without blocking if the
// queue is full or the app is shutting down.
func (a *App) PostNonBlocking(fn func()) bool {
	if fn == nil {
		return false
	}
	select {
	case <-a.quitCh:
		return false
	default:
	}
	select {
	case a.postCh <- fn:
		return true
	case <-a.quitCh:
		return false
	default:
		return false
	}
}

// LastSessionExitError returns any final session save or clear failure observed
// when the daemon/TUI shut down, including path and recovery hint.
func (a *App) LastSessionExitError() *core.SessionExitError {
	if a == nil {
		return nil
	}
	if err := a.lastSessionExitErr.Load(); err != nil {
		return err
	}
	if a.host != nil {
		return a.host.LastSessionExitError()
	}
	return nil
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

func (a *App) resumeSessionAutoSave() {
	a.pauseSessionAutoSave = false
	if a.sessionSaver != nil {
		a.sessionSaver.SetPaused(false)
	}
	if a.host != nil {
		if hs := a.host.SessionAutoSaver(); hs != nil {
			hs.SetPaused(false)
		}
	}
}

func (a *App) saveSessionSnapshotNow() {
	sp := a.sessionPort()
	if sp == nil {
		return
	}
	a.syncSavedUIState()
	path, snap, err := sp.Save("", a.uiStateSnapshot())
	if err != nil {
		a.Toast("Save session failed: " + err.Error())
		return
	}
	_, _, _ = sp.Dispose("resume_autosave")
	a.resumeSessionAutoSave()
	a.Toast(fmt.Sprintf("Saved session (%d workspace(s)) -> %s", len(snap.Workspaces), filepath.Base(path)))
}

func (a *App) restoreSessionSnapshotNow() {
	sp := a.sessionPort()
	if sp == nil {
		return
	}
	snap, meta, err := sp.LoadWithMigration("", false)
	if err != nil {
		_, disposals, _, _ := sp.LastRestoreState()
		a.Toast("Restore session failed: " + err.Error())
		if len(disposals) > 0 {
			a.modalCtrl.openRestoreReportModal(sp.LastRestoreReport(), disposals, err.Error())
		}
		return
	}
	res, err := sp.Restore(context.Background(), snap)
	if err != nil {
		disposals := []string{
			"Keep snapshot intact (auto-save paused)",
			"Retry restore after fixing missing workspace/layout",
			"Start fresh with --no-session",
		}
		_, _, _ = sp.Dispose("keep")
		a.Toast("Restore session failed: " + err.Error())
		a.modalCtrl.openRestoreReportModal(sp.LastRestoreReport(), disposals, err.Error())
		return
	}
	res.Report.MigratedFrom = meta.MigratedFrom
	res.Report.MigrationBackup = meta.MigrationBackup
	sp.RecordRestoreReport(&res.Report)
	a.resumeSessionAutoSave()
	if res.SidebarOpen != nil {
		a.sidebarOpen = *res.SidebarOpen
	}
	if res.SidebarWidth > 0 {
		a.sidebarWidth = res.SidebarWidth
	}
	a.syncSavedUIState()
	a.SyncFocusWithActivePane()
	msg := fmt.Sprintf("Restored %d workspace(s), %d tab(s), %d pane(s)", res.Workspaces, res.Tabs, res.Panes)
	if meta.MigratedFrom > 0 && meta.MigrationBackup != "" {
		msg += fmt.Sprintf(" · upgraded v%d (backup: %s)", meta.MigratedFrom, filepath.Base(meta.MigrationBackup))
	}
	a.Toast(msg)
	if res.Report.Failed > 0 || res.Report.NeedsVerifyWorkers > 0 {
		a.modalCtrl.openRestoreReportModal(&res.Report, nil, msg)
	}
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
	if n := len(a.toastHistory); n > 0 {
		last := &a.toastHistory[n-1]
		if last.Text == msg && last.Level == level && at.Sub(last.At) < time.Second {
			last.At = at
			return
		}
	}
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

func (a *App) ToastInfo(msg string) { a.ToastWithLevel(ToastInfo, msg, 3*time.Second) }

func (a *App) ToastSuccess(msg string) { a.ToastWithLevel(ToastSuccess, msg, 3*time.Second) }

func (a *App) ToastWarn(msg string) { a.ToastWithLevel(ToastWarn, msg, 4*time.Second) }

func (a *App) ToastError(msg string) { a.ToastWithLevel(ToastError, msg, 5*time.Second) }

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
				a.copyToClipboard(txt, "notification")
			},
		})
	}
	a.modalCtrl.openModal(&Modal{
		Title:       "Notification & Toast History",
		Placeholder: "Filter notifications" + a.ellipsis(),
		Hint:        "Enter copies entry" + a.dotSep() + "Esc closes",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

// RequestQuit stops the main event loop and cancels in-flight UI background tasks.
// Explicit quit marks the saved workbench session snapshot for cleanup unless
// RequestQuitPreservingSnapshot (or a keep-session shutdown RPC) was invoked.
func (a *App) RequestQuit() {
	if !a.preserveSnapshotOnExit.Load() {
		a.clearSnapshotOnExit.Store(true)
	}
	if a.host != nil {
		a.host.SetClearSnapshotOnExit()
	}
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

// RequestQuitPreservingSnapshot requests shutdown while keeping/flushing the
// saved workbench session snapshot (used for SIGTERM/SIGINT and keep-session restarts).
func (a *App) RequestQuitPreservingSnapshot() {
	a.preserveSnapshotOnExit.Store(true)
	a.clearSnapshotOnExit.Store(false)
	if a.host != nil {
		a.host.SetPreserveSnapshotOnExit()
	}
	a.RequestQuit()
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

func (a *App) activeWorkspaceRoot() string {
	q := wsListPort(a)
	if q == nil {
		return ""
	}
	if vs := a.currentView(); vs.WSID > 0 {
		if root := q.BranchSummary(vs.WSID).Root; root != "" {
			return root
		}
	}
	if root := q.BranchSummary(0).Root; root != "" {
		return root
	}
	return q.Root()
}

func (a *App) startConfigWatcher() *config.ConfigWatcher {
	if a.cfg.FilePath == "" {
		return nil
	}
	if a.host != nil {
		w := a.host.StartConfigWatcher(a.activeWorkspaceRoot())
		a.settingsCtrl.cfgWatcher = w
		return w
	}
	w, err := config.NewConfigWatcher(config.LoadOptions{
		GlobalPath:    a.cfg.FilePath,
		WorkspaceRoot: a.activeWorkspaceRoot(),
	})
	if err != nil {
		return nil
	}
	a.settingsCtrl.cfgWatcher = w
	return w
}

func (a *App) handleConfigWatchEvent(ev config.WatchEvent) {
	if ev.Err != nil {
		a.settingsCtrl.configWatchErr = ev.Err.Error()
		a.settingsCtrl.configWatchErrPath = ev.ChangedPath
		a.Toast("Config error (keeping last valid config): " + ev.Err.Error())
		return
	}
	a.settingsCtrl.configWatchErr = ""
	a.settingsCtrl.configWatchErrPath = ""
	invalidKeys := a.applyLoadedConfig(ev.Config, false)
	if len(ev.Config.LoadWarnings) == 0 && len(invalidKeys) == 0 {
		a.Toast("Config auto-reloaded")
	}
}

func (a *App) markConfigSelfWrite() {
	if a.settingsCtrl.cfgWatcher != nil {
		a.settingsCtrl.cfgWatcher.MarkSelfWrite()
	}
}

func (a *App) notifyConfigChanged(path string) {
	a.markConfigSelfWrite()
	if path == "" {
		return
	}
	excludeID := ""
	if a.daemon != nil {
		excludeID = a.daemon.ID()
	}
	go func(p, ex string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		daemon.NotifyConfigChanged(ctx, p, ex)
	}(path, excludeID)
}

// reloadAfterGlobalSave reloads effective layered config (global + project + env + secrets)
// right after an in-process global save so Config.Sources, project overrides, and backend
// secrets stay synchronized without overwriting the caller's toast or disrupting test flags.
func (a *App) reloadAfterGlobalSave() bool {
	if a.cfg.FilePath == "" {
		return false
	}
	fresh, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    a.cfg.FilePath,
		WorkspaceRoot: a.activeWorkspaceRoot(),
	})
	if err != nil {
		return false
	}
	prevIcons := a.cfg.ActivityIcons
	prevASCII := a.ascii
	a.settingsCtrl.configWatchErr = ""
	a.settingsCtrl.configWatchErrPath = ""
	_ = a.applyLoadedConfigQuiet(fresh, false)
	if fresh.ActivityIcons == prevIcons {
		a.ascii = prevASCII
	}
	return true
}

func (a *App) applyLoadedConfigQuiet(fresh config.Config, forceMCPReconcile bool) []string {
	a.cfg = fresh
	a.themePreviewing = false
	for _, v := range a.settingsCtrl.views {
		if v != nil {
			v.themePreviewActive = false
			v.themePresets = nil
		}
	}
	if fresh.Theme.IsAuto() || strings.EqualFold(fresh.Theme.Name, "terminal-default") {
		a.requestTerminalColorProbe()
	}
	a.terminalColors, a.terminalScheme, a.noColor, a.lowColor = a.readTerminalEnvironment()
	a.palette, a.styles = buildThemeWithOptions(fresh.Theme, a.themeBuildOpts())
	invalidKeys := a.rebuildKeybindings()
	a.syncEffectiveASCII()
	a.setMouseCapture(fresh.MouseCapture)
	if a.mirror != nil {
		a.mirror.setPolicy(fresh.WindowSizePolicy)
	}
	split := fresh.AgentReview.EffectiveViewMode() == "split"
	for _, dv := range a.diffCtrl.views {
		if dv != nil {
			dv.sideBySide = split
		}
	}
	a.settingsCtrl.invalidateConfigMCPCache()
	if rc := a.runtimeCfgPort(); rc != nil {
		tc := a.paletteToTerminalColors()
		if forceMCPReconcile {
			rc.ReloadConfigWithTerminalColors(fresh, tc)
		} else {
			rc.UpdateConfigWithTerminalColors(fresh, tc)
		}
	}
	a.cfgRevision++
	if a.themeCache != nil {
		clear(a.themeCache)
	}
	for _, cv := range a.settingsCtrl.views {
		if cv != nil {
			cv.wsMCPDone = false
			cv.secPermDone = false
			cv.trustCacheKey = ""
			cv.modCountKey = ""
			cv.searchableKey = ""
			cv.themePresets = nil
			a.settingsCtrl.refreshConfigHarnessesAsync(cv)
			if cv.skillsDone {
				a.settingsCtrl.refreshConfigSkills(cv)
			}
		}
	}
	return invalidKeys
}

// SetTheme applies a theme preset live and optionally persists it to config.json.
func (a *App) SetTheme(name string, persist bool) {
	preset, ok := config.FindThemeInConfig(a.cfg.FilePath, name)
	if !ok {
		return
	}
	if persist && a.cfg.FilePath != "" {
		if err := config.SaveTheme(a.cfg.FilePath, name); err != nil {
			a.Toast("Theme save failed: " + err.Error())
			return
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.themePreviewing = false
	a.cfg.Theme = a.mergedThemeCandidate(preset)
	a.cfgRevision++
	if a.cfg.Theme.IsAuto() || strings.EqualFold(name, "terminal-default") {
		a.requestTerminalColorProbe()
		a.terminalColors, a.terminalScheme, a.noColor, a.lowColor = a.readTerminalEnvironment()
	}
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if rc := a.runtimeCfgPort(); rc != nil {
		rc.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
	label := preset.Label
	if a.cfg.Theme.IsAuto() && a.palette.ResolvedName != "" {
		label = fmt.Sprintf("%s (%s)", preset.Label, a.palette.ResolvedName)
	}
	a.Toast("Theme: " + label)
}

// reloadConfig reloads layered global + project config + secrets from disk and applies them live.
func (a *App) reloadConfig(announce bool) {
	if a.cfg.FilePath == "" {
		if announce {
			a.Toast("No config file path configured")
		}
		return
	}
	if a.host != nil {
		a.host.ReloadConfig(a.activeWorkspaceRoot(), announce)
		return
	}
	config.InvalidateExternalThemeCache()
	fresh, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    a.cfg.FilePath,
		WorkspaceRoot: a.activeWorkspaceRoot(),
	})
	if err != nil {
		a.settingsCtrl.configWatchErr = err.Error()
		a.settingsCtrl.configWatchErrPath = a.cfg.FilePath
		a.Toast("Reload config failed: " + err.Error())
		return
	}
	a.settingsCtrl.configWatchErr = ""
	a.settingsCtrl.configWatchErrPath = ""
	a.applyLoadedConfig(fresh, announce)
}

func (a *App) applyLoadedConfig(fresh config.Config, announce bool) []string {
	invalidKeys := a.applyLoadedConfigQuiet(fresh, true)
	if len(fresh.LoadWarnings) > 0 {
		a.Toast("Config reloaded (warning: " + fresh.LoadWarnings[0] + ")")
	} else if len(invalidKeys) > 0 {
		a.Toast("Config reloaded (ignored invalid keybinding: " + invalidKeys[0] + ")")
	} else if announce {
		a.Toast("Config reloaded")
	}
	return invalidKeys
}

// persistNativeConfig atomically updates the global on-disk nativeAgent section
// (running mutate once, validating, and preserving nested JSONC comments), then
// reloads the effective layered config so Sources and project overrides stay accurate.
func (a *App) bumpConfigRevision() {
	a.cfgRevision++
	a.modalCtrl.invalidateHookedToolsCache()
	for _, cv := range a.settingsCtrl.views {
		if cv != nil {
			cv.modCountKey = ""
			cv.searchableKey = ""
			cv.trustCacheKey = ""
		}
	}
}

func (a *App) updateManagerConfig() {
	a.bumpConfigRevision()
	if rc := a.runtimeCfgPort(); rc != nil {
		rc.UpdateConfig(a.cfg)
	}
}

func (a *App) persistNativeConfig(mutate func(na *config.NativeAgentConfig) error) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			candidate := config.CloneNativeAgentConfig(a.cfg.NativeAgent)
			if err := mutate(&candidate); err == nil {
				a.cfg.NativeAgent = candidate
				a.updateManagerConfig()
			}
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	candidate := config.CloneNativeAgentConfig(a.cfg.NativeAgent)
	if err := mutate(&candidate); err != nil {
		return err
	}
	if err := config.ValidateNativeAgent(candidate); err != nil {
		return err
	}
	a.cfg.NativeAgent = candidate
	a.updateManagerConfig()
	return nil
}
