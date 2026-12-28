package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/term/tty"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/terminal"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

func TestKeybindingsLegacyAliasesLeafOverridesCanonicalizationAndWarnings(t *testing.T) {
	// 1. Legacy snake_case & camelCase action IDs map to canonical v2 actions.
	cases := map[string]string{
		"workbench.quit":            "quit_modal",
		"workbench.command_palette": "open_palette",
		"app.commands":              "open_palette",
		"app.quickOpen":             "quick_open",
		"view.toggleSidebar":        "toggle_sidebar",
		"view.toggleZoom":           "toggle_zoom",
		"pane.focusLeft":            "focus_left",
		"pane.nav_right":            "focus_right",
		"pane.resizeUp":             "resize_up",
		"pane.splitRight":           "split_right_terminal",
		"pane.splitDown":            "split_down_terminal",
		"pane.break":                "break_pane",
		"pane.join":                 "join_pane",
		"pane.toggle_sync_input":    "toggle_sync_input",
		"pane.balance_layout":       "balance_layout",
		"workbench.toggle_lock":     "toggle_term_lock",
		"workbench.send_prefix":     "literal_prefix",
		"terminal.copy_search":      "pane_search",
		"app.reload_config":         "reload_config",
		"app.hooks":                 "open_hooks",
		"project.prev":              "project_prev",
		"project.next":              "project_next",
		"app.bot":                   "open_bot",
		"pane.agent":                "unbind",
		"agent.toggle_thinking":     "unbind",
		"agent.jumpPermission":      "jump_permission",
		"workspace.3":               "switch_workspace_3",
		"tab.5":                     "switch_tab_5",
	}
	for raw, want := range cases {
		if got := canonicalKeyAction(raw); got != want {
			t.Errorf("canonicalKeyAction(%q) = %q, want %q", raw, got, want)
		}
	}

	// 2. Multi-modifier & token canonicalization (opt/control/meta/pgup/del/trailing ++).
	tokCases := map[string]string{
		"opt+shift+g":   "alt+shift+g",
		"control+alt+x": "ctrl+alt+x",
		"meta+pgup":     "alt+pageup",
		"c-del":         "ctrl+delete",
		"ctrl++":        "ctrl++",
		"bs":            "backspace",
		"ins":           "insert",
		"plus":          "+",
		"minus":         "-",
		"backtab":       "shift+tab",
	}
	for raw, want := range tokCases {
		if got := normalizeKeyToken(raw); got != want {
			t.Errorf("normalizeKeyToken(%q) = %q, want %q", raw, got, want)
		}
	}

	// 3. Binding a 1-key leaf over a previous prefix ("ctrl+b") clears child nodes so it fires directly.
	km := newKeybindingMap(map[string]string{
		"ctrl+b":        "view.toggleSidebar",
		"opt+shift+r":   "app.reload_config",
		"ctrl+boguskey": "app.help",
		"alt+z":         "nonexistent.action",
	})
	match, act, _ := km.step(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModCtrl))
	if match != chordMatched || act != "toggle_sidebar" {
		t.Fatalf("expected single-key override on ctrl+b to match toggle_sidebar immediately, got (%v, %q)", match, act)
	}
	match, act, _ = km.step(tcell.NewEventKey(tcell.KeyRune, "R", tcell.ModAlt|tcell.ModShift))
	if match != chordMatched || act != "reload_config" {
		t.Fatalf("expected opt+shift+r -> reload_config, got (%v, %q)", match, act)
	}
	if len(km.warnings) != 2 {
		t.Fatalf("expected 2 invalid keybinding warnings, got %v", km.warnings)
	}
}

func TestThreeStatePaneToggleHidesOpenAndRestoresCollapsed(t *testing.T) {
	fb := newFakeBackend()
	// Make tab 10 have open pn_agent + pn_term, and mark pn_files as collapsed.
	fb.snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis: "horizontal", Ratio: 0.5,
		Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
		Right: &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn_term"},
	}
	for i := range fb.snap.Panes {
		if fb.snap.Panes[i].UID == "pn_files" {
			fb.snap.Panes[i].Collapsed = true
		}
	}
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()

	// Focused on pn_agent (a terminal pane in a 2-pane tab with pn_term): ^B t hides it instead of no-op!
	sendPrefix(h, tcell.KeyRune, 't', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.hides) != 1 || fb.hides[0] != "pn_agent" {
		t.Fatalf("expected ^B t on focused terminal pane to hide it, hides=%v", fb.hides)
	}

	// ^B f when a collapsed files pane exists restores it via ShowPaneCmd instead of splitting a duplicate!
	splitsBefore := len(fb.splits)
	sendPrefix(h, tcell.KeyRune, 'f', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.shows) != 1 || fb.shows[0] != "pn_files" {
		t.Fatalf("expected ^B f to restore collapsed files pane, shows=%v", fb.shows)
	}
	if len(fb.splits) != splitsBefore {
		t.Fatalf("expected ^B f not to split duplicate files pane, splits=%v", fb.splits)
	}

	// Main Menu shows "hidden" badge for collapsed pane and toggles open pane to hidden.
	m.openMainMenu(1, 20)
	var filesDetail string
	for _, it := range m.contextMenu.Items {
		if it.ID == "menu:toggle_pane:files" {
			filesDetail = it.Detail
		}
	}
	if filesDetail != "hidden" {
		t.Fatalf("expected Main Menu Files entry detail 'hidden', got %q", filesDetail)
	}
}

func TestShellSelectionDeferredClickViewportClippingAndExemptHits(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Panes[0].Kind = "group"
	m, h, recs := newTestWorkbench(t, fb, nil)
	h.Draw()

	agentRect := m.paneRects["pn_agent"]
	// Inject a CodeView :line button and an agent:toggle: header plus a composer area inside pn_agent (group pane).
	m.hits.Add(render.HitTarget{
		Rect:   layout.Rect{X: agentRect.X, Y: agentRect.Y + 1, W: agentRect.W, H: 1},
		Kind:   render.HitButton,
		ID:     "files:code:line",
		ZIndex: 5,
	})
	m.hits.Add(render.HitTarget{
		Rect:   layout.Rect{X: agentRect.X, Y: agentRect.Y + 2, W: agentRect.W, H: 1},
		Kind:   render.HitButton,
		ID:     "agent:toggle:tool-1",
		ZIndex: 5,
	})
	m.hits.Add(render.HitTarget{
		Rect:   layout.Rect{X: agentRect.X, Y: agentRect.Y + agentRect.H - 2, W: agentRect.W, H: 2},
		Kind:   render.HitPane,
		ID:     "group-composer:pn_agent",
		ZIndex: 6,
	})

	if m.isInteractiveInnerHit(agentRect.X+2, agentRect.Y+1) {
		t.Fatal(":line hit target must be exempt from blocking shell drag-selection")
	}
	if m.isInteractiveInnerHit(agentRect.X+2, agentRect.Y+2) {
		t.Fatal("agent:toggle: hit target must be exempt from blocking shell drag-selection")
	}

	// Viewport clipping excludes composer rows at bottom of group pane.
	vp := m.selectionViewportRect("pn_agent", agentRect.Y+1)
	if vp.Y+vp.H > agentRect.Y+agentRect.H-2 {
		t.Fatalf("expected viewport clipped above composer, got vp=%+v agentRect=%+v", vp, agentRect)
	}

	// Deferred click-on-release: press without drag does NOT forward until release; release replays click.
	rec := recs["pn_agent"]
	beforeMice := rec.mice
	h.SendMouse(agentRect.X+2, agentRect.Y+1, tcell.ButtonPrimary, tcell.ModNone)
	if rec.mice != beforeMice {
		t.Fatalf("press inside selection viewport must be deferred until release, got mice=%d", rec.mice)
	}
	h.SendMouse(agentRect.X+2, agentRect.Y+1, tcell.ButtonNone, tcell.ModNone)
	if rec.mice != beforeMice+2 {
		t.Fatalf("expected deferred press+release replayed on simple click, got delta=%d", rec.mice-beforeMice)
	}
}

func TestTerminalLockGatingLiteralPrefixAndSyntheticKey(t *testing.T) {
	fb := newFakeBackend()
	m, h, recs := newTestWorkbench(t, fb, nil)

	// Focused on pn_files (non-terminal): ^B G refuses to lock.
	m.store.FocusPane("pn_files")
	sendPrefix(h, tcell.KeyRune, 'G', tcell.ModShift)
	if m.termLocked {
		t.Fatal("Terminal Lock must not engage when focused pane is not a terminal")
	}

	// Focus terminal pane -> ^B G locks; ^B ^B forwards ONE literal ^B (not double).
	m.store.FocusPane("pn_term")
	sendPrefix(h, tcell.KeyRune, 'G', tcell.ModShift)
	if !m.termLocked {
		t.Fatal("expected Terminal Lock to engage on non-floating terminal pane")
	}
	termRec := recs["pn_term"]
	beforeKeys := len(termRec.keys)
	sendPrefix(h, tcell.KeyCtrlB, 0, tcell.ModCtrl)
	if len(termRec.keys) != beforeKeys+1 {
		t.Fatalf("expected literal prefix inside Terminal Lock to forward exactly 1 key, got %d", len(termRec.keys)-beforeKeys)
	}

	// Generalized syntheticPrefixKeyEvent supports ctrl+space, ctrl+_, alt+k, f5, escape.
	for _, tok := range []string{"ctrl+space", "ctrl+_", "alt+k", "f5", "escape", "shift+a"} {
		if ev := syntheticPrefixKeyEvent(tok); ev == nil {
			t.Errorf("syntheticPrefixKeyEvent(%q) returned nil", tok)
		}
	}
}

func TestPopupBackdropHidesAndCtrlDClosesExitedPopup(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Workspaces[0].Floating = &appport.FloatingPaneInfo{
		PaneID: 99, PaneUID: "pn_popup", Kind: "terminal", Title: "Popup", Visible: true, Width: 40, Height: 10,
	}
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	// Footer hint says hide (not close) while popup is running.
	if !strings.Contains(h.ViewText(), "Alt+Space hide") {
		t.Fatalf("expected running popup footer hint to mention hide:\n%s", h.ViewText())
	}

	// Clicking popup:backdrop hides via TogglePopup (does NOT call ClosePopup!).
	h.SendMouse(0, 2, tcell.ButtonPrimary, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.popupCloses) != 0 {
		t.Fatalf("clicking popup backdrop on running popup must hide, not kill: popupCloses=%v", fb.popupCloses)
	}
	if len(fb.popupToggles) == 0 {
		t.Fatalf("expected backdrop click to invoke TogglePopup to hide")
	}

	// Exited floating popup closes on Ctrl+D.
	m.store.FocusedPaneUID = "pn_popup"
	m.panes["pn_popup"] = &exitedBadgePane{uid: "pn_popup"}
	h.SendKey(tcell.KeyCtrlD, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	if len(fb.popupCloses) != 1 {
		t.Fatalf("expected Ctrl+D on exited floating popup to close it, popupCloses=%v", fb.popupCloses)
	}
}

type exitedBadgePane struct{ uid string }

func (p *exitedBadgePane) Kind() string                                      { return "terminal" }
func (p *exitedBadgePane) PaneUID() string                                   { return p.uid }
func (p *exitedBadgePane) Title() string                                     { return "Popup" }
func (p *exitedBadgePane) Badge() string                                     { return "[EXITED 0]" }
func (p *exitedBadgePane) AcceptsRawKeys() bool                              { return false }
func (p *exitedBadgePane) FooterHints() []pane.Hint                          { return nil }
func (p *exitedBadgePane) Update(runtime.Msg, pane.Context) runtime.Cmd      { return nil }
func (p *exitedBadgePane) View(*render.Canvas, *render.HitMap, pane.Context) {}

func TestOpsModalsMouseClickWheelPgUpPgDnAndPaste(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	m.ops.toastLog = []toastRecord{
		{At: m.now(), Level: kit.ToastInfo, Title: "T1", Message: "first"},
		{At: m.now(), Level: kit.ToastInfo, Title: "T2", Message: "second"},
		{At: m.now(), Level: kit.ToastInfo, Title: "T3", Message: "third"},
		{At: m.now(), Level: kit.ToastInfo, Title: "T4", Message: "fourth"},
	}
	m.openToastsModal()
	h.Draw()

	// Wheel down in list ops modal advances m.ops.sel (not dead m.ops.scroll).
	h.SendMouse(40, 10, tcell.WheelDown, tcell.ModNone)
	if m.ops.sel != 3 {
		t.Fatalf("expected WheelDown in ops list modal to advance sel to 3, got %d", m.ops.sel)
	}
	h.SendKey(tcell.KeyPgUp, 0, tcell.ModNone)
	if m.ops.sel != 0 {
		t.Fatalf("expected PgUp in ops list modal to jump sel to 0, got %d", m.ops.sel)
	}

	// Clickable ops:row:1 hit target selects row 1.
	var row1 render.HitTarget
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "ops:row:1" {
			row1 = tgt
			break
		}
	}
	if row1.Rect.W == 0 {
		t.Fatal("expected ops:row:1 hit target in toasts modal")
	}
	h.SendMouse(row1.Rect.X+2, row1.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	if m.ops.sel != 1 {
		t.Fatalf("expected clicking ops:row:1 to select row 1, got %d", m.ops.sel)
	}

	// Paste routes into active ops filter input.
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	h.Send(runtime.PasteMsg{Text: "third"})
	if m.ops.toastFilter != "third" {
		t.Fatalf("expected PasteMsg routed into ops toast filter, got %q", m.ops.toastFilter)
	}
}

func TestSidebarEnhancementsAndGroupsSidebarShortcuts(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	// 1. Expandable guard: with sidebarShowPanes=false and 1 tab, workspace is NOT expandable.
	fb.snap.Workspaces[0].Tabs = fb.snap.Workspaces[0].Tabs[:1]
	m.store.ApplyWorkspaceSnapshot(fb.snap, 0)
	m.sidebarShowPanes = false
	rows := m.buildSidebarRows()
	if len(rows) == 0 || rows[0].Expandable {
		t.Fatalf("expected workspace with 1 tab & sidebarShowPanes=false not to be expandable: %+v", rows)
	}
	if rows[0].Slot != 1 {
		t.Fatalf("expected workspace row Slot=1, got %d", rows[0].Slot)
	}

	// 2. DirLeft at leftmost pane focuses sidebar.
	m.store.FocusPane("pn_agent")
	m.sidebarFocused = false
	sendPrefix(h, tcell.KeyRune, 'h', tcell.ModNone)
	if !m.sidebarFocused {
		t.Fatal("expected ^B h at leftmost pane to focus open sidebar")
	}

	// 3. '/' in Agents sidebar opens Agent Switcher; 'n' opens New Agent dropdown.
	m.sidebarMode = sidebarModeAgents
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	if m.ActiveOverlay() != "agent_switcher" {
		t.Fatalf("expected '/' in Agents sidebar to open agent_switcher, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	m.sidebarFocused = true
	h.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "New Agent" {
		t.Fatalf("expected 'n' in Agents sidebar to open New Agent dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 4. Groups sidebar: 't' suppressed, 'h'/'Left' switches to Agents tab, 'Space' opens members.
	m.sidebarFocused = true
	m.sidebarMode = sidebarModeGroups
	m.ops.sidebarGroups = []appport.GroupSummary{{ID: "grp-1", Name: "arch"}}
	m.sidebarIdx = 0
	h.SendKey(tcell.KeyRune, 't', tcell.ModNone)
	if m.ActiveOverlay() == "new_tab" {
		t.Fatal("'t' must be suppressed in Groups sidebar")
	}
	h.SendKey(tcell.KeyRune, ' ', tcell.ModNone)
	h.DrainCmds(ctx)
	if m.ops.pendingGroupAction != "members" {
		t.Fatalf("expected Space in Groups sidebar to target 'members' action, got %q", m.ops.pendingGroupAction)
	}
	m.sidebarFocused = true
	m.sidebarMode = sidebarModeGroups
	h.SendKey(tcell.KeyRune, 'h', tcell.ModNone)
	if m.sidebarMode != sidebarModeAgents {
		t.Fatalf("expected 'h' in Groups sidebar to switch to Agents tab, got %v", m.sidebarMode)
	}

	// 5. Sidebar edge drag left past threshold (x<=10) collapses sidebar.
	m.store.SidebarOpen = true
	m.draggingSidebar = true
	h.SendMouse(8, 5, tcell.ButtonPrimary, tcell.ModNone)
	if m.store.SidebarOpen {
		t.Fatal("expected dragging sidebar edge to x<=10 to collapse sidebar")
	}
	h.SendMouse(8, 5, tcell.ButtonNone, tcell.ModNone)
}

func TestTopBarProjectHeaderSinglePaneControlsAndTabRootSplit(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"}
	fb.snap.Workspaces[0].Tabs[0].PaneCount = 1
	fb.snap.Panes[0].OwnerGroupID = "grp-1"
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.ListProjects = func() []ProjectEntry {
			return []ProjectEntry{{Name: "dodo-core", Root: "/repo/dodo-core", Active: true, Running: true}}
		}
	})
	h.Draw()

	// Active project name + caret in TopBar, plus Group Hide pill and drag grip in single-pane mode.
	txt := h.ViewText()
	if !strings.Contains(txt, "dodo-core ▾") {
		t.Fatalf("expected TopBar to display active project name 'dodo-core ▾':\n%s", txt)
	}
	hasHide, hasGrip := false, false
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:hide_pane" {
			hasHide = true
		}
		if tgt.ID == "topbar:pane_drag" {
			hasGrip = true
		}
	}
	if !hasHide || !hasGrip {
		t.Fatalf("expected single-pane TopBar to expose topbar:hide_pane (%v) and topbar:pane_drag (%v)", hasHide, hasGrip)
	}

	// Tab-to-canvas outer-edge drop produces DstPaneID=0 root merge.
	m.dragTab = tabDragState{active: true, wsID: 1, tabID: 11}
	m.updateTabCanvasDrop(m.mainRect.X, m.mainRect.Y+4)
	if m.tabDrop.kind != dropMergeTab || m.tabDrop.targetUID != "" || m.tabDrop.axis != "horizontal" || !m.tabDrop.before {
		t.Fatalf("expected outer-left tab canvas drop to produce root split merge, got %+v", m.tabDrop)
	}
}

func TestCrossDomainFixesAgentConfigThemeDedupInboxGroupFormAndTerminalNotify(t *testing.T) {
	fb := newFakeBackend()
	cfgPort := &countingConfigPort{}
	m, h, recs := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Config = cfgPort
		o.ASCII = true
	})
	ctx := context.Background()

	// 1. Deferred pendingConfigSection delivered when Config pane arrives after open_settings.
	m.handlePaneHostAction(pane.HostAction{Kind: "open_settings", Target: "hooks"})
	if m.ops.pendingConfigSection != "section:hooks" {
		t.Fatalf("expected pendingConfigSection='section:hooks', got %q", m.ops.pendingConfigSection)
	}
	// Simulate newly split Config pane arriving in snapshot.
	fb.snap.Panes = append(fb.snap.Panes, appport.PaneInfo{
		WorkspaceID: 1, TabID: 10, PaneID: 55, UID: "pn_cfg", Kind: "config", Title: "Settings",
	})
	fb.snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis: "horizontal", Ratio: 0.5,
		Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
		Right: &appport.LayoutNodeSpec{PaneID: 55, PaneUID: "pn_cfg"},
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: fb.snap, Seq: 100})
	if m.ops.pendingConfigSection != "" {
		t.Fatalf("expected pendingConfigSection flushed on snapshot, still %q", m.ops.pendingConfigSection)
	}
	if cfgRec := recs["pn_cfg"]; cfgRec == nil || len(cfgRec.actions) == 0 || cfgRec.actions[0] != "section:hooks" {
		t.Fatalf("expected Config pane to receive section:hooks, got %+v", cfgRec)
	}

	// 2. HostAction open_bot launches or focuses a Bot pane tab rather than opening a modal overlay.
	if cmd := m.handlePaneHostAction(pane.HostAction{Kind: "open_bot"}); cmd == nil {
		t.Fatal("expected open_bot HostAction to return a pane-open command")
	}
	if m.ActiveOverlay() != "" {
		t.Fatalf("expected open_bot HostAction not to open a modal overlay, got %q", m.ActiveOverlay())
	}

	// 3. ctx.ApplyTheme from Config pane is the single themeName persistence path.
	var themeCmds []runtime.Cmd
	cfgCtx := m.paneContextFor(appport.PaneInfo{UID: "pn_cfg", Kind: "config"}, 80, 20, true, false, func(c runtime.Cmd) {
		themeCmds = append(themeCmds, c)
	})
	cfgCtx.ApplyTheme("nord")
	var execCmd func(runtime.Cmd)
	execCmd = func(c runtime.Cmd) {
		if c == nil {
			return
		}
		if bm, ok := c(ctx).(runtime.BatchMsg); ok {
			for _, sub := range bm {
				execCmd(sub)
			}
		}
	}
	for _, c := range themeCmds {
		execCmd(c)
	}
	if cfgPort.updates != 1 {
		t.Fatalf("expected Config pane ctx.ApplyTheme to persist themeName exactly once, got %d", cfgPort.updates)
	}

	// 4. Inbox @agent parsing in formInboxSend & ASCII+userName in handleInboxMessageEvent.
	m.ops.userName = "Alice"
	m.handleInboxMessageEvent(appport.EventEnvelope{
		Type: "inbox.message", InboxFrom: "codex", InboxTo: "human", Text: "Ready",
	})
	if len(m.ops.toastLog) == 0 || !strings.Contains(m.ops.toastLog[len(m.ops.toastLog)-1].Title, "codex -> Alice") {
		t.Fatalf("expected ASCII arrow and userName 'Alice' in inbox toast, got %+v", m.ops.toastLog)
	}

	// 5. 5-field preset-aware group creation form syncs Topic, Max Agent Hops, Dispatch Mode.
	m.ops.groupPresets = []appport.GroupPresetInfo{{
		ID:    "review-squad",
		Topic: "Code Review",
		Policy: &appport.GroupPolicyPatch{
			MaxAgentHops: ptrInt(5),
			DispatchMode: ptrStr("sequential"),
		},
	}}
	_ = m.openCreateGroupForm()
	if len(m.formModal.Fields) != 5 {
		t.Fatalf("expected 5 fields in Create Group form, got %d", len(m.formModal.Fields))
	}
	m.formModal.SetFieldValue("preset", "review-squad")
	if m.formModal.OnChange != nil {
		m.formModal.OnChange("preset", m.formModal)
	}
	if m.formModal.FieldValue("topic") != "Code Review" || m.formModal.FieldValue("max_hops") != "5" || m.formModal.FieldValue("dispatch_mode") != "sequential" {
		t.Fatalf("preset sync failed: topic=%q hops=%q mode=%q",
			m.formModal.FieldValue("topic"), m.formModal.FieldValue("max_hops"), m.formModal.FieldValue("dispatch_mode"))
	}
	m.closeOverlay()

	// 6. Unfocused real terminal pane receives NotifyTitle/NotifyBody -> sets notify badge without duplicate toast.
	realTerm := terminal.New("pn_term", 1, fb.client().Terminal, fb)
	m.panes["pn_term"] = realTerm
	m.store.FocusedPaneUID = "pn_agent"
	beforeToasts := len(m.ops.toastLog)
	h.Send(store.TerminalFrameMsg{
		PaneUID: "pn_term",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term", Full: true, Width: 60, Height: 20, FeedSeq: 1,
			NotifyTitle: "CI", NotifyBody: "Passed",
		},
	})
	if !strings.Contains(realTerm.Badge(), "notify") {
		t.Fatalf("expected unfocused terminal pane to set notify badge, got %q", realTerm.Badge())
	}
	if len(m.ops.toastLog) != beforeToasts+1 {
		t.Fatalf("expected exactly 1 toast from terminal notify, got %d", len(m.ops.toastLog)-beforeToasts)
	}

	// 7. Desktop notify cmux -> OSC 9, screen trailing ESC guard, and SSH openExternalURL fallback.
	t.Setenv("CMUX_SURFACE_ID", "surf-1")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")
	if seq := encodeDesktopNotification("Hi", "Body"); !strings.HasPrefix(seq, "\x1b]9;") {
		t.Fatalf("expected cmux to emit OSC 9, got %q", seq)
	}
	t.Setenv("STY", "1234.pts")
	payload := strings.Repeat("a", 251) + "\x1b]9;x\x07"
	wrapped := wrapMultiplexerPassthrough(payload)
	if strings.Contains(wrapped, "\x1b\x1b\\") {
		t.Fatalf("GNU screen DCS chunk must not end with trailing ESC before ST: %q", wrapped)
	}
	t.Setenv("SSH_TTY", "/dev/pts/0")
	var copiedURL string
	m.opts.ClipboardCopy = func(s string) error { copiedURL = s; return nil }
	_ = m.openExternalURL("https://example.com/pr/1")
	if copiedURL != "https://example.com/pr/1" {
		t.Fatalf("expected SSH openExternalURL to copy via clipboard, got %q", copiedURL)
	}
	_ = ctx
}

func TestWorktreeGuardsDiagnosticsColorSchemeAndSidebarPersistence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	fb := newFakeBackend()
	fb.snap.Workspaces = fb.snap.Workspaces[:1] // single workspace -> last-workspace close

	var savedOpen bool
	var savedWidth int
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.ConfigPath = cfgPath
		o.OnSaveSidebarState = func(open bool, width int) {
			savedOpen = open
			savedWidth = width
		}
	})

	// 1. Last-workspace close offers reset & quit options.
	m.requestCloseWorkspace(fb.snap.Workspaces[0])
	if len(m.confirmModal.Options) < 2 || m.confirmModal.Options[0].ID != "close_reset" || m.confirmModal.Options[1].ID != "close_quit" {
		t.Fatalf("expected last-workspace close options [close_reset, close_quit], got %+v", m.confirmModal.Options)
	}
	// Snapshot error surfaces warning in confirm modal instead of silent return.
	m.applyWorktreeSnapshotToConfirm(worktreeChangesSnapMsg{wsRef: "w1", err: errors.New("git status failed")})
	if len(m.confirmModal.Details) == 0 || !strings.Contains(strings.Join(m.confirmModal.Details, " "), "git status failed") {
		t.Fatalf("expected worktree snapshot error surfaced in confirm modal, got %v", m.confirmModal.Details)
	}
	m.closeOverlay()

	// 2. Worktrees dashboard blocks x/d on non-worktree main repo even when ID > 0.
	m.ops.kind = opsWorktrees
	m.overlay = overlayOps
	m.ops.psRows = []appport.WorkspacePSInfo{{ID: 1, Ref: "w1", Title: "main", Worktree: false, Root: "/repo"}}
	m.ops.sel = 0
	_ = m.handleOpsWorktreesKeyEvent(nil, "x")
	if m.overlay == overlayConfirm {
		t.Fatal("must block worktree removal on non-worktree main repo even with ID>0")
	}
	m.closeOverlay()

	// 3. Diagnostics includes all extended fields.
	m.ops.diag = appport.DiagnosticsSummary{
		Session: appport.SessionDiagnostics{
			LastSaveAt:           time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
			LastExitOperation:    "shutdown",
			DisposalOptionsCount: 2,
			NeedsVerifyWorkers:   1,
		},
		Orchestration: appport.OrchestrationDiagnostics{
			PausedIntegrations: []string{"run-9"},
			ReadError:          "db locked",
		},
	}
	diagText := strings.Join(m.formatDiagnosticsLines(), "\n")
	for _, want := range []string{"Last Save At:", "Last Exit Operation: shutdown", "Disposal Options: 2", "1 verify-workers", "Paused Integrations: run-9", "Read Error: db locked"} {
		if !strings.Contains(diagText, want) {
			t.Errorf("Diagnostics missing %q in:\n%s", want, diagText)
		}
	}

	// 4. ColorSchemeMsg propagates DefaultColors + Scheme.
	lightBg := tcell.GetColor("#fafafa")
	darkFg := tcell.GetColor("#141414")
	h.Send(runtime.ColorSchemeMsg{
		Dark:      false,
		HasColors: true,
		Scheme:    tty.ColorSchemeLight,
		Colors: tty.DefaultColors{
			Background: lightBg,
			Foreground: darkFg,
		},
	})
	if m.themeState.scheme != tty.ColorSchemeLight || m.themeState.termColors.Background != lightBg {
		t.Fatalf("expected ColorSchemeMsg colors & scheme propagated, got scheme=%v bg=%+v", m.themeState.scheme, m.themeState.termColors.Background)
	}

	// 5. Sidebar persistence callback & restore from Options.
	m.store.SetSidebarWidth(35)
	_ = m.executePaletteAction("toggle_sidebar")
	if savedOpen || savedWidth != 35 {
		t.Fatalf("expected OnSaveSidebarState(false, 35), got (%v, %d)", savedOpen, savedWidth)
	}
	// The last update must be durable immediately, including on exit.
	for width := 30; width <= 40; width++ {
		m.store.SetSidebarWidth(width)
		m.persistSidebarState()
	}
	reopened := New(Options{ConfigPath: cfgPath})
	if reopened.store.SidebarOpen || reopened.store.SidebarWidth != 40 {
		t.Fatalf("stale sidebar state: open=%v width=%d", reopened.store.SidebarOpen, reopened.store.SidebarWidth)
	}
	closed := false
	m2 := New(Options{SidebarOpen: &closed, SidebarWidth: 36})
	if m2.store.SidebarOpen || m2.store.SidebarWidth != 36 {
		t.Fatalf("expected restored sidebar state (false, 36), got (%v, %d)", m2.store.SidebarOpen, m2.store.SidebarWidth)
	}

	// 6. Branch picker includes Manage Branches & History… and openProjectDirForm Tab-completes.
	sub := filepath.Join(dir, "alpha-proj")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := completeProjectDirInput(filepath.Join(dir, "alp")); got != sub+string(filepath.Separator) {
		t.Fatalf("completeProjectDirInput = %q, want %q", got, sub+string(filepath.Separator))
	}
	_ = m.openBranchPicker(0, 0)
	foundHist := false
	for _, fm := range m.branchPicker.picker.Filtered() {
		if fm.Item.ID == "git:history" {
			foundHist = true
			break
		}
	}
	if !foundHist {
		t.Fatal("expected branch picker to include 'Manage Branches & History…' (git:history)")
	}
}

type countingConfigPort struct {
	fakeConfigPort
	updates int
}

func (c *countingConfigPort) UpdateConfig(_ context.Context, _ appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	c.updates++
	return appport.ConfigSnapshot{}, nil
}

func ptrInt(v int) *int       { return &v }
func ptrStr(v string) *string { return &v }

func TestKitNormalizeKeyCtrlUnderscoreAndControlChars(t *testing.T) {
	if got := kit.NormalizeKey(tcell.NewEventKey(tcell.KeyUS, "", tcell.ModNone)); got != "ctrl+_" {
		t.Fatalf("NormalizeKey(KeyUS) = %q, want ctrl+_", got)
	}
	if got := kit.NormalizeKey(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModNone)); got != "ctrl+space" {
		t.Fatalf("NormalizeKey(KeyNUL) = %q, want ctrl+space", got)
	}
}

func TestKitFuzzyPickerMRUBoostAndDisableLocalFilter(t *testing.T) {
	fp := kit.NewFuzzyPicker("test", "Test")
	fp.IsPath = true
	fp.SetItems([]kit.PickerItem{
		{ID: "a", Title: "pkg/foo/main.go", MRUBoost: 0},
		{ID: "b", Title: "pkg/bar/main.go", MRUBoost: 50},
	})
	if sel, ok := fp.Selected(); !ok || sel.ID != "b" {
		t.Fatalf("expected MRUBoost item 'b' first on empty query, got %+v", sel)
	}
	fp.SetQuery("main.go")
	if sel, ok := fp.Selected(); !ok || sel.ID != "b" {
		t.Fatalf("expected MRUBoost item 'b' first on matching query, got %+v", sel)
	}
	fp.DisableLocalFilter = true
	fp.SetQuery("line2-secret-token")
	fp.SetItems([]kit.PickerItem{
		{ID: "msg-1", Title: "first line summary"},
	})
	if len(fp.Filtered()) != 1 || fp.Filtered()[0].Item.ID != "msg-1" {
		t.Fatalf("expected DisableLocalFilter to keep server matches intact, got %+v", fp.Filtered())
	}
}

func TestKitTabBarASCIIGlyphs(t *testing.T) {
	tb := kit.NewTabBar("tabs")
	tb.ASCII = true
	tb.Items = []kit.TabItem{
		{ID: "t1", Title: "One", Dirty: true, Closable: true},
		{ID: "t2", Title: "Two", Closable: true},
	}
	tb.ActiveIndex = 0

	surf := render.NewBufferSurface(40, 1)
	c := render.NewCanvas(surf)
	tb.Render(c, render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 40, H: 1}, theme.DarkTheme())
	row := surf.RowText(0)
	if strings.ContainsAny(row, "●×│▾") {
		t.Fatalf("expected ASCII TabBar without Unicode glyphs, got %q", row)
	}
	if !strings.Contains(row, "* One") || !strings.Contains(row, "x") {
		t.Fatalf("expected ASCII dirty '*' and close 'x' in TabBar, got %q", row)
	}
}
