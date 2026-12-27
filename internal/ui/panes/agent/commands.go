package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

// Internal asynchronous result messages returned by runtime.Cmd closures.

type agentSnapshotMsg struct {
	snap appport.AgentTranscriptSnapshot
	err  error
}

type agentActionMsg struct {
	op       string
	res      appport.AgentActionResult
	err      error
	fallback string
	mode     string
	model    string
	provider string
	cleared  bool
	queued   bool
}

type approvalResolvedMsg struct {
	permissionID string
	decision     string
	res          appport.ApprovalResult
	err          error
}

type rewindPointsMsg struct {
	points []appport.RewindPointInfo
	err    error
}

type agentSessionsMsg struct {
	sessions []appport.AgentSessionSummary
	err      error
}

type fileTreeMsg struct {
	seq   uint64
	query string
	res   appport.FilesTreeResult
	err   error
}

type takeDraftMsg struct {
	requested string
	draft     string
	err       error
}

func (m *Model) parityPort() appport.AgentParityPort {
	if m == nil || m.agent == nil {
		return nil
	}
	p, _ := m.agent.(appport.AgentParityPort)
	return p
}

// --- Async Command Builders (immutable captures only; race-safe) ---

func ensureCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (m *Model) fetchSnapshotCmd() runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		snap, err := port.AgentSnapshot(ensureCtx(ctx), target)
		return agentSnapshotMsg{snap: snap, err: err}
	}
}

func (m *Model) sendPromptCmd(prompt string, focusPaths []string, attachments []appport.PromptAttachment) runtime.Cmd {
	port := m.agent
	req := appport.PromptRequest{
		Target:      m.paneUID,
		Prompt:      prompt,
		FocusPaths:  slices.Clone(focusPaths),
		Attachments: slices.Clone(attachments),
	}
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		err := port.SendPrompt(ensureCtx(ctx), req)
		return agentActionMsg{op: "send_prompt", err: err}
	}
}

func (m *Model) queuePromptCmd(prompt string, focusPaths []string, followUp bool) runtime.Cmd {
	port := m.agent
	parity := m.parityPort()
	target := m.paneUID
	paths := slices.Clone(focusPaths)
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		var (
			res appport.AgentActionResult
			err error
		)
		if parity != nil {
			res, err = parity.QueuePromptWithFocus(ensureCtx(ctx), target, prompt, paths, followUp)
		} else {
			res, err = port.QueuePrompt(ensureCtx(ctx), target, prompt, followUp)
		}
		return agentActionMsg{
			op:       "queue",
			res:      res,
			err:      err,
			fallback: "Queued",
			queued:   true,
		}
	}
}

func (m *Model) takeDraftCmd() runtime.Cmd {
	parity := m.parityPort()
	target := m.paneUID
	requested := m.depth.draft
	if parity == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		d, err := parity.TakeDraft(ensureCtx(ctx), target)
		return takeDraftMsg{requested: requested, draft: d, err: err}
	}
}

func (m *Model) toggleLatestThinkingCmd(ctx pane.Context) runtime.Cmd {
	// Find latest thinking block; fall back to latest tool block (matching legacy ToggleLatestThinking).
	targetIdx := -1
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i].Kind == "thinking" {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		for i := len(m.items) - 1; i >= 0; i-- {
			if m.items[i].Kind == "tool" {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 {
		m.setNotice("No thinking or tool blocks to toggle", kit.ToneNeutral, ctx)
		return nil
	}
	key := itemKey(targetIdx, m.items[targetIdx])
	if gs, _, grouped := m.exploratoryGroupRunAt(targetIdx); grouped {
		gKey := explorationGroupKey(gs, m.items[gs])
		if !m.expandedItems[gKey] {
			key = gKey
		}
	}
	m.toggleItemExpanded(key)
	parity := m.parityPort()
	if parity == nil {
		return nil
	}
	target := m.paneUID
	return func(bgCtx context.Context) runtime.Msg {
		_, _ = parity.ToggleLatestThinking(ensureCtx(bgCtx), target)
		return nil
	}
}

func (m *Model) cancelAgentCmd() runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.CancelAgent(ensureCtx(ctx), target)
		return agentActionMsg{op: "cancel", res: res, err: err, fallback: "Cancelled turn"}
	}
}

func (m *Model) clearAgentCmd() runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ClearAgent(ensureCtx(ctx), target)
		return agentActionMsg{op: "clear", res: res, err: err, fallback: "Cleared conversation", cleared: true}
	}
}

func (m *Model) compactAgentCmd(focus string) runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.CompactAgent(ensureCtx(ctx), target, focus)
		return agentActionMsg{op: "compact", res: res, err: err, fallback: "Compacted context"}
	}
}

func (m *Model) cycleModeCmd() runtime.Cmd {
	next := "plan"
	switch strings.ToLower(strings.TrimSpace(m.mode)) {
	case "", "auto":
		next = "plan"
	case "plan":
		next = "ask"
	case "ask":
		next = "bypass"
	default:
		next = "auto"
	}
	return m.setModeCmd(next)
}

func (m *Model) setModeCmd(mode string) runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.SetAgentMode(ensureCtx(ctx), target, mode)
		return agentActionMsg{
			op:       "mode",
			res:      res,
			err:      err,
			mode:     mode,
			fallback: "Mode: " + mode,
		}
	}
}

func (m *Model) setModelCmd(providerID, model string) runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.SetAgentModel(ensureCtx(ctx), target, providerID, model)
		return agentActionMsg{
			op:       "model",
			res:      res,
			err:      err,
			provider: providerID,
			model:    model,
			fallback: "Model: " + model,
		}
	}
}

func (m *Model) listRewindPointsCmd() runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		pts, err := port.ListRewindPoints(ensureCtx(ctx), target)
		return rewindPointsMsg{points: pts, err: err}
	}
}

func (m *Model) rewindAgentCmd(checkpointID string) runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.RewindAgent(ensureCtx(ctx), target, checkpointID)
		return agentActionMsg{op: "rewind", res: res, err: err, fallback: "Rewound to " + checkpointID}
	}
}

func (m *Model) listAgentSessionsCmd() runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		sessions, err := port.ListAgentSessions(ensureCtx(ctx), target)
		return agentSessionsMsg{sessions: sessions, err: err}
	}
}

func (m *Model) resumeAgentSessionCmd(sessionID string) runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ResumeAgentSession(ensureCtx(ctx), target, sessionID)
		return agentActionMsg{op: "resume", res: res, err: err, fallback: "Resumed " + sessionID}
	}
}

func (m *Model) resumeLatestSessionCmd() runtime.Cmd {
	port := m.agent
	target := m.paneUID
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		sessions, err := port.ListAgentSessions(ensureCtx(ctx), target)
		if err != nil {
			return agentActionMsg{op: "resume", err: err}
		}
		if len(sessions) == 0 {
			return agentActionMsg{op: "resume", err: fmt.Errorf("no saved sessions to resume")}
		}
		id := sessions[0].ID
		res, err := port.ResumeAgentSession(ensureCtx(ctx), target, id)
		return agentActionMsg{op: "resume", res: res, err: err, fallback: "Resumed " + id}
	}
}

func (m *Model) resolvePermissionCmd(perm appport.PermissionItem, decision string) runtime.Cmd {
	port := m.approvals
	dec := appport.ApprovalDecision{
		Target:       m.paneUID,
		PermissionID: perm.ID,
		Decision:     decision,
	}
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ResolvePermission(ensureCtx(ctx), dec)
		return approvalResolvedMsg{
			permissionID: perm.ID,
			decision:     decision,
			res:          res,
			err:          err,
		}
	}
}

func (m *Model) listFilesTreeCmd(query string, seq uint64) runtime.Cmd {
	port := m.files
	req := appport.FilesTreeRequest{
		WorkspaceID: m.workspaceID,
		Filter:      query,
		Flat:        true,
		Limit:       50,
	}
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ListFilesTree(ensureCtx(ctx), req)
		return fileTreeMsg{seq: seq, query: query, res: res, err: err}
	}
}

// --- Submission & Slash Command Routing ---

func (m *Model) submitComposerText(text string, ctx pane.Context) runtime.Cmd {
	return m.submitComposerTextWithMode(text, false, ctx)
}

func (m *Model) submitComposerTextWithMode(text string, followUp bool, ctx pane.Context) runtime.Cmd {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" && len(m.composer.Attachments) == 0 {
		return nil
	}

	if strings.HasPrefix(trimmed, "/") {
		cmd, accepted := m.executeSlashCommand(trimmed, ctx)
		if accepted {
			m.composer.CommitSubmit()
		}
		return cmd
	}

	m.syncRemovedImageAttachments()
	focusPaths := m.collectFocusPaths(text)
	images := slices.Clone(m.depth.pendingImages)

	if m.agent == nil {
		m.setNotice("Agent port unavailable", kit.ToneError, ctx)
		return nil
	}

	sendText := text
	var extraFiles []string
	for _, att := range m.composer.Attachments {
		if strings.HasPrefix(att, "img#") || strings.HasPrefix(att, "img:") {
			continue
		}
		if filepath.IsAbs(att) {
			extraFiles = append(extraFiles, att)
		}
	}
	if len(extraFiles) > 0 {
		var suffix strings.Builder
		for _, fp := range extraFiles {
			suffix.WriteString("\n[Attached file: ")
			suffix.WriteString(fp)
			suffix.WriteString("]")
		}
		sendText += suffix.String()
	}

	if m.turnActive && m.isNative {
		if len(images) > 0 {
			m.setNotice("Wait for active turn to finish (or Esc/Ctrl+C) before sending image attachments", kit.ToneWarning, ctx)
			return nil
		}
		if trimmed == "" {
			m.setNotice("Add a message to queue with attached files", kit.ToneWarning, ctx)
			return nil
		}
		draftSnap := m.composer.CaptureDraft()
		m.pendingSendDraft = &draftSnap
		m.pendingSendImages = nil
		m.composer.CommitSubmit()
		m.composer.ClearAttachments()
		m.persistPromptHistory(text)
		m.queuedCount++
		if followUp {
			m.setNotice("Queued follow-up", kit.ToneInfo, ctx)
		} else {
			m.setNotice("Steering queued", kit.ToneInfo, ctx)
		}
		return m.queuePromptCmd(sendText, focusPaths, followUp)
	}

	if trimmed == "" && len(images) == 0 {
		m.setNotice("Add a message to send with attached files", kit.ToneWarning, ctx)
		return nil
	}
	draftSnap := m.composer.CaptureDraft()
	m.pendingSendDraft = &draftSnap
	m.pendingSendImages = slices.Clone(images)
	m.depth.pendingImages = nil
	m.composer.CommitSubmit()
	m.composer.ClearAttachments()
	m.persistPromptHistory(text)
	return m.sendPromptCmd(sendText, focusPaths, images)
}

func (m *Model) collectFocusPaths(submittedText string) []string {
	var out []string
	addUnique := func(p string) {
		p = strings.TrimSpace(strings.TrimPrefix(p, "@"))
		if p == "" || strings.HasPrefix(p, "img:") || strings.HasPrefix(p, "img#") || slices.Contains(out, p) {
			return
		}
		out = append(out, p)
	}
	for _, att := range m.composer.Attachments {
		addUnique(att)
	}
	for _, tok := range extractInlineAtPaths(submittedText) {
		addUnique(tok)
	}
	return out
}

func extractInlineAtPaths(text string) []string {
	var out []string
	runes := []rune(text)
	n := len(runes)
	for i := 0; i < n; i++ {
		if runes[i] != '@' {
			continue
		}
		if i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		if i+1 < n && runes[i+1] == '"' {
			j := i + 2
			for j < n && runes[j] != '"' {
				j++
			}
			if j < n && runes[j] == '"' && j > i+2 {
				clean := strings.TrimSpace(string(runes[i+2 : j]))
				end := j
				if j+1 < n && runes[j+1] == ':' {
					k := j + 1
					for k < n && !unicode.IsSpace(runes[k]) {
						k++
					}
					if suffix := strings.TrimRight(string(runes[j+1:k]), ".,;:!?)"); suffix != "" {
						clean += suffix
					}
					end = k - 1
				}
				if clean != "" {
					out = append(out, clean)
				}
				i = end
				continue
			}
		}
		j := i + 1
		for j < n && !unicode.IsSpace(runes[j]) {
			j++
		}
		if j > i+1 {
			clean := strings.TrimRight(string(runes[i+1:j]), ".,;:!?)")
			if clean != "" {
				out = append(out, clean)
			}
		}
		i = j
	}
	return out
}

func (m *Model) executeSlashCommand(line string, ctx pane.Context) (runtime.Cmd, bool) {
	trimmed := strings.TrimSpace(line)
	cmdName := trimmed
	arg := ""
	if idx := strings.IndexFunc(trimmed, unicode.IsSpace); idx >= 0 {
		cmdName = trimmed[:idx]
		arg = strings.TrimSpace(trimmed[idx:])
	}
	cmdName = strings.ToLower(strings.TrimSpace(cmdName))

	if m.agent == nil {
		m.setNotice("Agent port unavailable", kit.ToneError, ctx)
		return nil, false
	}

	if cmd, accepted, handled := m.executeDepthSlash(cmdName, arg, ctx); handled {
		return cmd, accepted
	}

	switch cmdName {
	case "/clear":
		m.depth.pendingImages = nil
		m.composer.ClearAttachments()
		return m.clearAgentCmd(), true

	case "/compact":
		m.setNotice("Compacting context…", kit.ToneInfo, ctx)
		return m.compactAgentCmd(arg), true

	case "/cancel":
		m.setNotice("Cancelling…", kit.ToneWarning, ctx)
		return m.cancelAgentCmd(), true

	case "/mode":
		if arg == "" {
			ax, ay := m.anchorForDropdown(dropdownMode)
			m.openModeDropdown(ax, ay, false)
			return nil, true
		}
		return m.setModeCmd(arg), true

	case "/bypass":
		return m.setModeCmd("bypass"), true

	case "/effort":
		if arg == "" {
			ax, ay := m.anchorForDropdown(dropdownEffort)
			m.openEffortDropdown(ax, ay, false)
			return nil, true
		}
		norm := strings.ToLower(strings.TrimSpace(arg))
		switch norm {
		case "default", "off", "low", "medium", "high", "max":
			cmd := m.setEffortCmd(norm)
			if cmd == nil {
				m.setNotice("Effort: "+norm, kit.ToneSuccess, ctx)
			}
			return cmd, true
		default:
			m.setNotice("Usage: /effort default|off|low|medium|high|max", kit.ToneWarning, ctx)
			return nil, false
		}

	case "/usage":
		ax, ay := m.anchorForDropdown(dropdownUsage)
		m.openUsageDropdown(ax, ay, false)
		return nil, true

	case "/theme":
		if arg != "" {
			if ctx.ApplyTheme != nil {
				ctx.ApplyTheme(arg)
				m.setNotice("Theme: "+arg, kit.ToneSuccess, ctx)
			} else {
				m.setNotice("Theme switching unavailable", kit.ToneWarning, ctx)
			}
			return nil, true
		}
		if ctx.OpenThemePicker != nil {
			ctx.OpenThemePicker()
			return nil, true
		}
		m.setNotice("Theme picker unavailable", kit.ToneWarning, ctx)
		return nil, false

	case "/inbox":
		if ctx.OpenInbox == nil {
			m.setNotice("Inbox unavailable", kit.ToneWarning, ctx)
			return nil, false
		}
		to, body := "", ""
		if arg != "" {
			fields := strings.Fields(arg)
			if strings.HasPrefix(fields[0], "@") {
				to = strings.TrimPrefix(fields[0], "@")
				if len(fields) >= 2 {
					body = strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
				}
			} else {
				body = arg
			}
		}
		ctx.OpenInbox(to, body)
		if body != "" {
			m.setNotice("Sent inbox message", kit.ToneSuccess, ctx)
		}
		return nil, true

	case "/model":
		if arg == "" {
			return m.openModelPickerCmd(), true
		}
		prov, mod := parseModelSpec(arg)
		m.recordModelMRU(prov, mod)
		return m.setModelCmd(prov, mod), true

	case "/rewind":
		if arg != "" {
			return m.rewindAgentCmd(arg), true
		}
		m.openRewindPicker()
		return m.listRewindPointsCmd(), true

	case "/resume", "/sessions":
		if strings.EqualFold(strings.TrimSpace(arg), "latest") {
			m.setNotice("Resuming latest session…", kit.ToneInfo, ctx)
			return m.resumeLatestSessionCmd(), true
		}
		if arg != "" {
			return m.resumeAgentSessionCmd(arg), true
		}
		m.openResumePicker()
		return m.listAgentSessionsCmd(), true

	case "/queue":
		if arg == "" {
			m.setNotice("Usage: /queue <prompt>", kit.ToneWarning, ctx)
			return nil, false
		}
		m.queuedCount++
		m.setNotice("Queued", kit.ToneInfo, ctx)
		return m.queuePromptCmd(arg, m.collectFocusPaths(arg), true), true

	default:
		// Forward discovered dynamic slash commands (skills, MCP prompts, harness commands)
		// through the prompt pipeline instead of rejecting them as unknown.
		for _, spec := range m.depth.dynamicSlash {
			if strings.EqualFold(spec.cmd, cmdName) {
				if m.turnActive {
					m.setNotice("Wait for active turn to finish before running "+cmdName, kit.ToneWarning, ctx)
					return nil, false
				}
				m.persistPromptHistory(trimmed)
				return m.sendPromptCmd(trimmed, m.collectFocusPaths(trimmed), nil), true
			}
		}
		m.setNotice(fmt.Sprintf("Unknown command: %s", cmdName), kit.ToneWarning, ctx)
		return nil, false
	}
}

func parseModelSpec(spec string) (providerID, model string) {
	spec = strings.TrimSpace(spec)
	if p, m, ok := strings.Cut(spec, "/"); ok && strings.TrimSpace(p) != "" && strings.TrimSpace(m) != "" {
		return strings.TrimSpace(p), strings.TrimSpace(m)
	}
	if p, m, ok := strings.Cut(spec, ":"); ok && strings.TrimSpace(p) != "" && strings.TrimSpace(m) != "" {
		return strings.TrimSpace(p), strings.TrimSpace(m)
	}
	return "", spec
}

// --- Async Result Handlers ---
