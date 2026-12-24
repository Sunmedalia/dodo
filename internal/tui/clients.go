package tui

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"dodo/internal/clipboard"
	"dodo/internal/terminal"
	"dodo/internal/tui/attach"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
)

const maxPasteBytes = 1 << 20 // 1 MiB safety cap for bracketed paste buffering

type pasteState struct {
	active   bool
	buf      strings.Builder
	overflow bool
}

// renderSurface is the minimal drawing surface needed by App.Draw and pane
// renderers. Both a single tcell.Screen (standalone mode) and mirrorScreen
// (multi-terminal daemon mode) implement it.
type renderSurface interface {
	Size() (int, int)
	Fill(rune, tcell.Style)
	FillArea(x, y, w, h int, ch rune, style tcell.Style)
	Put(x, y int, str string, style tcell.Style) (string, int)
	Get(x, y int) (string, tcell.Style, int)
	HideCursor()
	ShowCursor(x, y int)
	SetCursorStyle(cs tcell.CursorStyle, color ...tcell.Color)
	Show()
	Sync()
}

var (
	_ renderSurface = (tcell.Screen)(nil)
	_ renderSurface = (*mirrorScreen)(nil)
)

type frameCell struct {
	str   string
	style tcell.Style
	width uint8 // 0 = wide-char continuation cell, 1 = normal, 2 = wide
}

type frameSnapshot struct {
	viewW       int
	viewH       int
	clientCount int
	policyLabel string

	fillRune    rune
	fillStyle   tcell.Style
	marginStyle tcell.Style
	borderStyle tcell.Style
	mutedStyle  tcell.Style
	ascii       bool

	cells []frameCell

	cursorVisible bool
	cursorX       int
	cursorY       int
	cursorStyle   tcell.CursorStyle
	cursorColors  []tcell.Color
	imeAnchor     imeAnchor
}

type clientCtrlKind uint8

const (
	clientCtrlMouse clientCtrlKind = iota
	clientCtrlNotify
	clientCtrlBeep
	clientCtrlClipboard
	clientCtrlRawOSC
)

type clientCtrlOp struct {
	kind   clientCtrlKind
	enable bool
	title  string
	body   string
	data   []byte
}

const maxQueuedClientCtrlOps = 32

type attachedClient struct {
	projectSwitch bool
	switchRoot    string
	id            uint64
	screen        tcell.Screen
	remoteTTY     *attach.RemoteTty
	colorTTY      *tty.ColorTty
	clientEnv     map[string]string
	iconCaps      terminal.IconCapabilities
	multiplexer   clipboard.Multiplexer
	term          string
	colorFGBG     string
	noColor       bool
	isSSH         bool
	focused       bool
	ascii         bool
	width         int
	height        int
	lastMouseBtns tcell.ButtonMask
	prefix        string
	view          *clientView
	termLocked    bool
	lockedPending []*tcell.EventKey
	paste         pasteState
	stopPoll      chan struct{}
	pollDone      chan struct{}

	// Independent non-blocking async render loop (sole owner of screen once started).
	asyncRender    bool
	mailMu         sync.Mutex
	latestFrame    *frameSnapshot
	pendingSync    bool
	ctrlOps        []clientCtrlOp
	frameWakeCh    chan struct{}
	stopRender     chan struct{}
	renderDone     chan struct{}
	stopRenderOnce sync.Once
}

func (c *attachedClient) startRenderLoop() {
	if c == nil || c.screen == nil || c.asyncRender {
		return
	}
	w, h := c.screen.Size()
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	c.width, c.height = w, h
	c.asyncRender = true
	c.frameWakeCh = make(chan struct{}, 1)
	c.stopRender = make(chan struct{})
	c.renderDone = make(chan struct{})
	go c.renderLoop()
}

func (c *attachedClient) stopRenderLoop() {
	if c == nil || !c.asyncRender {
		return
	}
	c.stopRenderOnce.Do(func() {
		close(c.stopRender)
	})
	<-c.renderDone
}

// enqueueFrame replaces any unconsumed older frame with snap (drop-old-keep-latest)
// and wakes the client's renderLoop without blocking the caller.
func (c *attachedClient) enqueueFrame(snap *frameSnapshot, forceSync bool) {
	if c == nil || !c.asyncRender {
		return
	}
	c.mailMu.Lock()
	c.latestFrame = snap
	if forceSync {
		c.pendingSync = true
	}
	c.mailMu.Unlock()
	select {
	case c.frameWakeCh <- struct{}{}:
	default:
	}
}

// enqueueSync schedules a screen.Sync() on the client's renderLoop without
// touching c.screen from the UI goroutine.
func (c *attachedClient) enqueueSync() {
	if c == nil {
		return
	}
	if !c.asyncRender {
		if c.screen != nil {
			c.screen.Sync()
		}
		return
	}
	c.mailMu.Lock()
	c.pendingSync = true
	c.mailMu.Unlock()
	select {
	case c.frameWakeCh <- struct{}{}:
	default:
	}
}

func (c *attachedClient) enqueueCtrl(op clientCtrlOp) {
	if c == nil {
		return
	}
	if !c.asyncRender {
		c.applyCtrlOp(op)
		return
	}
	c.mailMu.Lock()
	if len(c.ctrlOps) >= maxQueuedClientCtrlOps {
		c.ctrlOps = c.ctrlOps[1:]
	}
	c.ctrlOps = append(c.ctrlOps, op)
	c.mailMu.Unlock()
	select {
	case c.frameWakeCh <- struct{}{}:
	default:
	}
}

func (c *attachedClient) applyCtrlOp(op clientCtrlOp) {
	switch op.kind {
	case clientCtrlMouse:
		if c.screen == nil {
			return
		}
		if op.enable && !strings.EqualFold(strings.TrimSpace(c.clientEnv["TCELL_MOUSE"]), "disable") {
			c.screen.EnableMouse(defaultMouseFlags)
		} else {
			c.screen.DisableMouse()
		}
	case clientCtrlNotify:
		if c.screen != nil {
			c.screen.ShowNotification(op.title, op.body)
		}
	case clientCtrlBeep:
		if c.screen != nil {
			_ = c.screen.Beep()
		}
	case clientCtrlClipboard:
		if len(op.data) == 0 {
			return
		}
		if c.multiplexer != clipboard.MultiplexerNone && c.colorTTY != nil {
			seq := clipboard.EncodeOSC52Passthrough(string(op.data), c.multiplexer)
			if seq != "" {
				_, _ = c.colorTTY.Write([]byte(seq))
				return
			}
		}
		if c.screen != nil {
			c.screen.SetClipboard(op.data)
		}
	case clientCtrlRawOSC:
		if c.colorTTY != nil && len(op.data) > 0 {
			_, _ = c.colorTTY.Write(op.data)
		}
	}
}

func (c *attachedClient) renderLoop() {
	defer close(c.renderDone)
	var previous *frameSnapshot
	var lastAnchor imeAnchor
	var lastCursorVisible bool
	var lastViewW, lastViewH int
	for {
		select {
		case <-c.stopRender:
			return
		case <-c.frameWakeCh:
		}
		for {
			select {
			case <-c.stopRender:
				return
			default:
			}
			c.mailMu.Lock()
			ops := c.ctrlOps
			c.ctrlOps = nil
			snap := c.latestFrame
			c.latestFrame = nil
			needSync := c.pendingSync
			c.pendingSync = false
			c.mailMu.Unlock()

			for _, op := range ops {
				c.applyCtrlOp(op)
			}
			if snap != nil {
				lastAnchor = snap.imeAnchor
				lastCursorVisible = snap.cursorVisible
				lastViewW = snap.viewW
				lastViewH = snap.viewH
				previous = renderFrame(c.screen, snap, previous, needSync)
			} else if needSync && c.screen != nil {
				previous = nil
				if !lastCursorVisible {
					showScreenWithIMEAnchor(c.screen, true, lastAnchor, lastViewW, lastViewH)
				} else {
					c.screen.Sync()
				}
			}

			c.mailMu.Lock()
			hasMore := c.latestFrame != nil || c.pendingSync || len(c.ctrlOps) > 0
			c.mailMu.Unlock()
			if !hasMore {
				break
			}
		}
	}
}

func renderSnapshotToScreen(scr tcell.Screen, snap *frameSnapshot, forceSync bool) {
	renderFrame(scr, snap, nil, forceSync)
}

// Compare against the last frame actually displayed by this client. The
// mailbox may skip arbitrarily many intermediate snapshots.
func renderFrame(scr tcell.Screen, snap, prev *frameSnapshot, forceSync bool) *frameSnapshot {
	if scr == nil || snap == nil || snap.viewW <= 0 || snap.viewH <= 0 {
		return nil
	}
	cw, ch := scr.Size()
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}

	exact := cw == snap.viewW && ch == snap.viewH
	incremental := exact && !forceSync && prev != nil && prev.viewW == cw && prev.viewH == ch && prev.fillStyle == snap.fillStyle && prev.fillRune == snap.fillRune
	if cw > snap.viewW || ch > snap.viewH {
		scr.Fill(' ', snap.marginStyle)
		scr.FillArea(0, 0, min(cw, snap.viewW), min(ch, snap.viewH), snap.fillRune, snap.fillStyle)
		drawClientMarginOnScreen(scr, cw, ch, snap)
	} else if !incremental {
		scr.Fill(snap.fillRune, snap.fillStyle)
	}

	drawW := min(cw, snap.viewW)
	drawH := min(ch, snap.viewH)
	fillStr := string(snap.fillRune)

	for y := 0; y < drawH; y++ {
		rowOff := y * snap.viewW
		if incremental {
			end := rowOff + drawW
			if slices.Equal(prev.cells[rowOff:end], snap.cells[rowOff:end]) {
				continue
			}
			// Clear the complete changed row, including stale wide glyph tails.
			scr.FillArea(0, y, drawW, 1, snap.fillRune, snap.fillStyle)
		}
		for x := 0; x < drawW; x++ {
			cell := snap.cells[rowOff+x]
			if cell.width == 0 {
				continue
			}
			if cell.width == 2 && x+2 > drawW {
				continue
			}
			if cell.width == 1 && cell.str == fillStr && cell.style == snap.fillStyle {
				continue
			}
			scr.Put(x, y, cell.str, cell.style)
		}
	}

	// Non-destructive viewport overflow hint when a smaller terminal is watching
	// under windowSizePolicy="latest".
	if (cw < snap.viewW || ch < snap.viewH) && ch >= 1 {
		hint := fmt.Sprintf(" viewport %dx%d < active %dx%d (press key to resize) ", cw, ch, snap.viewW, snap.viewH)
		scr.FillArea(0, ch-1, cw, 1, ' ', snap.mutedStyle)
		putRawOnScreen(scr, 0, ch-1, cw, fitLabel(hint, cw), snap.mutedStyle)
	}

	if snap.cursorVisible && snap.cursorX >= 0 && snap.cursorY >= 0 && snap.cursorX < drawW && snap.cursorY < drawH {
		scr.SetCursorStyle(snap.cursorStyle, snap.cursorColors...)
		scr.ShowCursor(snap.cursorX, snap.cursorY)
		if forceSync {
			scr.Sync()
		} else {
			scr.Show()
		}
	} else {
		scr.HideCursor()
		showScreenWithIMEAnchor(scr, forceSync, snap.imeAnchor, snap.viewW, snap.viewH)
	}
	if exact {
		return snap
	}
	return nil
}

func drawClientMarginOnScreen(scr tcell.Screen, cw, ch int, snap *frameSnapshot) {
	vGlyph, hGlyph, cornerGlyph := "│", "─", "╯"
	if snap.ascii {
		vGlyph, hGlyph, cornerGlyph = "|", "-", "+"
	}
	policy := snap.policyLabel
	if policy == "" {
		policy = "smallest"
	}
	if cw > snap.viewW {
		for y := 0; y < min(ch, snap.viewH); y++ {
			scr.Put(snap.viewW, y, vGlyph, snap.borderStyle)
		}
	}
	if ch > snap.viewH {
		for x := 0; x < min(cw, snap.viewW); x++ {
			scr.Put(x, snap.viewH, hGlyph, snap.borderStyle)
		}
		if cw > snap.viewW {
			scr.Put(snap.viewW, snap.viewH, cornerGlyph, snap.borderStyle)
		}
		caption := fmt.Sprintf(" %d clients · %dx%d (%s) ", snap.clientCount, snap.viewW, snap.viewH, policy)
		if snap.ascii {
			caption = fmt.Sprintf(" %d clients | %dx%d (%s) ", snap.clientCount, snap.viewW, snap.viewH, policy)
		}
		maxW := min(cw, snap.viewW) - 4
		if maxW >= 12 {
			putRawOnScreen(scr, 2, snap.viewH, maxW, fitLabel(caption, maxW), snap.mutedStyle)
		}
		return
	}
	if rightW := cw - snap.viewW - 2; rightW >= 10 && snap.viewH >= 2 {
		putRawOnScreen(scr, snap.viewW+2, 0, rightW, fitLabel(fmt.Sprintf("%d clients", snap.clientCount), rightW), snap.mutedStyle)
		putRawOnScreen(scr, snap.viewW+2, 1, rightW, fitLabel(fmt.Sprintf("%dx%d", snap.viewW, snap.viewH), rightW), snap.mutedStyle)
	}
}

type clientEvent struct {
	clientID uint64
	ev       tcell.Event
	closed   bool
}

// mirrorScreen broadcasts a single shared viewport to all attached remote
// screens. Real attached clients run independent non-blocking renderLoop
// goroutines fed by a 1-slot latest-frame mailbox (drop-old-keep-latest), so a
// stalled client can never block healthy clients or the UI event loop.
type mirrorScreen struct {
	clients      []*attachedClient
	viewW        int
	viewH        int
	policy       string // "smallest" (default) | "latest"
	lastActiveID uint64

	marginStyle tcell.Style
	borderStyle tcell.Style
	mutedStyle  tcell.Style
	ascii       bool

	// Master in-memory frame buffer written once per App.Draw().
	fillRune      rune
	fillStyle     tcell.Style
	cells         []frameCell
	cursorVisible bool
	cursorX       int
	cursorY       int
	cursorStyle   tcell.CursorStyle
	cursorColors  []tcell.Color
	imeAnchor     imeAnchor
}

var _ imeAnchorSurface = (*mirrorScreen)(nil)

func (m *mirrorScreen) setIMEAnchor(anchor imeAnchor) { m.imeAnchor = anchor }

func newMirrorScreen() *mirrorScreen {
	return &mirrorScreen{
		policy:   "smallest",
		fillRune: ' ',
	}
}

func (m *mirrorScreen) setPolicy(policy string) bool {
	if policy != "latest" {
		policy = "smallest"
	}
	if m.policy == policy {
		return false
	}
	m.policy = policy
	return m.recomputeSize()
}

func (m *mirrorScreen) setLastActive(id uint64) bool {
	if id == 0 || m.lastActiveID == id {
		return false
	}
	m.lastActiveID = id
	if m.policy == "latest" {
		return m.recomputeSize()
	}
	return false
}

func (m *mirrorScreen) setTheme(marginSt, borderSt, mutedSt tcell.Style, ascii bool) {
	m.marginStyle = marginSt
	m.borderStyle = borderSt
	m.mutedStyle = mutedSt
	m.ascii = ascii
}

func (m *mirrorScreen) count() int {
	return len(m.clients)
}

func (m *mirrorScreen) activePrefix() string {
	for _, c := range m.clients {
		if c.prefix != "" {
			return c.prefix
		}
	}
	return ""
}

func (m *mirrorScreen) activeTermLocked() bool {
	for _, c := range m.clients {
		if c.termLocked {
			return true
		}
	}
	return false
}

func (m *mirrorScreen) find(id uint64) *attachedClient {
	for _, c := range m.clients {
		if c.id == id {
			return c
		}
	}
	return nil
}

func (m *mirrorScreen) add(c *attachedClient) (sizeChanged bool) {
	if c != nil && !c.asyncRender && c.screen != nil {
		w, h := c.screen.Size()
		c.width, c.height = max(1, w), max(1, h)
	}
	m.clients = append(m.clients, c)
	if c != nil {
		m.lastActiveID = c.id
	}
	return m.recomputeSize()
}
