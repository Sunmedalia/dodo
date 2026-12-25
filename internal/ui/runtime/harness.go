package runtime

import (
	"context"

	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

const defaultMaxDrainSteps = 1000

// TestHarness drives any MVU Model deterministically and synchronously in memory
// without a real TTY or goroutine timing nondeterminism.
type TestHarness struct {
	model       Model
	surface     *render.BufferSurface
	hitMap      *render.HitMap
	pendingCmds []Cmd
	dirty       bool
	drawn       bool
	imeX        int
	imeY        int
	imeOK       bool
	quit        bool
	quitReason  string
}

// NewTestHarness creates a deterministic headless test harness of size w x h,
// runs model.Init() (queuing any returned Cmd), and performs an initial Draw().
func NewTestHarness(model Model, w, h int) *TestHarness {
	th := &TestHarness{
		model:   model,
		surface: render.NewBufferSurface(w, h),
		hitMap:  render.NewHitMap(),
		dirty:   true,
	}
	if model != nil {
		if cmd := model.Init(); cmd != nil {
			th.pendingCmds = append(th.pendingCmds, cmd)
		}
		th.Draw()
	}
	return th
}

// Model returns the current MVU Model state.
func (h *TestHarness) Model() Model {
	if h == nil {
		return nil
	}
	return h.model
}

// Send dispatches msg synchronously to Model.Update and queues any returned Cmd.
func (h *TestHarness) Send(msg Msg) {
	if h == nil || h.model == nil || msg == nil {
		return
	}
	switch m := msg.(type) {
	case ResizeMsg:
		h.surface.Resize(m.Width, m.Height)
	case QuitMsg:
		h.quit = true
		h.quitReason = m.Reason
	}
	next, cmd := h.model.Update(msg)
	if next != nil {
		h.model = next
	}
	if cmd != nil {
		h.pendingCmds = append(h.pendingCmds, cmd)
	}
	h.dirty = true
}

// SendKey synthesizes a tcell.EventKey wrapped in KeyMsg and dispatches it.
func (h *TestHarness) SendKey(key tcell.Key, r rune, mod tcell.ModMask) {
	str := ""
	if r != 0 {
		str = string(r)
	}
	ev := tcell.NewEventKey(key, str, mod)
	h.Send(KeyMsg{EventKey: ev})
}

// SendMouse synthesizes a tcell.EventMouse wrapped in MouseMsg and dispatches it.
func (h *TestHarness) SendMouse(x, y int, btn tcell.ButtonMask, mod tcell.ModMask) {
	ev := tcell.NewEventMouse(x, y, btn, mod)
	h.Send(MouseMsg{EventMouse: ev})
}

// Resize resizes the virtual buffer surface and dispatches ResizeMsg{Width: w, Height: h}.
func (h *TestHarness) Resize(w, hgt int) {
	if h == nil {
		return
	}
	h.surface.Resize(w, hgt)
	h.Send(ResizeMsg{Width: w, Height: hgt})
}

// Draw clears the virtual surface and HitMap and invokes Model.View.
func (h *TestHarness) Draw() {
	if h == nil || h.model == nil {
		return
	}
	h.surface.Clear(tcell.StyleDefault)
	h.hitMap.Clear()
	canvas := render.NewCanvas(h.surface)
	h.model.View(canvas, h.hitMap)
	h.imeX, h.imeY, h.imeOK = canvas.IMEAnchor()
	h.dirty = false
	h.drawn = true
}

func (h *TestHarness) ensureDrawn() {
	if h != nil && (h.dirty || !h.drawn) {
		h.Draw()
	}
}

// ViewText returns the full rendered snapshot text (drawing first if state is dirty).
func (h *TestHarness) ViewText() string {
	if h == nil {
		return ""
	}
	h.ensureDrawn()
	return h.surface.String()
}

// RowText returns the rendered text of row y (drawing first if state is dirty).
func (h *TestHarness) RowText(y int) string {
	if h == nil {
		return ""
	}
	h.ensureDrawn()
	return h.surface.RowText(y)
}

// HitAt queries the latest rendered HitMap at (x, y) (drawing first if state is dirty).
func (h *TestHarness) HitAt(x, y int) (render.HitTarget, bool) {
	if h == nil {
		return render.HitTarget{}, false
	}
	h.ensureDrawn()
	return h.hitMap.Hit(x, y)
}

// IMEAnchor returns the IME cursor anchor recorded by the latest View pass.
func (h *TestHarness) IMEAnchor() (x, y int, ok bool) {
	if h == nil {
		return 0, 0, false
	}
	h.ensureDrawn()
	return h.imeX, h.imeY, h.imeOK
}

// Surface exposes the underlying BufferSurface for detailed cell/style assertions.
func (h *TestHarness) Surface() *render.BufferSurface {
	if h == nil {
		return nil
	}
	h.ensureDrawn()
	return h.surface
}

// HitMap exposes the latest HitMap for inspection.
func (h *TestHarness) HitMap() *render.HitMap {
	if h == nil {
		return nil
	}
	h.ensureDrawn()
	return h.hitMap
}

// Quit reports whether a QuitMsg was processed and its reason.
func (h *TestHarness) Quit() (reason string, ok bool) {
	if h == nil {
		return "", false
	}
	return h.quitReason, h.quit
}

// PendingCmdCount returns the number of queued commands not yet drained.
func (h *TestHarness) PendingCmdCount() int {
	if h == nil {
		return 0
	}
	return len(h.pendingCmds)
}

// DrainCmds executes all queued commands (including nested Batch/Sequence and
// follow-up commands emitted by Update) synchronously in deterministic order.
// It returns the number of non-nil messages dispatched to Model.Update.
func (h *TestHarness) DrainCmds(ctx context.Context) int {
	if h == nil || h.model == nil {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	processed := 0
	for len(h.pendingCmds) > 0 && processed < defaultMaxDrainSteps && ctx.Err() == nil && !h.quit {
		cmd := h.pendingCmds[0]
		h.pendingCmds = h.pendingCmds[1:]
		if cmd == nil {
			continue
		}
		msgs := evalCmdSync(ctx, cmd)
		for _, msg := range msgs {
			if msg == nil || ctx.Err() != nil || h.quit || processed >= defaultMaxDrainSteps {
				break
			}
			h.Send(msg)
			processed++
		}
	}
	return processed
}

func evalCmdSync(ctx context.Context, cmd Cmd) []Msg {
	if cmd == nil || ctx.Err() != nil {
		return nil
	}
	msg := cmd(ctx)
	if msg == nil {
		return nil
	}
	switch m := msg.(type) {
	case BatchMsg:
		var out []Msg
		for _, sub := range m {
			out = append(out, evalCmdSync(ctx, sub)...)
		}
		return out
	case SequenceMsg:
		var out []Msg
		for _, sub := range m {
			if ctx.Err() != nil {
				break
			}
			out = append(out, evalCmdSync(ctx, sub)...)
		}
		return out
	default:
		return []Msg{msg}
	}
}
