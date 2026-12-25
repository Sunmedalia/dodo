package files

import (
	"fmt"
	"path"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// singleLineInput is a lightweight UTF-8 safe single-line editor for the
// inline file filter and workspace ripgrep search bars.
type singleLineInput struct {
	runes  []rune
	cursor int
}

func (in *singleLineInput) Value() string {
	return string(in.runes)
}

func (in *singleLineInput) SetValue(s string) {
	in.runes = []rune(s)
	in.cursor = len(in.runes)
}

func (in *singleLineInput) Clear() {
	in.runes = nil
	in.cursor = 0
}

func (in *singleLineInput) Cursor() int {
	return in.cursor
}

func (in *singleLineInput) Runes() []rune {
	return in.runes
}

func (in *singleLineInput) Insert(s string) bool {
	if s == "" {
		return false
	}
	clean := strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", " ")
	add := []rune(clean)
	if len(add) == 0 {
		return false
	}
	next := make([]rune, 0, len(in.runes)+len(add))
	next = append(next, in.runes[:in.cursor]...)
	next = append(next, add...)
	next = append(next, in.runes[in.cursor:]...)
	in.runes = next
	in.cursor += len(add)
	return true
}

func (in *singleLineInput) Backspace() bool {
	if in.cursor <= 0 || len(in.runes) == 0 {
		return false
	}
	in.runes = append(in.runes[:in.cursor-1], in.runes[in.cursor:]...)
	in.cursor--
	return true
}

func (in *singleLineInput) Delete() bool {
	if in.cursor >= len(in.runes) {
		return false
	}
	in.runes = append(in.runes[:in.cursor], in.runes[in.cursor+1:]...)
	return true
}

func (in *singleLineInput) MoveLeft() {
	if in.cursor > 0 {
		in.cursor--
	}
}

func (in *singleLineInput) MoveRight() {
	if in.cursor < len(in.runes) {
		in.cursor++
	}
}

func (in *singleLineInput) Home() {
	in.cursor = 0
}

func (in *singleLineInput) End() {
	in.cursor = len(in.runes)
}

func (in *singleLineInput) DeleteWordBack() bool {
	if in.cursor <= 0 {
		return false
	}
	i := in.cursor
	for i > 0 && in.runes[i-1] == ' ' {
		i--
	}
	for i > 0 && in.runes[i-1] != ' ' {
		i--
	}
	in.runes = append(in.runes[:i], in.runes[in.cursor:]...)
	in.cursor = i
	return true
}

func entryKey(ent appport.FilesTreeEntry) string {
	if p := strings.TrimSpace(ent.RelPath); p != "" {
		return p
	}
	return strings.TrimSpace(ent.Path)
}

func entryLabel(ent appport.FilesTreeEntry) string {
	if ent.Name != "" {
		return ent.Name
	}
	return entryKey(ent)
}

func hitPath(h appport.FileSearchHit) string {
	if p := strings.TrimSpace(h.RelPath); p != "" {
		return p
	}
	return strings.TrimSpace(h.Path)
}

func previewDisplayPath(prev appport.FilePreviewResult) string {
	if p := strings.TrimSpace(prev.RelPath); p != "" {
		return p
	}
	return strings.TrimSpace(prev.Path)
}

// entryIcon returns a 1-cell Unicode glyph and semantic foreground color for a tree row.
func entryIcon(ent appport.FilesTreeEntry, expanded bool, th theme.Theme) (string, tcell.Color) {
	if ent.Dir {
		if expanded {
			return "▾", th.Accent
		}
		return "▸", th.Info
	}
	ext := strings.ToLower(path.Ext(entryLabel(ent)))
	switch ext {
	case ".go":
		return "◈", th.Info
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return "◇", th.Warning
	case ".py", ".rs", ".rb", ".java", ".c", ".cc", ".cpp", ".h", ".sh", ".zsh":
		return "◆", th.Accent
	case ".json", ".yaml", ".yml", ".toml", ".ini", ".env", ".lock":
		return "▪", th.Success
	case ".md", ".txt", ".rst":
		return "≡", th.TextSecondary
	default:
		return "•", th.TextMuted
	}
}

func formatBytes(size int64) string {
	if size <= 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
	)
	switch {
	case size >= mb:
		return fmt.Sprintf("%.1f MB", float64(size)/float64(mb))
	case size >= kb:
		return fmt.Sprintf("%.1f KB", float64(size)/float64(kb))
	default:
		return fmt.Sprintf("%d B", size)
	}
}
