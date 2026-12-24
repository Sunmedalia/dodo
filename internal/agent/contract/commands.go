package contract

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
)

const (
	// DefaultMinLoopInterval is the default minimum interval for periodic /loop runs.
	DefaultMinLoopInterval = 10 * time.Second
	// DefaultMaxLoopInterval is the default maximum interval for periodic /loop runs.
	DefaultMaxLoopInterval = 24 * time.Hour
	maxLoopPeriodicIters   = 1000
)

// GoalCommand is the parsed representation of a `/goal ...` slash command.
type GoalCommand struct {
	Action     string // "start" | "status" | "pause" | "resume" | "stop"
	Config     GoalConfig
	ExtraIters int
}

// LoopCommand is the parsed representation of a `/loop ...` slash command.
type LoopCommand struct {
	Action string // "start" | "status" | "pause" | "resume" | "now" | "stop"
	Config LoopConfig
}

// TokenizeCommandArgs splits a command argument string respecting single/double quotes and backslash escapes.
func TokenizeCommandArgs(raw string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote byte
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			if quote == '"' && ch == '\\' && i+1 < len(raw) {
				next := raw[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case ' ', '\t', '\r', '\n':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		case '"', '\'':
			quote = ch
			inToken = true
		case '\\':
			inToken = true
			if i+1 < len(raw) {
				i++
				cur.WriteByte(raw[i])
			} else {
				cur.WriteByte('\\')
			}
		default:
			inToken = true
			cur.WriteByte(ch)
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote in command arguments")
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// ParseGoalCommand parses arguments to `/goal ...`.
func ParseGoalCommand(raw string, defaultMaxIters int) (GoalCommand, error) {
	if defaultMaxIters <= 0 {
		defaultMaxIters = config.DefaultGoalMaxIterations
	}
	tokens, err := TokenizeCommandArgs(strings.TrimSpace(raw))
	if err != nil {
		return GoalCommand{}, err
	}
	if len(tokens) == 0 {
		return GoalCommand{Action: "status"}, nil
	}
	switch strings.ToLower(tokens[0]) {
	case "status":
		return GoalCommand{Action: "status"}, nil
	case "pause":
		return GoalCommand{Action: "pause"}, nil
	case "stop", "cancel", "clear":
		return GoalCommand{Action: "stop"}, nil
	case "resume", "continue":
		cmd := GoalCommand{Action: "resume"}
		for i := 1; i < len(tokens); i++ {
			tok := tokens[i]
			switch {
			case tok == "--max" && i+1 < len(tokens):
				i++
				n, perr := strconv.Atoi(tokens[i])
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cmd.ExtraIters = n
			case strings.HasPrefix(tok, "--max="):
				n, perr := strconv.Atoi(strings.TrimPrefix(tok, "--max="))
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cmd.ExtraIters = n
			default:
				return GoalCommand{}, fmt.Errorf("unexpected flag/argument %q for /goal resume", tok)
			}
		}
		return cmd, nil
	}

	cfg := GoalConfig{MaxIterations: defaultMaxIters}
	var objParts []string
	parsingFlags := true
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if parsingFlags && tok == "--" {
			parsingFlags = false
			continue
		}
		if parsingFlags && strings.HasPrefix(tok, "--") && len(objParts) == 0 {
			switch {
			case tok == "--max" && i+1 < len(tokens):
				i++
				n, perr := strconv.Atoi(tokens[i])
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cfg.MaxIterations = n
			case strings.HasPrefix(tok, "--max="):
				n, perr := strconv.Atoi(strings.TrimPrefix(tok, "--max="))
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cfg.MaxIterations = n
			case tok == "--verify" && i+1 < len(tokens):
				i++
				cfg.VerifyCmd = strings.TrimSpace(tokens[i])
			case strings.HasPrefix(tok, "--verify="):
				cfg.VerifyCmd = strings.TrimSpace(strings.TrimPrefix(tok, "--verify="))
			case tok == "--timeout" && i+1 < len(tokens):
				i++
				d, perr := time.ParseDuration(tokens[i])
				if perr != nil || d <= 0 {
					return GoalCommand{}, fmt.Errorf("invalid --timeout %q (example: 30m, 2h)", tokens[i])
				}
				cfg.Timeout = d
			case strings.HasPrefix(tok, "--timeout="):
				rawDur := strings.TrimPrefix(tok, "--timeout=")
				d, perr := time.ParseDuration(rawDur)
				if perr != nil || d <= 0 {
					return GoalCommand{}, fmt.Errorf("invalid --timeout %q (example: 30m, 2h)", rawDur)
				}
				cfg.Timeout = d
			case tok == "--budget" && i+1 < len(tokens):
				i++
				b, perr := strconv.ParseFloat(tokens[i], 64)
				if perr != nil || b <= 0 || b > 1000 {
					return GoalCommand{}, fmt.Errorf("--budget must be between 0 and 1000 USD")
				}
				cfg.MaxCostUSD = b
			case strings.HasPrefix(tok, "--budget="):
				rawB := strings.TrimPrefix(tok, "--budget=")
				b, perr := strconv.ParseFloat(rawB, 64)
				if perr != nil || b <= 0 || b > 1000 {
					return GoalCommand{}, fmt.Errorf("--budget must be between 0 and 1000 USD")
				}
				cfg.MaxCostUSD = b
			case tok == "--audit":
				cfg.VerifySubagent = true
			default:
				return GoalCommand{}, fmt.Errorf("unknown /goal flag %q (supported: --max, --verify, --timeout, --budget, --audit)", tok)
			}
			continue
		}
		parsingFlags = false
		objParts = append(objParts, tok)
	}
	cfg.Objective = strings.TrimSpace(strings.Join(objParts, " "))
	if cfg.Objective == "" {
		return GoalCommand{}, errors.New("goal objective is required (usage: /goal [--max N] [--verify \"cmd\"] [--timeout 30m] [--budget usd] [--audit] <objective>)")
	}
	return GoalCommand{Action: "start", Config: cfg}, nil
}

// NormalizeLoopConfig validates and fills defaults on cfg using default interval bounds.
func NormalizeLoopConfig(cfg LoopConfig, defaultMaxContinuous int) (LoopConfig, error) {
	return NormalizeLoopConfigWithBounds(cfg, defaultMaxContinuous, DefaultMinLoopInterval, DefaultMaxLoopInterval)
}

// NormalizeLoopConfigWithBounds validates and fills defaults on cfg with explicit interval bounds.
func NormalizeLoopConfigWithBounds(cfg LoopConfig, defaultMaxContinuous int, minInterval, maxInterval time.Duration) (LoopConfig, error) {
	cfg.Prompt = strings.TrimSpace(cfg.Prompt)
	if cfg.Prompt == "" {
		return LoopConfig{}, errors.New("loop prompt cannot be empty")
	}
	if cfg.Interval < 0 {
		return LoopConfig{}, errors.New("loop interval cannot be negative")
	}
	if cfg.Interval > 0 {
		if cfg.Interval < minInterval || cfg.Interval > maxInterval {
			return LoopConfig{}, fmt.Errorf("loop interval must be between %s and %s", minInterval, maxInterval)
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

// ParseLoopCommand parses arguments to `/loop ...` using default interval bounds.
func ParseLoopCommand(raw string, defaultMaxContinuous int) (LoopCommand, error) {
	return ParseLoopCommandWithBounds(raw, defaultMaxContinuous, DefaultMinLoopInterval, DefaultMaxLoopInterval)
}

// ParseLoopCommandWithBounds parses arguments to `/loop ...` with explicit interval bounds.
func ParseLoopCommandWithBounds(raw string, defaultMaxContinuous int, minInterval, maxInterval time.Duration) (LoopCommand, error) {
	tokens, err := TokenizeCommandArgs(strings.TrimSpace(raw))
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
	norm, err := NormalizeLoopConfigWithBounds(cfg, defaultMaxContinuous, minInterval, maxInterval)
	if err != nil {
		return LoopCommand{}, err
	}
	return LoopCommand{Action: "start", Config: norm}, nil
}
