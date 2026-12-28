package runtime

import (
	"bytes"
	"strings"
	"sync"
	"testing"

	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

type recordingTty struct {
	tcell.Tty
	mu  sync.Mutex
	out bytes.Buffer
}

func (r *recordingTty) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.out.Write(p)
	r.mu.Unlock()
	return r.Tty.Write(p)
}

func (r *recordingTty) DrainString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.out.String()
	r.out.Reset()
	return s
}

type diffTestModel struct {
	row0 string
	row1 string
	row2 string
	st0  tcell.Style
}

func (m *diffTestModel) Init() Cmd               { return nil }
func (m *diffTestModel) Update(Msg) (Model, Cmd) { return m, nil }
func (m *diffTestModel) Subs() SubSet            { return nil }
func (m *diffTestModel) View(c *render.Canvas, _ *render.HitMap) {
	st0 := m.st0
	if st0 == (tcell.Style{}) {
		st0 = tcell.StyleDefault
	}
	c.DrawText(0, 0, c.Width(), m.row0, st0)
	c.DrawText(0, 1, c.Width(), m.row1, tcell.StyleDefault)
	c.DrawText(0, 2, c.Width(), m.row2, tcell.StyleDefault)
}

func TestProgramDoubleBufferSkipsUnchangedWideCharReEmission(t *testing.T) {
	mock := vt.NewMockTerm(vt.MockOptSize{X: 30, Y: 5})
	rec := &recordingTty{Tty: mock}
	scr, err := tcell.NewTerminfoScreenFromTty(rec, tcell.OptNegotiation(false))
	if err != nil {
		t.Fatalf("NewTerminfoScreenFromTty: %v", err)
	}
	if err := scr.Init(); err != nil {
		t.Fatalf("scr.Init: %v", err)
	}
	defer scr.Fini()

	m := &diffTestModel{
		row0: "你好世界命令怎么",
		row1: "count=1",
		row2: "a中好b",
	}
	prog := NewProgram(scr, m, Options{})

	// Frame 1 (initial full draw): emits CJK row 0 and count=1.
	_ = rec.DrainString()
	prog.renderFrame()
	wire1 := rec.DrainString()
	if !strings.Contains(wire1, "你好世界命令怎么") && !strings.Contains(wire1, "你") {
		t.Fatalf("frame 1 did not emit CJK row: %q", wire1)
	}

	// Frame 2: row 0 is UNCHANGED CJK; only row 1 changes ("count=1" -> "count=2").
	// Double-buffered diffing must NOT re-emit CJK glyphs or tcell's "  \b\b" wide-char clobber.
	m.row1 = "count=2"
	prog.renderFrame()
	wire2 := rec.DrainString()
	if !strings.Contains(wire2, "2") {
		t.Fatalf("frame 2 did not emit updated cell '2': %q", wire2)
	}
	for _, forbidden := range []string{"你", "好", "世", "界", "命", "令", "怎", "么", "  \b\b"} {
		if strings.Contains(wire2, forbidden) {
			t.Fatalf("frame 2 unnecessarily re-emitted unchanged wide glyph %q on wire: %q", forbidden, wire2)
		}
	}

	// Frame 3: zero changes at all -> zero bytes written to TTY (no Show() overhead).
	prog.renderFrame()
	wire3 := rec.DrainString()
	if wire3 != "" {
		t.Fatalf("frame 3 with zero changes emitted %d bytes: %q", len(wire3), wire3)
	}

	// Frame 4: shift wide glyphs left by 1 column ("a中好b" -> "中好xy") and verify screen consistency.
	m.row2 = "中好xy"
	prog.renderFrame()
	wire4 := rec.DrainString()
	if !strings.Contains(wire4, "中") || !strings.Contains(wire4, "好") || !strings.Contains(wire4, "x") || !strings.Contains(wire4, "y") {
		t.Fatalf("frame 4 wide shift did not emit shifted glyphs: %q", wire4)
	}
}

func TestFlushDoubleBufferWideCharTransitionsOnFakeScreen(t *testing.T) {
	scr := newFakeScreen(12, 3)
	m := &diffTestModel{
		row0: "a中好b",
		row1: "你好XY",
		row2: "1234",
	}
	prog := NewProgram(scr, m, Options{})

	// Frame 1
	prog.renderFrame()
	if got := scr.rowText(0); got != "a中好b" {
		t.Fatalf("frame 1 row 0 = %q", got)
	}

	// Frame 2: shift wide chars left by 1 col, overwrite wide with narrow, overwrite narrow with wide.
	m.row0 = "中好xy"
	m.row1 = "abcdXY"
	m.row2 = "世界"
	prog.renderFrame()
	if got := scr.rowText(0); got != "中好xy" {
		t.Fatalf("frame 2 row 0 = %q, want %q", got, "中好xy")
	}
	if got := scr.rowText(1); got != "abcdXY" {
		t.Fatalf("frame 2 row 1 = %q, want %q", got, "abcdXY")
	}
	if got := scr.rowText(2); got != "世界" {
		t.Fatalf("frame 2 row 2 = %q, want %q", got, "世界")
	}

	// Frame 3: style-only change on wide char updates style cleanly.
	m.st0 = tcell.StyleDefault.Bold(true)
	prog.renderFrame()
	cell, ok := scr.buf.CellAt(0, 0)
	if !ok || cell.Main != '中' || !cell.Style.HasBold() {
		t.Fatalf("frame 3 style-only change failed: cell=%+v ok=%v", cell, ok)
	}

	// Frame 4: no-op incremental frame skips scr.Show().
	beforeShow, _ := scr.counts()
	prog.renderFrame()
	afterShow, _ := scr.counts()
	if afterShow != beforeShow {
		t.Fatalf("no-op frame called Show(): before=%d after=%d", beforeShow, afterShow)
	}
}
