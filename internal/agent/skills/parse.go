package skills

import (
	"strings"
	"unicode"

	"dodo/internal/textutil"
)

// Frontmatter represents parsed YAML frontmatter metadata from a SKILL.md document.
type Frontmatter struct {
	Name                   string
	Description            string
	Triggers               []string
	Tags                   []string
	AllowedTools           []string
	UserInvocable          bool
	DisableModelInvocation bool
}

// ParseSkillMarkdown splits optional YAML frontmatter (--- ... ---) from the Markdown body.
func ParseSkillMarkdown(raw string) (Frontmatter, string) {
	fm := Frontmatter{UserInvocable: true}
	text := strings.TrimPrefix(raw, "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return fm, text
	}
	rest := text[4:]
	endIdx := strings.Index(rest, "\n---\n")
	bodyOffset := 5
	if endIdx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			endIdx = len(rest) - 4
			bodyOffset = 4
		} else {
			return fm, text
		}
	}
	header := rest[:endIdx]
	body := ""
	if endIdx+bodyOffset <= len(rest) {
		body = rest[endIdx+bodyOffset:]
	}
	lines := strings.Split(header, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		val := strings.TrimSpace(line[colon+1:])

		// Handle YAML block scalar (> or |) or multi-line list items (- foo).
		if val == "|" || val == ">" || val == "|-" || val == ">-" {
			var blockLines []string
			for i+1 < len(lines) {
				next := lines[i+1]
				if len(next) > 0 && (next[0] == ' ' || next[0] == '\t') {
					blockLines = append(blockLines, strings.TrimSpace(next))
					i++
				} else if strings.TrimSpace(next) == "" {
					blockLines = append(blockLines, "")
					i++
				} else {
					break
				}
			}
			sep := " "
			if strings.HasPrefix(val, "|") {
				sep = "\n"
			}
			val = strings.TrimSpace(strings.Join(blockLines, sep))
		} else if val == "" {
			var listItems []string
			for i+1 < len(lines) {
				nextTrim := strings.TrimSpace(lines[i+1])
				if strings.HasPrefix(nextTrim, "- ") {
					listItems = append(listItems, unquoteYAML(strings.TrimSpace(nextTrim[2:])))
					i++
				} else {
					break
				}
			}
			if len(listItems) > 0 {
				applyFrontmatterList(&fm, key, listItems)
				continue
			}
		}

		val = unquoteYAML(val)
		switch key {
		case "name":
			fm.Name = val
		case "description":
			fm.Description = val
		case "triggers", "globs", "paths":
			fm.Triggers = append(fm.Triggers, parseInlineList(val)...)
		case "tags":
			fm.Tags = append(fm.Tags, parseInlineList(val)...)
		case "allowed-tools", "allowedtools", "allowed_tools":
			fm.AllowedTools = append(fm.AllowedTools, parseInlineList(val)...)
		case "user-invocable", "userinvocable", "user_invocable":
			if b, ok := parseYAMLBool(val); ok {
				fm.UserInvocable = b
			}
		case "disable-model-invocation", "disablemodelinvocation", "disable_model_invocation":
			if b, ok := parseYAMLBool(val); ok {
				fm.DisableModelInvocation = b
			}
		}
	}
	return fm, body
}

func applyFrontmatterList(fm *Frontmatter, key string, items []string) {
	switch key {
	case "triggers", "globs", "paths":
		fm.Triggers = append(fm.Triggers, items...)
	case "tags":
		fm.Tags = append(fm.Tags, items...)
	case "allowed-tools", "allowedtools", "allowed_tools":
		fm.AllowedTools = append(fm.AllowedTools, items...)
	}
}

func parseInlineList(val string) []string {
	s := strings.TrimSpace(val)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		p := unquoteYAML(strings.TrimSpace(part))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseYAMLBool(val string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "true", "yes", "on", "1":
		return true, true
	case "false", "no", "off", "0":
		return false, true
	default:
		return false, false
	}
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func firstSummaryLine(body string) string {
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "```") {
			continue
		}
		if len(t) > 160 {
			return safeUTF8Prefix(t, 160) + "…"
		}
		return t
	}
	return ""
}

func safeUTF8Prefix(s string, maxBytes int) string {
	return textutil.SafeUTF8Prefix(s, maxBytes)
}

// NormalizeSlug turns a skill folder or frontmatter name into a safe lowercase slug.
func NormalizeSlug(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(strings.ToLower(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			prevDash = false
		} else if r == '-' || unicode.IsSpace(r) || r == '.' || r == '/' {
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 64 {
			break
		}
	}
	return strings.Trim(b.String(), "-_")
}
