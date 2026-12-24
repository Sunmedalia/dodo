package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/config"
)

const (
	exitOK         = 0
	exitError      = 1
	exitIncomplete = 2
)

type cliFlags struct {
	prompt       string
	workspace    string
	configPath   string
	configDir    string
	sessionDir   string
	resumeID     string
	listSessions bool
	capabilities bool
	providerID   string
	model        string
	baseURL      string
	apiKey       string
	mode         string
	autoApprove  bool
	denyAll      bool
	approveStdin bool
	mockScript   string
	jsonOutput   bool
	goal         bool
	goalVerify   string
	goalMaxIters int
	loop         bool
	loopMax      int
	maxSteps     int
	maxCost      float64
	timeout      time.Duration
}

func main() {
	code, err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dodo-agent:", err)
		if code == 0 {
			code = exitError
		}
	}
	os.Exit(code)
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	var f cliFlags
	fs := flag.NewFlagSet("dodo-agent", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.prompt, "prompt", "", "Prompt to execute")
	fs.StringVar(&f.workspace, "workspace", "", "Workspace directory (default: current directory)")
	fs.StringVar(&f.configPath, "config", "", "Optional config.json path")
	fs.StringVar(&f.configDir, "config-dir", "", "Optional isolated config directory (works even when empty)")
	fs.StringVar(&f.sessionDir, "session-dir", "", "Optional directory for persisted Native Agent sessions")
	fs.StringVar(&f.resumeID, "resume", "", "Resume an existing persisted session ID")
	fs.BoolVar(&f.listSessions, "list-sessions", false, "List saved sessions for the workspace and exit")
	fs.BoolVar(&f.capabilities, "capabilities", false, "Print declared tools and host capabilities as JSON and exit")
	fs.StringVar(&f.providerID, "provider", "", "LLM provider ID")
	fs.StringVar(&f.model, "model", "", "LLM model ID")
	fs.StringVar(&f.baseURL, "base-url", "", "Optional OpenAI-compatible base URL (usable with empty config dir)")
	fs.StringVar(&f.apiKey, "api-key", "", "Optional API key for --base-url")
	fs.StringVar(&f.mode, "mode", "auto", "Agent mode (auto|plan|ask|bypass)")
	fs.BoolVar(&f.autoApprove, "auto-approve", false, "Auto-approve workspace-scoped tool permission requests")
	fs.BoolVar(&f.denyAll, "deny-all", false, "Automatically reject tool permission requests")
	fs.BoolVar(&f.approveStdin, "approve-stdin", false, "Read interactive approval replies (allow|always|deny|cancel [id]) from stdin")
	fs.StringVar(&f.mockScript, "mock-script", "", "Path to deterministic JSON scripted test model (for offline verification)")
	fs.BoolVar(&f.jsonOutput, "json", false, "Emit structured NDJSON runtime events on stdout")
	fs.BoolVar(&f.goal, "goal", false, "Run in goal mode")
	fs.StringVar(&f.goalVerify, "goal-verify", "", "Verification command for --goal")
	fs.IntVar(&f.goalMaxIters, "goal-max-iters", 0, "Maximum goal iterations")
	fs.BoolVar(&f.loop, "loop", false, "Run in loop mode")
	fs.IntVar(&f.loopMax, "loop-max", 0, "Maximum loop iterations")
	fs.IntVar(&f.maxSteps, "max-steps", -1, "Maximum steps per turn (-1 = inherit config, 0 = unlimited)")
	fs.Float64Var(&f.maxCost, "max-cost", -1, "Maximum USD cost per turn (-1 = inherit config, 0 = unlimited)")
	fs.DurationVar(&f.timeout, "timeout", 0, "Overall execution timeout")

	if err := fs.Parse(args); err != nil {
		return exitError, err
	}
	if f.prompt == "" && fs.NArg() > 0 {
		f.prompt = strings.Join(fs.Args(), " ")
	}
	if f.goal && f.loop {
		return exitError, errors.New("--goal and --loop are mutually exclusive")
	}

	ws := strings.TrimSpace(f.workspace)
	if ws == "" {
		var err error
		ws, err = os.Getwd()
		if err != nil {
			return exitError, err
		}
	}
	if abs, err := filepath.Abs(ws); err == nil {
		ws = abs
	}

	cfgDir := strings.TrimSpace(f.configDir)
	cfgPath := strings.TrimSpace(f.configPath)
	if cfgPath == "" && cfgDir != "" {
		cfgPath = filepath.Join(cfgDir, "config.json")
	}
	sessDir := strings.TrimSpace(f.sessionDir)
	if sessDir == "" && cfgDir != "" {
		sessDir = filepath.Join(cfgDir, "sessions")
	}

	if f.listSessions {
		items, err := agentrt.ListSessions(sessDir, ws, 50)
		if err != nil {
			return exitError, err
		}
		return exitOK, json.NewEncoder(stdout).Encode(items)
	}

	var cfg config.Config
	if cfgPath != "" {
		if _, statErr := os.Stat(cfgPath); statErr == nil {
			loaded, loadErr := config.LoadWithOptions(config.LoadOptions{
				GlobalPath:    cfgPath,
				WorkspaceRoot: ws,
			})
			if loadErr != nil {
				return exitError, loadErr
			}
			cfg = loaded
		} else {
			cfg = config.Default()
			cfg.FilePath = cfgPath
		}
	} else {
		loaded, loadErr := config.LoadWithOptions(config.LoadOptions{WorkspaceRoot: ws})
		if loadErr != nil {
			cfg = config.Default()
		} else {
			cfg = loaded
		}
	}
	na := cfg.NativeAgent
	if f.maxSteps >= 0 {
		na.MaxStepsPerTurn = f.maxSteps
	}
	if f.maxCost >= 0 {
		na.MaxCostUSDPerTurn = f.maxCost
	}
	if f.approveStdin && na.RequireCommandPermission == nil {
		on := true
		na.RequireCommandPermission = &on
	}

	var customProv llm.Provider
	var customProvCfg config.LLMProviderConfig
	provID := strings.TrimSpace(f.providerID)
	model := strings.TrimSpace(f.model)

	if strings.TrimSpace(f.mockScript) != "" {
		mp, err := loadScriptedFileProvider(f.mockScript)
		if err != nil {
			return exitError, err
		}
		customProv = mp
		if provID == "" {
			provID = "mock"
		}
		if model == "" {
			model = "mock-model"
		}
	} else if strings.TrimSpace(f.baseURL) != "" {
		if provID == "" {
			provID = "openai-compat"
		}
		if model == "" {
			model = "test-model"
		}
		customProvCfg = config.LLMProviderConfig{
			Kind:    "openai_chat",
			BaseURL: strings.TrimSpace(f.baseURL),
		}
		p, err := llm.NewProvider(provID, customProvCfg, f.apiKey, "")
		if err != nil {
			return exitError, err
		}
		customProv = p
	}

	if cfgDir == "" && cfg.FilePath != "" {
		cfgDir = filepath.Dir(cfg.FilePath)
	}

	denyAll := f.denyAll || (!f.autoApprove && !f.approveStdin)
	streamOut := harness.StreamAppendText
	if f.jsonOutput {
		streamOut = harness.StreamResettable
	}
	var outMu sync.Mutex
	enc := json.NewEncoder(stdout)

	rtOpts := agentrt.Options{
		WorkspaceRoot:        ws,
		ConfigDir:            cfgDir,
		SessionDir:           sessDir,
		Mode:                 f.mode,
		ProviderID:           provID,
		Model:                model,
		StrictProviderSelect: customProv == nil,
		Config:               na,
		Secrets:              cfg.AgentSecrets,
		MCPSecrets:           cfg.AgentMCPSecrets,
		TrustedFolders:       cfg.TrustedFolders,
		Interactive:          f.approveStdin,
		AutoApprove:          f.autoApprove,
		DenyAll:              denyAll,
		StreamOutput:         streamOut,
		Provider:             customProv,
		ProviderCfg:          customProvCfg,
		OnEvent: func(ev agentrt.RuntimeEvent) {
			outMu.Lock()
			defer outMu.Unlock()
			if f.jsonOutput {
				_ = enc.Encode(ev)
				return
			}
			switch ev.Kind {
			case agentrt.EventPermissionRequested:
				if ev.Permission != nil {
					fmt.Fprintf(stderr, "[permission] id=%s tool=%s title=%s\n", ev.Permission.ID, ev.Permission.ToolName, ev.Permission.Title)
				}
			case agentrt.EventHarness:
				if ev.HarnessEvent == nil {
					return
				}
				switch ev.HarnessEvent.Kind {
				case harness.EventTextDelta:
					fmt.Fprint(stdout, ev.HarnessEvent.Text)
				case harness.EventToolDone:
					status := "ok"
					if ev.HarnessEvent.IsError {
						status = "error"
					}
					fmt.Fprintf(stderr, "\n[tool:%s %s] %s\n", ev.HarnessEvent.ToolName, status, ev.HarnessEvent.Title)
				}
			}
		},
	}

	var (
		sess *agentrt.Session
		err  error
	)
	if strings.TrimSpace(f.resumeID) != "" {
		sess, err = agentrt.ResumeSession(rtOpts, f.resumeID)
	} else {
		sess, err = agentrt.NewSession(rtOpts)
	}
	if err != nil {
		return exitError, err
	}
	defer sess.Close()

	if f.capabilities {
		return exitOK, json.NewEncoder(stdout).Encode(sess.Capabilities())
	}
	if strings.TrimSpace(f.prompt) == "" {
		return exitError, errors.New("--prompt is required (or pass --capabilities / --list-sessions)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if f.timeout > 0 {
		var cancelTimeout context.CancelFunc
		ctx, cancelTimeout = context.WithTimeout(ctx, f.timeout)
		defer cancelTimeout()
	}

	if f.approveStdin && stdin != nil {
		go readApprovalReplies(ctx, stdin, sess)
	}

	var turnRes agentrt.TurnResult
	if f.goal {
		maxCost := f.maxCost
		if maxCost < 0 {
			maxCost = 0
		}
		_, turnRes, err = sess.RunGoal(ctx, harness.GoalConfig{
			Objective:     f.prompt,
			VerifyCmd:     f.goalVerify,
			MaxIterations: f.goalMaxIters,
			MaxCostUSD:    maxCost,
			Timeout:       f.timeout,
		})
	} else if f.loop {
		maxCost := f.maxCost
		if maxCost < 0 {
			maxCost = 0
		}
		_, turnRes, err = sess.RunLoop(ctx, harness.LoopConfig{
			Prompt:        f.prompt,
			MaxIterations: f.loopMax,
			MaxCostUSD:    maxCost,
			Timeout:       f.timeout,
		})
	} else {
		turnRes, err = sess.Send(ctx, f.prompt, harness.PromptOptions{})
	}
	if !f.jsonOutput {
		fmt.Fprintln(stdout)
	}

	switch turnRes.Status {
	case agentrt.TurnCompleted:
		return exitOK, nil
	case agentrt.TurnCancelled, agentrt.TurnIncomplete:
		return exitIncomplete, nil
	default:
		if err != nil {
			return exitError, err
		}
		return exitError, fmt.Errorf("agent ended with status %s", turnRes.Status)
	}
}

func readApprovalReplies(ctx context.Context, r io.Reader, sess *agentrt.Session) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		select {
		case <-ctx.Done():
			return
		default:
		}
		fields := strings.Fields(strings.TrimSpace(sc.Text()))
		if len(fields) == 0 {
			continue
		}
		verb := strings.ToLower(fields[0])
		if verb == "cancel-turn" || verb == "abort" {
			sess.Cancel()
			continue
		}
		dec, err := agentrt.NormalizeDecision(verb)
		if err != nil {
			continue
		}
		permID := ""
		if len(fields) > 1 {
			permID = fields[1]
		}
		_ = sess.ResolvePermission(permID, dec, "stdin")
	}
}
