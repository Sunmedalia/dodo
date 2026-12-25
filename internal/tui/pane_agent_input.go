package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (c *agentController) handleAgentKey(e *tcell.EventKey, name string) {
	a := c.a
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	ag := paneAgentPort(p)
	if p == nil || ag == nil {
		return
	}
	v := a.agentView(vs.ActivePaneID)
	ks := ag.KeyState()
	if !ks.HasItems && len(ks.Permissions) == 0 && !ks.TurnActive && len(v.input) == 0 && len(v.attachments) == 0 && a.welcomeKey(v, ks.Model, name) {
		return
	}

	// Always-available modifier shortcuts for pending permissions (bypass grace window & work with draft text).
	if len(ks.Permissions) > 0 {
		switch name {
		case "alt+y":
			c.resolvePermissionWithToast(ag, ks.Permissions[0].ID, "allow_once")
			return
		case "alt+shift+y":
			c.resolvePermissionWithToast(ag, ks.Permissions[0].ID, "allow_always")
			return
		case "alt+r":
			c.resolvePermissionWithToast(ag, ks.Permissions[0].ID, "reject")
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
			if ks.TurnActive {
				v.lastEscAt = time.Time{}
				ag.Cancel()
				a.Toast("Cancelled agent turn")
				return
			}
			now := time.Now()
			if !v.lastEscAt.IsZero() && now.Sub(v.lastEscAt) <= doubleEscWindow {
				v.lastEscAt = time.Time{}
				a.focus = FocusAgentInput
				a.modalCtrl.openRewindModal(ag)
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
			v.toggle(ag, v.selected)
		case "[", "]":
			v.selectBlock(name)
		case "{", "}":
			v.selectCopyTarget(name)
		case "y":
			c.yankAgentSelection(ag.Snapshot(), v, e.Str() == "Y")
		case "shift+y":
			c.yankAgentSelection(ag.Snapshot(), v, true)
		case "ctrl+o":
			if !ag.ToggleLatestThinking() {
				a.Toast("No thinking or tool blocks to toggle")
			}
		case "t":
			expanded, count := ag.ToggleAllThinking()
			if count == 0 {
				a.Toast("No thinking blocks in this conversation")
			} else if expanded {
				a.Toast(fmt.Sprintf("Expanded %d thinking block(s)", count))
			} else {
				a.Toast(fmt.Sprintf("Collapsed %d thinking block(s)", count))
			}
		case "ctrl+c":
			ag.Cancel()
		}
		return
	}

	// Inline reverse history search mode (Ctrl+R)
	if v.histSearchActive {
		switch name {
		case "escape":
			v.lastEscAt = time.Time{}
			a.composerCtrl.cancelHistorySearch(v)
			return
		case "enter", "tab":
			a.composerCtrl.acceptHistorySearch(ws, v)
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
				a.composerCtrl.refreshHistorySearch(ws, v)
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
			c.acceptAgentAutocomplete(v)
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
	if len(ks.Permissions) > 0 && len(v.input) == 0 && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		perm := ks.Permissions[0]
		inGrace := !perm.CreatedAt.IsZero() && time.Since(perm.CreatedAt) < permGraceWindow
		switch e.Str() {
		case "a":
			if inGrace {
				a.Toast("Permission just appeared — press again or Alt+Y/R")
				return
			}
			c.resolvePermissionWithToast(ag, perm.ID, "allow_once")
			return
		case "A":
			if inGrace {
				a.Toast("Permission just appeared — press again or Alt+Shift+Y")
				return
			}
			c.resolvePermissionWithToast(ag, perm.ID, "allow_always")
			return
		case "r":
			if inGrace {
				a.Toast("Permission just appeared — press again or Alt+Y/R")
				return
			}
			c.resolvePermissionWithToast(ag, perm.ID, "reject")
			return
		case "d":
			c.openPermissionDetailsModal(ag, perm)
			return
		}
		if name == "escape" {
			v.lastEscAt = time.Time{}
			if inGrace {
				a.Toast("Permission just appeared — press Esc again to cancel")
				return
			}
			c.resolvePermissionWithToast(ag, perm.ID, "cancel")
			return
		}
	}

	switch name {
	case "escape":
		if ks.TurnActive {
			v.lastEscAt = time.Time{}
			ag.Cancel()
			a.Toast("Cancelled agent turn")
		} else {
			now := time.Now()
			if !v.lastEscAt.IsZero() && now.Sub(v.lastEscAt) <= doubleEscWindow {
				v.lastEscAt = time.Time{}
				a.modalCtrl.openRewindModal(ag)
				return
			}
			v.lastEscAt = now
			a.focus = FocusAgentLog
		}
	case "ctrl+o":
		if !ag.ToggleLatestThinking() {
			a.Toast("No thinking or tool blocks to toggle")
		}
	case "ctrl+r":
		v.inputScrollManual = false
		a.composerCtrl.startHistorySearch(ws, v)
	case "ctrl+z", "ctrl+_":
		v.inputScrollManual = false
		if v.undo() {
			c.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+y", "ctrl+shift+z":
		v.inputScrollManual = false
		if v.redo() {
			c.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+v":
		v.inputScrollManual = false
		a.composerCtrl.pasteClipboardToComposer(ws, p, v)
	case "alt+e":
		if ch := a.composerCtrl.activePasteEditorChunk(&v.composerBuffer); ch != nil {
			a.composerCtrl.openPasteChunkEditor(&v.composerBuffer, ch.ID, FocusAgentInput, -1, func() {
				v.cachedWrapValid = false
				c.refreshAgentAutocomplete(ws, v)
			})
		}
	case "ctrl+c":
		if ks.TurnActive {
			ag.Cancel()
			a.Toast("Cancelled agent turn")
		} else if len(v.input) > 0 || len(v.attachments) > 0 || len(v.pastedChunks) > 0 {
			v.recordUndo(editKindOther)
			v.clearDraft()
			v.clearAttachments()
			v.acMode = ""
			v.acItems = nil
			v.acMatches = nil
			v.acRect = core.Rect{}
		}
	case "tab":
		c.changeMode(ag, "")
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
		if ks.TurnActive && ks.IsNative {
			c.submitAgentInput(ws, p, v, true)
		}
	case "enter":
		c.submitAgentInput(ws, p, v, false)
	case "backspace":
		v.inputScrollManual = false
		if v.deletePastedTokenBackward() {
			v.histIdx = -1
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
			return
		}
		if v.cursor > 0 {
			v.recordUndo(editKindDeleteChar)
			prev := prevGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:prev], v.input[v.cursor:]...)
			v.cursor = prev
			v.histIdx = -1
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
		}
	case "delete", "ctrl+d":
		v.inputScrollManual = false
		if v.deletePastedTokenForward() {
			v.histIdx = -1
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
			return
		}
		if v.cursor < len(v.input) {
			v.recordUndo(editKindDeleteChar)
			next := nextGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:v.cursor], v.input[next:]...)
			v.histIdx = -1
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
		}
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
				c.refreshAgentAutocomplete(ws, v)
			}
		}
	case "left":
		v.inputScrollManual = false
		if v.cursor > 0 {
			v.cursor = prevGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
		}
	case "right":
		v.inputScrollManual = false
		if v.cursor < len(v.input) {
			v.cursor = nextGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+left", "alt+b":
		if v.cursor > 0 {
			v.cursor = prevWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
		}
	case "ctrl+right", "alt+f":
		if v.cursor < len(v.input) {
			v.cursor = nextWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			c.refreshAgentAutocomplete(ws, v)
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
		c.refreshAgentAutocomplete(ws, v)
	case "end", "ctrl+e":
		v.inputScrollManual = false
		lineEnd := composerLineEnd(v.input, v.cursor)
		if v.cursor == lineEnd {
			v.cursor = len(v.input)
		} else {
			v.cursor = lineEnd
		}
		v.desiredCol = -1
		c.refreshAgentAutocomplete(ws, v)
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
			c.refreshAgentAutocomplete(ws, v)
		}
	case "up":
		v.inputScrollManual = false
		if moveComposerCursorLine(v, -1) {
			c.refreshAgentAutocomplete(ws, v)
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
			c.refreshAgentAutocomplete(ws, v)
		}
	case "down":
		v.inputScrollManual = false
		if moveComposerCursorLine(v, 1) {
			c.refreshAgentAutocomplete(ws, v)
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
			c.refreshAgentAutocomplete(ws, v)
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
			c.refreshAgentAutocomplete(ws, v)
		}
	}
}

func (ctrl *agentController) refreshAgentAutocomplete(ws *core.Workspace, v *agentPaneView) {
	a := ctrl.a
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
		if ag := paneAgentPort(a.currentPane()); ag != nil {
			for _, hc := range ag.AvailableSlashCommands() {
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
			var allFiles []string
			if fc := workspaceFilesPort(ws); fc != nil {
				allFiles = fc.AllFiles()
			}
			wsRoot := workspaceRootOf(a, ws)
			for _, f := range allFiles {
				boost := a.fileMRUBoost(wsRoot, f)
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
