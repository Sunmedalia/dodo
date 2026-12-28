package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type fakeDragSurface struct {
	appport.WorkbenchSurfacePort
	mu         sync.Mutex
	breakCalls []string
	joinCalls  []appport.JoinPaneRequest
	rootCalls  []appport.RootSplitMoveRequest
	mergeCalls []appport.MergeTabRequest
}

func (f *fakeDragSurface) BreakPane(_ context.Context, target, _ string) (appport.TabActionResult, error) {
	f.mu.Lock()
	f.breakCalls = append(f.breakCalls, target)
	f.mu.Unlock()
	return appport.TabActionResult{OK: true}, nil
}

func (f *fakeDragSurface) JoinPane(_ context.Context, req appport.JoinPaneRequest) error {
	f.mu.Lock()
	f.joinCalls = append(f.joinCalls, req)
	f.mu.Unlock()
	return nil
}

func (f *fakeDragSurface) MovePaneToRootSplit(_ context.Context, req appport.RootSplitMoveRequest) error {
	f.mu.Lock()
	f.rootCalls = append(f.rootCalls, req)
	f.mu.Unlock()
	return nil
}

func (f *fakeDragSurface) MergeTabIntoPane(_ context.Context, req appport.MergeTabRequest) error {
	f.mu.Lock()
	f.mergeCalls = append(f.mergeCalls, req)
	f.mu.Unlock()
	return nil
}

func TestWaveC3PaneHeaderDragDropAndTabMerge(t *testing.T) {
	fb := newFakeBackend()
	ds := &fakeDragSurface{WorkbenchSurfacePort: fb}
	client := fb.client()
	client.Surface = ds

	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond
	h := runtime.NewTestHarness(m, 140, 40)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 140, Height: 40})
	for range 3 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	// Locate pn_agent header button and pn_term body rect.
	var hdrX, hdrY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "pane:header:pn_agent" {
			hdrX, hdrY = tgt.Rect.X+2, tgt.Rect.Y
			break
		}
	}
	termRect, ok := m.paneRects["pn_term"]
	if !ok || hdrX == 0 {
		t.Fatalf("expected pane:header:pn_agent and pn_term rect, hdr=(%d,%d) ok=%v", hdrX, hdrY, ok)
	}

	// 1. Drag pn_agent header to center of pn_term -> SwapPane.
	h.SendMouse(hdrX, hdrY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(termRect.X+termRect.W/2, termRect.Y+termRect.H/2, tcell.ButtonPrimary, tcell.ModNone)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Swap Panes") {
		t.Fatalf("expected live drop preview 'Swap Panes'")
	}
	h.SendMouse(termRect.X+termRect.W/2, termRect.Y+termRect.H/2, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	fb.mu.Lock()
	swaps := append([]struct{ src, dst string }(nil), fb.swaps...)
	fb.mu.Unlock()
	if len(swaps) != 1 || swaps[0].src != "pn_agent" || swaps[0].dst != "pn_term" {
		t.Fatalf("expected SwapPane(pn_agent, pn_term), swaps=%+v", swaps)
	}

	// 2. Drag pn_agent header to right edge of pn_term -> JoinPane horizontal split.
	h.SendMouse(hdrX, hdrY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(termRect.X+termRect.W-3, termRect.Y+termRect.H/2, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(termRect.X+termRect.W-3, termRect.Y+termRect.H/2, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	ds.mu.Lock()
	if len(ds.joinCalls) != 1 || ds.joinCalls[0].Source != "pn_agent" || ds.joinCalls[0].Target != "pn_term" || ds.joinCalls[0].Axis != "horizontal" {
		t.Fatalf("expected JoinPane(pn_agent -> pn_term horizontal), got %+v", ds.joinCalls)
	}
	ds.mu.Unlock()

	// 3. Drag pn_agent header to far-right outer edge of mainRect -> MovePaneToRootSplit.
	h.SendMouse(hdrX, hdrY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.mainRect.X+m.mainRect.W-1, m.mainRect.Y+m.mainRect.H/2, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.mainRect.X+m.mainRect.W-1, m.mainRect.Y+m.mainRect.H/2, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	ds.mu.Lock()
	if len(ds.rootCalls) != 1 || ds.rootCalls[0].Source != "pn_agent" || ds.rootCalls[0].Axis != "horizontal" {
		t.Fatalf("expected MovePaneToRootSplit, got %+v", ds.rootCalls)
	}
	ds.mu.Unlock()

	// 4. Drag pn_agent header to empty TopBar area -> BreakPane into new tab.
	h.SendMouse(hdrX, hdrY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.topBarRect.X+m.topBarRect.W-20, m.topBarRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.topBarRect.X+m.topBarRect.W-20, m.topBarRect.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	ds.mu.Lock()
	if len(ds.breakCalls) != 1 || ds.breakCalls[0] != "pn_agent" {
		t.Fatalf("expected BreakPane(pn_agent), got %+v", ds.breakCalls)
	}
	ds.mu.Unlock()

	// 5. Drag pn_agent header onto Tab 2 pill -> JoinPane into Tab 2's pane (pn_diff).
	tabRects := m.activeTabBar.ItemRects()
	if len(tabRects) < 2 {
		t.Fatalf("expected at least 2 tab rects")
	}
	t2 := tabRects[1]
	h.SendMouse(hdrX, hdrY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(t2.X+1, t2.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(t2.X+1, t2.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	ds.mu.Lock()
	if len(ds.joinCalls) != 2 || ds.joinCalls[1].Target != "pn_diff" {
		t.Fatalf("expected JoinPane into Tab 2 pane pn_diff, got %+v", ds.joinCalls)
	}
	ds.mu.Unlock()

	// 5. Drag inactive Tab 2 down onto Tab 1's pn_term body -> MergeTabIntoPane.
	h.SendMouse(t2.X+1, t2.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(termRect.X+termRect.W/2, termRect.Y+termRect.H/2, tcell.ButtonPrimary, tcell.ModNone)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Merge Tab") {
		t.Fatalf("expected live 'Merge Tab' drop preview when dragging inactive Tab 2 onto Tab 1 canvas")
	}
	h.SendMouse(termRect.X+termRect.W/2, termRect.Y+termRect.H/2, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	ds.mu.Lock()
	if len(ds.mergeCalls) != 1 || ds.mergeCalls[0].SrcTabID != 11 || ds.mergeCalls[0].DstTabID != 10 {
		t.Fatalf("expected MergeTabIntoPane(src=11 -> dst=10), got %+v", ds.mergeCalls)
	}
	ds.mu.Unlock()
}

func TestWaveC3ShellMouseSelectionDragDoubleAndTripleClick(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Panes[0].Kind = "files"
	var copied []string
	ip := &integratedPorts{
		filesTree: appport.FilesTreeResult{
			WorkspaceID: 1,
			Root:        "/repo/main-app",
			Entries:     []appport.FilesTreeEntry{{Path: "/repo/main-app/notes.txt", RelPath: "notes.txt", Name: "notes.txt"}},
		},
		filePreviews: map[string]appport.FilePreviewResult{
			"/repo/main-app/notes.txt": {
				WorkspaceID: 1,
				Path:        "/repo/main-app/notes.txt",
				RelPath:     "notes.txt",
				Lines:       []string{"Ready to collaborate with external agents"},
				TotalLines:  1,
			},
		},
	}
	client := fb.client()
	client.Files = ip
	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
		ClipboardCopy: func(text string) error {
			copied = append(copied, text)
			return nil
		},
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	m.nowFn = func() time.Time { return now }

	h := runtime.NewTestHarness(m, 140, 40)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 140, Height: 40})
	for range 3 {
		h.DrainCmds(ctx)
	}
	h.Send(files.OpenFileMsg{PaneUID: "pn_agent", Path: "/repo/main-app/notes.txt", Line: 1})
	for range 2 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	// Find the rendered "Ready to collaborate" text inside pn_agent body.
	agentRect := m.paneRects["pn_agent"]
	targetX, targetY := -1, -1
	for y := agentRect.Y; y < agentRect.Y+agentRect.H; y++ {
		var row strings.Builder
		for x := agentRect.X; x < agentRect.X+agentRect.W; x++ {
			r, _ := m.snapRuneAt(x, y)
			row.WriteRune(r)
		}
		if idx := strings.Index(row.String(), "collaborate"); idx >= 0 {
			targetX = agentRect.X + len([]rune(row.String()[:idx]))
			targetY = y
			break
		}
	}
	if targetX < 0 {
		t.Fatalf("could not find 'collaborate' in pn_agent body")
	}

	// 1. Click-drag across "collaborate" -> release copies exact substring.
	h.SendMouse(targetX, targetY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(targetX+10, targetY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(targetX+10, targetY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(copied) == 0 || copied[len(copied)-1] != "collaborate" {
		t.Fatalf("expected drag-selection to copy 'collaborate', got %v", copied)
	}

	// 2. Double-click on 'collaborate' selects whole word.
	now = now.Add(time.Second)
	h.SendMouse(targetX+3, targetY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(targetX+3, targetY, tcell.ButtonNone, tcell.ModNone)
	now = now.Add(100 * time.Millisecond)
	h.SendMouse(targetX+3, targetY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(targetX+3, targetY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(copied) < 2 || copied[len(copied)-1] != "collaborate" {
		t.Fatalf("expected double-click to copy word 'collaborate', got %v", copied)
	}

	// 3. Triple-click selects whole line inside pane.
	now = now.Add(100 * time.Millisecond)
	h.SendMouse(targetX+3, targetY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(targetX+3, targetY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(copied) < 3 || !strings.Contains(copied[len(copied)-1], "Ready to collaborate") {
		t.Fatalf("expected triple-click to copy full line containing 'Ready to collaborate', got %v", copied)
	}
}
