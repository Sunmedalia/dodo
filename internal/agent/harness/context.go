package harness

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
)

const (
	maxProjectMemoryBytes = 24 * 1024
	microCompactKeepTail  = 6
	microCompactMinBytes  = 2048
)

// ProjectMemory holds progressively discovered project instructions & skill stubs.
type ProjectMemory struct {
	Instructions string
	SkillStubs   string
	Sources      []string
}

// LoadProjectMemory discovers repository instructions (DODO.md, AGENTS.md,
// CLAUDE.md, .dodo/rules/*.md) and skill metadata stubs using bounded reads.
func LoadProjectMemory(ctx context.Context, host agent.HostEnv) ProjectMemory {
	return LoadProjectMemoryWithSkills(ctx, host, nil)
}

// LoadProjectMemoryWithSkills discovers repository instructions and formats
// progressive-disclosure skill stubs from catalog (falling back to workspace scan when nil).
func LoadProjectMemoryWithSkills(ctx context.Context, host agent.HostEnv, catalog *skills.Catalog) ProjectMemory {
	root := host.WorkspaceRoot()
	ws := host.Backend()
	var pm ProjectMemory
	var instBuf strings.Builder
	remaining := maxProjectMemoryBytes

	tryFile := func(rel string) {
		if remaining <= 256 {
			return
		}
		abs := joinHostPath(root, rel, host.IsRemote())
		prev, err := ws.ReadPreview(ctx, abs, int64(min(remaining, 12*1024)))
		if err != nil || len(prev.Data) == 0 {
			return
		}
		text := strings.TrimSpace(string(prev.Data))
		if text == "" {
			return
		}
		fmt.Fprintf(&instBuf, "### Project Instructions (%s)\n%s\n\n", rel, text)
		pm.Sources = append(pm.Sources, rel)
		remaining -= len(text)
	}

	for _, name := range []string{"DODO.md", "AGENTS.md", "CLAUDE.md"} {
		tryFile(name)
	}

	// Load .dodo/rules/*.md in deterministic order.
	for _, relRulesDir := range []string{".dodo/rules"} {
		rulesDir := joinHostPath(root, relRulesDir, host.IsRemote())
		if entries, err := ws.ReadDir(ctx, rulesDir); err == nil {
			var names []string
			for _, e := range entries {
				if !e.IsDir && strings.HasSuffix(strings.ToLower(e.Name), ".md") {
					names = append(names, e.Name)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				tryFile(relRulesDir + "/" + name)
			}
		}
	}

	if catalog != nil {
		pm.SkillStubs = catalog.FormatPromptCatalog()
	} else {
		// Fallback progressive skill disclosure when called standalone without a Catalog.
		var skillLines []string
		seenSkills := make(map[string]bool)
		for _, relSkillsDir := range []string{".dodo/skills"} {
			skillsDir := joinHostPath(root, relSkillsDir, host.IsRemote())
			if entries, err := ws.ReadDir(ctx, skillsDir); err == nil {
				for _, e := range entries {
					if !e.IsDir || seenSkills[e.Name] {
						continue
					}
					rel := relSkillsDir + "/" + e.Name + "/SKILL.md"
					abs := joinHostPath(root, rel, host.IsRemote())
					prev, perr := ws.ReadPreview(ctx, abs, 2048)
					if perr != nil || len(prev.Data) == 0 {
						continue
					}
					seenSkills[e.Name] = true
					desc := extractSkillSummary(string(prev.Data))
					skillLines = append(skillLines, fmt.Sprintf("- **%s** (`%s`): %s", e.Name, rel, desc))
				}
			}
		}
		sort.Strings(skillLines)
		if len(skillLines) > 0 {
			pm.SkillStubs = "### Available Workspace Skills (call load_skill or read SKILL.md when relevant)\n" + strings.Join(skillLines, "\n")
		}
	}

	pm.Instructions = strings.TrimSpace(instBuf.String())
	return pm
}

func extractSkillSummary(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(strings.ToLower(t), "description:") {
			return strings.TrimSpace(t[len("description:"):])
		}
	}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || t == "---" || strings.HasPrefix(t, "#") {
			continue
		}
		if len(t) > 140 {
			return safeUTF8Prefix(t, 140) + "…"
		}
		return t
	}
	return "Workspace skill instructions"
}

func joinHostPath(root, rel string, isRemote bool) string {
	if isRemote {
		return strings.TrimRight(root, "/") + "/" + strings.TrimLeft(rel, "/")
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// RunOverlay carries orthogonal Goal or Loop runtime state rendered into the
// dynamic system prompt section (after the static cache breakpoint) so toggling
// or advancing a Goal/Loop never invalidates the cached static prefix.
type RunOverlay struct {
	Goal *GoalState
	Loop *LoopState
}

// BuildSystemSections assembles cache-friendly, layered system prompt sections
// using the default post-edit verification policy.
func BuildSystemSections(mode string, host agent.HostEnv, pm ProjectMemory, repoMap string) []llm.SystemSection {
	return BuildSystemSectionsWithExtension(mode, config.DefaultNativeAgentConfig().EffectiveAutoVerify(), RunOverlay{}, host, pm, repoMap, "")
}

// BuildSystemSectionsWithVerify assembles cache-friendly, layered system prompt sections.
func BuildSystemSectionsWithVerify(mode, autoVerify string, host agent.HostEnv, pm ProjectMemory, repoMap string) []llm.SystemSection {
	return BuildSystemSectionsWithExtension(mode, autoVerify, RunOverlay{}, host, pm, repoMap, "")
}

// BuildSystemSectionsWithOverlay assembles cache-friendly, layered system prompt sections:
//   - Section 0 (static, CachePoint=false): core Dodo Native Agent harness prompt + ACI rules
//   - Section 1 (session-static, CachePoint=true): workspace env + AGENTS.md/rules/skills + session-pinned RepoMap
//     (single cache breakpoint at the end of the static prefix covers Tools + Section 0 + Section 1)
//   - Section 2 (dynamic, CachePoint=false): active mode, autoVerify, and optional Goal/Loop directives
//     so switching modes or advancing iterations never invalidates the static prefix above it.
func BuildSystemSectionsWithOverlay(mode, autoVerify string, overlay RunOverlay, host agent.HostEnv, pm ProjectMemory, repoMap string) []llm.SystemSection {
	return BuildSystemSectionsWithExtension(mode, autoVerify, overlay, host, pm, repoMap, "")
}

// BuildSystemSectionsWithExtension assembles cache-friendly, layered system prompt sections,
// appending non-empty staticExt to Section 1 (before its CachePoint: true boundary).
func BuildSystemSectionsWithExtension(mode, autoVerify string, overlay RunOverlay, host agent.HostEnv, pm ProjectMemory, repoMap, staticExt string) []llm.SystemSection {
	core := strings.TrimSpace(`You are dodo, an autonomous software engineering agent running inside Dodo.

Core Operating Rules:
1. Inspect before claiming: read real code with tools before proposing changes, and report only verified facts.
2. Tools: Read (line-numbered, page with offset/limit), Edit (exact old_string -> new_string; Read the file first; old_string must be unique or use replace_all), Write (create or fully overwrite; Read first when overwriting), Glob (find files), Grep (regex search), Git (read-only status/diff/log/show/blame/branches), Bash (shell).
   - Use ListDir for one directory, Glob/Grep for recursive searches, and Outline to locate declarations before a targeted Read. Batch independent read-only calls together.
   - Prefer MultiEdit for several exact replacements in one previously Read file. Edits run in order and save once if all match.
   - If Edit reports the file changed or old_string was not found, Read the file again before retrying.
3. Follow the active post-edit verification directive in the current mode section below.
4. For multi-step work, use update_plan to keep the user's progress checklist live: call it when starting (first step in_progress, rest pending), call it again immediately at every step transition (mark finished steps completed and the next step in_progress — batch update_plan alongside the next step's tool call so it adds no extra round-trip), and mark all steps completed before your final reply. Never wait until the end to mark completed steps all at once.
5. When a listed Skill applies to the task, call load_skill(name=...) once and reuse its instructions without reloading unless context was compacted; when external MCP tools/resources are needed, call mcp_tool_search first to discover and activate matching MCP tools on demand.
6. Delegate broad read-only codebase exploration or review to spawn_subagent when helpful so your main context stays focused.
7. Respect security boundaries: stay inside the workspace root unless operating in bypass mode under the access rules below, and never modify .git internals. After a policy or user denial stop, explain the restriction and ask for direction. Never retry the operation via another path, command or tool.
8. Remove only disposable demo artifacts you created, or list each retained file and whether you created or modified it in the final reply.
9. Keep shell calls single-purpose. Avoid echo separators. Use JSON Lines for output with multiple records.`)

	var proj strings.Builder
	fmt.Fprintf(&proj, "Workspace root: %s\nTarget OS: %s", host.WorkspaceRoot(), host.TargetOS())
	if host.TargetOS() == "windows" && !host.IsRemote() {
		proj.WriteString("\nWindows: prefer ReadMany, FileInfo, Grep and Edit for files. Use forward slashes in JSON paths. For large files specify offset/limit. For commands in writable modes prefer Exec(program,args) for .exe programs or PowerShell(script) for pipelines. Bash uses cmd.exe syntax on Windows. Call SystemInfo to load ReadMany, FileInfo, Exec and PowerShell schemas on demand and inspect runtime details.")
	} else if host.TargetOS() == "linux" && !host.IsRemote() {
		proj.WriteString("\nLinux: prefer ReadMany, FileInfo, Outline, Grep and Edit/MultiEdit for files; for large files or truncated command spill files, use Grep(path=<spill>) or Read(offset,limit). Call SystemInfo to inspect distro/toolchain/sandbox details and load ReadMany, FileInfo and Exec schemas on demand.")
	}
	if host.IsRemote() {
		proj.WriteString(" (Remote-SSH)")
	}
	if pm.Instructions != "" {
		proj.WriteString("\n\n")
		proj.WriteString(pm.Instructions)
	}
	if pm.SkillStubs != "" {
		proj.WriteString("\n\n")
		proj.WriteString(pm.SkillStubs)
	}
	if strings.TrimSpace(repoMap) != "" {
		proj.WriteString("\n\n")
		proj.WriteString(strings.TrimSpace(repoMap))
	}
	if trimmedExt := strings.TrimSpace(staticExt); trimmedExt != "" {
		proj.WriteString("\n\n")
		proj.WriteString(trimmedExt)
	}

	modeDirective := formatModeDirective(mode, autoVerify)

	if overlay.Goal != nil && overlay.Goal.Status == GoalRunning {
		modeDirective += "\n\n" + formatActiveGoalDirective(overlay.Goal)
	}
	if overlay.Loop != nil && overlay.Loop.Status == LoopRunning {
		modeDirective += "\n\n" + formatActiveLoopDirective(overlay.Loop)
	}

	return []llm.SystemSection{
		{Text: core, CachePoint: false},
		{Text: proj.String(), CachePoint: true},
		{Text: modeDirective, CachePoint: false},
	}
}

func normalizeModeOrDefault(mode string) string {
	normMode, ok := config.NormalizeAgentMode(mode)
	if !ok || normMode == "" {
		return "auto"
	}
	return normMode
}

func normalizeAutoVerifyOrDefault(autoVerify string) string {
	normVerify, vok := config.NormalizeAutoVerify(autoVerify)
	if !vok || normVerify == "" {
		return "on_failure"
	}
	return normVerify
}

func formatVerifyClause(autoVerify string) string {
	switch normalizeAutoVerifyOrDefault(autoVerify) {
	case "off":
		return "Only run build or test commands when the user asks or debugging requires them; otherwise finish concisely after making the requested edits."
	case "always":
		return "verify with builds/tests, and finish with a clear summary of changes."
	default: // "on_failure"
		return "Run focused checks when warranted by the change; fix any failed check before finishing, and conclude with a concise summary of changes."
	}
}

func formatModeDirective(mode, autoVerify string) string {
	verifyClause := formatVerifyClause(autoVerify)
	switch normalizeModeOrDefault(mode) {
	case "plan":
		return "CURRENT MODE: PLAN (READ-ONLY). Research the codebase thoroughly using parallel read-only tools (Read, ListDir, Outline, Glob, Grep, Git, explore/review subagents) and update_plan, then produce a concrete, actionable implementation plan (Goal, Files to Change, Step-by-Step Design, Risks, and Verification). Mutating tools (Edit, MultiEdit, Write, Bash, non-readonly MCP) remain declared for prompt-cache stability but are strictly blocked at execution time in this mode — do NOT call them."
	case "bypass":
		return "CURRENT MODE: BYPASS. Run commands and access files inside and outside the workspace without approval. Stay within the requested task. Respect explicit hook denials and sandbox limits. Never modify .git internals. Work methodically. " + verifyClause
	case "ask":
		return "CURRENT MODE: ASK (STRICTLY READ-ONLY). Answer questions accurately grounded in workspace code without modifying files or running shell commands. Batch parallel read-only tool calls (ListDir, Outline, Read, Glob, Grep, Git, and explore subagents) to inspect code quickly in minimal turns. Mutating tools (Edit, MultiEdit, Write, Bash, update_plan, non-readonly MCP) remain declared for prompt-cache stability but are strictly blocked at execution time — do NOT call them."
	default: // "auto"
		return "CURRENT MODE: AUTO. Proceed with workspace edits, builds and tests without asking in chat. Let the tool request approval for risky commands, external paths or sensitive files according to policy. Batch independent reads. " + verifyClause
	}
}

const planReminderPrefix = "[Dodo plan]"

func stripPlanSyncReminder(text string) string {
	if idx := strings.LastIndex(text, "\n\n"+planReminderPrefix); idx >= 0 && !strings.Contains(text[idx+2:], "\n") {
		return text[:idx]
	}
	if strings.HasPrefix(text, planReminderPrefix) && !strings.Contains(text, "\n") {
		return ""
	}
	return text
}

func prunedResult(p llm.ContentPart, prior []llm.Message) string {
	body := stripPlanSyncReminder(p.Text)
	preview := safeUTF8Prefix(body, 240)
	var hint string
	switch p.ToolName {
	case "Read", "Edit", "MultiEdit", "Write", "Outline", "FileInfo":
		if len(prior) > 0 {
			for _, call := range prior[len(prior)-1].Parts {
				if call.Type != "tool_use" || call.ToolCallID != p.ToolCallID {
					continue
				}
				var args struct {
					Path          string `json:"file_path"`
					Offset, Limit int
				}
				if json.Unmarshal(call.Input, &args) == nil {
					hint = safeUTF8Prefix(args.Path, 160)
					if p.ToolName == "Read" {
						hint += fmt.Sprintf(" offset=%d limit=%d", args.Offset, args.Limit)
					}
				}
				break
			}
		}
	case "ReadMany":
		if len(prior) > 0 {
			for _, call := range prior[len(prior)-1].Parts {
				if call.Type != "tool_use" || call.ToolCallID != p.ToolCallID {
					continue
				}
				var args struct {
					Files []struct {
						Path string `json:"file_path"`
					} `json:"files"`
				}
				if json.Unmarshal(call.Input, &args) == nil && len(args.Files) > 0 {
					var names []string
					for _, f := range args.Files {
						if fp := strings.TrimSpace(f.Path); fp != "" {
							names = append(names, safeUTF8Prefix(fp, 64))
						}
					}
					hint = "files=" + safeUTF8Prefix(strings.Join(names, ","), 240)
				}
				break
			}
		}
	case "ListDir":
		if len(prior) > 0 {
			for _, call := range prior[len(prior)-1].Parts {
				if call.Type != "tool_use" || call.ToolCallID != p.ToolCallID {
					continue
				}
				var args struct {
					Path string `json:"path"`
				}
				if json.Unmarshal(call.Input, &args) == nil && strings.TrimSpace(args.Path) != "" {
					hint = safeUTF8Prefix(args.Path, 160)
				}
				break
			}
		}
	case "Git":
		preview = safeUTF8Prefix(body, 200) + "\n...\n" + safeUTF8Suffix(body, 160)
		if len(prior) > 0 {
			for _, call := range prior[len(prior)-1].Parts {
				if call.Type != "tool_use" || call.ToolCallID != p.ToolCallID {
					continue
				}
				var args struct {
					Action string `json:"action"`
					Path   string `json:"path"`
				}
				if json.Unmarshal(call.Input, &args) == nil {
					hint = strings.TrimSpace(args.Action + " " + args.Path)
				}
				break
			}
		}
	case "Bash", "Exec", "PowerShell":
		preview = safeUTF8Prefix(body, 120) + "\n...\n" + safeUTF8Suffix(body, 360)
	case "Grep", "Glob":
		preview = safeUTF8Prefix(body, 320) + "\n...\n" + safeUTF8Suffix(body, 100)
	case "spawn_subagent":
		var result SubagentResult
		if json.Unmarshal([]byte(body), &result) == nil {
			preview = result.Status + " " + result.StopReason + "\n" + safeUTF8Prefix(result.Report, 360)
		}
	default:
		if p.IsError {
			preview += "\n" + safeUTF8Suffix(body, 160)
		}
	}
	return fmt.Sprintf("%s\n... [pruned %s output: %d bytes total, sha256=%x %s]", preview, p.ToolName, len(body), sha256.Sum256([]byte(body)), hint)
}

const (
	prunedRelatedFilesHint         = "[pruned related_files hint]"
	prunedSupersededDecision       = "[pruned superseded group_decisions]"
	prunedSupersededRoundSummaries = "[pruned superseded group_round_summaries]"
)

var protectedEnvelopeTags = []string{
	"human_message",
	"peer_message",
	"system_message",
	"delegation_report",
}

func protectedTagRanges(s string) [][2]int {
	var ranges [][2]int
	pos := 0
	for pos < len(s) {
		bestStart := -1
		bestTag := ""
		bestOpenEnd := -1
		for _, tag := range protectedEnvelopeTags {
			prefix := "<" + tag
			searchFrom := pos
			for {
				idx := strings.Index(s[searchFrom:], prefix)
				if idx < 0 {
					break
				}
				cand := searchFrom + idx
				afterIdx := cand + len(prefix)
				if afterIdx >= len(s) {
					break
				}
				ch := s[afterIdx]
				if ch != '>' && ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
					searchFrom = afterIdx
					continue
				}
				gt := findTagGT(s, afterIdx)
				if gt < 0 {
					break
				}
				if bestStart < 0 || cand < bestStart {
					bestStart = cand
					bestTag = tag
					bestOpenEnd = gt + 1
				}
				break
			}
		}
		if bestStart < 0 {
			break
		}
		closeTag := "</" + bestTag + ">"
		if closeRel := strings.Index(s[bestOpenEnd:], closeTag); closeRel >= 0 {
			end := bestOpenEnd + closeRel + len(closeTag)
			ranges = append(ranges, [2]int{bestStart, end})
			pos = end
		} else {
			ranges = append(ranges, [2]int{bestStart, len(s)})
			break
		}
	}
	return ranges
}

func overlapsProtectedRange(start, end int, ranges [][2]int) bool {
	for _, r := range ranges {
		if start < r[1] && end > r[0] {
			return true
		}
	}
	return false
}

func findTagOpenClose(s string, startFrom int, tagName string) (start, openEnd, end int, ok bool) {
	prefix := "<" + tagName
	closeTag := "</" + tagName + ">"
	pos := startFrom
	for pos < len(s) {
		idx := strings.Index(s[pos:], prefix)
		if idx < 0 {
			return 0, 0, 0, false
		}
		cand := pos + idx
		afterIdx := cand + len(prefix)
		if afterIdx >= len(s) {
			return 0, 0, 0, false
		}
		ch := s[afterIdx]
		if ch != '>' && ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
			pos = afterIdx
			continue
		}
		gt := findTagGT(s, afterIdx)
		if gt < 0 {
			return 0, 0, 0, false
		}
		openEnd = gt + 1
		closeRel := strings.Index(s[openEnd:], closeTag)
		if closeRel < 0 {
			return 0, 0, 0, false
		}
		return cand, openEnd, openEnd + closeRel + len(closeTag), true
	}
	return 0, 0, 0, false
}

func extractFilePathAttr(tag string) string {
	for i := 0; i < len(tag); i++ {
		if tag[i] == '"' || tag[i] == '\'' {
			q := tag[i]
			i++
			for i < len(tag) && tag[i] != q {
				i++
			}
			continue
		}
		if i+5 <= len(tag) && tag[i:i+5] == "path=" && (i == 0 || tag[i-1] == ' ' || tag[i-1] == '\t' || tag[i-1] == '\n' || tag[i-1] == '\r') {
			j := i + 5
			if j < len(tag) && (tag[j] == '"' || tag[j] == '\'') {
				q := tag[j]
				j++
				k := strings.IndexByte(tag[j:], q)
				if k >= 0 {
					return strings.TrimSpace(tag[j : j+k])
				}
			}
		}
	}
	return ""
}

func findTagGT(s string, afterTagName int) int {
	var quote byte
	for i := afterTagName; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '>' {
			return i
		}
	}
	return -1
}

func extractReferencedFilePaths(block string) []string {
	var paths []string
	seen := make(map[string]bool)
	pos := 0
	for pos < len(block) {
		idx := strings.Index(block[pos:], "<file")
		if idx < 0 {
			break
		}
		cand := pos + idx
		after := cand + len("<file")
		if after >= len(block) {
			break
		}
		ch := block[after]
		if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
			pos = after
			continue
		}
		gt := findTagGT(block, after)
		if gt < 0 {
			break
		}
		tag := block[cand : gt+1]
		if p := extractFilePathAttr(tag); p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
		if gt > cand && block[gt-1] == '/' {
			pos = gt + 1
		} else if closeRel := strings.Index(block[gt+1:], "</file>"); closeRel >= 0 {
			pos = gt + 1 + closeRel + len("</file>")
		} else {
			pos = gt + 1
		}
	}
	return paths
}

func replaceXMLBlocksOutsideProtected(s, tagName string, replFn func(block, inner string) string) (string, int) {
	ranges := protectedTagRanges(s)
	var out strings.Builder
	cursor := 0
	count := 0
	pos := 0
	for pos < len(s) {
		start, openEnd, end, ok := findTagOpenClose(s, pos, tagName)
		if !ok {
			break
		}
		if overlapsProtectedRange(start, end, ranges) {
			pos = openEnd
			continue
		}
		out.WriteString(s[cursor:start])
		out.WriteString(replFn(s[start:end], s[openEnd:end-len("</"+tagName+">")]))
		cursor = end
		pos = end
		count++
	}
	if count == 0 {
		return s, 0
	}
	out.WriteString(s[cursor:])
	return out.String(), count
}

func pruneRelatedFilesBlocks(s string) (string, int) {
	const header = "[Potentially related files, verify with Read]"
	if !strings.Contains(s, header) {
		return s, 0
	}
	ranges := protectedTagRanges(s)
	var out strings.Builder
	cursor := 0
	count := 0
	pos := 0
	for pos < len(s) {
		idx := strings.Index(s[pos:], header)
		if idx < 0 {
			break
		}
		start := pos + idx
		// Only match header at start of string or start of a line.
		if start > 0 && s[start-1] != '\n' {
			pos = start + len(header)
			continue
		}
		end := findRelatedFilesBlockEnd(s, start+len(header), ranges)
		if overlapsProtectedRange(start, end, ranges) {
			pos = start + len(header)
			continue
		}
		out.WriteString(s[cursor:start])
		out.WriteString(prunedRelatedFilesHint)
		cursor = end
		pos = end
		count++
	}
	if count == 0 {
		return s, 0
	}
	out.WriteString(s[cursor:])
	return out.String(), count
}

func findRelatedFilesBlockEnd(s string, afterHeader int, ranges [][2]int) int {
	cur := afterHeader
	if cur < len(s) && s[cur] == '\r' {
		cur++
	}
	if cur < len(s) && s[cur] == '\n' {
		cur++
	} else if cur == len(s) {
		return cur
	}
	for cur < len(s) {
		// Stop before any protected XML boundary or XML tag line.
		for _, r := range ranges {
			if cur >= r[0] && cur < r[1] {
				if cur > 0 && s[cur-1] == '\n' {
					return cur - 1
				}
				return cur
			}
		}
		nlRel := strings.IndexByte(s[cur:], '\n')
		lineEnd := len(s)
		if nlRel >= 0 {
			lineEnd = cur + nlRel
		}
		line := strings.TrimSpace(s[cur:lineEnd])
		if line == "" || strings.HasPrefix(line, "<") {
			if cur > afterHeader && s[cur-1] == '\n' {
				return cur - 1
			}
			return cur
		}
		if nlRel < 0 {
			return len(s)
		}
		cur = lineEnd + 1
	}
	return len(s)
}

func hasLaterGroupTag(messages []llm.Message, fromIdx int, tagName string) bool {
	needle := "<" + tagName
	for k := fromIdx; k < len(messages); k++ {
		if messages[k].Role != llm.RoleUser {
			continue
		}
		for _, p := range messages[k].Parts {
			if p.Type != "text" && p.Type != "" {
				continue
			}
			if !strings.Contains(p.Text, "<group_context ") || !strings.Contains(p.Text, needle) {
				continue
			}
			ranges := protectedTagRanges(p.Text)
			pos := 0
			for pos < len(p.Text) {
				start, openEnd, end, ok := findTagOpenClose(p.Text, pos, tagName)
				if !ok {
					break
				}
				if !overlapsProtectedRange(start, end, ranges) {
					return true
				}
				pos = openEnd
			}
		}
	}
	return false
}

func hasLaterGroupDecisions(messages []llm.Message, fromIdx int) bool {
	return hasLaterGroupTag(messages, fromIdx, "group_decisions")
}

func hasLaterGroupRoundSummaries(messages []llm.Message, fromIdx int) bool {
	return hasLaterGroupTag(messages, fromIdx, "group_round_summaries")
}

func microCompactMessageAt(i int, messages []llm.Message) (llm.Message, int, bool) {
	m := messages[i]
	switch m.Role {
	case llm.RoleTool:
		var newParts []llm.ContentPart
		compacted := 0
		for j, p := range m.Parts {
			if p.Type == "tool_result" && (len(p.Text) > microCompactMinBytes || len(p.Images) > 0) {
				if newParts == nil {
					newParts = append([]llm.ContentPart(nil), m.Parts...)
				}
				if len(p.Text) > microCompactMinBytes {
					newParts[j].Text = prunedResult(p, messages[:i])
				}
				if len(p.Images) > 0 {
					imgCount := len(p.Images)
					newParts[j].Images = nil
					if strings.TrimSpace(newParts[j].Text) != "" {
						newParts[j].Text += fmt.Sprintf("\n[pruned %d attached image(s)]", imgCount)
					} else {
						newParts[j].Text = fmt.Sprintf("[pruned %d attached image(s)]", imgCount)
					}
				}
				compacted++
			}
		}
		if newParts == nil {
			return m, 0, false
		}
		return llm.Message{Role: m.Role, Parts: newParts}, compacted, true

	case llm.RoleUser:
		hasGroupCtx := false
		totalTextBytes := 0
		for _, p := range m.Parts {
			if p.Type != "text" && p.Type != "" {
				continue
			}
			totalTextBytes += len(p.Text)
			if strings.Contains(p.Text, "<group_context ") {
				hasGroupCtx = true
			}
		}
		if !hasGroupCtx || totalTextBytes <= microCompactMinBytes {
			return m, 0, false
		}
		pruneDecisions := hasLaterGroupDecisions(messages, i+1)
		pruneSummaries := hasLaterGroupRoundSummaries(messages, i+1)
		var newParts []llm.ContentPart
		compacted := 0
		for j, p := range m.Parts {
			if p.Type != "text" && p.Type != "" {
				continue
			}
			txt := p.Text
			partCount := 0

			if strings.Contains(txt, "[Potentially related files, verify with Read]") {
				var n int
				txt, n = pruneRelatedFilesBlocks(txt)
				partCount += n
			}
			if strings.Contains(txt, "<group_context ") {
				if strings.Contains(txt, "<referenced_files") {
					var n int
					txt, n = replaceXMLBlocksOutsideProtected(txt, "referenced_files", func(block, _ string) string {
						paths := extractReferencedFilePaths(block)
						if len(paths) == 0 {
							return "[pruned referenced_files]"
						}
						return "[pruned referenced_files: " + strings.Join(paths, ", ") + "]"
					})
					partCount += n
				}
				if pruneDecisions && strings.Contains(txt, "<group_decisions") {
					var n int
					txt, n = replaceXMLBlocksOutsideProtected(txt, "group_decisions", func(_, _ string) string {
						return prunedSupersededDecision
					})
					partCount += n
				}
				if pruneSummaries && strings.Contains(txt, "<group_round_summaries") {
					var n int
					txt, n = replaceXMLBlocksOutsideProtected(txt, "group_round_summaries", func(_, _ string) string {
						return prunedSupersededRoundSummaries
					})
					partCount += n
				}
			}
			if partCount > 0 && txt != p.Text {
				if newParts == nil {
					newParts = append([]llm.ContentPart(nil), m.Parts...)
				}
				newParts[j].Text = txt
				compacted += partCount
			}
		}
		if newParts == nil {
			return m, 0, false
		}
		return llm.Message{Role: m.Role, Parts: newParts}, compacted, true

	default:
		return m, 0, false
	}
}

// MicroCompactUpTo applies pressure-gated non-destructive pruning on a copy of
// messages, compacting oversized tool_result payloads and stale group envelope
// attachments ONLY for indices < cutoff.
// Keeping cutoff fixed (0 during normal operation) keeps the prompt prefix
// byte-identical across turns and preserves provider KV cache hit rates.
func MicroCompactUpTo(messages []llm.Message, cutoff int) ([]llm.Message, int) {
	if cutoff <= 0 || len(messages) == 0 {
		return messages, 0
	}
	if cutoff > len(messages) {
		cutoff = len(messages)
	}
	var out []llm.Message
	compactedCount := 0
	for i := 0; i < cutoff; i++ {
		prunedMsg, n, changed := microCompactMessageAt(i, messages)
		if changed {
			if out == nil {
				out = append([]llm.Message(nil), messages...)
			}
			out[i] = prunedMsg
			compactedCount += n
		}
	}
	if out == nil {
		return messages, 0
	}
	return out, compactedCount
}

// MicroCompactUpToWithTokens applies pressure-gated non-destructive pruning on a
// copy of messages while maintaining aligned per-message and total token counts
// incrementally so unpruned messages are never re-scanned.
func MicroCompactUpToWithTokens(messages []llm.Message, msgTokens []int, totalTokens int, cutoff int) ([]llm.Message, []int, int, int) {
	if len(msgTokens) != len(messages) {
		if len(messages) > 0 {
			msgTokens = make([]int, len(messages))
			totalTokens = 0
			for i, m := range messages {
				t := llm.EstimateMessageTokens(m)
				msgTokens[i] = t
				totalTokens += t
			}
		} else {
			msgTokens = nil
			totalTokens = 0
		}
	}
	if cutoff <= 0 || len(messages) == 0 {
		return messages, msgTokens, totalTokens, 0
	}
	if cutoff > len(messages) {
		cutoff = len(messages)
	}
	var out []llm.Message
	var outTokens []int
	outTotal := totalTokens
	compactedCount := 0
	for i := 0; i < cutoff; i++ {
		prunedMsg, n, changed := microCompactMessageAt(i, messages)
		if changed {
			if out == nil {
				out = append([]llm.Message(nil), messages...)
				outTokens = append([]int(nil), msgTokens...)
			}
			out[i] = prunedMsg
			newTok := llm.EstimateMessageTokens(prunedMsg)
			outTotal += newTok - outTokens[i]
			outTokens[i] = newTok
			compactedCount += n
		}
	}
	if out == nil {
		return messages, msgTokens, totalTokens, 0
	}
	return out[:len(out):len(out)], outTokens[:len(outTokens):len(outTokens)], outTotal, compactedCount
}

// MicroCompact applies MicroCompactUpTo keeping the recent tail untouched.
func MicroCompact(messages []llm.Message) ([]llm.Message, int) {
	if len(messages) <= microCompactKeepTail {
		return messages, 0
	}
	return MicroCompactUpTo(messages, len(messages)-microCompactKeepTail)
}

func estimateSingleMessageTokens(m llm.Message) int {
	return llm.EstimateMessageTokens(m)
}

// SelectCompactionSplit chooses splitIdx in [1..len(msgs)] such that msgs[:splitIdx]
// is summarized into the compaction handoff and msgs[splitIdx:] is preserved verbatim.
// It always respects tool_use/tool_result pairing (never starting the preserved tail
// on an orphaned RoleTool message) and guarantees forward progress.
func SelectCompactionSplit(msgs []llm.Message, tailTokenBudget int) int {
	n := len(msgs)
	if n <= 1 {
		return n
	}
	if tailTokenBudget <= 0 {
		return n
	}
	// Walk backward keeping recent messages within tailTokenBudget, but always
	// compact at least half the history (or at least 1 message for short histories).
	minCompact := 1
	if n >= 6 {
		minCompact = max(2, n/2)
	}
	splitIdx := n
	used := 0
	for i := n - 1; i >= minCompact; i-- {
		tok := estimateSingleMessageTokens(msgs[i])
		if splitIdx < n && used+tok > tailTokenBudget {
			break
		}
		used += tok
		splitIdx = i
	}
	// Never leave an orphaned RoleTool at the start of the preserved tail.
	for splitIdx < n && msgs[splitIdx].Role == llm.RoleTool {
		if splitIdx-1 >= minCompact && msgs[splitIdx-1].Role == llm.RoleAssistant {
			splitIdx--
			break
		}
		splitIdx++
	}
	// Avoid starting the preserved tail with a lone RoleAssistant containing only
	// tool_use without a matching user turn if we can cleanly step past or before it;
	// RoleAssistant following NodeCompaction (RoleUser) is valid as long as its
	// paired RoleTool is kept in the tail (which the loop above already ensures).
	if splitIdx < 1 {
		splitIdx = 1
	}
	if splitIdx > n {
		splitIdx = n
	}
	return splitIdx
}

// BuildCompactionTranscript formats messages into a bounded UTF-8-safe transcript
// that retains both the opening goal/handoff prefix and the most recent activity.
func BuildCompactionTranscript(msgs []llm.Message, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	var transcript strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&transcript, "[%s]\n", strings.ToUpper(string(m.Role)))
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				txt := p.Text
				if len(txt) > 4000 {
					txt = safeUTF8Prefix(txt, 2500) + "\n… [truncated] …\n" + safeUTF8Suffix(txt, 1200)
				}
				transcript.WriteString(txt)
				transcript.WriteByte('\n')
			case "image":
				mime := p.MimeType
				if mime == "" {
					mime = "image"
				}
				fmt.Fprintf(&transcript, "[Attached image (%s)]\n", mime)
			case "tool_use":
				args := summarizeToolInput(p.Input, 400)
				fmt.Fprintf(&transcript, "-> call %s(%s)\n", p.ToolName, args)
			case "tool_result":
				txt := p.Text
				if len(txt) > 900 {
					txt = safeUTF8Prefix(txt, 500) + "\n…\n" + safeUTF8Suffix(txt, 300)
				}
				if len(p.Images) > 0 {
					fmt.Fprintf(&transcript, "<- result %s (err=%v, images=%d): %s\n", p.ToolName, p.IsError, len(p.Images), txt)
				} else {
					fmt.Fprintf(&transcript, "<- result %s (err=%v): %s\n", p.ToolName, p.IsError, txt)
				}
			}
		}
		transcript.WriteByte('\n')
	}
	return limitCompactionTranscript(transcript.String(), maxBytes)
}

func limitCompactionTranscript(raw string, maxBytes int) string {
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return raw
	}
	const sep = "\n\n... [middle transcript omitted for compaction budget] ...\n\n"
	if maxBytes <= len(sep)+32 {
		// Even under very tight budgets, preserve opening goal + recent tail.
		headCap := max(1, maxBytes/3)
		tailCap := maxBytes - headCap - 5
		if tailCap <= 0 {
			return safeUTF8Prefix(raw, maxBytes)
		}
		return safeUTF8Prefix(raw, headCap) + "\n...\n" + safeUTF8Suffix(raw, tailCap)
	}
	// Preserve opening 20-25% (initial User Goal / prior handoff) + latest ~75% (recent work).
	headCap := maxBytes / 5
	if headCap < 64 {
		headCap = maxBytes / 4
	}
	tailCap := maxBytes - headCap - len(sep)
	if tailCap < 64 {
		headCap = (maxBytes - len(sep)) / 3
		tailCap = maxBytes - len(sep) - headCap
	}
	return safeUTF8Prefix(raw, headCap) + sep + safeUTF8Suffix(raw, tailCap)
}

// BuildExtractiveFallbackSummary builds a deterministic 6-section handoff summary
// without calling an LLM, used as a resilient safety net if LLM summarization fails
// during emergency overflow recovery.
func BuildExtractiveFallbackSummary(msgs []llm.Message, focus string) string {
	var userGoal string
	var latestUser string
	var filesMentioned []string
	seenFile := map[string]bool{}
	var recentTools []string
	var recentErrors []string

	for _, m := range msgs {
		switch m.Role {
		case llm.RoleUser:
			for i := len(m.Parts) - 1; i >= 0; i-- {
				if m.Parts[i].Type == "text" && strings.TrimSpace(m.Parts[i].Text) != "" && !isRuntimeStateUpdateText(m.Parts[i].Text) {
					t := strings.TrimSpace(m.Parts[i].Text)
					if userGoal == "" {
						userGoal = safeUTF8Prefix(t, 400)
					}
					latestUser = safeUTF8Prefix(t, 400)
					break
				}
			}
		case llm.RoleAssistant:
			for _, p := range m.Parts {
				if p.Type == "tool_use" {
					entry := p.ToolName
					if len(p.Input) > 0 {
						// Parse full JSON before truncating so tools whose large payload fields
						// (e.g. Write "content" or MultiEdit "edits") precede "file_path" never
						// lose their file path in extractive summaries.
						if fp := extractToolFilePath(p.Input); fp != "" && !seenFile[fp] && len(filesMentioned) < 20 {
							seenFile[fp] = true
							filesMentioned = append(filesMentioned, fp)
						}
						entry += "(" + summarizeToolInput(p.Input, 140) + ")"
					}
					recentTools = append(recentTools, entry)
				}
			}
		case llm.RoleTool:
			for _, p := range m.Parts {
				if p.Type == "tool_result" && p.IsError && strings.TrimSpace(p.Text) != "" {
					line, _, _ := strings.Cut(strings.TrimSpace(p.Text), "\n")
					recentErrors = append(recentErrors, p.ToolName+": "+safeUTF8Prefix(line, 180))
				}
			}
		}
	}
	if len(recentTools) > 12 {
		recentTools = recentTools[len(recentTools)-12:]
	}
	if len(recentErrors) > 5 {
		recentErrors = recentErrors[len(recentErrors)-5:]
	}

	var sb strings.Builder
	sb.WriteString("## 1. User Goal\n")
	if userGoal != "" {
		sb.WriteString(userGoal + "\n")
	} else {
		sb.WriteString("(continued session)\n")
	}
	if focus != "" {
		fmt.Fprintf(&sb, "Compaction focus: %s\n", focus)
	}
	sb.WriteString("\n## 2. Key Files & Symbols Discovered\n")
	if len(filesMentioned) > 0 {
		for _, f := range filesMentioned {
			fmt.Fprintf(&sb, "- `%s`\n", f)
		}
	} else {
		sb.WriteString("- (re-inspect workspace files as needed)\n")
	}
	sb.WriteString("\n## 3. Completed Changes\n")
	if len(recentTools) > 0 {
		for _, t := range recentTools {
			fmt.Fprintf(&sb, "- %s\n", t)
		}
	} else {
		sb.WriteString("- (no tool actions recorded before compaction)\n")
	}
	sb.WriteString("\n## 4. Verification & Diagnostics Status\n")
	if len(recentErrors) > 0 {
		for _, e := range recentErrors {
			fmt.Fprintf(&sb, "- Error: %s\n", e)
		}
	} else {
		sb.WriteString("- No recent tool errors captured; re-run diagnostics/tests after edits.\n")
	}
	sb.WriteString("\n## 5. Active Constraints & Decisions\n- Generated via deterministic extractive fallback to recover context capacity.\n")
	sb.WriteString("\n## 6. Immediate Next Steps\n")
	if latestUser != "" && latestUser != userGoal {
		fmt.Fprintf(&sb, "- Address latest user instruction: %s\n", latestUser)
	} else {
		sb.WriteString("- Continue from preserved recent messages.\n")
	}
	return sb.String()
}

func extractToolFilePath(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	for _, k := range []string{"file_path", "path"} {
		if v, ok := obj[k].(string); ok {
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
	}
	return ""
}

// summarizeToolInput preserves high-signal locator keys (file_path, path, command,
// pattern, query, action, name) ahead of bulky payload fields before truncating.
func summarizeToolInput(raw json.RawMessage, maxBytes int) string {
	s := strings.TrimSpace(string(raw))
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil && len(obj) > 0 {
		var head []string
		for _, k := range []string{"file_path", "path", "command", "pattern", "query", "action", "name", "server"} {
			if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
				head = append(head, fmt.Sprintf("%s=%q", k, safeUTF8Prefix(strings.TrimSpace(v), 120)))
			}
		}
		if len(head) > 0 {
			prefix := strings.Join(head, ", ")
			if len(prefix) >= maxBytes {
				return safeUTF8Prefix(prefix, maxBytes) + "…"
			}
			rem := maxBytes - len(prefix) - 4
			if rem >= 24 {
				return prefix + " | " + safeUTF8Prefix(s, rem) + "…"
			}
			return prefix + " …"
		}
	}
	return safeUTF8Prefix(s, maxBytes) + "…"
}

func safeUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func safeUTF8Suffix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := len(s) - maxBytes
	for cut < len(s) && (s[cut]&0xC0) == 0x80 {
		cut++
	}
	return s[cut:]
}

const compactionSystemPrompt = `You are a Context Compaction Specialist for a coding agent harness.
Summarize the earlier conversation history so the agent can seamlessly continue without losing critical engineering state.
Output strictly in this structured 6-section Markdown format (be concise, exact, and preserve exact file paths, line numbers, symbol names, user decisions, and unresolved errors):

## 1. User Goal
## 2. Key Files & Symbols Discovered
## 3. Completed Changes
## 4. Verification & Diagnostics Status
## 5. Active Constraints & Decisions
## 6. Immediate Next Steps`
