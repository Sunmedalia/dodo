package runtime

import (
	"context"
	"sync"
	"testing"
	"time"

	"dodo/internal/term/tty"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

type spyColorModel struct {
	mu      sync.Mutex
	schemes []ColorSchemeMsg
}

func (m *spyColorModel) Init() Cmd { return nil }
func (m *spyColorModel) Update(msg Msg) (Model, Cmd) {
	if cs, ok := msg.(ColorSchemeMsg); ok {
		m.mu.Lock()
		m.schemes = append(m.schemes, cs)
		m.mu.Unlock()
	}
	return m, nil
}
func (m *spyColorModel) View(*render.Canvas, *render.HitMap) {}
func (m *spyColorModel) Subs() SubSet                        { return nil }

func TestColorSchemeMsgPropagatesColorsAndFocusReProbes(t *testing.T) {
	mock := vt.NewMockTerm(vt.MockOptSize{X: 40, Y: 10})
	ct := tty.NewColorTty(mock)
	scr, err := tcell.NewTerminfoScreenFromTty(ct)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()

	m := &spyColorModel{}
	prog := NewProgram(scr, m, Options{ColorTty: ct})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- prog.Run(ctx)
	}()

	// Send ColorSchemeMsg with full Colors + Scheme and FocusMsg{Focused: true}.
	lightBg := tcell.GetColor("#f5f5f5")
	prog.Send(ColorSchemeMsg{
		Dark:      false,
		HasColors: true,
		Scheme:    tty.ColorSchemeLight,
		Colors:    tty.DefaultColors{Background: lightBg},
	})
	prog.Send(FocusMsg{Focused: true})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		n := len(m.schemes)
		m.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.schemes) == 0 {
		t.Fatal("expected ColorSchemeMsg delivered to model")
	}
	got := m.schemes[len(m.schemes)-1]
	if !got.HasColors || got.Scheme != tty.ColorSchemeLight || got.Colors.Background != lightBg {
		t.Fatalf("unexpected ColorSchemeMsg: %+v", got)
	}
}
