package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

type groupCmdCategory string

const (
	cmdCatChat    groupCmdCategory = "Chat & Dispatch"
	cmdCatReview  groupCmdCategory = "Review & Decisions"
	cmdCatMembers groupCmdCategory = "Members & Control"
	cmdCatGroup   groupCmdCategory = "Group & History"
)

func shortGroupCmdCategory(cat groupCmdCategory) string {
	switch cat {
	case cmdCatChat:
		return "chat"
	case cmdCatReview:
		return "review"
	case cmdCatMembers:
		return "members"
	case cmdCatGroup:
		return "group"
	default:
		return ""
	}
}

type groupSlashCmd struct {
	name      string
	category  groupCmdCategory
	desc      string
	usage     string
	directRun bool
	secondary bool
}

var groupCmdCategoryOrder = []groupCmdCategory{
	cmdCatChat,
	cmdCatReview,
	cmdCatMembers,
	cmdCatGroup,
}

var groupSlashCmds = []groupSlashCmd{
	// Chat & Dispatch
	{name: "/goal", category: cmdCatChat, desc: "Delegate & verify goal with coordinator (/goal @lead objective)", usage: "/goal [@lead [--max-waves N] <objective>]", directRun: true},
	{name: "/discuss", category: cmdCatChat, desc: "Ordered one-pass discussion (/discuss @a @b question)", usage: "/discuss @a @b <question>"},
	{name: "/any", category: cmdCatChat, desc: "Parallel race: first claim or reply wins", usage: "/any @a @b <question>"},
	{name: "/task", category: cmdCatChat, desc: "Start a worktree worker (no arg opens /tasks)", usage: "/task [@alias instructions]", directRun: true},
	{name: "/stop", category: cmdCatChat, desc: "Cancel active dispatches (/stop [@alias])", usage: "/stop [@alias]", directRun: true},
	{name: "/retry", category: cmdCatChat, desc: "Retry a failed member (picker when no arg)", usage: "/retry [@alias [round]]", directRun: true},
	{name: "/continue", category: cmdCatChat, desc: "Resume Loop Guard pause (/continue [hops])", usage: "/continue [hops]", directRun: true},

	// Review & Decisions
	{name: "/council", category: cmdCatReview, desc: "3-stage council review (form when no arg)", usage: "/council [@a @b --chair @c prompt]", directRun: true},
	{name: "/critique", category: cmdCatReview, desc: "Blind peer cross-critique of finished round", usage: "/critique [@a @b] [round] [--no-anonymous]", directRun: true},
	{name: "/summarize", category: cmdCatReview, desc: "Ask one agent to summarize (picker when no arg)", usage: "/summarize [@alias [round]]", directRun: true},
	{name: "/decision", category: cmdCatReview, desc: "Pin a decision (no arg opens decisions list)", usage: "/decision [--supersede #ref] [outcome]", directRun: true},
	{name: "/decisions", category: cmdCatReview, desc: "View pinned decisions and focus their round", usage: "/decisions", directRun: true, secondary: true},
	{name: "/tasks", category: cmdCatReview, desc: "Review worker progress, results and decisions", usage: "/tasks", directRun: true, secondary: true},

	// Members & Control
	{name: "/add", category: cmdCatMembers, desc: "Add an agent or running pane to this group", usage: "/add", directRun: true},
	{name: "/members", category: cmdCatMembers, desc: "Manage group members and live status", usage: "/members", directRun: true},
	{name: "/wake", category: cmdCatMembers, desc: "Wake offline group members (/wake [@alias...])", usage: "/wake [@alias...]", directRun: true},
	{name: "/hide", category: cmdCatMembers, desc: "Hide visible member panes in background (/hide [@alias...])", usage: "/hide [@alias...]", directRun: true},
	{name: "/reopen", category: cmdCatMembers, desc: "Alias for /wake to reopen offline members", usage: "/reopen [@alias...]", directRun: true, secondary: true},
	{name: "/admin", category: cmdCatMembers, desc: "Grant or revoke group admin (picker when no arg)", usage: "/admin [@alias [on|off]]", directRun: true},
	{name: "/remove", category: cmdCatMembers, desc: "Remove a member (picker when no arg)", usage: "/remove [@alias]", directRun: true},
	{name: "/compact", category: cmdCatMembers, desc: "Compact spawned member sessions", usage: "/compact [@alias]", directRun: true},

	// Group & History
	{name: "/round", category: cmdCatGroup, desc: "Focus a round (picker when no arg, all to exit)", usage: "/round [seq|code|all]", directRun: true},
	{name: "/filter", category: cmdCatGroup, desc: "Filter timeline: all | key | tasks", usage: "/filter [all|key|tasks]", directRun: true},
	{name: "/search", category: cmdCatGroup, desc: "Search messages in this group", usage: "/search [query]", directRun: true},
	{name: "/switch", category: cmdCatGroup, desc: "Switch to another group", usage: "/switch", directRun: true},
	{name: "/new", category: cmdCatGroup, desc: "Create a new group (optional --preset)", usage: "/new [name] [--preset id] [topic]", directRun: true},
	{name: "/topic", category: cmdCatGroup, desc: "Edit group topic (modal when no arg)", usage: "/topic [text]", directRun: true},
	{name: "/policy", category: cmdCatGroup, desc: "Configure routing & Loop Guard policy", usage: "/policy", directRun: true},
	{name: "/export", category: cmdCatGroup, desc: "Export group conversation to Markdown", usage: "/export [path]", directRun: true},
	{name: "/archive", category: cmdCatGroup, desc: "Archive or unarchive this group", usage: "/archive [unarchive|show]", directRun: true},
	{name: "/clear", category: cmdCatGroup, desc: "Clear group history and reset Loop Guard", usage: "/clear", directRun: true},
	{name: "/help", category: cmdCatGroup, desc: "Show categorized commands & shortcuts", usage: "/help", directRun: true},
	{name: "/presets", category: cmdCatGroup, desc: "List group presets and create a group", usage: "/presets", directRun: true, secondary: true},
}

func findGroupSlashCmd(name string) (groupSlashCmd, bool) {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, c := range groupSlashCmds {
		if strings.ToLower(c.name) == low {
			return c, true
		}
	}
	return groupSlashCmd{}, false
}

type groupACItem struct {
	label    string
	detail   string
	insert   string
	category string
	matches  []int
	isFile   bool
	section  bool
}

type groupRailTab uint8

const (
	groupRailTabMembers groupRailTab = iota
	groupRailTabManage
)

type groupPaneView struct {
	timelineDispatches []group.Dispatch
	activeDispatches   []group.Dispatch

	paneID      int
	groupID     string
	returnTabID int

	drafts map[string]groupDraft
	groupDraft
	inputRect           core.Rect
	logRect             core.Rect
	acMode              string
	acStart             int
	acItems             []groupACItem
	acIdx               int
	acRect              core.Rect
	lastTotal           int
	lastViewH           int
	railOpen            bool
	railManual          bool
	railWidth           int
	railTab             groupRailTab
	railFilter          []rune
	railFilterFocus     bool
	railSelected        int
	railReveal          bool
	railRows            []groupMemberRow
	railScroll          int
	railRect            core.Rect
	railDivider         core.Rect
	innerRect           core.Rect
	railTotalH          int
	railViewH           int
	round               *group.Round
	decisionCount       int
	keyCount            int
	taskCount           int
	renderW             int
	renderASCII         bool
	anchorCode          string
	anchorOffset        int
	anchorScroll        int
	forceAnchor         bool
	hasMoreHistory      bool
	lastEarliestSeq     int64
	lastFirstCode       string
	renderPalette       Palette
	rendered            map[string][]renderedLine
	cacheValid          bool
	cacheVersion        uint64
	cacheGroupID        string
	cacheRoundRef       string
	cacheFromSeq        int64
	cachedGroup         group.Group
	cachedMsgs          []group.Message
	cachedActive        []group.Dispatch
	cachedDispatches    []group.Dispatch
	cachedRound         *group.Round
	cachedDecisionCount int
	cachedKeyCount      int
	cachedTaskCount     int
	cachedHasMore       bool
}

type groupDraft struct {
	roundRef       string
	timelineFilter groupTimelineFilter
	scrollLines    int
	historyFromSeq int64
	composerBuffer
}

func (v *groupPaneView) bind(id string) {
	if v.groupID == id {
		return
	}
	if v.drafts == nil {
		v.drafts = make(map[string]groupDraft)
	}
	if v.groupID != "" {
		v.clearTransientPopovers()
		v.drafts[v.groupID] = v.groupDraft
	}
	draft, ok := v.drafts[id]
	if !ok {
		draft.composerBuffer = newComposerBuffer()
	} else {
		draft.clearTransientPopovers()
	}
	*v = groupPaneView{
		paneID:      v.paneID,
		returnTabID: v.returnTabID,
		groupID:     id,
		railOpen:    v.railOpen,
		railManual:  v.railManual,
		railWidth:   v.railWidth,
		railTab:     v.railTab,
		groupDraft:  draft,
		drafts:      v.drafts,
	}
}

func newGroupPaneView() *groupPaneView {
	return &groupPaneView{railOpen: true, groupDraft: groupDraft{composerBuffer: newComposerBuffer()}}
}

func (c *groupController) groupView(paneID int) *groupPaneView {
	a := c.a
	v, ok := a.groupViews[paneID]
	if !ok {
		v = newGroupPaneView()
		v.paneID = paneID
		a.groupViews[paneID] = v
	}
	return v
}

func (c *groupController) openGroupPane() {
	c.openGroupPaneWithID("")
}

func (c *groupController) openGroupPaneWithID(groupID string) {
	a := c.a
	if a.groupQueryPort() == nil || a.navPort() == nil {
		return
	}
	a.groupList = sidebarGroupList{}
	gp := a.groupQueryPort()
	var g group.Group
	if strings.TrimSpace(groupID) != "" {
		if found, gerr := gp.GetGroup(groupID); gerr == nil {
			g = found
		}
	}

	wsID, tabID := a.viewScope()
	p, targetTabID, prevTabID, _ := a.navPort().FocusOrOpenGroupIn(wsID, tabID, g.ID, !a.viewOverride)
	if a.viewOverride && targetTabID > 0 {
		a.viewTabID = targetTabID
	}
	if p != nil {
		paneID := p.ID
		v := c.groupView(paneID)
		if prevTabID != 0 {
			v.returnTabID = prevTabID
		}
		if g.ID == "" {
			if id := gp.GroupPaneID(paneID); id != "" {
				g, _ = gp.GetGroup(id)
			}
			if g.ID == "" && a.groupMessagingPort() != nil {
				g, _ = a.groupMessagingPort().EnsureDefaultGroup()
			}
		}
		if g.ID != "" {
			v.bind(g.ID)
			gp.BindGroupPane(paneID, g.ID, "#"+g.Name)
		}
	}
	a.SyncFocusWithActivePane()
}

func (c *groupController) resolvePaneGroup(p *core.Pane, v *groupPaneView) (group.Group, []group.Member, []group.Dispatch, []group.Message, error) {
	a := c.a
	if a.groupMemberPort() == nil || a.groupDispatchPort() == nil {
		return group.Group{}, nil, nil, nil, errGroupUnavailable
	}
	gp, err := requireGroupQueryPort(a.groupQueryPort())
	if err != nil {
		return group.Group{}, nil, nil, nil, err
	}
	paneID := p.ID
	gid := gp.GroupPaneID(paneID)
	if gid == "" {
		gid = strings.TrimSpace(v.groupID)
	}
	var g group.Group
	if gid != "" {
		g, err = gp.GetGroup(gid)
	}
	if gid == "" || err != nil {
		if a.groupMessagingPort() == nil {
			return group.Group{}, nil, nil, nil, errGroupUnavailable
		}
		g, err = a.groupMessagingPort().EnsureDefaultGroup()
		if err != nil {
			return group.Group{}, nil, nil, nil, err
		}
	}
	v.bind(g.ID)
	if gp.GroupPaneID(paneID) != g.ID {
		gp.BindGroupPane(paneID, g.ID, "#"+g.Name)
	}
	members, err := a.groupMemberPort().GroupMembers(g.ID)
	if err != nil {
		return g, nil, nil, nil, err
	}
	ver := mustStoreVersion(gp)
	if v.cacheValid && v.cacheVersion == ver && v.cacheGroupID == g.ID && v.cacheRoundRef == v.roundRef && v.cacheFromSeq == v.historyFromSeq {
		v.round = v.cachedRound
		v.timelineDispatches = v.cachedDispatches
		v.decisionCount = v.cachedDecisionCount
		v.keyCount = v.cachedKeyCount
		v.taskCount = v.cachedTaskCount
		v.hasMoreHistory = v.cachedHasMore
		if len(v.cachedMsgs) > 0 {
			v.lastEarliestSeq = v.cachedMsgs[0].GroupSeq
			v.lastFirstCode = v.cachedMsgs[0].Code
		} else {
			v.lastEarliestSeq = 0
			v.lastFirstCode = ""
		}
		return v.cachedGroup, members, v.cachedActive, v.cachedMsgs, nil
	}
	active, err := a.groupDispatchPort().ActiveDispatches(g.ID)
	if err != nil {
		return g, nil, nil, nil, err
	}
	v.round = nil
	v.timelineDispatches = nil
	v.decisionCount, _ = gp.CountDecisions(g.ID)
	storeCache := func(cg group.Group, cactive []group.Dispatch, cmsgs []group.Message, chasMore bool) {
		v.cacheValid = true
		v.cacheVersion = ver
		v.cacheGroupID = g.ID
		v.cacheRoundRef = v.roundRef
		v.cacheFromSeq = v.historyFromSeq
		v.cachedGroup = cg
		v.cachedMsgs = cmsgs
		v.cachedActive = cactive
		v.cachedDispatches = v.timelineDispatches
		v.cachedRound = v.round
		v.cachedDecisionCount = v.decisionCount
		v.keyCount, v.taskCount = countGroupTimelineCategories(cmsgs)
		v.cachedKeyCount = v.keyCount
		v.cachedTaskCount = v.taskCount
		v.cachedHasMore = chasMore
	}
	if r, rerr := gp.Round(g.ID, v.roundRef); rerr == nil {
		v.round = &r
		if v.roundRef != "" {
			v.timelineDispatches = r.Dispatches
			g.LoopGuard = r.LoopGuard
			g.Policy.DispatchMode = r.Mode
			active = nil
			for _, d := range r.Dispatches {
				if !group.IsTerminalDispatchStatus(d.Status) {
					active = append(active, d)
				}
			}
			storeCache(g, active, r.Messages, false)
			return g, members, active, r.Messages, nil
		}
	} else if v.roundRef != "" {
		v.roundRef = ""
		a.Toast("Discussion unavailable; showing all messages")
	}
	msgs, hasMore, err := loadGroupHistoryWindow(gp, g.ID, v.historyFromSeq)
	if err != nil {
		return g, nil, nil, nil, err
	}
	if v.historyFromSeq > 0 && (len(msgs) == 0 || v.historyFromSeq > msgs[len(msgs)-1].GroupSeq) {
		v.historyFromSeq = 0
	}
	v.hasMoreHistory = hasMore
	if len(msgs) > 0 {
		v.lastEarliestSeq = msgs[0].GroupSeq
		v.lastFirstCode = msgs[0].Code
		v.timelineDispatches, err = a.groupDispatchPort().DispatchesForMessages(g.ID, msgs[0].GroupSeq, msgs[len(msgs)-1].GroupSeq)
		if err != nil {
			return g, nil, nil, nil, err
		}
	} else {
		v.lastEarliestSeq = 0
		v.lastFirstCode = ""
	}
	storeCache(g, active, msgs, hasMore)
	return g, members, active, msgs, nil
}

func (c *groupController) groupAliasColor(alias string) tcell.Color {
	a := c.a
	if strings.EqualFold(alias, a.cfg.EffectiveUserName()) {
		return a.palette.FG
	}
	switch strings.ToLower(alias) {
	case "human":
		return a.palette.FG
	case "system":
		return a.palette.Muted
	case "dodo":
		return a.palette.Accent
	case "claude":
		return a.palette.Warning
	case "codex":
		return a.palette.Success
	case "gemini", "agy":
		return a.palette.Info
	}
	palette := []tcell.Color{a.palette.Accent, a.palette.Info, a.palette.Success, a.palette.Warning}
	sum := 0
	for i := 0; i < len(alias); i++ {
		sum += int(alias[i])
	}
	return palette[sum%len(palette)]
}

func (c *groupController) groupMemberGlyph(status string) (string, tcell.Color) {
	a := c.a
	switch status {
	case "working", "delivering":
		return spinnerGlyph(a.animFrame, a.ascii), a.palette.Info
	case "queued":
		if a.ascii {
			return "~", a.palette.Muted
		}
		return "◔", a.palette.Muted
	case "permission":
		if a.ascii {
			return "!", a.palette.Warning
		}
		return "⚠", a.palette.Warning
	case "error", "offline":
		if a.ascii {
			return "x", a.palette.Danger
		}
		return "✕", a.palette.Danger
	default:
		if a.ascii {
			return "o", a.palette.Success
		}
		return "●", a.palette.Success
	}
}

func (c *groupController) drawGroupPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a := c.a
	if p == nil || a.groupQueryPort() == nil {
		return
	}
	paneID := p.ID
	v := c.groupView(paneID)
	g, members, active, msgs, err := c.resolvePaneGroup(p, v)
	roster := groupRoster(members, active)
	title := "◆ Group"
	if a.ascii {
		title = "* Group"
	}
	badge, badgeSt := "", a.styles.Muted
	hasPerm, hasWork := false, false
	if err == nil {
		title = fmt.Sprintf("%s #%s (%d)", "◆", g.Name, len(members))
		if a.ascii {
			title = fmt.Sprintf("* #%s (%d)", g.Name, len(members))
		}
		hasPerm = len(roster) > 0 && roster[0].Status == group.DispatchPermission
		for _, d := range active {
			if d.Status == group.DispatchPermission {
				hasPerm = true
			} else if d.Status == group.DispatchWorking || d.Status == group.DispatchDelivering || d.Status == group.DispatchQueued {
				hasWork = true
			}
		}
		switch {
		case hasPerm:
			badge, badgeSt = a.statusChip("permission", "perm")
		case hasWork:
			badge, badgeSt = a.statusChip("running", fmt.Sprintf("working(%d)", len(active)))
		case g.Archived:
			badge = "archived"
			badgeSt = a.styles.Muted
		case g.LoopGuard.Paused:
			badge = "paused"
			badgeSt = a.styles.WarningPill
		default:
			badge, badgeSt = a.statusChip("idle", "ready")
		}
	}

	inner := a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, true, paneID, a.paneAttentionFor(paneID))
	if err == nil && a.singlePaneTab() && r == a.canvasRect {
		gid := g.ID
		switch {
		case hasPerm:
			a.tabPaneStatus.onClick = func(rect core.Rect) { a.agentCtrl.openGroupStatusDropdown(gid, active, true, rect, false) }
			a.tabPaneStatus.onRightClick = func(rect core.Rect) { a.agentCtrl.openGroupStatusDropdown(gid, active, true, rect, true) }
		case hasWork:
			// Queued turns can share a pane, or have no live pane at all.
			// Only suppress the global count for agents covered by this badge.
			if n := a.frameGlobalStats().RunningAgents; n > 0 && n <= len(active) {
				uids := make(map[string]bool, len(active))
				for _, d := range active {
					if d.PaneUID != "" && d.Status != group.DispatchQueued {
						uids[d.PaneUID] = true
					}
				}
				for _, pane := range a.workspaceQueryPort().PaneReferences() {
					if pane != nil && uids[pane.UID] {
						if state, _, _, _ := paneLiveState(pane); state == "running" {
							a.tabPaneStatus.groupWorkingCount++
						}
					}
				}
			}
			a.tabPaneStatus.onClick = func(rect core.Rect) { a.agentCtrl.openGroupStatusDropdown(gid, active, false, rect, false) }
			a.tabPaneStatus.onRightClick = func(rect core.Rect) { a.agentCtrl.openGroupStatusDropdown(gid, active, false, rect, true) }
		}
	}
	v.logRect, v.inputRect, v.acRect = core.Rect{}, core.Rect{}, core.Rect{}
	v.railRect, v.railDivider, v.innerRect = core.Rect{}, core.Rect{}, inner
	v.railTotalH, v.railViewH = 0, 0
	v.railRows = nil
	if inner.W < 10 || inner.H < 5 {
		return
	}
	if err != nil {
		a.put(inner.X+1, inner.Y+1, inner.W-2, a.fit("Group error: "+err.Error(), inner.W-2), a.styles.Danger)
		return
	}

	layout := layoutGroup(inner, v, g, len(roster) > 0 && roster[0].needsAttention())
	v.logRect, v.inputRect = layout.log, layout.input
	if layout.members.H > 1 && layout.members.W > 0 {
		v.railRect = layout.members
		v.railDivider = core.Rect{X: layout.members.X, Y: layout.members.Y, W: 1, H: layout.members.H}
		if !a.inPopupRender {
			a.groupRailDividers = append(a.groupRailDividers, groupRailDividerHit{
				paneID: paneID,
				rect:   v.railDivider,
				bounds: inner,
			})
		}
	} else {
		v.railFilterFocus = false
	}
	c.drawGroupMembers(layout, v, g, roster, focused)
	c.drawGroupScope(layout.scope, v, g, roster, layout.members, inner.W)
	if layout.topic.H > 0 {
		a.put(layout.topic.X+1, layout.topic.Y, layout.topic.W-2, a.fit(g.Topic, layout.topic.W-2), a.styles.Muted)
	}
	v.activeDispatches = active
	c.drawGroupTimeline(v, g, msgs, members)
	if layout.pause.H > 0 {
		c.drawGroupPause(layout.pause, g, v)
	}
	c.drawGroupComposer(layout, ws, p, v, g, members, focused && a.focus == FocusGroupInput && !v.railFilterFocus)
}
