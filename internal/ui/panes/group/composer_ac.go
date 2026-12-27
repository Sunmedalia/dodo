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

	shiftMatches := func(indices []int) []int {
		if len(indices) == 0 {
			return nil
		}
		out := make([]int, len(indices))
		for i, pos := range indices {
			out[i] = pos + 1
		}
		return out
	}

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
					item:  popupItem{label: "@all", detail: "Notify all group members", category: "member", insert: "@all ", matches: shiftMatches(res.Indices)},
					score: res.Score + 100,
				})
			}
			for _, mem := range m.members {
				alias := strings.TrimSpace(mem.Alias)
				if alias == "" {
					continue
				}
				sc, matched := 0, q == ""
				var matchIdx []int
				if !matched {
					if res := fuzzy.Score(q, alias, false); res.Matched {
						sc, matched, matchIdx = res.Score+40, true, shiftMatches(res.Indices)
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
					item:  popupItem{label: "@" + alias, detail: det, category: "member", insert: "@" + alias + " ", matches: matchIdx},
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
			var matchIdx []int
			if q != "" {
				res := fuzzy.Score(q, rel, true)
				if !res.Matched {
					continue
				}
				sc = res.Score
				matchIdx = shiftMatches(res.Indices)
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
					matches:  matchIdx,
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
		// Bare "/" shows primary commands grouped under 4 category section headers.
		if q == "" {
			var grouped []popupItem
			firstSelectable := -1
			for _, cat := range groupCmdCategories {
				var catItems []popupItem
				for _, sc := range groupSlashCommands {
					if sc.category != cat.key || sc.secondary {
						continue
					}
					catItems = append(catItems, popupItem{
						label:     fmt.Sprintf("%-11s", sc.cmd),
						detail:    sc.desc,
						category:  sc.category,
						insert:    sc.cmd + " ",
						directRun: sc.directRun,
					})
				}
				if len(catItems) == 0 {
					continue
				}
				grouped = append(grouped, popupItem{label: cat.title, section: true})
				if firstSelectable < 0 {
					firstSelectable = len(grouped)
				}
				grouped = append(grouped, catItems...)
			}
			if len(grouped) == 0 {
				m.popupOpen = false
				return
			}
			m.popupOpen = true
			m.popupKind = '/'
			m.popupItems = grouped
			m.popupSelected = max(0, firstSelectable)
			return
		}
		for _, sc := range groupSlashCommands {
			cmdName := strings.TrimPrefix(sc.cmd, "/")
			res := fuzzy.Score(q, cmdName, false)
			if !res.Matched {
				continue
			}
			score := res.Score
			if cmdName == q {
				score += 200
			} else if strings.HasPrefix(cmdName, q) {
				score += 40
			}
			if !sc.secondary {
				score += 5
			}
			results = append(results, scored{
				item: popupItem{
					label:     fmt.Sprintf("%-11s", sc.cmd),
					detail:    sc.desc,
					category:  sc.category,
					insert:    sc.cmd + " ",
					directRun: sc.directRun,
					matches:   shiftMatches(res.Indices),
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
	m.popupSelected = 0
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
	if it.section {
		return nil
	}
	m.popupOpen = false
	if it.filePath != "" {
		m.recordMRUFile(it.filePath, ctx)
	}
	// Never execute a slash command on partial completion; direct-run occurs only
	// when the full command is already typed in handleComposerKey.
	m.composer.ApplyTrigger(it.insert)
	return nil
}

// groupRoutingPreview builds the live bottom routing/validation preview strip
// matching legacy TUI v1's groupPreview semantics.
func (m *Model) groupRoutingPreview(width int) (string, kit.BadgeTone) {
	if m.focus == focusTimeline {
		return "i Write   f Filter   / Search   m Members   a Add   p Policy   s Switch   g Top   G Latest", kit.ToneNeutral
	}
	if m.focus == focusMembers {
		if m.railFilterFocus {
			return "Type to filter members · Enter menu · Esc clear · Tab back", kit.ToneInfo
		}
		return "Enter open/reopen · e Edit · w Wake · H Hide · d Remove · m Manage", kit.ToneNeutral
	}
	raw := strings.TrimSpace(m.composer.FullText())
	if m.popupOpen && len(m.popupItems) > 0 {
		if m.popupKind == '/' && m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
			it := m.popupItems[m.popupSelected]
			if !it.section && it.directRun && strings.EqualFold(strings.TrimSpace(it.insert), raw) {
				return "Enter run · Esc dismiss", kit.ToneInfo
			}
		}
		return "Tab/Enter complete · Esc dismiss", kit.ToneInfo
	}

	if raw == "" {
		if m.focusedRoundRef != "" {
			rLbl := "Round " + m.focusedRoundRef
			if m.focusedRound != nil && m.focusedRound.Root > 0 {
				rLbl = fmt.Sprintf("Round #%d", m.focusedRound.Root)
			}
			if width < 58 {
				return rLbl + " · @ Mention · / Cmds", kit.ToneInfo
			}
			return rLbl + " · @ Mention   / Commands   Tab Browse", kit.ToneNeutral
		}
		if width < 58 {
			return "@ Mention   / Commands", kit.ToneNeutral
		}
		return "@ Mention   / Commands   Tab Browse   Shift+Enter New line", kit.ToneNeutral
	}

	if strings.HasPrefix(raw, "/") {
		fields := strings.Fields(raw)
		cmd := strings.ToLower(fields[0])
		rest := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))
		switch cmd {
		case "/goal":
			coord, maxWaves, obj, err := parseGoalSlashArgs(rest)
			if err != nil {
				return err.Error(), kit.ToneWarning
			}
			if maxWaves <= 0 {
				maxWaves = 6
			}
			return fmt.Sprintf("Goal → @%s (max %d waves) · %s", coord, maxWaves, obj), kit.ToneInfo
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

func parseGoalSlashArgs(arg string) (coord string, maxWaves int, objective string, err error) {
	fields := strings.Fields(strings.TrimSpace(arg))
	if len(fields) == 0 {
		return "", 0, "", fmt.Errorf("usage: /goal @lead [--max-waves N] <objective>")
	}
	coord = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(fields[0]), "@"))
	if coord == "" {
		return "", 0, "", fmt.Errorf("goal requires a @coordinator alias")
	}
	var rest []string
	for i := 1; i < len(fields); i++ {
		f := fields[i]
		if len(rest) == 0 && f == "--max-waves" && i+1 < len(fields) {
			i++
			n, perr := strconv.Atoi(fields[i])
			if perr != nil || n < 1 || n > 20 {
				return "", 0, "", fmt.Errorf("--max-waves must be between 1 and 20")
			}
			maxWaves = n
			continue
		}
		if len(rest) == 0 && strings.HasPrefix(f, "--max-waves=") {
			n, perr := strconv.Atoi(strings.TrimPrefix(f, "--max-waves="))
			if perr != nil || n < 1 || n > 20 {
				return "", 0, "", fmt.Errorf("--max-waves must be between 1 and 20")
			}
			maxWaves = n
			continue
		}
		rest = append(rest, f)
	}
	objective = strings.TrimSpace(strings.Join(rest, " "))
	if objective == "" {
		return "", 0, "", fmt.Errorf("usage: /goal @lead [--max-waves N] <objective>")
	}
	return coord, maxWaves, objective, nil
}

func parseDecisionSlashArgs(arg string) (supersede []string, body string, err error) {
	rest := strings.TrimSpace(arg)
	nextToken := func(s string) (tok, tail string) {
		s = strings.TrimLeft(s, " \t\r\n")
		if s == "" {
			return "", ""
		}
		for i, r := range s {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return s[:i], strings.TrimLeft(s[i:], " \t\r\n")
			}
		}
		return s, ""
	}
	appendRefs := func(raw string) error {
		for _, part := range strings.Split(raw, ",") {
			ref := strings.TrimSpace(part)
			if ref == "" {
				return fmt.Errorf("Usage: /decision [--supersede <ref[,ref...]>] <outcome>")
			}
			supersede = append(supersede, ref)
		}
		return nil
	}
	for rest != "" {
		tok, afterTok := nextToken(rest)
		switch {
		case tok == "--supersede" || tok == "-s":
			val, afterVal := nextToken(afterTok)
			if val == "" {
				return nil, "", fmt.Errorf("Usage: /decision [--supersede <ref[,ref...]>] <outcome>")
			}
			if aerr := appendRefs(val); aerr != nil {
				return nil, "", aerr
			}
			rest = afterVal
		case strings.HasPrefix(tok, "--supersede="):
			val := strings.TrimPrefix(tok, "--supersede=")
			if aerr := appendRefs(val); aerr != nil {
				return nil, "", aerr
			}
			rest = afterTok
		default:
			return supersede, strings.TrimSpace(rest), nil
		}
	}
	if len(supersede) > 0 {
		return nil, "", fmt.Errorf("Usage: /decision [--supersede <ref[,ref...]>] <outcome>")
	}
	return nil, "", nil
}

func parseCritiqueSlashArgs(arg, defaultRound string) (targets []string, roundRef string, anonymous bool, err error) {
	anonymous = true
	roundRef = defaultRound
	roundSet := false
	for _, f := range strings.Fields(arg) {
		switch {
		case f == "--no-anonymous" || f == "--attributed":
			anonymous = false
		case f == "--anonymous":
			anonymous = true
		case strings.HasPrefix(f, "@"):
			for _, part := range strings.Split(f, ",") {
				if a := strings.TrimPrefix(strings.TrimSpace(part), "@"); a != "" {
					targets = append(targets, a)
				}
			}
		case !roundSet && !strings.HasPrefix(f, "-"):
			roundRef = f
			roundSet = true
		default:
			return nil, "", false, fmt.Errorf("Usage: /critique [@a @b] [round] [--no-anonymous]")
		}
	}
	return targets, roundRef, anonymous, nil
}

func parseCouncilSlashArgs(arg string) (reviewers []string, chair string, anonymous bool, prompt string, err error) {
	anonymous = true
	fields := strings.Fields(arg)
	var rest []string
	inPrompt := false
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if !inPrompt {
			switch {
			case f == "--no-anonymous" || f == "--attributed":
				anonymous = false
				continue
			case f == "--anonymous":
				anonymous = true
				continue
			case f == "--chair" && i+1 < len(fields):
				chair = strings.ToLower(strings.TrimPrefix(fields[i+1], "@"))
				i++
				continue
			case strings.HasPrefix(f, "--chair="):
				chair = strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(f, "--chair="), "@"))
				continue
			case strings.HasPrefix(f, "@"):
				for _, part := range strings.Split(f, ",") {
					if a := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(part), "@")); a != "" {
						reviewers = append(reviewers, a)
					}
				}
				continue
			}
		}
		inPrompt = true
		rest = append(rest, f)
	}
	prompt = strings.TrimSpace(strings.Join(rest, " "))
	if len(reviewers) < 2 || chair == "" || prompt == "" {
		return nil, "", false, "", fmt.Errorf("Usage: /council @a @b --chair @c <prompt>")
	}
	return reviewers, chair, anonymous, prompt, nil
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
