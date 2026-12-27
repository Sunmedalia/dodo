package agent

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

func (m *Model) buildBannerCard(idx int, key string, item appport.TranscriptItem, width int, th theme.Theme, isErr bool) cardLayout {
	bg := th.Surface0
	accent := th.Info
	icon := "ℹ "
	label := "System"
	if isErr {
		accent = th.Error
		icon = "✗ "
		label = "Error"
	}
	if item.Title != "" {
		label = item.Title
	}
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	railSt := tcell.StyleDefault.Foreground(accent).Background(bg).Bold(true)
	textSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	if isErr {
		textSt = tcell.StyleDefault.Foreground(th.Error).Background(bg)
	}

	contentW := max(1, width-3)
	text := strings.TrimSpace(item.Text)
	if text == "" {
		text = strings.TrimSpace(item.Summary)
	}
	wrapped := render.WrapText(text, contentW)

	rows := make([]transcriptRow, 0, len(wrapped)+2)
	rows = append(rows, transcriptRow{
		itemIdx:   idx,
		itemID:    key,
		prefix:    "▎ ",
		prefixW:   2,
		prefixSt:  railSt,
		fill:      true,
		fillSt:    fillSt,
		runs:      []styledSpan{{text: icon + label, style: railSt}},
		plainText: icon + label,
	})
	for _, ln := range wrapped {
		rows = append(rows, transcriptRow{
			itemIdx:   idx,
			itemID:    key,
			prefix:    "▎ ",
			prefixW:   2,
			prefixSt:  railSt,
			fill:      true,
			fillSt:    fillSt,
			runs:      []styledSpan{{text: ln, style: textSt}},
			plainText: ln,
		})
	}
	rows = append(rows, spacerRow(idx, key, th))

	return cardLayout{
		valid:       true,
		width:       width,
		themeName:   th.Name,
		rows:        rows,
		totalHeight: len(rows),
	}
}

func spacerRow(idx int, key string, th theme.Theme) transcriptRow {
	return transcriptRow{
		itemIdx:  idx,
		itemID:   key,
		prefixSt: th.BaseStyle(),
	}
}

func (m *Model) getOrBuildToolDiff(key, path, diffText string) *kit.DiffView {
	if dv, ok := m.toolDiffs[key]; ok {
		dv.WrapLines = true
		dv.SetUnifiedDiff(path, diffText)
		return dv
	}
	dv := kit.NewDiffView("agent-tool-diff:" + key)
	dv.Mode = kit.DiffModeUnified
	dv.ShowLineNumbers = true
	dv.ShowScrollbar = false
	dv.WrapLines = true
	dv.SetUnifiedDiff(path, diffText)
	m.toolDiffs[key] = dv
	return dv
}

func isUnifiedDiff(text string) bool {
	if text == "" {
		return false
	}
	hasMinus := false
	hasPlus := false
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, "diff --git ") || strings.HasPrefix(ln, "@@ ") {
			return true
		}
		if strings.HasPrefix(ln, "--- ") {
			hasMinus = true
		}
		if strings.HasPrefix(ln, "+++ ") {
			hasPlus = true
		}
		if hasMinus && hasPlus {
			return true
		}
	}
	return false
}

func extractToolFilePath(title, summary, detail string) string {
	for _, ln := range strings.Split(detail, "\n") {
		if strings.HasPrefix(ln, "+++ ") {
			p := strings.TrimSpace(strings.TrimPrefix(ln, "+++ "))
			if idx := strings.IndexByte(p, '\t'); idx >= 0 {
				p = p[:idx]
			}
			p = strings.TrimPrefix(p, "b/")
			if p != "" && p != "/dev/null" {
				return p
			}
		}
	}
	for _, src := range []string{title, summary} {
		for _, tok := range strings.Fields(src) {
			clean := strings.Trim(tok, "`'\"(),:;")
			if clean == "" || strings.HasPrefix(clean, "http://") || strings.HasPrefix(clean, "https://") || strings.HasPrefix(clean, "-") {
				continue
			}
			if strings.Contains(clean, "/") {
				return clean
			}
		}
	}
	return ""
}

// extractMarkdownCodeBlocks extracts fenced code block bodies in document order
// matching internal/tui/md's 1-based CodeBlockNum sequence.
func extractMarkdownCodeBlocks(src string) []string {
	if !strings.Contains(src, "```") && !strings.Contains(src, "~~~") {
		return nil
	}
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	var blocks []string
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	var cur []string
	for _, raw := range lines {
		trimmed := strings.TrimLeft(raw, " \t")
		if !inFence {
			if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				ch := trimmed[0]
				cnt := 0
				for cnt < len(trimmed) && trimmed[cnt] == ch {
					cnt++
				}
				if cnt >= 3 {
					inFence = true
					fenceChar = ch
					fenceLen = cnt
					cur = cur[:0]
					continue
				}
			}
			continue
		}
		if len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
			cnt := 0
			for cnt < len(trimmed) && trimmed[cnt] == fenceChar {
				cnt++
			}
			if cnt >= fenceLen && strings.TrimSpace(trimmed[cnt:]) == "" {
				blocks = append(blocks, strings.Join(cur, "\n"))
				inFence = false
				continue
			}
		}
		cur = append(cur, raw)
	}
	if inFence {
		blocks = append(blocks, strings.Join(cur, "\n"))
	}
	return blocks
}

func countNonEmptyLines(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	trimmed := strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	return strings.Count(trimmed, "\n") + 1
}

func firstLinePreview(text string, maxW int) string {
	for _, ln := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(ln)
		if t != "" {
			return render.Truncate(t, maxW)
		}
	}
	return ""
}
