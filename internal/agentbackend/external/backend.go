package external

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/terminal"
)

// KnownExternalCLIs lists the first-class external CLI harnesses supported by
// Dodo's workbench terminals, groups, and orchestration workers.
var KnownExternalCLIs = []string{
	"claude", "codex", "gemini", "opencode", "pi", "agy",
	"cursor", "aider", "copilot", "droid", "goose", "kiro", "omp", "kimi", "cline",
}

// Backend implements agentport.Backend and agentport.ExternalLaunchBackend for a
// PTY-hosted external CLI agent, reporting honest capabilities via
// agentport.ExternalCLICapabilities.
type Backend struct {
	agentID string
}

var (
	_ agentport.Backend               = (*Backend)(nil)
	_ agentport.ExternalLaunchBackend = (*Backend)(nil)
)

// New constructs an External CLI backend adapter for agentID.
func New(agentID string) *Backend {
	return &Backend{agentID: strings.ToLower(strings.TrimSpace(agentID))}
}

// DefaultBackends returns the standard map of external CLI adapters keyed by agent ID.
func DefaultBackends() map[string]agentport.Backend {
	out := make(map[string]agentport.Backend, len(KnownExternalCLIs))
	for _, id := range KnownExternalCLIs {
		out[id] = New(id)
	}
	return out
}

func (b *Backend) ID() string { return b.agentID }

func (b *Backend) Capabilities() agentport.Capabilities {
	return agentport.ExternalCLICapabilities(b.agentID)
}

func (b *Backend) SessionExists(_, sessionID string) (bool, error) {
	if !b.Capabilities().SupportsResume {
		return false, nil
	}
	return strings.TrimSpace(sessionID) != "", nil
}

// ResolveLaunch resolves the executable binary and CLI-specific launch arguments
// for spawning this external CLI inside a workbench PTY pane.
func (b *Backend) ResolveLaunch(_ context.Context, resolver agentport.ToolResolverPort, prompt, model, effort string, extraArgs []string) (agentport.ExternalLaunchSpec, error) {
	if resolver == nil {
		return agentport.ExternalLaunchSpec{}, errors.New("tool resolver unavailable")
	}
	candidates := config.HarnessBinaries(b.agentID)
	if len(candidates) == 0 && b.agentID != "" {
		candidates = []string{b.agentID}
	}
	var binPath string
	var lastErr error
	for _, cand := range candidates {
		p, err := resolver.ResolveCommand(cand)
		if err == nil && filepath.IsAbs(p) {
			binPath = p
			break
		}
		if err != nil {
			lastErr = err
		}
	}
	if binPath == "" {
		if lastErr != nil {
			return agentport.ExternalLaunchSpec{}, fmt.Errorf("%s executable missing: %w", b.agentID, lastErr)
		}
		return agentport.ExternalLaunchSpec{}, fmt.Errorf("%s executable missing", b.agentID)
	}
	args := BuildLaunchArgs(b.agentID, prompt, model, effort, extraArgs)
	return agentport.ExternalLaunchSpec{
		Binary: binPath,
		Args:   args,
	}, nil
}

func isSafeCLIValue(val string) bool {
	if val == "" || strings.HasPrefix(val, "-") || strings.ContainsAny(val, "\x00\r\n") {
		return false
	}
	return true
}

// BuildLaunchArgs constructs CLI-specific launch arguments (prompt passing,
// model selection, and reasoning effort flags), rejecting unsafe flag-like
// model/effort values and separating positional prompts starting with '-'.
func BuildLaunchArgs(agentID, prompt, model, effort string, extraArgs []string) []string {
	id := strings.ToLower(strings.TrimSpace(agentID))
	var args []string
	switch id {
	case "goose":
		args = append(args, "session")
	case "kiro":
		args = append(args, "chat")
	}
	args = append(args, extraArgs...)
	if id != "droid" && id != "goose" {
		if m := strings.TrimSpace(model); isSafeCLIValue(m) {
			switch id {
			case "claude", "codex", "gemini", "opencode", "pi", "agy", "grok", "amp", "qwen", "kilo",
				"cursor", "aider", "copilot", "kiro", "omp", "kimi", "cline":
				args = append(args, "--model", m)
			}
		}
	}
	if id != "droid" && id != "goose" {
		if eff := strings.TrimSpace(effort); isSafeCLIValue(eff) {
			switch id {
			case "codex":
				args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", eff))
			case "copilot":
				args = append(args, "--reasoning-effort", eff)
			case "omp":
				args = append(args, "--thinking="+eff)
			case "kimi":
				switch eff {
				case "on":
					args = append(args, "--thinking")
				case "off":
					args = append(args, "--no-thinking")
				}
			case "pi", "cline":
				args = append(args, "--thinking", eff)
			case "claude", "agy", "grok", "amp":
				args = append(args, "--effort", eff)
			}
		}
	}
	if p := strings.TrimSpace(prompt); p != "" {
		switch id {
		case "gemini":
			args = append(args, "-i", p)
		default:
			if strings.HasPrefix(p, "-") {
				args = append(args, "--", p)
			} else {
				args = append(args, p)
			}
		}
	}
	return args
}

// OpenSession creates an external CLI session adapter. When an external CLI
// runs inside a workbench PTY pane, callers can attach the live PTY session via
// AttachPTY or open a standalone headless session for capability/prompt routing.
func (b *Backend) OpenSession(_ context.Context, req agentport.SessionRequest) (agentport.Session, error) {
	return &ExternalSession{
		agentID:   b.agentID,
		sessionID: strings.TrimSpace(req.SessionID),
		mode:      strings.TrimSpace(req.Mode),
		onEvent:   req.Callbacks.OnEvent,
	}, nil
}

// ExternalSession wraps a PTY-hosted external CLI session behind agentport.Session,
// translating interactive PTY sends, interrupts, and hook telemetry into
// honest Session operations without claiming unsupported rewind/compact/goal/loop.
type ExternalSession struct {
	mu        sync.Mutex
	agentID   string
	sessionID string
	mode      string
	pty       *terminal.Session
	onEvent   func(agentport.Event)
	closed    bool
}

var _ agentport.Session = (*ExternalSession)(nil)

// AttachPTY binds a live workbench PTY session to this ExternalSession.
func (s *ExternalSession) AttachPTY(pty *terminal.Session) {
	s.mu.Lock()
	s.pty = pty
	s.mu.Unlock()
}

// HandleHookStatus translates an external CLI lifecycle hook status into a
// normalized agentport.Event for observers.
func (s *ExternalSession) HandleHookStatus(state, tool, message string) {
	s.mu.Lock()
	cb := s.onEvent
	s.mu.Unlock()
	if cb == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "working", "running":
		cb(agentport.Event{Kind: "turn_start", ToolName: tool, Text: message})
	case "permission":
		cb(agentport.Event{Kind: "system", Text: "External agent awaiting approval: " + message})
	case "done", "idle":
		cb(agentport.Event{Kind: "turn_done", StopReason: "end_turn", Text: message})
	case "error":
		cb(agentport.Event{Kind: "error", Text: message})
	}
}

func (s *ExternalSession) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

func (s *ExternalSession) Mode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode == "" {
		return "external_cli"
	}
	return s.mode
}

func (s *ExternalSession) Capabilities() agentport.Capabilities {
	return agentport.ExternalCLICapabilities(s.agentID)
}

func (s *ExternalSession) Send(_ context.Context, prompt string, _ []string) error {
	s.mu.Lock()
	closed := s.closed
	pty := s.pty
	cb := s.onEvent
	s.mu.Unlock()
	if closed {
		return errors.New("external CLI session is closed")
	}
	if pty == nil {
		return fmt.Errorf("external CLI %q has no attached PTY session", s.agentID)
	}
	pty.Paste(prompt)
	pty.SendEnter()
	if cb != nil {
		cb(agentport.Event{Kind: "turn_start", Text: prompt})
	}
	return nil
}

func (s *ExternalSession) Cancel() {
	s.mu.Lock()
	pty := s.pty
	s.mu.Unlock()
	if pty != nil {
		_ = pty.SendInput("\x03", terminal.InputOptions{}) // Ctrl+C
	}
}

func (s *ExternalSession) SetMode(mode string) error {
	s.mu.Lock()
	s.mode = strings.TrimSpace(mode)
	s.mu.Unlock()
	return nil
}

func (s *ExternalSession) Rewind(_ context.Context, _ string) (string, error) {
	return "", fmt.Errorf("external CLI backend %q does not support rewind", s.agentID)
}

func (s *ExternalSession) Compact(_ context.Context, _ string) (string, error) {
	return "", fmt.Errorf("external CLI backend %q does not support compact", s.agentID)
}

func (s *ExternalSession) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	pty := s.pty
	s.mu.Unlock()
	if pty != nil {
		pty.Close()
	}
}
