package cli

import (
	"bufio"
	"bytes"
	"context"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func hookCLISupportsAdditionalContext(agent string) bool {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "gemini", "codex", "agy":
		return true
	default:
		return false
	}
}

func isSharedDaemonHookAgent(agent string) bool {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "agy", "antigravity":
		return true
	default:
		return false
	}
}

func isTerminalReader(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func firstString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func extractLastAssistantFromTranscript(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const tailLimit = 64 * 1024
	offset := st.Size() - tailLimit
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, tailLimit))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		role, _ := obj["role"].(string)
		typ, _ := obj["type"].(string)
		if msg, ok := obj["message"].(map[string]any); ok {
			if r, ok := msg["role"].(string); ok && strings.EqualFold(r, "assistant") {
				if txt := extractTranscriptContentText(msg["content"]); txt != "" {
					return txt
				}
			}
		}
		if strings.EqualFold(role, "assistant") || strings.EqualFold(typ, "assistant") {
			if txt := extractTranscriptContentText(obj["content"]); txt != "" {
				return txt
			}
		}
	}
	return ""
}

func extractTranscriptContentText(content any) string {
	switch c := content.(type) {
	case string:
		return strings.TrimSpace(c)
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t, _ := m["type"].(string); t == "text" || t == "" {
					if s, ok := m["text"].(string); ok && strings.TrimSpace(s) != "" {
						parts = append(parts, strings.TrimSpace(s))
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func mergeHookPayload(req *daemon.MuxHookRequest, raw []byte) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return
	}
	// Remove private fields before deriving telemetry, including Message.
	if policy, ok := m["pi_policy"].(map[string]any); ok && req.Agent == "pi" {
		fields, _ := policy["fields"].(map[string]any)
		incomplete, valid := policy["incomplete"].(bool)
		req.PiPolicy = &daemon.PiPolicyInput{Fields: fields, Incomplete: !valid || incomplete}
		delete(m, "pi_policy")
	}
	req.Payload = m
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if req.Event == "" {
		req.Event = str("hook_event_name", "hookEventName", "event", "type")
	}
	if req.Agent == "" {
		req.Agent = str("agent", "agent_name")
	}
	if req.Tool == "" {
		req.Tool = str("tool_name", "toolName", "tool")
	}
	if req.SessionID == "" {
		req.SessionID = str("session_id", "sessionId", "conversationId", "thread-id", "thread_id")
	}
	if req.CWD == "" {
		req.CWD = str("cwd", "workspace", "working_directory")
	}
	if req.FilePath == "" {
		req.FilePath = str("file_path", "filePath", "path")
	}
	if req.Message == "" {
		normEv := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(req.Event), "-", "_"))
		switch normEv {
		case "stop", "subagentstop", "subagent_stop", "afteragent", "after_agent",
			"agent_turn_complete", "turn_complete", "complete", "completed", "done":
			// Never fall back to user input fields ("prompt" / "lastUserInput") on
			// turn-completion hooks (e.g. AGY Stop), which would broadcast the user's
			// prompt instead of the assistant's reply.
			req.Message = str("last_assistant_message", "last-assistant-message", "assistant_message", "assistantMessage", "prompt_response", "response", "final_response", "finalResponse", "message", "error", "reason", "title", "notification_type", "terminationReason")
			if req.Message == "" {
				if tp := str("transcript_path", "transcriptPath"); tp != "" {
					req.Message = extractLastAssistantFromTranscript(tp)
				}
			}
		default:
			req.Message = str("message", "last_assistant_message", "last-assistant-message", "error", "reason", "prompt", "lastUserInput", "title", "notification_type", "terminationReason")
		}
	}
	if tc, ok := m["toolCall"].(map[string]any); ok {
		if req.Tool == "" {
			if name, ok := tc["name"].(string); ok && strings.TrimSpace(name) != "" {
				req.Tool = strings.TrimSpace(name)
			}
		}
		if args, ok := tc["args"].(map[string]any); ok {
			if req.FilePath == "" {
				for _, k := range []string{"Path", "TargetFile", "AbsolutePath", "file_path", "path"} {
					if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
						req.FilePath = strings.TrimSpace(v)
						break
					}
				}
			}
			if req.Message == "" {
				for _, k := range []string{"CommandLine", "command", "Query", "Path", "TargetFile", "file_path", "path"} {
					if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
						req.Message = strings.TrimSpace(v)
						break
					}
				}
			}
		}
	}
	if ti, ok := m["tool_input"].(map[string]any); ok {
		if req.FilePath == "" {
			for _, k := range []string{"file_path", "path", "target_file", "notebook_path"} {
				if v, ok := ti[k].(string); ok && strings.TrimSpace(v) != "" {
					req.FilePath = strings.TrimSpace(v)
					break
				}
			}
		}
		if req.Message == "" {
			for _, k := range []string{"command", "description", "file_path", "path", "pattern"} {
				if v, ok := ti[k].(string); ok && strings.TrimSpace(v) != "" {
					req.Message = strings.TrimSpace(v)
					break
				}
			}
		}
	}
}

func hookCmdConfig(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	binary := fs.String("binary", "", "dodo binary command")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook config <claude|gemini|codex|cursor|agy|pi|opencode|generic>")
	}
	bin, _ := config.ResolveHookBinary(pos[0], *binary)
	snippet, err := config.ExternalHookConfigSnippet(pos[0], bin)
	if err != nil {
		return 1, err
	}
	fmt.Fprint(env.Stdout, snippet)
	return 0, nil
}

func hookCmdInstall(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "install into project-local settings")
	cfgFile := fs.String("config-file", "", "override settings file path")
	binary := fs.String("binary", "", "dodo binary command (default: auto-resolved)")
	dryRun := fs.Bool("dry-run", false, "print resulting file without writing")

	pos, err := parseInterspersedFlags(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(env.Stdout, "Usage: dodo hook install <claude|gemini|codex|cursor|agy|pi|opencode> [options]")
		fs.SetOutput(env.Stdout)
		fs.PrintDefaults()
		return 0, nil
	}
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook install <claude|gemini|codex|cursor|agy|pi|opencode> [--project] [--dry-run]")
	}
	agent, err := config.NormalizeHookAgentID(pos[0])
	if err != nil {
		return 1, err
	}
	path := strings.TrimSpace(*cfgFile)
	if path == "" {
		path, err = config.ExternalHookSettingsPath(agent, *project, "", "")
		if err != nil {
			return 1, err
		}
	}
	bin, resolved := config.ResolveHookBinary(pos[0], *binary)
	res, err := config.InstallExternalHook(agent, path, bin, *dryRun)
	if err != nil {
		return 1, err
	}
	if *dryRun {
		fmt.Fprint(env.Stdout, res.Preview)
		return 0, nil
	}
	if res.AlreadyInstalled {
		fmt.Fprintf(env.Stdout, "Dodo hooks for %s already installed and up to date in %s (binary: %s)\n", res.Agent, res.Path, res.Binary)
	} else {
		var parts []string
		if res.Added > 0 {
			parts = append(parts, fmt.Sprintf("installed %d (%s)", res.Added, strings.Join(res.AddedEvents, ", ")))
		}
		if res.Updated > 0 {
			parts = append(parts, fmt.Sprintf("repaired/updated %d (%s)", res.Updated, strings.Join(res.UpdatedEvents, ", ")))
		}
		fmt.Fprintf(env.Stdout, "Configured Dodo hooks for %s in %s: %s\n", res.Agent, res.Path, strings.Join(parts, "; "))
		fmt.Fprintf(env.Stdout, "  Binary: %s\n", res.Binary)
	}
	if agent == "pi" && (*project || strings.Contains(filepath.ToSlash(res.Path), "/.pi/extensions/")) {
		fmt.Fprintln(env.Stdout, "  Note: Pi does not auto-load project-local extensions in untrusted projects; start Pi with `pi --approve` (or install user-scope with `dodo hook install pi`).")
	}
	if agent == "codex" && *project {
		fmt.Fprintln(env.Stdout, "  Note: Codex only loads project-local `.codex/hooks.json` in trusted projects (or with `--dangerously-bypass-hook-trust`); if hooks do not fire, trust the folder or install user-scope with `dodo hook install codex`.")
	}
	if !resolved && env.Stderr != nil {
		fmt.Fprintf(env.Stderr, "Warning: %q was not found on PATH; if hooks do not fire, reinstall with --binary /abs/path/to/dodo\n", bin)
	}
	return 0, nil
}

func hookCmdUninstall(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook uninstall", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "uninstall from project-local settings")
	cfgFile := fs.String("config-file", "", "override settings file path")
	dryRun := fs.Bool("dry-run", false, "preview hooks to remove without modifying disk")
	yes := fs.Bool("yes", false, "skip interactive confirmation prompt")
	yesShort := fs.Bool("y", false, "skip interactive confirmation prompt")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook uninstall <claude|gemini|codex|cursor|agy|pi|opencode> [--project] [--dry-run] [--yes]")
	}
	agent, err := config.NormalizeHookAgentID(pos[0])
	if err != nil {
		return 1, err
	}
	path := strings.TrimSpace(*cfgFile)
	if path == "" {
		path, err = config.ExternalHookSettingsPath(agent, *project, "", "")
		if err != nil {
			return 1, err
		}
	}
	plan, err := config.PlanUninstallExternalHook(agent, path)
	if err != nil {
		return 1, err
	}
	switch {
	case plan.NotFound:
		fmt.Fprintf(env.Stdout, "No %s settings found at %s\n", plan.Agent, plan.Path)
		return 0, nil
	case plan.Removed == 0:
		fmt.Fprintf(env.Stdout, "No Dodo hooks found in %s\n", plan.Path)
		return 0, nil
	}

	fmt.Fprintf(env.Stdout, "Will remove %d Dodo hook(s) for %s:\n", plan.Removed, plan.Agent)
	fmt.Fprintf(env.Stdout, "  File:   %s\n", plan.Path)
	fmt.Fprintf(env.Stdout, "  Events (%d): %s\n", len(plan.RemovedEvents), strings.Join(plan.RemovedEvents, ", "))
	for _, entry := range plan.RemovedEntries {
		fmt.Fprintf(env.Stdout, "    - %-20s %s\n", entry.Event, entry.Command)
	}
	if plan.PreservedUser {
		fmt.Fprintln(env.Stdout, "  (Other user settings and custom hooks in this file will be preserved.)")
	}
	if plan.SkippedCombined > 0 {
		fmt.Fprintf(env.Stdout, "  Note: %d combined shell hook(s) will be preserved untouched.\n", plan.SkippedCombined)
	}
	if *dryRun {
		fmt.Fprintln(env.Stdout, "Dry-run: no files were modified.")
		return 0, nil
	}

	if !(*yes || *yesShort) {
		if env.Stdin == nil {
			return 1, errors.New("uninstall requires confirmation (re-run with --yes/-y or --dry-run)")
		}
		fmt.Fprint(env.Stdout, "Confirm uninstall? [y/N]: ")
		line, readErr := bufio.NewReader(env.Stdin).ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return 1, readErr
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			fmt.Fprintln(env.Stdout, "Uninstall cancelled. No files were modified.")
			return 0, nil
		}
	}

	res, err := config.UninstallExternalHook(agent, path)
	if err != nil {
		return 1, err
	}
	fmt.Fprintf(env.Stdout, "Removed %d Dodo hook(s) for %s from %s\n", res.Removed, res.Agent, res.Path)
	if len(res.RemovedEvents) > 0 {
		fmt.Fprintf(env.Stdout, "  Deleted events: %s\n", strings.Join(res.RemovedEvents, ", "))
	}
	return 0, nil
}

func hookCmdStatus(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if g.ConfigPath == "" {
		g.ConfigPath = config.ResolveGlobalConfigPath("")
	}
	bindCommonMuxFlags(fs, &g)
	project := fs.Bool("project", false, "check project-local settings")
	_, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(env.Stdout)
			fs.Usage()
			return 0, nil
		}
		return 1, err
	}
	scope := "user"
	if *project {
		scope = "project"
	}
	var extraPaths []string
	if cfg, cerr := config.Load(g.ConfigPath); cerr == nil {
		extraPaths = cfg.ExtraPaths
	}
	statuses := config.DetectExternalHarnesses(config.HarnessDetectOptions{
		Project:    *project,
		ExtraPaths: extraPaths,
	})
	d, dErr := resolveMuxDaemonWithEnv(g, env)
	if g.JSON {
		type daemonStatus struct {
			Reachable  bool   `json:"reachable"`
			SocketPath string `json:"socketPath,omitempty"`
		}
		ds := daemonStatus{Reachable: dErr == nil}
		if dErr == nil {
			ds.SocketPath = d.SocketPath
		}
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(map[string]any{
			"ok":        true,
			"scope":     scope,
			"harnesses": statuses,
			"daemon":    ds,
		})
	}
	fmt.Fprintf(env.Stdout, "Dodo External Agent Hooks (%s scope)\n", scope)
	for _, st := range statuses {
		state := "not found"
		if st.SupportsHook {
			switch {
			case st.Hooked && st.NeedsRepair:
				state = "needs repair"
			case st.Hooked:
				state = "hooked"
			case st.Detected:
				state = "not installed"
			}
			fmt.Fprintf(env.Stdout, "  %-10s %-14s (%s)\n", st.ID, state, st.SettingsPath)
			for _, issue := range st.HookIssues {
				fmt.Fprintf(env.Stdout, "             ! %s\n", issue)
			}
			if st.NeedsRepair {
				if *project {
					fmt.Fprintf(env.Stdout, "             → fix: dodo hook install %s --project\n", st.ID)
				} else {
					fmt.Fprintf(env.Stdout, "             → fix: dodo hook install %s\n", st.ID)
				}
			}
		} else if st.Detected {
			fmt.Fprintf(env.Stdout, "  %-10s %-14s (%s)\n", st.ID, "detected", st.BinaryPath)
		}
	}
	if dErr == nil {
		fmt.Fprintf(env.Stdout, "  %-10s %-14s (%s)\n", "daemon", "reachable", d.SocketPath)
	} else {
		fmt.Fprintf(env.Stdout, "  %-10s %s\n", "daemon", "not running")
	}
	return 0, nil
}

func hookCmdTest(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "test project-local settings")
	cfgFile := fs.String("config-file", "", "override settings file path")
	sockPath := fs.String("socket", g.SocketPath, "daemon socket path")
	daemonID := fs.String("daemon", g.DaemonID, "daemon id")
	dirFlag := fs.String("dir", g.Dir, "project directory")
	cfgPath := fs.String("config", g.ConfigPath, "dodo config path")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook test <claude|gemini|codex|cursor|agy|pi|opencode> [--project]")
	}
	agent, err := config.NormalizeHookAgentID(pos[0])
	if err != nil {
		return 1, err
	}
	path := strings.TrimSpace(*cfgFile)
	if path == "" {
		path, err = config.ExternalHookSettingsPath(agent, *project, "", "")
		if err != nil {
			return 1, err
		}
	}

	failed := false
	insp := config.InspectExternalHook(agent, path)
	fmt.Fprintf(env.Stdout, "Testing Dodo hook for %s (%s)\n", agent, path)
	if !insp.Installed {
		fmt.Fprintf(env.Stdout, "  [FAIL] No Dodo hooks installed in %s\n", path)
		fmt.Fprintf(env.Stdout, "         → run: dodo hook install %s\n", agent)
		return 1, nil
	}
	fmt.Fprintf(env.Stdout, "  [OK]   Installed events (%d): %s\n", len(insp.Events), strings.Join(insp.Events, ", "))
	if len(insp.Issues) > 0 {
		failed = true
		for _, issue := range insp.Issues {
			fmt.Fprintf(env.Stdout, "  [FAIL] %s\n", issue)
		}
		fmt.Fprintf(env.Stdout, "         → run: dodo hook install %s to repair\n", agent)
	} else {
		fmt.Fprintln(env.Stdout, "  [OK]   Hook configuration schema & binary path look valid")
	}

	cwd := strings.TrimSpace(*dirFlag)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	opts := muxGlobalOpts{
		ConfigPath: *cfgPath,
		DaemonID:   *daemonID,
		SocketPath: *sockPath,
		Dir:        *dirFlag,
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = config.Path()
	}
	d, dErr := resolveHookDaemonWithEnv(opts, cwd, env)
	if dErr != nil {
		fmt.Fprintf(env.Stdout, "  [FAIL] Dodo daemon not reachable: %v\n", dErr)
		fmt.Fprintln(env.Stdout, "         → start Dodo in this project (without --no-daemon) before testing")
		return 1, nil
	}
	fmt.Fprintf(env.Stdout, "  [OK]   Dodo daemon reachable (%s)\n", d.SocketPath)

	// Invoke the installed binary end-to-end when available; otherwise fall back to RPC smoke check.
	bin := ""
	if len(insp.Commands) > 0 {
		bin = config.ExtractShellCommandBinary(insp.Commands[0])
	}
	if bin != "" {
		sample, _ := json.Marshal(map[string]any{
			"hook_event_name":   "Notification",
			"notification_type": "idle_prompt",
			"message":           "dodo hook self-test",
			"cwd":               cwd,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "hook", "emit", "--strict", "--no-inbox", "--agent", agent, "--socket", d.SocketPath)
		cmd.Stdin = bytes.NewReader(sample)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		if runErr := cmd.Run(); runErr != nil {
			failed = true
			detail := strings.TrimSpace(errBuf.String())
			if detail == "" {
				detail = runErr.Error()
			}
			fmt.Fprintf(env.Stdout, "  [FAIL] End-to-end command execution failed (%s): %s\n", filepath.Base(bin), detail)
		} else {
			fmt.Fprintf(env.Stdout, "  [OK]   End-to-end hook emit succeeded via %s\n", bin)
		}
	}

	if failed {
		return 1, nil
	}
	fmt.Fprintf(env.Stdout, "All hook checks passed for %s.\n", agent)
	return 0, nil
}
