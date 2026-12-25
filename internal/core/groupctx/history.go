package groupctx

import (
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"dodo/internal/group"
)

// HistoryMessageTags returns the XML open/close tags for a message inside a
// group discussion context block.
func HistoryMessageTags(m group.Message) (string, string) {
	tag := "human_message"
	extra := ""
	if m.SenderType == group.SenderAgent {
		tag = "peer_message"
		extra = ` untrusted="true"`
	} else if m.SenderType == group.SenderSystem {
		tag = "system_message"
		if m.Intent == "task" {
			extra = ` untrusted="true"`
		}
	}
	open := fmt.Sprintf("<%s seq=\"%d\" code=\"%s\" from=\"@%s\"%s>\n", tag, m.GroupSeq, m.Code, html.EscapeString(m.SenderAlias), extra)
	closeTag := "\n</" + tag + ">\n"
	return open, closeTag
}

// CompactHistory keeps the original question, explicit parent, and recent
// contributions in chronological order while sharing remaining bytes fairly
// across long answers after short ones are paid for.
func CompactHistory(msgs []group.Message, trigger group.Message, budget int) string {
	type entry struct {
		open, close, body, raw string
		limit                  int
	}
	entries := make([]entry, len(msgs))
	left := budget
	count := 0
	reserve := func(i, floorCap int) {
		if entries[i].open != "" {
			return
		}
		m := msgs[i]
		open, closeTag := HistoryMessageTags(m)
		body := html.EscapeString(m.Body)
		floor := min(floorCap, len(body))
		cost := len(open) + len(closeTag) + floor
		if left < cost {
			return
		}
		entries[i] = entry{open, closeTag, body, m.Body, floor}
		left -= cost
		count++
	}
	anchorFloor := 64
	if budget >= 600 {
		anchorFloor = 200
	}
	for _, seq := range []int64{trigger.ReplyToSeq, trigger.RoundSeq} {
		for i, m := range msgs {
			if m.GroupSeq == seq {
				reserve(i, anchorFloor)
				break
			}
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		reserve(i, 64)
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
		body := e.body
		if len(body) > e.limit {
			body = CompressVerboseHistoryBody(e.raw, e.limit)
		}
		b.WriteString(CompactEscapedBody(body, e.limit))
		b.WriteString(e.close)
	}
	return b.String()
}

// CompressVerboseHistoryBody strips redundant whitespace and large interior
// fenced code blocks only when a message exceeds its allocated budget, keeping
// prose arguments, file:line citations, and conclusions intact.
func CompressVerboseHistoryBody(raw string, limit int) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var collapsed []string
	blankRun := 0
	for _, ln := range lines {
		ln = strings.TrimRight(ln, " \t")
		if ln == "" {
			blankRun++
			if blankRun >= 2 {
				continue
			}
		} else {
			blankRun = 0
		}
		collapsed = append(collapsed, ln)
	}
	step1 := strings.TrimSpace(strings.Join(collapsed, "\n"))
	esc1 := html.EscapeString(step1)
	if len(esc1) <= limit {
		return esc1
	}
	var out []string
	var block []string
	inFence := false
	fenceTicks := 0
	countTicks := func(s string) int {
		t := strings.TrimLeft(s, " \t")
		n := 0
		for n < len(t) && t[n] == '`' {
			n++
		}
		return n
	}
	for _, ln := range collapsed {
		ticks := countTicks(ln)
		if !inFence {
			if ticks >= 3 {
				inFence = true
				fenceTicks = ticks
				block = block[:0]
				out = append(out, ln)
				continue
			}
			out = append(out, ln)
			continue
		}
		if ticks >= fenceTicks && strings.TrimSpace(strings.TrimLeft(ln, " \t`")) == "" {
			if len(block) >= 8 {
				out = append(out, fmt.Sprintf("[code block omitted: %d lines]", len(block)))
			} else {
				out = append(out, block...)
			}
			out = append(out, ln)
			inFence = false
			fenceTicks = 0
			block = block[:0]
			continue
		}
		block = append(block, ln)
	}
	if inFence {
		if len(block) >= 8 {
			out = append(out, fmt.Sprintf("[code block omitted: %d lines]", len(block)))
		} else {
			out = append(out, block...)
		}
	}
	return html.EscapeString(strings.TrimSpace(strings.Join(out, "\n")))
}

// CompactEscapedBody preserves conclusions at the end of a long message while
// never splitting an HTML entity or a UTF-8 rune.
func CompactEscapedBody(body string, limit int) string {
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
