package terminal

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// --- Thread-Safe Narrow Fake Ports ---

type resizeCall struct {
	target string
	cols   int
	rows   int
}

type fakeTermIO struct {
	mu        sync.Mutex
	sentKeys  []appport.TerminalSendRequest
	resizes   []resizeCall
	resizeErr error
	sendErr   error
	onSend    func(req appport.TerminalSendRequest) error
}

func (f *fakeTermIO) CapturePane(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{}, nil
}

func (f *fakeTermIO) CapturePaneANSI(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{}, nil
}

func (f *fakeTermIO) SendTerminalInput(context.Context, string, string, bool) error {
	return nil
}

func (f *fakeTermIO) SendTerminalKeys(_ context.Context, req appport.TerminalSendRequest) error {
	f.mu.Lock()
	cb := f.onSend
	f.mu.Unlock()
	if cb != nil {
		if err := cb(req); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sentKeys = append(f.sentKeys, req)
	return f.sendErr
}

func (f *fakeTermIO) ResizeTerminal(_ context.Context, target string, cols, rows int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, resizeCall{target: target, cols: cols, rows: rows})
	return f.resizeErr
}

func (f *fakeTermIO) FollowPane(context.Context, appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	ch := make(chan appport.EventEnvelope)
	close(ch)
	return ch, func() {}, nil
}

func (f *fakeTermIO) keysSnapshot() []appport.TerminalSendRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]appport.TerminalSendRequest, len(f.sentKeys))
	copy(out, f.sentKeys)
	return out
}

func (f *fakeTermIO) resizesSnapshot() []resizeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]resizeCall, len(f.resizes))
	copy(out, f.resizes)
	return out
}

type focusCall struct {
	target  string
	focused bool
}

type fakeTermStream struct {
	mu           sync.Mutex
	scrollReqs   []appport.TerminalScrollbackRequest
	scrollRows   []appport.TerminalDirtyRow // absolute indexed 0..N-1
	scrollWidth  int
	scrollHeight int
	scrollSBLen  int
	scrollCWD    string
	mouseReqs    []appport.TerminalMouseRequest
	focusCalls   []focusCall
	tabs         []appport.TerminalTabInfo
	nextTabID    int
	newTabCalls  int
	switchedTo   []int
	closedTabs   []int
	restartCalls int
	restartErr   error
}

func (f *fakeTermStream) StreamTerminal(context.Context, appport.TerminalStreamRequest) (<-chan appport.TerminalFrame, func(), error) {
	ch := make(chan appport.TerminalFrame)
	close(ch)
	return ch, func() {}, nil
}

func (f *fakeTermStream) FetchTerminalScrollback(_ context.Context, req appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scrollReqs = append(f.scrollReqs, req)

	total := len(f.scrollRows)
	start := req.Offset
	if start < 0 {
		start = max(0, total+start)
	}
	if start > total {
		start = total
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	end := min(total, start+limit)
	var rows []appport.TerminalDirtyRow
	for i := start; i < end; i++ {
		r := f.scrollRows[i]
		r.Y = i
		rows = append(rows, r)
	}
	w := f.scrollWidth
	if w <= 0 {
		w = 80
	}
	h := f.scrollHeight
	if h <= 0 {
		h = 10
	}
	return appport.TerminalScrollbackPage{
		PaneUID:       req.Target,
		Width:         w,
		Height:        h,
		ScrollbackLen: f.scrollSBLen,
		TotalRows:     total,
		StartRow:      start,
		CWD:           f.scrollCWD,
		Rows:          rows,
	}, nil
}

func (f *fakeTermStream) SendTerminalMouse(_ context.Context, req appport.TerminalMouseRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mouseReqs = append(f.mouseReqs, req)
	return nil
}

func (f *fakeTermStream) SendTerminalFocus(_ context.Context, target string, focused bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.focusCalls = append(f.focusCalls, focusCall{target: target, focused: focused})
	return nil
}

func (f *fakeTermStream) ListTerminalTabs(_ context.Context, _ string) ([]appport.TerminalTabInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]appport.TerminalTabInfo, len(f.tabs))
	copy(out, f.tabs)
	return out, nil
}

func (f *fakeTermStream) NewTerminalTab(_ context.Context, _, title string) (appport.TerminalTabInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.newTabCalls++
	f.nextTabID++
	if title == "" {
		title = fmt.Sprintf("tab-%d", len(f.tabs)+1)
	}
	for i := range f.tabs {
		f.tabs[i].Active = false
	}
	tab := appport.TerminalTabInfo{
		ID:     100 + f.nextTabID,
		Index:  len(f.tabs),
		Title:  title,
		Active: true,
	}
	f.tabs = append(f.tabs, tab)
	return tab, nil
}

func (f *fakeTermStream) SwitchTerminalTab(_ context.Context, _ string, tabIndex int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchedTo = append(f.switchedTo, tabIndex)
	for i := range f.tabs {
		f.tabs[i].Active = i == tabIndex
	}
	return nil
}

func (f *fakeTermStream) CloseTerminalTab(_ context.Context, _ string, tabIndex int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closedTabs = append(f.closedTabs, tabIndex)
	if tabIndex >= 0 && tabIndex < len(f.tabs) {
		f.tabs = append(f.tabs[:tabIndex], f.tabs[tabIndex+1:]...)
		for i := range f.tabs {
			f.tabs[i].Index = i
			f.tabs[i].Active = i == 0
		}
	}
	return nil
}

func (f *fakeTermStream) RestartTerminalTab(_ context.Context, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restartCalls++
	return f.restartErr
}

// --- Deterministic Synchronous Test Driver ---

type openFileCall struct {
	path string
	line int
}

type notifyCall struct {
	kind string
	text string
}

type termHarness struct {
	m        *Model
	io       *fakeTermIO
	stream   *fakeTermStream
	ctx      pane.Context
	surface  *render.BufferSurface
	hits     *render.HitMap
	copied   []string
	notified []notifyCall
	opened   []openFileCall
	imeX     int
	imeY     int
	imeOK    bool
}

func newTermHarness(w, h int) *termHarness {
	ioPort := &fakeTermIO{}
	streamPort := &fakeTermStream{}
	m := New("pn_term_1", 1, ioPort, streamPort)
	th := &termHarness{
		m:       m,
		io:      ioPort,
		stream:  streamPort,
		surface: render.NewBufferSurface(w, h),
		hits:    render.NewHitMap(),
	}
	th.ctx = pane.Context{
		PaneID:      1,
		PaneUID:     "pn_term_1",
		WorkspaceID: 1,
		Title:       "zsh",
		Focused:     true,
		Width:       w,
		Height:      h,
		Theme:       theme.DarkTheme(),
		CopyText: func(text string) {
			th.copied = append(th.copied, text)
		},
		Notify: func(kind, text string) {
			th.notified = append(th.notified, notifyCall{kind: kind, text: text})
		},
		OpenFile: func(path string, line int) {
			th.opened = append(th.opened, openFileCall{path: path, line: line})
		},
	}
	return th
}

func (h *termHarness) send(msg runtime.Msg) {
	cmd := h.m.Update(msg, h.ctx)
	h.drain(cmd)
}

func (h *termHarness) sendNoDrain(msg runtime.Msg) runtime.Cmd {
	return h.m.Update(msg, h.ctx)
}

func (h *termHarness) drain(cmd runtime.Cmd) {
	queue := []runtime.Cmd{}
	if cmd != nil {
		queue = append(queue, cmd)
	}
	steps := 0
	for len(queue) > 0 && steps < 200 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil {
			continue
		}
		msgs := execCmd(context.Background(), cur)
		for _, msg := range msgs {
			if msg == nil {
				continue
			}
			steps++
			if next := h.m.Update(msg, h.ctx); next != nil {
				queue = append(queue, next)
			}
		}
	}
}

func execCmd(ctx context.Context, cmd runtime.Cmd) []runtime.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd(ctx)
	if msg == nil {
		return nil
	}
	switch m := msg.(type) {
	case runtime.BatchMsg:
		var out []runtime.Msg
		for _, sub := range m {
			out = append(out, execCmd(ctx, sub)...)
		}
		return out
	case runtime.SequenceMsg:
		var out []runtime.Msg
		for _, sub := range m {
			out = append(out, execCmd(ctx, sub)...)
		}
		return out
	default:
		return []runtime.Msg{msg}
	}
}

func (h *termHarness) draw() {
	h.surface.Clear(tcell.StyleDefault)
	h.hits.Clear()
	c := render.NewCanvas(h.surface)
	h.m.View(c, h.hits, h.ctx)
	h.imeX, h.imeY, h.imeOK = c.IMEAnchor()
}

func (h *termHarness) sendKey(key tcell.Key, str string, mod tcell.ModMask) {
	h.send(runtime.KeyMsg{EventKey: tcell.NewEventKey(key, str, mod)})
}

func (h *termHarness) sendMouse(x, y int, btn tcell.ButtonMask, mod tcell.ModMask) {
	h.send(runtime.MouseMsg{EventMouse: tcell.NewEventMouse(x, y, btn, mod)})
}

// --- Tests ---

func TestFullAndDirtyRowFramePatchingStylesAndWideGlyphs(t *testing.T) {
	h := newTermHarness(24, 6)

	trueFG := appport.TermColorTrueColor | 0xFF55AA
	idxBG := appport.TermColorIndexed | 24
	attrs := appport.TermAttrBold | appport.TermAttrItalic | appport.TermAttrCurlyUnderline | appport.TermAttrStrike

	// Ignore frame targeting a different pane UID.
	h.send(store.TerminalFrameMsg{
		PaneUID: "other_pane",
		Frame: appport.TerminalFrame{
			PaneUID: "other_pane",
			Full:    true,
			Width:   24,
			Height:  6,
			Rows:    []appport.TerminalDirtyRow{{Y: 0, Runs: []appport.TerminalRun{{Text: "WRONG"}}}},
		},
	})

	// Full initial frame with truecolor, 256-color, attrs, wide CJK and emoji.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			FeedSeq: 1,
			Full:    true,
			Width:   24,
			Height:  6,
			Title:   "nvim",
			CursorX: 4,
			CursorY: 1,
			Rows: []appport.TerminalDirtyRow{
				{
					Y: 0,
					Runs: []appport.TerminalRun{
						{Text: "Hi", FG: trueFG, BG: idxBG, Attrs: attrs},
						{Text: " 中文🚀"},
					},
				},
				{Y: 1, Runs: []appport.TerminalRun{{Text: "row one untouched"}}},
				{Y: 2, Runs: []appport.TerminalRun{{Text: "row two original"}}},
			},
		},
	})
	h.draw()

	if h.m.Kind() != "terminal" || h.m.PaneUID() != "pn_term_1" {
		t.Fatalf("unexpected identity: kind=%q uid=%q", h.m.Kind(), h.m.PaneUID())
	}
	if h.m.Title() != "nvim" {
		t.Fatalf("Title() = %q, want nvim", h.m.Title())
	}
	if got := h.surface.RowText(0); got != "Hi 中文🚀" {
		t.Fatalf("row 0 = %q, want %q", got, "Hi 中文🚀")
	}
	if got := h.surface.RowText(1); got != "row one untouched" {
		t.Fatalf("row 1 = %q, want %q", got, "row one untouched")
	}

	// Verify decoded truecolor FG, 256-color BG, and cell attributes.
	c0, ok := h.surface.CellAt(0, 0)
	if !ok || c0.Main != 'H' {
		t.Fatalf("cell(0,0) = %+v, ok=%v", c0, ok)
	}
	if c0.Style.GetForeground() != tcell.NewRGBColor(0xFF, 0x55, 0xAA) {
		t.Fatalf("fg = %v, want truecolor #FF55AA", c0.Style.GetForeground())
	}
	if c0.Style.GetBackground() != tcell.PaletteColor(24) {
		t.Fatalf("bg = %v, want palette 24", c0.Style.GetBackground())
	}
	if !c0.Style.HasBold() || !c0.Style.HasItalic() || !c0.Style.HasStrikeThrough() {
		t.Fatalf("expected bold+italic+strike on cell(0,0), got style=%+v", c0.Style)
	}
	if c0.Style.GetUnderlineStyle() != tcell.UnderlineStyleCurly {
		t.Fatalf("underline = %v, want curly", c0.Style.GetUnderlineStyle())
	}

	// Verify wide CJK cell ('中' at col 3 -> width 2, col 4 -> width 0).
	cCJK, _ := h.surface.CellAt(3, 0)
	cCont, _ := h.surface.CellAt(4, 0)
	if cCJK.Main != '中' || cCJK.Width != 2 || cCont.Width != 0 {
		t.Fatalf("wide CJK invariant broken: lead=%+v cont=%+v", cCJK, cCont)
	}

	// Verify IME anchor matches focused live cursor (4, 1).
	if !h.imeOK || h.imeX != 4 || h.imeY != 1 {
		t.Fatalf("IMEAnchor = (%d, %d, %v), want (4, 1, true)", h.imeX, h.imeY, h.imeOK)
	}

	// Incremental dirty-row frame updates ONLY row 2 while leaving rows 0 and 1 intact.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			FeedSeq: 2,
			Full:    false,
			Width:   24,
			Height:  6,
			CursorX: 2,
			CursorY: 2,
			Rows: []appport.TerminalDirtyRow{
				{Y: 2, Runs: []appport.TerminalRun{{Text: "row two PATCHED"}}},
			},
		},
	})
	h.draw()

	if got := h.surface.RowText(0); got != "Hi 中文🚀" {
		t.Fatalf("row 0 changed after dirty patch: %q", got)
	}
	if got := h.surface.RowText(1); got != "row one untouched" {
		t.Fatalf("row 1 changed after dirty patch: %q", got)
	}
	if got := h.surface.RowText(2); got != "row two PATCHED" {
		t.Fatalf("row 2 = %q, want %q", got, "row two PATCHED")
	}

	// Theme switch re-decodes default cells cleanly without losing text.
	h.ctx.Theme = theme.LightTheme()
	h.draw()
	cPlain, _ := h.surface.CellAt(0, 1)
	if cPlain.Style.GetBackground() != theme.LightTheme().Surface0 {
		t.Fatalf("expected light theme Surface0 after theme switch, got %v", cPlain.Style.GetBackground())
	}
}

func TestLiveCursorShapesHiddenAndIMEAnchor(t *testing.T) {
	h := newTermHarness(20, 5)
	sendFrame := func(hidden bool, shape uint8, cx, cy int) {
		h.send(store.TerminalFrameMsg{
			PaneUID: "pn_term_1",
			Frame: appport.TerminalFrame{
				PaneUID: "pn_term_1",
				Full:    true,
				Width:   20,
				Height:  5,
				CursorX: cx,
				CursorY: cy,
				Modes: appport.TerminalModes{
					CursorHidden: hidden,
					CursorShape:  shape,
				},
				Rows: []appport.TerminalDirtyRow{
					{Y: 0, Runs: []appport.TerminalRun{{Text: "abc"}}},
				},
			},
		})
	}

	// 1. Block cursor (shape=0) -> reversed cell + IME anchor.
	sendFrame(false, 0, 1, 0)
	h.draw()
	c, _ := h.surface.CellAt(1, 0)
	if !c.Style.HasReverse() {
		t.Fatalf("expected reverse style for block cursor, got %+v", c.Style)
	}
	if !h.imeOK || h.imeX != 1 || h.imeY != 0 {
		t.Fatalf("expected IME anchor (1,0), got (%d,%d,%v)", h.imeX, h.imeY, h.imeOK)
	}

	// 2. Underline cursor (shape=1) -> solid underline.
	sendFrame(false, 1, 1, 0)
	h.draw()
	c, _ = h.surface.CellAt(1, 0)
	if c.Style.GetUnderlineStyle() != tcell.UnderlineStyleSolid {
		t.Fatalf("expected solid underline for shape=1, got %v", c.Style.GetUnderlineStyle())
	}

	// 3. Bar cursor (shape=2) on blank cell -> renders bar glyph '▏'.
	sendFrame(false, 2, 5, 0)
	h.draw()
	c, _ = h.surface.CellAt(5, 0)
	if c.Main != '▏' {
		t.Fatalf("expected bar cursor glyph '▏' on space cell, got %q", c.Main)
	}

	// 4. CursorHidden -> no software cursor and no IME anchor.
	sendFrame(true, 0, 1, 0)
	h.draw()
	c, _ = h.surface.CellAt(1, 0)
	if c.Style.HasReverse() {
		t.Fatalf("cursor should not be drawn when CursorHidden=true")
	}
	if h.imeOK {
		t.Fatalf("IME anchor should not be set when CursorHidden=true")
	}

	// 5. Unfocused pane -> does not set IME anchor and does not draw dotted underline cursor artifact.
	h.ctx.Focused = false
	sendFrame(false, 0, 1, 0)
	h.draw()
	if h.imeOK {
		t.Fatalf("unfocused pane must not claim IME anchor")
	}
	c, _ = h.surface.CellAt(1, 0)
	if c.Style.GetUnderlineStyle() != tcell.UnderlineStyleNone || c.Style.HasReverse() {
		t.Fatalf("unfocused pane must not render cursor highlight or dotted underline, got style=%+v", c.Style)
	}
}

func TestSidebandSignalsProgressAndExitedRestartBanner(t *testing.T) {
	h := newTermHarness(50, 6)

	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:        "pn_term_1",
			Full:           true,
			Width:          50,
			Height:         6,
			ClipboardOSC52: "copied-from-osc52",
			NotifyTitle:    "Build",
			NotifyBody:     "Succeeded",
			ProgressState:  1,
			ProgressValue:  75,
			Rows:           []appport.TerminalDirtyRow{{Y: 0, Runs: []appport.TerminalRun{{Text: "compiling..."}}}},
		},
	})

	if len(h.copied) != 1 || h.copied[0] != "copied-from-osc52" {
		t.Fatalf("OSC 52 clipboard = %#v, want [copied-from-osc52]", h.copied)
	}
	if len(h.notified) != 1 || h.notified[0].text != "Build: Succeeded" {
		t.Fatalf("Notify = %#v, want Build: Succeeded", h.notified)
	}
	if badge := h.m.Badge(); !strings.Contains(badge, "75%") {
		t.Fatalf("Badge() = %q, want progress percentage 75%%", badge)
	}

	// Indeterminate progress indicator.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame:   appport.TerminalFrame{PaneUID: "pn_term_1", ProgressState: 3},
	})
	if badge := h.m.Badge(); !strings.Contains(badge, "BUSY") {
		t.Fatalf("Badge() = %q, want BUSY indicator", badge)
	}

	// Exited frame shows exited banner and clickable Restart button.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:  "pn_term_1",
			Full:     true,
			Width:    50,
			Height:   6,
			Exited:   true,
			ExitCode: 2,
			Rows:     []appport.TerminalDirtyRow{{Y: 0, Runs: []appport.TerminalRun{{Text: "fatal: error"}}}},
		},
	})
	h.draw()

	if h.m.AcceptsRawKeys() {
		t.Fatalf("exited live pane should not require raw keys")
	}
	if badge := h.m.Badge(); !strings.Contains(badge, "EXITED 2") {
		t.Fatalf("Badge() = %q, want EXITED 2", badge)
	}
	bannerRow := h.surface.RowText(5)
	if !strings.Contains(bannerRow, "exited") || !strings.Contains(bannerRow, "Restart") {
		t.Fatalf("exited banner row = %q, want exited status + Restart button", bannerRow)
	}

	// Click Restart HitButton target.
	var restartTarget render.HitTarget
	found := false
	for _, ht := range h.hits.Targets() {
		if ht.Kind == render.HitButton && strings.HasSuffix(ht.ID, ":restart") {
			restartTarget = ht
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected Restart HitButton in HitMap, got %+v", h.hits.Targets())
	}
	h.sendMouse(restartTarget.Rect.X+1, restartTarget.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(restartTarget.Rect.X+1, restartTarget.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if h.stream.restartCalls != 1 {
		t.Fatalf("restartCalls after button click = %d, want 1", h.stream.restartCalls)
	}

	// Also verify Enter and 'r' trigger RestartTerminalTab when exited.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame:   appport.TerminalFrame{PaneUID: "pn_term_1", Exited: true, ExitCode: 0},
	})
	h.sendKey(tcell.KeyEnter, "", tcell.ModNone)
	if h.stream.restartCalls != 2 {
		t.Fatalf("restartCalls after Enter = %d, want 2", h.stream.restartCalls)
	}
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame:   appport.TerminalFrame{PaneUID: "pn_term_1", Exited: true, ExitCode: 1},
	})
	h.sendKey(tcell.KeyRune, "r", tcell.ModNone)
	if h.stream.restartCalls != 3 {
		t.Fatalf("restartCalls after 'r' = %d, want 3", h.stream.restartCalls)
	}
}

func TestKeyPasteAndLiteralCtrlBForwarding(t *testing.T) {
	h := newTermHarness(80, 24)
	if !h.m.AcceptsRawKeys() {
		t.Fatal("AcceptsRawKeys() must be true in live mode")
	}

	cases := []struct {
		key     tcell.Key
		str     string
		mod     tcell.ModMask
		wantArg string
		literal bool
	}{
		{tcell.KeyRune, "a", tcell.ModNone, "a", true},
		{tcell.KeyRune, "中", tcell.ModNone, "中", true},
		{tcell.KeyEnter, "", tcell.ModNone, "Enter", false},
		{tcell.KeyEnter, "", tcell.ModShift, "S-Enter", false},
		{tcell.KeyTab, "", tcell.ModNone, "Tab", false},
		{tcell.KeyBacktab, "", tcell.ModShift, "BTab", false},
		{tcell.KeyBackspace, "", tcell.ModNone, "BSpace", false},
		{tcell.KeyBackspace2, "", tcell.ModNone, "BSpace", false},
		{tcell.KeyEsc, "", tcell.ModNone, "Escape", false},
		{tcell.KeyUp, "", tcell.ModNone, "Up", false},
		{tcell.KeyDown, "", tcell.ModShift, "S-Down", false},
		{tcell.KeyLeft, "", tcell.ModCtrl, "C-Left", false},
		{tcell.KeyRight, "", tcell.ModAlt, "M-Right", false},
		{tcell.KeyCtrlA, "", tcell.ModCtrl, "C-a", false},
		{tcell.KeyCtrlC, "", tcell.ModCtrl, "C-c", false},
		{tcell.KeyCtrlZ, "", tcell.ModCtrl, "C-z", false},
		{tcell.KeyRune, "x", tcell.ModAlt, "M-x", false},
		{tcell.KeyF1, "", tcell.ModNone, "F1", false},
		{tcell.KeyF12, "", tcell.ModCtrl, "C-F12", false},
	}
	for _, tc := range cases {
		h.sendKey(tc.key, tc.str, tc.mod)
	}

	// Literal Ctrl+B via FocusActionMsg.
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "literal_ctrl_b"})

	// Bracketed paste via PasteMsg.
	h.send(runtime.PasteMsg{Text: "echo hello\necho world"})

	got := h.io.keysSnapshot()
	if len(got) != len(cases)+2 {
		t.Fatalf("sentKeys count = %d, want %d: %+v", len(got), len(cases)+2, got)
	}
	for i, tc := range cases {
		req := got[i]
		if req.Target != "pn_term_1" || req.Literal != tc.literal || req.Paste || len(req.Args) != 1 || req.Args[0] != tc.wantArg {
			t.Errorf("case %d: got %+v, want arg=%q literal=%v", i, req, tc.wantArg, tc.literal)
		}
	}

	ctrlB := got[len(cases)]
	if len(ctrlB.Args) != 1 || ctrlB.Args[0] != "C-b" || ctrlB.Literal || ctrlB.Paste {
		t.Fatalf("literal_ctrl_b sent %+v, want C-b", ctrlB)
	}

	paste := got[len(cases)+1]
	if !paste.Paste || len(paste.Args) != 1 || paste.Args[0] != "echo hello\necho world" {
		t.Fatalf("PasteMsg sent %+v, want Paste=true with pasted text", paste)
	}
}

func TestMouseForwardingScrollbackPagingAndDragSelect(t *testing.T) {
	h := newTermHarness(30, 5)
	h.stream.scrollWidth = 30
	h.stream.scrollHeight = 5
	h.stream.scrollSBLen = 10
	for i := 0; i < 15; i++ {
		h.stream.scrollRows = append(h.stream.scrollRows, appport.TerminalDirtyRow{
			Y:    i,
			Runs: []appport.TerminalRun{{Text: fmt.Sprintf("hist-line-%02d", i)}},
		})
	}

	// 1. Enable DEC MouseMode=2 (drag tracking) -> clicks, drags, releases, wheel forward to stream.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:       "pn_term_1",
			Full:          true,
			Width:         30,
			Height:        5,
			ScrollbackLen: 10,
			Modes:         appport.TerminalModes{MouseMode: 2, MouseSGR: true},
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "hello world terminal"}}},
				{Y: 1, Runs: []appport.TerminalRun{{Text: "second line 日本語"}}},
			},
		},
	})
	h.draw()

	h.sendMouse(4, 1, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(8, 1, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(8, 1, tcell.ButtonNone, tcell.ModNone)
	h.sendMouse(5, 2, tcell.WheelUp, tcell.ModNone)
	h.sendMouse(5, 2, tcell.ButtonNone, tcell.ModNone)

	if len(h.stream.mouseReqs) != 4 {
		t.Fatalf("mouseReqs = %+v, want 4 (press, move, release, wheel_up)", h.stream.mouseReqs)
	}
	if h.stream.mouseReqs[0].Kind != "press" || h.stream.mouseReqs[0].Button != 1 || h.stream.mouseReqs[0].X != 4 || h.stream.mouseReqs[0].Y != 1 {
		t.Fatalf("press req = %+v", h.stream.mouseReqs[0])
	}
	if h.stream.mouseReqs[1].Kind != "move" || h.stream.mouseReqs[1].X != 8 {
		t.Fatalf("drag move req = %+v", h.stream.mouseReqs[1])
	}
	if h.stream.mouseReqs[2].Kind != "release" || h.stream.mouseReqs[2].Button != 1 {
		t.Fatalf("release req = %+v", h.stream.mouseReqs[2])
	}
	if h.stream.mouseReqs[3].Kind != "wheel_up" {
		t.Fatalf("wheel req = %+v", h.stream.mouseReqs[3])
	}

	// 2. Shift+drag bypasses MouseMode forwarding and locally selects + copies text on release!
	h.sendMouse(0, 0, tcell.ButtonPrimary, tcell.ModShift)
	h.sendMouse(10, 0, tcell.ButtonPrimary, tcell.ModShift)
	h.sendMouse(10, 0, tcell.ButtonNone, tcell.ModShift)
	if len(h.stream.mouseReqs) != 4 {
		t.Fatalf("Shift+drag must not forward mouse events, got %d", len(h.stream.mouseReqs))
	}
	if len(h.copied) != 1 || h.copied[0] != "hello world" {
		t.Fatalf("Shift+drag copied = %#v, want [hello world]", h.copied)
	}

	// 3. Disable MouseMode -> wheel scrolls smoothly into history & fetches scrollback pages!
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:       "pn_term_1",
			Full:          false,
			Width:         30,
			Height:        5,
			ScrollbackLen: 10,
			Modes:         appport.TerminalModes{MouseMode: 0},
		},
	})
	h.sendMouse(2, 2, tcell.WheelUp, tcell.ModNone)
	h.draw()

	if len(h.stream.scrollReqs) == 0 {
		t.Fatal("expected wheel up to trigger FetchTerminalScrollback")
	}
	if got := h.surface.RowText(0); got != "hist-line-07" {
		t.Fatalf("top visible scrollback row = %q, want hist-line-07", got)
	}
	if !strings.Contains(h.m.Badge(), "SCROLL -3") {
		t.Fatalf("Badge() = %q, want SCROLL -3", h.m.Badge())
	}

	// Wheel down returns back to live bottom.
	h.sendMouse(2, 2, tcell.WheelDown, tcell.ModNone)
	h.draw()
	if got := h.surface.RowText(0); got != "hello world terminal" {
		t.Fatalf("after wheel down row 0 = %q, want live row", got)
	}
}

func TestFocusEventForwarding(t *testing.T) {
	h := newTermHarness(40, 10)

	// FocusEvents=false -> no focus RPCs even as ctx.Focused changes.
	h.ctx.Focused = false
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame:   appport.TerminalFrame{PaneUID: "pn_term_1", Modes: appport.TerminalModes{FocusEvents: false}},
	})
	h.ctx.Focused = true
	h.send(runtime.ResizeMsg{Width: 40, Height: 10})
	if len(h.stream.focusCalls) != 0 {
		t.Fatalf("expected 0 focus calls when FocusEvents=false, got %+v", h.stream.focusCalls)
	}

	// Enable FocusEvents=true while focused -> emits true once.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame:   appport.TerminalFrame{PaneUID: "pn_term_1", Modes: appport.TerminalModes{FocusEvents: true}},
	})
	// Repeated update with same focus does not duplicate.
	h.send(runtime.ResizeMsg{Width: 40, Height: 10})
	// Blur -> emits false.
	h.ctx.Focused = false
	h.send(runtime.ResizeMsg{Width: 40, Height: 10})
	// Regain focus -> emits true.
	h.ctx.Focused = true
	h.send(runtime.ResizeMsg{Width: 40, Height: 10})
	// Outer window blur via FocusMsg -> emits false.
	h.send(runtime.FocusMsg{Focused: false})

	want := []focusCall{
		{target: "pn_term_1", focused: true},
		{target: "pn_term_1", focused: false},
		{target: "pn_term_1", focused: true},
		{target: "pn_term_1", focused: false},
	}
	if len(h.stream.focusCalls) != len(want) {
		t.Fatalf("focusCalls = %+v, want %+v", h.stream.focusCalls, want)
	}
	for i := range want {
		if h.stream.focusCalls[i] != want[i] {
			t.Fatalf("focusCalls[%d] = %+v, want %+v", i, h.stream.focusCalls[i], want[i])
		}
	}
}

func TestResizeCoalescingAndErrorTermination(t *testing.T) {
	h := newTermHarness(80, 24)

	// Fire initial resize (80x24) without draining completion yet (in-flight!).
	firstCmd := h.sendNoDrain(runtime.ResizeMsg{Width: 80, Height: 24})
	if firstCmd == nil {
		t.Fatal("expected initial resize command")
	}

	// Send 4 rapid size changes while first resize is still in flight.
	for _, sz := range [][2]int{{85, 24}, {90, 26}, {95, 28}, {100, 30}} {
		h.ctx.Width, h.ctx.Height = sz[0], sz[1]
		if cmd := h.sendNoDrain(runtime.ResizeMsg{Width: sz[0], Height: sz[1]}); cmd != nil {
			t.Fatalf("expected nil cmd while resize in flight for %v", sz)
		}
	}

	// Now drain the initial resize command -> should trigger ONLY ONE follow-up resize for 100x30!
	h.drain(firstCmd)

	got := h.io.resizesSnapshot()
	want := []resizeCall{
		{target: "pn_term_1", cols: 80, rows: 24},
		{target: "pn_term_1", cols: 100, rows: 30},
	}
	if len(got) != len(want) {
		t.Fatalf("resizes = %+v, want %+v (coalesced)", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("resize[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// Unchanged size emits zero additional RPCs.
	h.send(runtime.ResizeMsg{Width: 100, Height: 30})
	if len(h.io.resizesSnapshot()) != 2 {
		t.Fatalf("unchanged size should not emit resize RPC: %+v", h.io.resizesSnapshot())
	}

	// Resize error does not cause an infinite retry loop.
	h.io.mu.Lock()
	h.io.resizeErr = errors.New("temporary resize error")
	h.io.mu.Unlock()
	h.ctx.Width, h.ctx.Height = 110, 32
	h.send(runtime.ResizeMsg{Width: 110, Height: 32})
	if len(h.io.resizesSnapshot()) != 3 {
		t.Fatalf("failed resize should attempt once without looping, got %d", len(h.io.resizesSnapshot()))
	}
}

func TestMultiTabSubBarRenderingClicksAndActions(t *testing.T) {
	h := newTermHarness(50, 8)
	h.stream.tabs = []appport.TerminalTabInfo{
		{ID: 1, Index: 0, Title: "zsh", Active: true},
		{ID: 2, Index: 1, Title: "tests", Active: false},
	}

	// Seed via WorkspaceSnapshotMsg (PaneInfo.TermTabs).
	h.send(store.WorkspaceSnapshotMsg{
		Snapshot: appport.WorkspaceSnapshot{
			Panes: []appport.PaneInfo{
				{
					UID:           "pn_term_1",
					Kind:          "terminal",
					ActiveTermTab: 0,
					TermTabs:      h.stream.tabs,
				},
			},
		},
	})
	h.draw()

	// Row 0 must render the sub-tab bar with both tabs and '+' button.
	tabRow := h.surface.RowText(0)
	if !strings.Contains(tabRow, "1:zsh") || !strings.Contains(tabRow, "2:tests") || !strings.Contains(tabRow, "+") {
		t.Fatalf("sub-tab row = %q, want 1:zsh, 2:tests, and +", tabRow)
	}
	if !strings.Contains(h.m.Title(), "(1/2)") {
		t.Fatalf("Title() = %q, want (1/2)", h.m.Title())
	}

	// Verify HitTermTab targets + '+' button exist in HitMap.
	var tab1Target, plusTarget render.HitTarget
	var foundTab1, foundPlus bool
	for _, ht := range h.hits.Targets() {
		if ht.Kind == render.HitTermTab && ht.Index == 1 {
			tab1Target = ht
			foundTab1 = true
		}
		if ht.Kind == render.HitButton && strings.HasSuffix(ht.ID, ":tab:new") {
			plusTarget = ht
			foundPlus = true
		}
	}
	if !foundTab1 || !foundPlus {
		t.Fatalf("missing HitTermTab/plus targets: %+v", h.hits.Targets())
	}

	// Inner terminal height should be H-1 = 7 due to sub-tab bar!
	resizes := h.io.resizesSnapshot()
	if len(resizes) == 0 || resizes[len(resizes)-1].rows != 7 {
		t.Fatalf("expected inner terminal rows=7 with sub-tab bar, got %+v", resizes)
	}

	// Click tab 1 -> SwitchTerminalTab(1).
	h.sendMouse(tab1Target.Rect.X+1, tab1Target.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(tab1Target.Rect.X+1, tab1Target.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if len(h.stream.switchedTo) != 1 || h.stream.switchedTo[0] != 1 {
		t.Fatalf("switchedTo = %+v, want [1]", h.stream.switchedTo)
	}

	// Click '+' -> NewTerminalTab.
	h.sendMouse(plusTarget.Rect.X+1, plusTarget.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(plusTarget.Rect.X+1, plusTarget.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if h.stream.newTabCalls != 1 || len(h.m.tabs) != 3 {
		t.Fatalf("newTabCalls=%d len(tabs)=%d, want 1 and 3", h.stream.newTabCalls, len(h.m.tabs))
	}

	// FocusActionMsg: next_term_tab, prev_term_tab, close_term_tab, new_term_tab, restart_term_tab.
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "next_term_tab"})
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "prev_term_tab"})
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "close_term_tab"})
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "new_term_tab"})
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "restart_term_tab"})

	if len(h.stream.switchedTo) < 3 {
		t.Fatalf("expected next/prev switches, got %+v", h.stream.switchedTo)
	}
	if len(h.stream.closedTabs) != 1 {
		t.Fatalf("closedTabs = %+v, want 1 call", h.stream.closedTabs)
	}
	if h.stream.newTabCalls != 2 {
		t.Fatalf("newTabCalls = %d, want 2", h.stream.newTabCalls)
	}
	if h.stream.restartCalls != 1 {
		t.Fatalf("restartCalls = %d, want 1", h.stream.restartCalls)
	}
}

func TestViCopyModeMovementSearchAndYank(t *testing.T) {
	h := newTermHarness(40, 6)
	h.stream.scrollWidth = 40
	h.stream.scrollHeight = 5
	h.stream.scrollSBLen = 4
	h.stream.scrollRows = []appport.TerminalDirtyRow{
		{Y: 0, Runs: []appport.TerminalRun{{Text: "  alpha beta gamma"}}},
		{Y: 1, Runs: []appport.TerminalRun{{Text: "error: first match here"}}},
		{Y: 2, Runs: []appport.TerminalRun{{Text: "middle plain line"}}},
		{Y: 3, Runs: []appport.TerminalRun{{Text: "error: second match here"}}},
		{Y: 4, Runs: []appport.TerminalRun{{Text: "live row zero"}}},
		{Y: 5, Runs: []appport.TerminalRun{{Text: "live row one"}}},
		{Y: 6, Runs: []appport.TerminalRun{{Text: "live row two"}}},
		{Y: 7, Runs: []appport.TerminalRun{{Text: "live row three"}}},
		{Y: 8, Runs: []appport.TerminalRun{{Text: "live row four"}}},
	}

	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:       "pn_term_1",
			Full:          true,
			Width:         40,
			Height:        5,
			ScrollbackLen: 4,
			CursorX:       0,
			CursorY:       4,
			Rows:          h.stream.scrollRows[4:],
		},
	})
	h.draw()

	// Enter Copy Mode -> fetches scrollback & displays [COPY] badge.
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "copy_mode"})
	h.draw()

	if h.m.Badge() != "[COPY]" {
		t.Fatalf("Badge() = %q, want [COPY]", h.m.Badge())
	}
	if len(h.stream.scrollReqs) == 0 {
		t.Fatal("entering Copy Mode must fetch scrollback via FetchTerminalScrollback")
	}
	if !strings.Contains(h.surface.RowText(5), "COPY") {
		t.Fatalf("expected Copy Mode overlay bar on bottom row, got %q", h.surface.RowText(5))
	}

	// Test gg (jump to top absRow=0), ^ (first non-blank = col 2), w (beta = col 8), e (end of beta = col 11), b (back to beta = col 8).
	h.sendKey(tcell.KeyRune, "g", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "g", tcell.ModNone)
	if h.m.copyRow != 0 || h.m.copyCol != 0 {
		t.Fatalf("after gg: (%d,%d), want (0,0)", h.m.copyRow, h.m.copyCol)
	}
	h.sendKey(tcell.KeyRune, "^", tcell.ModShift)
	if h.m.copyCol != 2 {
		t.Fatalf("after ^: col=%d, want 2", h.m.copyCol)
	}
	h.sendKey(tcell.KeyRune, "w", tcell.ModNone)
	if h.m.copyCol != 8 {
		t.Fatalf("after w: col=%d, want 8 ('beta')", h.m.copyCol)
	}
	h.sendKey(tcell.KeyRune, "e", tcell.ModNone)
	if h.m.copyCol != 11 {
		t.Fatalf("after e: col=%d, want 11 ('a' of beta)", h.m.copyCol)
	}
	h.sendKey(tcell.KeyRune, "b", tcell.ModNone)
	if h.m.copyCol != 8 {
		t.Fatalf("after b: col=%d, want 8", h.m.copyCol)
	}

	// Visual char selection 'v' + 'e' + 'y' yanks "beta" and exits Copy Mode!
	h.sendKey(tcell.KeyRune, "v", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "e", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "y", tcell.ModNone)
	if len(h.copied) != 1 || h.copied[0] != "beta" {
		t.Fatalf("visual char yank = %#v, want [beta]", h.copied)
	}
	if h.m.mode != modeLive {
		t.Fatalf("expected exit to modeLive after yank, got %v", h.m.mode)
	}

	// Re-enter Copy Mode, test '/' regex search + n/N jumping + 'V' line yank.
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "copy_mode"})
	h.sendKey(tcell.KeyRune, "g", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "g", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "/", tcell.ModNone)
	for _, r := range "error:.*" {
		h.sendKey(tcell.KeyRune, string(r), tcell.ModNone)
	}
	h.sendKey(tcell.KeyEnter, "", tcell.ModNone)
	if h.m.copyRow != 1 {
		t.Fatalf("first regex match row = %d, want 1", h.m.copyRow)
	}
	h.sendKey(tcell.KeyRune, "n", tcell.ModNone)
	if h.m.copyRow != 3 {
		t.Fatalf("next match (n) row = %d, want 3", h.m.copyRow)
	}
	h.sendKey(tcell.KeyRune, "N", tcell.ModShift)
	if h.m.copyRow != 1 {
		t.Fatalf("prev match (N) row = %d, want 1", h.m.copyRow)
	}

	// Line visual selection 'V' + Enter yanks full line.
	h.sendKey(tcell.KeyRune, "V", tcell.ModShift)
	h.sendKey(tcell.KeyEnter, "", tcell.ModNone)
	if len(h.copied) != 2 || h.copied[1] != "error: first match here" {
		t.Fatalf("line yank = %#v, want 'error: first match here'", h.copied)
	}

	// Test G, Ctrl+U, Ctrl+D, PgUp, PgDn, Esc exits cleanly.
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "copy_mode"})
	h.sendKey(tcell.KeyRune, "G", tcell.ModShift)
	if h.m.copyRow != 8 {
		t.Fatalf("after G: row=%d, want 8", h.m.copyRow)
	}
	h.sendKey(tcell.KeyCtrlU, "", tcell.ModCtrl)
	if h.m.copyRow >= 8 {
		t.Fatalf("Ctrl+U should move up from row 8, got %d", h.m.copyRow)
	}
	h.sendKey(tcell.KeyCtrlD, "", tcell.ModCtrl)
	h.sendKey(tcell.KeyPgUp, "", tcell.ModNone)
	h.sendKey(tcell.KeyPgDn, "", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "q", tcell.ModNone)
	if h.m.mode != modeLive {
		t.Fatalf("expected q to exit Copy Mode, got %v", h.m.mode)
	}
}

func TestQuickHintsExtractionOverlayAndSelection(t *testing.T) {
	h := newTermHarness(64, 8)
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   64,
			Height:  8,
			Rows: []appport.TerminalDirtyRow{
				{
					Y: 0,
					Runs: []appport.TerminalRun{
						{Text: "Docs: "},
						{Text: "ClickHere", URL: "https://osc8.example.dev/guide"},
					},
				},
				{Y: 1, Runs: []appport.TerminalRun{{Text: "See https://dodo.dev/docs for details"}}},
				{Y: 2, Runs: []appport.TerminalRun{{Text: "FAIL internal/ui/pane/pane.go:42:5 boom"}}},
				{Y: 3, Runs: []appport.TerminalRun{{Text: "Listening on 127.0.0.1:8080 ok"}}},
			},
		},
	})
	h.draw()

	// Trigger Quick Hints (Ctrl+B y).
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "quick_hints"})
	h.draw()

	if h.m.Badge() != "[HINTS]" {
		t.Fatalf("Badge() = %q, want [HINTS]", h.m.Badge())
	}
	if len(h.m.hints) != 3 {
		t.Fatalf("expected 3 hints (OSC8, HTTP, file:line; ignoring 127.0.0.1:8080), got %+v", h.m.hints)
	}
	if h.m.hints[0].label != "a" || h.m.hints[1].label != "s" || h.m.hints[2].label != "d" {
		t.Fatalf("unexpected hint labels: %+v", h.m.hints)
	}

	// Verify hint tag 'A' is rendered visibly at row 0 col 6.
	cTag, _ := h.surface.CellAt(6, 0)
	if cTag.Main != 'A' {
		t.Fatalf("expected overlay tag 'A' at (6,0), got %q", cTag.Main)
	}

	// Press 'a' -> copies OSC 8 URL via ctx.CopyText and exits Hint Mode.
	h.sendKey(tcell.KeyRune, "a", tcell.ModNone)
	if len(h.copied) != 1 || h.copied[0] != "https://osc8.example.dev/guide" {
		t.Fatalf("copied URL = %#v, want OSC 8 URL", h.copied)
	}
	if h.m.mode != modeLive {
		t.Fatalf("expected modeLive after selecting URL hint, got %v", h.m.mode)
	}

	// Re-open Quick Hints and press 's' -> copies plain HTTPS URL.
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "quick_hints"})
	h.sendKey(tcell.KeyRune, "s", tcell.ModNone)
	if len(h.copied) != 2 || h.copied[1] != "https://dodo.dev/docs" {
		t.Fatalf("copied plain URL = %#v, want https://dodo.dev/docs", h.copied)
	}

	// Re-open Quick Hints and press 'd' -> opens file via ctx.OpenFile(path, line).
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "quick_hints"})
	h.sendKey(tcell.KeyRune, "d", tcell.ModNone)
	if len(h.opened) != 1 || h.opened[0].path != "internal/ui/pane/pane.go" || h.opened[0].line != 42 {
		t.Fatalf("opened file = %+v, want internal/ui/pane/pane.go:42", h.opened)
	}

	// Verify 2-letter prefix-free hint tags when >24 targets exist, including
	// interactive multi-char input and Backspace editing.
	labels := generateHintLabels(30)
	if len(labels) != 30 || len(labels[0]) != 2 || labels[0] != "aa" || labels[1] != "as" {
		t.Fatalf("expected 2-letter tags for 30 hints, got %v", labels[:4])
	}

	h2 := newTermHarness(80, 30)
	rows := make([]appport.TerminalDirtyRow, 26)
	for i := 0; i < 26; i++ {
		rows[i] = appport.TerminalDirtyRow{
			Y:    i,
			Runs: []appport.TerminalRun{{Text: fmt.Sprintf("item %02d: main_%02d.go:%d", i, i, i+10)}},
		}
	}
	h2.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame:   appport.TerminalFrame{PaneUID: "pn_term_1", Full: true, Width: 80, Height: 28, Rows: rows},
	})
	h2.draw()
	h2.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "quick_hints"})
	if len(h2.m.hints) != 26 || h2.m.hints[1].label != "as" {
		t.Fatalf("expected 26 hints with second label 'as', got len=%d", len(h2.m.hints))
	}
	// Type 'a' -> stays in Hint Mode; Backspace -> clears; then 'a','s' -> opens main_01.go:11!
	h2.sendKey(tcell.KeyRune, "a", tcell.ModNone)
	if h2.m.mode != modeHint || h2.m.hintInput != "a" {
		t.Fatalf("expected partial 2-letter hint input 'a', got mode=%v input=%q", h2.m.mode, h2.m.hintInput)
	}
	h2.sendKey(tcell.KeyBackspace, "", tcell.ModNone)
	if h2.m.hintInput != "" {
		t.Fatalf("expected Backspace to clear hintInput, got %q", h2.m.hintInput)
	}
	h2.sendKey(tcell.KeyRune, "a", tcell.ModNone)
	h2.sendKey(tcell.KeyRune, "s", tcell.ModNone)
	if h2.m.mode != modeLive || len(h2.opened) != 1 || h2.opened[0].path != "main_01.go" || h2.opened[0].line != 11 {
		t.Fatalf("2-letter hint selection = %+v mode=%v, want main_01.go:11", h2.opened, h2.m.mode)
	}
}

func TestCopyModeVisualEscapeAndFooterHints(t *testing.T) {
	h := newTermHarness(40, 6)
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   40,
			Height:  6,
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "line one"}}},
				{Y: 1, Runs: []appport.TerminalRun{{Text: "line two"}}},
			},
		},
	})
	h.draw()

	if len(h.m.FooterHints()) == 0 {
		t.Fatal("expected live FooterHints")
	}
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "copy_mode"})
	if len(h.m.FooterHints()) == 0 {
		t.Fatal("expected copy mode FooterHints")
	}

	// Visual selection -> first Esc cancels selection (staying in Copy Mode); second Esc exits Copy Mode.
	h.sendKey(tcell.KeyRune, "v", tcell.ModNone)
	if h.m.Badge() != "[COPY VISUAL]" {
		t.Fatalf("Badge() = %q, want [COPY VISUAL]", h.m.Badge())
	}
	h.sendKey(tcell.KeyEsc, "", tcell.ModNone)
	if h.m.mode != modeCopy || h.m.copySel != selNone || h.m.Badge() != "[COPY]" {
		t.Fatalf("first Esc should cancel visual only: mode=%v sel=%v badge=%q", h.m.mode, h.m.copySel, h.m.Badge())
	}
	h.sendKey(tcell.KeyEsc, "", tcell.ModNone)
	if h.m.mode != modeLive {
		t.Fatalf("second Esc should exit Copy Mode, got %v", h.m.mode)
	}
}

func TestSubCanvasOffsetIMEAnchorMouseAndWideEdgeSafety(t *testing.T) {
	h := newTermHarness(20, 6)
	h.stream.tabs = []appport.TerminalTabInfo{
		{ID: 10, Index: 0, Title: "one", Active: true},
		{ID: 11, Index: 1, Title: "two", Active: false},
	}

	// Discover tabs purely via stream.ListTerminalTabs on first TerminalFrameMsg!
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   20,
			Height:  5,
			CursorX: 3,
			CursorY: 2,
			Modes:   appport.TerminalModes{MouseMode: 1},
			Rows: []appport.TerminalDirtyRow{
				// 19 ASCII chars + wide CJK char at col 19 must not overflow width 20!
				{Y: 0, Runs: []appport.TerminalRun{{Text: strings.Repeat("a", 19) + "中"}}},
				{Y: 2, Runs: []appport.TerminalRun{{Text: "   cursor here"}}},
			},
		},
	})

	// Render into an offset sub-canvas at screen (12, 4) size 20x6.
	rootSurf := render.NewBufferSurface(50, 20)
	rootCanvas := render.NewCanvas(rootSurf)
	subCanvas := rootCanvas.Sub(layout.Rect{X: 12, Y: 4, W: 20, H: 6})
	subHits := render.NewHitMap()
	h.m.View(subCanvas, subHits, h.ctx)

	// Sub-tab bar is at Y=4, body starts at Y=5, so CursorY=2 -> screen Y=7, CursorX=3 -> screen X=15!
	imeX, imeY, imeOK := rootCanvas.IMEAnchor()
	if !imeOK || imeX != 15 || imeY != 7 {
		t.Fatalf("offset sub-canvas IMEAnchor = (%d,%d,%v), want (15,7,true)", imeX, imeY, imeOK)
	}

	// Wide glyph at right clip edge col 19 (screen X=31, Y=5) must be clamped to space.
	edgeCell, _ := rootSurf.CellAt(12+19, 5)
	if edgeCell.Main != ' ' || edgeCell.Width != 1 {
		t.Fatalf("expected wide glyph at right edge to be clamped to space, got %+v", edgeCell)
	}

	// Click inside offset body at screen (12+6, 5+2) -> forwarded terminal coords (6, 2)!
	h.sendMouse(18, 7, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(18, 7, tcell.ButtonNone, tcell.ModNone)
	if len(h.stream.mouseReqs) != 2 || h.stream.mouseReqs[0].X != 6 || h.stream.mouseReqs[0].Y != 2 {
		t.Fatalf("offset mouse forwarding = %+v, want press/release at (6,2)", h.stream.mouseReqs)
	}
}

func TestCtrlAThroughZAndCopyModeBlockSelect(t *testing.T) {
	h := newTermHarness(30, 5)

	// Sweep Ctrl+A..Ctrl+Z to verify every control key translates cleanly.
	for i := 0; i < 26; i++ {
		k := tcell.KeyCtrlA + tcell.Key(i)
		h.sendKey(k, "", tcell.ModCtrl)
	}
	got := h.io.keysSnapshot()
	if len(got) != 26 {
		t.Fatalf("expected 26 Ctrl+A..Z calls, got %d", len(got))
	}
	for i := 0; i < 26; i++ {
		want := "C-" + string(rune('a'+i))
		if len(got[i].Args) != 1 || got[i].Args[0] != want {
			t.Errorf("Ctrl+%c translated to %+v, want %q", 'A'+i, got[i].Args, want)
		}
	}

	// Verify Copy Mode Ctrl+V block selection + yank across 2 rows.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   30,
			Height:  3,
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "xxABCDyy"}}},
				{Y: 1, Runs: []appport.TerminalRun{{Text: "zz1234ww"}}},
			},
		},
	})
	h.draw()
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "copy_mode"})
	h.sendKey(tcell.KeyRune, "g", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "g", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "l", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "l", tcell.ModNone) // col 2 ('A')
	h.sendKey(tcell.KeyCtrlV, "", tcell.ModCtrl) // block visual
	h.sendKey(tcell.KeyRune, "j", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "l", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "l", tcell.ModNone)
	h.sendKey(tcell.KeyRune, "l", tcell.ModNone) // col 5 ('4')
	h.sendKey(tcell.KeyRune, "y", tcell.ModNone)

	if len(h.copied) != 1 || h.copied[0] != "ABCD\n1234" {
		t.Fatalf("block selection yank = %#v, want \"ABCD\\n1234\"", h.copied)
	}
}

func TestConcurrentCommandsRaceSafety(t *testing.T) {
	h := newTermHarness(60, 12)
	h.stream.tabs = []appport.TerminalTabInfo{
		{ID: 1, Index: 0, Title: "sh1", Active: true},
		{ID: 2, Index: 1, Title: "sh2", Active: false},
	}

	var cmds []runtime.Cmd
	cmds = append(cmds, h.sendNoDrain(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:       "pn_term_1",
			Full:          true,
			Width:         60,
			Height:        12,
			ScrollbackLen: 5,
			Modes:         appport.TerminalModes{MouseMode: 2, FocusEvents: true},
			Rows:          []appport.TerminalDirtyRow{{Y: 0, Runs: []appport.TerminalRun{{Text: "race-check"}}}},
		},
	}))
	cmds = append(cmds, h.sendNoDrain(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone)}))
	cmds = append(cmds, h.sendNoDrain(runtime.PasteMsg{Text: "hello"}))
	cmds = append(cmds, h.sendNoDrain(runtime.MouseMsg{EventMouse: tcell.NewEventMouse(2, 0, tcell.ButtonPrimary, tcell.ModNone)}))
	cmds = append(cmds, h.sendNoDrain(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "new_term_tab"}))

	// Execute all returned async Cmds concurrently in goroutines under -race,
	// then feed resulting messages back to Update on the UI goroutine.
	msgCh := make(chan runtime.Msg, 32)
	var wg sync.WaitGroup
	for _, cmd := range cmds {
		if cmd == nil {
			continue
		}
		wg.Add(1)
		go func(c runtime.Cmd) {
			defer wg.Done()
			for _, msg := range execCmd(context.Background(), c) {
				if msg != nil {
					msgCh <- msg
				}
			}
		}(cmd)
	}
	wg.Wait()
	close(msgCh)

	for msg := range msgCh {
		h.send(msg)
	}
	h.draw()
	if got := h.surface.RowText(0); got == "" {
		t.Fatal("expected non-empty rendered output after concurrent command cycle")
	}
}

func TestZeroForbiddenDependencies(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob *.go: %v", err)
	}
	forbidden := []string{
		"dodo/internal/terminal",
		"github.com/charmbracelet/x/vt",
		"github.com/charmbracelet/ultraviolet",
		"dodo/internal/server",
		"dodo/internal/daemon",
		"dodo/internal/tui",
		"dodo/internal/ui/panes/",
	}
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, imp := range parsed.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "dodo/internal/core" || (strings.HasPrefix(path, "dodo/internal/core/") && path != "dodo/internal/core/layout") {
				t.Errorf("%s imports forbidden core package %q", file, path)
			}
			for _, bad := range forbidden {
				if path == bad || strings.HasPrefix(path, bad+"/") || (strings.HasSuffix(bad, "/") && strings.HasPrefix(path, bad)) {
					t.Errorf("%s imports forbidden package %q", file, path)
				}
			}
		}
	}
}

func TestTerminalResyncPreservesModesAltScreenWheelAndWideByteOfCol(t *testing.T) {
	h := newTermHarness(80, 24)
	m := h.m

	// Deliver live alt-screen frame with MouseMode=0 (like less/man).
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:       "pn_term_1",
			FeedSeq:       10,
			Width:         80,
			Height:        24,
			Full:          true,
			CursorX:       5,
			CursorY:       3,
			ScrollbackLen: 0,
			Modes:         appport.TerminalModes{AltScreen: true, MouseMode: 0},
			Rows:          []appport.TerminalDirtyRow{{Y: 0, Runs: []appport.TerminalRun{{Text: "less view"}}}},
		},
	})
	h.draw()

	// ResyncRequired frame must NOT wipe AltScreen or CursorX/Y.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:        "pn_term_1",
			ResyncRequired: true,
			ResyncReason:   appport.ResyncReasonBufferOverflow,
		},
	})
	if !m.modes.AltScreen || m.cursorX != 5 || m.cursorY != 3 {
		t.Fatalf("ResyncRequired corrupted state: alt=%v cur=(%d,%d)", m.modes.AltScreen, m.cursorX, m.cursorY)
	}

	// WheelDown in alt-screen with MouseMode==0 must forward to SendTerminalMouse for AltScroll.
	h.send(runtime.MouseMsg{EventMouse: tcell.NewEventMouse(10, 5, tcell.WheelDown, tcell.ModNone)})
	h.stream.mu.Lock()
	mouseCount := len(h.stream.mouseReqs)
	h.stream.mu.Unlock()
	if mouseCount == 0 {
		t.Fatal("expected alt-screen wheel event forwarded to SendTerminalMouse when MouseMode==0")
	}

	// Wide-character byteOfCol must map both leading and trailing columns of '中' to the same start byte.
	buf := newRowBuffer()
	buf.applyFrame(appport.TerminalFrame{
		Width:  6,
		Height: 1,
		Full:   true,
		Rows:   []appport.TerminalDirtyRow{{Y: 0, Runs: []appport.TerminalRun{{Text: "a中b"}}}},
	}, theme.DarkTheme())
	plain, _, byteOfCol := buf.rowPlainText(0, 6)
	if plain != "a中b" {
		t.Fatalf("plain = %q, want %q", plain, "a中b")
	}
	if byteOfCol[1] != 1 || byteOfCol[2] != 1 || byteOfCol[3] != 4 {
		t.Fatalf("wide-char byteOfCol corrupted: got %v, want [0 1 1 4 ...]", byteOfCol)
	}
}

func TestWaveATerminalParityFeatures(t *testing.T) {
	h := newTermHarness(60, 12)
	var openedURLs []string
	closedPane := false
	h.ctx.OpenURL = func(u string) { openedURLs = append(openedURLs, u) }
	h.ctx.ClosePane = func() { closedPane = true }

	// Seed scrollback history in fake stream so scrollback fetch preserves ScrollbackLen=20.
	h.stream.scrollSBLen = 20
	h.stream.scrollRows = make([]appport.TerminalDirtyRow, 20)
	for i := range h.stream.scrollRows {
		h.stream.scrollRows[i] = appport.TerminalDirtyRow{Y: i, Runs: []appport.TerminalRun{{Text: fmt.Sprintf("hist %d", i)}}}
	}

	// 1. Hidden cursor still populates Canvas.IMEAnchorFull(hidden=true) for CJK/IME in Claude Code/Pi.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:       "pn_term_1",
			Full:          true,
			Width:         60,
			Height:        12,
			ScrollbackLen: 20,
			CursorX:       4,
			CursorY:       2,
			Modes:         appport.TerminalModes{CursorHidden: true, CursorShape: 2},
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "Link", URL: "https://example.dev/abc"}}},
			},
		},
	})
	canvas := render.NewCanvas(h.surface)
	h.m.View(canvas, h.hits, h.ctx)
	if _, _, visOK := canvas.IMEAnchor(); visOK {
		t.Fatal("visible IMEAnchor() must remain false when CursorHidden=true")
	}
	ax, ay, set, hidden, _ := canvas.IMEAnchorFull()
	if !set || !hidden || ax != 4 || ay != 2 {
		t.Fatalf("expected hidden IMEAnchorFull (4,2,true,true), got (%d,%d,%v,%v)", ax, ay, set, hidden)
	}

	// 2. Shift+PageUp / Shift+PageDown scroll local history in live mode.
	h.sendKey(tcell.KeyPgUp, "", tcell.ModShift)
	if h.m.scrollOffset == 0 {
		t.Fatal("expected Shift+PageUp to scroll back in live history")
	}
	h.sendKey(tcell.KeyPgDn, "", tcell.ModShift)
	if h.m.scrollOffset != 0 {
		t.Fatalf("expected Shift+PageDown to scroll back to live bottom, got %d", h.m.scrollOffset)
	}

	// 3. Ctrl+Click on OSC 8 hyperlink opens URL via ctx.OpenURL.
	h.send(runtime.MouseMsg{EventMouse: tcell.NewEventMouse(1, 0, tcell.ButtonPrimary, tcell.ModCtrl)})
	if len(openedURLs) != 1 || openedURLs[0] != "https://example.dev/abc" {
		t.Fatalf("expected Ctrl+Click to open OSC 8 URL, got %v", openedURLs)
	}

	// 4. External CLI agent status indicator reflects busy/perm/idle without cluttering plain shells.
	if ind := h.m.StatusIndicator(); ind.Glyph != "" {
		t.Fatalf("plain shell should have empty StatusIndicator, got %+v", ind)
	}
	h.m.SyncPaneInfo(appport.PaneInfo{UID: "pn_term_1", ExternalAgent: "claude", ExternalState: "busy"})
	if ind := h.m.StatusIndicator(); ind.Label != "busy" || ind.Tone != "info" {
		t.Fatalf("expected busy info indicator for external claude agent, got %+v", ind)
	}
	h.m.SyncPaneInfo(appport.PaneInfo{UID: "pn_term_1", ExternalAgent: "claude", ExternalState: "idle"})
	if ind := h.m.StatusIndicator(); ind.Glyph != "●" || ind.Label != "" || ind.Tone != "success" {
		t.Fatalf("expected calm green dot for idle external agent, got %+v", ind)
	}

	// 5. Esc/q on exited single-tab terminal calls ctx.ClosePane.
	h.m.exited = true
	h.sendKey(tcell.KeyRune, "q", tcell.ModNone)
	if !closedPane {
		t.Fatal("expected 'q' on exited terminal to call ctx.ClosePane")
	}
}

func TestWaveDCopyModePromptJump(t *testing.T) {
	h := newTermHarness(60, 8)
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   60,
			Height:  8,
			CursorX: 2,
			CursorY: 6,
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "❯ git status"}}},
				{Y: 1, Runs: []appport.TerminalRun{{Text: "On branch main"}}},
				{Y: 2, Runs: []appport.TerminalRun{{Text: "❯ go test ./..."}}},
				{Y: 3, Runs: []appport.TerminalRun{{Text: "ok  dodo/internal/ui"}}},
				{Y: 4, Runs: []appport.TerminalRun{{Text: "$ ls -la"}}},
				{Y: 5, Runs: []appport.TerminalRun{{Text: "total 16"}}},
				{Y: 6, Runs: []appport.TerminalRun{{Text: "❯ "}}},
			},
		},
	})
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "copy_mode"})
	if h.m.mode != modeCopy || h.m.copyRow != 6 {
		t.Fatalf("expected copy mode at row 6, got mode=%v row=%d", h.m.mode, h.m.copyRow)
	}
	// '[' jumps backward to previous prompt ($ ls -la at row 4), then row 2, then row 0.
	h.sendKey(tcell.KeyRune, "[", tcell.ModNone)
	if h.m.copyRow != 4 {
		t.Fatalf("expected '[' to jump to row 4, got %d", h.m.copyRow)
	}
	h.sendKey(tcell.KeyRune, "[", tcell.ModNone)
	if h.m.copyRow != 2 {
		t.Fatalf("expected second '[' to jump to row 2, got %d", h.m.copyRow)
	}
	// ']' jumps forward to next prompt (row 4).
	h.sendKey(tcell.KeyRune, "]", tcell.ModNone)
	if h.m.copyRow != 4 {
		t.Fatalf("expected ']' to jump forward to row 4, got %d", h.m.copyRow)
	}
}

func TestTerminalInputStrictFIFOOrderingAndLiteralCoalescing(t *testing.T) {
	h := newTermHarness(80, 24)

	// Block the very first SendTerminalKeys call until all remaining keystrokes
	// have been queued on the UI goroutine, simulating a slow Unix-socket RPC
	// during a multi-character CJK IME commit burst.
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var callNum int
	var callMu sync.Mutex
	h.io.onSend = func(req appport.TerminalSendRequest) error {
		callMu.Lock()
		n := callNum
		callNum++
		callMu.Unlock()
		if n == 0 {
			close(firstEntered)
			<-releaseFirst
		}
		return nil
	}

	// Simulate an IME commit burst: "是的命令怎么" + Backspace + Paste("hi") + Enter.
	burst := []runtime.Msg{
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "是", tcell.ModNone)},
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "的", tcell.ModNone)},
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "命", tcell.ModNone)},
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "令", tcell.ModNone)},
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "怎", tcell.ModNone)},
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "么", tcell.ModNone)},
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyBackspace2, "", tcell.ModNone)},
		runtime.PasteMsg{Text: "hi"},
		runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)},
	}

	firstCmd := h.sendNoDrain(burst[0])
	if firstCmd == nil {
		t.Fatal("expected first keystroke to dispatch immediately")
	}

	// Run firstCmd asynchronously (just like Program.dispatchCmd).
	firstResultCh := make(chan []runtime.Msg, 1)
	go func() {
		firstResultCh <- execCmd(context.Background(), firstCmd)
	}()
	<-firstEntered

	// While firstCmd is still in flight, feed every remaining event on the UI loop.
	for i := 1; i < len(burst); i++ {
		if cmd := h.sendNoDrain(burst[i]); cmd != nil {
			t.Fatalf("event %d dispatched concurrently while prior input was in flight", i)
		}
	}

	// Unblock firstCmd and feed its completion back into Update to drain the queue.
	close(releaseFirst)
	for _, msg := range <-firstResultCh {
		h.send(msg)
	}

	got := h.io.keysSnapshot()
	// Expected strict FIFO order with queued literal runes ("的命令怎么") coalesced into one RPC:
	// [0] Literal "是", [1] Literal "的命令怎么", [2] BSpace, [3] Paste "hi", [4] Enter.
	if len(got) != 5 {
		t.Fatalf("expected 5 serialized RPCs (with coalesced literal batch), got %d: %+v", len(got), got)
	}
	if !got[0].Literal || strings.Join(got[0].Args, "") != "是" {
		t.Fatalf("rpc[0] = %+v, want literal '是'", got[0])
	}
	if !got[1].Literal || strings.Join(got[1].Args, "") != "的命令怎么" {
		t.Fatalf("rpc[1] = %+v, want coalesced literal '的命令怎么'", got[1])
	}
	if got[2].Literal || got[2].Paste || len(got[2].Args) != 1 || got[2].Args[0] != "BSpace" {
		t.Fatalf("rpc[2] = %+v, want BSpace", got[2])
	}
	if !got[3].Paste || len(got[3].Args) != 1 || got[3].Args[0] != "hi" {
		t.Fatalf("rpc[3] = %+v, want Paste 'hi'", got[3])
	}
	if got[4].Literal || got[4].Paste || len(got[4].Args) != 1 || got[4].Args[0] != "Enter" {
		t.Fatalf("rpc[4] = %+v, want Enter", got[4])
	}
}

func TestTerminalInputOverflowReportsWithoutAdvancingQueue(t *testing.T) {
	h := newTermHarness(80, 24)
	h.m.input = termInputQueue{inFlight: true, items: make([]termInputItem, maxInputQueueItems)}
	key := runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)}
	cmd := h.sendNoDrain(key)
	if cmd == nil {
		t.Fatal("input dropped silently")
	}
	h.drain(cmd)
	if len(h.notified) != 1 || !h.m.input.inFlight || len(h.m.input.items) != maxInputQueueItems {
		t.Fatal("expected one notification and unchanged queue")
	}
	if h.sendNoDrain(key) != nil {
		t.Fatal("duplicate warning while queue remains full")
	}
}

func TestTerminalInputCannotCrossTabSwitch(t *testing.T) {
	h := newTermHarness(80, 24)
	h.stream.tabs = []appport.TerminalTabInfo{{ID: 1, Active: true}, {ID: 2}}
	h.m.setTabs(h.stream.tabs, 0)
	var delivered []string
	h.io.onSend = func(req appport.TerminalSendRequest) error {
		for _, tab := range h.stream.tabs {
			if tab.Active {
				delivered = append(delivered, fmt.Sprintf("%d:%s", tab.ID, req.Args[0]))
			}
		}
		return nil
	}
	// Hold the first RPC while typing into both tabs.
	first := h.sendNoDrain(runtime.PasteMsg{Text: "first"})
	h.send(runtime.PasteMsg{Text: "before"})
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "next_term_tab"})
	h.send(runtime.PasteMsg{Text: "after"})
	h.drain(first)
	if got := strings.Join(delivered, ","); got != "1:first,1:before,2:after" {
		t.Fatalf("deliveries = %s", got)
	}
}

func TestTerminalInputDroppedAfterFailedTabSwitch(t *testing.T) {
	h := newTermHarness(80, 24)
	h.stream.tabs = []appport.TerminalTabInfo{{ID: 1, Active: true}, {ID: 2}}
	h.m.setTabs(h.stream.tabs, 0)
	h.io.onSend = func(appport.TerminalSendRequest) error { t.Fatal("input sent to previous tab"); return nil }
	switchCmd := h.m.switchTerminalTabCmd(1)
	if switchCmd == nil {
		t.Fatal("switch not dispatched")
	}
	h.send(runtime.PasteMsg{Text: "for tab two"})
	h.send(termActionDoneMsg{action: "switch_term_tab", err: errors.New("switch failed")})
	if h.m.input.inFlight || len(h.m.input.items) != 0 || h.m.activeTabID != 1 {
		t.Fatal("failed switch did not restore original tab and clear queued input")
	}
}

func TestExitedTabDiscardsOnlyItsOwnPendingInput(t *testing.T) {
	q := termInputQueue{items: []termInputItem{
		{kind: termInputKeys},
		{kind: termInputMouse},
		{kind: termInputTab},
		{kind: termInputKeys},
	}}
	q.discardExitedInput()
	if len(q.items) != 2 || q.items[0].kind != termInputTab || q.items[1].kind != termInputKeys {
		t.Fatalf("pending after exit: %+v", q.items)
	}
}
