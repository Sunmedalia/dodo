package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
)

func (m *Model) selectWordAt(absRow, col, viewW int) (startCol, endCol int) {
	row := m.buf.rowAt(absRow)
	if row == nil || viewW <= 0 || col < 0 {
		return col, col
	}
	cells := row.ensureTheme(max(viewW, m.buf.width), m.buf.lastTheme)
	if len(cells) == 0 {
		return col, col
	}
	if col >= len(cells) {
		col = len(cells) - 1
	}
	if cells[col].width == 0 && col > 0 {
		col--
	}
	isWord := func(c termCell) bool {
		if c.width == 0 {
			return false
		}
		r := c.mainc
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
	}
	if !isWord(cells[col]) {
		return col, col
	}
	lo := col
	for lo > 0 {
		prev := lo - 1
		if cells[prev].width == 0 && prev > 0 {
			prev--
		}
		if !isWord(cells[prev]) {
			break
		}
		lo = prev
	}
	hi := col
	for hi+1 < len(cells) {
		next := hi + 1
		if cells[next].width == 0 {
			if next+1 >= len(cells) || !isWord(cells[next+1]) {
				break
			}
			hi = next + 1
			continue
		}
		if !isWord(cells[next]) {
			break
		}
		hi = next
	}
	if hi+1 < len(cells) && cells[hi+1].width == 0 {
		hi++
	}
	return lo, hi
}

func (m *Model) resolveHintPath(raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", false
	}
	if runtime.GOOS != "windows" && strings.Contains(p, `\`) {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	}
	cwd := ""
	if m.buf != nil {
		cwd = strings.TrimSpace(m.buf.cwd)
	}
	wsRoot := strings.TrimSpace(m.wsRoot)

	// Check whether cwd or workspace root exists locally; when on a local host
	// we validate paths via os.Stat + !IsDir to avoid false-positive hints
	// (e.g. MIME types or non-existent paths). When neither exists locally
	// (remote daemon or headless unit tests without cwd/wsRoot), fall back to
	// normalized path matching.
	localFS := false
	if cwd != "" {
		if st, err := os.Stat(cwd); err == nil && st.IsDir() {
			localFS = true
		}
	}
	if !localFS && wsRoot != "" {
		if st, err := os.Stat(wsRoot); err == nil && st.IsDir() {
			localFS = true
		}
	}

	if filepath.IsAbs(p) {
		clean := filepath.Clean(p)
		if st, err := os.Stat(clean); err == nil {
			return clean, !st.IsDir()
		}
		if localFS {
			return clean, false
		}
		return clean, true
	}
	if cwd != "" {
		cand := filepath.Clean(filepath.Join(cwd, p))
		if st, err := os.Stat(cand); err == nil {
			if !st.IsDir() {
				return cand, true
			}
			return cand, false
		}
	}
	if wsRoot != "" && wsRoot != cwd {
		cand := filepath.Clean(filepath.Join(wsRoot, p))
		if st, err := os.Stat(cand); err == nil {
			if !st.IsDir() {
				return cand, true
			}
			return cand, false
		}
	}
	if localFS {
		return "", false
	}
	return filepath.ToSlash(filepath.Clean(p)), true
}

func (m *Model) triggerQuickHintAction(picked quickHint, sendToAgent bool, ctx pane.Context) {
	switch picked.kind {
	case hintKindURL:
		if sendToAgent || !isSafeExternalURL(picked.target) || ctx.OpenURL == nil {
			if ctx.CopyText != nil {
				ctx.CopyText(picked.target)
			}
			if ctx.Notify != nil {
				ctx.Notify("info", "Copied URL: "+picked.target)
			}
			return
		}
		ctx.OpenURL(picked.target)
	case hintKindFile:
		if sendToAgent {
			ref := picked.target
			baseDir := strings.TrimSpace(m.wsRoot)
			if baseDir == "" && m.buf != nil {
				baseDir = strings.TrimSpace(m.buf.cwd)
			}
			if baseDir != "" && filepath.IsAbs(ref) {
				if rel, err := filepath.Rel(baseDir, ref); err == nil && !strings.HasPrefix(rel, "..") {
					ref = filepath.ToSlash(rel)
				}
			}
			if strings.ContainsAny(ref, " \t") {
				ref = `"` + ref + `"`
			}
			if picked.line > 0 {
				ref = fmt.Sprintf("@%s:L%d", ref, picked.line)
			} else {
				ref = "@" + ref
			}
			if ctx.SendToAgent != nil {
				ctx.SendToAgent(ref)
				if ctx.Notify != nil {
					ctx.Notify("info", "Sent to Agent: "+ref)
				}
			} else if ctx.CopyText != nil {
				ctx.CopyText(ref)
			}
			return
		}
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
}

func (m *Model) continueScrollbackSearchFetch() uirt.Cmd {
	if m.stream == nil || m.modes.AltScreen || m.searchFetchNextOff >= m.searchFetchEnd {
		return nil
	}
	const chunkSize = 4096
	off := m.searchFetchNextOff
	rem := m.searchFetchEnd - off
	if rem > chunkSize {
		rem = chunkSize
	}
	m.searchFetchNextOff = off + rem
	return m.fetchScrollbackCmd(off, rem)
}

func cleanTermDisplayTitle(raw, cwd string) string {
	t := strings.TrimSpace(raw)
	if t == "" || looksLikeAutoTermRef(t) || looksLikeHostOrPath(t, cwd) {
		return ""
	}
	return t
}

func cleanProcessTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return strings.TrimPrefix(s, "-")
}

func looksLikeAutoTermRef(title string) bool {
	rest, ok := strings.CutPrefix(title, "Term ")
	if !ok || rest == "" {
		return false
	}
	parts := strings.Split(rest, ":")
	last := parts[len(parts)-1]
	if len(last) < 2 || (last[0] != 'p' && last[0] != 'P') {
		return false
	}
	for i := 1; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			return false
		}
	}
	return true
}

func looksLikeHostOrPath(title, cwd string) bool {
	c := strings.TrimSpace(cwd)
	if c != "" && (title == c || strings.HasSuffix(title, ":"+c) || strings.HasSuffix(title, ": "+c)) {
		return true
	}
	if title == "~" || strings.HasPrefix(title, "/") || strings.HasPrefix(title, "~/") {
		return true
	}
	if at := strings.IndexByte(title, '@'); at > 0 {
		if colon := strings.IndexByte(title[at:], ':'); colon > 0 {
			rest := strings.TrimSpace(title[at+colon+1:])
			if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "~") {
				return true
			}
		}
	}
	return false
}

func formatProgressBadge(state uint8, value int) string {
	val := clampInt(value, 0, 100)
	switch state {
	case 1: // Normal
		filled := (val*4 + 50) / 100
		if filled > 4 {
			filled = 4
		}
		bar := strings.Repeat("▓", filled) + strings.Repeat("░", 4-filled)
		return fmt.Sprintf("%s %d%%", bar, val)
	case 2: // Error
		if val > 0 {
			return fmt.Sprintf("ERR %d%%", val)
		}
		return "ERR"
	case 3: // Indeterminate
		return "BUSY …"
	case 4: // Paused
		if val > 0 {
			return fmt.Sprintf("PAUSE %d%%", val)
		}
		return "PAUSE"
	default:
		return ""
	}
}

func extractFrameErrorNotice(frame appport.TerminalFrame) string {
	return strings.TrimSpace(frame.ExitErr)
}
