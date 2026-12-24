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
