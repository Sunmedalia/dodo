package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/groupctx"
	"dodo/internal/group"
)

const (
	groupRoundSummaryAutoMaxBytes   = groupctx.RoundSummaryAutoMaxBytes
	groupRoundSummaryManualMaxBytes = groupctx.RoundSummaryManualMaxBytes
	groupRoundSummaryLLMTimeout     = 20 * time.Second
	groupRoundSummaryLLMMaxTokens   = 512
)

type roundSummariesResult struct {
	block string
	count int
}

func truncateRoundSummaryUTF8(s string, maxBytes int) string {
	return groupctx.TruncateRoundSummaryUTF8(s, maxBytes)
}

func compactSummarySnippet(raw string, maxBytes int) string {
	return groupctx.CompactSummarySnippet(raw, maxBytes)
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
								d.svc.publishGroupEvent("group.updated", groupID, "", "round_summary", fmt.Sprintf("#%d", trig.RoundSeq))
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
		d.svc.publishGroupEvent("group.updated", g.ID, "", "round_summary", fmt.Sprintf("#%d", r.Root))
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

	sumBackend, ok := d.mgr.AgentBackendFor(config.NativeAgentID).(SummaryBackend)
	if !ok || sumBackend == nil {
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

	rawOut, err := sumBackend.Summarize(callCtx, SummaryRequest{
		Config:          cfg,
		ProviderID:      cpID,
		Model:           compModel,
		SystemPrompt:    "Summarize this settled multi-agent round concisely (under 900 bytes) using these sections:\nConclusion:\nKey files:\nOpen items:",
		UserPrompt:      truncateRoundSummaryUTF8(prompt.String(), 4096),
		MaxOutputTokens: groupRoundSummaryLLMMaxTokens,
	})
	if err != nil {
		return "", false
	}
	cleaned := truncateRoundSummaryUTF8(rawOut, groupRoundSummaryAutoMaxBytes)
	if cleaned == "" {
		return "", false
	}
	return cleaned, true
}

func buildExtractiveRoundSummary(r group.Round) string {
	return groupctx.BuildExtractiveRoundSummary(r)
}

func (d *groupDispatcher) renderGroupRoundSummaries(g group.Group, trigger group.Message, pol group.GroupPolicy, maxBudget int) roundSummariesResult {
	if d == nil || d.engine == nil {
		return roundSummariesResult{}
	}
	res := groupctx.RenderRoundSummaries(d.engine.Store(), g, trigger, pol, maxBudget)
	return roundSummariesResult{block: res.Block, count: res.Count}
}
