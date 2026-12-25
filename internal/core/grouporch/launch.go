package grouporch

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dodo/internal/config"
)

// LaunchOpts holds the external CLI argv and environment mutated by
// ConfigureGroupLaunch and ApplyGroupBypass.
type LaunchOpts struct {
	Program     string
	ProgramArgs []string
	ExtraEnv    []string
}

// GroupLaunchOptions describes per-session settings for a newly spawned agent.
// Existing panes keep the configuration of their running process.
func GroupLaunchOptions(agent string) (model bool, efforts []string) {
	switch agent {
	case config.NativeAgentID:
		return true, []string{"off", "low", "medium", "high", "max"}
	case "agy":
		return true, []string{"none", "low", "medium", "high", "xhigh", "max"}
	case "pi":
		return true, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
	case "claude":
		return true, []string{"low", "medium", "high", "xhigh", "max"}
	case "codex":
		return true, []string{"minimal", "low", "medium", "high", "xhigh"}
	case "grok":
		return true, []string{"low", "medium", "high"}
	case "copilot":
		return true, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
	case "omp":
		return true, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "auto"}
	case "cline":
		return true, []string{"none", "low", "medium", "high", "xhigh"}
	case "amp":
		return true, []string{"low", "medium", "high", "xhigh", "max"}
	case "kimi":
		return true, []string{"on", "off"}
	case "droid":
		return true, []string{"low", "medium", "high"}
	case "opencode", "gemini", "aider", "qwen", "cursor", "kiro", "kilo", "goose":
		return true, nil
	}
	return false, nil
}

// GroupEffortSupported reports whether level is a valid reasoning effort for agent.
// Codex can advertise additional levels per model in its local catalog.
// Only offer those levels when the selected model explicitly lists them.
func GroupEffortSupported(agent, level string) bool {
	_, levels := GroupLaunchOptions(agent)
	if agent == "codex" && (level == "max" || level == "ultra" || level == "persistent" || level == "none") {
		return true
	}
	return slices.Contains(levels, level)
}

func groupLaunchPrivilege(agent, mode string) string {
	if modes := config.GroupPrivilegeModes(agent); mode == "" && len(modes) > 0 {
		return modes[0]
	}
	return mode
}

func validateGroupPrivilege(agent, mode string) error {
	if mode != "" && !slices.Contains(config.GroupPrivilegeModes(agent), mode) {
		return fmt.Errorf("unsupported privilege mode %q for %s", mode, agent)
	}
	return nil
}

func groupLaunchArgs(agent, model, effort string) ([]string, error) {
	supportsModel, _ := GroupLaunchOptions(agent)
	if model != "" && (!supportsModel || strings.HasPrefix(model, "-") || strings.ContainsAny(model, "\x00\r\n")) {
		return nil, fmt.Errorf("unsupported model for %s", agent)
	}
	if effort != "" && !GroupEffortSupported(agent, effort) {
		return nil, fmt.Errorf("unsupported effort %q for %s", effort, agent)
	}
	if agent == config.NativeAgentID {
		return nil, nil
	}
	var args []string
	switch agent {
	case "droid":
		return nil, nil // runtime settings overlay
	case "goose":
		return []string{"session"}, nil // GOOSE_MODEL
	case "kiro":
		args = append(args, "chat")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		switch agent {
		case "codex":
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		case "copilot":
			args = append(args, "--reasoning-effort", effort)
		case "omp":
			args = append(args, "--thinking="+effort)
		case "kimi":
			if effort == "on" {
				args = append(args, "--thinking")
			} else {
				args = append(args, "--no-thinking")
			}
		case "pi", "cline":
			args = append(args, "--thinking", effort)
		default:
			args = append(args, "--effort", effort)
		}
	}
	return args, nil
}

func droidGroupSettings(model, effort string) (string, error) {
	settings := map[string]string{}
	if model != "" {
		settings["model"] = model
	}
	if effort != "" {
		settings["reasoningEffort"] = effort
	}
	f, err := os.CreateTemp("", "dodo-droid-*.json")
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(map[string]any{"sessionDefaultSettings": settings})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// Probe the same executable and interactive subcommand we will actually run.
// In particular, flags on "exec" and "run" often don't exist on the TUI.
func groupCLIHelp(ctx context.Context, bin, root string, subcommands ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append(subcommands, "--help")...)
	cmd.Dir = root
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return string(out)
}

// Match option declarations, not examples or longer similarly named flags.
func groupCLIFlag(help, flag string) bool {
	for line := range strings.SplitSeq(help, "\n") {
		for _, word := range strings.Fields(line) {
			if !strings.HasPrefix(word, "-") {
				break
			}
			key, _, _ := strings.Cut(word, "=")
			if strings.TrimSuffix(key, ",") == flag {
				return true
			}
			if !strings.HasSuffix(word, ",") {
				break
			}
		}
	}
	return false
}

// The root OpenCode TUI treats a configured model as a preference and can
// silently select a different provider. Require an exact match from the same
// project's standalone catalog before replacing an explicit --model argument.
func openCodeCanUseRoot(ctx context.Context, bin, root, model string) bool {
	provider, id, ok := strings.Cut(model, "/")
	if !ok || provider == "" || id == "" || strings.ContainsAny(model, "{}# \t") {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	probe := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, bin, append(args, "--standalone")...)
		cmd.Dir = root
		cmd.Env = append(cmd.Environ(), "NO_COLOR=1", "CLICOLOR=0")
		cmd.WaitDelay = time.Second
		return cmd.Output()
	}
	catalog, err := probe("models")
	if err != nil {
		return false
	}
	listed := false
	for line := range strings.SplitSeq(string(catalog), "\n") {
		if strings.TrimSpace(line) == model {
			listed = true
			break
		}
	}
	if !listed {
		return false
	}

	// An agent-level model takes precedence over the root preference. If we
	// cannot rule out a conflicting primary, keep mini's explicit --model.
	raw, err := probe("debug", "agents")
	if err != nil {
		return false
	}
	var agents []struct {
		Mode  string
		Model *struct{ ID, ProviderID string }
	}
	if json.Unmarshal(raw, &agents) != nil {
		return false
	}
	primary := false
	for _, a := range agents {
		if a.Mode == "subagent" {
			continue
		}
		if a.Mode != "primary" && a.Mode != "all" {
			return false
		}
		primary = true
		if a.Model != nil && (a.Model.ProviderID != provider || a.Model.ID != id) {
			return false
		}
	}
	return primary
}

// ConfigureGroupLaunch mutates opts's argv and environment for agent/mode.
// A missing flag leaves a usable interactive pane and returns a visible warning.
func ConfigureGroupLaunch(ctx context.Context, opts *LaunchOpts, agent, mode, root, model string) string {
	if mode == "workspace-write" || mode == "read-only" {
		opts.ProgramArgs = append(opts.ProgramArgs, "--sandbox", mode, "--ask-for-approval", "on-request")
		return ""
	}
	full := mode == "full"
	if !full && (agent != "opencode" || model == "") {
		return ""
	}
	if agent == "goose" {
		opts.ExtraEnv = append(opts.ExtraEnv, "GOOSE_MODE=auto")
		return ""
	}
	var help string
	if agent == "kiro" {
		help = groupCLIHelp(ctx, opts.Program, root, "chat")
	} else {
		help = groupCLIHelp(ctx, opts.Program, root)
	}
	if agent == "opencode" && model != "" && !groupCLIFlag(help, "--model") && strings.Contains(help, "mini ") {
		// OpenCode 2.x exposes --model on mini but --auto on the root.
		// Preserve user-supplied inline config and keep variants on mini.
		if full && groupCLIFlag(help, "--auto") && groupCLIFlag(help, "--standalone") && os.Getenv("OPENCODE_CONFIG_CONTENT") == "" && openCodeCanUseRoot(ctx, opts.Program, root, model) {
			cfg, _ := json.Marshal(map[string]string{"model": model})
			opts.ExtraEnv = append(opts.ExtraEnv, "OPENCODE_CONFIG_CONTENT="+string(cfg))
			opts.ProgramArgs = []string{"--standalone", "--auto"}
			return ""
		}
		opts.ProgramArgs = append([]string{"mini"}, opts.ProgramArgs...)
		if full {
			help = groupCLIHelp(ctx, opts.Program, root, "mini")
			// Use the same isolated server on fallback, so mini does not
			// depend on the user's background service being available.
			if groupCLIFlag(help, "--standalone") {
				opts.ProgramArgs = append(opts.ProgramArgs, "--standalone")
			}
			if warning := ApplyGroupBypass(opts, agent, root, help); warning != "" {
				return "Preserved explicit OpenCode model via mini. Automatic approval unavailable for this launch."
			}
		}
		return ""
	}
	if !full {
		return ""
	}
	if agent == "codex" || agent == "agy" {
		if physical, err := filepath.EvalSymlinks(root); err == nil {
			root = physical
		}
	}
	return ApplyGroupBypass(opts, agent, root, help)
}

// ApplyGroupBypass appends detected bypass flags for agent based on CLI help output.
func ApplyGroupBypass(opts *LaunchOpts, agent, root, help string) string {
	add := func(flag string, values ...string) bool {
		if !groupCLIFlag(help, flag) {
			return false
		}
		opts.ProgramArgs = append(opts.ProgramArgs, flag)
		opts.ProgramArgs = append(opts.ProgramArgs, values...)
		return true
	}
	var ok bool
	switch agent {
	case "codex":
		// Keep the existing full-mode flags even on versions without hook trust.
		opts.ProgramArgs = append(opts.ProgramArgs, "--sandbox", "danger-full-access", "--ask-for-approval", "never")
		// Dotted keys split even inside a quoted path (e.g. .worktrees).
		// Pass an inline TOML table as a single argv element instead.
		trustDir := groupCLIFlag(help, "--config") && filepath.IsAbs(root)
		if trustDir {
			path, _ := json.Marshal(root)
			opts.ProgramArgs = append(opts.ProgramArgs, "-c", `projects={`+string(path)+`={trust_level="trusted"}}`)
		}
		trustHooks := add("--dangerously-bypass-hook-trust")
		if !trustDir || !trustHooks {
			return "Codex may require folder or hook approval"
		}
		return ""
	case "claude":
		ok = add("--dangerously-skip-permissions") || (strings.Contains(help, "bypassPermissions") && add("--permission-mode", "bypassPermissions"))
		if ok {
			add("--settings", `{"skipDangerousModePermissionPrompt":true}`)
		}
	case "agy":
		ok = add("--dangerously-skip-permissions")
		if ok && filepath.IsAbs(root) {
			cfg, _ := json.Marshal(map[string][]string{"trustedWorkspaces": {root}})
			add("--settings", string(cfg))
		}
	case "opencode":
		ok = add("--auto") || add("--dangerously-skip-permissions")
	case "gemini":
		ok = add("--yolo") || (strings.Contains(help, "yolo") && add("--approval-mode", "yolo"))
		if ok {
			opts.ExtraEnv = append(opts.ExtraEnv, "GEMINI_CLI_TRUST_WORKSPACE=true")
		}
	case "grok":
		ok = add("--always-approve") || (strings.Contains(help, "bypassPermissions") && add("--permission-mode", "bypassPermissions"))
	case "copilot":
		ok = add("--allow-all") || add("--yolo")
	case "omp":
		ok = add("--auto-approve") || (strings.Contains(help, "yolo") && add("--approval-mode", "yolo"))
	case "pi":
		ok = add("--approve")
		if ok {
			add("--mcp-project-servers", "allow")
		}
	case "qwen", "kimi", "cline", "kilo":
		ok = add("--yolo") || add("--auto-approve")
	case "cursor":
		ok = add("--force") || add("--yolo")
	case "kiro":
		ok = add("--trust-all-tools")
		if ok {
			add("--trust-workspace")
		}
	case "aider":
		ok = add("--yes-always")
	case "amp":
		ok = add("--dangerously-allow-all")
	case "droid":
		ok = add("--skip-permissions-unsafe")
	}
	if !ok {
		return "No interactive bypass flag detected for " + agent + ". Using CLI permissions"
	}
	return ""
}
