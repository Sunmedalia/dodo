package tui

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (ctrl *groupController) updateGroupAutocomplete(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	a := ctrl.a
	v.acMode = ""
	v.acItems = nil
	v.acIdx = 0
	v.acRect = core.Rect{}
	if v.cursor < 0 || v.cursor > len(v.input) {
		return
	}
	before := string(v.input[:v.cursor])
	if before == "" {
		return
	}
	// Slash command autocomplete at start of input:
	// - Bare "/" shows primary commands grouped under 4 category headers.
	// - Any filter query fuzzy-matches all commands (including secondary aliases)
	//   as a flat ranked list with subtle category tags.
	if strings.HasPrefix(before, "/") && !strings.ContainsAny(before, " \t\n") {
		q := strings.ToLower(before)
		if q == "/" {
			firstSelectable := -1
			for _, cat := range groupCmdCategoryOrder {
				var catItems []groupACItem
				for _, c := range groupSlashCmds {
					if c.category != cat || c.secondary {
						continue
					}
					catItems = append(catItems, groupACItem{
						label:    fmt.Sprintf("%-11s", c.name),
						detail:   c.desc,
						insert:   c.name + " ",
						category: shortGroupCmdCategory(c.category),
					})
				}
				if len(catItems) == 0 {
					continue
				}
				v.acItems = append(v.acItems, groupACItem{
					label:   string(cat),
					section: true,
				})
				if firstSelectable < 0 {
					firstSelectable = len(v.acItems)
				}
				v.acItems = append(v.acItems, catItems...)
			}
			if len(v.acItems) > 0 {
				v.acMode = "/"
				v.acStart = 0
				if firstSelectable >= 0 {
					v.acIdx = firstSelectable
				}
			}
			return
		}
		type scoredCmd struct {
			item  groupACItem
			score int
		}
		var scored []scoredCmd
		for _, c := range groupSlashCmds {
			lowName := strings.ToLower(c.name)
			res := fuzzyScore(q, c.name, false)
			if !res.matched {
				continue
			}
			sc := res.score
			if strings.HasPrefix(lowName, q) {
				sc += 40
			}
			if !c.secondary {
				sc += 5
			}
			scored = append(scored, scoredCmd{
				item: groupACItem{
					label:    fmt.Sprintf("%-11s", c.name),
					detail:   c.desc,
					insert:   c.name + " ",
					category: shortGroupCmdCategory(c.category),
					matches:  res.indices,
				},
				score: sc,
			})
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		for _, s := range scored {
			v.acItems = append(v.acItems, s.item)
		}
		if len(v.acItems) > 0 {
			v.acMode = "/"
			v.acStart = 0
		}
		return
	}
	// Dual @ autocomplete: group members first (@all + aliases), then workspace files.
	idx := strings.LastIndex(before, "@")
	if idx < 0 || (idx > 0 && !strings.ContainsAny(before[idx-1:idx], " \t\n")) {
		return
	}
	token := before[idx+1:]
	if strings.ContainsAny(token, " \t\n") {
		return
	}
	lowTok := strings.ToLower(token)
	fileOnly := strings.ContainsAny(token, `/\.`)
	shiftMatches := func(indices []int) []int {
		if len(indices) == 0 {
			return nil
		}
		out := make([]int, len(indices))
		for i, pos := range indices {
			out[i] = pos + 1
		}
		return out
	}

	if !fileOnly {
		if token == "" {
			v.acItems = append(v.acItems, groupACItem{
				label:  "@all",
				detail: "mention all group members",
				insert: "@all ",
			})
		} else if res := fuzzyScore(token, "all", false); res.matched {
			v.acItems = append(v.acItems, groupACItem{
				label:   "@all",
				detail:  "mention all group members",
				insert:  "@all ",
				matches: shiftMatches(res.indices),
			})
		}
		if gp := a.groupMemberPort(); gp != nil && v.groupID != "" {
			if members, merr := gp.ListMembers(v.groupID); merr == nil {
				for _, m := range members {
					var matches []int
					if token != "" {
						if res := fuzzyScore(token, m.Alias, false); res.matched {
							matches = shiftMatches(res.indices)
						} else if !strings.Contains(strings.ToLower(m.AgentID), lowTok) {
							continue
						}
					}
					detail := m.AgentID + " (" + m.Source + ")"
					if m.Admin {
						detail += " · admin"
					}
					v.acItems = append(v.acItems, groupACItem{
						label:   "@" + m.Alias,
						detail:  detail,
						insert:  "@" + m.Alias + " ",
						matches: matches,
					})
				}
			}
		}
	}

	if fc := workspaceFilesPort(ws); fc != nil {
		type scored struct {
			path    string
			score   int
			matches []int
		}
		var files []scored
		wsRoot := workspaceRootOf(a, ws)
		for _, f := range fc.AllFiles() {
			if token == "" {
				files = append(files, scored{path: f, score: a.fileMRUBoost(wsRoot, f)})
				continue
			}
			if res := fuzzyScore(token, f, true); res.matched {
				files = append(files, scored{path: f, score: res.score + a.fileMRUBoost(wsRoot, f), matches: res.indices})
			}
		}
		sort.SliceStable(files, func(i, j int) bool { return files[i].score > files[j].score })
		limit := 12
		if len(files) < limit {
			limit = len(files)
		}
		for _, f := range files[:limit] {
			v.acItems = append(v.acItems, groupACItem{
				label:   "@" + f.path,
				detail:  "file",
				insert:  mentionPath(f.path) + " ",
				matches: shiftMatches(f.matches),
				isFile:  true,
			})
		}
	}

	if len(v.acItems) > 0 {
		v.acMode = "@"
		v.acStart = len([]rune(before[:idx]))
	}
}

func (c *groupController) acceptGroupAutocomplete(v *groupPaneView) {
	a := c.a
	if v.acIdx < 0 || v.acIdx >= len(v.acItems) || v.acItems[v.acIdx].section || v.acStart < 0 || v.acStart > v.cursor || v.cursor > len(v.input) {
		v.acMode = ""
		v.acItems = nil
		v.acRect = core.Rect{}
		return
	}
	chosen := v.acItems[v.acIdx]
	if chosen.isFile && a.workspaceQueryPort() != nil {
		if wsRoot := a.activeWorkspaceRoot(); wsRoot != "" {
			a.recordMRUFile(wsRoot, strings.TrimPrefix(chosen.label, "@"))
		}
	}
	v.recordUndo(editKindOther)
	rep := []rune(chosen.insert)
	out := make([]rune, 0, len(v.input)+len(rep))
	out = append(out, v.input[:v.acStart]...)
	out = append(out, rep...)
	out = append(out, v.input[v.cursor:]...)
	v.input = out
	v.cursor = v.acStart + len(rep)
	v.histIdx = -1
	v.desiredCol = -1
	v.inputScrollManual = false
	v.acMode = ""
	v.acItems = nil
	v.acRect = core.Rect{}
}

func (c *groupController) handleGroupKey(e *tcell.EventKey, name string) {
	a := c.a
	vs := a.currentView()
	if vs.WS == nil || vs.ActivePane == nil || a.paneDesc(vs.ActivePane).Kind != core.PaneGroup {
		return
	}
	p := vs.ActivePane
	paneID := vs.ActivePaneID
	if paneID <= 0 {
		paneID = a.paneDesc(p).ID
	}
	v := c.groupView(paneID)

	if a.focus == FocusGroupLog {
		maxScroll := max(0, v.lastTotal-v.lastViewH)
		switch name {
		case "tab", "i":
			a.focus = FocusGroupInput
		case "enter":
			if v.roundRef == "" && v.hasMoreHistory && v.scrollLines >= maxScroll && v.lastTotal > 0 {
				c.loadEarlierGroupMessages(v)
				return
			}
			a.focus = FocusGroupInput
		case "up", "k":
			if v.roundRef == "" && v.hasMoreHistory && v.scrollLines >= maxScroll && maxScroll > 0 {
				c.loadEarlierGroupMessages(v)
				return
			}
			v.scrollLines++
		case "down", "j":
			v.scrollLines = max(0, v.scrollLines-1)
		case "pageup":
			if v.roundRef == "" && v.hasMoreHistory && v.scrollLines >= maxScroll && maxScroll > 0 {
				c.loadEarlierGroupMessages(v)
				return
			}
			v.scrollLines += max(1, v.lastViewH-2)
		case "pagedown":
			v.scrollLines = max(0, v.scrollLines-max(1, v.lastViewH-2))
		case "g":
			v.scrollLines = maxScroll
		case "shift+g":
			v.scrollLines = 0
		case "f":
			v.timelineFilter = v.timelineFilter.next()
			v.scrollLines = 0
			a.Toast("Filter: " + v.timelineFilter.label())
		case "/":
			c.openGroupSearchModal(v, "")
		case "m":
			c.openGroupManage(v)
		case "a":
			a.modalCtrl.openGroupAddMemberModal(v.groupID)
		case "p":
			a.modalCtrl.openGroupPolicyModal(v.groupID)
		case "s":
			a.modalCtrl.openGroupSwitcherModal(paneID)
		case "]":
			toggleGroupRail(v)
		case "escape":
			if v.returnTabID != 0 {
				a.switchWorkspaceTab(vs.WSID, v.returnTabID)
			}
		}
		return
	}

	// Inline Manage-tab search input takes precedence when focused.
	if v.railTab == groupRailTabManage && v.railFilterFocus && v.railRect.H > 1 {
		switch name {
		case "escape":
			if len(v.railFilter) > 0 {
				v.railFilter = nil
				v.railScroll = 0
				v.railSelected = 0
			} else {
				v.railFilterFocus = false
			}
			return
		case "tab":
			v.railFilterFocus = false
			return
		case "ctrl+n":
			a.modalCtrl.openGroupAddMemberModal(v.groupID)
			return
		case "backspace":
			if len(v.railFilter) > 0 {
				v.railFilter = v.railFilter[:len(v.railFilter)-1]
				v.railScroll = 0
				v.railSelected = 0
			}
			return
		case "up":
			v.railReveal = true
			if v.railSelected > 0 {
				v.railSelected--
			}
			return
		case "down":
			v.railReveal = true
			v.railSelected++
			return
		case "enter":
			// Use the order displayed in the last frame, including focused-round
			// priorities. Live status updates can reorder the roster between frames.
			filtered := c.filterGroupMembers(v.railRows, string(v.railFilter))
			if len(filtered) == 0 {
				a.modalCtrl.openGroupAddMemberModal(v.groupID)
				return
			}
			idx := max(0, min(len(filtered)-1, v.railSelected))
			a.modalCtrl.openGroupMemberMenu(core.Rect{}, v.groupID, filtered[idx].Member)
			return
		}
		if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			rs := []rune(e.Str())
			if len(rs) > 0 {
				v.railFilter = append(v.railFilter, rs...)
				v.railScroll = 0
				v.railSelected = 0
			}
		}
		return
	}

	// Inline reverse history search mode (Ctrl+R)
	if v.histSearchActive {
		switch name {
		case "escape":
			a.composerCtrl.cancelHistorySearchFor(&v.composerBuffer)
			return
		case "enter", "tab":
			a.composerCtrl.acceptHistorySearchFor(&v.composerBuffer, func() {
				c.updateGroupAutocomplete(vs.WS, p, v)
			})
			return
		case "ctrl+r", "down", "ctrl+n":
			if v.histSearchIdx+1 < len(v.histSearchHits) {
				v.histSearchIdx++
			} else if name == "ctrl+r" && len(v.histSearchHits) > 0 {
				v.histSearchIdx = 0
			}
			return
		case "up", "ctrl+p":
			if v.histSearchIdx > 0 {
				v.histSearchIdx--
			}
			return
		default:
			if handled, changed := v.histSearchInput.HandleKey(e, name); handled && changed {
				v.histSearchIdx = 0
				a.composerCtrl.refreshHistorySearchFor(vs.WS, &v.composerBuffer)
			}
			return
		}
	}

	// Autocomplete navigation takes precedence when open.
	if v.acMode != "" && len(v.acItems) > 0 {
		moveAC := func(step int) {
			n := len(v.acItems)
			for i := 0; i < n; i++ {
				v.acIdx = (v.acIdx + step + n) % n
				if !v.acItems[v.acIdx].section {
					return
				}
			}
		}
		switch name {
		case "up":
			moveAC(-1)
			return
		case "down":
			moveAC(1)
			return
		case "tab", "enter":
			if v.acIdx >= 0 && v.acIdx < len(v.acItems) && v.acItems[v.acIdx].section {
				moveAC(1)
				return
			}
			if name == "enter" && v.acMode == "/" && v.acIdx >= 0 && v.acIdx < len(v.acItems) && v.cursor == len(v.input) && strings.EqualFold(strings.TrimSpace(v.acItems[v.acIdx].insert), string(v.input)) {
				if cmd, ok := findGroupSlashCmd(string(v.input)); ok && cmd.directRun {
					c.submitGroupInput(vs.WS, p, v)
					return
				}
			}
			c.acceptGroupAutocomplete(v)
			return
		case "escape":
			v.acMode = ""
			v.acItems = nil
			v.acRect = core.Rect{}
			return
		}
	}

	// Dismiss collapsed paste preview popover on Escape without deleting the pasted content.
	if name == "escape" && ((v.pastePreviewID != 0 && v.pastedChunkByID(v.pastePreviewID) != nil) ||
		(v.pastePreviewHoverID != 0 && v.pastePreviewHoverID != v.pastePreviewDismissedID && v.pastedChunkByID(v.pastePreviewHoverID) != nil)) {
		v.dismissPastePreview()
		return
	}

	switch name {
	case "tab":
		a.focus = FocusGroupLog
		return
	case "escape":
		if len(v.input) > 0 {
			v.recordUndo(editKindOther)
			v.clearDraft()
			return
		}
		a.focus = FocusGroupLog
		return
	case "ctrl+r":
		v.inputScrollManual = false
		v.acMode = ""
		v.acItems = nil
		v.acRect = core.Rect{}
		a.composerCtrl.startHistorySearchFor(vs.WS, &v.composerBuffer)
		return
	case "ctrl+z", "ctrl+_":
		v.inputScrollManual = false
		if v.undo() {
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+y", "ctrl+shift+z":
		v.inputScrollManual = false
		if v.redo() {
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+v":
		v.inputScrollManual = false
		a.composerCtrl.pasteClipboardToGroupComposer(vs.WS, p, v)
		return
	case "alt+e":
		if ch := a.composerCtrl.activePasteEditorChunk(&v.composerBuffer); ch != nil {
			a.composerCtrl.openPasteChunkEditor(&v.composerBuffer, ch.ID, FocusGroupInput, -1, func() {
				c.updateGroupAutocomplete(vs.WS, p, v)
			})
		}
		return
	case "ctrl+c":
		if len(v.input) > 0 || len(v.pastedChunks) > 0 {
			v.recordUndo(editKindOther)
			v.clearDraft()
			v.acMode = ""
			v.acItems = nil
			v.acRect = core.Rect{}
			return
		}
		c.groupStop(v.groupID, v.roundRef, "")
		return
	case "shift+enter", "alt+enter", "ctrl+j":
		v.recordUndo(editKindOther)
		v.insertText("\n")
		v.histIdx = -1
		v.desiredCol = -1
		c.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "enter":
		c.submitGroupInput(vs.WS, p, v)
		return
	case "left":
		v.inputScrollManual = false
		if v.cursor > 0 {
			v.cursor = prevGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
		}
		c.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "right":
		v.inputScrollManual = false
		if v.cursor < len(v.input) {
			v.cursor = nextGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
		}
		c.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "ctrl+left", "alt+b":
		if v.cursor > 0 {
			v.cursor = prevWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+right", "alt+f":
		if v.cursor < len(v.input) {
			v.cursor = nextWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "home", "ctrl+a":
		v.inputScrollManual = false
		lineStart := composerLineStart(v.input, v.cursor)
		if v.cursor == lineStart {
			v.cursor = 0
		} else {
			v.cursor = lineStart
		}
		v.desiredCol = -1
		c.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "end", "ctrl+e":
		v.inputScrollManual = false
		lineEnd := composerLineEnd(v.input, v.cursor)
		if v.cursor == lineEnd {
			v.cursor = len(v.input)
		} else {
			v.cursor = lineEnd
		}
		v.desiredCol = -1
		c.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "ctrl+u":
		if v.cursor > 0 {
			v.recordUndo(editKindOther)
			lineStart := composerLineStart(v.input, v.cursor)
			if v.cursor == lineStart {
				v.input = append([]rune(nil), v.input[v.cursor:]...)
				v.cursor = 0
			} else {
				v.input = append(v.input[:lineStart], v.input[v.cursor:]...)
				v.cursor = lineStart
			}
			v.pruneOrphanedPastedChunks()
			v.histIdx = -1
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+w", "alt+backspace":
		if v.cursor > 0 {
			target := prevWordBoundary(v.input, v.cursor)
			if target < v.cursor {
				v.recordUndo(editKindOther)
				v.input = append(v.input[:target], v.input[v.cursor:]...)
				v.cursor = target
				v.pruneOrphanedPastedChunks()
				v.histIdx = -1
				v.desiredCol = -1
				c.updateGroupAutocomplete(vs.WS, p, v)
			}
		}
		return
	case "backspace":
		v.inputScrollManual = false
		if v.deletePastedTokenBackward() {
			v.histIdx = -1
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if v.cursor > 0 {
			v.recordUndo(editKindDeleteChar)
			prev := prevGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:prev], v.input[v.cursor:]...)
			v.cursor = prev
			v.histIdx = -1
			v.desiredCol = -1
		}
		c.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "delete", "ctrl+d":
		v.inputScrollManual = false
		if v.deletePastedTokenForward() {
			v.histIdx = -1
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if v.cursor < len(v.input) {
			v.recordUndo(editKindDeleteChar)
			next := nextGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:v.cursor], v.input[next:]...)
			v.histIdx = -1
			v.desiredCol = -1
		}
		c.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "up":
		v.inputScrollManual = false
		if v.moveCursorLine(-1) {
			c.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if len(v.history) > 0 {
			if v.histIdx < 0 {
				v.histDraft = string(v.input)
				v.histDraftPastedChunks = clonePastedChunks(v.pastedChunks)
				v.histDraftSaved = true
				v.histIdx = len(v.history) - 1
			} else if v.histIdx > 0 {
				v.histIdx--
			}
			v.input = []rune(v.history[v.histIdx])
			v.pastedChunks = nil
			v.pruneOrphanedPastedChunks()
			v.cursor = len(v.input)
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "down":
		v.inputScrollManual = false
		if v.moveCursorLine(1) {
			c.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if v.histIdx >= 0 {
			if v.histIdx+1 < len(v.history) {
				v.histIdx++
				v.input = []rune(v.history[v.histIdx])
				v.pastedChunks = nil
				v.pruneOrphanedPastedChunks()
			} else {
				v.histIdx = -1
				if v.histDraftSaved {
					v.input = []rune(v.histDraft)
					v.pastedChunks = clonePastedChunks(v.histDraftPastedChunks)
					v.histDraftPastedChunks = nil
					v.histDraftSaved = false
				} else {
					v.input = nil
					v.pastedChunks = nil
				}
				v.pruneOrphanedPastedChunks()
			}
			v.cursor = len(v.input)
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "pageup":
		v.scrollLines += max(1, v.lastViewH-2)
		return
	case "pagedown":
		v.scrollLines = max(0, v.scrollLines-max(1, v.lastViewH-2))
		return
	}

	if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		if s := e.Str(); s != "" {
			kind := editKindInsertChar
			if s == " " {
				kind = editKindOther
			}
			v.recordUndo(kind)
			v.insertText(s)
			v.histIdx = -1
			v.desiredCol = -1
			c.updateGroupAutocomplete(vs.WS, p, v)
		}
	}
}
