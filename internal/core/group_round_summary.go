package core

import (
	"context"
	"fmt"
	"html"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/group"
)

const (
	groupRoundSummariesMaxBytes     = 2048
	groupRoundSummaryAutoMaxBytes   = 1200
	groupRoundSummaryManualMaxBytes = 2048
	groupRoundSummaryLLMTimeout     = 20 * time.Second
	groupRoundSummaryLLMMaxTokens   = 512
	groupRoundSummariesFetchLimit   = 50
	groupRoundSummariesHeader       = "\n<group_round_summaries>\nEarlier round summaries (reference only):\n"
	groupRoundSummariesFooter       = "</group_round_summaries>\n"
)

type roundSummariesResult struct {
	block string
	count int
}

func truncateRoundSummaryUTF8(s string, maxBytes int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

func compactSummarySnippet(raw string, maxBytes int) string {
	raw = strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	if raw == "" || maxBytes <= 0 {
		return ""
	}
	escaped := compressVerboseHistoryBody(raw, maxBytes)
	escaped = compactEscapedBody(escaped, maxBytes)
	plain := html.UnescapeString(escaped)
	plain = strings.Join(strings.Fields(plain), " ")
	return truncateRoundSummaryUTF8(plain, maxBytes)
}

func (d *groupDispatcher) onDispatchEventForRoundSummary(groupID, detail, text string) {
	if d == nil || d.engine == nil || strings.TrimSpace(groupID) == "" || d.ctx.Err() != nil {
		return
	}
	if !group.IsTerminalDispatchStatus(detail) {
		return
	}

	var roundRef string
	dispID := strings.TrimSpace(text)
	if strings.HasPrefix(dispID, "gdsp_") {
		if disp, err := d.engine.Store().GetDispatch(dispID); err == nil && disp.GroupID == groupID {
			roundRef = disp.TriggerMsgCode
			if detail == group.DispatchReplied && disp.ReplyMsgSeq > 0 {
				if trig, terr := d.engine.Store().GetMessageByRef(groupID, disp.TriggerMsgCode); terr == nil && trig.Intent == "summary" && trig.RoundSeq > 0 {
					if replyMsg, rerr := d.engine.Store().GetMessageByRef(groupID, fmt.Sprint(disp.ReplyMsgSeq)); rerr == nil {
						bounded := truncateRoundSummaryUTF8(replyMsg.Body, groupRoundSummaryManualMaxBytes)
						if bounded != "" {
							if uerr := d.engine.Store().UpsertRoundSummary(groupID, group.StoredRoundSummary{
								RoundSeq:    trig.RoundSeq,
								Source:      "summarize",
								SummaryText: bounded,
								SourceCode:  replyMsg.Code,
							}); uerr == nil {
								d.mgr.publishGroupEvent("group.updated", groupID, "", "round_summary", fmt.Sprintf("#%d", trig.RoundSeq))
							}
						}
					}
					return
				}
			}
		}
	}

	g, err := d.engine.Store().GetGroup(groupID)
	if err != nil || g.Archived || !g.Policy.Normalize().AutoRoundSummary {
		return
	}

	d.mu.Lock()
	if d.stopped || d.ctx.Err() != nil {
		d.mu.Unlock()
		return
	}
	d.wg.Add(1)
	d.mu.Unlock()

	go func() {
		defer d.wg.Done()
		d.maybeGenerateAutoRoundSummary(groupID, roundRef)
	}()
}

func (d *groupDispatcher) maybeGenerateAutoRoundSummary(groupID, roundRef string) {
	if d == nil || d.engine == nil || d.ctx.Err() != nil {
		return
	}
	g, err := d.engine.Store().GetGroup(groupID)
	if err != nil || g.Archived {
		return
	}
	pol := g.Policy.Normalize()
	if !pol.AutoRoundSummary {
		return
	}

	r, err := d.engine.Store().Round(g.ID, roundRef)
	if err != nil && roundRef != "" {
		r, err = d.engine.Store().Round(g.ID, "")
	}
	if err != nil || len(r.Messages) == 0 || r.Active > 0 || r.Replied == 0 || r.LoopGuard.Paused {
		return
	}
	if activeGoal, _ := d.engine.Store().ActiveGroupGoal(g.ID, r.Root); activeGoal != nil {
		return
	}

	lastMsg := r.Messages[len(r.Messages)-1]
	if existing, err := d.engine.Store().GetRoundSummary(g.ID, r.Root); err == nil && existing != nil {
		if existing.Source == "summarize" || existing.SourceCode == lastMsg.Code {
			return
		}
	}

	key := fmt.Sprintf("%s:%d", g.ID, r.Root)
	d.mu.Lock()
	if d.stopped || d.ctx.Err() != nil || d.summarizing[key] {
		d.mu.Unlock()
		return
	}
	d.summarizing[key] = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.summarizing, key)
		d.mu.Unlock()
	}()

	summaryText, ok := d.tryLLMRoundSummary(d.ctx, g, r)
	if !ok || strings.TrimSpace(summaryText) == "" {
		summaryText = buildExtractiveRoundSummary(r)
	}
	summaryText = truncateRoundSummaryUTF8(summaryText, groupRoundSummaryAutoMaxBytes)
	if summaryText == "" || d.ctx.Err() != nil {
		return
	}

	// Re-verify round state hasn't been cleared or superseded by /summarize while generating.
	curRound, err := d.engine.Store().Round(g.ID, fmt.Sprint(r.Root))
	if err != nil || len(curRound.Messages) == 0 || curRound.Messages[0].Code != r.Messages[0].Code || curRound.Active > 0 {
		return
	}
	if existing, err := d.engine.Store().GetRoundSummary(g.ID, r.Root); err == nil && existing != nil {
		if existing.Source == "summarize" || existing.SourceCode == lastMsg.Code {
			return
		}
	}

	if err := d.engine.Store().UpsertRoundSummary(g.ID, group.StoredRoundSummary{
		RoundSeq:    r.Root,
		Source:      "auto",
		SummaryText: summaryText,
		SourceCode:  lastMsg.Code,
	}); err == nil {
		d.mgr.publishGroupEvent("group.updated", g.ID, "", "round_summary", fmt.Sprintf("#%d", r.Root))
	}
}

func (d *groupDispatcher) tryLLMRoundSummary(ctx context.Context, g group.Group, r group.Round) (string, bool) {
	if d == nil || d.mgr == nil {
		return "", false
	}
	d.mgr.mu.RLock()
	cfg := d.mgr.cfg
	d.mgr.mu.RUnlock()

	na := cfg.NativeAgent
	compModel := strings.TrimSpace(na.CompactionModel)
	cpID := strings.TrimSpace(na.CompactionProvider)
	if compModel == "" && cpID == "" {
		return "", false
	}

	var provCfg config.LLMProviderConfig
	if cpID != "" {
		var ok bool
		provCfg, ok = na.EffectiveProviderConfig(cpID)
		if !ok || provCfg.Disabled {
			return "", false
		}
		if compModel == "" {
			compModel = na.DefaultModelForProvider(cpID)
		}
	} else {
		var activeModel string
		cpID, provCfg, activeModel = config.ResolveActiveNativeProvider(na, cfg.AgentSecrets)
		if compModel == "" {
			compModel = activeModel
		}
	}
	if cpID == "" || compModel == "" {
		return "", false
	}
	apiKey, _ := config.ResolveProviderAPIKey(cpID, provCfg, cfg.AgentSecrets)
	prov, err := llm.NewProvider(cpID, config.ExpandProviderConfigHeaders(provCfg, cfg.AgentSecrets), apiKey, "")
	if err != nil {
		return "", false
	}

	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Group #%s round #%d:\n", g.Name, r.Root)
	for _, m := range r.Messages {
		if m.SenderType == group.SenderSystem {
			continue
		}
		snip := compactSummarySnippet(m.Body, 400)
		if snip == "" {
			continue
		}
		tag := m.SenderType
		if m.Intent != "" {
			tag += "/" + m.Intent
		}
		fmt.Fprintf(&prompt, "- @%s (%s, #%d): %s\n", m.SenderAlias, tag, m.GroupSeq, snip)
	}
	for _, disp := range r.Dispatches {
		if disp.Status != group.DispatchReplied && disp.Status != group.DispatchSkipped {
			fmt.Fprintf(&prompt, "- Dispatch @%s: %s\n", disp.MemberAlias, disp.Status)
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, groupRoundSummaryLLMTimeout)
	defer cancel()

	req := llm.StreamRequest{
		Model: compModel,
		SystemSections: []llm.SystemSection{{
			Text: "Summarize this settled multi-agent round concisely (under 900 bytes) using these sections:\nConclusion:\nKey files:\nOpen items:",
		}},
		Messages: []llm.Message{{
			Role:  llm.RoleUser,
			Parts: []llm.ContentPart{{Type: "text", Text: truncateRoundSummaryUTF8(prompt.String(), 4096)}},
		}},
		MaxOutputTokens: groupRoundSummaryLLMMaxTokens,
	}
	var out strings.Builder
	_, _, err = prov.Stream(callCtx, req, func(ev llm.StreamEvent) {
		if ev.Kind == llm.EventTextDelta {
			out.WriteString(ev.Text)
		}
	})
	if err != nil {
		return "", false
	}
	cleaned := truncateRoundSummaryUTF8(out.String(), groupRoundSummaryAutoMaxBytes)
	if cleaned == "" {
		return "", false
	}
	return cleaned, true
}

func buildExtractiveRoundSummary(r group.Round) string {
	if len(r.Messages) == 0 {
		return ""
	}
	var b strings.Builder

	root := r.Messages[0]
	if q := compactSummarySnippet(root.Body, 220); q != "" {
		fmt.Fprintf(&b, "Question (@%s): %s\n", root.SenderAlias, q)
	}

	// Latest reply per agent alias in order of latest appearance.
	latestByAlias := make(map[string]group.Message)
	var aliasOrder []string
	for _, m := range r.Messages {
		if m.SenderType != group.SenderAgent || m.Intent == "summary" {
			continue
		}
		key := group.NormalizeAlias(m.SenderAlias)
		if key == "" {
			continue
		}
		if _, exists := latestByAlias[key]; !exists {
			aliasOrder = append(aliasOrder, key)
		}
		latestByAlias[key] = m
	}
	if len(aliasOrder) > 0 {
		b.WriteString("Replies:\n")
		for _, key := range aliasOrder {
			m := latestByAlias[key]
			snip := compactSummarySnippet(m.Body, 220)
			if snip == "" {
				continue
			}
			fmt.Fprintf(&b, "- @%s: %s\n", m.SenderAlias, snip)
		}
	}

	var files []string
	seenFiles := make(map[string]bool)
	var decisions []string
	for _, m := range r.Messages {
		for _, att := range m.Attachments {
			ref := att.Path
			if att.StartLine > 0 {
				if att.EndLine > att.StartLine {
					ref = fmt.Sprintf("%s:L%d-%d", att.Path, att.StartLine, att.EndLine)
				} else {
					ref = fmt.Sprintf("%s:L%d", att.Path, att.StartLine)
				}
			}
			if ref != "" && !seenFiles[ref] {
				seenFiles[ref] = true
				files = append(files, ref)
			}
		}
		if m.SenderType == group.SenderHuman && m.Intent == "decision" {
			if snip := compactSummarySnippet(m.Body, 200); snip != "" {
				decisions = append(decisions, fmt.Sprintf("#%d %s", m.GroupSeq, snip))
			}
		}
	}
	if len(files) > 0 {
		fmt.Fprintf(&b, "Key files: %s\n", strings.Join(files, ", "))
	}
	if len(decisions) > 0 {
		fmt.Fprintf(&b, "Decisions: %s\n", strings.Join(decisions, "; "))
	}

	latestDisp := make(map[string]group.Dispatch)
	var dispOrder []string
	for _, disp := range r.Dispatches {
		if _, seen := latestDisp[disp.MemberAlias]; !seen {
			dispOrder = append(dispOrder, disp.MemberAlias)
		}
		latestDisp[disp.MemberAlias] = disp
	}
	var openItems []string
	for _, alias := range dispOrder {
		disp := latestDisp[alias]
		if disp.Status == group.DispatchReplied || disp.Status == group.DispatchSkipped {
			continue
		}
		openItems = append(openItems, fmt.Sprintf("@%s (%s)", disp.MemberAlias, disp.Status))
	}
	if len(openItems) > 0 {
		fmt.Fprintf(&b, "Open items: %s\n", strings.Join(openItems, ", "))
	}

	return truncateRoundSummaryUTF8(b.String(), groupRoundSummaryAutoMaxBytes)
}

func (d *groupDispatcher) renderGroupRoundSummaries(g group.Group, trigger group.Message, pol group.GroupPolicy, maxBudget int) roundSummariesResult {
	if d == nil || d.engine == nil || trigger.RoundSeq <= 1 || maxBudget <= 0 {
		return roundSummariesResult{}
	}
	keepRaw := pol.RoundSummaryKeepRawRounds
	if keepRaw <= 0 {
		keepRaw = 2
	}
	recentRounds, err := d.engine.Store().ListRecentRounds(g.ID, keepRaw+4)
	if err != nil {
		return roundSummariesResult{}
	}
	var eligible []group.RoundSummary
	for _, rr := range recentRounds {
		if rr.RootSeq <= trigger.RoundSeq {
			eligible = append(eligible, rr)
		}
	}
	var cutoff int64
	if len(eligible) >= keepRaw {
		cutoff = eligible[keepRaw-1].RootSeq
	}

	stored, err := d.engine.Store().ListRecentRoundSummaries(g.ID, trigger.RoundSeq, groupRoundSummariesFetchLimit)
	if err != nil || len(stored) == 0 {
		return roundSummariesResult{}
	}
	var selected []group.StoredRoundSummary
	for _, s := range stored {
		if (cutoff > 0 && s.RoundSeq < cutoff) || (s.Source == "summarize" && s.RoundSeq < trigger.RoundSeq) {
			selected = append(selected, s)
		}
	}
	if len(selected) == 0 {
		return roundSummariesResult{}
	}

	quota := min(pol.ContextMaxBytes/5, groupRoundSummariesMaxBytes)
	quota = min(quota, maxBudget)
	remaining := quota - len(groupRoundSummariesHeader) - len(groupRoundSummariesFooter)
	if quota <= 0 || remaining <= 0 {
		return roundSummariesResult{}
	}

	var entries []string
	total := len(selected)
	for i := len(selected) - 1; i >= 0; i-- {
		s := selected[i]
		open := fmt.Sprintf("<round_summary round=\"#%d\" source=\"%s\">\n", s.RoundSeq, html.EscapeString(s.Source))
		closeTag := "\n</round_summary>\n"
		omittedReserve := 0
		if omittedAfter := total - (len(entries) + 1); omittedAfter > 0 {
			omittedReserve = len(fmt.Sprintf("(%d earlier round summary(ies) omitted)\n", omittedAfter))
		}
		escaped := html.EscapeString(s.SummaryText)
		fullLen := len(open) + len(escaped) + len(closeTag)
		if fullLen+omittedReserve <= remaining {
			entries = append(entries, open+escaped+closeTag)
			remaining -= fullLen
			continue
		}
		if len(entries) == 0 {
			limit := remaining - omittedReserve - len(open) - len(closeTag)
			if limit < 32 {
				return roundSummariesResult{}
			}
			entry := open + escapedGroupBody(s.SummaryText, limit) + closeTag
			entries = append(entries, entry)
			remaining -= len(entry)
		}
		break
	}
	if len(entries) == 0 {
		return roundSummariesResult{}
	}

	var b strings.Builder
	b.WriteString(groupRoundSummariesHeader)
	if omitted := total - len(entries); omitted > 0 {
		fmt.Fprintf(&b, "(%d earlier round summary(ies) omitted)\n", omitted)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		b.WriteString(entries[i])
	}
	b.WriteString(groupRoundSummariesFooter)
	return roundSummariesResult{block: b.String(), count: len(entries)}
}
