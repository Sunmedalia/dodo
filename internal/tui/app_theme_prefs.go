package tui

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/server"
	"github.com/gdamore/tcell/v3"
)

func (a *App) persistSecretBackend(backend string) error {
	norm := strings.ToLower(strings.TrimSpace(backend))
	if a.cfg.FilePath != "" {
		if err := config.SaveSecretBackend(a.cfg.FilePath, norm); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.cfg.SecretBackend = norm
			store, openWarns := config.OpenSecretStore(a.cfg.FilePath, norm)
			if bundle, loadWarns, err := store.Load(); err == nil {
				a.cfg.AgentSecrets = bundle.Providers
				a.cfg.AgentMCPSecrets = bundle.MCPSecrets
				a.cfg.LoadWarnings = append(a.cfg.LoadWarnings, append(openWarns, loadWarns...)...)
			}
			a.updateManagerConfig()
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	a.cfg.SecretBackend = norm
	a.updateManagerConfig()
	return nil
}

func (a *App) persistThemeColorOverride(field, val string) error {
	f := strings.ToLower(strings.TrimSpace(field))
	v := strings.TrimSpace(val)
	if a.cfg.FilePath != "" {
		if err := config.SaveThemeColorOverride(a.cfg.FilePath, f, v); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.applyThemeColorOverrideMemory(f, v)
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	if v != "" && f != "syntax" && !config.ValidHexColor(v) {
		return config.SaveThemeColorOverride("", f, v)
	}
	a.applyThemeColorOverrideMemory(f, v)
	return nil
}

func (a *App) applyThemeColorOverrideMemory(field, val string) {
	preset := a.cfg.Theme
	if p, ok := config.FindThemeInConfig(a.cfg.FilePath, a.cfg.Theme.Name); ok {
		preset = p.Theme
	}
	switch field {
	case "background":
		if val == "" {
			a.cfg.Theme.Background = preset.Background
		} else {
			a.cfg.Theme.Background = val
		}
	case "foreground":
		if val == "" {
			a.cfg.Theme.Foreground = preset.Foreground
		} else {
			a.cfg.Theme.Foreground = val
		}
	case "accent":
		if val == "" {
			a.cfg.Theme.Accent = preset.Accent
		} else {
			a.cfg.Theme.Accent = val
		}
	case "syntax":
		if val == "" {
			a.cfg.Theme.Syntax = preset.Syntax
		} else {
			a.cfg.Theme.Syntax = val
		}
	}
	a.cfgRevision++
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if rc := a.runtimeCfgPort(); rc != nil {
		rc.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
}

func (a *App) resetThemeOverrides() error {
	if a.cfg.FilePath != "" {
		if err := config.ResetThemeOverrides(a.cfg.FilePath); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	if preset, ok := config.FindThemeInConfig(a.cfg.FilePath, a.cfg.Theme.Name); ok {
		a.cfg.Theme = preset.Theme.Clone()
	} else {
		a.cfg.Theme.Overrides = nil
	}
	a.cfgRevision++
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if rc := a.runtimeCfgPort(); rc != nil {
		rc.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
	return nil
}

func (a *App) resetSettingPath(keyPath []string) error {
	if a.cfg.FilePath == "" {
		return nil
	}
	if err := config.DeleteSettingPath(a.cfg.FilePath, keyPath); err != nil {
		return err
	}
	a.markConfigSelfWrite()
	a.notifyConfigChanged(a.cfg.FilePath)
	a.reloadConfig(false)
	return nil
}

// SyncFocusWithActivePane aligns a.focus with the active pane's kind whenever
// navigation/switching changes the active pane.
func (a *App) SyncFocusWithActivePane() {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	if !a.viewOverride {
		if root := workspaceRootOf(a, ws); root != a.settingsCtrl.lastWatchedWorkspaceRoot {
			prevRoot := a.settingsCtrl.lastWatchedWorkspaceRoot
			a.settingsCtrl.lastWatchedWorkspaceRoot = root
			if a.settingsCtrl.cfgWatcher != nil {
				a.settingsCtrl.cfgWatcher.SetWorkspaceRoot(root)
			}
			for _, cv := range a.settingsCtrl.views {
				if cv != nil {
					cv.wsMCPDone = false
					cv.trustCacheKey = ""
				}
			}
			if prevRoot != "" && a.cfg.FilePath != "" {
				a.reloadConfig(false)
			}
		}
	}
	if vs.ActivePane == nil {
		return
	}
	if sum, ok := paneQueryPort(a).PaneSummary(vs.ActivePaneID); ok {
		if ctrl := a.paneController(sum.Kind); ctrl != nil {
			a.focus = ctrl.DefaultFocus()
		}
	} else if ctrl := a.paneController(a.paneDesc(vs.ActivePane).Kind); ctrl != nil {
		a.focus = ctrl.DefaultFocus()
	}
	a.termUI.syncTerminalFocus()
}

func (a *App) agentView(paneID int) *agentPaneView {
	v, ok := a.agentCtrl.views[paneID]
	if !ok {
		v = newAgentPaneView()
		if a.composerCtrl.history != nil {
			v.history = a.composerCtrl.history.TextsForWorkspace(a.activeWorkspaceRoot())
		}
		a.agentCtrl.views[paneID] = v
	}
	return v
}

func (a *App) diffView(paneID int) *diffPaneView {
	v, ok := a.diffCtrl.views[paneID]
	if !ok {
		v = &diffPaneView{
			sideBySide: a.cfg.AgentReview.EffectiveViewMode() == "split",
		}
		a.diffCtrl.views[paneID] = v
	}
	return v
}

func (a *App) filesView(paneID int) *filesPaneView {
	v, ok := a.filesCtrl.views[paneID]
	if !ok {
		v = newFilesPaneView()
		a.filesCtrl.views[paneID] = v
	}
	return v
}

func (a *App) inboxView(paneID int) *inboxPaneView {
	v, ok := a.inboxCtrl.views[paneID]
	if !ok {
		v = &inboxPaneView{}
		a.inboxCtrl.views[paneID] = v
	}
	return v
}

// Run runs the foreground interactive TUI loop until the user quits.
func (a *App) Run(ctx context.Context) error {
	defer a.Close()
	defer func() {
		if a.colorSource != nil {
			a.colorSource.SetOnChange(nil)
		}
	}()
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
		a.screen = newStandaloneScreen(scr)
		defer scr.Fini()
	}

	if hl := a.hostLifePort(); hl != nil {
		hl.SetReadyTabHandler(a.signalTerminalDataReady)
		defer hl.SetReadyTabHandler(nil)
	}

	evCh := make(chan tcell.Event, 64)
	stopPoll := make(chan struct{})
	go pollScreenEvents(a.rawScreen, evCh, stopPoll)
	defer close(stopPoll)

	a.hostLifePort().SetUIAttached(true)
	defer a.hostLifePort().SetUIAttached(false)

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
	var lastInput time.Time

	animTimer := time.NewTimer(time.Hour)
	stopTimerClean(animTimer)
	defer animTimer.Stop()
	animArmed := false

	toastTimer := time.NewTimer(time.Hour)
	stopTimerClean(toastTimer)
	defer toastTimer.Stop()
	toastArmed := false
	toastDeadline := time.Time{}

	drainTimer := time.NewTimer(time.Hour)
	stopTimerClean(drainTimer)
	defer drainTimer.Stop()
	drainArmed := false
	drainTerminals := func() {
		if a.termCtrlPort() == nil {
			return
		}
		if a.drainReadyTabs() {
			if !drainArmed {
				drainTimer.Reset(4 * time.Millisecond)
				drainArmed = true
			}
		}
	}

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
		if dl := a.nextNoticeDeadline(); !dl.IsZero() {
			if !toastArmed || !toastDeadline.Equal(dl) {
				stopTimerClean(toastTimer)
				wait := time.Until(dl)
				if wait < time.Millisecond {
					wait = time.Millisecond
				}
				toastTimer.Reset(wait)
				toastArmed = true
				toastDeadline = dl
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
		select {
		case <-a.termNotifyCh:
		default:
		}
		a.Draw()
		lastDraw = time.Now()
		if a.moreTermOutput && !framePending {
			frameTimer.Reset(inputFrameMinInterval)
			framePending = true
			frameDeadline = time.Now().Add(inputFrameMinInterval)
		}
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

	cfgWatcher := a.startConfigWatcher()
	var watchCh <-chan config.WatchEvent
	if cfgWatcher != nil {
		defer cfgWatcher.Close()
		watchCh = cfgWatcher.Events()
	}

	a.loopRunning.Store(true)
	defer a.loopRunning.Store(false)

	// tcell can queue an initial resize for the dimensions already painted.
	// Avoid a second full-screen write that can block the first keystroke.
	initialW, initialH := a.screen.Size()
	firstResize := true
	if ctx.Err() == nil && !a.headless && a.shouldPromptUserName() {
		a.openUserNamePromptModal(true)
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
		case wev, ok := <-watchCh:
			if !ok {
				watchCh = nil
				continue
			}
			a.handleConfigWatchEvent(wev)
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
		case <-a.clipReadyCh:
			a.drainPendingClipboard()
			scheduleDraw(notifyFrameMinInterval)
		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			_, sawResize := ev.(*tcell.EventResize)
			if sawResize && firstResize {
				firstResize = false
				if w, h := a.screen.Size(); w == initialW && h == initialH {
					continue
				}
			}
			batchStart := time.Now()
			dirty := !sawResize && a.HandleEvent(ev)
			closed := false
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load() && time.Since(batchStart) < 2*time.Millisecond; n++ {
				select {
				case nextEv, ok := <-evCh:
					if !ok {
						closed = true
						n = maxEventBatchDrain
						break
					}
					if _, isResize := nextEv.(*tcell.EventResize); isResize {
						sawResize = true
						continue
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
				firstResize = false
				a.screen.Sync()
				drawNow()
			} else if dirty {
				lastInput = batchStart
				scheduleDraw(keyFrameMinInterval)
			}
		case <-a.termNotifyCh:
			scheduleDraw(terminalFrameInterval(lastInput))
		case <-a.termDataCh:
			drainTerminals()
		case <-drainTimer.C:
			drainArmed = false
			drainTerminals()
		case <-a.notifyCh:
			scheduleDraw(notifyFrameMinInterval)
		case <-frameTimer.C:
			framePending = false
			frameDeadline = time.Time{}
			drawNow()
		case <-toastTimer.C:
			toastArmed = false
			toastDeadline = time.Time{}
			if a.expireNotices(time.Now()) {
				drawNow()
			} else {
				syncTimers()
			}
		case <-animTimer.C:
			animArmed = false
			if a.hasActiveSpinner() {
				a.tickDragAutoScroll()
				a.animFrame++
				drawNow()
			} else {
				syncTimers()
			}
		}
	}
	return nil
}

// daemonUIHooks exposes App presentation callbacks to server.DaemonHost so RPC
// handling, shutdown checks, and auto-saving live in server without duplicating logic.
func (a *App) daemonUIHooks() server.DaemonUIHooks {
	return server.DaemonUIHooks{
		AttachedClients: a.attachedClientCount,
		SyncAttention: func(attachedClients int) (int, int) {
			if attachedClients == 0 {
				a.syncDetachedAttention()
			}
			errs := 0
			for _, st := range a.attention.current {
				if st == AttentionError {
					errs++
				}
			}
			return errs, len(a.attention.unreadDone)
		},
		UIStateSnapshot:   a.uiStateSnapshot,
		OnBeforeFlushSave: a.syncSavedUIState,
		OnSessionSaveError: func(err error) {
			if err == nil {
				return
			}
			a.PostNonBlocking(func() {
				a.Toast("Auto-save session failed: " + err.Error())
			})
		},
		OnSessionExitError: func(err *core.SessionExitError) {
			if err != nil {
				a.lastSessionExitErr.Store(err)
			}
		},
		OnConfigLoaded: func(fresh config.Config, announce bool) {
			a.settingsCtrl.configWatchErr = ""
			a.settingsCtrl.configWatchErrPath = ""
			a.applyLoadedConfig(fresh, announce)
		},
		OnConfigWatchError: func(changedPath string, err error) {
			if err == nil {
				return
			}
			a.settingsCtrl.configWatchErr = err.Error()
			a.settingsCtrl.configWatchErrPath = changedPath
			a.Toast("Reload config failed: " + err.Error())
		},
		OnRequestShutdown: func(keepSession bool) {
			if keepSession {
				a.RequestQuitPreservingSnapshot()
			} else {
				a.RequestQuit()
			}
		},
	}
}

// InstallDaemonHandlers binds control, subscribe, and shutdown RPC handlers plus
// initial daemon state onto a.daemon via core.DaemonHost. Safe to invoke before
// daemon.Server.Start so clients waking from SignalReady never race handler installation.
func (a *App) InstallDaemonHandlers() {
	if a.host == nil {
		return
	}
	a.host.InstallHandlers()
}
