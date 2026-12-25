package groupctx

import (
	"fmt"
	"html"
	"strings"

	"dodo/internal/group"
	"dodo/internal/textutil"
)

const (
	DecisionsMaxBytes           = 2048
	DecisionsFetchLimit         = 100
	DecisionsHeader             = "\n<group_decisions>\nPinned human decisions (authoritative; follow unless superseded):\n"
	DecisionsFooter             = "</group_decisions>\n"
	RoundSummariesMaxBytes      = 2048
	RoundSummaryAutoMaxBytes    = 1200
	RoundSummaryManualMaxBytes  = 2048
	RoundSummariesFetchLimit    = 50
	RoundSummariesHeader        = "\n<group_round_summaries>\nEarlier round summaries (reference only):\n"
	RoundSummariesFooter        = "</group_round_summaries>\n"
)

// PinnedDecisionsResult holds the rendered pinned decisions block and the
// sequence numbers included so history rendering can deduplicate them.
type PinnedDecisionsResult struct {
	Block    string
	Injected map[int64]bool
}

// RenderPinnedDecisions formats authoritative pinned human decisions prior to
// trigger within the policy quota.
func RenderPinnedDecisions(store *group.Store, g group.Group, trigger group.Message, pol group.GroupPolicy) PinnedDecisionsResult {
	if store == nil || trigger.GroupSeq <= 1 {
		return PinnedDecisionsResult{}
	}
	quota := min(pol.ContextMaxBytes/5, DecisionsMaxBytes)
	remaining := quota - len(DecisionsHeader) - len(DecisionsFooter)
	if quota <= 0 || remaining <= 0 {
		return PinnedDecisionsResult{}
	}
	msgs, total, err := store.PinnedDecisions(g.ID, trigger.GroupSeq, DecisionsFetchLimit)
	if err != nil || len(msgs) == 0 {
		return PinnedDecisionsResult{}
	}

	var entries []string
	injected := make(map[int64]bool, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		open := fmt.Sprintf("<decision seq=\"%d\" round=\"#%d\" code=\"%s\" from=\"@%s\">\n", m.GroupSeq, m.RoundSeq, m.Code, html.EscapeString(m.SenderAlias))
		closeTag := "\n</decision>\n"
		omittedReserve := 0
		if omittedAfter := total - (len(entries) + 1); omittedAfter > 0 {
			omittedReserve = len(fmt.Sprintf("(%d earlier decision(s) omitted)\n", omittedAfter))
		}
		escaped := html.EscapeString(m.Body)
		fullLen := len(open) + len(escaped) + len(closeTag)
		if fullLen+omittedReserve <= remaining {
			entries = append(entries, open+escaped+closeTag)
			injected[m.GroupSeq] = true
			remaining -= fullLen
			continue
		}
		if len(entries) == 0 {
			limit := remaining - omittedReserve - len(open) - len(closeTag)
			if limit < 32 {
				return PinnedDecisionsResult{}
			}
			entry := open + EscapedBody(m.Body, limit) + closeTag
			entries = append(entries, entry)
			injected[m.GroupSeq] = true
			remaining -= len(entry)
		}
		break
	}
	if len(entries) == 0 {
		return PinnedDecisionsResult{}
	}

	var b strings.Builder
	b.WriteString(DecisionsHeader)
	if omitted := total - len(entries); omitted > 0 {
		fmt.Fprintf(&b, "(%d earlier decision(s) omitted)\n", omitted)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		b.WriteString(entries[i])
	}
	b.WriteString(DecisionsFooter)
	return PinnedDecisionsResult{Block: b.String(), Injected: injected}
}

// RoundSummariesResult holds the rendered prior-round summaries block and count.
type RoundSummariesResult struct {
	Block string
	Count int
}

// TruncateRoundSummaryUTF8 trims and truncates s to at most maxBytes on a UTF-8 boundary.
func TruncateRoundSummaryUTF8(s string, maxBytes int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if maxBytes <= 0 || s == "" {
		return ""
	}
	return strings.TrimSpace(textutil.TruncateBytes(s, maxBytes))
}

// CompactSummarySnippet compacts raw message text into a single-line snippet
// bounded by maxBytes.
func CompactSummarySnippet(raw string, maxBytes int) string {
	raw = strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	if raw == "" || maxBytes <= 0 {
		return ""
	}
	escaped := CompressVerboseHistoryBody(raw, maxBytes)
	escaped = CompactEscapedBody(escaped, maxBytes)
	plain := html.UnescapeString(escaped)
	plain = strings.Join(strings.Fields(plain), " ")
	return TruncateRoundSummaryUTF8(plain, maxBytes)
}

// BuildExtractiveRoundSummary constructs a bounded deterministic summary of a
// settled round without invoking an LLM.
func BuildExtractiveRoundSummary(r group.Round) string {
	if len(r.Messages) == 0 {
		return ""
	}
	var b strings.Builder

	root := r.Messages[0]
	if q := CompactSummarySnippet(root.Body, 220); q != "" {
		fmt.Fprintf(&b, "Question (@%s): %s\n", root.SenderAlias, q)
	}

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
			snip := CompactSummarySnippet(m.Body, 220)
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
			if snip := CompactSummarySnippet(m.Body, 200); snip != "" {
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

	return TruncateRoundSummaryUTF8(b.String(), RoundSummaryAutoMaxBytes)
}

// RenderRoundSummaries formats stored summaries of prior rounds bounded by policy
// quota and maxBudget.
func RenderRoundSummaries(store *group.Store, g group.Group, trigger group.Message, pol group.GroupPolicy, maxBudget int) RoundSummariesResult {
	if store == nil || trigger.RoundSeq <= 1 || maxBudget <= 0 {
		return RoundSummariesResult{}
	}
	keepRaw := pol.RoundSummaryKeepRawRounds
	if keepRaw <= 0 {
		keepRaw = 2
	}
	cutoff, err := store.RoundSummaryCutoff(g.ID, trigger.RoundSeq, keepRaw)
	if err != nil {
		return RoundSummariesResult{}
	}

	stored, err := store.ListRecentRoundSummaries(g.ID, trigger.RoundSeq, RoundSummariesFetchLimit)
	if err != nil || len(stored) == 0 {
		return RoundSummariesResult{}
	}
	var selected []group.StoredRoundSummary
	for _, s := range stored {
		if (cutoff > 0 && s.RoundSeq < cutoff) || (s.Source == "summarize" && s.RoundSeq < trigger.RoundSeq) {
			selected = append(selected, s)
		}
	}
	if len(selected) == 0 {
		return RoundSummariesResult{}
	}

	quota := min(pol.ContextMaxBytes/5, RoundSummariesMaxBytes)
	quota = min(quota, maxBudget)
	remaining := quota - len(RoundSummariesHeader) - len(RoundSummariesFooter)
	if quota <= 0 || remaining <= 0 {
		return RoundSummariesResult{}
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
				return RoundSummariesResult{}
			}
			entry := open + EscapedBody(s.SummaryText, limit) + closeTag
			entries = append(entries, entry)
			remaining -= len(entry)
		}
		break
	}
	if len(entries) == 0 {
		return RoundSummariesResult{}
	}

	var b strings.Builder
	b.WriteString(RoundSummariesHeader)
	if omitted := total - len(entries); omitted > 0 {
		fmt.Fprintf(&b, "(%d earlier round summary(ies) omitted)\n", omitted)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		b.WriteString(entries[i])
	}
	b.WriteString(RoundSummariesFooter)
	return RoundSummariesResult{Block: b.String(), Count: len(entries)}
}
