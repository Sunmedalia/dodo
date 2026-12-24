package clientapp

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

func TestPromptWrapsLongOptionsAndPatchLines(t *testing.T) {
	lines := wrapPromptLines([]string{"1. 确认", "abcde\n\nend"}, 4)
	if got := strings.Join(lines, "|"); got != "1. |确认|abcd|e||end" {
		t.Fatalf("lost content in prompt: %q", got)
	}
}

func TestGateShortcutWaitsForExplicitChoice(t *testing.T) {
	m := newParityMockClient()
	a := New(Options{Client: m.client()})
	ctx := context.Background()
	if err := a.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	a.SetView(ViewTasks)
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if got := m.runs[0].Tasks[0].Gates[0].Resolution; got != "" {
		t.Fatalf("g submitted %s before selection", got)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "2", tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if got := m.runs[0].Tasks[0].Gates[0].Resolution; got != "2" {
		t.Fatalf("explicit choice: %q", got)
	}
}

type probeRun struct {
	*parityMockClient
	id, hash string
}

func (p *probeRun) VerifyRun(ctx context.Context, r appport.VerifyRunRequest) (appport.RunActionResult, error) {
	p.id = r.RunID
	return appport.RunActionResult{}, nil
}

func (p *probeRun) IntegrateRun(_ context.Context, id, hash string) (appport.RunActionResult, error) {
	p.id, p.hash = id, hash
	return appport.RunActionResult{}, nil
}

func TestIntegrationPromptConfirmsOriginalDiff(t *testing.T) {
	m := newParityMockClient()
	c := m.client()
	p := &probeRun{parityMockClient: m}
	c.Tasks = p
	scr := newMockScreen(t, 120, 24)
	a := New(Options{Client: c, Screen: scr})
	ctx := context.Background()
	if err := a.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	a.SetView(ViewTasks)
	orig := m.runs[0].ID
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "I", tcell.ModNone))
	a.Draw()
	if !strings.Contains(screenDump(scr), "test patch") {
		t.Fatal("integration prompt did not show the patch")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if p.id != "" {
		t.Fatal("blank input integrated without explicit confirmation")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "I", tcell.ModNone))
	m.runs = append([]appport.RunSummary{{ID: "different"}}, m.runs...)
	if err := a.RefreshFocused(ctx); err != nil {
		t.Fatal(err)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "yes", tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if p.id != orig || p.hash != "reviewed" {
		t.Fatalf("integration did not retain the reviewed target: %q %q", p.id, p.hash)
	}
}

func TestVerificationPromptBindsOriginalRun(t *testing.T) {
	m := newParityMockClient()
	c := m.client()
	p := &probeRun{parityMockClient: m}
	c.Tasks = p
	a := New(Options{Client: c})
	ctx := context.Background()
	if err := a.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	a.SetView(ViewTasks)
	orig := m.runs[0].ID
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "V", tcell.ModNone))
	m.runs = append([]appport.RunSummary{{ID: "different"}}, m.runs...)
	if err := a.RefreshFocused(ctx); err != nil {
		t.Fatal(err)
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "test", tcell.ModNone))
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if p.id != orig {
		t.Fatalf("V opened for %s but invoked on %s", orig, p.id)
	}
}

func TestReviewTracksSelectedHunk(t *testing.T) {
	m := newParityMockClient()
	m.reviews[1][0].Hunks[0].Lines = make([]appport.ReviewDiffLine, 40)
	m.reviews[1][0].Hunks[0].Lines[39].Text = "last line"
	scr := newMockScreen(t, 120, 24)
	a := New(Options{Client: m.client(), Screen: scr})
	ctx := context.Background()
	if err := a.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	a.SetView(ViewReview)
	for range 12 {
		a.handleKey(ctx, tcell.NewEventKey(tcell.KeyPgDn, "", tcell.ModNone))
	}
	a.Draw()
	if !strings.Contains(screenDump(scr), "last line") {
		t.Fatal("could not scroll to the end of the hunk")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyPgUp, "", tcell.ModNone))
	a.Draw()
	if strings.Contains(screenDump(scr), "last line") {
		t.Fatal("page up did not move away from the end")
	}
	a.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	a.Draw()
	if a.ViewState().SelectedHunkIdx != 1 {
		t.Fatal("did not navigate")
	}
	if !strings.Contains(screenDump(scr), "Hunk #2") {
		t.Fatal("selected hunk 2 but only hunk 1 is visible")
	}
}
