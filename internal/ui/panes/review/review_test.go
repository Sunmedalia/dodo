package review_test

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/review"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeReviewPort struct {
	mu           sync.Mutex
	snapshot     appport.ReviewSnapshot
	listErr      error
	listCalls    int
	fileDecs     []appport.ReviewDecision
	hunkDecs     []appport.ReviewHunkDecision
	expandReqs   []appport.ReviewContextRequest
	fileDecErr   error
	hunkDecErr   error
	expandErr    error
	expandResult appport.ReviewHunkContext
	onFileDec    func(appport.ReviewDecision) (appport.ReviewDecisionResult, error)
	onHunkDec    func(appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error)
}

func (f *fakeReviewPort) ListReviewFiles(_ context.Context, _ int) (appport.ReviewSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listErr != nil {
		return appport.ReviewSnapshot{}, f.listErr
	}
	cp := f.snapshot
	cp.Files = append([]appport.ReviewFileSummary(nil), f.snapshot.Files...)
	return cp, nil
}

func (f *fakeReviewPort) DecideReviewFile(_ context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	f.mu.Lock()
	f.fileDecs = append(f.fileDecs, dec)
	fn := f.onFileDec
	err := f.fileDecErr
	f.mu.Unlock()
	if fn != nil {
		return fn(dec)
	}
	if err != nil {
		return appport.ReviewDecisionResult{}, err
	}
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action, Message: "ok"}, nil
}

func (f *fakeReviewPort) DecideReviewHunk(_ context.Context, dec appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	f.mu.Lock()
	f.hunkDecs = append(f.hunkDecs, dec)
	fn := f.onHunkDec
	err := f.hunkDecErr
	f.mu.Unlock()
	if fn != nil {
		return fn(dec)
	}
	if err != nil {
		return appport.ReviewDecisionResult{}, err
	}
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action, Message: "ok"}, nil
}

func (f *fakeReviewPort) ExpandReviewContext(_ context.Context, req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expandReqs = append(f.expandReqs, req)
	if f.expandErr != nil {
		return appport.ReviewHunkContext{}, f.expandErr
	}
	res := f.expandResult
	if res.Path == "" {
		res.Path = req.Path
		res.WorkspaceID = req.WorkspaceID
		res.HunkIndex = req.HunkIndex
		res.Direction = req.Direction
	}
	return res, nil
}

type paneAdapter struct {
	model   *review.Model
	ctx     pane.Context
	notices []string
}

func (a *paneAdapter) Init() runtime.Cmd {
	return a.model.Init()
}

func (a *paneAdapter) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	if rm, ok := msg.(runtime.ResizeMsg); ok {
		a.ctx.Width = rm.Width
		a.ctx.Height = rm.Height
	}
	cmd := a.model.Update(msg, a.ctx)
	return a, cmd
}

func (a *paneAdapter) View(c *render.Canvas, hm *render.HitMap) {
	a.model.View(c, hm, a.ctx)
}

func (a *paneAdapter) Subs() runtime.SubSet {
	return nil
}

func newTestHarness(t *testing.T, port *fakeReviewPort, w, h int) (*runtime.TestHarness, *review.Model, *paneAdapter) {
	t.Helper()
	m := review.New("rev-1", 7, port)
	var a *paneAdapter
	a = &paneAdapter{
		model: m,
		ctx: pane.Context{
			PaneID:      1,
			PaneUID:     "rev-1",
			WorkspaceID: 7,
			Title:       "Review",
			Focused:     true,
			Width:       w,
			Height:      h,
			Theme:       theme.DarkTheme(),
			Notify: func(kind, text string) {
				a.notices = append(a.notices, kind+":"+text)
			},
		},
	}
	th := runtime.NewTestHarness(a, w, h)
	th.DrainCmds(context.Background())
	th.Draw()
	return th, m, a
}

func sampleSnapshot() appport.ReviewSnapshot {
	return appport.ReviewSnapshot{
		WorkspaceID: 7,
		StateGen:    1,
		Files: []appport.ReviewFileSummary{
			{
				Path:        "/repo/main.go",
				RelPath:     "main.go",
				Status:      "pending",
				Added:       3,
				Removed:     1,
				Revision:    42,
				ContentHash: "sha256:aaa111",
				Hunks: []appport.ReviewHunk{
					{
						Index:    0,
						Status:   "pending",
						OldStart: 5, OldCount: 3,
						NewStart: 5, NewCount: 4,
						Added: 2, Removed: 1,
						Header: "@@ -5,3 +5,4 @@ func main()",
						Lines: []appport.ReviewDiffLine{
							{Kind: "context", OldLine: 5, NewLine: 5, Text: "func main() {"},
							{Kind: "del", OldLine: 6, Text: "    oldToken := 1"},
							{Kind: "add", NewLine: 6, Text: "    newToken := 2"},
							{Kind: "add", NewLine: 7, Text: "    extraToken := 3"},
							{Kind: "context", OldLine: 7, NewLine: 8, Text: "}"},
						},
						ContextAbove: 4,
						ContextBelow: 10,
					},
					{
						Index:    1,
						Status:   "pending",
						OldStart: 20, OldCount: 2,
						NewStart: 21, NewCount: 3,
						Added: 1, Removed: 0,
						Header: "@@ -20,2 +21,3 @@ func helper()",
						Lines: []appport.ReviewDiffLine{
							{Kind: "context", OldLine: 20, NewLine: 21, Text: "func helper() {"},
							{Kind: "add", NewLine: 22, Text: "    return newToken"},
							{Kind: "context", OldLine: 21, NewLine: 23, Text: "}"},
						},
					},
				},
			},
			{
				Path:        "/repo/util.go",
				RelPath:     "util.go",
				Status:      "accepted",
				Added:       1,
				Removed:     0,
				Revision:    11,
				ContentHash: "sha256:bbb222",
				Diff:        "@@ -1,1 +1,2 @@\n package main\n+// util accepted\n",
			},
			{
				Path:        "/repo/bad.go",
				RelPath:     "bad.go",
				Status:      "rejected",
				Added:       0,
				Removed:     2,
				Revision:    12,
				ContentHash: "sha256:ccc333",
				Diff:        "@@ -1,2 +1,0 @@\n-line1\n-line2\n",
			},
		},
	}
}

func TestListLoadingEventsAndResponsiveQueue(t *testing.T) {
	port := &fakeReviewPort{snapshot: sampleSnapshot()}
	th, m, _ := newTestHarness(t, port, 110, 24)

	if m.Kind() != "diff" || m.PaneUID() != "rev-1" || m.Badge() != "1 pending" {
		t.Fatalf("pane metadata mismatch: kind=%q uid=%q badge=%q", m.Kind(), m.PaneUID(), m.Badge())
	}

	view := th.ViewText()
	// Wide (>=90) renders file queue with status badges and +/- counters + right diff.
	for _, want := range []string{"main.go", "util.go", "bad.go", "●", "✓", "✗", "+3", "-1", "newToken := 2"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected wide view to contain %q:\n%s", want, view)
		}
	}

	// Narrow (<64) hides file queue automatically while keeping diff visible.
	th.Resize(58, 20)
	narrowView := th.ViewText()
	if strings.Contains(narrowView, "util.go") {
		t.Fatalf("expected narrow (<64) view to hide left file queue:\n%s", narrowView)
	}
	if !strings.Contains(narrowView, "newToken := 2") {
		t.Fatalf("expected narrow view to keep diff visible:\n%s", narrowView)
	}

	// Relevant store events ("review.*", "file.*") trigger refresh; unrelated or other workspace ignored.
	port.mu.Lock()
	beforeCalls := port.listCalls
	port.mu.Unlock()

	th.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "pane.output", WorkspaceID: 7}})
	th.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "review.updated", WorkspaceID: 999}})
	th.DrainCmds(context.Background())

	port.mu.Lock()
	afterIgnored := port.listCalls
	port.mu.Unlock()
	if afterIgnored != beforeCalls {
		t.Fatalf("unexpected refresh calls on unrelated/other-ws events: before=%d after=%d", beforeCalls, afterIgnored)
	}

	th.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "review.updated", WorkspaceID: 7}})
	th.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "file.edited", WorkspaceID: 7}})
	th.DrainCmds(context.Background())

	port.mu.Lock()
	afterEvents := port.listCalls
	port.mu.Unlock()
	if afterEvents != beforeCalls+2 {
		t.Fatalf("expected 2 refreshes for review.*/file.* events, got %d", afterEvents-beforeCalls)
	}
}

func TestFileAndHunkNavigationMouseClickAndScroll(t *testing.T) {
	port := &fakeReviewPort{snapshot: sampleSnapshot()}
	th, m, _ := newTestHarness(t, port, 100, 14)

	// Hunk navigation with ]/[ and n/p.
	if m.CurrentHunk() != 0 {
		t.Fatalf("initial hunk = %d, want 0", m.CurrentHunk())
	}
	th.SendKey(tcell.KeyRune, ']', tcell.ModNone)
	if m.CurrentHunk() != 1 {
		t.Fatalf("after ']': hunk = %d, want 1", m.CurrentHunk())
	}
	th.SendKey(tcell.KeyRune, '[', tcell.ModNone)
	if m.CurrentHunk() != 0 {
		t.Fatalf("after '[': hunk = %d, want 0", m.CurrentHunk())
	}
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	if m.CurrentHunk() != 1 {
		t.Fatalf("after 'n': hunk = %d, want 1", m.CurrentHunk())
	}
	th.SendKey(tcell.KeyRune, 'p', tcell.ModNone)
	if m.CurrentHunk() != 0 {
		t.Fatalf("after 'p': hunk = %d, want 0", m.CurrentHunk())
	}

	// File navigation via j/k.
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	sel, ok := m.SelectedFile()
	if !ok || sel.RelPath != "util.go" {
		t.Fatalf("after 'j': selected = %+v, want util.go", sel)
	}
	th.SendKey(tcell.KeyRune, 'k', tcell.ModNone)
	sel, _ = m.SelectedFile()
	if sel.RelPath != "main.go" {
		t.Fatalf("after 'k': selected = %+v, want main.go", sel)
	}

	// File navigation via mouse click on HitMap target for index 2 (bad.go).
	th.Draw()
	var clickTarget render.HitTarget
	found := false
	for _, ht := range th.HitMap().Targets() {
		if ht.Kind == render.HitSidebarItem && ht.Index == 2 {
			clickTarget = ht
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected HitSidebarItem target for file index 2")
	}
	th.SendMouse(clickTarget.Rect.X+1, clickTarget.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	sel, _ = m.SelectedFile()
	if sel.RelPath != "bad.go" {
		t.Fatalf("after clicking file index 2: selected = %q, want bad.go", sel.RelPath)
	}

	// Scroll wheel & PgUp/PgDn on long diff.
	var longLines []appport.ReviewDiffLine
	for i := 1; i <= 40; i++ {
		longLines = append(longLines, appport.ReviewDiffLine{
			Kind:    "add",
			NewLine: i,
			Text:    fmt.Sprintf("line_%02d := %d", i, i),
		})
	}
	port.mu.Lock()
	port.snapshot.Files = []appport.ReviewFileSummary{{
		Path:        "/repo/long.go",
		RelPath:     "long.go",
		Status:      "pending",
		Added:       40,
		Revision:    1,
		ContentHash: "sha256:long",
		Hunks: []appport.ReviewHunk{{
			Index: 0, OldStart: 1, OldCount: 0, NewStart: 1, NewCount: 40,
			Header: "@@ -1,0 +1,40 @@",
			Lines:  longLines,
		}},
	}}
	port.mu.Unlock()
	th.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "review.updated", WorkspaceID: 7}})
	th.DrainCmds(context.Background())
	topText := th.ViewText()
	if !strings.Contains(topText, "line_01") {
		t.Fatalf("expected top of long diff to show line_01:\n%s", topText)
	}

	th.SendKey(tcell.KeyPgDn, 0, tcell.ModNone)
	pagedText := th.ViewText()
	if strings.Contains(pagedText, "line_01") {
		t.Fatalf("expected PgDn to scroll past line_01:\n%s", pagedText)
	}
	th.SendKey(tcell.KeyPgUp, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "line_01") {
		t.Fatalf("expected PgUp to scroll back to line_01:\n%s", th.ViewText())
	}

	// WheelDown over diff area (right side of 100-wide pane).
	th.SendMouse(60, 6, tcell.WheelDown, tcell.ModNone)
	if strings.Contains(th.ViewText(), "line_01") {
		t.Fatalf("expected WheelDown to scroll diff past line_01:\n%s", th.ViewText())
	}
}

func TestUnifiedAndSplitToggle(t *testing.T) {
	port := &fakeReviewPort{snapshot: sampleSnapshot()}
	th, m, _ := newTestHarness(t, port, 110, 20)

	if m.DiffMode() != kit.DiffModeUnified {
		t.Fatalf("initial diff mode = %v, want Unified", m.DiffMode())
	}
	if !strings.Contains(th.RowText(0), "UNIFIED") {
		t.Fatalf("expected header to show UNIFIED, got %q", th.RowText(0))
	}

	// Toggle via "v" (legacy parity; frees 's' for Git Stage).
	th.SendKey(tcell.KeyRune, 'v', tcell.ModNone)
	if m.DiffMode() != kit.DiffModeSplit {
		t.Fatalf("after 'v': diff mode = %v, want Split", m.DiffMode())
	}
	if !strings.Contains(th.RowText(0), "SPLIT") {
		t.Fatalf("expected header to show SPLIT, got %q", th.RowText(0))
	}
	// Verify side-by-side pairs oldToken and newToken on the same row.
	splitView := th.ViewText()
	paired := false
	for _, row := range strings.Split(splitView, "\n") {
		if strings.Contains(row, "oldToken") && strings.Contains(row, "newToken") {
			paired = true
			break
		}
	}
	if !paired {
		t.Fatalf("expected split view to pair oldToken and newToken side by side:\n%s", splitView)
	}

	// Toggle back via FocusActionMsg{Action: "toggle_diff_mode"}.
	th.Send(pane.FocusActionMsg{PaneUID: "rev-1", Action: "toggle_diff_mode"})
	if m.DiffMode() != kit.DiffModeUnified {
		t.Fatalf("after FocusActionMsg toggle_diff_mode: mode = %v, want Unified", m.DiffMode())
	}
}

func TestAcceptRejectPreconditionsAndStaleFeedback(t *testing.T) {
	port := &fakeReviewPort{snapshot: sampleSnapshot()}
	th, m, adapter := newTestHarness(t, port, 100, 20)

	// [A] Accept file dispatches DecideReviewFile with ExpectedRevision & ExpectedHash.
	th.SendKey(tcell.KeyRune, 'A', tcell.ModShift)
	th.DrainCmds(context.Background())

	port.mu.Lock()
	if len(port.fileDecs) != 1 {
		port.mu.Unlock()
		t.Fatalf("expected 1 DecideReviewFile call, got %d", len(port.fileDecs))
	}
	dec := port.fileDecs[0]
	port.mu.Unlock()
	if dec.Action != "accept" || dec.ExpectedRevision != 42 || dec.ExpectedHash != "sha256:aaa111" || dec.Path != "/repo/main.go" {
		t.Fatalf("unexpected accept file decision: %+v", dec)
	}

	// [R] Reject file dispatches DecideReviewFile with Action="reject".
	th.SendKey(tcell.KeyRune, 'R', tcell.ModShift)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	if len(port.fileDecs) != 2 || port.fileDecs[1].Action != "reject" {
		port.mu.Unlock()
		t.Fatalf("unexpected reject file decision: %+v", port.fileDecs)
	}
	port.mu.Unlock()

	// Move to hunk 1 and test [a] Accept hunk & [r] Reject hunk via DecideReviewHunk.
	th.SendKey(tcell.KeyRune, ']', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	th.DrainCmds(context.Background())
	th.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	th.DrainCmds(context.Background())

	port.mu.Lock()
	if len(port.hunkDecs) != 2 {
		port.mu.Unlock()
		t.Fatalf("expected 2 DecideReviewHunk calls, got %d", len(port.hunkDecs))
	}
	h0, h1 := port.hunkDecs[0], port.hunkDecs[1]
	port.mu.Unlock()
	if h0.Action != "accept_hunk" || h0.HunkIndex != 1 || h0.ExpectedRevision != 42 || h0.ExpectedHash != "sha256:aaa111" {
		t.Fatalf("unexpected accept_hunk decision: %+v", h0)
	}
	if h1.Action != "reject_hunk" || h1.HunkIndex != 1 || h1.ExpectedRevision != 42 || h1.ExpectedHash != "sha256:aaa111" {
		t.Fatalf("unexpected reject_hunk decision: %+v", h1)
	}

	// Stale-precondition error surfaces crisp in-pane feedback, calls Notify, and triggers refresh.
	port.mu.Lock()
	beforeLists := port.listCalls
	port.fileDecErr = appport.NewError(appport.CodeStalePrecondition, "file content changed on disk")
	port.mu.Unlock()

	th.SendKey(tcell.KeyRune, 'A', tcell.ModShift)
	th.DrainCmds(context.Background())

	banner, tone := m.Banner()
	if tone != kit.ToneWarning || !strings.Contains(banner, "Stale") || !strings.Contains(banner, "file content changed on disk") {
		t.Fatalf("expected stale warning banner, got tone=%v text=%q", tone, banner)
	}
	view := th.ViewText()
	if !strings.Contains(view, "STALE") || !strings.Contains(view, "file content changed on disk") {
		t.Fatalf("expected rendered pane to show stale error feedback:\n%s", view)
	}
	port.mu.Lock()
	afterLists := port.listCalls
	port.mu.Unlock()
	if afterLists <= beforeLists {
		t.Fatalf("expected automatic refresh after stale precondition, calls before=%d after=%d", beforeLists, afterLists)
	}
	foundWarnNotice := false
	for _, n := range adapter.notices {
		if strings.HasPrefix(n, "warning:") && strings.Contains(n, "Stale") {
			foundWarnNotice = true
			break
		}
	}
	if !foundWarnNotice {
		t.Fatalf("expected warning Notify callback, got %v", adapter.notices)
	}
}

func TestExpandContextAndSearchAndEmptyState(t *testing.T) {
	port := &fakeReviewPort{
		snapshot: sampleSnapshot(),
		expandResult: appport.ReviewHunkContext{
			Above: []appport.ReviewDiffLine{
				{Kind: "context", OldLine: 4, NewLine: 4, Text: "// expanded_context_above"},
			},
			Below: []appport.ReviewDiffLine{
				{Kind: "context", OldLine: 8, NewLine: 9, Text: "// expanded_context_below"},
			},
			RemainingAbove: 3,
			RemainingBelow: 9,
		},
	}
	th, m, _ := newTestHarness(t, port, 100, 22)

	// [e] expands context around current hunk and renders expanded lines into DiffView.
	th.SendKey(tcell.KeyRune, 'e', tcell.ModNone)
	th.DrainCmds(context.Background())

	port.mu.Lock()
	if len(port.expandReqs) != 1 || port.expandReqs[0].HunkIndex != 0 || port.expandReqs[0].Path != "/repo/main.go" {
		port.mu.Unlock()
		t.Fatalf("unexpected ExpandReviewContext requests: %+v", port.expandReqs)
	}
	port.mu.Unlock()

	view := th.ViewText()
	if !strings.Contains(view, "expanded_context_above") || !strings.Contains(view, "expanded_context_below") {
		t.Fatalf("expected expanded context lines in view:\n%s", view)
	}

	// In-pane search via FocusActionMsg{Action: "search"} with n/N match jump.
	th.Send(pane.FocusActionMsg{PaneUID: "rev-1", Action: "search"})
	if !m.AcceptsRawKeys() {
		t.Fatal("expected AcceptsRawKeys() == true while search input is active")
	}
	for _, r := range "newToken" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if m.AcceptsRawKeys() {
		t.Fatal("expected AcceptsRawKeys() == false after confirming search")
	}
	searchView := th.ViewText()
	if !strings.Contains(searchView, "2 matches") {
		t.Fatalf("expected 2 matches for 'newToken' in search bar:\n%s", searchView)
	}
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'N', tcell.ModShift)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// Empty state renders "All changes reviewed ✓".
	port.mu.Lock()
	port.snapshot.Files = nil
	port.mu.Unlock()
	th.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "review.updated", WorkspaceID: 7}})
	th.DrainCmds(context.Background())
	emptyView := th.ViewText()
	if !strings.Contains(emptyView, "All changes reviewed ✓") {
		t.Fatalf("expected inviting empty state message:\n%s", emptyView)
	}
}

func TestRawDiffContextExpandAndSlashSearchPasteAndHeaderClicks(t *testing.T) {
	port := &fakeReviewPort{
		snapshot: appport.ReviewSnapshot{
			WorkspaceID: 7,
			StateGen:    2,
			Files: []appport.ReviewFileSummary{
				{
					Path:        "/repo/raw.go",
					RelPath:     "raw.go",
					Status:      "pending",
					Added:       1,
					Removed:     1,
					Revision:    9,
					ContentHash: "sha256:raw",
					Diff:        "@@ -10,3 +10,3 @@ func raw()\n line10\n-oldRaw\n+newRaw\n line12\n",
				},
			},
		},
		expandResult: appport.ReviewHunkContext{
			Above: []appport.ReviewDiffLine{{Kind: "context", OldLine: 9, NewLine: 9, Text: "// raw_above_9"}},
			Below: []appport.ReviewDiffLine{{Kind: "context", OldLine: 13, NewLine: 13, Text: "// raw_below_13"}},
		},
	}
	th, m, _ := newTestHarness(t, port, 100, 20)

	// Expand context when only raw Diff is present (Hunks slice empty).
	th.SendKey(tcell.KeyRune, 'e', tcell.ModNone)
	th.DrainCmds(context.Background())
	view := th.ViewText()
	if !strings.Contains(view, "raw_above_9") || !strings.Contains(view, "raw_below_13") {
		t.Fatalf("expected raw diff expanded context lines:\n%s", view)
	}

	// Open search via "/" and insert via PasteMsg.
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	th.Send(runtime.PasteMsg{Text: "newRaw"})
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "1 matches") {
		t.Fatalf("expected 1 match for pasted search:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// Click UNIFIED/SPLIT mode button in header via HitMap.
	th.Draw()
	var modeBtn render.HitTarget
	found := false
	for _, ht := range th.HitMap().Targets() {
		if ht.Kind == render.HitButton && strings.HasSuffix(ht.ID, ":btn:mode") {
			modeBtn = ht
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected header mode toggle HitButton target")
	}
	th.SendMouse(modeBtn.Rect.X+1, modeBtn.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	if m.DiffMode() != kit.DiffModeSplit {
		t.Fatalf("expected clicking mode button to switch to Split, got %v", m.DiffMode())
	}
}

func TestConcurrentCommandRaceSafetyAndZeroSiblingImports(t *testing.T) {
	// Verify review package has zero imports of sibling panes under internal/ui/panes/.
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob review package files: %v", err)
	}
	fset := token.NewFileSet()
	for _, fn := range files {
		if strings.HasSuffix(fn, "_test.go") {
			continue
		}
		astFile, err := parser.ParseFile(fset, fn, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", fn, err)
		}
		for _, imp := range astFile.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(p, "dodo/internal/ui/panes/") {
				t.Fatalf("forbidden sibling pane import %q in %s", p, fn)
			}
		}
	}

	// Execute multiple returned commands concurrently across goroutines under -race.
	port := &fakeReviewPort{snapshot: sampleSnapshot()}
	m := review.New("rev-race", 7, port)
	ctx := pane.Context{PaneUID: "rev-race", WorkspaceID: 7, Width: 100, Height: 24, Theme: theme.DarkTheme()}
	initCmd := m.Init()
	msg := initCmd(context.Background())
	m.Update(msg, ctx)

	cmds := []runtime.Cmd{
		m.Update(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "review.updated", WorkspaceID: 7}}, ctx),
		m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "e", tcell.ModNone)}, ctx),
		m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone)}, ctx),
	}
	msgs := make([]runtime.Msg, len(cmds))
	var wg sync.WaitGroup
	for i, c := range cmds {
		if c == nil {
			continue
		}
		wg.Add(1)
		go func(idx int, fn runtime.Cmd) {
			defer wg.Done()
			msgs[idx] = fn(context.Background())
		}(i, c)
	}
	wg.Wait()
	for _, rmsg := range msgs {
		if rmsg != nil {
			m.Update(rmsg, ctx)
		}
	}
}

func TestWaveAReviewOpenFileFocusSwitchInlineHunkClickAndWrap(t *testing.T) {
	port := &fakeReviewPort{snapshot: sampleSnapshot()}
	th, m, adapter := newTestHarness(t, port, 100, 20)
	var opened []string
	adapter.ctx.OpenFile = func(p string, line int) {
		opened = append(opened, fmt.Sprintf("%s:%d", p, line))
	}

	// 1. 'o' opens active file at current hunk line (hunk 0 starts at line 5).
	th.SendKey(tcell.KeyRune, 'o', tcell.ModNone)
	if len(opened) != 1 || opened[0] != "main.go:5" {
		t.Fatalf("expected 'o' to open main.go:5, got %v", opened)
	}

	// 2. Inline hunk button [a:Acc] click triggers DecideReviewHunk on that hunk.
	th.Draw()
	var accBtn render.HitTarget
	found := false
	for _, ht := range th.HitMap().Targets() {
		if ha, ok := ht.Data.(kit.DiffHunkAction); ok && ha.Action == "accept_hunk" && ha.HunkIndex == 0 {
			accBtn = ht
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected inline DiffHunkAction accept_hunk button on hunk 0")
	}
	th.SendMouse(accBtn.Rect.X+1, accBtn.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	hunkCalls := len(port.hunkDecs)
	port.mu.Unlock()
	if hunkCalls != 1 {
		t.Fatalf("expected clicking inline [a:Acc] to dispatch DecideReviewHunk, got %d calls", hunkCalls)
	}

	// 3. Inline hunk click focused diff body, so j scrolls diff without switching files;
	// 'h' returns focus to file queue, where j switches to util.go; Tab returns to diff.
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	sel, _ := m.SelectedFile()
	if sel.RelPath != "main.go" {
		t.Fatalf("expected j in diff focus to scroll diff, not switch file (got %q)", sel.RelPath)
	}
	th.SendKey(tcell.KeyRune, 'h', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	sel, _ = m.SelectedFile()
	if sel.RelPath != "util.go" {
		t.Fatalf("expected j after returning to queue focus to select util.go (got %q)", sel.RelPath)
	}
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'k', tcell.ModNone)
	sel, _ = m.SelectedFile()
	if sel.RelPath != "util.go" {
		t.Fatalf("expected Tab to switch back to diff focus so k does not change file (got %q)", sel.RelPath)
	}

	// 4. 'w' toggles soft-wrap cleanly.
	th.SendKey(tcell.KeyRune, 'w', tcell.ModNone)
	_ = th.ViewText()
}
