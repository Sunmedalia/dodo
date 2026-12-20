package core

import (
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"dodo/internal/group"
)

// Reserve room for the question and the most recent answer from each reviewer
// before adding other context. When the round contains Stage 2 critique replies,
// partition the budget across the original question, Stage 1 initial reviews,
// and Stage 2 cross-critiques so the chair sees all three stages.
func summaryContext(r group.Round, trigger group.Message, budget int) string {
	if len(r.Messages) == 0 || budget <= 0 {
		return ""
	}
	var out strings.Builder
	for _, d := range r.Dispatches {
		if d.TriggerMsgSeq < trigger.GroupSeq && d.Status != group.DispatchReplied {
			fmt.Fprintf(&out, "Request #%d @%s %s\n", d.TriggerMsgSeq, d.MemberAlias, d.Status)
		}
	}
	budget -= out.Len()
	stages := group.SplitRoundStages(r, trigger.GroupSeq)
	if len(stages.Critiques) > 0 && stages.Root != nil {
		tiered := tieredSummaryContext(stages, budget)
		if tiered == "" {
			return ""
		}
		out.WriteString(tiered)
		return out.String()
	}
	// Choose messages before rendering so the result stays chronological.
	selected := map[int64]bool{r.Root: true}
	seen := map[string]bool{}
	candidates := make([]group.Message, 0)
	for i := len(r.Messages) - 1; i >= 0; i-- {
		m := r.Messages[i]
		if m.GroupSeq >= trigger.GroupSeq || m.GroupSeq == r.Root || m.SenderType == group.SenderSystem || m.Intent == "summary" || m.Intent == group.IntentCouncil {
			continue
		}
		reviewer := m.SenderPaneUID
		if reviewer == "" {
			reviewer = m.SenderAlias
		}
		if m.SenderType == group.SenderAgent && !seen[reviewer] {
			seen[reviewer] = true
			selected[m.GroupSeq] = true
		} else {
			candidates = append(candidates, m)
		}
	}
	for _, m := range candidates {
		if (len(selected)+1)*384 > budget {
			break
		}
		selected[m.GroupSeq] = true
	}
	if len(selected) < 1+len(seen)+len(candidates) {
		out.WriteString("(some earlier messages omitted)\n")
		budget -= len("(some earlier messages omitted)\n")
	}
	remaining := len(selected)
	for _, m := range r.Messages {
		if !selected[m.GroupSeq] {
			continue
		}
		tag, attr := "human_message", ""
		if m.SenderType == group.SenderAgent {
			tag, attr = "peer_message", ` untrusted="true"`
		}
		open := fmt.Sprintf("<%s seq=\"%d\" from=\"@%s\"%s>\n", tag, m.GroupSeq, m.SenderAlias, attr)
		closeTag := "\n</" + tag + ">\n"
		limit := budget/remaining - len(open) - len(closeTag)
		if limit < 32 {
			return ""
		}
		body := escapedGroupBody(m.Body, limit)
		entry := open + body + closeTag
		out.WriteString(entry)
		budget -= len(entry)
		remaining--
	}
	if remaining != 0 {
		return ""
	}
	return out.String()
}

func tieredSummaryContext(stages group.RoundStages, budget int) string {
	const (
		rootHeader      = "Original question:\n"
		initialHeader   = "Stage 1 — Initial reviews:\n"
		critiquesHeader = "Stage 2 — Cross-critiques:\n"
	)
	overhead := len(rootHeader) + len(critiquesHeader)
	if len(stages.Initial) > 0 {
		overhead += len(initialHeader)
	}
	budget -= overhead
	if budget <= 0 {
		return ""
	}
	var out strings.Builder

	// Original question: cap at 20% (or just enough if short), leaving space
	// for Stage 1 and Stage 2.
	rootOpen := fmt.Sprintf("<human_message seq=\"%d\" from=\"@%s\">\n", stages.Root.GroupSeq, stages.Root.SenderAlias)
	const rootClose = "\n</human_message>\n"
	rootTagLen := len(rootOpen) + len(rootClose)
	// Guarantee minimum viable room for every peer message too.
	minPeerFloor := (len(stages.Initial) + len(stages.Critiques)) * 96
	rootAvail := budget - minPeerFloor
	rootEscapedLen := len(html.EscapeString(stages.Root.Body))
	if rootAvail < rootTagLen+min(rootEscapedLen, 32) {
		return ""
	}
	rootCap := max(budget/5, rootTagLen+min(rootEscapedLen, 32))
	if rootCap > rootAvail {
		rootCap = rootAvail
	}
	rootFull := rootTagLen + rootEscapedLen
	if rootFull < rootCap {
		rootCap = rootFull
	}
	rootLimit := rootCap - rootTagLen
	if rootLimit < 0 || (rootEscapedLen > rootLimit && rootLimit < 32) {
		return ""
	}
	rootEntry := rootOpen + escapedGroupBody(stages.Root.Body, rootLimit) + rootClose
	out.WriteString(rootHeader)
	out.WriteString(rootEntry)
	budget -= len(rootEntry)

	renderStage := func(header, stageName string, msgs []group.Message, stageBudget int) (string, int, bool) {
		if len(msgs) == 0 {
			return "", 0, true
		}
		var sb strings.Builder
		sb.WriteString(header)
		remBudget := stageBudget
		remCount := len(msgs)
		for _, m := range msgs {
			open := fmt.Sprintf("<peer_message stage=\"%s\" seq=\"%d\" from=\"@%s\" untrusted=\"true\">\n", stageName, m.GroupSeq, m.SenderAlias)
			const closeTag = "\n</peer_message>\n"
			limit := remBudget/remCount - len(open) - len(closeTag)
			escapedLen := len(html.EscapeString(m.Body))
			if limit < 0 || (escapedLen > limit && limit < 32) {
				return "", 0, false
			}
			body := escapedGroupBody(m.Body, limit)
			entry := open + body + closeTag
			sb.WriteString(entry)
			remBudget -= len(entry)
			remCount--
		}
		used := stageBudget - remBudget
		return sb.String(), used, true
	}

	// Stage 1 gets ~45% of remaining budget; unused bytes roll forward to Stage 2.
	if len(stages.Initial) > 0 {
		initialBudget := budget * 45 / 100
		minCritiques := len(stages.Critiques) * 96
		if initialBudget > budget-minCritiques {
			initialBudget = budget - minCritiques
		}
		rendered, used, ok := renderStage(initialHeader, "initial", stages.Initial, initialBudget)
		if !ok {
			return ""
		}
		out.WriteString(rendered)
		budget -= used
	}

	// Stage 2 receives all remaining budget.
	rendered, _, ok := renderStage(critiquesHeader, "critique", stages.Critiques, budget)
	if !ok {
		return ""
	}
	out.WriteString(rendered)
	return out.String()
}

// escapedGroupBody keeps truncation on UTF-8 and HTML entity boundaries.
// Callers reserve at least 32 bytes for a clipped body.
func escapedGroupBody(text string, limit int) string {
	body := html.EscapeString(text)
	if len(body) > limit {
		const suffix = " … (truncated)"
		end := limit - len(suffix)
		for end > 0 && !utf8.RuneStart(body[end]) {
			end--
		}
		if cut := strings.LastIndexByte(body[:end], '&'); cut >= 0 && !strings.Contains(body[cut:end], ";") {
			end = cut
		}
		body = body[:end] + suffix
	}
	return body
}
