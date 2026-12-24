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

type termResizeReq struct {
	paneUID string
	cols    int
	rows    int
}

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

func (a *App) queueTerminalResize(paneUID string, cols, rows int) {
	if paneUID == "" || cols < 20 || rows < 4 || a.client.Terminal == nil {
		return
	}
	a.mu.Lock()
	if a.termSyncedSizes == nil {
		a.termSyncedSizes = make(map[string][2]int)
	}
	want := [2]int{cols, rows}
	if a.termSyncedSizes[paneUID] == want {
		a.mu.Unlock()
		return
	}
	a.termSyncedSizes[paneUID] = want
	if buf, ok := a.termVTs[paneUID]; ok && buf != nil {
		buf.Resize(cols, rows)
	}
	ch := a.pendingResizeCh
	a.mu.Unlock()

	if ch != nil {
		select {
		case ch <- termResizeReq{paneUID: paneUID, cols: cols, rows: rows}:
		default:
		}
		return
	}
	// Fallback when Draw() is called outside Run() (e.g. unit tests): sync directly.
	_ = a.client.Terminal.ResizeTerminal(context.Background(), paneUID, cols, rows)
}

func (a *App) startTerminalResizeWorker(ctx context.Context) {
	ch := make(chan termResizeReq, 16)
	a.mu.Lock()
	a.pendingResizeCh = ch
	a.mu.Unlock()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-ch:
				if a.client.Terminal != nil && req.paneUID != "" && req.cols >= 20 && req.rows >= 4 {
					_ = a.client.Terminal.ResizeTerminal(ctx, req.paneUID, req.cols, req.rows)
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
	mu   sync.Mutex
	em   *vt.Emulator
	cols int
	rows int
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
	sbLen := b.em.ScrollbackLen()
	// Cap retained client scrollback lines to keep redraws fast.
	sbStart := 0
	const maxScrollback = 1000
	if sbLen > maxScrollback {
		sbStart = sbLen - maxScrollback
	}
	w, h := b.em.Width(), b.em.Height()
	out := make([]string, 0, (sbLen-sbStart)+h)
	for row := sbStart; row < sbLen; row++ {
		var sb strings.Builder
		for col := 0; col < w; col++ {
			if c := b.em.ScrollbackCellAt(col, row); c != nil && c.Content != "" {
				sb.WriteString(c.Content)
			} else {
				sb.WriteByte(' ')
			}
		}
		out = append(out, strings.TrimRight(sb.String(), " "))
	}
	rendered := b.em.Render()
	screenLines := strings.Split(strings.ReplaceAll(rendered, "\r\n", "\n"), "\n")
	if len(screenLines) > h {
		screenLines = screenLines[:h]
	}
	out = append(out, screenLines...)
	for len(out) > h && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	pos := b.em.CursorPosition()
	return out, w, h, pos.X, pos.Y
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
