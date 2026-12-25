package tui

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"

	"dodo/internal/core"
)

func (c *agentController) acceptAgentAutocomplete(v *agentPaneView) {
	a := c.a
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
		if ws := a.workspaceQueryPort().ActiveWorkspace(); ws != nil {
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

func (c *agentController) submitAgentInput(ws *core.Workspace, p *core.Pane, v *agentPaneView, follow bool) {
	a := c.a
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
		v.resetAfterSubmit()
		v.histDraft = ""
		v.acMode = ""
		v.acItems = nil
		v.acMatches = nil
		v.acRect = core.Rect{}
		v.scrollLines = 0
	}()
	ag := paneAgentPort(p)
	if ag == nil {
		accepted = false
		return
	}
	snap := ag.Snapshot()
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
			if err := ag.Clear(); err != nil {
				accepted = false
				a.Toast(err.Error())
				return
			}
			a.Toast("Conversation cleared")
			return
		case "/mode":
			if arg == "" {
				a.modalCtrl.openModeDropdown(ag, anchorPtr(v.modeRect))
			} else {
				accepted = c.changeMode(ag, arg)
			}
			return
		case "/bypass":
			accepted = c.changeMode(ag, "bypass")
			return
		case "/effort":
			if arg != "" {
				accepted = a.modalCtrl.applyEffortPreference(ag, arg)
			} else {
				a.modalCtrl.openEffortPicker(anchorPtr(v.effortRect))
			}
			return
		case "/verify":
			if arg != "" {
				accepted = a.modalCtrl.applyVerifyPreference(ag, arg)
			} else {
				a.modalCtrl.openVerifyPolicyModal(ag)
			}
			return
		case "/thinking":
			if arg != "" {
				accepted = a.modalCtrl.applyThinkingDisplayPreference(ag, arg)
			} else {
				a.modalCtrl.openThinkingDisplayModal()
			}
			return
		case "/config", "/settings":
			a.settingsCtrl.openConfigPane()
			return
		case "/hooks", "/hook":
			a.settingsCtrl.openHooksConfigPane()
			return
		case "/inbox":
			if strings.TrimSpace(arg) != "" {
				if !a.modalCtrl.postHumanInboxText(arg) {
					accepted = false
				}
			} else {
				a.inboxCtrl.openInboxPane()
			}
			return
		case "/group":
			a.groupCtrl.openGroupPane()
			return
		case "/goal":
			accepted = a.modalCtrl.handleAgentGoalCmd(ag, arg)
			return
		case "/loop":
			accepted = a.modalCtrl.handleAgentLoopCmd(ag, arg)
			return
		case "/sessions", "/resume":
			if strings.EqualFold(strings.TrimSpace(arg), "latest") {
				a.modalCtrl.resumeLatestSessionAsync(ag)
			} else if arg != "" {
				a.modalCtrl.resumeSessionAsync(ag, arg)
			} else {
				a.modalCtrl.openSessionsModal()
			}
			return
		case "/model":
			a.modalCtrl.openModelPicker(anchorPtr(v.modelRect))
			return
		case "/apikey":
			a.modalCtrl.openAPIKeyModal()
			return
		case "/theme":
			a.modalCtrl.openThemePickerModal()
			return
		case "/worktree":
			a.modalCtrl.openNewWorkspaceModal()
			return
		case "/rewind":
			targetID := strings.TrimSpace(arg)
			if targetID == "" {
				a.modalCtrl.openRewindModal(ag)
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
			ag.AppendSystem("Shortcuts: Alt+T Terminal | Alt+D Diff | Alt+F Files (again = hide, kept alive) | Alt+A Agent | Alt+W Close Pane | Alt+N New Workspace | Alt+1..9 Switch Workspace | Alt+Shift+N New Tab | Alt+,/Alt+. Switch Tab | Alt+Shift+W Close Tab | Alt+Z Zoom | Alt+P Permissions | Ctrl+K Command Palette | Ctrl+P Quick Open | Ctrl+Space tmux prefix")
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
		err = ag.Queue(sendText, refs, follow)
	} else {
		err = ag.SendWithAttachments(sendText, refs, images)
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

func (c *agentController) changeMode(ag AgentPanePort, mode string) bool {
	a := c.a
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
	return v.moveCursorLine(delta)
}

func (c *agentController) resolvePermissionWithToast(ag AgentPanePort, id, decision string) {
	a := c.a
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
	case "/help", "/theme", "/settings", "/config", "/hooks", "/hook", "/inbox", "/thinking", "/effort", "/verify", "/apikey", "/worktree", "/goal", "/loop":
		return true
	default:
		return false
	}
}

func (c *agentController) yankAgentSelection(snap core.AgentSnapshot, v *agentPaneView, codeOnly bool) {
	a := c.a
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
			thinkMode := c.effectiveThinkingDisplay(snap)
			var lines []string
			for i, it := range snap.Items {
				if it.ID != firstID {
					continue
				}
				end, explores, _, _, _, _, _ := explorationGroupRange(snap.Items, i, thinkMode)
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
