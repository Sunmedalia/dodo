package llm

import "strings"

// thinkTagSplitter separates inline <think>...</think> reasoning emitted by
// open-weight reasoning models (e.g. DeepSeek-R1, Qwen3) across streaming chunks.
type thinkTagSplitter struct {
	inThink bool
	inFence bool
	pending string
}

type thinkSegment struct {
	isThink     bool
	text        string
	closedThink bool
}

func (s *thinkTagSplitter) Push(chunk string) (think, text string) {
	think, text, _ = s.PushWithClose(chunk)
	return think, text
}

func (s *thinkTagSplitter) PushWithClose(chunk string) (think, text string, closedThink bool) {
	var tBuf, oBuf strings.Builder
	for _, seg := range s.PushSegments(chunk) {
		if seg.isThink {
			tBuf.WriteString(seg.text)
			if seg.closedThink {
				closedThink = true
			}
		} else {
			oBuf.WriteString(seg.text)
		}
	}
	return tBuf.String(), oBuf.String(), closedThink
}

func (s *thinkTagSplitter) PushSegments(chunk string) []thinkSegment {
	buf := s.pending + chunk
	s.pending = ""
	var out []thinkSegment
	appendSeg := func(isThink bool, txt string, closed bool) {
		if txt == "" && !closed {
			return
		}
		if n := len(out); n > 0 && out[n-1].isThink == isThink && !out[n-1].closedThink {
			out[n-1].text += txt
			out[n-1].closedThink = closed
			return
		}
		out = append(out, thinkSegment{isThink: isThink, text: txt, closedThink: closed})
	}
	for len(buf) > 0 {
		if !s.inThink {
			if s.inFence {
				if idx := strings.Index(buf, "```"); idx >= 0 {
					appendSeg(false, buf[:idx+3], false)
					buf = buf[idx+3:]
					s.inFence = false
					continue
				}
				if cut := partialSuffixPrefix(buf, "```"); cut > 0 {
					appendSeg(false, buf[:len(buf)-cut], false)
					s.pending = buf[len(buf)-cut:]
					break
				}
				appendSeg(false, buf, false)
				break
			}
			fenceIdx := strings.Index(buf, "```")
			thinkIdx := strings.Index(buf, "<think>")
			if fenceIdx >= 0 && (thinkIdx < 0 || fenceIdx < thinkIdx) {
				appendSeg(false, buf[:fenceIdx+3], false)
				buf = buf[fenceIdx+3:]
				s.inFence = true
				continue
			}
			if thinkIdx >= 0 {
				appendSeg(false, buf[:thinkIdx], false)
				buf = buf[thinkIdx+len("<think>"):]
				s.inThink = true
				continue
			}
			cut := max(partialSuffixPrefix(buf, "<think>"), partialSuffixPrefix(buf, "```"))
			if cut > 0 {
				appendSeg(false, buf[:len(buf)-cut], false)
				s.pending = buf[len(buf)-cut:]
				break
			}
			appendSeg(false, buf, false)
			break
		}
		idx := strings.Index(buf, "</think>")
		if idx >= 0 {
			appendSeg(true, buf[:idx], true)
			buf = buf[idx+len("</think>"):]
			s.inThink = false
			continue
		}
		if cut := partialSuffixPrefix(buf, "</think>"); cut > 0 {
			appendSeg(true, buf[:len(buf)-cut], false)
			s.pending = buf[len(buf)-cut:]
			break
		}
		appendSeg(true, buf, false)
		break
	}
	return out
}

func (s *thinkTagSplitter) Flush() (think, text string) {
	if s.pending == "" {
		return "", ""
	}
	p := s.pending
	s.pending = ""
	if s.inThink {
		return p, ""
	}
	return "", p
}

func partialSuffixPrefix(s, tag string) int {
	maxN := min(len(s), len(tag)-1)
	for n := maxN; n >= 1; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}
