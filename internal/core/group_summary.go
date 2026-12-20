package core

import (
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"dodo/internal/group"
)

// Reserve room for the question and the most recent answer from each reviewer
// before adding other context. A single long answer must never crowd them out.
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
	// Choose messages before rendering so the result stays chronological.
	selected := map[int64]bool{r.Root: true}
	seen := map[string]bool{}
	candidates := make([]group.Message, 0)
	for i := len(r.Messages) - 1; i >= 0; i-- {
		m := r.Messages[i]
		if m.GroupSeq >= trigger.GroupSeq || m.GroupSeq == r.Root || m.SenderType == group.SenderSystem || m.Intent == "summary" {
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
