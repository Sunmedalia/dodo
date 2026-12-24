package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/config"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// Exit codes for --agent-run (keep in sync with the flag help text).
const (
	agentExitOK         = 0 // turn ended normally (end_turn)
	agentExitError      = 1 // configuration, provider, or harness error
	agentExitIncomplete = 2 // cancelled, step/cost limit reached (max_turn_requests), max_tokens, or refusal
)

// agentRunExitCodeHelp documents --agent-run exit codes for flag help.
const agentRunExitCodeHelp = "exit codes: 0 = completed, 1 = error, 2 = cancelled / turn limit reached / max_tokens / refusal"

type agentCLIOptions struct {
	Prompt            string
	Mode              string
	ProviderID        string
	Model             string
	AutoApprove       bool
	TrustWorkspaceMCP bool
	JSONOutput        bool
	Workspace         string
	// MaxSteps overrides nativeAgent.maxStepsPerTurn when >= 0 (0 = unlimited).
	MaxSteps int
	// MaxCostUSD overrides nativeAgent.maxCostUSDPerTurn when >= 0 (0 = unlimited).
	MaxCostUSD float64
	// Timeout bounds the whole headless run when > 0.
	Timeout time.Duration
	// Goal mode flags.
	Goal         bool
	GoalVerify   string
	GoalMaxIters int
	GoalAudit    bool
	// Loop mode flags.
	Loop           bool
	LoopInterval   time.Duration
	LoopMax        int
	LoopUntil      string
	LoopUntilMatch string
	LoopFresh      bool
}

// applyAgentCLILimits validates and applies optional --agent-max-steps /
// --agent-max-cost / --agent-timeout overrides. Negative MaxSteps/MaxCostUSD
// mean "inherit from config".
func applyAgentCLILimits(na *config.NativeAgentConfig, opts agentCLIOptions) error {
	if opts.MaxSteps > config.MaxStepsPerTurnLimit {
		return fmt.Errorf("--agent-max-steps must be between 0 (unlimited) and %d", config.MaxStepsPerTurnLimit)
	}
	if opts.MaxCostUSD > 1000 {
		return errors.New("--agent-max-cost must be between 0 (unlimited) and 1000")
	}
	if opts.Timeout < 0 {
		return errors.New("--agent-timeout must not be negative")
	}
	if opts.Goal && opts.Loop {
		return errors.New("--agent-goal and --agent-loop are mutually exclusive")
	}
	if opts.GoalMaxIters < 0 || opts.GoalMaxIters > config.MaxGoalIterationsLimit {
		return fmt.Errorf("--agent-goal-max-iters must be between 0 (default) and %d", config.MaxGoalIterationsLimit)
	}
	if opts.MaxSteps >= 0 {
		na.MaxStepsPerTurn = opts.MaxSteps
	}
	if opts.MaxCostUSD >= 0 {
		na.MaxCostUSDPerTurn = opts.MaxCostUSD
	}
	return nil
}

var newAgentCLIProvider = llm.NewProvider

func resolveCLIWorkspaceMCPTrust(cfg config.Config, ws string, explicitOptIn bool) bool {
	return explicitOptIn || config.IsLocalFolderTrusted(cfg.TrustedFolders, ws)
}

func hasWorkspaceMCPConfig(ws string) bool {
	for _, rel := range []string{".mcp.json", filepath.Join(".dodo", "mcp.json")} {
		if info, err := os.Stat(filepath.Join(ws, rel)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// printConfigLoadWarnings surfaces non-fatal config.Load problems on stderr
// (stdout is reserved for agent output / NDJSON).
func printConfigLoadWarnings(w io.Writer, cfg config.Config) {
	for _, warn := range cfg.LoadWarnings {
		fmt.Fprintf(w, "dodo: warning: %s\n", warn)
	}
}

func runNativeAgentCLI(cfg config.Config, opts agentCLIOptions) (int, error) {
	printConfigLoadWarnings(os.Stderr, cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	na := cfg.NativeAgent
	if err := applyAgentCLILimits(&na, opts); err != nil {
		return agentExitError, err
	}
	if opts.Timeout > 0 {
		var cancelTimeout context.CancelFunc
		ctx, cancelTimeout = context.WithTimeout(ctx, opts.Timeout)
		defer cancelTimeout()
	}

	ws := opts.Workspace
	if strings.TrimSpace(ws) == "" {
		var err error
		ws, err = os.Getwd()
		if err != nil {
			return 1, err
		}
	}
	absWS, err := filepath.Abs(ws)
	if err == nil {
		ws = absWS
	}

	if opts.Mode != "" {
		na.DefaultMode = opts.Mode
	}

	backend := workspace.NewLocalBackendWithResolver(toolpath.NewResolver(cfg.ToolResolverConfig(false)))
	defer backend.Close()
	enc := json.NewEncoder(os.Stdout)
	var outMu sync.Mutex // harness already serializes events; keep output writes atomic regardless

	cfgDir := ""
	if cfg.FilePath != "" {
		cfgDir = filepath.Dir(cfg.FilePath)
	}
	workspaceMCPTrusted := resolveCLIWorkspaceMCPTrust(cfg, ws, opts.TrustWorkspaceMCP)
	streamOutput := harness.StreamAppendText
	if opts.JSONOutput {
		streamOutput = harness.StreamResettable
	}
	rtSess, err := agentrt.NewSession(agentrt.Options{
		StreamOutput:         streamOutput,
		AgentName:            config.NativeAgentID,
		WorkspaceRoot:        ws,
		ConfigDir:            cfgDir,
		Config:               na,
		Secrets:              cfg.AgentSecrets,
		MCPSecrets:           cfg.AgentMCPSecrets,
		TrustedFolders:       cfg.TrustedFolders,
		TrustWorkspaceMCP:    workspaceMCPTrusted,
		ProviderID:           opts.ProviderID,
		Model:                opts.Model,
		StrictProviderSelect: true,
		AutoApprove:          opts.AutoApprove,
		DenyAll:              !opts.AutoApprove,
		ProviderFactory:      newAgentCLIProvider,
		Backend:              backend,
		OnEvent: func(rev agentrt.RuntimeEvent) {
			if rev.Kind != agentrt.EventHarness || rev.HarnessEvent == nil {
				return
			}
			ev := *rev.HarnessEvent
			outMu.Lock()
			defer outMu.Unlock()
			if opts.JSONOutput {
				_ = enc.Encode(ev)
				return
			}
			switch ev.Kind {
			case harness.EventTextDelta:
				fmt.Print(ev.Text)
			case harness.EventToolDone:
				status := "ok"
				if ev.IsError {
					status = "error"
				}
				fmt.Fprintf(os.Stderr, "\n[tool:%s %s] %s\n", ev.ToolName, status, ev.Title)
			case harness.EventSystemNotice, harness.EventVerification:
				fmt.Fprintf(os.Stderr, "\n[harness] %s\n", ev.Text)
			}
		},
	})
	if err != nil {
		return 1, err
	}
	defer rtSess.Close()
	if !rtSess.Capabilities().Host.ReadOnly {
		if !workspaceMCPTrusted && hasWorkspaceMCPConfig(ws) && !opts.JSONOutput {
			fmt.Fprintf(os.Stderr, "[mcp] skipped workspace MCP config in %s (directory not in trustedFolders; pass --agent-trust-workspace-mcp to opt in)\n", ws)
		}
		if notes, _ := rtSess.ConnectMCPServers(ctx); len(notes) > 0 {
			for _, note := range notes {
				if !opts.JSONOutput {
					fmt.Fprintf(os.Stderr, "[mcp] %s\n", note)
				}
			}
		}
	}

	if opts.Goal {
		maxCost := opts.MaxCostUSD
		if maxCost < 0 {
			maxCost = 0
		}
		gState, _, gErr := rtSess.RunGoal(ctx, harness.GoalConfig{
			Objective:      opts.Prompt,
			VerifyCmd:      opts.GoalVerify,
			MaxIterations:  opts.GoalMaxIters,
			MaxCostUSD:     maxCost,
			Timeout:        opts.Timeout,
			VerifySubagent: opts.GoalAudit,
		})
		if !opts.JSONOutput {
			fmt.Println()
		}
		switch gState.Status {
		case harness.GoalCompleted:
			return agentExitOK, nil
		case harness.GoalPaused, harness.GoalBlocked, harness.GoalCancelled:
			return agentExitIncomplete, nil
		default:
			if gErr != nil {
				return agentExitError, gErr
			}
			return agentExitError, fmt.Errorf("goal ended with status %s", gState.Status)
		}
	}
	if opts.Loop {
		maxCost := opts.MaxCostUSD
		if maxCost < 0 {
			maxCost = 0
		}
		lState, _, lErr := rtSess.RunLoop(ctx, harness.LoopConfig{
			Prompt:        opts.Prompt,
			Interval:      opts.LoopInterval,
			MaxIterations: opts.LoopMax,
			UntilCmd:      opts.LoopUntil,
			UntilMatch:    opts.LoopUntilMatch,
			FreshContext:  opts.LoopFresh,
			MaxCostUSD:    maxCost,
			Timeout:       opts.Timeout,
		})
		if !opts.JSONOutput {
			fmt.Println()
		}
		if lState.LastOutcome == "timeout" || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return agentExitIncomplete, nil
		}
		switch lState.Status {
		case harness.LoopCompleted:
			return agentExitOK, nil
		case harness.LoopPaused, harness.LoopCancelled:
			return agentExitIncomplete, nil
		default:
			if lErr != nil {
				return agentExitError, lErr
			}
			return agentExitError, fmt.Errorf("loop ended with status %s", lState.Status)
		}
	}

	turnRes, err := rtSess.Send(ctx, opts.Prompt, harness.PromptOptions{})
	stopReason := turnRes.StopReason
	if !opts.JSONOutput {
		fmt.Println()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		fmt.Fprintf(os.Stderr, "[harness] --agent-timeout %s reached\n", opts.Timeout)
		return agentExitIncomplete, nil
	}
	code := agentExitCode(stopReason, err)
	if err == nil && code != agentExitOK {
		fmt.Fprintf(os.Stderr, "[harness] turn stopped: %s\n", stopReason)
	}
	return code, err
}

// agentExitCode maps a turn outcome to the documented --agent-run exit code.
func agentExitCode(stopReason string, err error) int {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return agentExitIncomplete
		}
		return agentExitError
	}
	switch stopReason {
	case acp.StopReasonEndTurn:
		return agentExitOK
	case acp.StopReasonCancelled, acp.StopReasonMaxTurnRequests, acp.StopReasonMaxTokens, acp.StopReasonRefusal:
		return agentExitIncomplete
	default:
		return agentExitError
	}
}
