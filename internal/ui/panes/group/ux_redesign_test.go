package group_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

func TestUXRedesignCalmHeaderFooterQuickModeAndUnifiedMenu(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{
				ID: "g1", Name: "arch", Topic: "API review", MemberCount: 2,
				Policy: appport.GroupPolicy{DispatchMode: "parallel"},
			}},
			members: []appport.GroupMemberSummary{
				{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", PaneUID: "pn_c", Status: "online", Hidden: true, ManagedHidden: true, EffectiveModel: "claude-sonnet-4-6", EffectiveEffort: "high", Role: "architect"},
				{ID: "m2", GroupID: "g1", Alias: "codex", AgentID: "codex", PaneUID: "pn_x", Status: "online", EffectiveModel: "gpt-5.4", Role: "reviewer"},
			},
			messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", GroupID: "g1", SenderType: "human", SenderAlias: "you", Body: "Check auth", CreatedAt: now},
				{Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", GroupID: "g1", SenderType: "agent", SenderAlias: "claude", Body: "Looks solid", CreatedAt: now},
			},
		},
	}

	_, th := newParityHarness(t, fp, 118, 32)
	th.Draw()
	view := th.ViewText()

	// 1. Alert-by-exception header: idle group must NOT display Stop, Wake, +Member, Groups ▾, or redundant Switch.
	row0 := th.RowText(0)
	if !strings.Contains(row0, "#arch") || !strings.Contains(row0, "⋯") {
		t.Fatalf("expected calm 1-row header with #arch switcher and ⋯ menu, got %q", row0)
	}
	for _, banned := range []string{"Stop", "Wake", "+Member", "Groups ▾"} {
		if strings.Contains(row0, banned) {
			t.Fatalf("idle header must not clutter row 0 with %q: %q", banned, row0)
		}
	}

	// 2. Unified rail: single "bg" tag (fixes ready·bg · bg duplication) and NO permanently exposed × delete button.
	if strings.Contains(view, "ready·bg") || strings.Contains(view, "bg · bg") {
		t.Fatalf("expected duplicate bg tag bug to be fixed:\n%s", view)
	}
	if strings.Contains(view, "[×]") {
		t.Fatalf("unified rail must not expose permanent destructive [×] buttons:\n%s", view)
	}

	// 3. Bottom footer control bar: quick mode switcher "parallel ▾" updates DispatchMode via 1 click.
	if x, y, ok := findTextCoords(th, "parallel ▾"); ok {
		clickHit(th, x+2, y)
		th.Draw()
		if !strings.Contains(th.ViewText(), "Dispatch Mode") || !strings.Contains(th.ViewText(), "independent") {
			t.Fatalf("expected clicking parallel ▾ to open quick Dispatch Mode menu:\n%s", th.ViewText())
		}
		// Move down twice (parallel -> sequential -> independent) and press Enter.
		th.SendKey(tcell.KeyDown, 0, tcell.ModNone)
		th.SendKey(tcell.KeyDown, 0, tcell.ModNone)
		th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
		th.DrainCmds(ctx)
		fp.mu.Lock()
		gotPatches := len(fp.policyPatches)
		var gotMode string
		if gotPatches > 0 && fp.policyPatches[0].DispatchMode != nil {
			gotMode = *fp.policyPatches[0].DispatchMode
		}
		fp.mu.Unlock()
		if gotPatches != 1 || gotMode != "independent" {
			t.Fatalf("expected quick mode switch to independent, patches=%d mode=%q", gotPatches, gotMode)
		}
	} else {
		t.Fatalf("expected parallel ▾ in bottom control bar:\n%s", view)
	}

	// 4. Unified ⋯ Group Actions menu exposes Search, Policy, Topic, Export, Clear, Archive.
	if x, y, ok := findTextCoords(th, "⋯"); ok {
		clickHit(th, x, y)
		th.Draw()
		menuView := th.ViewText()
		for _, want := range []string{"Add member…", "Search history…", "Group policy…", "Export Markdown", "Clear chat history…"} {
			if !strings.Contains(menuView, want) {
				t.Fatalf("expected ⋯ Group Actions menu to include %q:\n%s", want, menuView)
			}
		}
		th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	} else {
		t.Fatalf("expected ⋯ button in header:\n%s", view)
	}

	// 5. Medium width (92 cols < 104 threshold) keeps Members rail auto-collapsed so timeline gets full width.
	_, thMed := newParityHarness(t, fp, 92, 28)
	thMed.Draw()
	vMed := thMed.ViewText()
	if strings.Contains(vMed, "Members 2") {
		t.Fatalf("expected rail to auto-collapse below 104 cols:\n%s", vMed)
	}
	if !strings.Contains(thMed.RowText(0), "◨ 2") {
		t.Fatalf("expected collapsed header rail toggle to show count '◨ 2', got %q", thMed.RowText(0))
	}
}

func TestUXRedesignFocusFlowTimelineEnterReplyAutoMentionFilterAndPolicyOrder(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{
				ID: "g1", Name: "arch", Topic: "API", MemberCount: 2,
				Policy: appport.GroupPolicy{DispatchMode: "parallel"},
			}},
			members: []appport.GroupMemberSummary{
				{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", PaneUID: "pn_c", Status: "online", Role: "architect"},
				{ID: "m2", GroupID: "g1", Alias: "codex", AgentID: "codex", PaneUID: "pn_x", Status: "online", Role: "reviewer"},
			},
			messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", GroupID: "g1", SenderType: "human", SenderAlias: "you", Body: "Initial ask", CreatedAt: now},
				{Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", GroupID: "g1", SenderType: "agent", SenderAlias: "claude", Body: "Agent findings", CreatedAt: now},
			},
		},
	}

	_, th := newParityHarness(t, fp, 118, 32)
	th.Draw()

	// 1. Shift+Tab from Composer cycles backward straight to Members rail (header shows Members badge).
	th.SendKey(tcell.KeyBacktab, 0, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.RowText(0), "Members") {
		t.Fatalf("expected Shift+Tab from composer to focus Members rail:\n%s", th.RowText(0))
	}

	// 2. Pressing '/' in unified Members rail opens inline filter and filters live; Esc clears & closes.
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "codex" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.Draw()
	vFilt := th.ViewText()
	if !strings.Contains(vFilt, "⌕ codex") {
		t.Fatalf("expected inline rail filter to show '⌕ codex':\n%s", vFilt)
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone) // clears query
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone) // closes filter bar
	th.Draw()
	if strings.Contains(th.ViewText(), "Filter members…") {
		t.Fatalf("expected second Esc to close inline filter bar:\n%s", th.ViewText())
	}

	// 3. Shift+Tab from Members -> Timeline; Enter opens Message Action Menu (with Reply & Jump to @claude).
	th.SendKey(tcell.KeyBacktab, 0, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.RowText(0), "Timeline") {
		t.Fatalf("expected Shift+Tab from Members to focus Timeline:\n%s", th.RowText(0))
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.Draw()
	vMenu := th.ViewText()
	if !strings.Contains(vMenu, "Focus round #1") || !strings.Contains(vMenu, "Reply to #2") || !strings.Contains(vMenu, "Jump to @claude") {
		t.Fatalf("expected Timeline Enter to open Message Action Menu:\n%s", vMenu)
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 4. Pressing 'r' on agent message #2 sets reply banner AND auto-inserts "@claude " into empty composer!
	th.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	th.Draw()
	vRep := th.ViewText()
	if !strings.Contains(vRep, "Replying to #2 (@claude)") || !strings.Contains(vRep, "@claude ") {
		t.Fatalf("expected 'r' on agent message to show reply banner and auto-prefill @claude:\n%s", vRep)
	}
	// Clicking [×] on reply banner cancels reply cleanly.
	_, ry, ok := findTextCoords(th, "Replying to #2")
	if !ok {
		t.Fatalf("expected to locate 'Replying to #2' banner:\n%s", vRep)
	}
	cx := -1
	for x := 0; x < 120; x++ {
		if cell, ok := th.Surface().CellAt(x, ry); ok && cell.Main == '×' {
			cx = x
			break
		}
	}
	if cx < 0 {
		t.Fatalf("expected clickable '×' button on reply banner row %d:\n%s", ry, vRep)
	}
	clickHit(th, cx, ry)
	th.Draw()
	if strings.Contains(th.ViewText(), "Replying to #2") {
		t.Fatalf("expected clicking reply [×] to dismiss reply banner:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)

	// 5. Policy modal has 3 section headers and puts Dispatch Mode FIRST (Right arrow toggles parallel -> sequential).
	typeAndEnter(th, "/policy")
	th.DrainCmds(ctx)
	th.Draw()
	vPol := th.ViewText()
	for _, sec := range []string{"Routing & Dispatch", "Handoffs & Report-Back"} {
		if !strings.Contains(vPol, sec) {
			t.Fatalf("expected Policy modal section header %q:\n%s", sec, vPol)
		}
	}
	th.SendKey(tcell.KeyRight, 0, tcell.ModNone)
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if len(fp.policyPatches) != 1 || fp.policyPatches[0].DispatchMode == nil || *fp.policyPatches[0].DispatchMode != "sequential" {
		fp.mu.Unlock()
		t.Fatalf("expected first Policy field to be Dispatch Mode (Right -> sequential), got %+v", fp.policyPatches)
	}
	fp.mu.Unlock()

	// 6. Transient notice auto-expires after 4s on FrameTickMsg.
	typeAndEnter(th, "/task @nobody nope")
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Unknown group member") {
		t.Fatalf("expected transient notice in footer:\n%s", th.ViewText())
	}
	th.Send(runtime.FrameTickMsg{Now: time.Now().Add(6 * time.Second)})
	th.Draw()
	if strings.Contains(th.ViewText(), "Unknown group member") {
		t.Fatalf("expected transient notice to auto-expire after TTL:\n%s", th.ViewText())
	}
}

func TestUXRedesignASCIIModeRendering(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{
				ID: "g1", Name: "ops", Topic: "Deploy", MemberCount: 1,
				Policy: appport.GroupPolicy{DispatchMode: "parallel"},
			}},
			members: []appport.GroupMemberSummary{
				{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", PaneUID: "pn_c", Status: "online", Admin: true},
			},
			messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", GroupID: "g1", SenderType: "human", SenderAlias: "you", Intent: "decision", Body: "Ship ASCII safe UI", CreatedAt: now},
			},
		},
	}

	m := group.New("pn-ascii", 1, fp, fp, fp)
	ad := &grpAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-ascii", WorkspaceID: 1, Focused: true, Width: 112, Height: 26,
			Theme: theme.DarkTheme(), ASCII: true,
		},
	}
	th := runtime.NewTestHarness(ad, 112, 26)
	th.DrainCmds(ctx)
	th.Draw()
	view := th.ViewText()

	for _, want := range []string{"#ops v", "...", "* decision", "parallel v", "> "} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected ASCII render to contain %q:\n%s", want, view)
		}
	}
	for _, banned := range []string{"◨", "⋯", "╭", "╰", "┃", "▎", "★", "▾", "•", "→", "≥"} {
		if strings.Contains(view, banned) {
			t.Fatalf("ASCII render must not leak Unicode glyph %q:\n%s", banned, view)
		}
	}
}

func TestUXRedesignReviewFixes(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	var members []appport.GroupMemberSummary
	for i := 0; i < 10; i++ {
		members = append(members, appport.GroupMemberSummary{
			ID:      fmt.Sprintf("m%d", i),
			GroupID: "g1",
			Alias:   fmt.Sprintf("agent%02d", i),
			AgentID: "claude",
			PaneUID: fmt.Sprintf("pn_%d", i),
			Status:  "online",
		})
	}
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{
				ID: "g1", Name: "ops", Topic: "Review fixes", MemberCount: len(members),
				Policy: appport.GroupPolicy{DispatchMode: "parallel"},
			}},
			members: members,
			messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", GroupID: "g1", SenderType: "human", SenderAlias: "you", Intent: "decision", Body: "Decision body with **markdown** text", CreatedAt: now},
				{Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", GroupID: "g1", SenderType: "agent", SenderAlias: "agent00", Body: "Second message body line", CreatedAt: now},
			},
		},
	}

	// 1. Transparent theme keeps cardTintBG behind Markdown runs on Decision cards.
	trans := theme.DarkTheme()
	trans.Surface0 = tcell.ColorDefault
	trans.Surface1 = tcell.ColorDefault
	gm := group.New("pn-fix", 1, fp, fp, fp)
	ad := &grpAdapter{
		m: gm,
		ctx: pane.Context{
			PaneUID: "pn-fix", WorkspaceID: 1, Focused: true, Width: 120, Height: 22,
			Theme: trans,
		},
	}
	th := runtime.NewTestHarness(ad, 120, 22)
	th.DrainCmds(ctx)
	th.Draw()
	bx, by, ok := findTextCoords(th, "Decision body")
	if !ok {
		t.Fatalf("expected decision body in view:\n%s", th.ViewText())
	}
	if cell, cok := th.Surface().CellAt(bx, by); !cok || cell.Style.GetBackground() != trans.Surface2 {
		t.Fatalf("expected transparent Decision markdown line to keep Surface2 cardTintBG, got %v (want %v)", cell.Style.GetBackground(), trans.Surface2)
	}

	// 2. Right-clicking message body opens message context menu.
	sx, sy, ok := findTextCoords(th, "Second message body")
	if !ok {
		t.Fatalf("expected second message body:\n%s", th.ViewText())
	}
	th.SendMouse(sx+2, sy, tcell.ButtonSecondary, tcell.ModNone)
	th.SendMouse(sx+2, sy, tcell.ButtonNone, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Reply to #2") {
		t.Fatalf("expected right-click on message body to open message context menu:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEscape, 0, tcell.ModNone)
	th.Draw()

	// 3. Shift+Tab dismisses open '/' autocomplete popup instead of leaving it stuck.
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Complete (/)") {
		t.Fatalf("expected '/' popup open:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyBacktab, 0, tcell.ModNone)
	th.Draw()
	if strings.Contains(th.ViewText(), "Complete (/)") {
		t.Fatalf("expected Shift+Tab to dismiss autocomplete popup:\n%s", th.ViewText())
	}

	// 4. Members rail wheel scroll does NOT snap back when focus == focusMembers.
	mx, my, ok := findTextCoords(th, "@agent00")
	if !ok {
		t.Fatalf("expected @agent00 in members rail:\n%s", th.ViewText())
	}
	th.SendMouse(mx, my, tcell.WheelDown, tcell.ModNone)
	th.SendMouse(mx, my, tcell.WheelDown, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "@agent06") {
		t.Fatalf("expected wheel scroll in focused Members rail to reveal later members (@agent06):\n%s", th.ViewText())
	}

	// 5. Tiny 40x1 viewport renders safely without overwriting header with composer.
	ad.ctx.Width = 40
	ad.ctx.Height = 1
	thTiny := runtime.NewTestHarness(ad, 40, 1)
	thTiny.Draw()
	if !strings.Contains(thTiny.ViewText(), "#ops") {
		t.Fatalf("expected 40x1 viewport to preserve row 0 header (#ops), got %q", thTiny.ViewText())
	}
}
