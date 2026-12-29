package external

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
)

// InteractiveLaunchOpts holds the external CLI argv and environment mutated by
// ConfigureInteractiveLaunch and ApplyBypassFlags.
type InteractiveLaunchOpts struct {
	Program     string
	ProgramArgs []string
	ExtraEnv    []string
}

// InteractiveLaunchOptions describes per-session settings for a newly spawned
// interactive external CLI pane.
func InteractiveLaunchOptions(agent string) (model bool, efforts []string) {
	switch strings.ToLower(strings.TrimSpace(agent)) {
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

// EffortSupported reports whether level is a valid reasoning effort for agent.
func EffortSupported(agent, level string) bool {
	id := strings.ToLower(strings.TrimSpace(agent))
	_, levels := InteractiveLaunchOptions(id)
	if id == "codex" && (level == "max" || level == "ultra" || level == "persistent" || level == "none") {
		return true
	}
	return slices.Contains(levels, level)
}

// BuildInteractiveArgs constructs interactive CLI flags for model and reasoning
// effort without adding a one-shot positional prompt.
func BuildInteractiveArgs(agent, model, effort string) ([]string, error) {
	id := strings.ToLower(strings.TrimSpace(agent))
	supportsModel, _ := InteractiveLaunchOptions(id)
	if model != "" && (!supportsModel || strings.HasPrefix(model, "-") || strings.ContainsAny(model, "\x00\r\n")) {
		return nil, fmt.Errorf("unsupported model for %s", id)
	}
	if effort != "" && !EffortSupported(id, effort) {
		return nil, fmt.Errorf("unsupported effort %q for %s", effort, id)
	}
	var args []string
	switch id {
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
		switch id {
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

// CreateDroidSettingsFile writes a temporary Droid sessionDefaultSettings JSON file.
func CreateDroidSettingsFile(model, effort string) (string, error) {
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

// ProbeCLIHelp probes the same executable and interactive subcommand we will actually run.
// In particular, flags on "exec" and "run" often don't exist on the TUI.
func ProbeCLIHelp(ctx context.Context, bin, root string, subcommands ...string) string {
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

// HasCLIFlag matches option declarations in --help output, not examples or longer flags.
func HasCLIFlag(help, flag string) bool {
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

// ConfigureInteractiveLaunch mutates opts's argv and environment for agent/mode
// (supporting "full"/"bypass", "workspace-write", "read-only", and "default"/"confirm").
// A missing flag leaves a usable interactive pane and returns a visible warning.
func ConfigureInteractiveLaunch(ctx context.Context, opts *InteractiveLaunchOpts, agent, mode, root, model string) string {
	id := strings.ToLower(strings.TrimSpace(agent))
	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode == "workspace-write" {
		opts.ProgramArgs = append(opts.ProgramArgs, "--sandbox", normMode, "--ask-for-approval", "on-request")
		return ""
	}
	if normMode == "read-only" {
		if id == "codex" || id == "" {
			opts.ProgramArgs = append(opts.ProgramArgs, "--sandbox", "read-only", "--ask-for-approval", "on-request")
			return ""
		}
		help := ProbeCLIHelp(ctx, opts.Program, root)
		if HasCLIFlag(help, "--permission-mode") && strings.Contains(help, "plan") {
			opts.ProgramArgs = append(opts.ProgramArgs, "--permission-mode", "plan")
			return ""
		}
		return fmt.Sprintf("cannot enforce read-only mode for %s: unsupported permission flags", id)
	}
	full := normMode == "full" || normMode == "bypass"
	if !full && (id != "opencode" || model == "") {
		return ""
	}
	if id == "goose" {
		opts.ExtraEnv = append(opts.ExtraEnv, "GOOSE_MODE=auto")
		return ""
	}
	var help string
	if id == "kiro" {
		help = ProbeCLIHelp(ctx, opts.Program, root, "chat")
	} else {
		help = ProbeCLIHelp(ctx, opts.Program, root)
	}
	if id == "opencode" && model != "" && !HasCLIFlag(help, "--model") && strings.Contains(help, "mini ") {
		if full && HasCLIFlag(help, "--auto") && HasCLIFlag(help, "--standalone") && os.Getenv("OPENCODE_CONFIG_CONTENT") == "" && openCodeCanUseRoot(ctx, opts.Program, root, model) {
			cfg, _ := json.Marshal(map[string]string{"model": model})
			opts.ExtraEnv = append(opts.ExtraEnv, "OPENCODE_CONFIG_CONTENT="+string(cfg))
			opts.ProgramArgs = []string{"--standalone", "--auto"}
			return ""
		}
		opts.ProgramArgs = append([]string{"mini"}, opts.ProgramArgs...)
		if full {
			help = ProbeCLIHelp(ctx, opts.Program, root, "mini")
			if HasCLIFlag(help, "--standalone") {
				opts.ProgramArgs = append(opts.ProgramArgs, "--standalone")
			}
			if warning := ApplyBypassFlags(opts, id, root, help); warning != "" {
				return "Preserved explicit OpenCode model via mini. Automatic approval unavailable for this launch."
			}
		}
		return ""
	}
	if !full {
		return ""
	}
	if id == "codex" || id == "agy" {
		if physical, err := filepath.EvalSymlinks(root); err == nil {
			root = physical
		}
	}
	return ApplyBypassFlags(opts, id, root, help)
}

// ApplyBypassFlags appends detected bypass flags for agent based on CLI help output.
func ApplyBypassFlags(opts *InteractiveLaunchOpts, agent, root, help string) string {
	id := strings.ToLower(strings.TrimSpace(agent))
	add := func(flag string, values ...string) bool {
		if !HasCLIFlag(help, flag) {
			return false
		}
		opts.ProgramArgs = append(opts.ProgramArgs, flag)
		opts.ProgramArgs = append(opts.ProgramArgs, values...)
		return true
	}
	var ok bool
	switch id {
	case "codex":
		opts.ProgramArgs = append(opts.ProgramArgs, "--sandbox", "danger-full-access", "--ask-for-approval", "never")
		trustDir := HasCLIFlag(help, "--config") && filepath.IsAbs(root)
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
		return "No interactive bypass flag detected for " + id + ". Using CLI permissions"
	}
	return ""
}
