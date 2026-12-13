package tui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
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

type attachedClient struct {
	id            uint64
	screen        tcell.Screen
	remoteTTY     *daemon.RemoteTty
	colorTTY      *terminal.ColorTty
	clientEnv     map[string]string
	multiplexer   clipboard.Multiplexer
	term          string
	colorFGBG     string
	noColor       bool
	isSSH         bool
	focused       bool
	width         int
	height        int
	lastMouseBtns tcell.ButtonMask
	prefix        string
	termLocked    bool
	lockedPending []*tcell.EventKey
	paste         pasteState
	stopPoll      chan struct{}
	pollDone      chan struct{}
}

type clientEvent struct {
	clientID uint64
	ev       tcell.Event
	closed   bool
}

// mirrorScreen broadcasts a single shared viewport (sized to the smallest
// attached terminal, tmux "smallest" style) to all attached remote screens.
// Larger terminals render a subtle margin border around the shared canvas and
// expand back automatically when smaller terminals resize or detach.
type mirrorScreen struct {
	clients []*attachedClient
	viewW   int
	viewH   int

	marginStyle tcell.Style
	borderStyle tcell.Style
	mutedStyle  tcell.Style
	ascii       bool
}

func newMirrorScreen() *mirrorScreen {
	return &mirrorScreen{}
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

func (m *mirrorScreen) anyFocused() bool {
	for _, c := range m.clients {
		if c.focused {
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
	m.clients = append(m.clients, c)
	return m.recomputeSize()
}

func (m *mirrorScreen) remove(id uint64) (*attachedClient, bool) {
	for i, c := range m.clients {
		if c.id == id {
			m.clients = append(m.clients[:i], m.clients[i+1:]...)
			return c, m.recomputeSize()
		}
	}
	return nil, false
}

func (m *mirrorScreen) takeAll() []*attachedClient {
	all := m.clients
	m.clients = nil
	m.viewW, m.viewH = 0, 0
	return all
}

func (m *mirrorScreen) recomputeSize() bool {
	if len(m.clients) == 0 {
		changed := m.viewW != 0 || m.viewH != 0
		m.viewW, m.viewH = 0, 0
		return changed
	}
	minW, minH := 0, 0
	for i, c := range m.clients {
		w, h := c.screen.Size()
		if w < 1 {
			w = 1
		}
		if h < 1 {
			h = 1
		}
		c.width, c.height = w, h
		if i == 0 || w < minW {
			minW = w
		}
		if i == 0 || h < minH {
			minH = h
		}
	}
	changed := minW != m.viewW || minH != m.viewH
	m.viewW, m.viewH = minW, minH
	return changed
}

func (m *mirrorScreen) Size() (int, int) {
	return m.viewW, m.viewH
}

func (m *mirrorScreen) Fill(ch rune, style tcell.Style) {
	n := len(m.clients)
	for _, c := range m.clients {
		if c.width <= m.viewW && c.height <= m.viewH {
			c.screen.Fill(ch, style)
			continue
		}
		c.screen.Fill(' ', m.marginStyle)
		c.screen.FillArea(0, 0, m.viewW, m.viewH, ch, style)
		m.drawClientMargin(c, n)
	}
}

func (m *mirrorScreen) drawClientMargin(c *attachedClient, clientCount int) {
	vGlyph, hGlyph, cornerGlyph := "│", "─", "╯"
	if m.ascii {
		vGlyph, hGlyph, cornerGlyph = "|", "-", "+"
	}
	if c.width > m.viewW {
		for y := 0; y < m.viewH; y++ {
			c.screen.Put(m.viewW, y, vGlyph, m.borderStyle)
		}
	}
	if c.height > m.viewH {
		for x := 0; x < m.viewW; x++ {
			c.screen.Put(x, m.viewH, hGlyph, m.borderStyle)
		}
		if c.width > m.viewW {
			c.screen.Put(m.viewW, m.viewH, cornerGlyph, m.borderStyle)
		}
		caption := fmt.Sprintf(" %d clients · %dx%d (smallest) ", clientCount, m.viewW, m.viewH)
		if m.ascii {
			caption = fmt.Sprintf(" %d clients | %dx%d (smallest) ", clientCount, m.viewW, m.viewH)
		}
		maxW := m.viewW - 4
		if maxW >= 12 {
			putRawOnScreen(c.screen, 2, m.viewH, maxW, fitLabelASCII(caption, maxW, m.ascii), m.mutedStyle)
		}
		return
	}
	// Wider-only terminal: place compact caption in the right margin if space permits.
	if rightW := c.width - m.viewW - 2; rightW >= 10 && m.viewH >= 2 {
		putRawOnScreen(c.screen, m.viewW+2, 0, rightW, fitLabelASCII(fmt.Sprintf("%d clients", clientCount), rightW, m.ascii), m.mutedStyle)
		putRawOnScreen(c.screen, m.viewW+2, 1, rightW, fitLabelASCII(fmt.Sprintf("%dx%d", m.viewW, m.viewH), rightW, m.ascii), m.mutedStyle)
	}
}

func putRawOnScreen(scr tcell.Screen, x, y, maxW int, s string, st tcell.Style) {
	if scr == nil || maxW <= 0 || s == "" {
		return
	}
	g := uniseg.NewGraphemes(s)
	pos := 0
	for g.Next() {
		w := max(1, g.Width())
		if pos+w > maxW {
			break
		}
		scr.Put(x+pos, y, g.Str(), st)
		pos += w
	}
}

func (m *mirrorScreen) FillArea(x, y, w, h int, ch rune, style tcell.Style) {
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > m.viewW {
		w = m.viewW - x
	}
	if y+h > m.viewH {
		h = m.viewH - y
	}
	if w <= 0 || h <= 0 {
		return
	}
	for _, c := range m.clients {
		c.screen.FillArea(x, y, w, h, ch, style)
	}
}

func (m *mirrorScreen) Put(x, y int, str string, style tcell.Style) (string, int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		return "", 0
	}
	if len(str) > 1 || (len(str) == 1 && str[0] >= 0x80) {
		g := uniseg.NewGraphemes(str)
		if g.Next() && x+max(1, g.Width()) > m.viewW {
			return "", 0
		}
	}
	var rem string
	var width int
	for _, c := range m.clients {
		rem, width = c.screen.Put(x, y, str, style)
	}
	return rem, width
}

func (m *mirrorScreen) Get(x, y int) (string, tcell.Style, int) {
	if len(m.clients) == 0 || x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		return " ", tcell.StyleDefault, 1
	}
	return m.clients[0].screen.Get(x, y)
}

func (m *mirrorScreen) HideCursor() {
	for _, c := range m.clients {
		c.screen.HideCursor()
	}
}

func (m *mirrorScreen) ShowCursor(x, y int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		m.HideCursor()
		return
	}
	for _, c := range m.clients {
		c.screen.ShowCursor(x, y)
	}
}

func (m *mirrorScreen) SetCursorStyle(cs tcell.CursorStyle, color ...tcell.Color) {
	for _, c := range m.clients {
		c.screen.SetCursorStyle(cs, color...)
	}
}

func (m *mirrorScreen) Show() {
	switch len(m.clients) {
	case 0:
		return
	case 1:
		m.clients[0].screen.Show()
		return
	}
	var wg sync.WaitGroup
	for _, c := range m.clients {
		wg.Add(1)
		go func(scr tcell.Screen) {
			defer wg.Done()
			scr.Show()
		}(c.screen)
	}
	wg.Wait()
}

func (m *mirrorScreen) Sync() {
	switch len(m.clients) {
	case 0:
		return
	case 1:
		m.clients[0].screen.Sync()
		return
	}
	var wg sync.WaitGroup
	for _, c := range m.clients {
		wg.Add(1)
		go func(scr tcell.Screen) {
			defer wg.Done()
			scr.Sync()
		}(c.screen)
	}
	wg.Wait()
}

func (m *mirrorScreen) setMouseCapture(enabled bool) {
	for _, c := range m.clients {
		if enabled {
			c.screen.EnableMouse(defaultMouseFlags)
		} else {
			c.screen.DisableMouse()
		}
	}
}

func (m *mirrorScreen) disconnectedIDs() []uint64 {
	var ids []uint64
	for _, c := range m.clients {
		if c.remoteTTY == nil {
			continue
		}
		select {
		case <-c.remoteTTY.Disconnected():
			ids = append(ids, c.id)
		default:
		}
	}
	return ids
}

func pollClientEvents(id uint64, scr tcell.Screen, rtty *daemon.RemoteTty, out chan<- clientEvent, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	var discCh <-chan struct{}
	if rtty != nil {
		discCh = rtty.Disconnected()
	}
	evQ := scr.EventQ()
	for {
		select {
		case <-stop:
			return
		case <-discCh:
			select {
			case out <- clientEvent{clientID: id, closed: true}:
			case <-stop:
			}
			return
		case ev, ok := <-evQ:
			if !ok || ev == nil {
				select {
				case out <- clientEvent{clientID: id, closed: true}:
				case <-stop:
				}
				return
			}
			select {
			case out <- clientEvent{clientID: id, ev: ev}:
			case <-stop:
			}
		}
	}
}

func finalizeAttachedClient(c *attachedClient, reason, message string) {
	if c == nil {
		return
	}
	if c.stopPoll != nil {
		close(c.stopPoll)
	}
	if c.colorTTY != nil {
		c.colorTTY.SetOnChange(nil)
	}
	if c.remoteTTY != nil {
		c.remoteTTY.SetDetachNotice(reason, message, 0)
		deadline := 300 * time.Millisecond
		if reason == daemon.DetachDisconnect {
			deadline = 150 * time.Millisecond
		}
		_ = c.remoteTTY.SetWriteDeadline(time.Now().Add(deadline))
	}
	if c.colorTTY != nil {
		c.colorTTY.SetOnChange(nil)
		c.colorTTY.DisableColorSchemeNotifications()
	}
	if c.screen != nil {
		c.screen.Fini()
	}
	if c.remoteTTY != nil {
		_ = c.remoteTTY.Close()
	}
	if c.pollDone != nil {
		<-c.pollDone
	}
}

func (a *App) detachNoticeText(reason string, remaining int) string {
	id := ""
	if a.daemon != nil {
		id = a.daemon.ID()
	}
	root := ""
	if a.mgr != nil {
		root = a.mgr.Root()
	}
	label := "dodo daemon"
	if id != "" {
		label += " " + id
	}
	switch reason {
	case daemon.DetachBackground:
		if remaining > 0 {
			if root != "" {
				return fmt.Sprintf("Detached from %s (%s; %d other terminal(s) still attached). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label, root, remaining)
			}
			return fmt.Sprintf("Detached from %s (%d other terminal(s) still attached). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label, remaining)
		}
		if root != "" {
			return fmt.Sprintf("Detached from %s (still running in background for %s). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label, root)
		}
		return fmt.Sprintf("Detached from %s (still running in background). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label)
	case daemon.DetachShutdown:
		if id != "" && root != "" {
			return fmt.Sprintf("Dodo daemon %s stopped (%s).", id, root)
		}
		if id != "" {
			return fmt.Sprintf("Dodo daemon %s stopped.", id)
		}
		if root != "" {
			return fmt.Sprintf("Dodo daemon stopped (%s).", root)
		}
		return "Dodo daemon stopped."
	default:
		return ""
	}
}
