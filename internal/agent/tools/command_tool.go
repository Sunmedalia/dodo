package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"

	"dodo/internal/acp"
	"dodo/internal/agent"
)

// CommandRisk classifies shell command blast radius for deterministic approval policy.
// The classifier lives in internal/acp so approval memory can enforce the same rules.
type CommandRisk = acp.CommandRisk

const (
	RiskLow    = acp.RiskLow
	RiskMedium = acp.RiskMedium
	RiskHigh   = acp.RiskHigh
)

// ClassifyCommandRisk inspects a shell command string conservatively.
func ClassifyCommandRisk(command string) (CommandRisk, string) {
	return acp.ClassifyCommandRisk(command)
}

// BashTool executes workspace shell commands via HostEnv (local & Remote-SSH).
type BashTool struct{}

func (BashTool) Name() string   { return "Bash" }
func (BashTool) Kind() string   { return "execute" }
func (BashTool) ReadOnly() bool { return false }
func (BashTool) Description() string {
	return "Run a shell command in the workspace root (or an optional cwd; external cwd requires bypass mode and approval except for local temporary directories in bypass mode). Long output is head/tail truncated with the full text saved to a file you can Read. Set background=true to start a long-running process (dev server, watcher) managed via BashProcess."
}
func (BashTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"cwd":{"type":"string","description":"Optional working directory (default workspace root; external cwd requires bypass mode, with approval outside local temporary directories)"},"timeout":{"type":"integer","description":"Timeout in ms (default 120000, max 600000)"},"background":{"type":"boolean","description":"Run in background (for dev servers/watchers) and return process_id/log_path immediately; inspect or stop with BashProcess"}},"required":["command"]}`)
}

func (BashTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Command    string `json:"command"`
		CWD        string `json:"cwd"`
		TimeoutMs  int    `json:"timeout"`
		Background bool   `json:"background"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Command) == "" {
		return ToolOutput{IsError: true, Text: "Bash requires non-empty \"command\"."}
	}
	if ec.Host.ReadOnly() {
		return ToolOutput{IsError: true, Title: "Run: " + in.Command, Text: "Bash is unavailable: the workspace is read-only (untrusted). Ask the user to trust the folder first."}
	}
	// Read-only modes (ask, plan; legacy review -> ask) strictly forbid shell execution
	// so PathGuard and SensitiveFilePolicy cannot be bypassed via shell arguments or side effects.
	if m := strings.ToLower(strings.TrimSpace(ec.Mode)); m == "ask" || m == "plan" || m == "review" {
		if m == "review" {
			m = "ask"
		}
		return ToolOutput{
			IsError: true,
			Title:   "Blocked in " + m + " mode: " + in.Command,
			Text:    fmt.Sprintf("Bash is disabled in %s mode (strictly read-only). Use ListDir, Outline, Read, Glob, Grep or spawn_subagent, or switch to Auto mode (/auto).", m),
		}
	}
	cwd := ec.Host.WorkspaceRoot()
	cwdOutside := false
	if strings.TrimSpace(in.CWD) != "" {
		resolvedCWD, err := ec.Host.PathGuard().ResolveDir(ctx, in.CWD)
		if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
			extCWD, isOut, extErr := ec.Host.PathGuard().ResolveDirExternal(ctx, in.CWD)
			if extErr == nil {
				resolvedCWD = extCWD
				cwdOutside = isOut
				err = nil
			}
		}
		if err != nil {
			return ToolOutput{
				IsError: true,
				Title:   "Bash cwd denied: " + in.CWD,
				Text:    fmt.Sprintf("Bash cwd denied: %v", err),
			}
		}
		cwd = resolvedCWD
	}

	risk, reason := acp.ClassifyCommandRiskInWorkspace(in.Command, ec.Host.WorkspaceRoot())
	cmdOutside, xwsReason := acp.DetectCrossWorkspaceCommandInDir(in.Command, ec.Host.WorkspaceRoot(), cwd)
	isCrossWorkspace := cwdOutside || cmdOutside
	if cwdOutside {
		if xwsReason == "" {
			xwsReason = "working directory outside workspace: " + cwd
		} else {
			xwsReason = fmt.Sprintf("working directory outside workspace (%s); %s", cwd, xwsReason)
		}
	}

	// Enforce SensitiveFilePolicy on Bash commands so `cat .env` / `head .env`
	// cannot silently bypass Read/Grep sensitive-file controls as RiskLow.
	sensitiveFile := ""
	if !ec.BypassPermissions && ec.SensitiveFilePolicy != "allow" {
		if sensPath, hasSens := acp.DetectSensitiveFileCommand(in.Command); hasSens {
			if ec.SensitiveFilePolicy == "block" {
				return ToolOutput{
					IsError: true,
					Title:   "Bash blocked (sensitive file): " + sensPath,
					Text:    fmt.Sprintf("Command references sensitive file %s, which is blocked by sensitiveFilePolicy=block.", sensPath),
				}
			}
			sensitiveFile = sensPath
		}
	}

	// Keep external cwd and sandbox handling independent from prompt policy.
	reviewExternal := isCrossWorkspace
	if isCrossWorkspace && canAccessOutsideWorkspace(ec) && !ec.Host.IsRemote() {
		reviewExternal, xwsReason = acp.DetectOutsideWorkspaceAndTemp(in.Command, ec.Host.WorkspaceRoot(), cwd)
	}
	// In auto mode, low- and medium-risk workspace commands run directly;
	// high-risk commands, sensitive-file commands, and cross-workspace commands
	// always prompt. Setting nativeAgent.requireCommandPermission=true also gates
	// medium-risk commands.
	needsPrompt := reviewExternal || sensitiveFile != "" || (!ec.BypassPermissions && (risk == RiskHigh || (ec.RequireCommandPermission && risk != RiskLow)))
	if needsPrompt {
		promptRisk := risk.String()
		promptReason := reason
		rawPayload := map[string]any{
			"command": in.Command,
			"cwd":     cwd,
			"risk":    promptRisk,
			"reason":  promptReason,
		}
		if sensitiveFile != "" {
			rawPayload["sensitive_file"] = sensitiveFile
			if promptReason == "" {
				promptReason = "references sensitive file: " + sensitiveFile
			} else {
				promptReason = promptReason + "; references sensitive file: " + sensitiveFile
			}
			rawPayload["reason"] = promptReason
		}
		if isCrossWorkspace {
			rawPayload["cross_workspace"] = true
			rawPayload["cross_workspace_reason"] = xwsReason
			rawPayload["risk"] = RiskHigh.String()
			if promptReason == "" {
				rawPayload["reason"] = "cross-workspace: " + xwsReason
			} else {
				rawPayload["reason"] = promptReason + "; cross-workspace: " + xwsReason
			}
		}
		rawIn, _ := json.Marshal(rawPayload)
		opts := []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
		}
		// High-risk, sensitive-file, and cross-workspace commands never allow
		// persistent allow_always so each execution is explicitly reviewed.
		if risk != RiskHigh && !isCrossWorkspace && sensitiveFile == "" {
			opts = append(opts, acp.PermissionOption{
				OptionID: "allow_always",
				Name:     "Allow always (this exact command)",
				Kind:     acp.PermissionAllowAlways,
			})
		}
		opts = append(opts, acp.PermissionOption{
			OptionID: "reject_once",
			Name:     "Reject",
			Kind:     acp.PermissionRejectOnce,
		})
		toolCallID := "native-cmd-" + sanitizeTag(in.Command)
		title := fmt.Sprintf("Run [%s]: %s", strings.ToUpper(risk.String()), in.Command)
		if isCrossWorkspace {
			toolCallID = "native-xws-cmd-" + sanitizeTag(in.Command)
			if cwdOutside {
				title = fmt.Sprintf("Cross-workspace Run [%s] (cwd=%s): %s", strings.ToUpper(risk.String()), cwd, in.Command)
			} else {
				title = fmt.Sprintf("Cross-workspace Run [%s]: %s", strings.ToUpper(risk.String()), in.Command)
			}
		} else if sensitiveFile != "" {
			toolCallID = "native-sensitive-cmd-" + sanitizeTag(in.Command)
			title = fmt.Sprintf("Run sensitive file command (%s): %s", sensitiveFile, in.Command)
		}
		perm, perr := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				ToolCallID: toolCallID,
				Title:      title,
				Kind:       "execute",
				RawInput:   rawIn,
			},
			Options: opts,
		})
		if perr != nil || perm.Outcome.Outcome != acp.OutcomeSelected || strings.HasPrefix(perm.Outcome.OptionID, "reject") {
			meta := map[string]any{"rejectedCommand": in.Command}
			if isCrossWorkspace {
				meta["crossWorkspace"] = true
			}
			return ToolOutput{
				IsError:  true,
				Metadata: meta,
				Title:    "Command rejected: " + in.Command,
				Text:     "Command execution was rejected by the user. Do not retry the same command without modifying your approach or asking the user.",
			}
		}
	}

	timeout := time.Duration(in.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	timeout = min(timeout, 600*time.Second)

	const streamTailThrottle = 80 * time.Millisecond
	var (
		tailMu       sync.Mutex
		tailBuf      strings.Builder
		lastTailEmit time.Time
		lastTailText string
		tailDirty    bool
	)
	emitTailLocked := func(force bool) {
		if ec.OnStreamTail == nil || !tailDirty {
			return
		}
		now := time.Now()
		if !force && !lastTailEmit.IsZero() && now.Sub(lastTailEmit) < streamTailThrottle {
			return
		}
		tail := lastNLines(ansi.Strip(tailBuf.String()), 6)
		tailDirty = false
		if tail == lastTailText {
			return
		}
		lastTailEmit = now
		lastTailText = tail
		ec.OnStreamTail(tail)
	}

	var extraSandboxWriteRoots []string
	if isCrossWorkspace && ec.BypassPermissions {
		extraSandboxWriteRoots = acp.ExtractCrossWorkspacePaths(in.Command, ec.Host.WorkspaceRoot(), cwd)
	}
	if in.Background {
		if ec.BgProcs == nil {
			return ToolOutput{
				IsError: true,
				Title:   "Run (bg): " + in.Command,
				Text:    "Background process execution is unavailable in this session.",
			}
		}
		info, err := ec.BgProcs.Start(ctx, agent.CommandRequest{
			Command:                in.Command,
			CWD:                    cwd,
			Sandbox:                ec.SandboxCommands,
			SandboxExtraWriteRoots: extraSandboxWriteRoots,
			AllowOutsideWorkspace:  isCrossWorkspace && ec.BypassPermissions,
			SpillDir:               ec.ScratchDir,
		})
		if err != nil {
			return ToolOutput{
				IsError: true,
				Title:   "Run (bg): " + in.Command,
				Text:    fmt.Sprintf("Failed to start background process: %v", err),
			}
		}
		return formatBgProcessOutput("Started background process", info)
	}
	res, err := ec.Host.RunHostCommand(ctx, agent.CommandRequest{
		Command:                in.Command,
		CWD:                    cwd,
		Timeout:                timeout,
		Sandbox:                ec.SandboxCommands,
		SandboxExtraWriteRoots: extraSandboxWriteRoots,
		AllowOutsideWorkspace:  isCrossWorkspace && ec.BypassPermissions,
		OutputCap:              512 * 1024,
		SpillDir:               ec.ScratchDir,
	}, func(chunk []byte) {
		if ec.OnStreamTail == nil || len(chunk) == 0 {
			return
		}
		tailMu.Lock()
		tailBuf.Write(chunk)
		if tailBuf.Len() > 4096 {
			s := validUTF8Suffix(tailBuf.String(), 2048)
			tailBuf.Reset()
			tailBuf.WriteString(s)
		}
		tailDirty = true
		emitTailLocked(false)
		tailMu.Unlock()
	})
	tailMu.Lock()
	emitTailLocked(true)
	tailMu.Unlock()
	if err != nil {
		errText := fmt.Sprintf("Command failed to start: %v", err)
		if cleanOut := strings.TrimSpace(ansi.Strip(res.Output)); cleanOut != "" {
			errText += "\n\nOutput:\n" + cleanOut
		}
		return ToolOutput{
			IsError: true,
			Title:   "Run: " + in.Command,
			Text:    errText,
		}
	}

	cleanOut := ansi.Strip(res.Output)
	shaped, spill := ShapeOutputWithSpill(cleanOut, res.SpillPath, ec.ScratchDir, "cmd", 16*1024)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Command: %s\nExit code: %d (elapsed: %s", in.Command, res.ExitCode, res.Duration.Round(time.Millisecond))
	if res.Signal != "" {
		fmt.Fprintf(&sb, ", terminated by signal: %s", res.Signal)
	}
	if res.TimedOut {
		sb.WriteString(", TIMED OUT")
	}
	if res.Truncated {
		fmt.Fprintf(&sb, ", TRUNCATED: %d bytes total, %d omitted from middle", res.TotalBytes, res.OmittedBytes)
	}
	sb.WriteString(")\n")
	if res.SandboxWarning != "" {
		fmt.Fprintf(&sb, "Warning: %s\n", res.SandboxWarning)
	}
	if res.Truncated && spill != "" && !strings.Contains(shaped, spill) {
		fmt.Fprintf(&sb, "Full raw output saved to %s (page through it with Read file_path=%s offset=N)\n", spill, spill)
	}
	if res.SpillTruncated && spill != "" {
		fmt.Fprintf(&sb, "Note: raw spill file %s reached the 32 MiB cap; later bytes beyond 32 MiB were not written to disk (tail is still preserved below).\n", spill)
	}
	if strings.TrimSpace(shaped) != "" {
		sb.WriteString("\nOutput:\n")
		sb.WriteString(shaped)
	} else {
		sb.WriteString("\n(no output)")
	}
	meta := map[string]any{
		"executedCommand": in.Command,
		"cwd":             cwd,
		"exitCode":        res.ExitCode,
		"timedOut":        res.TimedOut,
		"truncated":       res.Truncated,
	}
	title := fmt.Sprintf("Run: %s (exit %d)", in.Command, res.ExitCode)
	if res.Signal != "" {
		meta["signal"] = res.Signal
		title = fmt.Sprintf("Run: %s (signal %s)", in.Command, res.Signal)
	}
	if res.SpillTruncated {
		meta["spillTruncated"] = true
	}
	if res.TotalBytes > 0 {
		meta["totalBytes"] = res.TotalBytes
	}
	if res.OmittedBytes > 0 {
		meta["omittedBytes"] = res.OmittedBytes
	}
	if res.SandboxWarning != "" {
		meta["sandboxWarning"] = res.SandboxWarning
	}
	return ToolOutput{
		Metadata:  meta,
		IsError:   res.ExitCode != 0 || res.TimedOut || res.Signal != "",
		Title:     title,
		Text:      sb.String(),
		TermTail:  lastNLines(cleanOut, 8),
		SpillPath: spill,
	}
}

func lastNLines(s string, n int) string {
	if s == "" || n <= 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// BashProcessTool manages session-scoped background processes started via
// Bash(background=true): list, inspect status, read log tail, or stop them.
type BashProcessTool struct{}

func (BashProcessTool) Name() string   { return "BashProcess" }
func (BashProcessTool) Kind() string   { return "execute" }
func (BashProcessTool) ReadOnly() bool { return false }
func (BashProcessTool) Description() string {
	return "Manage background processes started with Bash(background=true): list active/completed processes, check status, read recent output logs, or stop a running process."
}
func (BashProcessTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","status","logs","stop"],"description":"Operation to perform"},"process_id":{"type":"string","description":"Background process ID (e.g. bg-1); required for status, logs, stop"},"tail_lines":{"type":"integer","description":"Number of recent log lines to return for action=logs (default 80, max 500)"}},"required":["action"]}`)
}

func (BashProcessTool) Execute(_ context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Action    string `json:"action"`
		ProcessID string `json:"process_id"`
		TailLines int    `json:"tail_lines"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ToolOutput{IsError: true, Text: `BashProcess requires "action" ("list", "status", "logs", or "stop").`}
	}
	if ec.Host.ReadOnly() {
		return ToolOutput{IsError: true, Title: "BashProcess", Text: "BashProcess is unavailable: the workspace is read-only."}
	}
	if m := strings.ToLower(strings.TrimSpace(ec.Mode)); m == "ask" || m == "plan" || m == "review" {
		if m == "review" {
			m = "ask"
		}
		return ToolOutput{IsError: true, Title: "BashProcess", Text: fmt.Sprintf("BashProcess is disabled in %s mode (read-only).", m)}
	}
	if ec.BgProcs == nil {
		return ToolOutput{IsError: true, Title: "BashProcess", Text: "Background process manager is unavailable in this session."}
	}

	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "list":
		items := ec.BgProcs.List()
		if len(items) == 0 {
			return ToolOutput{Title: "BashProcess list", Text: "No background processes have been started in this session."}
		}
		var sb strings.Builder
		for _, info := range items {
			state := "running"
			if !info.Running {
				state = fmt.Sprintf("exited(%d)", info.ExitCode)
			}
			fmt.Fprintf(&sb, "- %s [%s] pid=%d cmd=%q", info.ID, state, info.PID, info.Command)
			if info.LogPath != "" {
				fmt.Fprintf(&sb, " log=%s", info.LogPath)
			}
			sb.WriteByte('\n')
		}
		return ToolOutput{Title: fmt.Sprintf("BashProcess list (%d)", len(items)), Text: strings.TrimRight(sb.String(), "\n")}
	case "status":
		if strings.TrimSpace(in.ProcessID) == "" {
			return ToolOutput{IsError: true, Text: `BashProcess action="status" requires "process_id".`}
		}
		info, err := ec.BgProcs.Status(in.ProcessID)
		if err != nil {
			return ToolOutput{IsError: true, Title: "BashProcess status", Text: err.Error()}
		}
		return formatBgProcessOutput("Status for", info)
	case "logs":
		if strings.TrimSpace(in.ProcessID) == "" {
			return ToolOutput{IsError: true, Text: `BashProcess action="logs" requires "process_id".`}
		}
		info, err := ec.BgProcs.Logs(in.ProcessID, in.TailLines)
		if err != nil {
			return ToolOutput{IsError: true, Title: "BashProcess logs", Text: err.Error()}
		}
		return formatBgProcessOutput("Logs for", info)
	case "stop":
		if strings.TrimSpace(in.ProcessID) == "" {
			return ToolOutput{IsError: true, Text: `BashProcess action="stop" requires "process_id".`}
		}
		info, err := ec.BgProcs.Stop(in.ProcessID)
		if err != nil {
			return ToolOutput{IsError: true, Title: "BashProcess stop", Text: err.Error()}
		}
		return formatBgProcessOutput("Stopped", info)
	default:
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Unknown BashProcess action %q; expected list, status, logs, or stop.", in.Action)}
	}
}

func formatBgProcessOutput(verb string, info agent.BackgroundProcessInfo) ToolOutput {
	state := "running"
	if !info.Running {
		state = fmt.Sprintf("exited (code %d)", info.ExitCode)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s: %s\n", verb, info.ID, state)
	fmt.Fprintf(&sb, "PID: %d | CWD: %s\n", info.PID, info.CWD)
	fmt.Fprintf(&sb, "Command: %s\n", info.Command)
	if info.LogPath != "" {
		fmt.Fprintf(&sb, "Log file: %s (inspect with Read if needed)\n", info.LogPath)
	}
	if info.SandboxWarning != "" {
		fmt.Fprintf(&sb, "Warning: %s\n", info.SandboxWarning)
	}
	cleanTail := ansi.Strip(info.Tail)
	if strings.TrimSpace(cleanTail) != "" {
		sb.WriteString("\nRecent output:\n")
		sb.WriteString(cleanTail)
	} else {
		sb.WriteString("\n(no output yet)")
	}
	meta := map[string]any{
		"processId": info.ID,
		"pid":       info.PID,
		"running":   info.Running,
		"exitCode":  info.ExitCode,
	}
	if info.SandboxWarning != "" {
		meta["sandboxWarning"] = info.SandboxWarning
	}
	isErr := !info.Running && info.ExitCode != 0 && verb == "Started background process"
	return ToolOutput{
		IsError:   isErr,
		Metadata:  meta,
		Title:     fmt.Sprintf("%s %s (%s)", verb, info.ID, state),
		Text:      sb.String(),
		TermTail:  lastNLines(cleanTail, 8),
		SpillPath: info.LogPath,
	}
}
