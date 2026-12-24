package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
)

// Send submits a user prompt asynchronously to the active runner.
func (a *AgentController) Send(prompt string, focusPaths []string) error {
	return a.SendWithAttachments(prompt, focusPaths, nil)
}

// SendWithAttachments submits a user prompt with optional image attachments.
func (a *AgentController) SendWithAttachments(prompt string, focusPaths []string, images []ImageAttachment) error {
	return a.sendTurn(context.Background(), prompt, focusPaths, images, nil)
}

type agentTurnResult struct {
	text string
	err  error
}

func imageAttachmentsToParts(images []ImageAttachment) []llm.ContentPart {
	if len(images) == 0 {
		return nil
	}
	var parts []llm.ContentPart
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mime := img.MimeType
		if mime == "" {
			mime = "image/png"
		}
		parts = append(parts, llm.ContentPart{
			Type:     "image",
			MimeType: mime,
			Data:     img.Data,
		})
	}
	return parts
}

// sendTurn ties completion and cancellation to this invocation. A later turn
// on the same pane must never inherit its reply or cancellation.
func (a *AgentController) sendTurn(parent context.Context, prompt string, focusPaths []string, images []ImageAttachment, done chan<- agentTurnResult) error {
	return a.sendTurnWithOptions(parent, prompt, harness.PromptOptions{FocusPaths: focusPaths}, images, done)
}

func (a *AgentController) sendTurnWithOptions(parent context.Context, prompt string, opts harness.PromptOptions, images []ImageAttachment, done chan<- agentTurnResult) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" && len(images) == 0 {
		return nil
	}
	if prompt == "" {
		prompt = "Please analyze the attached image(s)."
	}
	displayPrompt := prompt
	if len(images) > 0 {
		var labels []string
		for _, img := range images {
			lbl := img.Label
			if lbl == "" {
				lbl = img.Path
			}
			if lbl == "" {
				lbl = "image"
			}
			labels = append(labels, "[Image: "+lbl+"]")
		}
		displayPrompt = strings.Join(labels, " ") + "\n" + prompt
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent is currently busy; press Ctrl+C to cancel first")
	}
	if a.switching {
		a.mu.Unlock()
		return fmt.Errorf("session switch is in progress; please wait")
	}
	if a.isNative && a.runner != nil && (a.providerID == "" || a.model == "") {
		a.mu.Unlock()
		return fmt.Errorf("no model configured, open Settings → Providers")
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemUser,
		Text:      displayPrompt,
		CreatedAt: time.Now(),
	})
	start := len(a.items)
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	a.plan = nil
	a.verification = ""
	a.turnActive = true
	a.turnStartedAt = time.Now()
	a.state = "thinking"
	a.lastError = ""
	runner := a.runner
	onSession := a.onNewGroupSession
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.turn_start", "")

	go func() {
		defer cancel()
		var err error
		var reply string
		if done != nil {
			defer func() {
				if err == nil {
					err = ctx.Err()
				}
				done <- agentTurnResult{text: reply, err: err}
			}()
		}
		if runner == nil {
			var init nativeRunnerInit
			init, err = a.initNativeRunner()
			if err != nil {
				a.finishTurnError(err)
				return
			}
			if !a.installNativeRunner(ctx, init, nil) {
				a.mu.Lock()
				a.turnActive = false
				a.cancel = nil
				if ctx.Err() != nil {
					a.state = "cancelled"
				}
				a.mu.Unlock()
				a.emitNotify()
				return
			}
			runner = init.runner
			// Only remember sessions created here, never an unrelated session
			// explicitly opened by the operator in this pane.
			if onSession != nil {
				onSession(init.runner.sess.SessionID())
			}
			a.emitNotify()
		}
		useOptions := opts.KeywordQuery != "" || opts.SkipTaskGuide || opts.SkipRelatedFiles || len(opts.ExtraContext) > 0 || len(opts.Images) > 0
		if useOptions {
			if optSender, ok := runner.(optionsSender); ok {
				callOpts := opts
				if len(images) > 0 {
					merged := append([]llm.ContentPart(nil), callOpts.Images...)
					merged = append(merged, imageAttachmentsToParts(images)...)
					callOpts.Images = merged
				}
				err = optSender.SendWithOptions(ctx, prompt, callOpts)
			} else if len(images) > 0 {
				if sender, ok := runner.(imageSender); ok {
					err = sender.SendWithImages(ctx, prompt, opts.FocusPaths, images)
				} else {
					err = runner.Send(ctx, prompt, opts.FocusPaths)
				}
			} else {
				err = runner.Send(ctx, prompt, opts.FocusPaths)
			}
		} else if len(images) > 0 {
			if sender, ok := runner.(imageSender); ok {
				err = sender.SendWithImages(ctx, prompt, opts.FocusPaths, images)
			} else {
				err = runner.Send(ctx, prompt, opts.FocusPaths)
			}
		} else {
			err = runner.Send(ctx, prompt, opts.FocusPaths)
		}
		a.mu.Lock()
		if r, ok := runner.(*nativeRunner); ok {
			steer, follow := r.sess.ClearQueues()
			for _, m := range append(steer, follow...) {
				if a.draft != "" {
					a.draft += "\n"
				}
				a.draft += m.Text
			}
			a.steering, a.followUps = nil, nil
		}
		a.finishOpenThinkingLocked(a.cfg.NativeAgent.UI)
		if done != nil {
			for i := len(a.items) - 1; i >= start; i-- {
				if a.items[i].Kind == ItemAssistant && strings.TrimSpace(a.items[i].Text) != "" {
					reply = a.items[i].Text
					break
				}
			}
		}
		a.turnActive = false
		a.cancel = nil
		a.signalTurnDoneLocked()
		rebuildNative, _ := a.runner.(*nativeRunner)
		needSync := rebuildNative != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		if ctx.Err() != nil {
			a.state = "cancelled"
		} else if err != nil {
			a.state = "error"
			a.lastError = err.Error()
			a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: a.lastError, CreatedAt: time.Now()})
		} else if a.state == "thinking" || a.state == "verifying" {
			a.state = "ready"
		}
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(rebuildNative)
		}
		a.emitNotify()
		if err != nil && ctx.Err() == nil {
			a.emitMuxEvent("agent.error", err.Error())
		}
		a.emitMuxEvent("agent.turn_end", "")
		if a.review != nil {
			go func() { _ = a.review.RefreshFromGit(context.Background()) }()
		}
	}()
	return nil
}

func (a *AgentController) finishTurnError(err error) {
	a.mu.Lock()
	a.turnActive = false
	a.cancel = nil
	a.signalTurnDoneLocked()
	a.state = "error"
	a.lastError = err.Error()
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemError,
		Text:      err.Error(),
		CreatedAt: time.Now(),
	})
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.error", err.Error())
	a.emitMuxEvent("agent.turn_end", "")
}

// Cancel interrupts an in-flight turn and cancels any waiting permission prompts.
func (a *AgentController) Cancel() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	r := a.runner
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if r != nil {
		r.Cancel()
	}
	a.emitNotify()
}

// RewindPoint describes one rewindable user turn or file checkpoint in the
// active Native Agent conversation lineage.
type RewindPoint struct {
	ID           string    // checkpoint ID or "node:<beforeNodeID>"
	CheckpointID string    // earliest checkpoint ID to restore files from (if any)
	BeforeNodeID string    // lineage node ID immediately before this turn ("" = empty session)
	Prompt       string    // user prompt text sent at this turn
	CreatedAt    time.Time // timestamp of the turn/checkpoint
	FilesCount   int       // number of distinct modified files from this point onward
	Files        []string  // distinct file paths modified from this point onward
}

// ListRewindPoints returns rewindable turns/checkpoints in the active Native
// Agent session ordered newest-first.
func (a *AgentController) ListRewindPoints() []RewindPoint {
	a.mu.Lock()
	nr, _ := a.runner.(*nativeRunner)
	a.mu.Unlock()
	if nr == nil || nr.sess == nil || nr.sess.Store() == nil {
		return nil
	}
	lineage := nr.sess.Store().ActiveLineageNodes()
	cps := nr.sess.Checkpoints() // newest-first

	// Map active-lineage NodeCheckpoint positions so abandoned-branch checkpoints
	// created before a conversation-only rewind are never misattributed to active turns.
	lineageCPPos := make(map[string]int)
	for i, n := range lineage {
		if n.Kind == harness.NodeCheckpoint && n.CheckpointID != "" {
			lineageCPPos[n.CheckpointID] = i
		}
	}
	// CheckpointStore.rewind(target) rolls back target and every newer checkpoint
	// (cps[0..targetIdx] since cps is newest-first). Compute the exact union of
	// affected file paths so the UI never under-reports reverted files.
	unionFilesFrom := func(cpIdx int) []string {
		if cpIdx < 0 || cpIdx >= len(cps) {
			return nil
		}
		fileSet := make(map[string]bool)
		var files []string
		for j := 0; j <= cpIdx; j++ {
			for fp := range cps[j].Files {
				if !fileSet[fp] {
					fileSet[fp] = true
					files = append(files, fp)
				}
			}
		}
		sort.Strings(files)
		return files
	}

	var pts []RewindPoint
	usedCPs := make(map[string]bool)
	for i := len(lineage) - 1; i >= 0; i-- {
		node := lineage[i]
		if node.Kind != harness.NodeMessage || node.Message == nil || node.Message.Role != llm.RoleUser {
			continue
		}
		prompt := strings.TrimSpace(harness.ExtractUserPromptText(node.Message.Parts))
		if prompt == "" {
			continue
		}
		// Find the oldest active-lineage checkpoint created at or after this user turn.
		var earliestCPID string
		earliestCPIdx := -1
		for ci := len(cps) - 1; ci >= 0; ci-- {
			cp := cps[ci]
			cpPos, onActiveBranch := lineageCPPos[cp.ID]
			if !onActiveBranch || cpPos <= i {
				continue
			}
			if earliestCPID == "" {
				earliestCPID = cp.ID
				earliestCPIdx = ci
			}
			usedCPs[cp.ID] = true
		}
		files := unionFilesFrom(earliestCPIdx)
		id := "node:" + node.ParentID
		if earliestCPID != "" {
			id = earliestCPID
		}
		pts = append(pts, RewindPoint{
			ID:           id,
			CheckpointID: earliestCPID,
			BeforeNodeID: node.ParentID,
			Prompt:       prompt,
			CreatedAt:    node.Timestamp,
			FilesCount:   len(files),
			Files:        files,
		})
	}

	// Include any standalone active-lineage checkpoints not mapped to a user message node.
	for ci, cp := range cps {
		if usedCPs[cp.ID] {
			continue
		}
		if _, onActiveBranch := lineageCPPos[cp.ID]; !onActiveBranch {
			continue
		}
		files := unionFilesFrom(ci)
		label := strings.TrimSpace(cp.Label)
		if label == "" {
			label = cp.ID
		}
		pts = append(pts, RewindPoint{
			ID:           cp.ID,
			CheckpointID: cp.ID,
			BeforeNodeID: cp.BeforeNodeID,
			Prompt:       label,
			CreatedAt:    cp.CreatedAt,
			FilesCount:   len(files),
			Files:        files,
		})
	}
	return pts
}

// Rewind rolls back the last native-agent checkpoint.
func (a *AgentController) Rewind(ctx context.Context) (string, error) {
	return a.RewindTo(ctx, "")
}

// RewindTo rolls back the workspace and conversation to checkpointID (or latest if empty).
func (a *AgentController) RewindTo(ctx context.Context, checkpointID string) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		nr, _ := a.runner.(*nativeRunner)
		needSync := nr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(nr)
		}
		a.emitNotify()
	}()
	msg, err := r.Rewind(ctx, checkpointID)
	if err != nil {
		return "", err
	}
	if nr, isNative := r.(*nativeRunner); isNative && nr.sess != nil && nr.sess.Store() != nil {
		lineage := nr.sess.Store().ActiveLineageNodes()
		a.mu.Lock()
		a.items = nil
		a.markItemsDirtyLocked()
		a.draft = ""
		a.replayLineageLocked(lineage)
		a.appendSystemLocked(msg)
		a.mu.Unlock()
	} else {
		a.AppendSystem(msg)
	}
	a.mu.RLock()
	onCompact := a.onGroupCompact
	onFullCompact := a.onFullCompact
	a.mu.RUnlock()
	if onCompact != nil {
		onCompact()
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	if a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// RewindToPoint rolls back to a specific RewindPoint, optionally restoring
// modified files when restoreFiles is true and a checkpoint covers the turn.
func (a *AgentController) RewindToPoint(ctx context.Context, pt RewindPoint, restoreFiles bool) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	nr, _ := a.runner.(*nativeRunner)
	if nr == nil || nr.sess == nil || nr.sess.Store() == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		curNR, _ := a.runner.(*nativeRunner)
		needSync := curNR != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(curNR)
		}
		a.emitNotify()
	}()

	var msg string
	var rewindErr error
	filesRestored := false
	if restoreFiles && pt.CheckpointID != "" {
		restored, err := nr.sess.Rewind(ctx, pt.CheckpointID)
		if err != nil {
			return "", err
		}
		filesRestored = true
		// Ensure conversation also sits at pt.BeforeNodeID if the selected
		// turn preceded the earliest file-editing checkpoint.
		if nr.sess.Store().LeafID() != pt.BeforeNodeID {
			if err := nr.sess.RewindConversation(pt.BeforeNodeID); err != nil {
				rewindErr = err
			}
		}
		msg = fmt.Sprintf("Rewound conversation and restored %d file(s)", len(restored))
	} else {
		if err := nr.sess.RewindConversation(pt.BeforeNodeID); err != nil {
			return "", err
		}
		msg = "Rewound conversation"
	}

	lineage := nr.sess.Store().ActiveLineageNodes()
	a.mu.Lock()
	a.items = nil
	a.markItemsDirtyLocked()
	a.draft = ""
	a.replayLineageLocked(lineage)
	if rewindErr == nil {
		a.appendSystemLocked(msg)
	}
	onCompact := a.onGroupCompact
	onFullCompact := a.onFullCompact
	a.mu.Unlock()
	if rewindErr == nil {
		if onCompact != nil {
			onCompact()
		}
		if onFullCompact != nil {
			onFullCompact()
		}
	}

	if filesRestored && a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	if rewindErr != nil {
		return "", rewindErr
	}
	return msg, nil
}

// ResumeLatestSession resumes the most recently updated saved Native Agent session
// in this workspace (skipping the currently active empty session if needed).
func (a *AgentController) ResumeLatestSession() (string, error) {
	sessions, err := a.ListSessions(10)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		return "", fmt.Errorf("no saved sessions in this workspace")
	}
	curID := a.SessionID()
	target := sessions[0].SessionID
	if target == curID && len(sessions) > 1 {
		target = sessions[1].SessionID
	}
	if err := a.ResumeSession(target); err != nil {
		return "", err
	}
	return target, nil
}

// Compact summarizes conversation history to free context window.
func (a *AgentController) Compact(ctx context.Context) (string, error) {
	return a.CompactWithFocus(ctx, "")
}

// CompactWithFocus summarizes conversation history with optional focus instructions.
func (a *AgentController) CompactWithFocus(ctx context.Context, focus string) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before compacting")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to compact")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		nr, _ := a.runner.(*nativeRunner)
		needSync := nr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(nr)
		}
		a.emitNotify()
	}()
	msg, err := r.Compact(ctx, focus)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	onCompact := a.onGroupCompact
	onFullCompact := a.onFullCompact
	a.mu.Unlock()
	if onCompact != nil {
		onCompact()
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	if _, isNative := r.(*nativeRunner); !isNative {
		a.AppendSystem(msg)
	}
	return msg, nil
}

// ResolvePermission resolves the front-most (or matching ID) pending permission request.
// decision: "allow_once" | "allow_always" | "reject" | "cancel".
func (a *AgentController) ResolvePermission(id, decision string) bool {
	a.mu.Lock()
	idx := -1
	for i, p := range a.permissions {
		if id == "" || p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return false
	}
	perm := a.permissions[idx]
	if decision == "allow_always" && !perm.CanAlways() {
		a.mu.Unlock()
		return false
	}
	a.permissions = append(a.permissions[:idx], a.permissions[idx+1:]...)
	if decision == "allow_always" && perm.ruleKey != "" {
		if a.allowedRules == nil {
			a.allowedRules = map[string]bool{}
		}
		a.allowedRules[perm.ruleKey] = true
	}
	a.mu.Unlock()

	var res acp.RequestPermissionResult
	switch decision {
	case "allow_once":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowOnce, acp.PermissionAllowAlways)
	case "allow_always":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce)
	case "reject":
		res = pickPermissionResult(perm.Options, acp.PermissionRejectOnce, acp.PermissionRejectAlways)
	default:
		res = acp.CancelledPermissionResult()
	}
	perm.Resolve(res)
	a.emitNotify()
	a.emitMuxEvent("agent.permission_resolved", decision)
	return true
}

func pickPermissionResult(opts []acp.PermissionOption, preferred ...string) acp.RequestPermissionResult {
	for _, want := range preferred {
		for _, o := range opts {
			if o.Kind == want {
				return acp.SelectedPermissionResult(o.OptionID)
			}
		}
	}
	return acp.CancelledPermissionResult()
}

// RequestPermission blocks until the user resolves req or ctx/timeout expires.
func (a *AgentController) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	return a.requestPermission(ctx, req)
}

func (a *AgentController) requestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	title := "Permission Request"
	toolName := ""
	detail := ""
	if req.ToolCall.Title != "" {
		title = req.ToolCall.Title
	}
	if req.ToolCall.Kind != "" {
		toolName = req.ToolCall.Kind
	}
	fullDetail := ""
	risk := ""
	if len(req.ToolCall.RawInput) > 0 {
		fullDetail = string(req.ToolCall.RawInput)
		detail = fullDetail
		if len(detail) > 240 {
			detail = strings.ToValidUTF8(detail[:240], "") + "…"
		}
		var meta struct {
			Risk string `json:"risk"`
		}
		if json.Unmarshal(req.ToolCall.RawInput, &meta) == nil {
			risk = strings.TrimSpace(meta.Risk)
		}
	}
	ruleKey := permissionRuleKeyForCall(req.ToolCall.ToolCallID, toolName, title, string(req.ToolCall.RawInput))
	allowAlwaysOffered := false
	for _, o := range req.Options {
		if o.Kind == acp.PermissionAllowAlways {
			allowAlwaysOffered = true
			break
		}
	}
	a.mu.Lock()
	if allowAlwaysOffered && ruleKey != "" && a.allowedRules[ruleKey] {
		if res := pickPermissionResult(req.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce); res.Outcome.Outcome == "selected" {
			a.mu.Unlock()
			return res, nil
		}
	}
	timeoutSec := a.cfg.NativeAgent.EffectivePermissionTimeoutSec()
	if !a.isNative {
		if agCfg, ok := a.cfg.Agents[a.agentID]; ok {
			timeoutSec = agCfg.EffectivePermissionTimeoutSec()
		}
	}
	a.seq++
	perm := &PendingPermission{
		ID:         fmt.Sprintf("perm-%d", a.seq),
		AgentName:  a.agentName,
		ToolName:   toolName,
		Title:      title,
		Detail:     detail,
		FullDetail: fullDetail,
		Risk:       risk,
		Options:    append([]acp.PermissionOption(nil), req.Options...),
		CreatedAt:  time.Now(),
		ruleKey:    ruleKey,
		respCh:     make(chan acp.RequestPermissionResult, 1),
	}
	a.permissions = append(a.permissions, perm)
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.permission", title)

	waitCtx := ctx
	var cancelTimeout context.CancelFunc
	if timeoutSec > 0 {
		waitCtx, cancelTimeout = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancelTimeout()
	}

	select {
	case res := <-perm.respCh:
		return res, nil
	case <-waitCtx.Done():
		a.mu.Lock()
		for i, p := range a.permissions {
			if p == perm {
				a.permissions = append(a.permissions[:i], a.permissions[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			a.AppendSystem(fmt.Sprintf("Permission timed out after %ds: %s", timeoutSec, title))
		}
		a.emitNotify()
		return acp.CancelledPermissionResult(), waitCtx.Err()
	}
}

func permissionRuleKeyForCall(toolCallID, toolName, title, rawInput string) string {
	tn := strings.TrimSpace(toolName)
	tl := strings.TrimSpace(title)
	// MCP "Allow always (this MCP tool)" scopes to the MCP server/tool identity
	// rather than exact JSON arguments so subsequent calls with different args match.
	if strings.HasPrefix(tl, "MCP ") || strings.HasPrefix(strings.TrimSpace(toolCallID), "mcp-") {
		if tn == "" && tl == "" {
			return ""
		}
		return "mcp|" + tn + "|" + tl
	}
	key := tn + "|" + tl + "|" + strings.TrimSpace(rawInput)
	if key == "||" {
		return ""
	}
	return key
}

func (a *AgentController) cancelAllPermissionsLocked() {
	for _, p := range a.permissions {
		p.Resolve(acp.CancelledPermissionResult())
	}
	a.permissions = nil
}
