package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// LoopKind distinguishes continuous iteration loops from periodic scheduled loops.
type LoopKind string

const (
	LoopKindContinuous LoopKind = "continuous"
	LoopKindPeriodic   LoopKind = "periodic"
)

// LoopStatus represents the lifecycle state of a /loop run.
type LoopStatus string

const (
	LoopIdle      LoopStatus = ""
	LoopRunning   LoopStatus = "running"
	LoopWaiting   LoopStatus = "waiting"
	LoopPaused    LoopStatus = "paused"
	LoopCompleted LoopStatus = "completed"
	LoopFailed    LoopStatus = "failed"
	LoopCancelled LoopStatus = "cancelled"
)

const (
	defaultLoopCooldown   = 1 * time.Second
	maxLoopConsecutiveErr = 3
	maxLoopPeriodicIters  = 1000
)

// LoopIntervalBounds controls accepted periodic intervals (overridable in tests).
var (
	minLoopInterval = 10 * time.Second
	maxLoopInterval = 24 * time.Hour
)

// LoopConfig configures a continuous or periodic /loop run.
type LoopConfig struct {
	Prompt        string        `json:"prompt"`
	Kind          LoopKind      `json:"kind"`
	Interval      time.Duration `json:"interval,omitempty"`
	MaxIterations int           `json:"maxIterations,omitempty"`
	UntilCmd      string        `json:"untilCmd,omitempty"`
	UntilMatch    string        `json:"untilMatch,omitempty"`
	FreshContext  bool          `json:"freshContext,omitempty"`
	MaxCostUSD    float64       `json:"maxCostUsd,omitempty"`
	Timeout       time.Duration `json:"timeout,omitempty"`
	Cooldown      time.Duration `json:"cooldown,omitempty"`
}

// LoopState tracks runtime progress for an active or recent Loop.
type LoopState struct {
	ID                string     `json:"id"`
	Config            LoopConfig `json:"config"`
	Status            LoopStatus `json:"status"`
	Iteration         int        `json:"iteration"`
	LastOutcome       string     `json:"lastOutcome,omitempty"` // "ok" | "error" | "until_met" | "cancelled"
	LastSummary       string     `json:"lastSummary,omitempty"`
	LastUntilOut      string     `json:"lastUntilOut,omitempty"`
	LastError         string     `json:"lastError,omitempty"`
	ConsecutiveErrors int        `json:"consecutiveErrors,omitempty"`
	StartedAt         time.Time  `json:"startedAt"`
	LastRunAt         time.Time  `json:"lastRunAt,omitempty"`
	NextRunAt         time.Time  `json:"nextRunAt,omitempty"`
	TotalCostNano     int64      `json:"totalCostNano,omitempty"`
}

// IsActive reports whether the Loop is currently running, waiting, or paused.
func (l *LoopState) IsActive() bool {
	return l != nil && (l.Status == LoopRunning || l.Status == LoopWaiting || l.Status == LoopPaused)
}

func cloneLoopState(l *LoopState) *LoopState {
	if l == nil {
		return nil
	}
	cp := *l
	return &cp
}

// NormalizeLoopConfig validates and fills defaults on cfg.
func NormalizeLoopConfig(cfg LoopConfig, defaultMaxContinuous int) (LoopConfig, error) {
	cfg.Prompt = strings.TrimSpace(cfg.Prompt)
	if cfg.Prompt == "" {
		return LoopConfig{}, errors.New("loop prompt cannot be empty")
	}
	if cfg.Interval < 0 {
		return LoopConfig{}, errors.New("loop interval cannot be negative")
	}
	if cfg.Interval > 0 {
		if cfg.Interval < minLoopInterval || cfg.Interval > maxLoopInterval {
			return LoopConfig{}, fmt.Errorf("loop interval must be between %s and %s", minLoopInterval, maxLoopInterval)
		}
		cfg.Kind = LoopKindPeriodic
		if cfg.MaxIterations < 0 || cfg.MaxIterations > maxLoopPeriodicIters {
			return LoopConfig{}, fmt.Errorf("periodic loop --max must be between 0 (unlimited) and %d", maxLoopPeriodicIters)
		}
	} else {
		cfg.Kind = LoopKindContinuous
		if cfg.MaxIterations <= 0 {
			if defaultMaxContinuous <= 0 {
				defaultMaxContinuous = config.DefaultLoopMaxIterations
			}
			cfg.MaxIterations = defaultMaxContinuous
		}
		if cfg.MaxIterations > config.MaxLoopContinuousIterationsLimit {
			return LoopConfig{}, fmt.Errorf("continuous loop --max must be between 1 and %d", config.MaxLoopContinuousIterationsLimit)
		}
		if cfg.Cooldown < 0 {
			return LoopConfig{}, errors.New("loop cooldown cannot be negative")
		}
	}
	if cfg.UntilMatch != "" {
		if _, err := regexp.Compile(cfg.UntilMatch); err != nil {
			return LoopConfig{}, fmt.Errorf("invalid --until-match regex %q: %w", cfg.UntilMatch, err)
		}
	}
	if cfg.MaxCostUSD < 0 || cfg.MaxCostUSD > 1000 {
		return LoopConfig{}, errors.New("loop --budget must be between 0 and 1000 USD")
	}
	if cfg.Timeout < 0 {
		return LoopConfig{}, errors.New("loop --timeout cannot be negative")
	}
	return cfg, nil
}

// LoopCommand is the parsed representation of a `/loop ...` slash command.
type LoopCommand struct {
	Action string // "start" | "status" | "pause" | "resume" | "now" | "stop"
	Config LoopConfig
}

// ParseLoopCommand parses arguments to `/loop ...`.
//
// Supported forms:
//   - /loop status | pause | resume | now | stop
//   - /loop <interval> [flags...] <prompt>
//   - /loop every <interval> [flags...] <prompt>
//   - /loop [flags...] <prompt>  (continuous mode)
func ParseLoopCommand(raw string, defaultMaxContinuous int) (LoopCommand, error) {
	tokens, err := tokenizeCommandArgs(strings.TrimSpace(raw))
	if err != nil {
		return LoopCommand{}, err
	}
	if len(tokens) == 0 {
		return LoopCommand{Action: "status"}, nil
	}
	switch strings.ToLower(tokens[0]) {
	case "status":
		return LoopCommand{Action: "status"}, nil
	case "pause":
		return LoopCommand{Action: "pause"}, nil
	case "resume", "continue":
		return LoopCommand{Action: "resume"}, nil
	case "now", "trigger", "run":
		return LoopCommand{Action: "now"}, nil
	case "stop", "cancel", "clear":
		return LoopCommand{Action: "stop"}, nil
	}

	var cfg LoopConfig
	idx := 0
	if strings.EqualFold(tokens[idx], "every") && idx+1 < len(tokens) {
		d, perr := time.ParseDuration(tokens[idx+1])
		if perr != nil {
			return LoopCommand{}, fmt.Errorf("invalid interval %q after 'every' (examples: 30s, 5m, 1h)", tokens[idx+1])
		}
		cfg.Interval = d
		idx += 2
	} else if d, perr := time.ParseDuration(tokens[idx]); perr == nil && !strings.HasPrefix(tokens[idx], "-") {
		cfg.Interval = d
		idx++
	}

	var promptParts []string
	parsingFlags := true
	for i := idx; i < len(tokens); i++ {
		tok := tokens[i]
		if parsingFlags && tok == "--" {
			parsingFlags = false
			continue
		}
		if parsingFlags && strings.HasPrefix(tok, "--") && len(promptParts) == 0 {
			switch {
			case tok == "--max" && i+1 < len(tokens):
				i++
				n, perr := strconv.Atoi(tokens[i])
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --max value %q", tokens[i])
				}
				cfg.MaxIterations = n
			case strings.HasPrefix(tok, "--max="):
				n, perr := strconv.Atoi(strings.TrimPrefix(tok, "--max="))
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --max value %q", tok)
				}
				cfg.MaxIterations = n
			case tok == "--interval" && i+1 < len(tokens):
				i++
				d, perr := time.ParseDuration(tokens[i])
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --interval %q", tokens[i])
				}
				cfg.Interval = d
			case strings.HasPrefix(tok, "--interval="):
				d, perr := time.ParseDuration(strings.TrimPrefix(tok, "--interval="))
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --interval %q", tok)
				}
				cfg.Interval = d
			case tok == "--until" && i+1 < len(tokens):
				i++
				cfg.UntilCmd = strings.TrimSpace(tokens[i])
			case strings.HasPrefix(tok, "--until="):
				cfg.UntilCmd = strings.TrimSpace(strings.TrimPrefix(tok, "--until="))
			case tok == "--until-match" && i+1 < len(tokens):
				i++
				cfg.UntilMatch = tokens[i]
			case strings.HasPrefix(tok, "--until-match="):
				cfg.UntilMatch = strings.TrimPrefix(tok, "--until-match=")
			case tok == "--fresh":
				cfg.FreshContext = true
			case tok == "--timeout" && i+1 < len(tokens):
				i++
				d, perr := time.ParseDuration(tokens[i])
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --timeout %q", tokens[i])
				}
				cfg.Timeout = d
			case strings.HasPrefix(tok, "--timeout="):
				d, perr := time.ParseDuration(strings.TrimPrefix(tok, "--timeout="))
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --timeout %q", tok)
				}
				cfg.Timeout = d
			case tok == "--delay" && i+1 < len(tokens):
				i++
				d, perr := time.ParseDuration(tokens[i])
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --delay %q", tokens[i])
				}
				cfg.Cooldown = d
			case strings.HasPrefix(tok, "--delay="):
				d, perr := time.ParseDuration(strings.TrimPrefix(tok, "--delay="))
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --delay %q", tok)
				}
				cfg.Cooldown = d
			case tok == "--budget" && i+1 < len(tokens):
				i++
				b, perr := strconv.ParseFloat(tokens[i], 64)
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --budget %q", tokens[i])
				}
				cfg.MaxCostUSD = b
			case strings.HasPrefix(tok, "--budget="):
				b, perr := strconv.ParseFloat(strings.TrimPrefix(tok, "--budget="), 64)
				if perr != nil {
					return LoopCommand{}, fmt.Errorf("invalid --budget %q", tok)
				}
				cfg.MaxCostUSD = b
			default:
				return LoopCommand{}, fmt.Errorf("unknown /loop flag %q (supported: --max, --interval, --until, --until-match, --fresh, --timeout, --budget, --delay)", tok)
			}
			continue
		}
		parsingFlags = false
		promptParts = append(promptParts, tok)
	}

	cfg.Prompt = strings.TrimSpace(strings.Join(promptParts, " "))
	norm, err := NormalizeLoopConfig(cfg, defaultMaxContinuous)
	if err != nil {
		return LoopCommand{}, err
	}
	return LoopCommand{Action: "start", Config: norm}, nil
}

func formatActiveLoopDirective(l *LoopState) string {
	var sb strings.Builder
	maxLbl := "∞"
	if l.Config.MaxIterations > 0 {
		maxLbl = strconv.Itoa(l.Config.MaxIterations)
	}
	fmt.Fprintf(&sb, "<active_loop id=%q kind=%q iteration=\"%d/%s\">\n", l.ID, l.Config.Kind, l.Iteration, maxLbl)
	if l.Config.Kind == LoopKindPeriodic {
		fmt.Fprintf(&sb, "Interval: %s\n", l.Config.Interval)
	}
	if l.Config.UntilCmd != "" {
		fmt.Fprintf(&sb, "Stop condition command (exit 0 finishes loop): %s\n", l.Config.UntilCmd)
	}
	if l.Config.UntilMatch != "" {
		fmt.Fprintf(&sb, "Stop condition regex on final reply: %s\n", l.Config.UntilMatch)
	}
	sb.WriteString("Perform one focused iteration for the prompt, verify changes, and end with a concise status summary.")
	sb.WriteString("\n</active_loop>")
	return sb.String()
}

// SetLoopState updates the session's live LoopState snapshot for system prompt injection.
func (s *Session) SetLoopState(st *LoopState) {
	s.mu.Lock()
	s.loopState = cloneLoopState(st)
	s.mu.Unlock()
}

// LoopState returns a copy of the session's current LoopState, if any.
func (s *Session) LoopState() *LoopState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneLoopState(s.loopState)
}

// BuildLoopIterationPrompt formats the user prompt for one Loop iteration,
// optionally attaching a compact carry-over digest when FreshContext is enabled.
func BuildLoopIterationPrompt(state LoopState) string {
	maxLbl := "∞"
	if state.Config.MaxIterations > 0 {
		maxLbl = strconv.Itoa(state.Config.MaxIterations)
	}
	if state.Iteration <= 1 && !state.Config.FreshContext {
		return fmt.Sprintf("[Loop · Iteration %d/%s]\n%s", state.Iteration, maxLbl, state.Config.Prompt)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Loop · Iteration %d/%s", state.Iteration, maxLbl)
	if state.Config.Kind == LoopKindPeriodic {
		fmt.Fprintf(&sb, " · every %s", state.Config.Interval)
	}
	sb.WriteString("]\n")
	if state.Iteration > 1 && state.Config.FreshContext {
		sb.WriteString("Previous iteration digest:\n")
		if state.LastOutcome != "" {
			fmt.Fprintf(&sb, "- Outcome: %s\n", state.LastOutcome)
		}
		if state.LastSummary != "" {
			fmt.Fprintf(&sb, "- Summary: %s\n", safeUTF8Prefix(state.LastSummary, 600))
		}
		if state.LastUntilOut != "" {
			fmt.Fprintf(&sb, "- Last check output: %s\n", safeUTF8Prefix(state.LastUntilOut, 600))
		}
		sb.WriteByte('\n')
	}
	sb.WriteString(state.Config.Prompt)
	return sb.String()
}

// EvaluateLoopUntilCmd executes cfg.UntilCmd through the session's permission-
// gated BashTool and reports whether the stop condition exited 0.
func (s *Session) EvaluateLoopUntilCmd(ctx context.Context, cmd string) (met bool, output string, denied bool) {
	if strings.TrimSpace(cmd) == "" {
		return false, "", false
	}
	mode := s.Mode()
	if !config.IsWritableMode(mode) || s.host.ReadOnly() {
		return false, "Skipped --until command in read-only mode.", false
	}
	cfgSnap := s.runtimeConfig()
	bypass := mode == "bypass"
	sensPolicy := cfgSnap.EffectiveSensitiveFilePolicy()
	reqPerm := cfgSnap.EffectiveRequireCommandPermission()
	if bypass {
		sensPolicy = "allow"
		reqPerm = false
	}
	ec := &tools.ExecContext{
		Host:                     s.host,
		Mode:                     mode,
		AgentName:                s.agentName,
		ScratchDir:               s.scratchDir,
		Reads:                    s.reads,
		BgProcs:                  s.bgProcs,
		SensitiveFilePolicy:      sensPolicy,
		RequireCommandPermission: reqPerm,
		BypassPermissions:        bypass,
		SandboxCommands:          cfgSnap.SandboxCommands,
	}
	raw, _ := json.Marshal(map[string]any{"command": cmd})
	out := s.runToolGated(ctx, tools.BashTool{}, llmContentPartTool("Bash", raw), ec, nil)
	if permissionDenied(out) {
		return false, out.Text, true
	}
	shaped, _ := tools.ShapeOutput(out.Text, s.scratchDir, "loop-until", 3*1024)
	return !out.IsError, shaped, false
}

// EvaluateLoopUntilMatch reports whether reply matches the compiled regex pattern.
func EvaluateLoopUntilMatch(pattern, reply string) bool {
	if pattern == "" || reply == "" {
		return false
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	return re.MatchString(reply)
}

// LastAssistantText returns the final assistant reply text on the active lineage.
func (s *Session) LastAssistantText() string {
	store := s.Store()
	if store == nil {
		return ""
	}
	lineage := store.ActiveLineageNodes()
	for i := len(lineage) - 1; i >= 0; i-- {
		n := lineage[i]
		if n.Kind == NodeMessage && n.Message != nil && n.Message.Role == llm.RoleAssistant {
			var sb strings.Builder
			for _, p := range n.Message.Parts {
				if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
					if sb.Len() > 0 {
						sb.WriteByte('\n')
					}
					sb.WriteString(strings.TrimSpace(p.Text))
				}
			}
			if sb.Len() > 0 {
				return sb.String()
			}
		}
	}
	return ""
}

// ResetForFreshLoopIteration rewinds conversation context to baselineLeafID while
// preserving session usage/cost totals so --fresh loop runs never accumulate stale history.
func (s *Session) ResetForFreshLoopIteration(baselineLeafID string) {
	store := s.Store()
	if store == nil {
		return
	}
	_ = store.SetLeaf(baselineLeafID)
	s.mu.Lock()
	s.microCompactCutoff = 0
	s.calibration = promptCalibration{}
	s.resetPinnedPrefixLocked(baselineLeafID == "")
	s.resetLoadedSkillsLocked()
	s.mu.Unlock()
	_ = store.SetMicroCompactCutoff("", 0)
}

// RunLoop executes a continuous or periodic Loop directly against Session (used by
// headless `--agent-run --agent-loop` and unit tests).
func RunLoop(parent context.Context, s *Session, cfg LoopConfig, onState func(LoopState)) (LoopState, error) {
	cfg, err := NormalizeLoopConfig(cfg, s.runtimeConfig().EffectiveLoopDefaultMaxIterations())
	if err != nil {
		return LoopState{}, err
	}
	ctx := parent
	var cancel context.CancelFunc
	if cfg.Timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, cfg.Timeout)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	defer cancel()

	now := time.Now().UTC()
	state := LoopState{
		ID:        fmt.Sprintf("loop-%s", randomHex(4)),
		Config:    cfg,
		Status:    LoopRunning,
		StartedAt: now,
	}
	publish := func() {
		s.SetLoopState(&state)
		s.emit(Event{Kind: EventLoopUpdate, Loop: cloneLoopState(&state)})
		if onState != nil {
			onState(*cloneLoopState(&state))
		}
	}
	defer func() {
		s.SetLoopState(nil)
	}()

	var baselineLeaf string
	if st := s.Store(); st != nil {
		baselineLeaf = st.LeafID()
	}

	var lastErr error
	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.Status = LoopCompleted
				state.LastOutcome = "timeout"
			} else {
				state.Status = LoopCancelled
				state.LastOutcome = "cancelled"
			}
			publish()
			return state, nil
		}
		if cfg.MaxCostUSD > 0 && float64(state.TotalCostNano)/1e9 >= cfg.MaxCostUSD {
			state.Status = LoopPaused
			state.LastError = fmt.Sprintf("loop cost budget reached ($%.2f)", cfg.MaxCostUSD)
			publish()
			return state, nil
		}

		state.Iteration++
		state.Status = LoopRunning
		state.LastRunAt = time.Now().UTC()
		state.NextRunAt = time.Time{}
		publish()

		if state.Iteration > 1 && cfg.FreshContext {
			s.ResetForFreshLoopIteration(baselineLeaf)
		}

		prompt := BuildLoopIterationPrompt(state)
		stopReason, turnErr := s.Prompt(ctx, prompt, nil, nil)
		state.TotalCostNano += s.turnCostNano.Load()

		if turnErr != nil || stopReason == "error" {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.Status = LoopCompleted
				state.LastOutcome = "timeout"
				publish()
				return state, nil
			}
			if errors.Is(turnErr, context.Canceled) || ctx.Err() != nil {
				state.Status = LoopCancelled
				state.LastOutcome = "cancelled"
				publish()
				return state, nil
			}
			state.ConsecutiveErrors++
			state.LastOutcome = "error"
			if turnErr != nil {
				state.LastError = turnErr.Error()
				lastErr = turnErr
			} else {
				state.LastError = "turn failed"
			}
			if state.ConsecutiveErrors >= maxLoopConsecutiveErr {
				state.Status = LoopPaused
				publish()
				return state, lastErr
			}
		} else if stopReason == acp.StopReasonCancelled {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.Status = LoopCompleted
				state.LastOutcome = "timeout"
			} else {
				state.Status = LoopCancelled
				state.LastOutcome = "cancelled"
			}
			publish()
			return state, nil
		} else {
			state.ConsecutiveErrors = 0
			state.LastError = ""
			state.LastOutcome = "ok"
			state.LastSummary = safeUTF8Prefix(s.LastAssistantText(), 600)

			if cfg.UntilMatch != "" && EvaluateLoopUntilMatch(cfg.UntilMatch, s.LastAssistantText()) {
				state.Status = LoopCompleted
				state.LastOutcome = "until_met"
				publish()
				return state, nil
			}
			if cfg.UntilCmd != "" {
				met, out, denied := s.EvaluateLoopUntilCmd(ctx, cfg.UntilCmd)
				state.LastUntilOut = safeUTF8Prefix(out, 1200)
				if denied {
					state.Status = LoopPaused
					state.LastError = "until command denied by permission policy"
					publish()
					return state, nil
				}
				if met {
					state.Status = LoopCompleted
					state.LastOutcome = "until_met"
					publish()
					return state, nil
				}
			}
		}

		if cfg.MaxIterations > 0 && state.Iteration >= cfg.MaxIterations {
			state.Status = LoopCompleted
			publish()
			return state, nil
		}

		waitDur := cfg.Cooldown
		if cfg.Kind == LoopKindPeriodic {
			waitDur = cfg.Interval
			state.Status = LoopWaiting
			state.NextRunAt = time.Now().UTC().Add(waitDur)
			publish()
		} else if waitDur <= 0 {
			waitDur = defaultLoopCooldown
		}
		if !sleepCtx(ctx, waitDur) {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.Status = LoopCompleted
				state.LastOutcome = "timeout"
			} else {
				state.Status = LoopCancelled
				state.LastOutcome = "cancelled"
			}
			publish()
			return state, nil
		}
	}
}

func llmContentPartTool(name string, raw json.RawMessage) llm.ContentPart {
	return llm.ContentPart{
		Type:     "tool_use",
		ToolName: name,
		Input:    raw,
	}
}
