package tui

import (
	"fmt"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/tui/attach"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

func (m *mirrorScreen) remove(id uint64) (*attachedClient, bool) {
	for i, c := range m.clients {
		if c.id == id {
			m.clients = append(m.clients[:i], m.clients[i+1:]...)
			if m.lastActiveID == id {
				if len(m.clients) > 0 {
					m.lastActiveID = m.clients[len(m.clients)-1].id
				} else {
					m.lastActiveID = 0
				}
			}
			return c, m.recomputeSize()
		}
	}
	return nil, false
}

func (m *mirrorScreen) takeAll() []*attachedClient {
	all := m.clients
	m.clients = nil
	m.viewW, m.viewH = 0, 0
	m.lastActiveID = 0
	m.cells = nil
	return all
}

func (m *mirrorScreen) ensureBuffer() {
	want := m.viewW * m.viewH
	if want <= 0 {
		m.cells = nil
		return
	}
	if len(m.cells) != want {
		m.cells = make([]frameCell, want)
	}
}

func (m *mirrorScreen) recomputeSize() bool {
	if len(m.clients) == 0 {
		changed := m.viewW != 0 || m.viewH != 0
		m.viewW, m.viewH = 0, 0
		m.cells = nil
		return changed
	}
	for _, c := range m.clients {
		if !c.asyncRender && c.screen != nil {
			w, h := c.screen.Size()
			c.width, c.height = max(1, w), max(1, h)
		} else {
			if c.width < 1 {
				c.width = 1
			}
			if c.height < 1 {
				c.height = 1
			}
		}
	}

	var targetW, targetH int
	if m.policy == "latest" {
		active := m.find(m.lastActiveID)
		if active == nil {
			active = m.clients[len(m.clients)-1]
			m.lastActiveID = active.id
		}
		targetW, targetH = active.width, active.height
	} else {
		for i, c := range m.clients {
			if i == 0 || c.width < targetW {
				targetW = c.width
			}
			if i == 0 || c.height < targetH {
				targetH = c.height
			}
		}
	}

	changed := targetW != m.viewW || targetH != m.viewH
	m.viewW, m.viewH = targetW, targetH
	m.ensureBuffer()
	return changed
}

func (m *mirrorScreen) Size() (int, int) {
	return m.viewW, m.viewH
}

func (m *mirrorScreen) Fill(ch rune, style tcell.Style) {
	m.fillRune = ch
	m.fillStyle = style
	m.ensureBuffer()
	fillCell := frameCell{str: string(ch), style: style, width: 1}
	for i := range m.cells {
		m.cells[i] = fillCell
	}
	// Synchronous fallback for lightweight unit tests that don't run renderLoop.
	n := len(m.clients)
	for _, c := range m.clients {
		if c.asyncRender {
			continue
		}
		if c.width <= m.viewW && c.height <= m.viewH {
			c.screen.Fill(ch, style)
			continue
		}
		c.screen.Fill(' ', m.marginStyle)
		c.screen.FillArea(0, 0, min(c.width, m.viewW), min(c.height, m.viewH), ch, style)
		drawClientMarginOnScreen(c.screen, c.width, c.height, &frameSnapshot{
			viewW:       m.viewW,
			viewH:       m.viewH,
			clientCount: n,
			policyLabel: m.policy,
			marginStyle: m.marginStyle,
			borderStyle: m.borderStyle,
			mutedStyle:  m.mutedStyle,
			ascii:       m.ascii,
		})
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
	m.ensureBuffer()
	cell := frameCell{str: string(ch), style: style, width: 1}
	for row := y; row < y+h; row++ {
		off := row * m.viewW
		for col := x; col < x+w; col++ {
			m.cells[off+col] = cell
		}
	}
	for _, c := range m.clients {
		if c.asyncRender {
			continue
		}
		clW := min(w, c.width-x)
		clH := min(h, c.height-y)
		if clW > 0 && clH > 0 {
			c.screen.FillArea(x, y, clW, clH, ch, style)
		}
	}
}

func (m *mirrorScreen) Put(x, y int, str string, style tcell.Style) (string, int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		return "", 0
	}
	gw := 1
	rem := ""
	cellStr := str
	if len(str) == 0 {
		cellStr = " "
	} else if !fastSingleWidthGlyph(str) {
		g := uniseg.NewGraphemes(str)
		if g.Next() {
			cellStr = g.Str()
			gw = max(1, g.Width())
			if x+gw > m.viewW {
				return "", 0
			}
			rem = str[len(cellStr):]
		}
	}
	m.ensureBuffer()
	idx := y*m.viewW + x
	// Clear paired cell if overwriting part of a previous wide grapheme.
	if m.cells[idx].width == 0 && x > 0 {
		m.cells[idx-1] = frameCell{str: " ", style: m.fillStyle, width: 1}
	} else if m.cells[idx].width == 2 && x+1 < m.viewW {
		m.cells[idx+1] = frameCell{str: " ", style: m.fillStyle, width: 1}
	}
	m.cells[idx] = frameCell{str: cellStr, style: style, width: uint8(min(2, gw))}
	if gw == 2 && x+1 < m.viewW {
		if m.cells[idx+1].width == 2 && x+2 < m.viewW {
			m.cells[idx+2] = frameCell{str: " ", style: m.fillStyle, width: 1}
		}
		m.cells[idx+1] = frameCell{width: 0}
	}

	for _, c := range m.clients {
		if c.asyncRender {
			continue
		}
		if x+gw <= c.width && y < c.height {
			rem, gw = c.screen.Put(x, y, str, style)
		}
	}
	return rem, gw
}

func (m *mirrorScreen) Get(x, y int) (string, tcell.Style, int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		return " ", tcell.StyleDefault, 1
	}
	idx := y*m.viewW + x
	if idx >= 0 && idx < len(m.cells) {
		c := m.cells[idx]
		return c.str, c.style, int(c.width)
	}
	if len(m.clients) == 0 || m.clients[0].asyncRender {
		return " ", tcell.StyleDefault, 1
	}
	return m.clients[0].screen.Get(x, y)
}

func (m *mirrorScreen) HideCursor() {
	m.cursorVisible = false
	for _, c := range m.clients {
		if !c.asyncRender {
			c.screen.HideCursor()
		}
	}
}

func (m *mirrorScreen) ShowCursor(x, y int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		m.HideCursor()
		return
	}
	m.cursorVisible = true
	m.cursorX = x
	m.cursorY = y
	for _, c := range m.clients {
		if !c.asyncRender {
			if x < c.width && y < c.height {
				c.screen.ShowCursor(x, y)
			} else {
				c.screen.HideCursor()
			}
		}
	}
}

func (m *mirrorScreen) SetCursorStyle(cs tcell.CursorStyle, color ...tcell.Color) {
	m.cursorStyle = cs
	m.cursorColors = append(m.cursorColors[:0], color...)
	for _, c := range m.clients {
		if !c.asyncRender {
			c.screen.SetCursorStyle(cs, color...)
		}
	}
}

func (m *mirrorScreen) buildSnapshot() *frameSnapshot {
	if m.viewW <= 0 || m.viewH <= 0 || len(m.cells) != m.viewW*m.viewH {
		return nil
	}
	cellsCopy := make([]frameCell, len(m.cells))
	copy(cellsCopy, m.cells)
	var colorsCopy []tcell.Color
	if len(m.cursorColors) > 0 {
		colorsCopy = append([]tcell.Color(nil), m.cursorColors...)
	}
	return &frameSnapshot{
		viewW:         m.viewW,
		viewH:         m.viewH,
		clientCount:   len(m.clients),
		policyLabel:   m.policy,
		fillRune:      m.fillRune,
		fillStyle:     m.fillStyle,
		marginStyle:   m.marginStyle,
		borderStyle:   m.borderStyle,
		mutedStyle:    m.mutedStyle,
		ascii:         m.ascii,
		cells:         cellsCopy,
		cursorVisible: m.cursorVisible,
		cursorX:       m.cursorX,
		cursorY:       m.cursorY,
		cursorStyle:   m.cursorStyle,
		cursorColors:  colorsCopy,
		imeAnchor:     m.imeAnchor,
	}
}

func (m *mirrorScreen) present(forceSync bool) {
	if len(m.clients) == 0 {
		return
	}
	var snap *frameSnapshot
	for _, c := range m.clients {
		if c.asyncRender {
			if snap == nil {
				snap = m.buildSnapshot()
			}
			c.enqueueFrame(snap, forceSync)
			continue
		}
		if !m.cursorVisible {
			showScreenWithIMEAnchor(c.screen, forceSync, m.imeAnchor, m.viewW, m.viewH)
		} else if forceSync {
			c.screen.Sync()
		} else {
			c.screen.Show()
		}
	}
}

func (m *mirrorScreen) Show() {
	m.present(false)
}

func (m *mirrorScreen) Sync() {
	m.present(true)
}

func (m *mirrorScreen) setMouseCapture(enabled bool) {
	op := clientCtrlOp{kind: clientCtrlMouse, enable: enabled}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) showNotification(title, body string) {
	op := clientCtrlOp{kind: clientCtrlNotify, title: title, body: body}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) setClipboard(data []byte) {
	if len(data) == 0 {
		return
	}
	cp := append([]byte(nil), data...)
	op := clientCtrlOp{kind: clientCtrlClipboard, data: cp}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) writeRawOSC(seq []byte) {
	if len(seq) == 0 {
		return
	}
	cp := append([]byte(nil), seq...)
	op := clientCtrlOp{kind: clientCtrlRawOSC, data: cp}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) anyClientASCII() bool {
	for _, c := range m.clients {
		if c.ascii {
			return true
		}
	}
	return false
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

func pollClientEvents(id uint64, scr tcell.Screen, rtty *attach.RemoteTty, out chan<- clientEvent, stop <-chan struct{}, done chan<- struct{}) {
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
	finalizeAttachedClientWithCode(c, reason, message, 0)
}

func finalizeAttachedClientWithCode(c *attachedClient, reason, message string, exitCode int) {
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
		notice := daemon.DetachPayload{Reason: reason, Message: message, ExitCode: exitCode}
		if c.switchRoot != "" && reason == daemon.DetachBackground {
			notice = daemon.DetachPayload{Reason: daemon.DetachProject, ProjectRoot: c.switchRoot}
			if c.view != nil {
				notice.ProjectView = c.view.projectView()
				notice.ViewWorkspace = c.view.wsID
				notice.ViewTab = c.view.tabByWS[c.view.wsID]
			}
		}
		c.remoteTTY.SetDetachPayload(notice)
		deadline := 300 * time.Millisecond
		if reason == daemon.DetachDisconnect {
			deadline = 150 * time.Millisecond
		}
		_ = c.remoteTTY.SetWriteDeadline(time.Now().Add(deadline))
	}
	// Stop renderLoop BEFORE calling c.screen.Fini() so c.screen stays single-owned.
	c.stopRenderLoop()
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
	if wq := a.workspaceQueryPort(); wq != nil {
		root = wq.Root()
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
		base := "Dodo daemon stopped."
		if id != "" && root != "" {
			base = fmt.Sprintf("Dodo daemon %s stopped (%s).", id, root)
		} else if id != "" {
			base = fmt.Sprintf("Dodo daemon %s stopped.", id)
		} else if root != "" {
			base = fmt.Sprintf("Dodo daemon stopped (%s).", root)
		}
		if exitErr := a.LastSessionExitError(); exitErr != nil {
			return base + "\nError: " + exitErr.Error()
		}
		return base
	default:
		return ""
	}
}
