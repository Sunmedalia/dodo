package core

import (
	"html"
	"strings"
	"unicode/utf8"

	"dodo/internal/group"
)

// Keep the original question, explicit parent and recent contributions in
// chronological order. Share the remaining bytes across long answers after
// short ones are paid for, so one reviewer cannot displace all the others.
func compactGroupHistory(msgs []group.Message, trigger group.Message, budget int) string {
	type entry struct {
		open, close, body string
		limit             int
	}
	entries := make([]entry, len(msgs))
	left := budget
	count := 0
	reserve := func(i int) {
		if entries[i].open != "" {
			return
		}
		m := msgs[i]
		open, closeTag := historyMessageTags(m)
		body := html.EscapeString(m.Body)
		floor := min(64, len(body))
		cost := len(open) + len(closeTag) + floor
		if left < cost {
			return
		}
		entries[i] = entry{open, closeTag, body, floor}
		left -= cost
		count++
	}
	for _, seq := range []int64{trigger.ReplyToSeq, trigger.RoundSeq} {
		for i, m := range msgs {
			if m.GroupSeq == seq {
				reserve(i)
				break
			}
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		reserve(i)
	}
	var b strings.Builder
	const omitted = "(earlier messages omitted)\n"
	if count < len(msgs) && left >= len(omitted) {
		b.WriteString(omitted)
		left -= len(omitted)
	}
	for left > 0 {
		long := 0
		for _, e := range entries {
			if len(e.body) > e.limit {
				long++
			}
		}
		if long == 0 {
			break
		}
		share := max(1, left/long)
		for i := len(entries) - 1; i >= 0; i-- {
			e := &entries[i]
			n := min(left, share, len(e.body)-e.limit)
			e.limit += n
			left -= n
		}
	}
	for _, e := range entries {
		if e.open == "" {
			continue
		}
		b.WriteString(e.open)
		b.WriteString(compactEscapedBody(e.body, e.limit))
		b.WriteString(e.close)
	}
	return b.String()
}

// Preserve conclusions at the end of a long message. Never split an HTML
// entity or a UTF-8 rune, even when the source contains markup.
func compactEscapedBody(body string, limit int) string {
	if len(body) <= limit {
		return body
	}
	const gap = " … (truncated) … "
	room := limit - len(gap)
	if room < 2 {
		return ""
	}
	head := room - room/3
	tail := len(body) - room/3
	for head > 0 && !utf8.RuneStart(body[head]) {
		head--
	}
	for tail < len(body) && !utf8.RuneStart(body[tail]) {
		tail++
	}
	if i := strings.LastIndexByte(body[:head], '&'); i >= 0 && !strings.Contains(body[i:head], ";") {
		head = i
	}
	if i := strings.LastIndexByte(body[:tail], '&'); i >= 0 && !strings.Contains(body[i:tail], ";") {
		if end := strings.IndexByte(body[tail:], ';'); end >= 0 {
			tail += end + 1
		}
	}
	return body[:head] + gap + body[tail:]
}
