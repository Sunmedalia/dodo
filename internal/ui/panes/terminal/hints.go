package terminal

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type hintKind uint8

const (
	hintKindURL hintKind = iota
	hintKindFile
)

type quickHint struct {
	label    string
	kind     hintKind
	target   string
	line     int
	col      int
	absRow   int
	startCol int
	endCol   int
}

const hintAlphabet = "asdfjklghqweruiopzxcvbnm"

var (
	quickHintURLRe = regexp.MustCompile(`https?://[^\s<>"'\)\]\},;]+`)
	// Matches:
	// 1) path/with/sep/file.ext(:line(:col)?)? (requiring a non-numeric file segment or :line)
	// 2) bare file.ext:line(:col)? (requiring at least one letter in extension to reject IP:port)
	quickHintFileRe = regexp.MustCompile(
		`(?:(?:~|\.\.?|/|\\|[A-Za-z]:\\)?[A-Za-z0-9_.\-]+(?:[/\\][A-Za-z0-9_.\-]+)+(?::(\d+)(?::(\d+))?)?` +
			`|\b[A-Za-z0-9_\-]+\.[A-Za-z][A-Za-z0-9]{0,9}:(\d+)(?::(\d+))?)`,
	)
)

func generateHintLabels(n int) []string {
	if n <= 0 {
		return nil
	}
	if n <= len(hintAlphabet) {
		out := make([]string, n)
		for i := 0; i < n; i++ {
			out[i] = string(hintAlphabet[i])
		}
		return out
	}
	out := make([]string, 0, n)
	for i := 0; i < len(hintAlphabet) && len(out) < n; i++ {
		for j := 0; j < len(hintAlphabet) && len(out) < n; j++ {
			out = append(out, string([]byte{hintAlphabet[i], hintAlphabet[j]}))
		}
	}
	return out
}

func (m *Model) enterQuickHints(ctx pane.Context) {
	m.hints = m.scanVisibleHints()
	m.hintInput = ""
	if len(m.hints) == 0 {
		if ctx.Notify != nil {
			ctx.Notify("info", "No URLs or file paths found in terminal viewport")
		}
		return
	}
	m.mode = modeHint
}

func (m *Model) scanVisibleHints() []quickHint {
	viewW, viewH := m.viewportSize()
	if viewW <= 0 || viewH <= 0 {
		return nil
	}
	topAbs := m.topAbsRow(viewH)
	seen := make(map[string]bool)
	var found []quickHint

	for dy := 0; dy < viewH; dy++ {
		absRow := topAbs + dy
		type colSpan struct{ lo, hi int }
		var urlSpans []colSpan

		// 1. OSC 8 hyperlinks encoded on cells.
		for _, link := range m.buf.rowOSC8Links(absRow, viewW) {
			key := fmt.Sprintf("u:%d:%d:%s", absRow, link.startCol, link.url)
			if seen[key] {
				continue
			}
			seen[key] = true
			urlSpans = append(urlSpans, colSpan{lo: link.startCol, hi: link.endCol})
			found = append(found, quickHint{
				kind:     hintKindURL,
				target:   link.url,
				absRow:   absRow,
				startCol: link.startCol,
				endCol:   link.endCol,
			})
		}

		line, colOfByte, _ := m.buf.rowPlainText(absRow, viewW)
		if line == "" {
			continue
		}

		// 2. Plain-text HTTP(S) URLs.
		for _, loc := range quickHintURLRe.FindAllStringIndex(line, -1) {
			rawURL := strings.TrimRight(line[loc[0]:loc[1]], ".,;:!?)")
			if rawURL == "" || loc[0] >= len(colOfByte) {
				continue
			}
			sc := colOfByte[loc[0]]
			ec := colOfByte[min(loc[0]+len(rawURL)-1, len(colOfByte)-1)] + 1
			key := fmt.Sprintf("u:%d:%d:%s", absRow, sc, rawURL)
			if seen[key] {
				continue
			}
			seen[key] = true
			urlSpans = append(urlSpans, colSpan{lo: sc, hi: ec})
			found = append(found, quickHint{
				kind:     hintKindURL,
				target:   rawURL,
				absRow:   absRow,
				startCol: sc,
				endCol:   ec,
			})
		}

		overlapsURL := func(sc, ec int) bool {
			for _, sp := range urlSpans {
				if sc < sp.hi && ec > sp.lo {
					return true
				}
			}
			return false
		}

		// 3. file:line(:col) and path/to/file.ext references.
		for _, sub := range quickHintFileRe.FindAllStringSubmatchIndex(line, -1) {
			full := line[sub[0]:sub[1]]
			if strings.HasPrefix(full, "http://") || strings.HasPrefix(full, "https://") {
				continue
			}
			prefix := line[max(0, sub[0]-8):sub[0]]
			if strings.Contains(prefix, "http://") || strings.Contains(prefix, "https://") {
				continue
			}
			if sub[0] >= len(colOfByte) {
				continue
			}

			pathPart := full
			lineNum, colNum := 0, 0
			hasLine := false
			if sub[2] >= 0 && sub[3] > sub[2] {
				pathPart = full[:sub[2]-sub[0]-1]
				lineNum, _ = strconv.Atoi(line[sub[2]:sub[3]])
				hasLine = true
				if sub[4] >= 0 && sub[5] > sub[4] {
					colNum, _ = strconv.Atoi(line[sub[4]:sub[5]])
				}
			} else if len(sub) >= 8 && sub[6] >= 0 && sub[7] > sub[6] {
				pathPart = full[:sub[6]-sub[0]-1]
				lineNum, _ = strconv.Atoi(line[sub[6]:sub[7]])
				hasLine = true
				if len(sub) >= 10 && sub[8] >= 0 && sub[9] > sub[8] {
					colNum, _ = strconv.Atoi(line[sub[8]:sub[9]])
				}
			}

			if !hasLine && !looksLikeFilePathWithoutLine(pathPart) {
				continue
			}

			sc := colOfByte[sub[0]]
			ec := colOfByte[min(sub[1]-1, len(colOfByte)-1)] + 1
			if overlapsURL(sc, ec) {
				continue
			}
			key := fmt.Sprintf("f:%d:%d:%s:%d", absRow, sc, pathPart, lineNum)
			if seen[key] {
				continue
			}
			seen[key] = true
			found = append(found, quickHint{
				kind:     hintKindFile,
				target:   pathPart,
				line:     lineNum,
				col:      colNum,
				absRow:   absRow,
				startCol: sc,
				endCol:   ec,
			})
		}
	}

	sort.SliceStable(found, func(i, j int) bool {
		if found[i].absRow != found[j].absRow {
			return found[i].absRow < found[j].absRow
		}
		return found[i].startCol < found[j].startCol
	})

	labels := generateHintLabels(len(found))
	for i := range found {
		if i < len(labels) {
			found[i].label = labels[i]
		}
	}
	return found
}

// looksLikeFilePathWithoutLine keeps path-only hints accurate by requiring a
// plausible letter-bearing file extension (avoiding ratios like 1/2 or dates).
func looksLikeFilePathWithoutLine(p string) bool {
	lastSlash := strings.LastIndexAny(p, `/\`)
	if lastSlash < 0 || lastSlash+1 >= len(p) {
		return false
	}
	base := p[lastSlash+1:]
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot+1 >= len(base) {
		return false
	}
	ext := base[dot+1:]
	if len(ext) > 10 {
		return false
	}
	hasLetter := false
	for i := 0; i < len(ext); i++ {
		c := ext[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			hasLetter = true
		} else if c < '0' || c > '9' {
			return false
		}
	}
	return hasLetter
}

func (m *Model) handleHintKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if ev == nil {
		return nil
	}
	key := copyModeKeyName(ev)
	switch key {
	case "escape", "ctrl+c":
		m.exitOverlayToLive()
		return nil
	case "backspace":
		if len(m.hintInput) > 0 {
			m.hintInput = m.hintInput[:len(m.hintInput)-1]
		}
		return nil
	}
	if ev.Key() != tcell.KeyRune || ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) != 0 || ev.Str() == "" {
		return nil
	}

	ch := strings.ToLower(ev.Str())
	m.hintInput += ch

	var matched *quickHint
	prefixCount := 0
	for i := range m.hints {
		h := &m.hints[i]
		if h.label == "" {
			continue
		}
		if h.label == m.hintInput {
			matched = h
			break
		}
		if strings.HasPrefix(h.label, m.hintInput) {
			prefixCount++
		}
	}
	if matched == nil {
		if prefixCount == 0 {
			m.exitOverlayToLive()
		}
		return nil
	}

	picked := *matched
	m.exitOverlayToLive()

	switch picked.kind {
	case hintKindURL:
		if isSafeExternalURL(picked.target) && ctx.OpenURL != nil {
			ctx.OpenURL(picked.target)
		} else if ctx.CopyText != nil {
			ctx.CopyText(picked.target)
		}
	case hintKindFile:
		if ctx.OpenFile != nil {
			ctx.OpenFile(picked.target, picked.line)
		} else if ctx.CopyText != nil {
			ref := picked.target
			if picked.line > 0 {
				ref = fmt.Sprintf("%s:%d", ref, picked.line)
			}
			ctx.CopyText(ref)
		}
	}
	return nil
}
