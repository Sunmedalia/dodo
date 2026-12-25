package tui

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"dodo/internal/core"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

func (c *termController) handleTerminalSearchKey(tab TerminalTabPort, v *termPaneView, e *tcell.EventKey, name string) {
	a := c.a
	switch name {
	case "escape":
		v.mode = termModeCopy
		return
	case "enter":
		res := tab.SearchCopyMode(v.searchQuery, v.cursorAbsRow, v.cursorCol, v.searchBackward, false)
		if res.HasSession {
			v.applySearchResult(res)
		}
		v.mode = termModeCopy
		if len(v.matches) == 0 && v.searchQuery != "" {
			a.Toast("Pattern not found: " + v.searchQuery)
		}
		return
	case "backspace":
		runes := []rune(v.searchQuery)
		if len(runes) > 0 {
			v.searchQuery = string(runes[:len(runes)-1])
		}
	default:
		if e.Key() == tcell.KeyRune && e.Str() != "" {
			v.searchQuery += e.Str()
		} else {
			return
		}
	}
	// Live incremental search update (bounded window for instant feedback).
	res := tab.SearchCopyMode(v.searchQuery, v.cursorAbsRow, v.cursorCol, v.searchBackward, true)
	if res.HasSession {
		v.applySearchResult(res)
	}
}

var (
	termHintURLRe  = regexp.MustCompile(`https?://[^\s<>"'\)\]\},;]+`)
	termHintPathRe = regexp.MustCompile(`(?:(?:~|\.\.?|/|\\|[A-Za-z]:\\)?[A-Za-z0-9_.\-]+(?:[/\\][A-Za-z0-9_.\-]+)+(?::(\d+)(?::(\d+))?)?|\b[A-Za-z0-9_\-]+\.[A-Za-z0-9]{1,10}:(\d+)(?::(\d+))?)`)
)

func generateHintLabels(n int) []string {
	alphabet := []byte("asdfjklghqweruiopzxcvbnm")
	if n <= 0 {
		return nil
	}
	if n <= len(alphabet) {
		out := make([]string, n)
		for i := 0; i < n; i++ {
			out[i] = string(alphabet[i])
		}
		return out
	}
	out := make([]string, 0, n)
	for i := 0; i < len(alphabet) && len(out) < n; i++ {
		for j := 0; j < len(alphabet) && len(out) < n; j++ {
			out = append(out, string([]byte{alphabet[i], alphabet[j]}))
		}
	}
	return out
}

func (c *termController) populateTerminalHints(ws *core.Workspace, p *core.Pane, tab TerminalTabPort, v *termPaneView) {
	v.hints = nil
	if tab == nil {
		return
	}
	wsRoot := workspaceRootOf(c.a, ws)
	snap, ok := tab.SnapshotHints(wsRoot)
	if !ok {
		return
	}
	cwd := snap.CWD

	seenSpan := map[string]bool{}
	var found []termHint

	for _, sr := range snap.Rows {
		absRow := sr.AbsRow
		for _, link := range sr.OSC8Links {
			key := fmt.Sprintf("%d:%d:%s", absRow, link.StartCol, link.URL)
			if !seenSpan[key] {
				seenSpan[key] = true
				found = append(found, termHint{
					kind:     termHintURL,
					target:   link.URL,
					display:  link.URL,
					absRow:   link.AbsRow,
					startCol: link.StartCol,
					endCol:   link.EndCol,
				})
			}
		}
		line := sr.Line
		colOfByte := sr.ColOfByte
		if line == "" {
			continue
		}
		for _, loc := range termHintURLRe.FindAllStringIndex(line, -1) {
			rawURL := strings.TrimRight(line[loc[0]:loc[1]], ".,;:!?)")
			if rawURL == "" || loc[0] >= len(colOfByte) {
				continue
			}
			sc := colOfByte[loc[0]]
			ec := colOfByte[min(loc[0]+len(rawURL)-1, len(colOfByte)-1)] + 1
			key := fmt.Sprintf("%d:%d:%s", absRow, sc, rawURL)
			if seenSpan[key] {
				continue
			}
			seenSpan[key] = true
			found = append(found, termHint{
				kind:     termHintURL,
				target:   rawURL,
				display:  rawURL,
				absRow:   absRow,
				startCol: sc,
				endCol:   ec,
			})
		}
		for _, sub := range termHintPathRe.FindAllStringSubmatchIndex(line, -1) {
			full := line[sub[0]:sub[1]]
			if strings.HasPrefix(full, "http://") || strings.HasPrefix(full, "https://") {
				continue
			}
			if sub[0] >= 3 && strings.Contains(line[max(0, sub[0]-8):sub[0]], "://") {
				continue
			}
			pathPart := full
			lineNum, colNum := 0, 0
			// Alternative 1 capture groups: sub[2..3] = line, sub[4..5] = col.
			// Alternative 2 (root file:line) capture groups: sub[6..7] = line, sub[8..9] = col.
			if sub[2] >= 0 && sub[3] > sub[2] {
				pathPart = full[:sub[2]-sub[0]-1]
				lineNum, _ = strconv.Atoi(line[sub[2]:sub[3]])
				if sub[4] >= 0 && sub[5] > sub[4] {
					colNum, _ = strconv.Atoi(line[sub[4]:sub[5]])
				}
			} else if len(sub) >= 8 && sub[6] >= 0 && sub[7] > sub[6] {
				pathPart = full[:sub[6]-sub[0]-1]
				lineNum, _ = strconv.Atoi(line[sub[6]:sub[7]])
				if len(sub) >= 10 && sub[8] >= 0 && sub[9] > sub[8] {
					colNum, _ = strconv.Atoi(line[sub[8]:sub[9]])
				}
			}
			resolved := resolveHintFilePath(pathPart, cwd, wsRoot)
			if resolved == "" || sub[0] >= len(colOfByte) {
				continue
			}
			sc := colOfByte[sub[0]]
			ec := colOfByte[min(sub[1]-1, len(colOfByte)-1)] + 1
			key := fmt.Sprintf("%d:%d:%s:%d", absRow, sc, resolved, lineNum)
			if seenSpan[key] {
				continue
			}
			seenSpan[key] = true
			found = append(found, termHint{
				kind:     termHintFile,
				target:   resolved,
				display:  full,
				line:     lineNum,
				col:      colNum,
				absRow:   absRow,
				startCol: sc,
				endCol:   ec,
			})
		}
	}

	labels := generateHintLabels(len(found))
	for i := range found {
		if i < len(labels) {
			found[i].label = labels[i]
		}
	}
	v.hints = found
}

func resolveHintFilePath(raw, cwd, wsRoot string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	// Normalize Windows backslashes on POSIX or vice versa for relative paths.
	if runtime.GOOS != "windows" && strings.Contains(p, `\`) {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	}
	candidates := []string{}
	if filepath.IsAbs(p) {
		candidates = append(candidates, filepath.Clean(p))
	} else {
		if cwd != "" {
			candidates = append(candidates, filepath.Clean(filepath.Join(cwd, p)))
		}
		if wsRoot != "" && wsRoot != cwd {
			candidates = append(candidates, filepath.Clean(filepath.Join(wsRoot, p)))
		}
	}
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func (c *termController) handleTerminalHintKey(ws *core.Workspace, p *core.Pane, tab TerminalTabPort, v *termPaneView, e *tcell.EventKey, name string) {
	a := c.a
	switch name {
	case "escape", "ctrl+c":
		v.exitToLive(tab)
		return
	case "backspace":
		if len(v.hintInput) > 0 {
			v.hintInput = v.hintInput[:len(v.hintInput)-1]
		}
		return
	}
	if e.Key() != tcell.KeyRune || e.Str() == "" {
		return
	}
	rawStr := e.Str()
	sendToAgent := e.Modifiers()&tcell.ModShift != 0 || (len(rawStr) == 1 && rawStr[0] >= 'A' && rawStr[0] <= 'Z')
	ch := strings.ToLower(rawStr)
	v.hintInput += ch

	var exact *termHint
	prefixCount := 0
	for i := range v.hints {
		h := &v.hints[i]
		if h.label == v.hintInput {
			exact = h
			break
		}
		if strings.HasPrefix(h.label, v.hintInput) {
			prefixCount++
		}
	}
	if exact == nil {
		if prefixCount == 0 {
			v.exitToLive(tab)
		}
		return
	}

	picked := *exact
	v.exitToLive(tab)

	switch picked.kind {
	case termHintFile:
		if sendToAgent {
			ref := picked.target
			if wsRoot := workspaceRootOf(a, ws); wsRoot != "" {
				if rel, err := filepath.Rel(wsRoot, picked.target); err == nil && !strings.HasPrefix(rel, "..") {
					ref = rel
				}
			}
			if picked.line > 0 {
				ref = fmt.Sprintf("%s:%d", ref, picked.line)
			}
			a.filesCtrl.sendRefToAgent(ws, ref)
			return
		}
		c.openFileAtLine(ws, picked.target, picked.line)
	case termHintURL:
		if sendToAgent {
			c.copyToClipboardWithOSC52(picked.target, "Copied URL")
			return
		}
		c.openTerminalURL(picked.target)
	}
}

// openFileAtLine opens path inside the workspace Files pane and jumps directly
// to line (1-based) when line > 0.
func (c *termController) openFileAtLine(ws *core.Workspace, path string, line int) {
	a := c.a
	if ws == nil || strings.TrimSpace(path) == "" {
		return
	}
	fp := a.focusKind(core.PaneFiles)
	if fp == nil {
		a.Toast("Could not open Files pane")
		return
	}
	fc := paneFilesCtrl(ws, fp)
	if fc == nil {
		return
	}
	if err := fc.OpenFile(context.Background(), path); err != nil {
		a.Toast("Open file failed: " + err.Error())
		return
	}
	snap := fc.Snapshot()
	fv := a.filesView(a.paneDesc(fp).ID)
	fv.syncOpenedFile(snap.RelPath)
	fv.focusTree = false
	fv.selAnchor = -1
	if line > 0 {
		fv.codeLine = line - 1
		fv.followCode = true
		if isMarkdownFile(snap.RelPath) {
			fv.mdRawMode = true
		}
	}
	a.focus = FocusFiles
	if line > 0 {
		a.Toast(fmt.Sprintf("Opened %s:%d", snap.RelPath, line))
	} else {
		a.Toast("Opened " + snap.RelPath)
	}
}

func (ctrl *termController) activeClientEnv(key string) string {
	a := ctrl.a
	if a.mirror != nil {
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				return c.clientEnv[key]
			}
		}
		if len(a.mirror.clients) > 0 {
			last := a.mirror.clients[len(a.mirror.clients)-1]
			if last != nil {
				return last.clientEnv[key]
			}
		}
		return ""
	}
	return os.Getenv(key)
}

func (c *termController) openTerminalURL(rawURL string) {
	a := c.a
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" {
		a.Toast("Invalid URL")
		return
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "mailto" {
		a.Toast("Blocked unsupported URL scheme: " + scheme)
		return
	}
	cleanURL := u.String()
	if c.activeClientEnv("SSH_TTY") != "" || c.activeClientEnv("SSH_CONNECTION") != "" {
		c.copyToClipboardWithOSC52(cleanURL, "SSH session — copied URL to clipboard")
		return
	}
	if err := launchExternalURL(cleanURL); err != nil {
		c.copyToClipboardWithOSC52(cleanURL, "Copied URL (open failed)")
		return
	}
	a.Toast("Opened " + fitLabel(cleanURL, 48))
}

func launchExternalURL(rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// copyToClipboardWithOSC52 writes text to the local OS clipboard AND forwards
// OSC 52 to standalone / all attached daemon clients.
func (c *termController) copyToClipboardWithOSC52(text, label string) {
	a := c.a
	if text == "" {
		return
	}
	a.copyToClipboard(text, label)
	c.forwardOSC52ToClients(text)
}

func (c *termController) forwardOSC52ToClients(text string) {
	a := c.a
	if text == "" {
		return
	}
	if a.mirror != nil {
		a.mirror.setClipboard([]byte(text))
		return
	}
	if a.rawScreen != nil {
		a.rawScreen.SetClipboard([]byte(text))
	}
}

// HandleTermClipboard is wired to ManagerOptions.OnTermClipboard for OSC 52
// clipboard writes emitted by programs running inside embedded PTYs.
func (a *App) HandleTermClipboard(text string) {
	if text == "" {
		return
	}
	a.Post(func() {
		a.termUI.copyToClipboardWithOSC52(text, "Synced terminal clipboard (OSC 52)")
	})
}

// HandleTermNotification forwards OSC 9/99/777 terminal notifications to the
// outer host terminal and displays a concise bottom-bar toast.
func (a *App) HandleTermNotification(title, body string) {
	a.Post(func() {
		if a.mirror != nil {
			a.mirror.showNotification(title, body)
		} else if a.rawScreen != nil {
			a.rawScreen.ShowNotification(title, body)
		}
		msg := title
		if body != "" {
			if msg != "" {
				msg += ": " + body
			} else {
				msg = body
			}
		}
		if msg != "" {
			a.Toast(fitLabel(msg, 72))
		}
	})
}

// HandleTermProgress forwards OSC 9;4 progress updates to modern host terminals.
func (a *App) HandleTermProgress(info terminal.ProgressInfo) {
	seq := []byte(terminal.FormatOSC9Progress(info))
	a.Post(func() {
		if a.mirror != nil {
			a.mirror.writeRawOSC(seq)
		} else if a.rawScreen != nil {
			if tty, ok := a.rawScreen.Tty(); ok && tty != nil {
				_, _ = tty.Write(seq)
			}
		}
	})
}
