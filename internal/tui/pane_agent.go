package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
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
	{"/mode", "Select or set mode: auto | plan | ask | review | bypass"},
	{"/bypass", "Switch to Bypass mode (skip confirmation prompts in workspace)"},
	{"/effort", "Set reasoning effort (off / low / medium / high / max)"},
	{"/thinking", "Set thinking display (stream_collapse / expanded / collapsed / hidden)"},
	{"/settings", "Open Settings pane (general, model, safety, hooks, MCP, skills & theme)"},
	{"/config", "Alias for /settings"},
	{"/hooks", "Open Settings → Agent Hooks (external harnesses & lifecycle hooks)"},
	{"/inbox", "Open shared Agent Inbox (or /inbox [@agent] <msg> to send)"},
	{"/model", "Select LLM provider & model"},
	{"/apikey", "Configure LLM provider API key (0600 secrets)"},
	{"/resume", "Browse and resume saved Native Agent sessions (/resume [id|latest])"},
	{"/sessions", "Alias for /resume — browse saved Native Agent sessions"},
	{"/worktree", "Create an isolated Git Worktree workspace"},
	{"/theme", "Switch color theme (dodo / dodo-paper / community)"},
	{"/rewind", "Rewind to a turn or checkpoint (or press Esc twice)"},
	{"/compact", "Compact conversation context (/compact [focus])"},
	{"/clear", "Clear conversation and start fresh session"},
	{"/help", "Show unified keyboard shortcuts"},
}

type agentPaneView struct {
	cache                 map[string]cachedBlock
	cacheWidth            int
	cachePalette          Palette
	cacheASCII            bool
	cacheTimestamps       bool
	cacheThinking         string
	selected              string
	blocks                []string
	copyTargets           []string
	visibleAssistantID    string
	visibleCodeID         string
	expanded              map[string]bool
	lastTotal             int
	lastViewportH         int
	lastStart             int
	transcriptRect        core.Rect
	transcriptLines       []string
	blockRows             map[string]int
	anchorBlockID         string
	anchorScreenY         int
	jump                  bool
	input                 []rune
	cursor                int
	composerWidth         int
	desiredCol            int // sticky display column across consecutive visual-line Up/Down (-1 = unset)
	inputScroll           int // top visible visual line of composer input
	inputScrollManual     bool
	composerRect          core.Rect
	inputAreaRect         core.Rect
	history               []string
	histIdx               int
	histDraft             string
	histDraftPastedChunks []pastedTextChunk
	histDraftSaved        bool
	undoStack             []composerUndoEntry
	redoStack             []composerUndoEntry
	attachments           []composerAttachment
	scrollLines           int       // lines scrolled up from bottom (0 = pinned to bottom)
	lastEscAt             time.Time // double-Esc detector for interactive rewind picker

	// Collapsible long pasted text tokens `[Pasted text #N +M lines]` & upward preview popover
	pastedChunks            []pastedTextChunk
	nextPasteID             int
	pastePreviewID          int
	pastePreviewHoverID     int
	pastePreviewDismissedID int
	pastePreviewScroll      int
	pastePreviewRect        core.Rect
	pasteTokenHitboxes      []pasteTokenHit

	// Inline reverse history search state (Ctrl+R)
	histSearchActive      bool
	histSearchInput       TextInput
	histSearchHits        []histSearchHit
	histSearchIdx         int
	histSearchDraft       string
	histSearchDraftCursor int
	histSearchRect        core.Rect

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
	snapAgent        *core.AgentController
	snapRev          uint64
	snapValid        bool
	cachedSnap       core.AgentSnapshot
	cachedInputText  string
	cachedMentions   []string
	cachedWrapWidth  int
	cachedWrapCursor int
	cachedWrapLines  []string
	cachedCurRow     int
	cachedCurCol     int
	cachedWrapValid  bool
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

func (v *agentPaneView) agentSnapshot(ag *core.AgentController) core.AgentSnapshot {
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
	return &agentPaneView{histIdx: -1, desiredCol: -1}
}

func (v *agentPaneView) scrollBy(delta int) {
	v.scrollLines += delta
	if v.scrollLines < 0 {
		v.scrollLines = 0
	}
}

func (v *agentPaneView) insertText(s string) {
	ins := []rune(s)
	out := make([]rune, 0, len(v.input)+len(ins))
	out = append(out, v.input[:v.cursor]...)
	out = append(out, ins...)
	out = append(out, v.input[v.cursor:]...)
	v.input = out
	v.cursor += len(ins)
	v.inputScrollManual = false
}

func (a *App) drawAgentPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil || p.Agent == nil {
		return
	}
	v := a.agentView(p.ID)
	snap := v.agentSnapshot(p.Agent)
	if snap.Draft != "" {
		if d := p.Agent.TakeDraft(); d != "" {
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
		badge = spinnerGlyph(a.animFrame, a.ascii) + " " + phase
		badgeSt = a.styles.Accent.Bold(true)
	case snap.State == "paused" || snap.State == "cancelled":
		badge = snap.State
		badgeSt = a.styles.Warning
	case snap.State == "completed":
		badge = "done"
		badgeSt = a.styles.Success
		if snap.Verification == "failed" || snap.Verification == "unverified" {
			badge = snap.Verification
			badgeSt = a.styles.Warning
		}
	case snap.State == "error":
		badge = "error"
		badgeSt = a.styles.Danger.Bold(true)
	}

	inner := a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, true, p.ID, a.paneAttentionFor(p.ID))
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
	meters := a.buildUsageMeters(snap)
	footerH := a.composerFooterHeightWithMeters(inner.W, inner.H-permH, snap, meters)
	mentionList := v.mentionsCached()
	extra := 0
	if (snap.Pending > 0 || len(mentionList) > 0 || len(v.attachments) > 0) && inner.H-permH-footerH >= 6 {
		extra = 1
	}
	inputW := max(1, inner.W-4)
	inputLines, curLineIdx, curCol := v.wrapComposerCached(inputW)
	inputH := min(6, max(1, len(inputLines)), max(1, inner.H-permH-extra-footerH-2))
	composerH := inputH + 1 + footerH + extra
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
			planH = min(4, len(snap.Plan)+1, inner.H-permH-composerH-4)
		}
	}
	transcriptH := max(0, inner.H-composerH-permH-planH)
	y := inner.Y
	if transcriptH > 0 {
		a.drawAgentTranscript(core.Rect{X: inner.X, Y: y, W: inner.W, H: transcriptH}, snap, v, p.Agent)
	} else {
		v.transcriptRect = core.Rect{}
		v.transcriptLines = v.transcriptLines[:0]
	}
	y += transcriptH
	if planH > 0 {
		a.drawPlanStrip(core.Rect{X: inner.X, Y: y, W: inner.W, H: planH}, snap)
		y += planH
	}
	// 3. Optional Inline Permission Approval Card
	if permH > 0 {
		a.drawInlinePermission(core.Rect{X: inner.X, Y: y, W: inner.W, H: permH}, p.Agent, snap.Permissions[0], len(snap.Permissions), permDetailWrapped)
		y += permH
	}

	// 4. Multi-line Composer at bottom
	compRect := core.Rect{X: inner.X, Y: y, W: inner.W, H: composerH}
	a.drawAgentComposerPrepared(compRect, p.ID, p.Agent, snap, v, focused && a.focus == FocusAgentInput, extra, footerH, mentionList, inputLines, curLineIdx, curCol, meters)

	// 5. Optional History Search (Ctrl+R), Slash/@File Autocomplete, or Collapsed Paste Preview hovering above Composer
	if focused && a.focus == FocusAgentInput && v.histSearchActive {
		v.pastePreviewRect = core.Rect{}
		a.drawAgentHistorySearch(compRect, ws, v)
	} else if focused && a.focus == FocusAgentInput && v.acMode != "" && len(v.acItems) > 0 {
		v.pastePreviewRect = core.Rect{}
		a.drawAgentAutocomplete(compRect, v)
	} else {
		v.acRect = core.Rect{}
		v.histSearchRect = core.Rect{}
		if ch := v.activePastePreview(focused && a.focus == FocusAgentInput); ch != nil {
			a.drawAgentPastePreview(inner.Y, compRect, v, ch)
		} else {
			v.pastePreviewRect = core.Rect{}
		}
	}
}

func (a *App) drawPlanStrip(r core.Rect, snap core.AgentSnapshot) {
	a.fill(r, a.styles.Surface)
	done, current := 0, 0
	for i, pe := range snap.Plan {
		if pe.Status == "completed" {
			done++
		}
		if pe.Status == "in_progress" {
			current = i
		}
	}
	if done == len(snap.Plan) {
		mark := "✓"
		if a.ascii {
			mark = "x"
		}
		a.put(r.X+1, r.Y, r.W-2, fmt.Sprintf("%s Progress  %d/%d completed", mark, done, len(snap.Plan)), a.styles.Surface.Foreground(a.palette.Success).Bold(true))
		return
	}
	a.put(r.X+1, r.Y, r.W-2, fmt.Sprintf("Progress   %d/%d", done, len(snap.Plan)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	row := r.Y + 1
	for _, pe := range snap.Plan[max(0, current-r.H+2):] {
		if row >= r.Y+r.H {
			break
		}
		mark := "○"
		st := a.styles.Surface.Foreground(a.palette.Muted)
		switch pe.Status {
		case "completed":
			mark = "✓"
			st = a.styles.Surface.Foreground(a.palette.Success)
		case "in_progress":
			mark = "▸"
			st = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
		}
		if a.ascii {
			mark = map[string]string{"✓": "x", "○": "-", "▸": ">"}[mark]
		}
		line := fmt.Sprintf(" %s %s", mark, pe.Content)
		a.put(r.X, row, r.W-1, a.fit(line, r.W-1), st)
		row++
	}
}

func (a *App) drawAgentWelcome(r core.Rect, snap core.AgentSnapshot) {
	if a.modal != nil {
		return
	}
	x := r.X + max(1, (r.W-56)/2)
	y := r.Y + max(0, (r.H-8)/2)
	mark := "◆"
	if a.ascii {
		mark = "*"
	}
	a.put(x, y, r.X+r.W-x, mark+"  dodo", a.styles.Accent.Bold(true))
	if y+1 < r.Y+r.H {
		a.put(x, y+1, r.X+r.W-x, "Start a conversation in this workspace", a.styles.Base.Bold(true))
	}
	for i, row := range [][2]string{
		{"@file", "Attach a file or line range"},
		{"/model", "Choose a provider and model"},
		{"Tab", "Change mode" + a.dotSep() + snap.Mode},
		{"Esc / y", "Scroll transcript & copy reply"},
		{"Ctrl+O", "Toggle latest thinking block"},
		{"Ctrl+K", "Browse commands"},
	} {
		yy := y + 3 + i
		if yy >= r.Y+r.H {
			break
		}
		a.put(x, yy, min(10, r.X+r.W-x), row[0], a.styles.Info)
		a.put(x+11, yy, r.X+r.W-x-12, row[1], a.styles.Muted)
	}
}

func (a *App) drawInlinePermission(r core.Rect, ag *core.AgentController, perm *core.PendingPermission, totalPerms int, wrappedDetail []string) {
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
				a.openPermissionDetailsModal(ag, permCopy)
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
			a.openPermissionDetailsModal(ag, permCopy)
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
				a.openPermissionDetailsModal(ag, permCopy)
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
				a.resolvePermissionWithToast(ag, pid, dec)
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

func (a *App) openPermissionDetailsModal(ag *core.AgentController, perm *core.PendingPermission) {
	if perm == nil {
		return
	}
	title, bodyLines, copyText, copyLabel := formatPermissionDetails(perm)
	pid := perm.ID
	var modal *Modal
	items := []ModalItem{
		{
			Label:  "Allow once",
			Detail: "Approve this request one time",
			Badge:  "a / Alt+Y",
			Action: func() {
				a.resolvePermissionWithToast(ag, pid, "allow_once")
			},
		},
	}
	if perm.CanAlways() {
		items = append(items, ModalItem{
			Label:  "Allow always",
			Detail: "Remember approval for this exact command/tool in this session",
			Badge:  "A",
			Action: func() {
				a.resolvePermissionWithToast(ag, pid, "allow_always")
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "Reject",
		Detail: "Deny execution and return rejection to the agent",
		Badge:  "r / Alt+R",
		Action: func() {
			a.resolvePermissionWithToast(ag, pid, "reject")
		},
	})
	if copyText != "" {
		items = append(items, ModalItem{
			Label:  "Copy full " + copyLabel,
			Detail: "Copy untruncated text to clipboard",
			Badge:  "c",
			Action: func() {
				a.copyToClipboard(copyText, copyLabel)
				// Keep the details modal open so the user can still inspect or approve.
				a.modal = modal
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "Back",
		Detail: "Close details without deciding yet",
		Badge:  "Esc",
		Action: func() {},
	})
	modal = &Modal{
		Title:          title,
		Hint:           "↑↓/Wheel scroll · Tab/Enter action · a Allow · r Reject · c Copy · Esc close",
		BodyLines:      bodyLines,
		ScrollableBody: true,
		Wide:           true,
		NoBack:         true,
		mouseSelect:    true,
		Items:          items,
		OnKey: func(e *tcell.EventKey, name string) bool {
			switch name {
			case "alt+y":
				a.dismissAllModals()
				a.resolvePermissionWithToast(ag, pid, "allow_once")
				return true
			case "alt+shift+y":
				if perm.CanAlways() {
					a.dismissAllModals()
					a.resolvePermissionWithToast(ag, pid, "allow_always")
					return true
				}
			case "alt+r":
				a.dismissAllModals()
				a.resolvePermissionWithToast(ag, pid, "reject")
				return true
			}
			if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
				switch e.Str() {
				case "a":
					a.dismissAllModals()
					a.resolvePermissionWithToast(ag, pid, "allow_once")
					return true
				case "A":
					if perm.CanAlways() {
						a.dismissAllModals()
						a.resolvePermissionWithToast(ag, pid, "allow_always")
						return true
					}
				case "r":
					a.dismissAllModals()
					a.resolvePermissionWithToast(ag, pid, "reject")
					return true
				case "c":
					if copyText != "" {
						a.copyToClipboard(copyText, copyLabel)
						return true
					}
				case "q":
					a.closeModalOrBack()
					return true
				}
			}
			return false
		},
	}
	a.openModal(modal)
}

func anchorPtr(r core.Rect) *core.Rect {
	if r.W <= 0 || r.H <= 0 {
		return nil
	}
	c := r
	return &c
}

func (a *App) drawAgentComposer(r core.Rect, paneID int, ag *core.AgentController, snap core.AgentSnapshot, v *agentPaneView, focused bool, extra, footerH int) {
	inputW := max(1, r.W-4)
	mentionList := v.mentionsCached()
	wrapped, curLineIdx, curCol := v.wrapComposerCached(inputW)
	meters := a.buildUsageMeters(snap)
	a.drawAgentComposerPrepared(r, paneID, ag, snap, v, focused, extra, footerH, mentionList, wrapped, curLineIdx, curCol, meters)
}

func (a *App) drawAgentComposerPrepared(r core.Rect, paneID int, ag *core.AgentController, snap core.AgentSnapshot, v *agentPaneView, focused bool, extra, footerH int, mentionList []string, wrapped []string, curLineIdx, curCol int, meters []usageMeter) {
	if footerH < 1 {
		footerH = 1
	}
	v.composerRect = r
	v.pasteTokenHitboxes = v.pasteTokenHitboxes[:0]
	v.modeRect = core.Rect{}
	v.effortRect = core.Rect{}
	v.modelRect = core.Rect{}
	g := a.glyphs()
	divSt := a.styles.Border
	if focused {
		divSt = a.styles.BorderFocus
	}
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), divSt)

	if extra > 0 {
		x := r.X + 1
		if snap.Pending > 0 {
			x += a.drawPill(x, r.Y+1, a.fit(fmt.Sprintf(" %d queued ", snap.Pending), r.W-2), a.styles.AccentPill) + 1
		}
		if len(snap.Queued) > 0 && x < r.X+r.W-8 {
			width := max(1, r.X+r.W-x-2)
			if len(mentionList) > 0 {
				width /= 2
			}
			x += a.put(x, r.Y+1, width, a.fit(strings.Join(snap.Queued, "   /   "), width), a.styles.Muted) + 1
		}
		closeMark := "×"
		if a.ascii {
			closeMark = "x"
		}
		for _, m := range mentionList {
			if r.X+r.W-x < 6 {
				break
			}
			label := a.fit(" @"+m+" "+closeMark+" ", r.X+r.W-x-1)
			w := a.drawPill(x, r.Y+1, label, a.styles.Selection)
			ref := m
			a.registerClick(core.Rect{X: x, Y: r.Y + 1, W: w, H: 1}, func() { v.removeMention(ref) })
			x += w + 1
		}
		for i, att := range v.attachments {
			if r.X+r.W-x < 6 {
				break
			}
			icon := "📎 "
			if att.IsImage {
				icon = "🖼 "
			}
			if a.ascii {
				icon = "file:"
				if att.IsImage {
					icon = "img:"
				}
			}
			label := a.fit(" "+icon+att.Label+" "+closeMark+" ", r.X+r.W-x-1)
			w := a.drawPill(x, r.Y+1, label, a.styles.Raised.Foreground(a.palette.Accent))
			idx := i
			a.registerClick(core.Rect{X: x, Y: r.Y + 1, W: w, H: 1}, func() { v.removeAttachment(idx) })
			x += w + 1
		}
		r.Y++
		r.H--
	}
	inputAreaH := max(1, r.H-1-footerH)
	v.inputAreaRect = core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: inputAreaH}
	a.fill(v.inputAreaRect, a.styles.Surface)
	inputW := max(1, r.W-4)
	v.composerWidth = inputW
	promptGlyph := "› "
	if a.ascii {
		promptGlyph = "> "
	}
	a.put(r.X+1, r.Y+1, 2, promptGlyph, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))

	// Register composer focus click BEFORE per-token paste hitboxes so
	// clicking `[Pasted text #N ...]` wins reverse hitbox lookup.
	a.registerClick(core.Rect{X: r.X, Y: r.Y + 1, W: max(1, r.W-1), H: inputAreaH}, func() {
		a.focus = FocusAgentInput
	})
	if len(v.input) == 0 {
		v.inputScroll = 0
		v.inputScrollManual = false
		ph := "Ask dodo anything" + a.ellipsis() + "   @ file   / commands"
		if snap.IsNative && snap.TurnActive {
			ph = "Enter to steer   Ctrl+G to queue   Ctrl+C / Esc to stop"
		}
		if len(snap.Permissions) > 0 {
			if snap.Permissions[0].CanAlways() {
				ph = "a / Alt+Y Allow    A / Alt+Shift+Y Always    r / Alt+R Reject    Esc Cancel"
			} else {
				ph = "a / Alt+Y Allow    r / Alt+R Reject    Esc Cancel"
			}
		}
		a.put(r.X+3, r.Y+1, inputW, a.fit(ph, inputW), a.styles.Surface.Foreground(a.palette.Muted))
		if focused && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(r.X+3, r.Y+1)
		}
	} else {
		maxScroll := max(0, len(wrapped)-inputAreaH)
		if !v.inputScrollManual {
			if curLineIdx < v.inputScroll {
				v.inputScroll = curLineIdx
			} else if curLineIdx >= v.inputScroll+inputAreaH {
				v.inputScroll = curLineIdx - inputAreaH + 1
			}
		}
		v.inputScroll = max(0, min(maxScroll, v.inputScroll))
		startRow := v.inputScroll
		for i := 0; i < min(inputAreaH, len(wrapped)-startRow); i++ {
			a.drawComposerLineWithPasteTokens(r.X+3, r.Y+1+i, inputW, wrapped[startRow+i], v)
		}
		if len(wrapped) > inputAreaH {
			a.drawInteractiveScrollbar(r.X+r.W-1, r.Y+1, inputAreaH, len(wrapped), startRow, inputAreaH, func(topOffset int) {
				v.inputScroll = max(0, min(maxScroll, topOffset))
				v.inputScrollManual = true
			})
		}
		if focused && a.screen != nil && a.modal == nil && curLineIdx >= startRow && curLineIdx < startRow+inputAreaH {
			curRow := curLineIdx - startRow
			a.screen.ShowCursor(r.X+3+min(inputW, curCol), r.Y+1+curRow)
		}
	}

	// Interactive footer: single line by default (Mode · Effort · CTX · CACHE · Tokens · Cost · Model).
	// Only splits into 2 lines (footerH >= 2) when horizontal space is too narrow to fit full bars inline.
	showMeters := len(meters) > 0
	metaY := r.Y + r.H - footerH
	fx := r.X + 2
	maxFX := r.X + r.W - 2
	availW := max(0, maxFX-fx)
	caret := " " + a.caretDown()
	focusThisPane := func() {
		if paneID > 0 && a.focusPane(paneID) {
			a.SyncFocusWithActivePane()
		}
	}
	putSeg := func(text string, st tcell.Style, onClick func(core.Rect)) core.Rect {
		if text == "" || fx >= maxFX {
			return core.Rect{}
		}
		avail := maxFX - fx
		drawn := a.fit(text, avail)
		dw := displayWidth(drawn)
		if dw <= 0 {
			return core.Rect{}
		}
		segRect := core.Rect{X: fx, Y: metaY, W: dw, H: 1}
		a.put(fx, metaY, dw, drawn, st)
		if onClick != nil {
			a.registerClick(segRect, func() { onClick(segRect) })
		}
		fx += dw
		return segRect
	}
	wideSep, compactSep := a.wideDotSep(), a.dotSep()
	sepStr := wideSep
	inlineBarW := 10
	if footerH == 1 && showMeters {
		if a.composerSingleLineWidthWithMeters(snap, meters, wideSep, 10) <= availW {
			sepStr = wideSep
			inlineBarW = 10
		} else if a.composerSingleLineWidthWithMeters(snap, meters, compactSep, 10) <= availW {
			sepStr = compactSep
			inlineBarW = 10
		} else {
			sepStr = compactSep
			inlineBarW = 0
			for _, bw := range []int{6, 4} {
				if a.composerSingleLineWidthWithMeters(snap, meters, compactSep, bw) <= availW {
					inlineBarW = bw
					break
				}
			}
		}
	}
	putSep := func() {
		if fx > r.X+2 && fx+displayWidth(sepStr) < maxFX {
			putSeg(sepStr, a.styles.Muted, nil)
		}
	}
	if snap.Mode != "" {
		modeSt := a.styles.Muted
		if snap.Mode == "bypass" {
			modeSt = a.styles.Warning.Bold(true)
		}
		v.modeRect = putSeg(snap.Mode+caret, modeSt, func(rect core.Rect) {
			focusThisPane()
			target := ag
			if target == nil {
				target = a.activeAgent()
			}
			a.openModeDropdown(target, &rect)
		})
	}
	if snap.IsNative {
		effortLbl := snap.ReasoningEffort
		if effortLbl == "" {
			effortLbl = "effort:default"
		} else {
			effortLbl = "effort:" + effortLbl
		}
		putSep()
		st := a.styles.Muted
		if snap.ReasoningEffort != "" && snap.ReasoningEffort != "off" {
			st = a.styles.Info
		}
		v.effortRect = putSeg(effortLbl+caret, st, func(rect core.Rect) {
			focusThisPane()
			a.openEffortDropdown(rect)
		})
	}
	if footerH == 1 && showMeters {
		for _, m := range meters {
			putSep()
			if fx >= maxFX {
				break
			}
			fx = a.drawUsageMeter(fx, metaY, maxFX, inlineBarW, m)
		}
	}
	if n := snap.InputTokens + snap.OutputTokens; n > 0 {
		putSep()
		putSeg(formatCompactTokens(n)+" tok", a.styles.Muted, nil)
	}
	if snap.HasPricing && snap.CostUSD > 0 {
		putSep()
		if snap.CostUSD < 0.0001 {
			putSeg("<$0.0001", a.styles.Muted, nil)
		} else {
			putSeg(fmt.Sprintf("~$%.4f", snap.CostUSD), a.styles.Muted, nil)
		}
	}
	if snap.Model != "" {
		putSep()
		v.modelRect = putSeg(snap.Model+caret, a.styles.Muted, func(rect core.Rect) {
			focusThisPane()
			a.openModelDropdown(rect)
		})
	} else if snap.IsNative {
		putSep()
		v.modelRect = putSeg("Select model"+caret, a.styles.Base.Foreground(a.palette.Warning), func(rect core.Rect) {
			focusThisPane()
			a.openModelDropdown(rect)
		})
	}
	if footerH >= 2 && showMeters {
		a.drawUsageMetersRowWithMeters(r.X+2, r.Y+r.H-1, maxFX, meters)
	}
}

// composerFooterHeight keeps CTX/CACHE inline with effort on one row whenever
// full 10-cell gauges fit horizontally, wrapping to 2 rows only when narrow.
func (a *App) composerFooterHeight(innerW, availH int, snap core.AgentSnapshot) int {
	return a.composerFooterHeightWithMeters(innerW, availH, snap, a.buildUsageMeters(snap))
}

func (a *App) composerFooterHeightWithMeters(innerW, availH int, snap core.AgentSnapshot, meters []usageMeter) int {
	if len(meters) == 0 || availH < 6 {
		return 1
	}
	availW := max(0, innerW-4)
	if a.composerSingleLineWidthWithMeters(snap, meters, a.dotSep(), 10) <= availW {
		return 1
	}
	return 2
}

func (a *App) composerSingleLineWidth(snap core.AgentSnapshot, sep string, barW int) int {
	return a.composerSingleLineWidthWithMeters(snap, a.buildUsageMeters(snap), sep, barW)
}

func (a *App) composerSingleLineWidthWithMeters(snap core.AgentSnapshot, meters []usageMeter, sep string, barW int) int {
	caret := " " + a.caretDown()
	sepW := displayWidth(sep)
	w := 0
	add := func(segW int) {
		if segW <= 0 {
			return
		}
		if w > 0 {
			w += sepW
		}
		w += segW
	}
	if snap.Mode != "" {
		add(displayWidth(snap.Mode + caret))
	}
	if snap.IsNative {
		effortLbl := "effort:default"
		if snap.ReasoningEffort != "" {
			effortLbl = "effort:" + snap.ReasoningEffort
		}
		add(displayWidth(effortLbl + caret))
	}
	for _, m := range meters {
		add(m.displayWidth(barW))
	}
	if n := snap.InputTokens + snap.OutputTokens; n > 0 {
		add(displayWidth(formatCompactTokens(n) + " tok"))
	}
	if snap.HasPricing && snap.CostUSD > 0 {
		if snap.CostUSD < 0.0001 {
			add(displayWidth("<$0.0001"))
		} else {
			add(displayWidth(fmt.Sprintf("~$%.4f", snap.CostUSD)))
		}
	}
	if snap.Model != "" {
		add(displayWidth(snap.Model + caret))
	}
	return w
}

type usageMeter struct {
	label   string
	used    int
	total   int
	hasBar  bool
	labelSt tcell.Style
	fillSt  tcell.Style
	trackSt tcell.Style
	pctSt   tcell.Style
	fracSt  tcell.Style
}

func hasUsageMeters(snap core.AgentSnapshot) bool {
	return snap.ContextWindow > 0 || snap.LastPrompt > 0 || snap.LastCacheRead > 0
}

func formatCompactTokens(n int) string {
	if n <= 0 {
		return "0"
	}
	if n >= 999_500 {
		s := fmt.Sprintf("%.1f", float64(n)/1_000_000)
		return strings.TrimSuffix(s, ".0") + "M"
	}
	if n >= 100_000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	if n >= 1000 {
		s := fmt.Sprintf("%.1f", float64(n)/1000)
		return strings.TrimSuffix(s, ".0") + "k"
	}
	return fmt.Sprintf("%d", n)
}

func usageGaugePercentAndFill(used, total, barW int) (pct, filled int) {
	if used <= 0 || total <= 0 {
		return 0, 0
	}
	pct = (used*100 + total/2) / total
	if used < total && pct >= 100 {
		pct = 99
	} else if pct > 100 {
		pct = 100
	}
	if barW <= 0 {
		return pct, 0
	}
	filled = (used*barW + total/2) / total
	if used < total && filled >= barW {
		filled = barW - 1
	} else if used >= total {
		filled = barW
	}
	return pct, filled
}

func (m usageMeter) displayWidth(barW int) int {
	if !m.hasBar {
		return len(m.label) + 1 + len(formatCompactTokens(m.used))
	}
	pct, _ := usageGaugePercentAndFill(m.used, m.total, barW)
	w := len(m.label) + 1
	if barW > 0 {
		w += barW + 1
	}
	w += len(fmt.Sprintf("%d%%", pct)) + 1 + len(formatCompactTokens(m.used)) + 1 + len(formatCompactTokens(m.total))
	return w
}

func (a *App) buildUsageMeters(snap core.AgentSnapshot) []usageMeter {
	var meters []usageMeter

	// Context window occupancy gauge (CTX ░░░░░░░░░░ 0% 0/1M).
	if snap.ContextWindow > 0 || snap.LastPrompt > 0 {
		ctxMeter := usageMeter{
			label:   "CTX",
			used:    snap.LastPrompt,
			total:   snap.ContextWindow,
			hasBar:  snap.ContextWindow > 0,
			labelSt: a.styles.Muted,
			fillSt:  a.styles.Accent,
			trackSt: a.styles.Muted,
			pctSt:   a.styles.Muted,
			fracSt:  a.styles.Muted,
		}
		if ctxMeter.hasBar && ctxMeter.used > 0 {
			pct, _ := usageGaugePercentAndFill(ctxMeter.used, ctxMeter.total, 10)
			switch {
			case pct >= 90:
				ctxMeter.labelSt = a.styles.Danger.Bold(true)
				ctxMeter.fillSt = a.styles.Danger
				ctxMeter.pctSt = a.styles.Danger.Bold(true)
				ctxMeter.fracSt = a.styles.Danger
			case pct >= 75:
				ctxMeter.labelSt = a.styles.Warning
				ctxMeter.fillSt = a.styles.Warning
				ctxMeter.pctSt = a.styles.Warning
				ctxMeter.fracSt = a.styles.Warning
			default:
				ctxMeter.pctSt = a.styles.Base
			}
		}
		meters = append(meters, ctxMeter)
	}

	// KV prompt cache gauge (CACHE █████████░ 93% 78k/84k).
	cacheMeter := usageMeter{
		label:   "CACHE",
		used:    snap.LastCacheRead,
		total:   snap.LastPrompt,
		hasBar:  true,
		labelSt: a.styles.Muted,
		fillSt:  a.styles.Muted,
		trackSt: a.styles.Muted,
		pctSt:   a.styles.Muted,
		fracSt:  a.styles.Muted,
	}
	if cacheMeter.total > 0 && cacheMeter.used > 0 {
		pct, _ := usageGaugePercentAndFill(cacheMeter.used, cacheMeter.total, 10)
		if pct >= 50 {
			cacheMeter.fillSt = a.styles.Success
			cacheMeter.pctSt = a.styles.Success
		} else {
			cacheMeter.fillSt = a.styles.Info
			cacheMeter.pctSt = a.styles.Info
		}
	}
	meters = append(meters, cacheMeter)

	return meters
}

func (a *App) drawUsageMetersRow(startX, y, maxX int, snap core.AgentSnapshot) {
	a.drawUsageMetersRowWithMeters(startX, y, maxX, a.buildUsageMeters(snap))
}

func (a *App) drawUsageMetersRowWithMeters(startX, y, maxX int, meters []usageMeter) {
	avail := maxX - startX
	if avail <= 0 || len(meters) == 0 {
		return
	}

	wideSep := "  ·  "
	if a.ascii {
		wideSep = "  |  "
	}
	tightSep := "  "

	totalWidth := func(barW int, sep string) int {
		w := 0
		for i, m := range meters {
			if i > 0 {
				w += displayWidth(sep)
			}
			w += m.displayWidth(barW)
		}
		return w
	}

	barW, sep := 0, tightSep
	for _, cand := range []struct {
		barW int
		sep  string
	}{
		{10, wideSep},
		{10, tightSep},
		{6, tightSep},
		{4, tightSep},
		{0, tightSep},
	} {
		if totalWidth(cand.barW, cand.sep) <= avail {
			barW, sep = cand.barW, cand.sep
			break
		}
	}

	x := startX
	for i, m := range meters {
		if i > 0 {
			if x >= maxX {
				break
			}
			x += a.put(x, y, maxX-x, sep, a.styles.Muted)
		}
		x = a.drawUsageMeter(x, y, maxX, barW, m)
	}
}

func (a *App) drawUsageMeter(x, y, maxX, barW int, m usageMeter) int {
	put := func(s string, st tcell.Style) {
		if x >= maxX || s == "" {
			return
		}
		x += a.put(x, y, maxX-x, s, st)
	}
	put(m.label, m.labelSt)
	if !m.hasBar {
		put(" "+formatCompactTokens(m.used), m.fracSt)
		return x
	}
	pct, filled := usageGaugePercentAndFill(m.used, m.total, barW)
	if barW > 0 {
		fillGlyph, emptyGlyph := "█", "░"
		if a.ascii {
			fillGlyph, emptyGlyph = "#", "-"
		}
		put(" ", m.trackSt)
		if filled > 0 {
			put(strings.Repeat(fillGlyph, filled), m.fillSt)
		}
		if rem := barW - filled; rem > 0 {
			put(strings.Repeat(emptyGlyph, rem), m.trackSt)
		}
	}
	put(fmt.Sprintf(" %d%%", pct), m.pctSt)
	put(" "+formatCompactTokens(m.used)+"/"+formatCompactTokens(m.total), m.fracSt)
	return x
}

func (a *App) drawAgentAutocomplete(compRect core.Rect, v *agentPaneView) {
	v.acRect = core.Rect{}
	count := min(6, len(v.acItems), compRect.Y-3)
	if count <= 0 {
		return
	}
	popW := min(compRect.W-2, 58)
	popH := count + 2
	popY := max(1, compRect.Y-popH)
	popR := core.Rect{X: compRect.X + 1, Y: popY, W: popW, H: popH}
	v.acRect = popR
	a.fill(popR, a.styles.Raised)
	inner := a.drawPaneFrame(popR, "Complete ("+v.acMode+")", "", a.styles.Muted, true, 0)
	start := max(0, v.acIdx-count+1)
	for i := 0; i < count; i++ {
		idx := start + i
		st := a.styles.Raised
		if idx == v.acIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, st)
		}
		var hi []int
		if idx < len(v.acMatches) {
			hi = v.acMatches[idx]
		}
		hiSt := st.Foreground(a.palette.Accent).Bold(true)
		a.putHighlighted(inner.X+1, inner.Y+i, max(0, inner.W-2), v.acItems[idx], hi, st, hiSt)
		itemIdx := idx
		a.registerClick(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, func() {
			v.acIdx = itemIdx
			a.acceptAgentAutocomplete(v)
		})
	}
}

func (a *App) handleAgentKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	if p == nil || p.Agent == nil {
		return
	}
	v := a.agentView(p.ID)
	snap := p.Agent.Snapshot()

	// Always-available modifier shortcuts for pending permissions (bypass grace window & work with draft text).
	if len(snap.Permissions) > 0 {
		switch name {
		case "alt+y":
			a.resolvePermissionWithToast(p.Agent, snap.Permissions[0].ID, "allow_once")
			return
		case "alt+shift+y":
			a.resolvePermissionWithToast(p.Agent, snap.Permissions[0].ID, "allow_always")
			return
		case "alt+r":
			a.resolvePermissionWithToast(p.Agent, snap.Permissions[0].ID, "reject")
			return
		}
	}

	// Any non-Escape key cancels the double-Esc window.
	if name != "escape" {
		v.lastEscAt = time.Time{}
	}

	// Scroll mode inside Agent transcript
	if a.focus == FocusAgentLog {
		switch name {
		case "escape":
			if snap.TurnActive {
				v.lastEscAt = time.Time{}
				p.Agent.Cancel()
				a.Toast("Cancelled agent turn")
				return
			}
			now := time.Now()
			if !v.lastEscAt.IsZero() && now.Sub(v.lastEscAt) <= doubleEscWindow {
				v.lastEscAt = time.Time{}
				a.focus = FocusAgentInput
				a.openRewindModal(p.Agent)
				return
			}
			v.lastEscAt = now
			a.focus = FocusAgentInput
		case "i", "enter":
			a.focus = FocusAgentInput
		case "j", "down":
			v.scrollBy(-1)
		case "k", "up":
			v.scrollBy(1)
		case "pagedown", "ctrl+d":
			v.scrollBy(-10)
		case "pageup", "ctrl+u":
			v.scrollBy(10)
		case "g":
			// normalizeKey lowercases runes, so tell g (top) from G (bottom) by the raw string.
			if e.Str() == "G" {
				v.scrollLines = 0
				v.selected = ""
				return
			}
			if v.lastViewportH > 0 && v.lastTotal > v.lastViewportH {
				v.scrollLines = v.lastTotal - v.lastViewportH
			} else {
				v.scrollLines = 999999
			}
		case "shift+g":
			v.scrollLines = 0
			v.selected = ""
		case "space":
			if (v.selected == "" || !v.hasBlock(v.selected)) && len(v.blocks) > 0 {
				v.selected = v.blocks[len(v.blocks)-1]
			}
			v.toggle(p.Agent, v.selected)
		case "[", "]":
			v.selectBlock(name)
		case "{", "}":
			v.selectCopyTarget(name)
		case "y":
			a.yankAgentSelection(snap, v, e.Str() == "Y")
		case "shift+y":
			a.yankAgentSelection(snap, v, true)
		case "ctrl+o":
			if !p.Agent.ToggleLatestThinking() {
				a.Toast("No thinking or tool blocks to toggle")
			}
		case "t":
			expanded, count := p.Agent.ToggleAllThinking()
			if count == 0 {
				a.Toast("No thinking blocks in this conversation")
			} else if expanded {
				a.Toast(fmt.Sprintf("Expanded %d thinking block(s)", count))
			} else {
				a.Toast(fmt.Sprintf("Collapsed %d thinking block(s)", count))
			}
		case "ctrl+c":
			p.Agent.Cancel()
		}
		return
	}

	// Inline reverse history search mode (Ctrl+R)
	if v.histSearchActive {
		switch name {
		case "escape":
			v.lastEscAt = time.Time{}
			a.cancelHistorySearch(v)
			return
		case "enter", "tab":
			a.acceptHistorySearch(ws, v)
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
				a.refreshHistorySearch(ws, v)
			}
			return
		}
	}

	// Autocomplete popup navigation when active
	if v.acMode != "" && len(v.acItems) > 0 {
		switch name {
		case "escape":
			v.lastEscAt = time.Time{}
			v.acMode = ""
			v.acItems = nil
			return
		case "up":
			if v.acIdx > 0 {
				v.acIdx--
			}
			return
		case "down":
			if v.acIdx+1 < len(v.acItems) {
				v.acIdx++
			}
			return
		case "tab", "enter":
			a.acceptAgentAutocomplete(v)
			return
		}
	}

	// Dismiss collapsed paste preview popover on Escape without deleting the pasted content.
	if name == "escape" && ((v.pastePreviewID != 0 && v.pastedChunkByID(v.pastePreviewID) != nil) ||
		(v.pastePreviewHoverID != 0 && v.pastePreviewHoverID != v.pastePreviewDismissedID && v.pastedChunkByID(v.pastePreviewHoverID) != nil)) {
		v.lastEscAt = time.Time{}
		v.dismissPastePreview()
		return
	}

	// Inline permission single-key approval when composer is empty (with 400ms anti-mispress guard).
	if len(snap.Permissions) > 0 && len(v.input) == 0 && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		perm := snap.Permissions[0]
		inGrace := !perm.CreatedAt.IsZero() && time.Since(perm.CreatedAt) < permGraceWindow
		switch e.Str() {
		case "a":
			if inGrace {
				a.Toast("Permission just appeared — press again or Alt+Y/R")
				return
			}
			a.resolvePermissionWithToast(p.Agent, perm.ID, "allow_once")
			return
		case "A":
			if inGrace {
				a.Toast("Permission just appeared — press again or Alt+Shift+Y")
				return
			}
			a.resolvePermissionWithToast(p.Agent, perm.ID, "allow_always")
			return
		case "r":
			if inGrace {
				a.Toast("Permission just appeared — press again or Alt+Y/R")
				return
			}
			a.resolvePermissionWithToast(p.Agent, perm.ID, "reject")
			return
		case "d":
			a.openPermissionDetailsModal(p.Agent, perm)
			return
		}
		if name == "escape" {
			v.lastEscAt = time.Time{}
			if inGrace {
				a.Toast("Permission just appeared — press Esc again to cancel")
				return
			}
			a.resolvePermissionWithToast(p.Agent, perm.ID, "cancel")
			return
		}
	}

	switch name {
	case "escape":
		if snap.TurnActive {
			v.lastEscAt = time.Time{}
			p.Agent.Cancel()
			a.Toast("Cancelled agent turn")
		} else {
			now := time.Now()
			if !v.lastEscAt.IsZero() && now.Sub(v.lastEscAt) <= doubleEscWindow {
				v.lastEscAt = time.Time{}
				a.openRewindModal(p.Agent)
				return
			}
			v.lastEscAt = now
			a.focus = FocusAgentLog
		}
	case "ctrl+o":
		if !p.Agent.ToggleLatestThinking() {
			a.Toast("No thinking or tool blocks to toggle")
		}
	case "ctrl+r":
		v.inputScrollManual = false
		a.startHistorySearch(ws, v)
	case "ctrl+z", "ctrl+_":
		v.inputScrollManual = false
		if v.undo() {
			a.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+y", "ctrl+shift+z":
		v.inputScrollManual = false
		if v.redo() {
			a.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+v":
		v.inputScrollManual = false
		a.pasteClipboardToComposer(ws, p, v)
	case "ctrl+c":
		if snap.TurnActive {
			p.Agent.Cancel()
			a.Toast("Cancelled agent turn")
		} else if len(v.input) > 0 || len(v.attachments) > 0 || len(v.pastedChunks) > 0 {
			v.recordUndo(editKindOther)
			v.input = nil
			v.cursor = 0
			v.clearAttachments()
			v.pastedChunks = nil
			v.pastePreviewID = 0
			v.pastePreviewHoverID = 0
			v.pastePreviewDismissedID = 0
			v.pastePreviewRect = core.Rect{}
			v.pastePreviewScroll = 0
			v.histIdx = -1
			v.histDraftSaved = false
			v.histDraftPastedChunks = nil
			v.desiredCol = -1
			v.acMode = ""
			v.acItems = nil
			v.acMatches = nil
			v.acRect = core.Rect{}
		}
	case "tab":
		a.changeMode(p.Agent, "")
	case "pageup":
		v.scrollBy(8)
	case "pagedown":
		v.scrollBy(-8)
	case "alt+enter", "shift+enter", "ctrl+j":
		v.recordUndo(editKindOther)
		v.insertText("\n")
		v.histIdx = -1
		v.desiredCol = -1
		v.acMode = ""
	case "ctrl+g":
		if snap.TurnActive && snap.IsNative {
			a.submitAgentInput(ws, p, v, true)
		}
	case "enter":
		a.submitAgentInput(ws, p, v, false)
	case "backspace":
		v.inputScrollManual = false
		if v.deletePastedTokenBackward() {
			v.histIdx = -1
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
			return
		}
		if v.cursor > 0 {
			v.recordUndo(editKindDeleteChar)
			prev := prevGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:prev], v.input[v.cursor:]...)
			v.cursor = prev
			v.histIdx = -1
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	case "delete", "ctrl+d":
		v.inputScrollManual = false
		if v.deletePastedTokenForward() {
			v.histIdx = -1
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
			return
		}
		if v.cursor < len(v.input) {
			v.recordUndo(editKindDeleteChar)
			next := nextGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:v.cursor], v.input[next:]...)
			v.histIdx = -1
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+w", "alt+backspace":
		if v.cursor > 0 {
			target := prevWordBoundary(v.input, v.cursor)
			if target < v.cursor {
				v.recordUndo(editKindOther)
				v.input = append(v.input[:target], v.input[v.cursor:]...)
				v.cursor = target
				v.histIdx = -1
				v.desiredCol = -1
				a.refreshAgentAutocomplete(ws, v)
			}
		}
	case "left":
		v.inputScrollManual = false
		if v.cursor > 0 {
			v.cursor = prevGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	case "right":
		v.inputScrollManual = false
		if v.cursor < len(v.input) {
			v.cursor = nextGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+left", "alt+b":
		if v.cursor > 0 {
			v.cursor = prevWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+right":
		if v.cursor < len(v.input) {
			v.cursor = nextWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	case "home", "ctrl+a":
		v.inputScrollManual = false
		lineStart := composerLineStart(v.input, v.cursor)
		if v.cursor == lineStart {
			v.cursor = 0
		} else {
			v.cursor = lineStart
		}
		v.desiredCol = -1
		a.refreshAgentAutocomplete(ws, v)
	case "end", "ctrl+e":
		v.inputScrollManual = false
		lineEnd := composerLineEnd(v.input, v.cursor)
		if v.cursor == lineEnd {
			v.cursor = len(v.input)
		} else {
			v.cursor = lineEnd
		}
		v.desiredCol = -1
		a.refreshAgentAutocomplete(ws, v)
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
			v.histIdx = -1
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	case "up":
		v.inputScrollManual = false
		if moveComposerCursorLine(v, -1) {
			a.refreshAgentAutocomplete(ws, v)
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
			a.refreshAgentAutocomplete(ws, v)
		}
	case "down":
		v.inputScrollManual = false
		if moveComposerCursorLine(v, 1) {
			a.refreshAgentAutocomplete(ws, v)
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
			a.refreshAgentAutocomplete(ws, v)
		}
	default:
		if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			kind := editKindInsertChar
			if s == " " {
				kind = editKindOther
			}
			v.recordUndo(kind)
			v.insertText(s)
			v.histIdx = -1
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
	}
}

func (a *App) refreshAgentAutocomplete(ws *core.Workspace, v *agentPaneView) {
	v.acMode = ""
	v.acItems = nil
	v.acMatches = nil
	v.acIdx = 0
	v.acRect = core.Rect{}
	if v.cursor > len(v.input) {
		v.cursor = len(v.input)
	}
	before := string(v.input[:v.cursor])
	// Slash command completion at start of input (TUI + Harness + Skills + MCP Prompts)
	if strings.HasPrefix(before, "/") && !strings.ContainsAny(before, " \t\n") {
		q := strings.ToLower(before)
		seen := map[string]bool{}
		all := make([]slashCmd, 0, len(builtinSlashCmds)+16)
		for _, c := range builtinSlashCmds {
			seen[strings.ToLower(c.name)] = true
			all = append(all, c)
		}
		if p := a.currentPane(); p != nil && p.Agent != nil {
			for _, hc := range p.Agent.AvailableSlashCommands() {
				key := strings.ToLower(hc.Name)
				if seen[key] {
					continue
				}
				seen[key] = true
				all = append(all, slashCmd{name: hc.Name, desc: hc.Description})
			}
		}
		type scoredCmd struct {
			text    string
			name    string
			score   int
			matches []int
		}
		var scored []scoredCmd
		for _, c := range all {
			res := fuzzyScore(q, c.name, false)
			if !res.matched {
				continue
			}
			sc := res.score
			if strings.HasPrefix(strings.ToLower(c.name), q) {
				sc += 40
			}
			scored = append(scored, scoredCmd{
				text:    fmt.Sprintf("%-13s %s", c.name, c.desc),
				name:    c.name,
				score:   sc,
				matches: res.indices,
			})
		}
		if len(scored) == 1 && strings.EqualFold(scored[0].name, q) {
			return
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		if len(scored) > 24 {
			scored = scored[:24]
		}
		for _, s := range scored {
			v.acItems = append(v.acItems, s.text)
			v.acMatches = append(v.acMatches, s.matches)
		}
		if len(v.acItems) > 0 {
			v.acMode = "/"
			v.acStart = 0
		}
		return
	}
	// @file completion anywhere in input (subsequence fuzzy + MRU ranking)
	if idx := strings.LastIndex(before, "@"); idx == 0 || (idx > 0 && strings.ContainsAny(before[idx-1:idx], " \t\n")) {
		token := before[idx+1:]
		if !strings.ContainsAny(token, " \t\n") {
			type scoredFile struct {
				path    string
				score   int
				matches []int
			}
			var scored []scoredFile
			for _, f := range ws.Files.AllFiles() {
				boost := a.fileMRUBoost(ws.Root, f)
				if token == "" {
					scored = append(scored, scoredFile{path: f, score: boost})
					continue
				}
				if res := fuzzyScore(token, f, true); res.matched {
					scored = append(scored, scoredFile{path: f, score: res.score + boost, matches: res.indices})
				}
			}
			if len(scored) == 1 && scored[0].path == token {
				return
			}
			sort.SliceStable(scored, func(i, j int) bool {
				return scored[i].score > scored[j].score
			})
			if len(scored) > 20 {
				scored = scored[:20]
			}
			for _, s := range scored {
				v.acItems = append(v.acItems, s.path)
				v.acMatches = append(v.acMatches, s.matches)
			}
			if len(v.acItems) > 0 {
				v.acMode = "@"
				v.acStart = len([]rune(before[:idx]))
			}
		}
	}
}

func (a *App) acceptAgentAutocomplete(v *agentPaneView) {
	if v.acIdx < 0 || v.acIdx >= len(v.acItems) {
		v.acMode = ""
		v.acItems = nil
		v.acMatches = nil
		v.acRect = core.Rect{}
		return
	}
	if v.acStart < 0 || v.acStart > v.cursor || v.cursor > len(v.input) {
		v.acMode = ""
		v.acItems = nil
		v.acMatches = nil
		v.acRect = core.Rect{}
		return
	}
	chosen := v.acItems[v.acIdx]
	var replacement string
	if v.acMode == "/" {
		fields := strings.Fields(chosen)
		if len(fields) > 0 {
			replacement = fields[0] + " "
		}
	} else {
		replacement = mentionPath(chosen) + " "
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			a.recordMRUFile(ws.Root, chosen)
		}
	}
	v.recordUndo(editKindOther)
	repRunes := []rune(replacement)
	out := make([]rune, 0, len(v.input)+len(repRunes))
	out = append(out, v.input[:v.acStart]...)
	out = append(out, repRunes...)
	out = append(out, v.input[v.cursor:]...)
	v.input = out
	v.cursor = v.acStart + len(repRunes)
	v.histIdx = -1
	v.desiredCol = -1
	v.acMode = ""
	v.acItems = nil
	v.acMatches = nil
	v.acRect = core.Rect{}
}

func (a *App) submitAgentInput(ws *core.Workspace, p *core.Pane, v *agentPaneView, follow bool) {
	raw := strings.TrimSpace(string(v.input))
	if raw == "" && len(v.attachments) == 0 {
		return
	}
	expandedRaw := strings.TrimSpace(v.expandPastedTokens(raw))
	accepted := true
	defer func() {
		if !accepted {
			return
		}
		if expandedRaw != "" {
			if len(v.history) == 0 || v.history[len(v.history)-1] != expandedRaw {
				v.history = append(v.history, expandedRaw)
			}
			if a.compHistory != nil {
				wsRoot := ""
				if ws != nil {
					wsRoot = ws.Root
				}
				a.compHistory.append(wsRoot, expandedRaw, a.loopRunning.Load())
			}
		}
		v.histIdx = -1
		v.histDraft = ""
		v.histDraftSaved = false
		v.desiredCol = -1
		v.undoStack = nil
		v.redoStack = nil
		v.input = nil
		v.cursor = 0
		v.pastedChunks = nil
		v.histDraftPastedChunks = nil
		v.nextPasteID = 0
		v.pastePreviewID = 0
		v.pastePreviewHoverID = 0
		v.pastePreviewDismissedID = 0
		v.pastePreviewRect = core.Rect{}
		v.pastePreviewScroll = 0
		v.acMode = ""
		v.acItems = nil
		v.acMatches = nil
		v.acRect = core.Rect{}
		v.scrollLines = 0
	}()
	snap := p.Agent.Snapshot()
	// Handle built-in slash commands locally; allow UI-only / live-safe commands even while a turn is running.
	if strings.HasPrefix(raw, "/") {
		fields := strings.Fields(raw)
		cmd := strings.ToLower(fields[0])
		arg := strings.TrimSpace(strings.TrimPrefix(expandedRaw, fields[0]))
		if snap.TurnActive && !isSlashCmdAllowedWhileRunning(cmd) {
			a.Toast("Wait for this turn before running " + cmd)
			accepted = false
			return
		}
		switch cmd {
		case "/clear":
			if err := p.Agent.Clear(); err != nil {
				accepted = false
				a.Toast(err.Error())
				return
			}
			a.Toast("Conversation cleared")
			return
		case "/mode":
			if arg == "" {
				a.openModeDropdown(p.Agent, anchorPtr(v.modeRect))
			} else {
				accepted = a.changeMode(p.Agent, arg)
			}
			return
		case "/bypass":
			accepted = a.changeMode(p.Agent, "bypass")
			return
		case "/effort":
			if arg != "" {
				accepted = a.applyEffortPreference(p.Agent, arg)
			} else {
				a.openEffortPicker(anchorPtr(v.effortRect))
			}
			return
		case "/thinking":
			if arg != "" {
				accepted = a.applyThinkingDisplayPreference(p.Agent, arg)
			} else {
				a.openThinkingDisplayModal()
			}
			return
		case "/config", "/settings":
			a.openConfigPane()
			return
		case "/hooks", "/hook":
			a.openHooksConfigPane()
			return
		case "/inbox":
			if strings.TrimSpace(arg) != "" {
				if !a.postHumanInboxText(arg) {
					accepted = false
				}
			} else {
				a.openInboxPane()
			}
			return
		case "/sessions", "/resume":
			if strings.EqualFold(strings.TrimSpace(arg), "latest") {
				a.resumeLatestSessionAsync(p.Agent)
			} else if arg != "" {
				a.resumeSessionAsync(p.Agent, arg)
			} else {
				a.openSessionsModal()
			}
			return
		case "/model":
			a.openModelPicker(anchorPtr(v.modelRect))
			return
		case "/apikey":
			a.openAPIKeyModal()
			return
		case "/theme":
			a.openThemePickerModal()
			return
		case "/worktree":
			a.openNewWorkspaceModal()
			return
		case "/rewind":
			targetID := strings.TrimSpace(arg)
			ag := p.Agent
			if targetID == "" {
				a.openRewindModal(ag)
				return
			}
			a.spawnBG(func(bgCtx context.Context) {
				msg, err := ag.RewindTo(bgCtx, targetID)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.Toast(err.Error())
					} else {
						a.Toast(msg)
					}
				})
			})
			return
		case "/compact":
			focusArg := arg
			ag := p.Agent
			a.spawnBG(func(bgCtx context.Context) {
				msg, err := ag.CompactWithFocus(bgCtx, focusArg)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.Toast(err.Error())
					} else {
						a.Toast(msg)
					}
				})
			})
			return
		case "/help":
			p.Agent.AppendSystem("Shortcuts: Alt+T Terminal | Alt+D Diff | Alt+F Files (again = hide, kept alive) | Alt+A Agent | Alt+W Close Pane | Alt+N New Workspace | Alt+1..9 Switch Workspace | Alt+Shift+N New Tab | Alt+,/Alt+. Switch Tab | Alt+Shift+W Close Tab | Alt+Z Zoom | Alt+P Permissions | Ctrl+K Command Palette | Ctrl+P Quick Open | Ctrl+Space tmux prefix")
			return
		}
	}

	refs := mentions(expandedRaw)
	savedAttachments := append([]composerAttachment(nil), v.attachments...)
	images, extraFiles := v.takeCoreImageAttachments()
	sendText := expandedRaw
	if len(extraFiles) > 0 {
		var suffix strings.Builder
		for _, fp := range extraFiles {
			suffix.WriteString("\n[Attached file: ")
			suffix.WriteString(fp)
			suffix.WriteString("]")
		}
		sendText += suffix.String()
	}
	var err error
	if snap.TurnActive && snap.IsNative {
		if len(images) > 0 {
			a.Toast("Wait for the current turn to finish before sending images")
			accepted = false
			v.attachments = savedAttachments
			return
		}
		err = p.Agent.Queue(sendText, refs, follow)
	} else {
		err = p.Agent.SendWithAttachments(sendText, refs, images)
	}
	if err != nil {
		accepted = false
		v.attachments = savedAttachments
		a.Toast(err.Error())
		return
	}
	// Clean up any temp files owned by committed attachments.
	for _, att := range savedAttachments {
		if att.TempFile && att.Path != "" {
			_ = os.Remove(att.Path)
		}
	}
}

func (a *App) changeMode(ag *core.AgentController, mode string) bool {
	var err error
	if mode == "" {
		mode, err = ag.CycleMode()
	} else {
		err = ag.SetMode(mode)
	}
	if err != nil {
		a.Toast(err.Error())
		return false
	}
	a.Toast("Mode: " + mode)
	return true
}

var refToken = regexp.MustCompile(`(?:^|\s)@(?:"([^"]+)"([^\s]*)|([^\s"]+))`)

func mentionPath(path string) string {
	if strings.ContainsAny(path, " \t") {
		return "@\"" + path + "\""
	}
	return "@" + path
}

func mentions(text string) []string {
	var out []string
	for _, m := range refToken.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1]+m[2]+m[3])
	}
	return out
}
func (v *agentPaneView) removeMention(ref string) {
	text := string(v.input)
	for _, m := range refToken.FindAllStringIndex(text, -1) {
		token := text[m[0]:m[1]]
		if mentions(token)[0] == ref {
			v.recordUndo(editKindOther)
			start := m[0]
			if start < m[1] && (text[start] == ' ' || text[start] == '\t') {
				start++
			}
			v.input = []rune(text[:start] + text[m[1]:])
			v.cursor = min(len(v.input), len([]rune(text[:start])))
			v.acMode = ""
			v.histIdx = -1
			v.desiredCol = -1
			return
		}
	}
}

func composerLineStart(input []rune, cursor int) int {
	if cursor > len(input) {
		cursor = len(input)
	}
	for i := cursor - 1; i >= 0; i-- {
		if input[i] == '\n' {
			return i + 1
		}
	}
	return 0
}

func composerLineEnd(input []rune, cursor int) int {
	if cursor < 0 {
		cursor = 0
	}
	for i := cursor; i < len(input); i++ {
		if input[i] == '\n' {
			return i
		}
	}
	return len(input)
}

// moveComposerCursorLine moves the cursor up (delta=-1) or down (delta=+1) across
// soft-wrapped visual lines when composerWidth > 0 (or logical '\n' lines when
// unrendered). Returns false on the boundary row so Up/Down falls through to history.
func moveComposerCursorLine(v *agentPaneView, delta int) bool {
	if len(v.input) == 0 {
		return false
	}
	if v.composerWidth > 0 {
		vlines, curRow, curCol := wrapComposerVisualLines(v.input, v.cursor, v.composerWidth)
		if len(vlines) <= 1 {
			return false
		}
		targetRow := curRow + delta
		if targetRow < 0 || targetRow >= len(vlines) {
			return false
		}
		targetCol := v.desiredCol
		if targetCol < 0 {
			targetCol = curCol
			v.desiredCol = curCol
		}
		tl := vlines[targetRow]
		if len(tl.clusters) == 0 {
			v.cursor = tl.startRune
			return true
		}
		bestRune := tl.endRune
		// On a soft-wrapped visual row (no '\n' before next row), tl.endRune equals
		// the next row's startRune; keep the cursor on targetRow at its last cluster.
		if targetRow+1 < len(vlines) && tl.endRune == vlines[targetRow+1].startRune {
			bestRune = tl.clusters[len(tl.clusters)-1].startRune
		}
		for _, cl := range tl.clusters {
			if targetCol <= cl.colStart {
				bestRune = cl.startRune
				break
			}
			if targetCol < cl.colStart+cl.width {
				bestRune = cl.startRune
				break
			}
		}
		v.cursor = snapGraphemeBoundary(v.input, bestRune)
		return true
	}

	// Fallback before first Draw() (composerWidth == 0): logical '\n' lines.
	starts := []int{0}
	for i, r := range v.input {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	if len(starts) <= 1 {
		return false
	}
	lineIdx := 0
	for i, st := range starts {
		if st <= v.cursor {
			lineIdx = i
		} else {
			break
		}
	}
	target := lineIdx + delta
	if target < 0 || target >= len(starts) {
		return false
	}
	col := v.cursor - starts[lineIdx]
	nextStart := starts[target]
	nextEnd := len(v.input)
	if target+1 < len(starts) {
		nextEnd = starts[target+1] - 1 // exclude '\n'
	}
	v.cursor = snapGraphemeBoundary(v.input, min(nextEnd, nextStart+col))
	return true
}

func (a *App) resolvePermissionWithToast(ag *core.AgentController, id, decision string) {
	if ag == nil || id == "" {
		return
	}
	if !ag.ResolvePermission(id, decision) {
		if decision == "allow_always" {
			a.Toast("Only one-time approval is available")
		} else {
			a.Toast("Permission already resolved")
		}
		return
	}
	switch decision {
	case "allow_once":
		a.Toast("Allowed once")
	case "allow_always":
		a.Toast("Allowed always")
	case "reject":
		a.Toast("Rejected")
	case "cancel":
		a.Toast("Permission cancelled")
	}
}

func isSlashCmdAllowedWhileRunning(cmd string) bool {
	switch cmd {
	case "/help", "/theme", "/settings", "/config", "/hooks", "/hook", "/inbox", "/thinking", "/effort", "/apikey", "/worktree":
		return true
	default:
		return false
	}
}

func (a *App) yankAgentSelection(snap core.AgentSnapshot, v *agentPaneView, codeOnly bool) {
	copyCodeByID := func(codeID string) bool {
		if !strings.HasPrefix(codeID, "code:") {
			return false
		}
		rest := strings.TrimPrefix(codeID, "code:")
		colon := strings.LastIndex(rest, ":")
		if colon <= 0 {
			return false
		}
		itemID := rest[:colon]
		idx, err := strconv.Atoi(rest[colon+1:])
		if err != nil || idx < 0 {
			return false
		}
		for _, it := range snap.Items {
			if it.ID != itemID || it.Kind != core.ItemAssistant {
				continue
			}
			blocks := extractAllCodeBlocks(it.Text)
			if idx < len(blocks) && blocks[idx].code != "" {
				lbl := "code block"
				if blocks[idx].lang != "" {
					lbl = blocks[idx].lang + " code block"
				}
				a.copyToClipboard(blocks[idx].code, lbl)
				return true
			}
			break
		}
		return false
	}

	// Direct code-block selection ("code:<itemID>:<idx>"): both y and Y copy that exact block.
	if copyCodeByID(v.selected) {
		return
	}

	selectedAssistantID := strings.TrimPrefix(v.selected, "msg:")
	isSelectedMsg := strings.HasPrefix(v.selected, "msg:")

	if codeOnly {
		// 1. Selected assistant reply -> copy code block from that reply.
		if isSelectedMsg {
			for _, it := range snap.Items {
				if it.ID == selectedAssistantID && it.Kind == core.ItemAssistant {
					if lang, code, ok := extractLastCodeBlock(it.Text); ok && code != "" {
						lbl := "code block"
						if lang != "" {
							lbl = lang + " code block"
						}
						a.copyToClipboard(code, lbl)
						return
					}
					a.Toast("No code block in selected reply")
					return
				}
			}
		}
		// 2. When scrolled up with no explicit selection, prefer the visible code block in viewport.
		if v.selected == "" && v.scrollLines > 0 && copyCodeByID(v.visibleCodeID) {
			return
		}
		// 3. Fallback: latest code block across transcript.
		for i := len(snap.Items) - 1; i >= 0; i-- {
			it := snap.Items[i]
			if it.Kind != core.ItemAssistant {
				continue
			}
			if lang, code, ok := extractLastCodeBlock(it.Text); ok && code != "" {
				lbl := "code block"
				if lang != "" {
					lbl = lang + " code block"
				}
				a.copyToClipboard(code, lbl)
				return
			}
		}
		a.Toast("No code block found to copy")
		return
	}

	if v.selected != "" {
		if isSelectedMsg {
			for _, it := range snap.Items {
				if it.ID == selectedAssistantID && it.Kind == core.ItemAssistant && strings.TrimSpace(it.Text) != "" {
					a.copyToClipboard(strings.TrimSpace(it.Text), "assistant reply")
					return
				}
			}
		} else if strings.HasPrefix(v.selected, "group:") {
			firstID := strings.TrimPrefix(v.selected, "group:")
			thinkMode := a.effectiveThinkingDisplay(snap)
			var lines []string
			for i, it := range snap.Items {
				if it.ID != firstID {
					continue
				}
				end, explores, _, _ := explorationGroupRange(snap.Items, i, thinkMode)
				if explores >= 2 {
					for _, member := range snap.Items[i:end] {
						if !exploration(member) {
							continue
						}
						title := member.Title
						if title == "" {
							title = member.ToolName
						}
						lines = append(lines, title)
					}
				}
				break
			}
			if len(lines) > 0 {
				a.copyToClipboard(strings.Join(lines, "\n"), "explored summary")
				return
			}
		} else {
			for _, it := range snap.Items {
				if it.ID != v.selected {
					continue
				}
				switch it.Kind {
				case core.ItemAssistant:
					if strings.TrimSpace(it.Text) != "" {
						a.copyToClipboard(strings.TrimSpace(it.Text), "assistant reply")
						return
					}
				case core.ItemThinking:
					if strings.TrimSpace(it.Text) != "" {
						a.copyToClipboard(strings.TrimSpace(it.Text), "thinking block")
						return
					}
				case core.ItemToolCall:
					var parts []string
					if it.Title != "" {
						parts = append(parts, it.Title)
					}
					if strings.TrimSpace(it.Args) != "" {
						parts = append(parts, strings.TrimSpace(it.Args))
					}
					if strings.TrimSpace(it.Detail) != "" {
						parts = append(parts, strings.TrimSpace(it.Detail))
					}
					if len(parts) > 0 {
						a.copyToClipboard(strings.Join(parts, "\n"), "tool output")
						return
					}
				}
			}
		}
	}

	// When scrolled up with no explicit selection, prefer the visible assistant reply in viewport.
	if v.scrollLines > 0 && v.visibleAssistantID != "" {
		for _, it := range snap.Items {
			if it.ID == v.visibleAssistantID && it.Kind == core.ItemAssistant && strings.TrimSpace(it.Text) != "" {
				a.copyToClipboard(strings.TrimSpace(it.Text), "assistant reply")
				return
			}
		}
	}

	for i := len(snap.Items) - 1; i >= 0; i-- {
		it := snap.Items[i]
		if it.Kind == core.ItemAssistant && strings.TrimSpace(it.Text) != "" {
			a.copyToClipboard(strings.TrimSpace(it.Text), "assistant reply")
			return
		}
	}
	a.Toast("Nothing to copy yet")
}
