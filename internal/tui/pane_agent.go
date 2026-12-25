package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

const (
	permGraceWindow = 400 * time.Millisecond
	doubleEscWindow = 500 * time.Millisecond
)

type slashCmd struct {
	name string
	desc string
}

var builtinSlashCmds = []slashCmd{
	{"/mode", "Select or set mode: auto | plan | ask | bypass"},
	{"/bypass", "Bypass approvals for commands and files, including external paths"},
	{"/effort", "Set reasoning effort (off / low / medium / high / max)"},
	{"/verify", "Set post-edit verification (off / on_failure / always)"},
	{"/thinking", "Set thinking display (stream_collapse / expanded / collapsed / hidden)"},
	{"/settings", "Open Settings pane (general, model, safety, hooks, MCP, skills & theme)"},
	{"/config", "Alias for /settings"},
	{"/hooks", "Open Settings → Hooks"},
	{"/inbox", "Open shared Agent Inbox (or /inbox [@agent] <msg> to send)"},
	{"/group", "Open multi-agent @mention Group chat workbench"},
	{"/model", "Select LLM provider & model"},
	{"/apikey", "Configure LLM provider API key (0600 secrets)"},
	{"/resume", "Browse and resume saved Native Agent sessions (/resume [id|latest])"},
	{"/sessions", "Alias for /resume — browse saved Native Agent sessions"},
	{"/worktree", "Create an isolated Git Worktree workspace"},
	{"/theme", "Preview themes and switch color modes"},
	{"/rewind", "Rewind to a turn or checkpoint (or press Esc twice)"},
	{"/compact", "Compact conversation context (/compact [focus])"},
	{"/goal", "Autonomous goal mode (/goal [--max N] [--verify cmd] <objective>)"},
	{"/loop", "Periodic or continuous loop (/loop [interval] [--max N] [--until cmd] <prompt>)"},
	{"/clear", "Clear conversation and start fresh session"},
	{"/help", "Show unified keyboard shortcuts"},
}

type agentPaneView struct {
	paneID             int
	cache              map[string]cachedBlock
	groupCache         map[string]cachedExplorationGroup
	cacheWidth         int
	cachePalette       Palette
	cacheASCII         bool
	cacheTimestamps    bool
	cacheThinking      string
	selected           string
	blocks             []string
	copyTargets        []string
	visibleAssistantID string
	visibleCodeID      string
	expanded           map[string]bool
	lastTotal          int
	lastViewportH      int
	lastStart          int
	transcriptRect     core.Rect
	transcriptLines    []string
	blockRows          map[string]int
	anchorBlockID      string
	anchorScreenY      int
	jump               bool
	composerBuffer
	attachments []composerAttachment
	scrollLines int       // lines scrolled up from bottom (0 = pinned to bottom)
	lastEscAt   time.Time // double-Esc detector for interactive rewind picker

	// Autocomplete popup state (for '/' slash commands or '@' workspace files)
	acMode    string // "" | "/" | "@"
	acStart   int    // rune index of trigger char
	acItems   []string
	acMatches [][]int
	acIdx     int
	acRect    core.Rect

	// Cached anchor hitboxes for composer footer dropdown triggers
	modeRect   core.Rect
	effortRect core.Rect
	modelRect  core.Rect

	// Per-pane render caches (avoid redundant Snapshot copies, regex scans, and wrapping)
	snapAgent         AgentPanePort
	snapRev           uint64
	snapValid         bool
	cachedSnap        core.AgentSnapshot
	cachedInputText   string
	cachedMentions    []string
	cachedWrapWidth   int
	cachedWrapCursor  int
	cachedWrapLines   []string
	cachedCurRow      int
	cachedCurCol      int
	cachedWrapValid   bool
	scratchBlocks     []transcriptBlock
	scratchSeenIDs    map[string]struct{}
	scratchSeenGroups map[string]struct{}
}

func runesEqualString(rs []rune, s string) bool {
	i := 0
	for _, r := range s {
		if i >= len(rs) || rs[i] != r {
			return false
		}
		i++
	}
	return i == len(rs)
}

func (v *agentPaneView) syncInputCache() {
	if runesEqualString(v.input, v.cachedInputText) {
		return
	}
	if len(v.input) == 0 {
		v.cachedInputText = ""
		v.cachedMentions = nil
	} else {
		v.cachedInputText = string(v.input)
		v.cachedMentions = mentions(v.cachedInputText)
	}
	v.cachedWrapValid = false
}

func (v *agentPaneView) mentionsCached() []string {
	v.syncInputCache()
	return v.cachedMentions
}

func (v *agentPaneView) wrapComposerCached(width int) (lines []string, curRow, curCol int) {
	v.syncInputCache()
	if len(v.input) == 0 {
		return []string{""}, 0, 0
	}
	if v.cachedWrapValid && v.cachedWrapWidth == width && v.cachedWrapCursor == v.cursor {
		return v.cachedWrapLines, v.cachedCurRow, v.cachedCurCol
	}
	lines, curRow, curCol = wrapComposerLines(v.input, v.cursor, width)
	v.cachedWrapLines = lines
	v.cachedCurRow = curRow
	v.cachedCurCol = curCol
	v.cachedWrapWidth = width
	v.cachedWrapCursor = v.cursor
	v.cachedWrapValid = true
	return lines, curRow, curCol
}

func (v *agentPaneView) agentSnapshot(ag AgentPanePort) core.AgentSnapshot {
	// Capture rev BEFORE Snapshot(): any mutation that bumped rev to this value
	// already released ag.mu before incrementing rev, so Snapshot() is guaranteed
	// to observe at least rev. Reading rev after Snapshot() could tag an older
	// snapshot with a newer revision and freeze stale UI permanently.
	rev := ag.Revision()
	if v.snapValid && v.snapAgent == ag && v.snapRev == rev {
		return v.cachedSnap
	}
	snap := ag.Snapshot()
	v.snapAgent = ag
	v.snapRev = rev
	v.cachedSnap = snap
	v.snapValid = true
	return snap
}

func newAgentPaneView() *agentPaneView {
	return &agentPaneView{composerBuffer: newComposerBuffer()}
}

func (v *agentPaneView) scrollBy(delta int) {
	v.scrollLines += delta
	if v.scrollLines < 0 {
		v.scrollLines = 0
	}
}

func (c *agentController) drawAgentPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a := c.a
	ag := paneAgentPort(p)
	if p == nil || ag == nil {
		return
	}
	paneID := a.paneDesc(p).ID
	v := a.agentView(paneID)
	v.paneID = paneID
	snap := v.agentSnapshot(ag)
	if snap.Draft != "" {
		if d := ag.TakeDraft(); d != "" {
			v.recordUndo(editKindOther)
			if len(v.input) > 0 {
				d += "\n"
			}
			v.input = append([]rune(d), v.input...)
			v.cursor += len([]rune(d))
			v.histIdx = -1
			v.desiredCol = -1
			v.acMode = ""
			v.snapValid = false
			a.Toast("Unsent messages restored")
		}
	}

	// Keep the Agent header clean without duplicating Model/Mode already shown
	// as interactive selectors in the Composer footer.
	title := "◆ " + snap.AgentName
	if a.ascii {
		title = "* " + snap.AgentName
	}

	badge, badgeSt := "", a.styles.Muted
	switch {
	case len(snap.Permissions) > 0:
		badge = fmt.Sprintf("%s perm(%d)", a.warnGlyph(), len(snap.Permissions))
		badgeSt = a.styles.WarningPill
	case snap.TurnActive:
		phase := snap.State
		if phase == "thinking" {
			for i := len(snap.Items) - 1; i >= 0; i-- {
				it := snap.Items[i]
				if it.Kind == core.ItemUser {
					break
				}
				if it.ToolStatus == "running" {
					phase = "running"
					break
				}
			}
		}
		badge, badgeSt = a.statusChip("running", phase)
	case snap.State == "paused" || snap.State == "cancelled":
		badge = snap.State
		badgeSt = a.styles.Warning
	case snap.State == "completed":
		badge, badgeSt = a.statusChip("done", "Done")
		if snap.Verification == "failed" || snap.Verification == "unverified" {
			badge = snap.Verification
			badgeSt = a.styles.Warning
		}
	case snap.State == "error":
		badge, badgeSt = a.statusChip("error", "Error")
	case snap.State == "idle" || (snap.State == "ready" && a.singlePaneTab()):
		badge, badgeSt = a.statusChip("idle", "Idle")
	}

	if badge == "" {
		if rmBadge, isGoal, active := formatRunModeBadge(snap); rmBadge != "" {
			badge = rmBadge
			if active || isGoal {
				badgeSt = a.styles.Accent
			} else {
				badgeSt = a.styles.Warning
			}
		}
	} else if rmBadge, _, _ := formatRunModeBadge(snap); rmBadge != "" && !strings.Contains(badge, "perm(") {
		badge = rmBadge + " · " + badge
	}

	inner := a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, true, paneID, a.paneAttentionFor(paneID))
	if inner.W < 6 || inner.H < 4 {
		return
	}

	permH := 0
	var permDetailWrapped []string
	if len(snap.Permissions) > 0 {
		detailLines := 1
		if d := strings.TrimSpace(snap.Permissions[0].Detail); d != "" {
			permDetailWrapped = wrapText(d, max(1, inner.W-3))
			detailLines = min(3, max(1, len(permDetailWrapped)))
		}
		permH = min(3+detailLines, inner.H-3)
	}
	footerH := agentFooterHeight(inner.W, inner.H-permH)
	mentionList := v.mentionsCached()
	extra := 0
	if (snap.Pending > 0 || len(mentionList) > 0 || len(v.attachments) > 0) && inner.H-permH-footerH >= 6 {
		extra = 1
	}
	inputW := max(1, inner.W-4)
	inputLines, curLineIdx, curCol := v.wrapComposerCached(inputW)
	// Grow with wrapped lines, keeping padding and room for the transcript.
	const maxInputRows = 15
	available := inner.H - permH - extra - footerH
	inputH := 1
	if available >= 3 {
		inputH = 2 + min(maxInputRows, len(inputLines), max(1, available-4))
	}
	composerH := inputH + footerH + extra
	planH := 0
	if len(snap.Plan) > 0 && inner.H-permH-composerH >= 6 {
		allDone := true
		for _, pe := range snap.Plan {
			if pe.Status != "completed" {
				allDone = false
				break
			}
		}
		if allDone {
			planH = 1
		} else {
			planH = min(6, len(snap.Plan)+1, inner.H-permH-composerH-4)
		}
	}
	transcriptH := max(0, inner.H-composerH-permH-planH)
	y := inner.Y
	if transcriptH > 0 {
		c.drawAgentTranscript(core.Rect{X: inner.X, Y: y, W: inner.W, H: transcriptH}, snap, v, ag)
	} else {
		v.transcriptRect = core.Rect{}
		v.transcriptLines = v.transcriptLines[:0]
	}
	y += transcriptH
	if planH > 0 {
		c.drawPlanStrip(core.Rect{X: inner.X, Y: y, W: inner.W, H: planH}, snap)
		y += planH
	}
	// 3. Optional Inline Permission Approval Card
	if permH > 0 {
		c.drawInlinePermission(core.Rect{X: inner.X, Y: y, W: inner.W, H: permH}, ag, snap.Permissions[0], len(snap.Permissions), permDetailWrapped)
		y += permH
	}

	// 4. Composer at bottom
	compRect := core.Rect{X: inner.X, Y: y, W: inner.W, H: composerH}
	c.drawAgentComposerPrepared(compRect, paneID, ag, snap, v, focused && a.focus == FocusAgentInput, extra, footerH, mentionList, inputLines, curLineIdx, curCol)

	// 5. Optional History Search (Ctrl+R), Slash/@File Autocomplete, or Collapsed Paste Preview hovering above Composer
	if focused && a.focus == FocusAgentInput && v.histSearchActive {
		v.pastePreviewRect = core.Rect{}
		a.composerCtrl.drawAgentHistorySearch(compRect, ws, v)
	} else if focused && a.focus == FocusAgentInput && v.acMode != "" && len(v.acItems) > 0 {
		v.pastePreviewRect = core.Rect{}
		c.drawAgentAutocomplete(compRect, v)
	} else {
		v.acRect = core.Rect{}
		v.histSearchRect = core.Rect{}
		if ch := v.activePastePreview(focused && a.focus == FocusAgentInput); ch != nil {
			a.composerCtrl.drawAgentPastePreview(inner.Y, compRect, v, ch, func() {
				v.cachedWrapValid = false
				c.refreshAgentAutocomplete(ws, v)
			})
		} else {
			v.pastePreviewRect = core.Rect{}
		}
	}
}

func (c *agentController) drawPlanStrip(r core.Rect, snap core.AgentSnapshot) {
	a := c.a
	if r.H <= 0 || r.W <= 0 || len(snap.Plan) == 0 {
		return
	}
	a.fill(r, a.styles.Surface)
	done, current, firstPending := 0, -1, -1
	for i, pe := range snap.Plan {
		switch pe.Status {
		case "completed":
			done++
		case "in_progress":
			current = i
		default:
			if firstPending < 0 {
				firstPending = i
			}
		}
	}
	if current < 0 {
		if firstPending >= 0 {
			current = firstPending
		} else {
			current = 0
		}
	}
	if done == len(snap.Plan) {
		mark := "✓"
		if a.ascii {
			mark = "x"
		}
		if r.W > 2 {
			hdr := fmt.Sprintf("%s Progress  %d/%d completed", mark, done, len(snap.Plan))
			a.put(r.X+1, r.Y, r.W-2, a.fit(hdr, r.W-2), a.styles.Surface.Foreground(a.palette.Success).Bold(true))
		}
		return
	}
	if r.W > 2 {
		hdr := fmt.Sprintf("Progress   %d/%d", done, len(snap.Plan))
		a.put(r.X+1, r.Y, r.W-2, a.fit(hdr, r.W-2), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	}
	if r.H <= 1 {
		return
	}
	visible := r.H - 1
	start := max(0, current-visible+1)
	if maxStart := max(0, len(snap.Plan)-visible); start > maxStart {
		start = maxStart
	}
	row := r.Y + 1
	for _, pe := range snap.Plan[start:] {
		if row >= r.Y+r.H {
			break
		}
		mark := "○"
		if a.ascii {
			mark = "-"
		}
		markSt := a.styles.Surface.Foreground(a.palette.Muted)
		textSt := markSt
		switch pe.Status {
		case "completed":
			mark = "✓"
			if a.ascii {
				mark = "x"
			}
			markSt = a.styles.Surface.Foreground(a.palette.Success).Bold(true)
			textSt = a.styles.Surface.Foreground(a.palette.Success)
		case "in_progress":
			if snap.TurnActive {
				mark = spinnerGlyph(a.animFrame, a.ascii)
			} else if a.ascii {
				mark = ">"
			} else {
				mark = "▸"
			}
			markSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
			textSt = markSt
		}
		prefix := " " + mark + " "
		pw := displayWidth(prefix)
		if r.W > 1 {
			a.put(r.X, row, min(r.W-1, pw), prefix, markSt)
			if remW := r.W - 1 - pw; remW > 0 {
				content := strings.Join(strings.Fields(pe.Content), " ")
				a.put(r.X+pw, row, remW, a.fit(content, remW), textSt)
			}
		}
		row++
	}
}

func (c *agentController) drawInlinePermission(r core.Rect, ag AgentPanePort, perm *core.PendingPermission, totalPerms int, wrappedDetail []string) {
	a := c.a
	a.fill(r, a.styles.Raised)
	detSt := a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	if a.palette.NoColor {
		detSt = a.styles.Raised.Reverse(true)
	}
	permCopy := perm
	if r.H < 4 {
		oneLineTitle := strings.Join(strings.Fields(perm.Title), " ")
		detLabel := " [d] Details "
		detW := displayWidth(detLabel)
		if r.W >= detW+10 {
			a.put(r.X, r.Y, r.W-detW-1, a.fit(oneLineTitle, r.W-detW-1), a.styles.Raised.Foreground(a.palette.Warning))
			detX := r.X + r.W - detW
			a.drawPill(detX, r.Y, detLabel, detSt)
			a.registerClick(core.Rect{X: detX, Y: r.Y, W: detW, H: 1}, func() {
				c.openPermissionDetailsModal(ag, permCopy)
			})
		} else {
			a.put(r.X, r.Y, r.W, a.fit(oneLineTitle, r.W), a.styles.Raised.Foreground(a.palette.Warning))
		}
		return
	}
	g := a.glyphs()
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), a.styles.Warning)
	countSuffix := ""
	if totalPerms > 1 {
		countSuffix = fmt.Sprintf(" (1/%d)", totalPerms)
	}
	detLabel := " [d] Details "
	if r.W < 36 {
		detLabel = " [d] "
	}
	detW := displayWidth(detLabel)
	showDetails := r.W >= detW+12
	hdrMaxW := max(0, r.W-2)
	if showDetails {
		hdrMaxW = max(0, r.W-2-detW-1)
	}
	oneLineTitle := strings.Join(strings.Fields(perm.Title), " ")
	hdr := " " + a.warnGlyph() + " Permission Required" + countSuffix + ": " + oneLineTitle
	a.put(r.X+1, r.Y+1, hdrMaxW, a.fit(hdr, hdrMaxW), a.styles.Raised.Foreground(a.palette.Warning).Bold(true))
	if showDetails {
		detX := r.X + r.W - 1 - detW
		a.drawPill(detX, r.Y+1, detLabel, detSt)
		a.registerClick(core.Rect{X: detX, Y: r.Y + 1, W: detW, H: 1}, func() {
			c.openPermissionDetailsModal(ag, permCopy)
		})
	}
	detailRows := max(1, r.H-3)
	if perm.Detail != "" {
		wrapped := wrappedDetail
		if wrapped == nil {
			wrapped = wrapText(strings.TrimSpace(perm.Detail), max(1, r.W-3))
		}
		shownRows := min(detailRows, len(wrapped))
		for i := 0; i < shownRows; i++ {
			line := wrapped[i]
			if i == detailRows-1 && len(wrapped) > detailRows {
				line = a.fit(line+a.ellipsis(), max(1, r.W-3))
			}
			a.put(r.X+2, r.Y+2+i, max(0, r.W-3), line, a.styles.Raised.Foreground(a.palette.Muted))
		}
		if shownRows > 0 && r.W > 3 {
			a.registerClick(core.Rect{X: r.X + 2, Y: r.Y + 2, W: r.W - 3, H: shownRows}, func() {
				c.openPermissionDetailsModal(ag, permCopy)
			})
		}
	}

	// Clickable action buttons on last row of permission card
	bx := r.X + 2
	by := r.Y + r.H - 1
	for _, btn := range []struct {
		label    string
		decision string
		st       tcell.Style
	}{
		{" [a/Alt+Y] Allow ", "allow_once", a.styles.AccentPill},
		{" [A] Always ", "allow_always", a.styles.Raised.Foreground(a.palette.Success).Bold(true)},
		{" [r/Alt+R] Reject ", "reject", a.styles.Raised.Foreground(a.palette.Danger).Bold(true)},
		{" [Esc] Cancel ", "cancel", a.styles.Raised.Foreground(a.palette.Muted)},
	} {
		if btn.decision == "allow_always" && !perm.CanAlways() {
			continue
		}
		w := displayWidth(btn.label)
		if bx+w < r.X+r.W {
			a.drawPill(bx, by, btn.label, btn.st)
			pid := perm.ID
			dec := btn.decision
			a.registerClick(core.Rect{X: bx, Y: by, W: w, H: 1}, func() {
				c.resolvePermissionWithToast(ag, pid, dec)
			})
			bx += w + 1
		}
	}
}

func formatPermissionDetails(perm *core.PendingPermission) (modalTitle string, lines []string, copyText, copyLabel string) {
	modalTitle = "Permission Details"
	if perm == nil {
		return modalTitle, nil, "", ""
	}
	raw := strings.TrimSpace(perm.FullDetail)
	if raw == "" {
		raw = strings.TrimSpace(perm.Detail)
	}
	if raw != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(raw), &obj) == nil && obj != nil {
			if cmd, ok := obj["command"].(string); ok && strings.TrimSpace(cmd) != "" {
				modalTitle = "Command Approval Details"
				copyText = cmd
				copyLabel = "command"
				riskStr := strings.TrimSpace(perm.Risk)
				if s, ok := obj["risk"].(string); ok && strings.TrimSpace(s) != "" {
					riskStr = strings.TrimSpace(s)
				}
				reasonStr := ""
				if s, ok := obj["reason"].(string); ok {
					reasonStr = strings.TrimSpace(s)
				}
				if riskStr != "" || reasonStr != "" {
					rl := "Risk: "
					if riskStr != "" {
						rl += strings.ToUpper(riskStr)
					}
					if reasonStr != "" {
						if riskStr != "" {
							rl += " — "
						}
						rl += reasonStr
					}
					lines = append(lines, rl)
				}
				if cwd, ok := obj["cwd"].(string); ok && strings.TrimSpace(cwd) != "" {
					lines = append(lines, "CWD: "+strings.TrimSpace(cwd))
				}
				if len(lines) > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, "Command:")
				cmdLines := strings.Split(strings.ReplaceAll(cmd, "\r\n", "\n"), "\n")
				lines = append(lines, cmdLines...)
				return modalTitle, lines, copyText, copyLabel
			}
			// Structured non-command JSON payload (e.g. MCP tool or PreToolUse hook).
			if perm.Title != "" {
				lines = append(lines, "Title: "+perm.Title)
			}
			if perm.ToolName != "" {
				lines = append(lines, "Tool: "+perm.ToolName)
			}
			var pretty bytes.Buffer
			if json.Indent(&pretty, []byte(raw), "", "  ") == nil {
				if len(lines) > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, "Payload:")
				lines = append(lines, strings.Split(pretty.String(), "\n")...)
				return modalTitle, lines, pretty.String(), "payload"
			}
		}
	}
	if perm.Title != "" {
		lines = append(lines, "Title: "+perm.Title)
	}
	if perm.ToolName != "" {
		lines = append(lines, "Tool: "+perm.ToolName)
	}
	if raw != "" {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		if perm.ToolName == "execute" {
			lines = append(lines, "Command:")
		} else {
			lines = append(lines, "Payload:")
		}
		lines = append(lines, strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")...)
		copyText = raw
		copyLabel = "details"
	} else if perm.Title != "" {
		copyText = perm.Title
		copyLabel = "details"
	}
	return modalTitle, lines, copyText, copyLabel
}
