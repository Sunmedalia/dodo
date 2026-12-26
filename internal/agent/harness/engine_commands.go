package harness

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
)

// Bounded retry policy for truncated / transiently failed model streams.
const maxStreamRetries = 2

var streamRetryBackoff = 500 * time.Millisecond

func isRetryableStreamError(err error) bool {
	if err == nil || errors.Is(err, llm.ErrContextOverflow) {
		return false
	}
	if errors.Is(err, llm.ErrStreamTruncated) {
		return true
	}
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) {
		// Pre-stream HTTP errors already exhausted transport-level retries;
		// avoid multiplying retries (3x4=12) and proceed straight to fallback/error.
		if apiErr.PreStream {
			return false
		}
		return apiErr.Retryable()
	}
	return false
}

func streamRetryDelay(err error, attempt int) time.Duration {
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		if apiErr.RetryAfter > 60*time.Second {
			return 60 * time.Second
		}
		return apiErr.RetryAfter
	}
	return time.Duration(attempt) * streamRetryBackoff
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// thinkingBlockPart returns a verbatim copy of a completed reasoning block.
func thinkingBlockPart(ev llm.StreamEvent) *llm.ContentPart {
	if ev.Block == nil {
		return nil
	}
	b := *ev.Block
	switch b.Type {
	case "thinking":
		if b.Text == "" && b.Signature == "" {
			return nil
		}
	case "redacted_thinking":
		if b.Data == "" {
			return nil
		}
	default:
		return nil
	}
	return &b
}

// Deduplicate only within one model step. Independent calls may have identical arguments.
func duplicateToolCall(calls []llm.ContentPart, id string) bool {
	if id != "" {
		for _, call := range calls {
			if call.ToolCallID == id {
				return true
			}
		}
	}
	return false
}

// toolUsePart converts EventToolCallDone into a tool_use part, preserving the
// provider signature (Gemini thoughtSignature must round-trip on this part).
func toolUsePart(ev llm.StreamEvent) llm.ContentPart {
	return llm.ContentPart{
		Type:       "tool_use",
		ToolCallID: ev.ToolCallID,
		ToolName:   ev.ToolName,
		Input:      ev.Args,
		Signature:  ev.Signature,
	}
}

func invalidArgsReason(ev llm.StreamEvent) string {
	if !ev.ArgsInvalid {
		return ""
	}
	if strings.TrimSpace(ev.ArgsError) != "" {
		return ev.ArgsError
	}
	return "tool call arguments are not a valid JSON object"
}

// Rewind restores files and session branch state to before checkpointID.
func (s *Session) Rewind(ctx context.Context, checkpointID string) ([]string, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return nil, ErrSessionBusy
	}
	defer s.busy.Store(false)
	return s.rewindInternal(ctx, checkpointID)
}

// RewindConversation moves the session branch leaf back to beforeNodeID without
// touching files on disk. Pass "" to rewind to before the first turn.
func (s *Session) RewindConversation(beforeNodeID string) error {
	if !s.busy.CompareAndSwap(false, true) {
		return ErrSessionBusy
	}
	defer s.busy.Store(false)
	store := s.Store()
	if store == nil {
		return errors.New("session store unavailable")
	}
	if err := store.SetLeaf(beforeNodeID); err != nil {
		return err
	}
	s.mu.Lock()
	s.microCompactCutoff = 0
	s.calibration = promptCalibration{}
	s.resetPinnedPrefixLocked(beforeNodeID == "")
	s.resetLoadedSkillsLocked()
	s.mu.Unlock()
	_ = store.SetMicroCompactCutoff("", 0)
	return nil
}

func (s *Session) rewindInternal(ctx context.Context, checkpointID string) ([]string, error) {
	store := s.Store()
	_, restored, err := s.cps().rewind(ctx, s.host, checkpointID, s.agentName, store.HasNode, store.SetLeaf)
	if err != nil {
		return restored, err
	}
	s.mu.Lock()
	s.microCompactCutoff = 0
	s.calibration = promptCalibration{}
	s.resetPinnedPrefixLocked(store.LeafID() == "")
	s.resetLoadedSkillsLocked()
	s.mu.Unlock()
	if store := s.Store(); store != nil {
		_ = store.SetMicroCompactCutoff("", 0)
	}
	label := checkpointID
	if label == "" {
		label = "latest"
	}
	s.emit(Event{
		Kind: EventSystemNotice,
		Text: fmt.Sprintf("Rewound %d file(s) and restored conversation to checkpoint %s", len(restored), label),
	})
	return restored, nil
}

func (s *Session) handleSlashCommand(ctx context.Context, raw string) (handled bool, rewrite string, stopReason string, err error) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return false, "", "", nil
	}
	rawCmd := fields[0]
	cmd := strings.ToLower(rawCmd)
	arg := strings.TrimSpace(strings.TrimPrefix(raw, rawCmd))

	switch cmd {
	case "/auto", "/code", "/plan", "/bypass", "/ask":
		mode := strings.TrimPrefix(cmd, "/")
		if err := s.SetMode(mode); err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		norm := s.Mode()
		s.emit(Event{Kind: EventSystemNotice, Text: "Switched dodo mode to " + norm})
		if arg != "" {
			return false, arg, "", nil
		}
		return true, "", acp.StopReasonEndTurn, nil

	case "/verify":
		if arg == "" {
			cur := s.runtimeConfig().EffectiveAutoVerify()
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Post-edit verification: %s (use /verify off|on_failure|always)", cur)})
			return true, "", acp.StopReasonEndTurn, nil
		}
		if !s.SetAutoVerify(arg) {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Invalid verify policy %q (expected off|on_failure|always)", arg), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		norm := s.runtimeConfig().EffectiveAutoVerify()
		s.emit(Event{Kind: EventSystemNotice, Text: "Post-edit verification set to " + norm})
		return true, "", acp.StopReasonEndTurn, nil

	case "/effort":
		if arg == "" {
			cur := s.ReasoningEffort()
			if cur == "" {
				cur = "default"
			}
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Reasoning effort: %s (use /effort off|low|medium|high|max)", cur)})
			return true, "", acp.StopReasonEndTurn, nil
		}
		norm, ok := config.NormalizeReasoningEffort(arg)
		if !ok {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Invalid reasoning effort %q (expected off|low|medium|high|max)", arg), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.SetReasoningEffort(norm)
		lbl := norm
		if lbl == "" {
			lbl = "default"
		}
		s.emit(Event{Kind: EventSystemNotice, Text: "Reasoning effort set to " + lbl})
		return true, "", acp.StopReasonEndTurn, nil

	case "/compact":
		sum, err := s.compactInternal(ctx, arg, false, false)
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Compact failed: " + err.Error(), IsError: true})
			return true, "", "error", err
		}
		s.emit(Event{Kind: EventTextDelta, Text: "### Compacted Context Summary\n\n" + sum})
		return true, "", acp.StopReasonEndTurn, nil

	case "/context":
		if arg != "" {
			argFields := strings.Fields(arg)
			if len(argFields) == 2 && strings.EqualFold(argFields[0], "input") {
				parsed, perr := parseContextTokenArg(argFields[1])
				if perr == nil {
					perr = s.SetMaxInputTokens(parsed)
				}
				if perr != nil {
					s.emit(Event{Kind: EventSystemNotice, Text: perr.Error(), IsError: true})
					return true, "", acp.StopReasonEndTurn, nil
				}
				s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Session max input tokens set to %s tokens", formatTokenCount(parsed))})
				return true, "", acp.StopReasonEndTurn, nil
			}
			parsed, perr := parseContextTokenArg(arg)
			if perr != nil {
				s.emit(Event{Kind: EventSystemNotice, Text: perr.Error(), IsError: true})
				return true, "", acp.StopReasonEndTurn, nil
			}
			s.SetContextWindow(parsed, 0)
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Session context window set to %s tokens", formatTokenCount(parsed))})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.mu.Lock()
		mi := s.modelInfo
		autoOn := s.cfg.EffectiveAutoCompact()
		thr := s.cfg.EffectiveCompactionThreshold()
		lastP := s.lastPromptTokens
		tot := s.totalUsage
		s.mu.Unlock()
		effBudget, effMaxOut := effectiveBudgets(mi)
		maxIn := mi.EffectiveMaxInputTokens()
		pct := 0
		if mi.ContextWindow > 0 {
			pct = min(100, lastP*100/mi.ContextWindow)
		}
		autoLbl := "ON"
		if !autoOn {
			autoLbl = "OFF"
		}
		sourceNote := ""
		if mi.MetadataSource != "" {
			sourceNote = " [" + mi.MetadataSource + "]"
		}
		msg := fmt.Sprintf("Model: %s (%s)%s\nContext window: %s tokens (max input: %s, usable input budget: %s, max output: %s)\nCurrent prompt: %d%% (%s tokens)\nAuto-Compact: %s (threshold: %.0f%% -> %s tokens)\nKV Cache hit rate: %.0f%%\n\nTip: run `/context 400k` or `/context input 200k` to adjust this session's context / input limits.",
			s.Model(), s.ProviderID(), sourceNote,
			formatTokenCount(mi.ContextWindow), formatTokenCount(maxIn), formatTokenCount(effBudget), formatTokenCount(effMaxOut),
			pct, formatTokenCount(lastP),
			autoLbl, thr*100, formatTokenCount(int(float64(effBudget)*thr)),
			tot.CacheHitRatio()*100)
		s.emit(Event{Kind: EventTextDelta, Text: msg})
		return true, "", acp.StopReasonEndTurn, nil

	case "/checkpoint", "/checkpoints":
		cps := s.cps().List()
		if len(cps) == 0 {
			s.emit(Event{Kind: EventSystemNotice, Text: "No checkpoints recorded yet in this workspace."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### Workspace Checkpoints\n")
		for _, cp := range cps {
			fmt.Fprintf(&sb, "- `%s` · %s · %d file(s) · %s\n", cp.ID, cp.CreatedAt.Local().Format("15:04:05"), len(cp.Files), cp.Label)
		}
		sb.WriteString("\nRun `/rewind <checkpoint-id>` (or `/rewind` for latest) to restore files & conversation.")
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/rewind":
		restored, err := s.rewindInternal(ctx, arg)
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Rewind failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Rewound %d file(s):\n", len(restored))
		for _, p := range restored {
			fmt.Fprintf(&sb, "- `%s`\n", normalizeRelPath(s.host.WorkspaceRoot(), p, s.host.IsRemote()))
		}
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/fork":
		forked, err := s.Store().Fork(s.sessionDir, s.workspaceKey, "")
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Fork failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		forkedCPs, err := NewCheckpointStore(s.checkpointDir, s.workspaceKey, forked.SessionID())
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Fork failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.mu.Lock()
		s.store = forked
		s.checkpoints = forkedCPs
		s.microCompactCutoff = 0
		s.calibration = promptCalibration{}
		s.resetPinnedPrefixLocked(true)
		s.resetLoadedSkillsLocked()
		s.totalUsage = llm.Usage{}
		for _, n := range forked.Nodes() {
			if n.Usage != nil {
				s.totalUsage.Add(*n.Usage)
			}
		}
		s.mu.Unlock()
		s.emit(Event{Kind: EventSystemNotice, Text: "Forked into new session branch " + forked.SessionID()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/cost":
		tot, lastP, win := s.Telemetry()
		s.mu.Lock()
		hasPrice := s.modelInfo.HasPricing()
		s.mu.Unlock()
		pct := 0
		if win > 0 {
			pct = min(100, lastP*100/win)
		}
		costLine := "Estimated cost: n/a (pricing not configured for this model)"
		if hasPrice {
			costLine = fmt.Sprintf("Estimated cost: $%.4f", tot.EstimatedCostUSD())
		}
		msg := fmt.Sprintf("Model: %s (%s)\nContext: %d%% (%d / %d tokens)\nTotal tokens: %d input (%d cache read, %.0f%% hit) + %d output\n%s",
			s.Model(), s.ProviderID(), pct, lastP, win,
			tot.TotalPromptTokens(), tot.CacheReadTokens, tot.CacheHitRatio()*100, tot.OutputTokens, costLine)
		s.emit(Event{Kind: EventTextDelta, Text: msg})
		return true, "", acp.StopReasonEndTurn, nil

	case "/memory":
		if strings.EqualFold(strings.TrimSpace(arg), "reload") {
			s.mu.Lock()
			s.projectMemLoaded = false
			s.mu.Unlock()
		}
		pm := s.ensureProjectMemory(ctx)
		if len(pm.Sources) == 0 {
			s.emit(Event{Kind: EventSystemNotice, Text: "No project instruction files loaded (checked DODO.md, AGENTS.md, CLAUDE.md, .dodo/rules/*.md)."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### Loaded Project Memory\n")
		for _, src := range pm.Sources {
			fmt.Fprintf(&sb, "- `%s`\n", src)
		}
		sb.WriteString("\nRun `/memory reload` to refresh after editing instruction files.")
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/skills":
		list := s.Skills(ctx)
		if len(list) == 0 {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: "No skills discovered (.dodo/skills, .agents/skills, .claude/skills, or user config/skills)."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### Discovered Skills\n")
		for _, sk := range list {
			state := "ON"
			if sk.Disabled {
				state = "OFF"
			}
			fmt.Fprintf(&sb, "- `%s` [%s · %s] — %s\n", sk.ID, sk.ScopeTag(), state, sk.Description)
		}
		sb.WriteString("\nInvoke with `/skill <name> [instructions]` or `/<name> [instructions]`.")
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/skill":
		if arg == "" {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: "Usage: /skill <skill-name> [instructions]"})
			return true, "", acp.StopReasonEndTurn, nil
		}
		parts := strings.Fields(arg)
		skillName := parts[0]
		rest := strings.TrimSpace(strings.TrimPrefix(arg, skillName))
		loaded, err := s.LoadSkillBody(ctx, skillName)
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "error", Text: "Skill load failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.markSkillLoaded(loaded.Skill.ID)
		if rest == "" {
			rest = fmt.Sprintf("Follow the %s skill instructions for the current workspace context.", loaded.Skill.ID)
		}
		s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: fmt.Sprintf("Skill loaded: %s (%s)", loaded.Skill.ID, loaded.Skill.SourceLabel)})
		return false, skills.FormatLoadedSkill(loaded) + "\n\n" + rest, "", nil

	case "/mcp":
		snaps := s.MCPStatus()
		if len(snaps) == 0 {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "mcp", Text: "No MCP servers configured. Open Agent Config → MCP tab or add .dodo/mcp.json."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### MCP Servers\n")
		for _, st := range snaps {
			fmt.Fprintf(&sb, "- `%s` [%s · %s] — %d tool(s), %d resource(s), %d prompt(s)",
				st.ID, st.State, st.Source, len(st.Tools), len(st.Resources), len(st.Prompts))
			if st.LastError != "" {
				fmt.Fprintf(&sb, " · error: %s", st.LastError)
			}
			sb.WriteByte('\n')
		}
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/init":
		return false, "Inspect this repository (files, build/test commands, architecture, coding conventions) and draft a concise, high-signal AGENTS.md at the workspace root. Verify all commands exist before writing.", "", nil
	}

	// Support /mcp:<server>:<prompt> [args]: match /mcp: case-insensitively while
	// preserving exact server ID and prompt name casing from the raw command.
	if len(rawCmd) > len("/mcp:") && strings.EqualFold(rawCmd[:len("/mcp:")], "/mcp:") {
		spec := rawCmd[len("/mcp:"):]
		srvID, promptName, ok := strings.Cut(spec, ":")
		if ok && srvID != "" && promptName != "" {
			promptArgs := parseMCPPromptArgs(arg)
			expanded, err := s.GetMCPPrompt(ctx, srvID, promptName, promptArgs)
			if err != nil {
				s.emit(Event{Kind: EventSystemNotice, SystemKind: "error", Text: fmt.Sprintf("MCP prompt %s/%s failed: %v", srvID, promptName, err), IsError: true})
				return true, "", acp.StopReasonEndTurn, nil
			}
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "mcp", Text: fmt.Sprintf("MCP prompt loaded: %s/%s", srvID, promptName)})
			if arg != "" && len(promptArgs) == 0 {
				expanded += "\n\n" + arg
			}
			return false, expanded, "", nil
		}
	}

	// Support direct /<skill-name> [instructions] for enabled user-invocable skills.
	if candidate := strings.TrimPrefix(cmd, "/"); candidate != "" {
		cat := s.ensureSkillsCatalog(ctx)
		if sk, ok := cat.Find(candidate); ok && sk.UserInvocable {
			rest := arg
			if rest == "" {
				rest = fmt.Sprintf("Follow the %s skill instructions for the current workspace context.", sk.ID)
			}
			loaded, err := skills.LoadBody(ctx, s.host.Backend(), sk)
			if err != nil {
				s.emit(Event{Kind: EventSystemNotice, SystemKind: "error", Text: "Skill load failed: " + err.Error(), IsError: true})
				return true, "", acp.StopReasonEndTurn, nil
			}
			s.markSkillLoaded(sk.ID)
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: fmt.Sprintf("Skill loaded: %s (%s)", loaded.Skill.ID, loaded.Skill.SourceLabel)})
			return false, skills.FormatLoadedSkill(loaded) + "\n\n" + rest, "", nil
		}
	}
	return false, "", "", nil
}

func parseMCPPromptArgs(raw string) map[string]string {
	out := map[string]string{}
	for _, field := range strings.Fields(raw) {
		k, v, ok := strings.Cut(field, "=")
		if ok && k != "" {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}

func (s *Session) ensureProjectMemory(ctx context.Context) ProjectMemory {
	s.mu.Lock()
	if s.projectMemLoaded {
		pm := s.projectMem
		s.mu.Unlock()
		return pm
	}
	s.mu.Unlock()
	cat := s.ensureSkillsCatalog(ctx)
	pm := LoadProjectMemoryWithSkills(ctx, s.host, cat)
	if ctx.Err() != nil {
		return pm
	}
	s.mu.Lock()
	s.projectMem = pm
	s.projectMemLoaded = true
	s.mu.Unlock()
	return pm
}

func parseContextTokenArg(raw string) (int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	mult := 1
	switch {
	case strings.HasSuffix(s, "m"):
		mult = 1_000_000
		s = strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "k"):
		mult = 1_000
		s = strings.TrimSuffix(s, "k")
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid context size %q (examples: 128k, 200k, 400k, 1m)", raw)
	}
	tokens := int(val * float64(mult))
	if tokens < config.MinContextWindowTokens || tokens > config.MaxContextWindowTokens {
		return 0, fmt.Errorf("context window %d out of range (must be between %d and %d)", tokens, config.MinContextWindowTokens, config.MaxContextWindowTokens)
	}
	return tokens, nil
}

func (s *Session) cachedRepoMap() string {
	s.mu.Lock()
	rm := s.repoMapCache
	s.mu.Unlock()
	return rm
}

// Warmup preloads project memory, skills metadata, and (when enabled) the
// session-pinned RepoMap in the background so the first prompt avoids cold I/O.
func (s *Session) Warmup(parent context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	pmLoaded := s.projectMemLoaded
	enableRepoMap := s.cfg.EffectiveEnableRepoMap()
	hasRepoMap := s.repoMapCache != ""
	s.mu.Unlock()
	if closed || (pmLoaded && (!enableRepoMap || s.host.IsRemote() || hasRepoMap)) {
		return
	}
	s.warmupMu.Lock()
	if s.warmupDone != nil {
		s.warmupMu.Unlock()
		return
	}
	done := make(chan struct{})
	s.warmupDone = done
	s.warmupMu.Unlock()
	defer func() {
		s.warmupMu.Lock()
		if s.warmupDone == done {
			s.warmupDone = nil
		}
		close(done)
		s.warmupMu.Unlock()
	}()

	runCtx, stop := s.deriveSessionContext(parent)
	defer stop()
	if runCtx.Err() != nil {
		return
	}
	var wg sync.WaitGroup
	if !pmLoaded {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.ensureProjectMemory(runCtx)
		}()
	}
	if enableRepoMap && !s.host.IsRemote() && !hasRepoMap {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ws := s.host.Backend()
			if ws == nil {
				return
			}
			listed, err := ws.ListFiles(runCtx, s.host.WorkspaceRoot())
			if err != nil || runCtx.Err() != nil {
				return
			}
			_ = s.ensureRepoMapWithFiles(runCtx, listed)
		}()
	}
	wg.Wait()
}

func (s *Session) waitWarmup(ctx context.Context) {
	s.warmupMu.Lock()
	done := s.warmupDone
	s.warmupMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Session) ensureRepoMap(ctx context.Context) string {
	return s.ensureRepoMapWithFiles(ctx, nil)
}

func (s *Session) ensureRepoMapWithFiles(ctx context.Context, files []string) string {
	s.mu.Lock()
	if s.repoMapCache != "" {
		rm := s.repoMapCache
		s.mu.Unlock()
		return rm
	}
	s.mu.Unlock()
	rm, err := BuildRepoMapWithFiles(ctx, s.host, nil, files, 2200)
	if err != nil || ctx.Err() != nil {
		return ""
	}
	s.mu.Lock()
	if s.repoMapCache == "" {
		s.repoMapCache = rm
	} else {
		rm = s.repoMapCache
	}
	s.mu.Unlock()
	return rm
}

// Non-message charges are journaled independently of the conversation leaf.
func (s *Session) persistAdditionalUsage(kind string, u llm.Usage) {
	if u == (llm.Usage{}) {
		return
	}
	if _, err := s.Store().Append(SessionNode{Kind: NodeMeta, MetaKind: "usage:" + kind, Usage: &u}); err != nil {
		s.emit(Event{Kind: EventSystemNotice, IsError: true, Text: "Could not persist usage: " + err.Error()})
	}
}

func (s *Session) recordUsage(delta llm.Usage, promptTokens int) {
	s.mu.Lock()
	m, pCfg, mInfo := s.model, s.providerCfg, s.modelInfo
	s.mu.Unlock()
	s.recordUsageForModel(delta, promptTokens, false, m, pCfg, mInfo, 0)
}

func (s *Session) recordUsageForModel(delta llm.Usage, promptTokens int, useEstimate bool, activeModel string, activeProvCfg config.LLMProviderConfig, activeInfo llm.ModelInfo, elapsed time.Duration) {
	s.mu.Lock()
	s.totalUsage.Add(delta)
	if promptTokens > 0 {
		s.lastPromptTokens = promptTokens
		s.promptEstimated = useEstimate
		s.lastCacheReadTokens = delta.CacheReadTokens
	}
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	win := activeInfo.ContextWindow
	if win <= 0 {
		win = s.modelInfo.ContextWindow
	}
	explicitWin := s.explicitContextWindow || s.cfg.ContextWindow > 0 || s.cfg.MaxInputTokens > 0 || llm.KnownContextWindowFull(s.providerID, activeModel, activeProvCfg, s.cfg.ContextWindow, s.cfg.MaxInputTokens) > 0
	s.mu.Unlock()

	dCopy := delta
	tCopy := tot
	var rate float64
	if elapsed > 0 && delta.OutputTokens > 0 {
		rate = float64(delta.OutputTokens) / elapsed.Seconds()
	}
	s.emit(Event{
		OutputTokensPerSecond: rate,
		Kind:                  EventUsageUpdate,
		Usage:                 &dCopy,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

// emit delivers ev to the OnEvent callback. Calls are serialized because
// read-only tool batches execute concurrently; callbacks must not call back
// into methods of this Session that emit (that would self-deadlock).
func (s *Session) emit(ev Event) {
	if s.onEvent == nil {
		return
	}
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.onEvent(ev)
}

func mapStopReason(r string) string {
	switch r {
	case "max_tokens":
		return acp.StopReasonMaxTokens
	case "cancelled":
		return acp.StopReasonCancelled
	case "refusal":
		return acp.StopReasonRefusal
	default:
		return acp.StopReasonEndTurn
	}
}

func summarizeLabel(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 64 {
		return safeUTF8Prefix(line, 64) + "…"
	}
	return line
}
