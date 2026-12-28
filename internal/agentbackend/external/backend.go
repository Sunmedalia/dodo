package external

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/config"
	"dodo/internal/terminal"
)

// KnownExternalCLIs lists the first-class external CLI harnesses supported by
// Dodo's workbench terminals, groups, and orchestration workers.
var KnownExternalCLIs = []string{
	"claude", "codex", "gemini", "opencode", "pi", "agy",
	"cursor", "aider", "copilot", "droid", "goose", "kiro", "omp", "kimi", "cline",
}

// Capabilities describes what an external CLI adapter supports.
type Capabilities struct {
	Name                    string `json:"name"`
	Kind                    string `json:"kind"` // "external_cli"
	SupportsResume          bool   `json:"supportsResume"`
	SupportsApproval        bool   `json:"supportsApproval"`
	SupportsStreamingEvents bool   `json:"supportsStreamingEvents"`
}

// ExternalCLICapabilities returns honest capability declarations for external
// CLI agents hosted inside workbench terminals.
func ExternalCLICapabilities(agentID string) Capabilities {
	id := strings.ToLower(strings.TrimSpace(agentID))
	caps := Capabilities{
		Name:                    id,
		Kind:                    "external_cli",
		SupportsStreamingEvents: true,
	}
	switch id {
	case "claude", "codex", "gemini", "opencode", "pi", "agy":
		caps.SupportsResume = true
		caps.SupportsApproval = true
	}
	return caps
}

// ToolResolverPort resolves a CLI executable command name to an absolute path.
type ToolResolverPort interface {
	ResolveCommand(command string) (string, error)
}

// LaunchSpec describes how an external CLI launches inside a PTY pane.
type LaunchSpec struct {
	Binary string
	Args   []string
	Env    []string
}

// Backend resolves launch specifications and PTY control for an external CLI agent.
type Backend struct {
	agentID string
}

// New constructs an External CLI backend adapter for agentID.
func New(agentID string) *Backend {
	return &Backend{agentID: strings.ToLower(strings.TrimSpace(agentID))}
}

// DefaultBackends returns the standard map of external CLI adapters keyed by agent ID.
func DefaultBackends() map[string]*Backend {
	out := make(map[string]*Backend, len(KnownExternalCLIs))
	for _, id := range KnownExternalCLIs {
		out[id] = New(id)
	}
	return out
}

func (b *Backend) ID() string { return b.agentID }

func (b *Backend) Capabilities() Capabilities {
	return ExternalCLICapabilities(b.agentID)
}

// ResolveLaunch resolves the executable binary and CLI-specific launch arguments
// for spawning this external CLI inside a workbench PTY pane.
func (b *Backend) ResolveLaunch(_ context.Context, resolver ToolResolverPort, prompt, model, effort string, extraArgs []string) (LaunchSpec, error) {
	if resolver == nil {
		return LaunchSpec{}, errors.New("tool resolver unavailable")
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
			return LaunchSpec{}, fmt.Errorf("%s executable missing: %w", b.agentID, lastErr)
		}
		return LaunchSpec{}, fmt.Errorf("%s executable missing", b.agentID)
	}
	args := BuildLaunchArgs(b.agentID, prompt, model, effort, extraArgs)
	return LaunchSpec{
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

// ExternalSession wraps a PTY-hosted external CLI session.
type ExternalSession struct {
	mu        sync.Mutex
	agentID   string
	sessionID string
	pty       *terminal.Session
	closed    bool
}

// NewSession creates an ExternalSession wrapper for an external CLI pane.
func (b *Backend) NewSession(sessionID string, pty *terminal.Session) *ExternalSession {
	return &ExternalSession{
		agentID:   b.agentID,
		sessionID: strings.TrimSpace(sessionID),
		pty:       pty,
	}
}

func (s *ExternalSession) AttachPTY(pty *terminal.Session) {
	s.mu.Lock()
	s.pty = pty
	s.mu.Unlock()
}

func (s *ExternalSession) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

func (s *ExternalSession) Send(prompt string) error {
	s.mu.Lock()
	closed := s.closed
	pty := s.pty
	s.mu.Unlock()
	if closed {
		return errors.New("external CLI session is closed")
	}
	if pty == nil {
		return fmt.Errorf("external CLI %q has no attached PTY session", s.agentID)
	}
	pty.Paste(prompt)
	pty.SendEnter()
	return nil
}

func (s *ExternalSession) Cancel() {
	s.mu.Lock()
	pty := s.pty
	s.mu.Unlock()
	if pty != nil {
		_ = pty.SendInput("\x03", terminal.InputOptions{})
	}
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
