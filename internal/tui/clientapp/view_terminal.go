package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

type termPaneState struct {
	scrollOffset int
	selectedLine int
	inputMode    bool
}

// terminalView is a cohesive, independently testable sub-view for terminal pane
// rendering, input forwarding, scrolling, VT emulation, and live FollowPane
// streaming depending strictly on appport.TerminalIOPort.
type terminalView struct {
	mu                 sync.RWMutex
	port               appport.TerminalIOPort
	cb                 viewCallbacks
	minSeq             uint64
	terminal           appport.TerminalCapture
	terminals          map[string]appport.TerminalCapture
	paneStates         map[string]*termPaneState
	lineCount          int
	bodyH              int
	vts                map[string]*clientVTBuffer
	syncedSizes        map[string][2]int
	pendingResizes     map[string][2]int
	resizeWakeCh       chan struct{}
	resizeWorkerActive bool
	followedPaneUID    string
}

func newTerminalView(port appport.TerminalIOPort, cb viewCallbacks) *terminalView {
	return &terminalView{
		port:        port,
		cb:          cb,
		terminals:   make(map[string]appport.TerminalCapture),
		paneStates:  make(map[string]*termPaneState),
		vts:         make(map[string]*clientVTBuffer),
		syncedSizes: make(map[string][2]int),
	}
}

func (v *terminalView) ensurePaneStateLocked(paneUID string) *termPaneState {
	if v.paneStates == nil {
		v.paneStates = make(map[string]*termPaneState)
	}
	if paneUID == "" {
		paneUID = "_default"
	}
	st, ok := v.paneStates[paneUID]
	if !ok {
		st = &termPaneState{selectedLine: -1}
		v.paneStates[paneUID] = st
	}
	return st
}

// BeginFocus records the minimum refresh sequence eligible to overwrite captures.
func (v *terminalView) BeginFocus(seq uint64) {
	v.mu.Lock()
	if seq > v.minSeq {
		v.minSeq = seq
	}
	v.mu.Unlock()
}

// SelectPane updates active terminal capture cache for paneUID.
func (v *terminalView) SelectPane(paneUID string) {
	v.mu.Lock()
	v.terminal = v.terminals[paneUID]
	v.ensurePaneStateLocked(paneUID)
	v.mu.Unlock()
}

// PaneState returns the isolated scroll, selected line, and input mode for paneUID.
func (v *terminalView) PaneState(paneUID string) (scrollOffset, selectedLine int, inputMode bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	key := paneUID
	if key == "" {
		key = "_default"
	}
	if st := v.paneStates[key]; st != nil {
		return st.scrollOffset, st.selectedLine, st.inputMode
	}
	return 0, -1, false
}

// SetScrollOffset updates the terminal scroll offset for paneUID.
func (v *terminalView) SetScrollOffset(paneUID string, offset int) {
	if offset < 0 {
		offset = 0
	}
	v.mu.Lock()
	v.ensurePaneStateLocked(paneUID).scrollOffset = offset
	v.mu.Unlock()
}

// SetSelectedLine updates the highlighted terminal line index for paneUID.
func (v *terminalView) SetSelectedLine(paneUID string, line int) {
	v.mu.Lock()
	v.ensurePaneStateLocked(paneUID).selectedLine = line
	v.mu.Unlock()
}

// IsInputMode reports whether paneUID is currently in interactive terminal input mode.
func (v *terminalView) IsInputMode(paneUID string) bool {
	_, _, mode := v.PaneState(paneUID)
	return mode
}

// IsExited reports whether paneUID's cached terminal capture has exited.
func (v *terminalView) IsExited(paneUID string) bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.terminals[paneUID].Exited
}

// FollowedPaneUID returns the currently followed terminal pane UID.
func (v *terminalView) FollowedPaneUID() string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.followedPaneUID
}

// SetFollowedPaneUID sets the currently followed terminal pane UID.
func (v *terminalView) SetFollowedPaneUID(uid string) {
	v.mu.Lock()
	v.followedPaneUID = uid
	v.mu.Unlock()
}

// ClearSyncedSizes clears cached terminal resize dimensions so next Draw re-syncs.
func (v *terminalView) ClearSyncedSizes() {
	v.mu.Lock()
	clear(v.syncedSizes)
	v.mu.Unlock()
}

// EnterFocus activates interactive terminal key forwarding mode for a live terminal pane.
func (v *terminalView) EnterFocus(pane *appport.PaneInfo) bool {
	if pane == nil || pane.Kind != "terminal" {
		v.cb.persistentNotice("Focus a terminal pane to enter input mode")
		return false
	}
	v.mu.Lock()
	term := v.terminal
	if cached, ok := v.terminals[pane.UID]; ok {
		term = cached
	}
	if term.Exited || pane.State == "exited" {
		v.mu.Unlock()
		v.cb.persistentNotice("Cannot enter input mode: terminal exited")
		return false
	}
	v.ensurePaneStateLocked(pane.UID).inputMode = true
	v.mu.Unlock()
	v.cb.persistentNotice("Terminal input mode (Ctrl+\\ to exit)")
	return true
}

// ExitFocus leaves interactive terminal key forwarding mode for paneUID.
func (v *terminalView) ExitFocus(paneUID string) {
	v.mu.Lock()
	v.ensurePaneStateLocked(paneUID).inputMode = false
	v.mu.Unlock()
	v.cb.persistentNotice("Exited terminal input mode")
}

// Scroll adjusts the terminal scrollback offset for paneUID.
func (v *terminalView) Scroll(paneUID string, delta int) {
	v.mu.Lock()
	st := v.ensurePaneStateLocked(paneUID)
	next := st.scrollOffset + delta
	if next < 0 {
		next = 0
	}
	if v.bodyH > 0 {
		maxScroll := max(0, v.lineCount-v.bodyH)
		if next > maxScroll {
			next = maxScroll
		}
	}
	st.scrollOffset = next
	v.mu.Unlock()
}

// MoveSelection moves the selected terminal line cursor and keeps it inside the viewport.
func (v *terminalView) MoveSelection(paneUID string, delta int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	term := v.terminal
	if paneUID != "" {
		if cached, ok := v.terminals[paneUID]; ok {
			term = cached
		}
	}
	n := len(term.Lines)
	if n == 0 {
		return
	}
	st := v.ensurePaneStateLocked(paneUID)
	cur := st.selectedLine
	if cur < 0 || cur >= n {
		cur = n - 1
	} else {
		cur = max(0, min(n-1, cur+delta))
	}
	st.selectedLine = cur
	bodyH := v.bodyH
	if bodyH <= 0 {
		bodyH = 16
	}
	start := max(0, n-bodyH-st.scrollOffset)
	if cur < start {
		st.scrollOffset = max(0, n-bodyH-cur)
	} else if cur >= start+bodyH {
		st.scrollOffset = max(0, n-cur-1)
	}
}

// RefreshPanes captures terminal screens for visible terminal panes via appport.TerminalIOPort.
func (v *terminalView) RefreshPanes(ctx context.Context, targets []string, focusedPaneUID string, seq uint64) error {
	if v.port == nil {
		return nil
	}
	if len(targets) == 0 && focusedPaneUID != "" {
		targets = []string{focusedPaneUID}
	}
	var transientErr error
	for _, target := range targets {
		v.mu.RLock()
		followedWithVT := target != "" && target == v.followedPaneUID && v.vts[target] != nil
		v.mu.RUnlock()
		if followedWithVT {
			continue
		}
		capSnap, err := v.port.CapturePaneANSI(ctx, target, 40)
		if err != nil {
			capSnap, err = v.port.CapturePane(ctx, target, 40)
		}
		if err != nil {
			if transientErr == nil && isTransientRPCError(err) {
				transientErr = err
			}
			continue
		}
		v.mu.Lock()
		if seq != 0 && seq < v.minSeq {
			v.mu.Unlock()
			return nil
		}
		if target == v.followedPaneUID && v.vts[target] != nil {
			v.mu.Unlock()
			continue
		}
		v.terminals[target] = capSnap
		if target == focusedPaneUID || focusedPaneUID == "" {
			v.terminal = capSnap
		}
		v.mu.Unlock()
		v.cb.invalidateSearch(ViewTerminal)
	}
	return transientErr
}

// ForwardKey converts one tcell key event into an appport TerminalSendRequest
// and forwards it directly to target.
func (v *terminalView) ForwardKey(ctx context.Context, target string, ev *tcell.EventKey) error {
	if v.port == nil || ev == nil {
		return nil
	}
	if target == "" {
		return appport.NewError(appport.CodeNotFound, "no focused terminal pane")
	}

	req := appport.TerminalSendRequest{Target: target}
	switch ev.Key() {
	case tcell.KeyEnter:
		req.Args = []string{"Enter"}
	case tcell.KeyBackspace:
		req.Args = []string{"BSpace"}
	case tcell.KeyTab:
		req.Args = []string{"Tab"}
	case tcell.KeyEscape:
		req.Args = []string{"Escape"}
	case tcell.KeyUp:
		req.Args = []string{"Up"}
	case tcell.KeyDown:
		req.Args = []string{"Down"}
	case tcell.KeyLeft:
		req.Args = []string{"Left"}
	case tcell.KeyRight:
		req.Args = []string{"Right"}
	case tcell.KeyHome:
		req.Args = []string{"Home"}
	case tcell.KeyEnd:
		req.Args = []string{"End"}
	case tcell.KeyPgUp:
		req.Args = []string{"PageUp"}
	case tcell.KeyPgDn:
		req.Args = []string{"PageDown"}
	case tcell.KeyDelete:
		req.Args = []string{"DC"}
	case tcell.KeyCtrlC:
		req.Args = []string{"C-c"}
	case tcell.KeyCtrlD:
		req.Args = []string{"C-d"}
	case tcell.KeyCtrlZ:
		req.Args = []string{"C-z"}
	case tcell.KeyCtrlL:
		req.Args = []string{"C-l"}
	case tcell.KeyCtrlR:
		req.Args = []string{"C-r"}
	case tcell.KeyCtrlA:
		req.Args = []string{"C-a"}
	case tcell.KeyCtrlE:
		req.Args = []string{"C-e"}
	case tcell.KeyCtrlU:
		req.Args = []string{"C-u"}
	case tcell.KeyCtrlW:
		req.Args = []string{"C-w"}
	case tcell.KeyRune:
		s := ev.Str()
		if s == "" {
			return nil
		}
		if ev.Modifiers()&tcell.ModCtrl != 0 && len(s) == 1 {
			req.Args = []string{"C-" + strings.ToLower(s)}
		} else {
			req.Args = []string{s}
			req.Literal = true
		}
	default:
		return nil
	}
	if err := v.port.SendTerminalKeys(ctx, req); err != nil {
		v.cb.err(err)
		return err
	}
	return nil
}

// SendPaste forwards bracketed paste text into target.
func (v *terminalView) SendPaste(ctx context.Context, target, text string) error {
	if v.port == nil || text == "" {
		return nil
	}
	if target == "" {
		return appport.NewError(appport.CodeNotFound, "no focused terminal pane")
	}
	return v.port.SendTerminalKeys(ctx, appport.TerminalSendRequest{
		Target: target,
		Args:   []string{text},
		Paste:  true,
	})
}

// CollectSearchMatches scans ANSI-stripped lines of paneUID for lowerQ.
func (v *terminalView) CollectSearchMatches(paneUID, lowerQ string) []SearchMatch {
	v.mu.RLock()
	defer v.mu.RUnlock()
	term := v.terminal
	if paneUID != "" {
		if cached, ok := v.terminals[paneUID]; ok {
			term = cached
		}
	}
	var out []SearchMatch
	for li, raw := range term.Lines {
		plain := stripANSI(raw)
		for _, span := range findLineMatches(plain, lowerQ) {
			out = append(out, SearchMatch{
				View:    ViewTerminal,
				PaneUID: paneUID,
				LineIdx: li,
				ColByte: span[0],
				LenByte: span[1],
				Text:    plain,
				Snippet: plain[span[0] : span[0]+span[1]],
			})
		}
	}
	return out
}

// ScrollToMatch selects and centers lineIdx in paneUID.
func (v *terminalView) ScrollToMatch(paneUID string, lineIdx int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	term := v.terminal
	if paneUID != "" {
		if cached, ok := v.terminals[paneUID]; ok {
			term = cached
		}
	}
	bodyH := v.bodyH
	if bodyH <= 0 {
		bodyH = 16
	}
	total := len(term.Lines)
	maxScroll := max(0, total-bodyH)
	desiredStart := max(0, min(maxScroll, lineIdx-bodyH/2))
	st := v.ensurePaneStateLocked(paneUID)
	st.scrollOffset = max(0, total-bodyH-desiredStart)
	st.selectedLine = lineIdx
}

// ExtractCopyText returns the selected, cursor, or last non-empty visible terminal line.
func (v *terminalView) ExtractCopyText(paneUID string) (string, string) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	term := v.terminal
	if paneUID != "" {
		if cached, ok := v.terminals[paneUID]; ok {
			term = cached
		}
	}
	if len(term.Lines) == 0 {
		return "", ""
	}
	key := paneUID
	if key == "" {
		key = "_default"
	}
	var scroll int
	selectedLine := -1
	if st := v.paneStates[key]; st != nil {
		scroll = st.scrollOffset
		selectedLine = st.selectedLine
	}
	if selectedLine >= 0 && selectedLine < len(term.Lines) {
		line := strings.TrimRight(stripANSI(term.Lines[selectedLine]), " ")
		if line != "" {
			return line, "terminal line"
		}
	}
	if scroll == 0 {
		viewportStart := 0
		if term.Height > 0 && len(term.Lines) > term.Height {
			viewportStart = len(term.Lines) - term.Height
		}
		curIdx := viewportStart + term.CursorY
		if curIdx >= 0 && curIdx < len(term.Lines) {
			if line := strings.TrimRight(stripANSI(term.Lines[curIdx]), " "); line != "" {
				return line, "terminal line"
			}
		}
	}
	bodyH := v.bodyH
	if bodyH <= 0 {
		bodyH = len(term.Lines)
	}
	start := max(0, len(term.Lines)-bodyH-scroll)
	end := min(len(term.Lines)-1, start+bodyH-1)
	for i := end; i >= start; i-- {
		if line := strings.TrimRight(stripANSI(term.Lines[i]), " "); line != "" {
			return line, "terminal line"
		}
	}
	return "", ""
}

// Draw renders the terminal pane header, ANSI lines, search highlights, and cursor into r.
func (v *terminalView) Draw(scr tcell.Screen, r Rect, paneUID string, focused bool, th Theme, search SearchViewOverlay) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.RLock()
	term := v.terminal
	if paneUID != "" {
		if cached, ok := v.terminals[paneUID]; ok {
			term = cached
		}
	}
	key := paneUID
	if key == "" {
		key = "_default"
	}
	termScroll := 0
	termSel := -1
	paneInputMode := false
	if st := v.paneStates[key]; st != nil {
		termScroll = st.scrollOffset
		termSel = st.selectedLine
		paneInputMode = st.inputMode
	}
	v.mu.RUnlock()

	if th.Name == "" {
		th = DarkTheme()
	}
	inputMode := paneInputMode && focused
	bodyH := r.H - 1
	if bodyH > 0 && paneUID != "" && !term.Exited {
		v.QueueResize(paneUID, r.W, bodyH)
	}

	hdr := "Terminal capture"
	if term.Foreground != "" {
		hdr += " · " + term.Foreground
	}
	if term.Exited {
		hdr += fmt.Sprintf(" [EXITED %d]", term.ExitCode)
	} else if inputMode {
		hdr += " [INPUT MODE · Ctrl+\\ to exit]"
	} else {
		if termScroll > 0 {
			hdr += fmt.Sprintf(" [SCROLL -%d]", termScroll)
		}
		hdr += " (i: input mode)"
	}
	hdrStyle := th.TitleInactive
	if focused {
		hdrStyle = th.TitleActive
	}
	if inputMode {
		hdrStyle = th.TermInput
	}
	drawClippedText(scr, r.X, r.Y, r.W, hdr, hdrStyle)

	if bodyH <= 0 {
		return
	}
	lines := term.Lines
	maxScroll := max(0, len(lines)-bodyH)
	if inputMode {
		termScroll = 0
	} else if termScroll > maxScroll {
		termScroll = maxScroll
	}
	if focused {
		v.mu.Lock()
		v.lineCount = len(lines)
		v.bodyH = bodyH
		st := v.ensurePaneStateLocked(paneUID)
		if !inputMode && st.scrollOffset > maxScroll {
			st.scrollOffset = maxScroll
		}
		v.mu.Unlock()
	}
	start := max(0, len(lines)-bodyH-termScroll)
	for i := 0; i < bodyH && start+i < len(lines); i++ {
		lineIdx := start + i
		rowY := r.Y + 1 + i
		baseStyle := th.Base
		if !inputMode && focused && termSel == lineIdx {
			baseStyle = th.TermLineSel
			for x := r.X; x < r.X+r.W; x++ {
				scr.Put(x, rowY, " ", baseStyle)
			}
		}
		drawANSILineStyled(scr, r.X, rowY, r.W, lines[lineIdx], baseStyle)
		if search.Active && len(search.Matches) > 0 {
			var lineMatches []SearchMatch
			curLocal := -1
			for mi, m := range search.Matches {
				if m.LineIdx == lineIdx {
					if mi == search.Current {
						curLocal = len(lineMatches)
					}
					lineMatches = append(lineMatches, m)
				}
			}
			if len(lineMatches) > 0 {
				highlightLineMatches(scr, r.X, rowY, r.W, stripANSI(lines[lineIdx]), lineMatches, curLocal, 0, th)
			}
		}
	}
	if inputMode && term.CursorVisible {
		viewportStart := 0
		if term.Height > 0 && len(lines) > term.Height {
			viewportStart = len(lines) - term.Height
		}
		cx := r.X + term.CursorX
		cy := r.Y + 1 + (viewportStart + term.CursorY) - start
		if cx >= r.X && cx < r.X+r.W && cy >= r.Y+1 && cy < r.Y+r.H {
			ch, st, _ := scr.Get(cx, cy)
			if ch == "" {
				ch = " "
			}
			scr.Put(cx, cy, ch, st.Reverse(true))
		}
	}
}
