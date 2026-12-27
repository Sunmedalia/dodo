package files

import (
	"context"
	"fmt"
	"path"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func thForPreview(th theme.Theme) theme.Theme {
	if th.Name == "" && th.Fingerprint == 0 {
		return theme.DarkTheme()
	}
	return th
}

func isMarkdownFile(filePath string) bool {
	switch strings.ToLower(path.Ext(strings.TrimSpace(filePath))) {
	case ".md", ".markdown", ".mdx":
		return true
	default:
		return false
	}
}

func (m *Model) showingRenderedMarkdown() bool {
	if m == nil || !m.previewLoaded || m.preview.Binary || m.markdownRaw {
		return false
	}
	return isMarkdownFile(previewDisplayPath(m.preview))
}

func (m *Model) enterPreviewSearchInput() {
	m.inputMode = inputPreviewSearch
	m.input.SetValue(m.previewSearchQuery)
	if !m.isNarrow(m.lastWidth) {
		m.focus = focusPreview
	}
}

func (m *Model) clearPreviewSearch(ctx pane.Context) {
	m.previewSearchQuery = ""
	if m.markdownAutoRawSearch {
		m.markdownAutoRawSearch = false
		m.markdownRaw = false
	}
	q := ""
	if m.showingSearch && m.searchQuery != "" {
		q = m.searchQuery
	}
	m.codeView.SetSearch(q)
	m.mdView.SetSearch(q, thForPreview(ctx.Theme))
}

func (m *Model) handlePreviewKey(ev *tcell.EventKey, name string, ctx pane.Context, narrow bool) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	mdMode := m.showingRenderedMarkdown()

	switch name {
	case "escape":
		if m.codeView.SelectActive {
			m.codeView.ClearSelection()
			return nil
		}
		if m.previewSearchQuery != "" {
			m.clearPreviewSearch(ctx)
			return nil
		}
		if narrow {
			m.narrowPreview = false
		} else {
			m.focus = focusTree
		}
		return nil
	case "backspace":
		m.codeView.ClearSelection()
		if narrow {
			m.narrowPreview = false
		} else {
			m.focus = focusTree
		}
		return nil
	case "tab":
		if !narrow {
			m.focus = focusTree
		}
		return nil
	case "0":
		if !mdMode && !m.codeView.WrapLines {
			m.codeView.ScrollX = 0
		}
		return nil
	case "H", "shift+h", "shift+left":
		if !mdMode && !m.codeView.WrapLines {
			m.codeView.ScrollHorizontal(-12)
		}
		return nil
	case "L", "shift+l", "shift+right":
		if !mdMode && !m.codeView.WrapLines {
			m.codeView.ScrollHorizontal(12)
			m.codeView.ClampScrollX()
		}
		return nil
	case "left", "h":
		if !mdMode && m.codeView.ScrollX > 0 {
			m.codeView.ScrollHorizontal(-4)
			return nil
		}
		if narrow {
			m.narrowPreview = false
		} else {
			m.focus = focusTree
		}
		return nil
	case "/":
		m.enterPreviewSearchInput()
		return nil
	case "f":
		if narrow {
			m.narrowPreview = false
		}
		m.enterFilterInput()
		return nil
	case "F", "shift+f":
		if narrow {
			m.narrowPreview = false
		}
		m.enterSearchInput()
		return nil
	case "m":
		if m.previewLoaded && !m.preview.Binary && isMarkdownFile(previewDisplayPath(m.preview)) {
			m.markdownRaw = !m.markdownRaw
			m.markdownAutoRawSearch = false
			modeLabel := "Rendered Markdown"
			if m.markdownRaw {
				modeLabel = "Raw source"
			}
			m.setNotice(kit.ToneInfo, modeLabel, ctx)
		}
		return nil
	case "w":
		if !mdMode && m.previewLoaded && !m.preview.Binary {
			wrapped := m.codeView.ToggleWrap()
			if wrapped {
				m.setNotice(kit.ToneInfo, "Soft wrap: on", ctx)
			} else {
				m.setNotice(kit.ToneInfo, "Soft wrap: off", ctx)
			}
		}
		return nil
	case "v":
		if m.previewLoaded && !m.preview.Binary {
			if mdMode {
				m.markdownRaw = true
			}
			active := m.codeView.ToggleVisualSelect()
			if active {
				s, e, _ := m.codeView.SelectedRange()
				m.setNotice(kit.ToneInfo, fmt.Sprintf("Visual select L%d-%d (j/k extend, y copy, Enter/@ send)", s, e), ctx)
			} else {
				m.noticeText = ""
			}
		}
		return nil
	case "y":
		if !mdMode && m.codeView.SelectActive {
			text := m.codeView.SelectedText()
			s, e, _ := m.codeView.SelectedRange()
			m.codeView.ClearSelection()
			if text != "" {
				if ctx.CopyText != nil {
					ctx.CopyText(text)
				}
				m.setNotice(kit.ToneSuccess, fmt.Sprintf("Copied lines %d-%d", s, e), ctx)
			}
			return nil
		}
		m.copySelectedPath(ctx)
		return nil
	case "Y", "shift+y":
		m.copyFullFileContent(ctx)
		return nil
	case "enter":
		m.sendPreviewRefToAgent(ctx, false)
		return nil
	case "@":
		m.sendPreviewRefToAgent(ctx, true)
		return nil
	case "ctrl+r":
		if p := previewDisplayPath(m.preview); p != "" {
			return m.loadPreviewOptsCmd(wsID, p, 0, true)
		}
		return m.loadTreeCmd(wsID)
	}

	if mdMode {
		switch name {
		case "ctrl+u":
			m.mdView.ScrollBy(-max(1, m.lastHeight/2))
		case "ctrl+d":
			m.mdView.ScrollBy(max(1, m.lastHeight/2))
		case "n":
			m.mdView.NextMatch()
		case "N", "shift+n":
			m.mdView.PrevMatch()
		default:
			m.mdView.HandleKey(ev)
		}
		return nil
	}

	// Scrolling or cursor navigation in raw CodeView.
	needEarlier := m.previewLoaded && m.preview.StartLine > 1 && m.codeView.ScrollY == 0
	switch name {
	case "up", "k":
		if needEarlier && m.codeView.CursorLine == 0 {
			return m.reloadPreviewFromStartCmd(wsID, max(1, m.preview.StartLine-1))
		}
		if !m.codeView.MoveCursor(-1) && needEarlier {
			return m.reloadPreviewFromStartCmd(wsID, max(1, m.preview.StartLine-1))
		}
		return nil
	case "down", "j":
		m.codeView.MoveCursor(1)
		return nil
	case "pageup":
		if needEarlier {
			return m.reloadPreviewFromStartCmd(wsID, max(1, m.preview.StartLine-max(1, m.lastHeight/2)))
		}
		step := max(1, m.lastHeight-4)
		m.codeView.MoveCursor(-step)
		return nil
	case "pagedown":
		step := max(1, m.lastHeight-4)
		m.codeView.MoveCursor(step)
		return nil
	case "ctrl+u":
		if needEarlier {
			return m.reloadPreviewFromStartCmd(wsID, max(1, m.preview.StartLine-max(1, m.lastHeight/2)))
		}
		m.codeView.MoveCursor(-max(1, m.lastHeight/2))
		return nil
	case "ctrl+d":
		m.codeView.MoveCursor(max(1, m.lastHeight/2))
		return nil
	case "home", "g":
		if m.previewLoaded && m.preview.StartLine > 1 {
			return m.reloadPreviewFromStartCmd(wsID, 1)
		}
		m.codeView.SetCursorLine(0)
		return nil
	case "end", "G", "shift+g":
		if m.codeView.LineCount() > 0 {
			m.codeView.SetCursorLine(m.codeView.LineCount() - 1)
		}
		return nil
	case "n":
		m.codeView.NextMatch()
		return nil
	case "N", "shift+n":
		m.codeView.PrevMatch()
		return nil
	default:
		m.codeView.HandleKey(ev)
		return nil
	}
}

func (m *Model) copyFullFileContent(ctx pane.Context) {
	if !m.previewLoaded || m.preview.Binary {
		return
	}
	text := strings.Join(m.preview.Lines, "\n")
	if text == "" {
		return
	}
	if ctx.CopyText != nil {
		ctx.CopyText(text)
	}
	p := previewDisplayPath(m.preview)
	if m.preview.Truncated {
		start := max(1, m.preview.StartLine)
		end := start + max(0, len(m.preview.Lines)-1)
		total := max(end, m.preview.TotalLines)
		m.setNotice(kit.ToneWarning, fmt.Sprintf("Copied %d lines of %s (truncated: L%d-%d of %d)", len(m.preview.Lines), p, start, end, total), ctx)
		return
	}
	m.setNotice(kit.ToneSuccess, fmt.Sprintf("Copied %d lines of %s", len(m.preview.Lines), p), ctx)
}

func formatAgentFileRef(relPath string, startLine, endLine int) string {
	refPath := relPath
	if strings.ContainsAny(refPath, " \t") {
		refPath = `"` + refPath + `"`
	}
	if startLine > 0 && endLine > startLine {
		return fmt.Sprintf("@%s:L%d-L%d", refPath, startLine, endLine)
	}
	if startLine > 0 {
		return fmt.Sprintf("@%s:L%d", refPath, startLine)
	}
	return "@" + refPath
}

func (m *Model) sendPreviewRefToAgent(ctx pane.Context, includeCursorLine bool) {
	if !m.previewLoaded {
		return
	}
	p := previewDisplayPath(m.preview)
	if p == "" {
		return
	}
	var ref string
	if !m.showingRenderedMarkdown() && !m.preview.Binary {
		if s, e, ok := m.codeView.SelectedRange(); ok {
			ref = formatAgentFileRef(p, s, e)
			m.codeView.ClearSelection()
		} else if includeCursorLine && len(m.preview.Lines) > 0 {
			curLine := max(1, m.preview.StartLine) + max(0, m.codeView.CursorLine)
			ref = formatAgentFileRef(p, curLine, curLine)
		} else {
			ref = formatAgentFileRef(p, 0, 0)
		}
	} else {
		ref = formatAgentFileRef(p, 0, 0)
	}
	if ctx.SendToAgent != nil {
		ctx.SendToAgent(ref)
		m.setNotice(kit.ToneSuccess, "Sent to Agent: "+ref, ctx)
		return
	}
	if ctx.CopyText != nil {
		ctx.CopyText(ref)
	}
	m.setNotice(kit.ToneSuccess, "Copied reference: "+ref, ctx)
}

// reloadPreviewFromStartCmd reloads the current preview starting from line 1
// when the user scrolls above a windowed preview (StartLine > 1).
func (m *Model) reloadPreviewFromStartCmd(wsID, targetLine int) runtime.Cmd {
	filePath := previewDisplayPath(m.preview)
	if m.port == nil || strings.TrimSpace(filePath) == "" || m.previewLoading {
		return nil
	}
	m.previewSeq++
	seq := m.previewSeq
	m.previewLoading = true
	req := appport.FilePreviewRequest{
		WorkspaceID: wsID,
		Path:        filePath,
		MaxBytes:    defaultPreviewMaxBytes,
		StartLine:   1,
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ReadFilePreview(ctx, req)
		return previewLoadedMsg{
			paneUID:  paneUID,
			wsID:     wsID,
			seq:      seq,
			path:     filePath,
			jumpLine: targetLine,
			result:   res,
			err:      err,
		}
	}
}
