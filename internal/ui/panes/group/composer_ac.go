package group

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/term/fuzzy"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) syncTriggersCmd() runtime.Cmd {
	m.syncTriggers()
	tr, ok := m.composer.ActiveTrigger()
	if !ok || tr.Kind != '@' || m.filesPort == nil {
		return nil
	}
	q := strings.TrimSpace(tr.Query)
	if len(m.fileEntries) == 0 || q != m.lastFileQuery {
		return m.loadFilesTreeCmd(q)
	}
	return nil
}

func (m *Model) syncTriggers() {
	tr, ok := m.composer.ActiveTrigger()
	if !ok {
		m.popupOpen = false
		return
	}
	q := strings.ToLower(strings.TrimSpace(tr.Query))
	type scored struct {
		item  popupItem
		score int
	}
	var results []scored

	switch tr.Kind {
	case '@':
		looksLikeFile := strings.ContainsAny(q, `/\.`)
		if !looksLikeFile {
			if q == "" {
				results = append(results, scored{
					item:  popupItem{label: "@all", detail: "Notify all group members", category: "member", insert: "@all "},
					score: 120,
				})
			} else if res := fuzzy.Score(q, "all", false); res.Matched {
				results = append(results, scored{
					item:  popupItem{label: "@all", detail: "Notify all group members", category: "member", insert: "@all "},
					score: res.Score + 100,
				})
			}
			for _, mem := range m.members {
				alias := strings.TrimSpace(mem.Alias)
				if alias == "" {
					continue
				}
				sc, matched := 0, q == ""
				if !matched {
					if res := fuzzy.Score(q, alias, false); res.Matched {
						sc, matched = res.Score+40, true
					} else if strings.Contains(strings.ToLower(mem.AgentID), q) || strings.Contains(strings.ToLower(mem.DisplayName), q) {
						sc, matched = 20, true
					}
				} else {
					sc = 90
				}
				if !matched {
					continue
				}
				det := mem.AgentID
				if mem.Source != "" {
					det += " (" + mem.Source + ")"
				}
				if mem.Admin {
					det += " · admin"
				}
				if mem.Role != "" {
					det += " · " + mem.Role
				}
				results = append(results, scored{
					item:  popupItem{label: "@" + alias, detail: det, category: "member", insert: "@" + alias + " "},
					score: sc + 60,
				})
			}
		}

		// Workspace file @path completion with MRU boost.
		fileCount := 0
		var fileCandidates []scored
		for _, ent := range m.fileEntries {
			if ent.Dir {
				continue
			}
			rel := strings.TrimSpace(ent.RelPath)
			if rel == "" {
				rel = strings.TrimSpace(ent.Path)
			}
			if rel == "" {
				continue
			}
			sc := 10
			if q != "" {
				res := fuzzy.Score(q, rel, true)
				if !res.Matched {
					continue
				}
				sc = res.Score
			}
			if idx := slices.Index(m.mruFiles, rel); idx >= 0 {
				sc += max(5, 30-idx*3)
			}
			fileCandidates = append(fileCandidates, scored{
				item: popupItem{
					label:    "@" + rel,
					detail:   "file",
					category: "file",
					insert:   formatMentionPath(rel) + " ",
					filePath: rel,
				},
				score: sc,
			})
		}
		sort.SliceStable(fileCandidates, func(i, j int) bool {
			return fileCandidates[i].score > fileCandidates[j].score
		})
		for _, fc := range fileCandidates {
			if fileCount >= 12 {
				break
			}
			results = append(results, fc)
			fileCount++
		}

	case '/':
		// Only show slash popup while still typing the leading command token.
		full := strings.TrimLeft(m.composer.FullText(), " \t")
		if strings.ContainsAny(full, " \t\n") {
			m.popupOpen = false
			return
		}
		for _, sc := range groupSlashCommands {
			cmdName := strings.TrimPrefix(sc.cmd, "/")
			score := 10
			if q != "" {
				res := fuzzy.Score(q, cmdName, false)
				if !res.Matched {
					continue
				}
				score = res.Score
				if strings.HasPrefix(cmdName, q) {
					score += 40
				}
			}
			if !sc.secondary {
				score += 5
			}
			ins := sc.cmd
			if !sc.directRun || sc.args != "" {
				ins += " "
			}
			lbl := sc.cmd
			if sc.args != "" {
				lbl += " " + sc.args
			}
			results = append(results, scored{
				item: popupItem{
					label:     lbl,
					detail:    sc.desc,
					category:  sc.category,
					insert:    ins,
					directRun: sc.directRun,
				},
				score: score,
			})
		}
	}

	if len(results) == 0 {
		m.popupOpen = false
		return
	}
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].score > results[j].score
	})
	items := make([]popupItem, len(results))
	for i, r := range results {
		items[i] = r.item
	}
	m.popupOpen = true
	m.popupKind = tr.Kind
	m.popupItems = items
	if m.popupSelected < 0 || m.popupSelected >= len(items) {
		m.popupSelected = 0
	}
}

func formatMentionPath(path string) string {
	if strings.ContainsAny(path, " \t") {
		return `@"` + path + `"`
	}
	return "@" + path
}

func (m *Model) recordMRUFile(path string, ctx pane.Context) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	m.mruFiles = slices.DeleteFunc(m.mruFiles, func(p string) bool { return p == path })
	m.mruFiles = append([]string{path}, m.mruFiles...)
	if len(m.mruFiles) > 20 {
		m.mruFiles = m.mruFiles[:20]
	}
	if ctx.HostAction != nil {
		ctx.HostAction(pane.HostAction{Kind: "mru_file", Target: path})
	}
}

func (m *Model) acceptPopupItem(it popupItem, ctx pane.Context) runtime.Cmd {
	m.popupOpen = false
	if it.filePath != "" {
		m.recordMRUFile(it.filePath, ctx)
	}
	if m.popupKind == '/' && it.directRun {
		cmdTok := strings.TrimSpace(strings.Fields(it.label)[0])
		if strings.TrimSpace(it.insert) == cmdTok {
			m.composer.Clear()
			return m.executeSlashCommand(cmdTok, ctx)
		}
	}
	m.composer.ApplyTrigger(it.insert)
	return nil
}

// groupRoutingPreview builds the live bottom routing/validation preview strip
// matching legacy TUI v1's groupPreview semantics.
func (m *Model) groupRoutingPreview(width int) (string, kit.BadgeTone) {
	if m.focus == focusTimeline {
		return "i Write   f Filter   / Search   m Members   a Add   p Policy   s Switch   G Latest", kit.ToneNeutral
	}
	if m.focus == focusMembers {
		if m.railFilterFocus {
			return "Type to filter members · Enter menu · Esc clear · Tab back", kit.ToneInfo
		}
		return "Enter open/reopen · e Edit · w Wake · H Hide · d Remove · m Manage", kit.ToneNeutral
	}
	if m.popupOpen && len(m.popupItems) > 0 {
		if m.popupKind == '/' && m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) && m.popupItems[m.popupSelected].directRun {
			return "Enter run · Tab complete · Esc dismiss", kit.ToneInfo
		}
		return "Tab/Enter complete · Esc dismiss", kit.ToneInfo
	}

	raw := strings.TrimSpace(m.composer.FullText())
	if raw == "" {
		if m.activeGroup.Policy.RequireMention {
			return "Mention @alias or @all to notify agents · /help for commands", kit.ToneNeutral
		}
		return "Send to group · @file to attach · /help for commands", kit.ToneNeutral
	}

	if strings.HasPrefix(raw, "/") {
		fields := strings.Fields(raw)
		cmd := strings.ToLower(fields[0])
		rest := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))
		switch cmd {
		case "/goal":
			coord, maxWaves, obj := parseGoalSlashArgs(rest)
			if coord == "" || obj == "" {
				return "Usage: /goal @coordinator [--max-waves N] <objective>", kit.ToneWarning
			}
			if maxWaves > 0 {
				return fmt.Sprintf("Goal → @%s (max %d waves) · %s", coord, maxWaves, obj), kit.ToneInfo
			}
			return fmt.Sprintf("Goal → @%s · %s", coord, obj), kit.ToneInfo
		case "/discuss":
			if m.activeGroup.Policy.DispatchMode == "independent" {
				return "/discuss is disabled in independent dispatch mode", kit.ToneWarning
			}
			known, unknown := m.classifyMentions(rest)
			if len(unknown) > 0 {
				return "Discuss · Unknown @" + strings.Join(unknown, ", @"), kit.ToneWarning
			}
			if len(known) >= 2 {
				return "Discuss  @" + strings.Join(known, " → @"), kit.ToneInfo
			}
			return "Discuss · mention ≥ 2 agents or @all", kit.ToneNeutral
		case "/any":
			if m.activeGroup.Policy.DispatchMode == "independent" {
				return "/any is disabled in independent dispatch mode", kit.ToneWarning
			}
			known, unknown := m.classifyMentions(rest)
			if len(unknown) > 0 {
				return "Any · Unknown @" + strings.Join(unknown, ", @"), kit.ToneWarning
			}
			if len(known) >= 2 {
				return "Any (first wins)  @" + strings.Join(known, " | @"), kit.ToneInfo
			}
			return "Any (first wins) · mention ≥ 2 agents or @all", kit.ToneNeutral
		default:
			return "Command " + cmd + " · Enter to execute", kit.ToneInfo
		}
	}

	known, unknown := m.classifyMentions(raw)
	if len(known) == 0 {
		if len(unknown) > 0 {
			return "Note only · Unknown @" + strings.Join(unknown, ", @"), kit.ToneWarning
		}
		if m.activeGroup.Policy.RequireMention {
			return "Note only · No agents notified (mention @alias or @all)", kit.ToneNeutral
		}
		if len(m.members) > 0 {
			return fmt.Sprintf("Send to %d member(s)", len(m.members)), kit.ToneInfo
		}
		return "Note only · Add members with /add", kit.ToneNeutral
	}
	var out string
	if width < 56 && len(known) > 2 {
		out = fmt.Sprintf("Send to %d agents", len(known))
	} else {
		out = "Send to @" + strings.Join(known, ", @")
	}
	tone := kit.ToneInfo
	if len(unknown) > 0 {
		out += " · Unknown @" + strings.Join(unknown, ", @")
		tone = kit.ToneWarning
	}
	return out, tone
}

func (m *Model) classifyMentions(text string) (known []string, unknown []string) {
	mentions := extractMentions(text)
	if len(mentions) == 0 {
		return nil, nil
	}
	byAlias := make(map[string]string, len(m.members))
	for _, mem := range m.members {
		byAlias[strings.ToLower(mem.Alias)] = mem.Alias
	}
	seenKnown := make(map[string]bool)
	for _, tok := range mentions {
		low := strings.ToLower(tok)
		if low == "all" || low == "everyone" {
			for _, mem := range m.members {
				k := strings.ToLower(mem.Alias)
				if !seenKnown[k] {
					seenKnown[k] = true
					known = append(known, mem.Alias)
				}
			}
			continue
		}
		if canon, ok := byAlias[low]; ok {
			if !seenKnown[low] {
				seenKnown[low] = true
				known = append(known, canon)
			}
		} else {
			unknown = append(unknown, tok)
		}
	}
	return known, unknown
}

func extractMentions(text string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, f := range strings.Fields(text) {
		if !strings.HasPrefix(f, "@") || len(f) <= 1 {
			continue
		}
		tok := strings.TrimRight(f[1:], ".,;:!?)")
		if tok == "" || strings.ContainsAny(tok, `/\"`) || strings.Contains(tok, ".") {
			continue
		}
		low := strings.ToLower(tok)
		if !seen[low] {
			seen[low] = true
			out = append(out, tok)
		}
	}
	return out
}

func parseGoalSlashArgs(arg string) (coord string, maxWaves int, objective string) {
	fields := strings.Fields(arg)
	var rest []string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if coord == "" && strings.HasPrefix(f, "@") {
			coord = strings.TrimPrefix(f, "@")
			continue
		}
		if f == "--max-waves" && i+1 < len(fields) {
			if n, err := strconv.Atoi(fields[i+1]); err == nil && n > 0 {
				maxWaves = n
			}
			i++
			continue
		}
		if strings.HasPrefix(f, "--max-waves=") {
			if n, err := strconv.Atoi(strings.TrimPrefix(f, "--max-waves=")); err == nil && n > 0 {
				maxWaves = n
			}
			continue
		}
		rest = append(rest, f)
	}
	objective = strings.TrimSpace(strings.Join(rest, " "))
	return coord, maxWaves, objective
}

func parseDecisionSlashArgs(arg string) (supersede []string, body string) {
	fields := strings.Fields(arg)
	var rest []string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if (f == "--supersede" || f == "-s") && i+1 < len(fields) {
			supersede = append(supersede, strings.TrimSpace(fields[i+1]))
			i++
			continue
		}
		if strings.HasPrefix(f, "--supersede=") {
			if v := strings.TrimSpace(strings.TrimPrefix(f, "--supersede=")); v != "" {
				supersede = append(supersede, v)
			}
			continue
		}
		rest = append(rest, f)
	}
	return supersede, strings.TrimSpace(strings.Join(rest, " "))
}

func parseCritiqueSlashArgs(arg string) (targets []string, roundRef string, anonymous bool) {
	anonymous = true
	for _, f := range strings.Fields(arg) {
		switch {
		case f == "--no-anonymous":
			anonymous = false
		case f == "--anonymous":
			anonymous = true
		case strings.HasPrefix(f, "@"):
			if a := strings.TrimPrefix(f, "@"); a != "" {
				targets = append(targets, a)
			}
		case roundRef == "":
			roundRef = f
		}
	}
	return targets, roundRef, anonymous
}

func parseCouncilSlashArgs(arg string) (reviewers []string, chair string, anonymous bool, prompt string) {
	anonymous = true
	fields := strings.Fields(arg)
	var rest []string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		switch {
		case f == "--no-anonymous":
			anonymous = false
		case f == "--anonymous":
			anonymous = true
		case f == "--chair" && i+1 < len(fields):
			chair = strings.TrimPrefix(fields[i+1], "@")
			i++
		case strings.HasPrefix(f, "--chair="):
			chair = strings.TrimPrefix(strings.TrimPrefix(f, "--chair="), "@")
		case strings.HasPrefix(f, "@") && len(rest) == 0:
			if a := strings.TrimPrefix(f, "@"); a != "" {
				reviewers = append(reviewers, a)
			}
		default:
			rest = append(rest, f)
		}
	}
	return reviewers, chair, anonymous, strings.TrimSpace(strings.Join(rest, " "))
}

func parseNewGroupSlashArgs(arg string) (name, preset, topic string) {
	fields := strings.Fields(arg)
	var topicParts []string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "--preset" && i+1 < len(fields) {
			preset = strings.TrimSpace(fields[i+1])
			i++
			continue
		}
		if strings.HasPrefix(f, "--preset=") {
			preset = strings.TrimSpace(strings.TrimPrefix(f, "--preset="))
			continue
		}
		if name == "" {
			name = strings.TrimPrefix(f, "#")
			continue
		}
		topicParts = append(topicParts, f)
	}
	return name, preset, strings.TrimSpace(strings.Join(topicParts, " "))
}
