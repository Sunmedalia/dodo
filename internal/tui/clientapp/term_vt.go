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

func (a *App) ensureTerminalVTLocked(paneUID string, cols, rows int) *clientVTBuffer {
	if a.termVTs == nil {
		a.termVTs = make(map[string]*clientVTBuffer)
	}
	if a.terminals == nil {
		a.terminals = make(map[string]appport.TerminalCapture)
	}
	buf, ok := a.termVTs[paneUID]
	if !ok {
		buf = newClientVTBuffer(cols, rows)
		a.termVTs[paneUID] = buf
	} else if cols >= 20 && rows >= 4 {
		buf.Resize(cols, rows)
	}
	return buf
}

// desiredTerminalSizeLocked returns the target viewport dimensions for paneUID,
// preferring the client's synced resize size over pre-resize capture dimensions.
func (a *App) desiredTerminalSizeLocked(paneUID string) (int, int) {
	if sz, ok := a.termSyncedSizes[paneUID]; ok && sz[0] >= 20 && sz[1] >= 4 {
		return sz[0], sz[1]
	}
	if capSnap, ok := a.terminals[paneUID]; ok && capSnap.Width >= 20 && capSnap.Height >= 4 {
		return capSnap.Width, capSnap.Height
	}
	if p := a.paneByUIDLocked(paneUID); p != nil && p.Width >= 20 && p.Height >= 4 {
		return p.Width, p.Height
	}
	return 80, 24
}

func (a *App) queueTerminalResize(paneUID string, cols, rows int) {
	if paneUID == "" || cols < 20 || rows < 4 || a.client.Terminal == nil {
		return
	}
	a.mu.Lock()
	if a.termSyncedSizes == nil {
		a.termSyncedSizes = make(map[string][2]int)
	}
	if buf, ok := a.termVTs[paneUID]; ok && buf != nil {
		buf.Resize(cols, rows)
	}
	if capSnap, ok := a.terminals[paneUID]; ok {
		capSnap.Width, capSnap.Height = cols, rows
		a.terminals[paneUID] = capSnap
		if a.view.FocusedPaneUID == paneUID {
			a.terminal.Width, a.terminal.Height = cols, rows
		}
	}
	want := [2]int{cols, rows}
	if a.termSyncedSizes[paneUID] == want {
		a.mu.Unlock()
		return
	}
	a.termSyncedSizes[paneUID] = want
	if a.resizeWorkerActive {
		if a.pendingResizes == nil {
			a.pendingResizes = make(map[string][2]int)
		}
		a.pendingResizes[paneUID] = want
		wake := a.resizeWakeCh
		a.mu.Unlock()
		if wake != nil {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		return
	}
	a.mu.Unlock()

	// Fallback when Draw() is called outside Run() (e.g. unit tests): sync directly.
	if err := a.client.Terminal.ResizeTerminal(context.Background(), paneUID, cols, rows); err != nil {
		a.mu.Lock()
		if a.termSyncedSizes[paneUID] == want {
			delete(a.termSyncedSizes, paneUID)
		}
		a.mu.Unlock()
	}
}

func (a *App) startTerminalResizeWorker(ctx context.Context) {
	wake := make(chan struct{}, 1)
	a.mu.Lock()
	a.pendingResizes = make(map[string][2]int)
	a.resizeWakeCh = wake
	a.resizeWorkerActive = true
	a.mu.Unlock()
	go func() {
		defer func() {
			a.mu.Lock()
			if a.resizeWakeCh == wake {
				a.resizeWorkerActive = false
				a.resizeWakeCh = nil
				a.pendingResizes = nil
			}
			a.mu.Unlock()
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				for {
					a.mu.Lock()
					if len(a.pendingResizes) == 0 {
						a.mu.Unlock()
						break
					}
					batch := a.pendingResizes
					a.pendingResizes = make(map[string][2]int)
					a.mu.Unlock()

					for uid, sz := range batch {
						if ctx.Err() != nil {
							return
						}
						if a.client.Terminal == nil || uid == "" || sz[0] < 20 || sz[1] < 4 {
							continue
						}
						if err := a.client.Terminal.ResizeTerminal(ctx, uid, sz[0], sz[1]); err != nil {
							a.mu.Lock()
							if a.termSyncedSizes[uid] == sz {
								delete(a.termSyncedSizes, uid)
							}
							a.mu.Unlock()
						}
					}
				}
			}
		}
	}()
}

func newClientMDRenderer() *md.Renderer {
	pal := md.Palette{
		FG:            tcell.ColorDefault,
		Muted:         tcell.ColorGray,
		Disabled:      tcell.ColorDarkGray,
		Border:        tcell.ColorDarkGray,
		Accent:        tcell.ColorAqua,
		Info:          tcell.ColorTeal,
		Success:       tcell.ColorGreen,
		Warning:       tcell.ColorYellow,
		CodeBG:        tcell.ColorDefault,
		TableHeaderBG: tcell.ColorDefault,
		InlineCodeFG:  tcell.ColorAqua,
	}
	styles := md.Styles{
		Base:        tcell.StyleDefault,
		Surface:     tcell.StyleDefault,
		Muted:       tcell.StyleDefault.Dim(true),
		Border:      tcell.StyleDefault.Dim(true),
		Accent:      tcell.StyleDefault.Foreground(tcell.ColorAqua),
		Info:        tcell.StyleDefault.Foreground(tcell.ColorTeal),
		Success:     tcell.StyleDefault.Foreground(tcell.ColorGreen),
		QuoteBar:    tcell.StyleDefault.Dim(true),
		CodeBlock:   tcell.StyleDefault.Foreground(tcell.ColorSilver),
		InlineCode:  tcell.StyleDefault.Foreground(tcell.ColorAqua).Bold(true),
		TableHeader: tcell.StyleDefault.Bold(true),
		DiffAdd:     tcell.StyleDefault.Foreground(tcell.ColorGreen),
		DiffDel:     tcell.StyleDefault.Foreground(tcell.ColorRed),
	}
	return md.NewRenderer(pal, styles, md.Callbacks{}, true)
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
// If chunk contains raw carriage returns, it is fed directly into the VT emulator.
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
		// Cap retained client scrollback lines to keep redraws fast.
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
