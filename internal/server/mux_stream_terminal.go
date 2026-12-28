package server

import (
	"context"
	"encoding/binary"
	"hash/fnv"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core"
)

const (
	defaultTerminalStreamFPS = 60
	maxTerminalStreamFPS     = 120
	terminalStreamHeartbeat  = 100 * time.Millisecond
	maxSyncOutputHold        = 100 * time.Millisecond
)

// SubscribeTerminalStream implements muxrpc.TerminalStreamBackend, delivering
// an initial Full=true viewport frame followed by 60fps coalesced dirty-row
// frames driven by pane.output events (with automatic Full=true resync on
// resize, alt-screen transitions, or active terminal sub-tab switches).
func (d *ControlDispatcher) SubscribeTerminalStream(
	ctx context.Context,
	req appport.TerminalStreamRequest,
	onReady func() error,
	emit func(appport.TerminalFrame) error,
) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	rp, err := d.k.ResolvePaneTarget(req.Target)
	if err != nil {
		return err
	}
	if rp.Kind != core.PaneTerminal {
		return invalidControl("target pane is not a terminal pane")
	}

	fps := req.MaxFPS
	if fps <= 0 {
		fps = defaultTerminalStreamFPS
	}
	if fps > maxTerminalStreamFPS {
		fps = maxTerminalStreamFPS
	}
	minInterval := time.Second / time.Duration(fps)

	paneID := rp.PaneID
	targetSpec := rp.StableTarget()

	evCh, unsub := d.k.Events().Subscribe(paneID, 64)
	defer unsub()

	var initSnap core.KernelTerminalFrameSnapshot
	if clientID := strings.TrimSpace(req.ClientID); clientID != "" {
		defer d.k.ReleaseTerminalClientViewport(paneID, clientID)
		if req.Width > 0 && req.Height > 0 {
			_, _ = d.k.ResizeTerminalPaneForClient(targetSpec, clientID, req.Width, req.Height)
		}
		initSnap, err = d.k.SnapshotTerminalFrameWithSideband(targetSpec, 0, 0)
	} else {
		initSnap, err = d.k.SnapshotTerminalFrameWithSideband(targetSpec, req.Width, req.Height)
	}
	if err != nil {
		return err
	}
	if onReady != nil {
		if err := onReady(); err != nil {
			return err
		}
	}
	// A reconnect can land halfway through a synchronized redraw. Keep the
	// first emission full even if only one row changes before the end marker.
	var holdDeadline time.Time
	syncDelay := func(snap core.KernelTerminalFrameSnapshot) time.Duration {
		if !snap.SyncOutput || snap.Frame.Exited {
			holdDeadline = time.Time{}
			return 0
		}
		// Bound the whole wait even if successive snapshots catch different
		// synchronized updates without observing the gap between them.
		if holdDeadline.IsZero() {
			start := snap.SyncOutputSince
			if start.IsZero() {
				start = time.Now()
			}
			holdDeadline = start.Add(maxSyncOutputHold)
		}
		return time.Until(holdDeadline)
	}
	initialDelay := syncDelay(initSnap)
	pendingFull := initialDelay > 0
	if !pendingFull {
		initSnap.Frame.Full = true
		if err := emit(initSnap.Frame); err != nil {
			return err
		}
		holdDeadline = time.Time{}
	}

	prevWidth := initSnap.Frame.Width
	prevHeight := initSnap.Frame.Height
	prevAltScreen := initSnap.Frame.Modes.AltScreen
	prevTabID := initSnap.Frame.TabID
	prevMetaHash := hashTerminalFrameMeta(initSnap.Frame)
	prevRowHashes := buildRowHashTable(initSnap.Frame.Rows, prevHeight)
	lastClipSeq := initSnap.ClipboardSeq
	lastNotifySeq := initSnap.NotifySeq
	lastEmit := time.Now()

	coalesceTimer := time.NewTimer(time.Hour)
	if !coalesceTimer.Stop() {
		select {
		case <-coalesceTimer.C:
		default:
		}
	}
	defer coalesceTimer.Stop()
	timerArmed := false
	syncHolding := false

	stopTimer := func() {
		if !timerArmed {
			return
		}
		if !coalesceTimer.Stop() {
			select {
			case <-coalesceTimer.C:
			default:
			}
		}
		timerArmed = false
	}
	resetTimer := func(d time.Duration) {
		stopTimer()
		if d < 0 {
			d = 0
		}
		coalesceTimer.Reset(d)
		timerArmed = true
	}

	flush := func() (done bool, err error) {
		curSnap, capErr := d.k.SnapshotTerminalFrameWithSideband(targetSpec, 0, 0)
		if capErr != nil {
			if isNotFoundErr(capErr) {
				return true, nil
			}
			return true, capErr
		}

		// DEC Mode 2026 (Synchronized Output): defer emitting mid-frame snapshots
		// until ?2026l closes the update, bounded by maxSyncOutputHold so a
		// misbehaving child process can never freeze screen updates.
		if wait := syncDelay(curSnap); wait > 0 {
			syncHolding = true
			resetTimer(wait)
			return false, nil
		}
		holdDeadline = time.Time{}
		syncHolding = false

		frame := curSnap.Frame
		hasSideband := false
		if curSnap.ClipboardSeq > lastClipSeq {
			lastClipSeq = curSnap.ClipboardSeq
			if curSnap.ClipboardText != "" {
				frame.ClipboardOSC52 = curSnap.ClipboardText
				hasSideband = true
			}
		}
		if curSnap.NotifySeq > lastNotifySeq {
			lastNotifySeq = curSnap.NotifySeq
			if curSnap.NotifyTitle != "" || curSnap.NotifyBody != "" {
				frame.NotifyTitle = curSnap.NotifyTitle
				frame.NotifyBody = curSnap.NotifyBody
				hasSideband = true
			}
		}

		curRowHashes := buildRowHashTable(frame.Rows, frame.Height)
		curMetaHash := hashTerminalFrameMeta(frame)
		needFull := pendingFull || frame.Width != prevWidth ||
			frame.Height != prevHeight ||
			frame.Modes.AltScreen != prevAltScreen ||
			frame.TabID != prevTabID

		if needFull {
			pendingFull = false
			frame.Full = true
			if err := emit(frame); err != nil {
				return true, err
			}
			prevWidth = frame.Width
			prevHeight = frame.Height
			prevAltScreen = frame.Modes.AltScreen
			prevTabID = frame.TabID
			prevMetaHash = curMetaHash
			prevRowHashes = curRowHashes
			lastEmit = time.Now()
			return false, nil
		}

		rowByY := make(map[int]appport.TerminalDirtyRow, len(frame.Rows))
		for _, r := range frame.Rows {
			rowByY[r.Y] = r
		}
		var dirty []appport.TerminalDirtyRow
		for y := 0; y < frame.Height; y++ {
			if y >= len(prevRowHashes) || curRowHashes[y] != prevRowHashes[y] {
				if r, ok := rowByY[y]; ok {
					dirty = append(dirty, r)
				} else {
					dirty = append(dirty, appport.TerminalDirtyRow{Y: y})
				}
			}
		}

		if len(dirty) == 0 && curMetaHash == prevMetaHash && !hasSideband {
			return false, nil
		}
		frame.Full = false
		frame.Rows = dirty
		if err := emit(frame); err != nil {
			return true, err
		}
		prevMetaHash = curMetaHash
		prevRowHashes = curRowHashes
		lastEmit = time.Now()
		return false, nil
	}

	if pendingFull {
		syncHolding = true
		resetTimer(time.Until(holdDeadline))
	}

	heartbeat := time.NewTicker(terminalStreamHeartbeat)
	defer heartbeat.Stop()

	scheduleFlush := func() (done bool, err error) {
		elapsed := time.Since(lastEmit)
		if pendingFull || elapsed >= minInterval {
			stopTimer()
			syncHolding = false
			return flush()
		}
		if !timerArmed || syncHolding {
			syncHolding = false
			resetTimer(minInterval - elapsed)
		}
		return false, nil
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			if ev.PaneID != paneID {
				continue
			}
			if ev.Type == "pane.closed" {
				return nil
			}
			// Drain already queued events for this pane to avoid redundant wakeups.
			for draining := true; draining; {
				select {
				case next, nextOK := <-evCh:
					if !nextOK {
						return nil
					}
					if next.PaneID == paneID && next.Type == "pane.closed" {
						return nil
					}
				default:
					draining = false
				}
			}
			if done, err := scheduleFlush(); done || err != nil {
				return err
			}
		case <-coalesceTimer.C:
			timerArmed = false
			if done, err := flush(); done || err != nil {
				return err
			}
		case <-heartbeat.C:
			if done, err := flush(); done || err != nil {
				return err
			}
		}
	}
}

func hashTerminalRuns(runs []appport.TerminalRun) uint64 {
	h := fnv.New64a()
	var buf [18]byte
	for _, r := range runs {
		binary.LittleEndian.PutUint32(buf[0:4], r.FG)
		binary.LittleEndian.PutUint32(buf[4:8], r.BG)
		binary.LittleEndian.PutUint16(buf[8:10], r.Attrs)
		binary.LittleEndian.PutUint32(buf[10:14], uint32(len(r.URL)))
		binary.LittleEndian.PutUint32(buf[14:18], uint32(len(r.LinkID)))
		_, _ = h.Write(buf[:])
		_, _ = h.Write([]byte(r.Text))
		_, _ = h.Write([]byte{0})
		if r.URL != "" {
			_, _ = h.Write([]byte(r.URL))
			_, _ = h.Write([]byte{0})
		}
		if r.LinkID != "" {
			_, _ = h.Write([]byte(r.LinkID))
			_, _ = h.Write([]byte{0})
		}
	}
	return h.Sum64()
}

var emptyTerminalRowHash = hashTerminalRuns(nil)

func buildRowHashTable(rows []appport.TerminalDirtyRow, height int) []uint64 {
	if height <= 0 {
		return nil
	}
	hashes := make([]uint64, height)
	for i := range hashes {
		hashes[i] = emptyTerminalRowHash
	}
	for _, r := range rows {
		if r.Y >= 0 && r.Y < height {
			hashes[r.Y] = hashTerminalRuns(r.Runs)
		}
	}
	return hashes
}

func hashTerminalFrameMeta(f appport.TerminalFrame) uint64 {
	h := fnv.New64a()
	var buf [32]byte
	binary.LittleEndian.PutUint32(buf[0:4], uint32(f.CursorX))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(f.CursorY))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(f.ScrollbackLen))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(f.ExitCode))
	binary.LittleEndian.PutUint32(buf[16:20], uint32(f.ProgressValue))
	var flags uint32
	if f.Exited {
		flags |= 1 << 0
	}
	if f.Modes.AltScreen {
		flags |= 1 << 1
	}
	if f.Modes.BracketedPaste {
		flags |= 1 << 2
	}
	if f.Modes.MouseSGR {
		flags |= 1 << 3
	}
	if f.Modes.FocusEvents {
		flags |= 1 << 4
	}
	if f.Modes.CursorHidden {
		flags |= 1 << 5
	}
	if f.Modes.CursorBlink {
		flags |= 1 << 6
	}
	binary.LittleEndian.PutUint32(buf[20:24], flags)
	binary.LittleEndian.PutUint32(buf[24:28], f.Modes.CursorColor)
	buf[28] = f.Modes.MouseMode
	buf[29] = f.Modes.CursorShape
	buf[30] = f.ProgressState
	_, _ = h.Write(buf[:31])
	_, _ = h.Write([]byte(f.Title))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(f.ExitErr))
	return h.Sum64()
}

// --- TerminalStreamOpsBackend Domain Operations ---

func (d *ControlDispatcher) FetchTerminalScrollbackDomain(req appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	if err := d.requireReady(); err != nil {
		return appport.TerminalScrollbackPage{}, err
	}
	return d.k.FetchTerminalScrollback(req)
}

func (d *ControlDispatcher) SendTerminalMouseDomain(req appport.TerminalMouseRequest) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	return d.k.SendTerminalMouse(req)
}

func (d *ControlDispatcher) SendTerminalFocusDomain(target string, focused bool) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	return d.k.SendTerminalFocus(target, focused)
}

func (d *ControlDispatcher) ListTerminalTabsDomain(target string) ([]appport.TerminalTabInfo, error) {
	if err := d.requireReady(); err != nil {
		return nil, err
	}
	return d.k.ListTerminalTabs(target)
}

func (d *ControlDispatcher) NewTerminalTabDomain(target, title string) (appport.TerminalTabInfo, error) {
	if err := d.requireReady(); err != nil {
		return appport.TerminalTabInfo{}, err
	}
	return d.k.NewTerminalTab(target, title)
}

func (d *ControlDispatcher) SwitchTerminalTabDomain(target string, tabIndex int) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	return d.k.SwitchTerminalTab(target, tabIndex)
}

func (d *ControlDispatcher) CloseTerminalTabDomain(target string, tabIndex int) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	return d.k.CloseTerminalTab(target, tabIndex)
}

func (d *ControlDispatcher) RestartTerminalTabDomain(target string) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	return d.k.RestartTerminalTab(target)
}

func (d *ControlDispatcher) SetSplitRatioDomain(req appport.SetSplitRatioRequest) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	return d.k.SetSplitRatio(req)
}

func (d *ControlDispatcher) MoveTabDomain(req appport.MoveTabRequest) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	return d.k.MoveTab(req)
}

func (d *ControlDispatcher) MovePaneToRootSplitDomain(req appport.RootSplitMoveRequest) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	ioPane, err := d.k.ResolvePaneForIO(req.Source)
	if err != nil {
		return err
	}
	src := ioPane.Pane
	axis := core.SplitHorizontal
	if strings.EqualFold(strings.TrimSpace(req.Axis), "vertical") || strings.EqualFold(strings.TrimSpace(req.Axis), "v") || strings.EqualFold(strings.TrimSpace(req.Axis), "down") {
		axis = core.SplitVertical
	}
	ratio := req.Ratio
	if ratio <= 0 {
		ratio = 0.5
	}
	wsID := req.WorkspaceID
	if wsID <= 0 {
		wsID = src.WorkspaceID
	}
	tabID := req.TabID
	if tabID <= 0 {
		tabID = src.TabID
	}
	if _, err := d.m.Layouts().MovePaneToRootSplitIn(src.PaneID, wsID, tabID, axis, ratio, req.Before, true); err != nil {
		return invalidControl(err.Error())
	}
	return nil
}

func (d *ControlDispatcher) MergeTabIntoPaneDomain(req appport.MergeTabRequest) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	axis := core.SplitHorizontal
	if strings.EqualFold(strings.TrimSpace(req.Axis), "vertical") || strings.EqualFold(strings.TrimSpace(req.Axis), "v") || strings.EqualFold(strings.TrimSpace(req.Axis), "down") {
		axis = core.SplitVertical
	}
	ratio := req.Ratio
	if ratio <= 0 {
		ratio = 0.5
	}
	wsID := req.WorkspaceID
	if wsID <= 0 {
		if aw := d.m.ActiveWorkspace(); aw != nil {
			wsID = aw.ID
		}
	}
	if _, err := d.m.Layouts().MergeTabIntoPaneIn(wsID, req.SrcTabID, req.DstTabID, req.DstPaneID, axis, ratio, req.Before, true); err != nil {
		return invalidControl(err.Error())
	}
	return nil
}
