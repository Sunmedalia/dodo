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
	return "Run a shell command in the workspace root (or an optional cwd; external cwd requires bypass mode and approval except for local temporary directories in bypass mode). Long output is head/tail truncated with the full text saved to a file you can Read."
}
func (BashTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"cwd":{"type":"string","description":"Optional working directory (default workspace root; external cwd requires bypass mode, with approval outside local temporary directories)"},"timeout":{"type":"integer","description":"Timeout in ms (default 120000, max 600000)"}},"required":["command"]}`)
}

func (BashTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Command   string `json:"command"`
		CWD       string `json:"cwd"`
		TimeoutMs int    `json:"timeout"`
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
	if res.Signal != "" {
		meta["signal"] = res.Signal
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
	title := fmt.Sprintf("Run: %s (exit %d)", in.Command, res.ExitCode)
	if res.Signal != "" {
		title = fmt.Sprintf("Run: %s (signal %s)", in.Command, res.Signal)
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
