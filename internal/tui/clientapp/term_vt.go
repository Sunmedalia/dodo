package clientapp

import (
	"context"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/tui/md"
	"github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

func (v *terminalView) ensureVTLocked(paneUID string, cols, rows int) *clientVTBuffer {
	if v.vts == nil {
		v.vts = make(map[string]*clientVTBuffer)
	}
	if v.terminals == nil {
		v.terminals = make(map[string]appport.TerminalCapture)
	}
	buf, ok := v.vts[paneUID]
	if !ok {
		buf = newClientVTBuffer(cols, rows)
		v.vts[paneUID] = buf
	} else if cols >= 20 && rows >= 4 {
		buf.Resize(cols, rows)
	}
	return buf
}

// DesiredSize returns the target viewport dimensions for paneUID, preferring
// the client's synced resize dimensions over pre-resize capture dimensions.
func (v *terminalView) DesiredSize(paneUID string, paneHint *appport.PaneInfo) (int, int) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.desiredSizeLocked(paneUID, paneHint)
}

func (v *terminalView) desiredSizeLocked(paneUID string, paneHint *appport.PaneInfo) (int, int) {
	if sz, ok := v.syncedSizes[paneUID]; ok && sz[0] >= 20 && sz[1] >= 4 {
		return sz[0], sz[1]
	}
	if capSnap, ok := v.terminals[paneUID]; ok && capSnap.Width >= 20 && capSnap.Height >= 4 {
		return capSnap.Width, capSnap.Height
	}
	if paneHint != nil && paneHint.Width >= 20 && paneHint.Height >= 4 {
		return paneHint.Width, paneHint.Height
	}
	return 80, 24
}

// QueueResize coalesces terminal resize notifications onto the background resize worker.
func (v *terminalView) QueueResize(paneUID string, cols, rows int) {
	if paneUID == "" || cols < 20 || rows < 4 || v.port == nil {
		return
	}
	v.mu.Lock()
	if v.syncedSizes == nil {
		v.syncedSizes = make(map[string][2]int)
	}
	if buf, ok := v.vts[paneUID]; ok && buf != nil {
		buf.Resize(cols, rows)
	}
	if capSnap, ok := v.terminals[paneUID]; ok {
		capSnap.Width, capSnap.Height = cols, rows
		v.terminals[paneUID] = capSnap
		if v.terminal.PaneUID == paneUID {
			v.terminal.Width, v.terminal.Height = cols, rows
		}
	}
	want := [2]int{cols, rows}
	if v.syncedSizes[paneUID] == want {
		v.mu.Unlock()
		return
	}
	v.syncedSizes[paneUID] = want
	if v.resizeWorkerActive {
		if v.pendingResizes == nil {
			v.pendingResizes = make(map[string][2]int)
		}
		v.pendingResizes[paneUID] = want
		wake := v.resizeWakeCh
		v.mu.Unlock()
		if wake != nil {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		return
	}
	v.mu.Unlock()

	// Fallback when Draw() is called outside Run() (e.g. unit tests): sync directly.
	if err := v.port.ResizeTerminal(context.Background(), paneUID, cols, rows); err != nil {
		v.mu.Lock()
		if v.syncedSizes[paneUID] == want {
			delete(v.syncedSizes, paneUID)
		}
		v.mu.Unlock()
	}
}

// StartResizeWorker runs an off-UI goroutine that sends coalesced ResizeTerminal RPCs.
func (v *terminalView) StartResizeWorker(ctx context.Context) {
	wake := make(chan struct{}, 1)
	v.mu.Lock()
	v.pendingResizes = make(map[string][2]int)
	v.resizeWakeCh = wake
	v.resizeWorkerActive = true
	v.mu.Unlock()
	go func() {
		defer func() {
			v.mu.Lock()
			if v.resizeWakeCh == wake {
				v.resizeWorkerActive = false
				v.resizeWakeCh = nil
				v.pendingResizes = nil
			}
			v.mu.Unlock()
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				for {
					v.mu.Lock()
					if len(v.pendingResizes) == 0 {
						v.mu.Unlock()
						break
					}
					batch := v.pendingResizes
					v.pendingResizes = make(map[string][2]int)
					v.mu.Unlock()

					for uid, sz := range batch {
						if ctx.Err() != nil {
							return
						}
						if v.port == nil || uid == "" || sz[0] < 20 || sz[1] < 4 {
							continue
						}
						if err := v.port.ResizeTerminal(ctx, uid, sz[0], sz[1]); err != nil {
							v.mu.Lock()
							if v.syncedSizes[uid] == sz {
								delete(v.syncedSizes, uid)
							}
							v.mu.Unlock()
						}
					}
				}
			}
		}
	}()
}

// StartFollow subscribes to live FollowPane output for paneUID and updates the
// client's cached VT capture off the UI goroutine.
func (v *terminalView) StartFollow(
	ctx context.Context,
	paneUID string,
	paneHint *appport.PaneInfo,
	focusedPane func() string,
	onExited func(paneUID string),
	redrawCh chan<- struct{},
	endedCh chan<- string,
) (func(), error) {
	if v.port == nil || paneUID == "" {
		return nil, appport.NewError(appport.CodeUnavailable, "terminal follow unavailable")
	}
	followCtx, followCancel := context.WithCancel(ctx)
	ch, subCancel, err := v.port.FollowPane(followCtx, appport.TerminalFollowRequest{
		Target:          paneUID,
		ScrollbackLines: 200,
		ANSI:            true,
		IncludeSnapshot: true,
	})
	if err != nil {
		followCancel()
		return nil, err
	}
	cancel := func() {
		followCancel()
		if subCancel != nil {
			subCancel()
		}
	}
	go func() {
		defer func() {
			if followCtx.Err() == nil && endedCh != nil {
				select {
				case endedCh <- paneUID:
				default:
				}
			}
		}()
		for {
			select {
			case <-followCtx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				curFocused := ""
				if focusedPane != nil {
					curFocused = focusedPane()
				}
				if ev.Type == "pane.snapshot" {
					v.mu.Lock()
					capSnap := v.terminals[paneUID]
					initW, initH := v.desiredSizeLocked(paneUID, paneHint)
					vtBuf := v.ensureVTLocked(paneUID, initW, initH)
					vtBuf.Reset(ev.Text, initW, initH)
					lines, w, h, cx, cy := vtBuf.Snapshot()
					capSnap.PaneUID = paneUID
					capSnap.ANSI = true
					capSnap.Width, capSnap.Height = w, h
					capSnap.CursorX, capSnap.CursorY = cx, cy
					capSnap.CursorVisible = true
					capSnap.Text = strings.Join(lines, "\n")
					capSnap.Lines = lines
					v.terminals[paneUID] = capSnap
					if curFocused == paneUID {
						v.terminal = capSnap
					}
					v.mu.Unlock()
					v.cb.invalidateSearch(ViewTerminal)
				} else if ev.Type == "pane.output" && ev.Text != "" {
					v.mu.Lock()
					capSnap := v.terminals[paneUID]
					initW, initH := v.desiredSizeLocked(paneUID, paneHint)
					vtBuf := v.ensureVTLocked(paneUID, initW, initH)
					if ev.Detail == "append_lines" || !strings.ContainsRune(ev.Text, '\r') {
						vtBuf.FeedLineChunk(ev.Text)
					} else {
						vtBuf.Feed(ev.Text)
					}
					lines, w, h, cx, cy := vtBuf.Snapshot()
					capSnap.PaneUID = paneUID
					capSnap.ANSI = true
					capSnap.Width, capSnap.Height = w, h
					capSnap.CursorX, capSnap.CursorY = cx, cy
					capSnap.CursorVisible = true
					capSnap.Lines = lines
					capSnap.Text = strings.Join(lines, "\n")
					v.terminals[paneUID] = capSnap
					if curFocused == paneUID {
						v.terminal = capSnap
					}
					v.mu.Unlock()
					v.cb.invalidateSearch(ViewTerminal)
				} else if ev.Type == "pane.exited" {
					leftInput := false
					v.mu.Lock()
					capSnap := v.terminals[paneUID]
					capSnap.Exited = true
					if ev.ExitCode != nil {
						capSnap.ExitCode = *ev.ExitCode
					}
					v.terminals[paneUID] = capSnap
					if curFocused == paneUID {
						v.terminal = capSnap
						st := v.ensurePaneStateLocked(paneUID)
						if st.inputMode {
							st.inputMode = false
							leftInput = true
						}
					}
					v.mu.Unlock()
					if onExited != nil {
						onExited(paneUID)
					}
					if leftInput {
						v.cb.persistentNotice("Terminal exited — left input mode")
					}
				}
				select {
				case redrawCh <- struct{}{}:
				default:
				}
			}
		}
	}()
	return cancel, nil
}

func drawRenderedMDLine(scr tcell.Screen, x0, y, maxW int, line md.RenderedLine) {
	if scr == nil || maxW <= 0 || y < 0 {
		return
	}
	sw, sh := scr.Size()
	if y >= sh || x0 >= sw {
		return
	}
	limit := min(x0+maxW, sw)
	if len(line.Runs) == 0 {
		drawClippedText(scr, x0, y, maxW, line.Text, line.Style)
		return
	}
	x := x0
	for _, run := range line.Runs {
		g := uniseg.NewGraphemes(run.Text)
		for g.Next() && x < limit {
			s := g.Str()
			gw := g.Width()
			if gw < 1 {
				gw = 1
			}
			if x+gw > limit {
				return
			}
			scr.Put(x, y, s, run.Style)
			x += gw
		}
	}
}

// clientVTBuffer maintains a local client-side VT100/ANSI screen emulator for a
// followed terminal pane so carriage-return spinners, cursor positioning, and
// alt-screen apps render faithfully without importing internal/terminal or PTYs.
type clientVTBuffer struct {
	mu        sync.Mutex
	em        *vt.Emulator
	cols      int
	rows      int
	hasOutput bool
}

func newClientVTBuffer(cols, rows int) *clientVTBuffer {
	if cols < 20 {
		cols = 80
	}
	if rows < 4 {
		rows = 24
	}
	return &clientVTBuffer{
		em:   vt.NewEmulator(cols, rows),
		cols: cols,
		rows: rows,
	}
}

func (b *clientVTBuffer) Reset(snapshotText string, cols, rows int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cols >= 20 {
		b.cols = cols
	}
	if rows >= 4 {
		b.rows = rows
	}
	b.em = vt.NewEmulator(b.cols, b.rows)
	b.hasOutput = snapshotText != ""
	if snapshotText != "" {
		normalized := strings.ReplaceAll(strings.ReplaceAll(snapshotText, "\r\n", "\n"), "\n", "\r\n")
		_, _ = b.em.Write([]byte(normalized))
	}
}

func (b *clientVTBuffer) Feed(chunk string) {
	if chunk == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.em == nil {
		b.em = vt.NewEmulator(max(20, b.cols), max(4, b.rows))
	}
	_, _ = b.em.Write([]byte(chunk))
	b.hasOutput = true
}

// FeedLineChunk appends an LF-joined line-diff payload emitted by FollowPane's
// pane.output event without staircasing or concatenating onto the previous line.
func (b *clientVTBuffer) FeedLineChunk(chunk string) {
	if chunk == "" {
		return
	}
	if strings.ContainsRune(chunk, '\r') {
		b.Feed(chunk)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.em == nil {
		b.em = vt.NewEmulator(max(20, b.cols), max(4, b.rows))
	}
	normalized := strings.ReplaceAll(chunk, "\n", "\r\n")
	if b.hasOutput {
		normalized = "\r\n" + normalized
	}
	_, _ = b.em.Write([]byte(normalized))
	b.hasOutput = true
}

func (b *clientVTBuffer) Resize(cols, rows int) bool {
	if cols < 20 || rows < 4 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.em != nil && b.cols == cols && b.rows == rows {
		return false
	}
	b.cols, b.rows = cols, rows
	if b.em == nil {
		b.em = vt.NewEmulator(cols, rows)
	} else {
		b.em.Resize(cols, rows)
	}
	return true
}

func (b *clientVTBuffer) Snapshot() (lines []string, cols, rows, curX, curY int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.em == nil {
		return nil, b.cols, b.rows, 0, 0
	}
	w, h := b.em.Width(), b.em.Height()
	var out []string
	if !b.em.IsAltScreen() {
		sb := b.em.Scrollback()
		sbLen := b.em.ScrollbackLen()
		sbStart := 0
		const maxScrollback = 1000
		if sbLen > maxScrollback {
			sbStart = sbLen - maxScrollback
		}
		out = make([]string, 0, (sbLen-sbStart)+h)
		for row := sbStart; row < sbLen; row++ {
			out = append(out, strings.TrimRight(sb.Line(row).Render(), " "))
		}
	} else {
		out = make([]string, 0, h)
	}
	rendered := b.em.Render()
	screenLines := strings.Split(strings.ReplaceAll(rendered, "\r\n", "\n"), "\n")
	if len(screenLines) > h {
		screenLines = screenLines[:h]
	}
	for len(screenLines) < h {
		screenLines = append(screenLines, "")
	}
	out = append(out, screenLines...)
	pos := b.em.CursorPosition()
	return out, w, h, pos.X, pos.Y
}

// sliceFromDisplayCol drops leading graphemes totaling at least minCols display
// columns and returns the remaining suffix plus the exact dropped column count.
func sliceFromDisplayCol(s string, minCols int) (string, int) {
	if minCols <= 0 || s == "" {
		return s, 0
	}
	dropped := 0
	offset := 0
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		if dropped >= minCols {
			break
		}
		gw := gr.Width()
		if gw < 1 {
			gw = 1
		}
		dropped += gw
		offset += len(gr.Str())
	}
	return s[offset:], dropped
}

// draftKeyName maps a tcell key event to the action name expected by composer.TextInput.HandleKey.
func draftKeyName(ev *tcell.EventKey) string {
	if ev == nil {
		return ""
	}
	mods := ev.Modifiers()
	switch ev.Key() {
	case tcell.KeyLeft:
		if mods&tcell.ModCtrl != 0 {
			return "ctrl+left"
		}
		return "left"
	case tcell.KeyRight:
		if mods&tcell.ModCtrl != 0 {
			return "ctrl+right"
		}
		return "right"
	case tcell.KeyHome:
		return "home"
	case tcell.KeyEnd:
		return "end"
	case tcell.KeyBackspace:
		if mods&tcell.ModAlt != 0 {
			return "alt+backspace"
		}
		return "backspace"
	case tcell.KeyDelete:
		return "delete"
	case tcell.KeyCtrlA:
		return "ctrl+a"
	case tcell.KeyCtrlD:
		return "ctrl+d"
	case tcell.KeyCtrlE:
		return "ctrl+e"
	case tcell.KeyCtrlK:
		return "ctrl+k"
	case tcell.KeyCtrlU:
		return "ctrl+u"
	case tcell.KeyCtrlW:
		return "ctrl+w"
	}
	return ""
}
