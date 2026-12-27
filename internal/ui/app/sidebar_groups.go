package app

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type opsGroupActionDoneMsg struct {
	op      string
	detail  string
	groupID string
	err     error
}

type groupMenuData struct {
	groupID string
	name    string
}

func bindGroupPaneInitial(pm pane.Model, groupID string) {
	if groupID == "" {
		return
	}
	if gm, ok := pm.(*group.Model); ok {
		gm.SetBoundGroupID(groupID)
	}
}

func (m *WorkbenchModel) sidebarGroupsPausedCount() int {
	n := 0
	for _, g := range m.ops.sidebarGroups {
		if !g.Archived && g.LoopGuard.Paused {
			n++
		}
	}
	return n
}

func (m *WorkbenchModel) sidebarGroupsTabLabel() string {
	if n := m.sidebarGroupsPausedCount(); n > 0 {
		return fmt.Sprintf("Groups·%s%d", m.asciiGlyph("⚠", "!"), n)
	}
	return "Groups"
}

func (m *WorkbenchModel) activeGroupIDForSidebar() string {
	if fp := m.store.FocusedPane(); fp != nil && canonicalKind(fp.Kind) == "group" {
		if gm, ok := m.panes[fp.UID].(*group.Model); ok && gm.ActiveGroupID() != "" {
			return gm.ActiveGroupID()
		}
		if fp.GroupID != "" {
			return fp.GroupID
		}
	}
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "group" {
			if gm, ok := m.panes[p.UID].(*group.Model); ok && gm.ActiveGroupID() != "" {
				return gm.ActiveGroupID()
			}
			if p.GroupID != "" {
				return p.GroupID
			}
		}
	}
	return ""
}

func (m *WorkbenchModel) findSidebarGroup(id string) *appport.GroupSummary {
	for i := range m.ops.sidebarGroups {
		if m.ops.sidebarGroups[i].ID == id {
			return &m.ops.sidebarGroups[i]
		}
	}
	return nil
}

func (m *WorkbenchModel) buildGroupSidebarRows(rows []sidebarRow) []sidebarRow {
	activeGID := m.activeGroupIDForSidebar()
	for _, g := range m.ops.sidebarGroups {
		memWord := "members"
		if g.MemberCount == 1 {
			memWord = "member"
		}
		var meta []string
		meta = append(meta, fmt.Sprintf("%d %s", g.MemberCount, memWord))
		if g.Archived {
			meta = append(meta, "archived")
		} else if g.LoopGuard.Paused {
			meta = append(meta, "paused")
		}
		if topic := strings.TrimSpace(g.Topic); topic != "" {
			meta = append(meta, topic)
		} else if g.MsgCount > 0 {
			meta = append(meta, fmt.Sprintf("%d msgs", g.MsgCount))
		}
		perms := 0
		if !g.Archived && g.LoopGuard.Paused {
			perms = 1
		}
		rows = append(rows, sidebarRow{
			Kind:        sidebarRowGroup,
			ID:          "sidebar:group:" + g.ID,
			Label:       "#" + g.Name,
			Sublabel:    strings.Join(meta, " · "),
			Active:      activeGID != "" && g.ID == activeGID,
			Permissions: perms,
			Hidden:      g.Archived,
			Running:     g.MemberCount,
			GroupID:     g.ID,
		})
	}
	m.sidebarRows = rows
	return rows
}

func (m *WorkbenchModel) renderGroupSidebarList(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	rows []sidebarRow,
	curY, listH, contentW int,
) (visibleRows int, hasSB bool) {
	rowH := 2
	if listH < 2 {
		rowH = 1
	}
	visibleRows = max(1, listH/rowH)
	hasSB = len(rows) > visibleRows && rect.W >= 12
	if hasSB {
		contentW = max(1, rect.W-1)
	}
	m.sidebarListRect = layout.Rect{X: rect.X, Y: curY, W: contentW, H: listH}

	maxScroll := max(0, len(rows)-visibleRows)
	if m.sidebarScroll > maxScroll {
		m.sidebarScroll = maxScroll
	}
	if m.sidebarScroll < 0 {
		m.sidebarScroll = 0
	}

	for vi := 0; vi < visibleRows && m.sidebarScroll+vi < len(rows); vi++ {
		idx := m.sidebarScroll + vi
		row := rows[idx]
		y := curY + vi*rowH
		if y >= curY+listH {
			break
		}
		h := min(rowH, curY+listH-y)
		rowRect := layout.Rect{X: rect.X, Y: y, W: contentW, H: h}
		kbdSelected := m.sidebarFocused && idx == m.sidebarIdx
		hovered := m.isSidebarRowHovered(row)
		m.renderGroupSidebarRow(c, hm, rowRect, row, idx, kbdSelected, hovered)
	}
	return visibleRows, hasSB
}

func (m *WorkbenchModel) renderGroupSidebarRow(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	row sidebarRow,
	idx int,
	kbdSelected, hovered bool,
) {
	th := m.theme
	bg := th.Surface0
	rowSt := th.BaseStyle().Foreground(th.TextPrimary)
	if row.Hidden {
		rowSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
	}
	switch {
	case kbdSelected || row.Active:
		bg = th.SurfaceAccent
		rowSt = th.SelectionStyle()
	case hovered:
		bg = th.Surface2
		rowSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', rowSt)

	// Left selection bar across both lines.
	for y := rect.Y; y < rect.Y+rect.H; y++ {
		if kbdSelected || row.Active {
			c.SetCell(rect.X, y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		} else {
			c.SetCell(rect.X, y, ' ', rowSt)
		}
	}

	x := rect.X + 2
	rightX := rect.X + rect.W - 1
	drawChip := func(text string, tone kit.BadgeTone) {
		if text == "" || rightX <= x+4 {
			return
		}
		w := render.MeasureWidth(text)
		if rightX-w <= x+2 {
			return
		}
		st := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(bg).Bold(true)
		c.DrawText(rightX-w, rect.Y, w, text, st)
		rightX -= w + 1
	}

	if row.Permissions > 0 {
		drawChip(m.asciiGlyph("⚠", "!"), kit.ToneWarning)
	} else if row.Hidden {
		drawChip("arch", kit.ToneNeutral)
	}
	if x < rightX {
		c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt.Bold(!row.Hidden))
	}
	if rect.H >= 2 && row.Sublabel != "" && rect.W > 4 {
		subSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		if row.Permissions > 0 {
			subSt = tcell.StyleDefault.Foreground(th.Warning).Background(bg)
		}
		c.DrawTextEllipsis(rect.X+2, rect.Y+1, max(1, rect.W-3), row.Sublabel, subSt)
	}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitSidebarItem,
			ID:     row.ID,
			Index:  idx,
			Data:   row,
			ZIndex: 5,
		})
	}
}

func (m *WorkbenchModel) openGroupSidebarContextMenu(row sidebarRow, anchorX, anchorY int) {
	grp := m.findSidebarGroup(row.GroupID)
	name := strings.TrimPrefix(row.Label, "#")
	archived := row.Hidden
	if grp != nil {
		name = grp.Name
		archived = grp.Archived
	}
	data := groupMenuData{groupID: row.GroupID, name: name}
	items := []kit.MenuItem{
		{ID: "grp:open", Label: "Open group", Icon: "→", Data: data},
		{ID: "grp:members", Label: "Manage members…", Icon: "◎", Data: data},
		{ID: "grp:add_member", Label: "Add member…", Icon: "+", Data: data},
		{ID: "grp:topic", Label: "Edit topic…", Icon: "✎", Data: data},
		{ID: "grp:policy", Label: "Group policy…", Icon: "⚙", Data: data},
		{Divider: true},
	}
	if archived {
		items = append(items, kit.MenuItem{ID: "grp:unarchive", Label: "Unarchive group", Icon: "↺", Data: data})
	} else {
		items = append(items,
			kit.MenuItem{ID: "grp:wake", Label: "Wake offline members", Icon: "▶", Data: data},
			kit.MenuItem{ID: "grp:hide_all", Label: "Hide all member panes", Icon: "◌", Data: data},
			kit.MenuItem{ID: "grp:clear", Label: "Clear chat history…", Icon: "⌫", Tone: kit.ToneWarning, Data: data},
			kit.MenuItem{ID: "grp:archive", Label: "Archive group…", Icon: "▤", Tone: kit.ToneWarning, Data: data},
		)
	}
	archLabel := "Show archived groups"
	if m.ops.showArchivedGroups {
		archLabel = "Hide archived groups"
	}
	items = append(items,
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "grp:toggle_archived", Label: archLabel, Checked: m.ops.showArchivedGroups, Data: data},
		kit.MenuItem{ID: "grp:delete", Label: "Delete group…", Icon: "×", Tone: kit.ToneError, Data: data},
	)
	m.contextMenu.Open("#"+name, anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) executeGroupSidebarMenuAction(item kit.MenuItem) (runtime.Cmd, bool) {
	if !strings.HasPrefix(item.ID, "grp:") {
		return nil, false
	}
	data, _ := item.Data.(groupMenuData)
	gid := data.groupID
	switch item.ID {
	case "grp:open":
		return m.openGroupPaneWithID(gid), true
	case "grp:members":
		return m.openGroupPaneWithAction(gid, "members"), true
	case "grp:add_member":
		return m.openGroupPaneWithAction(gid, "add_member"), true
	case "grp:policy":
		return m.openGroupPaneWithAction(gid, "policy"), true
	case "grp:topic":
		m.openEditGroupTopicForm(gid)
		return nil, true
	case "grp:wake":
		return m.sidebarGroupWakeCmd(gid), true
	case "grp:hide_all":
		return m.sidebarGroupHideAllCmd(gid), true
	case "grp:unarchive":
		return m.sidebarGroupArchiveCmd(gid, false), true
	case "grp:clear":
		m.confirmGroupSidebarAction(confirmClearGroup, gid, data.name)
		return nil, true
	case "grp:archive":
		m.confirmGroupSidebarAction(confirmArchiveGroup, gid, data.name)
		return nil, true
	case "grp:delete":
		m.confirmGroupSidebarAction(confirmDeleteGroup, gid, data.name)
		return nil, true
	case "grp:toggle_archived":
		m.ops.showArchivedGroups = !m.ops.showArchivedGroups
		return m.loadSidebarGroupsCmd(), true
	}
	return nil, false
}

func (m *WorkbenchModel) handleGroupSidebarKey(name string, rows []sidebarRow) (runtime.Cmd, bool) {
	if m.sidebarMode != sidebarModeGroups {
		return nil, false
	}
	var sel *sidebarRow
	if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) && rows[m.sidebarIdx].Kind == sidebarRowGroup {
		sel = &rows[m.sidebarIdx]
	}
	switch name {
	case "space":
		if sel == nil {
			return nil, true
		}
		m.sidebarFocused = false
		return m.openGroupPaneWithAction(sel.GroupID, "members"), true
	case "left", "h":
		m.sidebarMode = sidebarModeAgents
		m.sidebarIdx = 0
		m.sidebarScroll = 0
		return nil, true
	case "t":
		return nil, true
	case "a":
		if sel == nil {
			return nil, true
		}
		m.sidebarFocused = false
		return m.openGroupPaneWithAction(sel.GroupID, "add_member"), true
	case "m":
		if sel == nil {
			return nil, true
		}
		m.sidebarFocused = false
		return m.openGroupPaneWithAction(sel.GroupID, "members"), true
	case "r":
		if sel == nil {
			return m.loadSidebarGroupsCmd(), true
		}
		m.sidebarFocused = false
		m.openEditGroupTopicForm(sel.GroupID)
		return nil, true
	case "x", "delete":
		if sel == nil {
			return nil, true
		}
		m.sidebarFocused = false
		gname := strings.TrimPrefix(sel.Label, "#")
		if sel.Hidden {
			m.confirmGroupSidebarAction(confirmDeleteGroup, sel.GroupID, gname)
		} else {
			m.confirmGroupSidebarAction(confirmArchiveOrDeleteGroup, sel.GroupID, gname)
		}
		return nil, true
	case "/":
		m.sidebarFocused = false
		return m.openGroupPaneWithAction("", "switch"), true
	case "shift+a":
		m.ops.showArchivedGroups = !m.ops.showArchivedGroups
		return m.loadSidebarGroupsCmd(), true
	}
	return nil, false
}

func (m *WorkbenchModel) openEditGroupTopicForm(groupID string) {
	if groupID == "" {
		return
	}
	title := "Edit Group Topic"
	curTopic := ""
	if grp := m.findSidebarGroup(groupID); grp != nil {
		title = "Edit Topic · #" + grp.Name
		curTopic = grp.Topic
	}
	m.ops.sidebarGroupTarget = groupID
	m.formModal.Open(title, "Save", []kit.FormField{
		{ID: "topic", Label: "Topic", Kind: kit.FieldText, Value: curTopic, Placeholder: "Goal or focus of this group"},
	}, formEditGroupTopic)
	m.overlay = overlayForm
}

func (m *WorkbenchModel) confirmGroupSidebarAction(kind confirmActionKind, groupID, name string) {
	if groupID == "" {
		return
	}
	label := "#" + strings.TrimSpace(name)
	if label == "#" {
		label = groupID
	}
	payload := confirmPayload{kind: kind, wsRef: groupID, tabRef: name}
	switch kind {
	case confirmClearGroup:
		m.confirmModal.Open("Clear Group History?", fmt.Sprintf("Clear all messages in %s?", label),
			[]string{"Members stay in the group."}, payload,
			kit.ConfirmOption{ID: "clear", Key: "y", Label: "Clear History", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
	case confirmArchiveGroup:
		m.confirmModal.Open("Archive Group?", fmt.Sprintf("Archive %s?", label),
			[]string{"Hidden from default list; restore anytime via Show Archived."}, payload,
			kit.ConfirmOption{ID: "archive", Key: "y", Label: "Archive", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
	case confirmDeleteGroup:
		m.confirmModal.Open("Delete Group?", fmt.Sprintf("Permanently delete %s?", label),
			[]string{"All messages and group membership metadata will be removed."}, payload,
			kit.ConfirmOption{ID: "delete", Key: "y", Label: "Delete", Tone: kit.ToneError, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
	case confirmArchiveOrDeleteGroup:
		m.confirmModal.Open("Archive or Delete Group?", fmt.Sprintf("Choose action for %s:", label),
			[]string{"Archive preserves history; Delete removes the group permanently."}, payload,
			kit.ConfirmOption{ID: "archive", Key: "a", Label: "Archive", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "delete", Key: "d", Label: "Delete", Tone: kit.ToneError},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
	default:
		return
	}
	m.overlay = overlayConfirm
}

func (m *WorkbenchModel) executeGroupConfirmResult(payload confirmPayload, res kit.ConfirmResult) (runtime.Cmd, bool) {
	gid := payload.wsRef
	switch payload.kind {
	case confirmClearGroup:
		if res.OptionID == "clear" {
			return m.sidebarGroupClearCmd(gid), true
		}
		return nil, true
	case confirmArchiveGroup:
		if res.OptionID == "archive" {
			return m.sidebarGroupArchiveCmd(gid, true), true
		}
		return nil, true
	case confirmDeleteGroup:
		if res.OptionID == "delete" {
			return m.sidebarGroupDeleteCmd(gid), true
		}
		return nil, true
	case confirmArchiveOrDeleteGroup:
		if res.OptionID == "archive" {
			return m.sidebarGroupArchiveCmd(gid, true), true
		}
		if res.OptionID == "delete" {
			return m.sidebarGroupDeleteCmd(gid), true
		}
		return nil, true
	}
	return nil, false
}

func (m *WorkbenchModel) executeGroupFormResult(kind formActionKind, res kit.FormResult) (runtime.Cmd, bool) {
	if kind != formEditGroupTopic {
		return nil, false
	}
	gid := m.ops.sidebarGroupTarget
	m.ops.sidebarGroupTarget = ""
	if gid == "" {
		return nil, true
	}
	return m.sidebarGroupTopicCmd(gid, strings.TrimSpace(res.Values["topic"])), true
}

func (m *WorkbenchModel) handleOpsGroupMsg(msg runtime.Msg) (runtime.Cmd, bool) {
	ev, ok := msg.(opsGroupActionDoneMsg)
	if !ok {
		return nil, false
	}
	if ev.err != nil {
		return m.pushToast(kit.ToastError, "Group", ev.err.Error()), true
	}
	detail := ev.detail
	if detail == "" {
		detail = ev.op
	}
	return runtime.Batch(
		m.pushToast(kit.ToastSuccess, "Group", detail),
		m.loadSidebarGroupsCmd(),
	), true
}

func (m *WorkbenchModel) openGroupPaneWithID(groupID string) runtime.Cmd {
	return m.openGroupPaneWithAction(groupID, "")
}

func (m *WorkbenchModel) openGroupPaneWithAction(groupID, action string) runtime.Cmd {
	// 1. Prefer an existing group pane already bound to this specific groupID across tabs/workspaces.
	if groupID != "" {
		for _, p := range m.store.Snapshot.Panes {
			if canonicalKind(p.Kind) != "group" || p.Collapsed {
				continue
			}
			bound := p.GroupID
			if bound == "" {
				if gm, ok := m.panes[p.UID].(*group.Model); ok {
					bound = gm.ActiveGroupID()
				}
			}
			if bound == groupID {
				return m.focusAndSelectGroupPane(p.UID, groupID, action)
			}
		}
	}
	// 2. Otherwise reuse any group pane in the active tab.
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "group" {
			return m.focusAndSelectGroupPane(p.UID, groupID, action)
		}
	}
	// 3. Split a new group pane and deliver selection + action once snapshot registers it.
	m.ops.pendingGroupID = groupID
	m.ops.pendingGroupAction = action
	return m.splitFocused("right", "group")
}

func (m *WorkbenchModel) focusAndSelectGroupPane(paneUID, groupID, action string) runtime.Cmd {
	var cmds []runtime.Cmd
	if cmd := m.focusPaneByUID(paneUID); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if groupID != "" {
		if cmd := m.forwardToPaneUID(paneUID, group.SelectGroupMsg{PaneUID: paneUID, GroupID: groupID}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if action != "" {
		if cmd := m.forwardToPaneUID(paneUID, pane.FocusActionMsg{PaneUID: paneUID, Action: action}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) flushPendingGroupSelect() runtime.Cmd {
	if m.ops.pendingGroupID == "" && m.ops.pendingGroupAction == "" {
		return nil
	}
	for _, p := range m.store.VisiblePanes() {
		if canonicalKind(p.Kind) == "group" {
			gid := m.ops.pendingGroupID
			act := m.ops.pendingGroupAction
			m.ops.pendingGroupID = ""
			m.ops.pendingGroupAction = ""
			var cmds []runtime.Cmd
			if gid != "" {
				if cmd := m.forwardToPaneUID(p.UID, group.SelectGroupMsg{PaneUID: p.UID, GroupID: gid}); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			if act != "" {
				if cmd := m.forwardToPaneUID(p.UID, pane.FocusActionMsg{PaneUID: p.UID, Action: act}); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			return runtime.Batch(cmds...)
		}
	}
	return nil
}

func (m *WorkbenchModel) handleGroupDomainEvent(msg store.EventEnvelopeMsg) runtime.Cmd {
	var cmds []runtime.Cmd
	cmds = append(cmds, m.loadSidebarGroupsCmd())

	// Broadcast to instantiated group panes that are NOT currently visible in the active tab
	// (visible panes receive the event via broadcastToVisiblePanes in handleGlobalDomainEvent).
	vis := make(map[string]struct{})
	for _, p := range m.store.VisiblePanes() {
		vis[p.UID] = struct{}{}
	}
	for uid, pm := range m.panes {
		if _, isVis := vis[uid]; isVis || pm == nil {
			continue
		}
		if canonicalKind(pm.Kind()) == "group" {
			if cmd := m.forwardToPaneUID(uid, msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	ev := msg.Event
	gName := strings.TrimSpace(ev.GroupAlias)
	if gName == "" && ev.GroupID != "" {
		if grp := m.findSidebarGroup(ev.GroupID); grp != nil {
			gName = "#" + grp.Name
		} else {
			gName = ev.GroupID
		}
	}
	if ev.Type == "group.loop_paused" {
		detail := strings.TrimSpace(ev.Detail)
		if detail == "" {
			detail = "Loop guard paused round"
		}
		if gName != "" {
			detail = gName + ": " + detail
		}
		cmds = append(cmds, m.pushToast(kit.ToastWarning, "Group Paused", detail))
	} else if ev.Type == "group.dispatch" {
		low := strings.ToLower(ev.Detail)
		if strings.Contains(low, "permission") {
			cmds = append(cmds, m.pushToast(kit.ToastWarning, "Group Approval", nonEmptyStr(ev.Detail, gName+" waiting for approval")))
		} else if strings.Contains(low, "failed") || strings.Contains(low, "timed_out") {
			cmds = append(cmds, m.pushToast(kit.ToastError, "Group Dispatch", nonEmptyStr(ev.Detail, gName+" dispatch failed")))
		}
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) hidePaneWithGroupSupport(uid string) runtime.Cmd {
	if uid == "" {
		return nil
	}
	if info := m.lookupPaneInfo(uid); info != nil && info.OwnerGroupID != "" {
		if collab, ok := m.opts.Client.Groups.(appport.GroupCollabPort); ok && collab != nil {
			ownerGID := info.OwnerGroupID
			return func(ctx context.Context) runtime.Msg {
				_, err := collab.HideGroupPane(ctx, ownerGID, uid)
				return opsGroupActionDoneMsg{op: "hide", detail: "Hid group member pane", groupID: ownerGID, err: err}
			}
		}
	}
	return store.HidePaneCmd(m.opts.Client, uid)
}

func (m *WorkbenchModel) sidebarGroupTopicCmd(groupID, topic string) runtime.Cmd {
	port := m.opts.Client.GroupMembers
	if port == nil || groupID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		g, err := port.UpdateGroupTopic(ctx, groupID, topic)
		return opsGroupActionDoneMsg{op: "topic", detail: "Updated topic for #" + g.Name, groupID: groupID, err: err}
	}
}

func (m *WorkbenchModel) sidebarGroupWakeCmd(groupID string) runtime.Cmd {
	port := m.opts.Client.GroupMembers
	if port == nil || groupID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.WakeGroupMembers(ctx, groupID, nil)
		det := fmt.Sprintf("Woke %d member(s)", len(res.Woken))
		if len(res.Woken) == 0 && res.AlreadyOnline > 0 {
			det = "All members already online"
		}
		return opsGroupActionDoneMsg{op: "wake", detail: det, groupID: groupID, err: err}
	}
}

func (m *WorkbenchModel) sidebarGroupHideAllCmd(groupID string) runtime.Cmd {
	port := m.opts.Client.GroupMembers
	if port == nil || groupID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.HideGroupMembers(ctx, groupID, nil)
		return opsGroupActionDoneMsg{op: "hide", detail: fmt.Sprintf("Hid %d member pane(s)", len(res.Hidden)), groupID: groupID, err: err}
	}
}

func (m *WorkbenchModel) sidebarGroupClearCmd(groupID string) runtime.Cmd {
	port := m.opts.Client.Groups
	if port == nil || groupID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		_, err := port.ClearGroup(ctx, groupID)
		return opsGroupActionDoneMsg{op: "clear", detail: "Cleared group history", groupID: groupID, err: err}
	}
}

func (m *WorkbenchModel) sidebarGroupArchiveCmd(groupID string, archive bool) runtime.Cmd {
	port := m.opts.Client.GroupMembers
	if port == nil || groupID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		g, err := port.ArchiveGroup(ctx, groupID, archive)
		verb := "Archived"
		if !archive {
			verb = "Unarchived"
		}
		return opsGroupActionDoneMsg{op: "archive", detail: verb + " #" + g.Name, groupID: groupID, err: err}
	}
}

func (m *WorkbenchModel) sidebarGroupDeleteCmd(groupID string) runtime.Cmd {
	port := m.opts.Client.GroupMembers
	if port == nil || groupID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		g, err := port.DeleteGroup(ctx, groupID)
		return opsGroupActionDoneMsg{op: "delete", detail: "Deleted #" + g.Name, groupID: groupID, err: err}
	}
}
