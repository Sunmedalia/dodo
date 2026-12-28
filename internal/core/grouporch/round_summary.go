package grouporch

import (
	"fmt"
	"strings"

	"dodo/internal/core/groupctx"
	"dodo/internal/group"
)

const (
	groupRoundSummaryAutoMaxBytes   = groupctx.RoundSummaryAutoMaxBytes
	groupRoundSummaryManualMaxBytes = groupctx.RoundSummaryManualMaxBytes
)

func truncateRoundSummaryUTF8(s string, maxBytes int) string {
	return groupctx.TruncateRoundSummaryUTF8(s, maxBytes)
}

func compactSummarySnippet(raw string, maxBytes int) string {
	return groupctx.CompactSummarySnippet(raw, maxBytes)
}

func (d *Dispatcher) onDispatchEventForRoundSummary(groupID, detail, text string) {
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

func (d *Dispatcher) maybeGenerateAutoRoundSummary(groupID, roundRef string) {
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

	summaryText := truncateRoundSummaryUTF8(groupctx.BuildExtractiveRoundSummary(r), groupRoundSummaryAutoMaxBytes)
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
