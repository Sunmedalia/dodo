package tui

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/server"
	"dodo/internal/tui/attach"
	"github.com/gdamore/tcell/v3"
)

// RunDaemon runs the workbench attached to a background daemon.Server, supporting
// headless startup, concurrent multi-terminal synchronized attach/detach, and live
// `dodo mux` control RPCs. Any final session save/clear failure on exit is returned
// and preserved on App.LastSessionExitError().
func (a *App) RunDaemon(ctx context.Context) (retErr error) {
	if a.daemon == nil {
		return a.Run(ctx)
	}
	defer a.Close()
	a.mirror = newMirrorScreen()
	a.mirror.setPolicy(a.cfg.WindowSizePolicy)
	a.screen = nil
	a.setAttachedClientCount(0)
	a.loopRunning.Store(true)
	defer a.loopRunning.Store(false)
	if hl := a.hostLifePort(); hl != nil {
		hl.SetReadyTabHandler(a.signalTerminalDataReady)
		defer hl.SetReadyTabHandler(nil)
	}

	a.InstallDaemonHandlers()

	clientEvCh := make(chan clientEvent, 128)

	clearClientDrag := func(id uint64) {
		if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragClientID == id {
			a.dragSidebar = false
			a.dragDivider = nil
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
		}
		if a.dragScrollbar != nil && a.dragScrollbar.clientID == id {
			a.dragScrollbar = nil
		}
		if a.dragTab != nil && a.dragTab.clientID == id {
			a.dragTab = nil
		}
		if a.dragPane != nil && a.dragPane.clientID == id {
			a.dragPane = nil
		}
		if a.ptyMousePaneID != 0 && a.ptyMouseClientID == id {
			a.ptyMousePaneID = 0
			a.ptyMouseClientID = 0
		}
		if (a.sel.pending || a.sel.dragging) && a.sel.clientID == id {
			a.clearSelection()
		}
	}

	syncSurface := func() {
		n := a.mirror.count()
		if n > 0 {
			a.screen = a.mirror
		} else {
			a.screen = nil
		}
		a.hostLifePort().SetUIAttached(n > 0)
		a.setAttachedClientCount(n)
		a.updateDaemonState(n)
	}

	detachClient := func(id uint64, reason string) bool {
		c, _ := a.mirror.remove(id)
		if c == nil {
			return false
		}
		clearClientDrag(id)
		if a.lastActiveClientID == id {
			a.lastActiveClientID = 0
			if len(a.mirror.clients) > 0 {
				a.lastActiveClientID = a.mirror.clients[0].id
			}
		}
		remaining := a.mirror.count()
		msg := a.detachNoticeText(reason, remaining)
		finalizeAttachedClient(c, reason, msg)
		a.syncVisibleViewsToManager()
		a.syncEffectiveASCII()
		syncSurface()
		a.termUI.syncTerminalFocus()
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
		a.dragGroupRailPaneID = 0
		a.dragClientID = 0
		a.dragScrollbar = nil
		a.dragTab = nil
		a.dragPane = nil
		a.lastActiveClientID = 0
		a.ptyMousePaneID = 0
		a.ptyMouseClientID = 0
		a.clearSelection()
		syncSurface()
		a.termUI.syncTerminalFocus()
		if len(all) == 0 {
			return
		}
		msg := a.detachNoticeText(reason, 0)
		exitCode := 0
		if reason == daemon.DetachShutdown && a.LastSessionExitError() != nil {
			exitCode = 1
		}
		var wg sync.WaitGroup
		for _, c := range all {
			wg.Add(1)
			go func(cl *attachedClient) {
				defer wg.Done()
				finalizeAttachedClientWithCode(cl, reason, msg, exitCode)
			}(c)
		}
		wg.Wait()
	}

	attachClient := func(conn attach.AttachConnection) {
		if conn.Screen == nil {
			return
		}
		if len(conn.ToolEnv) > 0 {
			if hl := a.hostLifePort(); hl != nil {
				hl.UpdateClientToolEnv(conn.ToolEnv)
			}
		}
		if a.cfg.MouseCapture && !strings.EqualFold(strings.TrimSpace(conn.ClientEnv["TCELL_MOUSE"]), "disable") {
			conn.Screen.EnableMouse(defaultMouseFlags)
		}
		conn.Screen.EnablePaste()
		conn.Screen.EnableFocus()
		if conn.ColorTTY != nil {
			conn.ColorTTY.SetOnChange(a.Notify)
			conn.ColorTTY.RequestColors()
			conn.ColorTTY.EnableColorSchemeNotifications()
		}

		a.nextClientID++
		c := &attachedClient{
			id:            a.nextClientID,
			projectSwitch: conn.ProjectSwitch,
			screen:        conn.Screen,
			remoteTTY:     conn.RemoteTTY,
			colorTTY:      conn.ColorTTY,
			clientEnv:     conn.ClientEnv,
			iconCaps:      conn.IconCaps,
			multiplexer:   clipboard.ParseMultiplexer(conn.Multiplexer),
			term:          conn.Term,
			colorFGBG:     conn.ColorFGBG,
			noColor:       conn.NoColor,
			isSSH:         conn.SSH,
			focused:       true,
			ascii:         config.ResolveActivityIcons(a.cfg.ActivityIcons, conn.IconCaps) == "ascii",
			stopPoll:      make(chan struct{}),
			pollDone:      make(chan struct{}),
		}
		c.startRenderLoop()
		a.mirror.add(c)
		if c.projectSwitch {
			a.projectsCtrl.refreshProjects(true)
		}
		if a.isIndependentMultiClient() {
			a.restoreProjectView(c, conn)
			a.syncVisibleViewsToManager()
			a.withClientView(c, func() {
				if a.shouldPromptUserName() {
					a.openUserNamePromptModal(true)
				}
			})
		} else if a.shouldPromptUserName() {
			a.openUserNamePromptModal(true)
		}
		a.syncEffectiveASCII()
		a.lastActiveClientID = c.id
		a.refreshTerminalTheme()
		go pollClientEvents(c.id, c.screen, c.remoteTTY, clientEvCh, c.stopPoll, c.pollDone)
		syncSurface()
		a.termUI.syncTerminalFocus()
		if n := a.mirror.count(); n > 1 {
			vw, vh := a.mirror.Size()
			a.Toast(fmt.Sprintf("Terminal attached (%d synced · %dx%d)", n, vw, vh))
		}
		if conn.Notice != "" {
			a.projectsCtrl.toastForClient(c.id, conn.Notice)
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
	defer detachAllClients(daemon.DetachShutdown)

	if a.host == nil && a.mgr != nil {
		a.host = server.NewDaemonHost(server.DaemonHostOptions{
			Manager:                   a.mgr,
			Server:                    a.daemon,
			Config:                    a.cfg,
			SessionAutoSave:           a.sessionAutoSave,
			PauseAutoSaveUntilRestore: a.pauseSessionAutoSave,
			UI:                        a.daemonUIHooks(),
		})
	}
	if a.host != nil {
		a.sessionSaver = a.host.StartSessionAutoSave()
		defer func() {
			if err := a.host.FinishSessionAutoSave(); err != nil && retErr == nil {
				retErr = err
			}
		}()
	}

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
			frameTimer.Reset(inputFrameMinInterval)
			framePending = true
			frameDeadline = time.Now().Add(inputFrameMinInterval)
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
		if resizeEv, isResize := ce.ev.(*tcell.EventResize); isResize {
			a.lastActiveClientID = ce.clientID
			w, h := resizeEv.Size()
			if w == c.width && h == c.height {
				return false, false
			}
			if w > 0 && h > 0 {
				c.width, c.height = w, h
			}
			c.enqueueSync()
			a.mirror.recomputeSize()
			return true, true
		}
		a.mirror.setLastActive(ce.clientID)
		a.activeClientID = ce.clientID
		a.lastActiveClientID = ce.clientID
		var evDirty bool
		if a.isIndependentMultiClient() {
			a.withClientView(c, func() {
				evDirty = a.HandleEvent(ce.ev)
			})
			a.syncVisibleViewsToManager()
		} else {
			evDirty = a.HandleEvent(ce.ev)
		}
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

	cfgWatcher := a.startConfigWatcher()
	var watchCh <-chan config.WatchEvent
	if cfgWatcher != nil {
		defer cfgWatcher.Close()
		watchCh = cfgWatcher.Events()
	}

	lastStructuralRev := a.workspaceQueryPort().StructuralRevision()
	projectTick := time.NewTicker(3 * time.Second)
	defer projectTick.Stop()
	daemonSyncPending := false
	flushDaemonState := func() {
		if !daemonSyncPending {
			return
		}
		daemonSyncPending = false
		a.updateDaemonState(a.mirror.count())
	}

	for !a.quitFlag.Load() {
		select {
		case <-ctx.Done():
			return nil
		case <-termSigCh:
			a.RequestQuitPreservingSnapshot()
			return nil
		case <-a.daemon.ShutdownCh():
			return nil
		case <-a.quitCh:
			return nil
		case <-projectTick.C:
			// Agent activity can change without a structural workspace revision.
			a.updateDaemonState(a.mirror.count())
			if a.mirror.count() > 0 {
				a.projectsCtrl.refreshProjects(false)
			}
		case conn := <-a.attach.AttachCh():
			attachClient(conn)
			drawNow()
		case <-a.daemon.ReloadCh():
			a.reloadConfig(false)
			drawNow()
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
		case ce := <-clientEvCh:
			batchStart := time.Now()
			dirty, immediate := processClientEvent(ce)
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load() && time.Since(batchStart) < 2*time.Millisecond; n++ {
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
				lastInput = batchStart
				scheduleDraw(keyFrameMinInterval)
			}
		case <-a.termNotifyCh:
			if a.screen == nil {
				continue
			}
			scheduleDraw(terminalFrameInterval(lastInput))
		case <-a.termDataCh:
			drainTerminals()
		case <-drainTimer.C:
			drainArmed = false
			drainTerminals()
		case <-a.notifyCh:
			if a.handleDaemonNotify(&lastStructuralRev) {
				daemonSyncPending = true
				if a.screen == nil {
					flushDaemonState()
				}
			}
			scheduleDraw(notifyFrameMinInterval)
			if daemonSyncPending && !framePending {
				flushDaemonState()
			}
		case <-frameTimer.C:
			framePending = false
			frameDeadline = time.Time{}
			flushDaemonState()
			drawNow()
		case <-toastTimer.C:
			toastArmed = false
			toastDeadline = time.Time{}
			if a.screen == nil {
				continue
			}
			if a.expireNotices(time.Now()) {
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

func (a *App) handleDaemonNotify(lastStructuralRev *uint64) bool {
	if a.host != nil {
		return a.host.HandleStructuralNotify(lastStructuralRev)
	}
	if a.workspaceQueryPort() == nil {
		return false
	}
	cur := a.workspaceQueryPort().StructuralRevision()
	if lastStructuralRev != nil && cur == *lastStructuralRev {
		return false
	}
	if lastStructuralRev != nil {
		*lastStructuralRev = cur
	}
	a.syncSavedUIState()
	if a.sessionSaver != nil {
		a.sessionSaver.MarkDirty()
	}
	return true
}
