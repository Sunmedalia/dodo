package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

// AgentBackendCapabilities declares what an Agent execution backend supports so
// workbench UI, orchestration, and review never assume unsupported capabilities
// on mock or external CLI backends.
type AgentBackendCapabilities struct {
	Name                    string `json:"name"`
	Kind                    string `json:"kind"` // "native" | "external_cli" | "mock"
	SupportsResume          bool   `json:"supportsResume"`
	SupportsApproval        bool   `json:"supportsApproval"`
	SupportsRewind          bool   `json:"supportsRewind"`
	SupportsCompact         bool   `json:"supportsCompact"`
	SupportsGoal            bool   `json:"supportsGoal"`
	SupportsLoop            bool   `json:"supportsLoop"`
	SupportsStreamingEvents bool   `json:"supportsStreamingEvents"`
	HostInbox               bool   `json:"hostInbox"`
	HostGroup               bool   `json:"hostGroup"`
	HostOrchestration       bool   `json:"hostOrchestration"`
}

// ExternalCLIBackendCapabilities returns honest capability declarations for
// external CLI agents hosted inside workbench terminals.
func ExternalCLIBackendCapabilities(agentID string) AgentBackendCapabilities {
	id := strings.ToLower(strings.TrimSpace(agentID))
	caps := AgentBackendCapabilities{
		Name:                    id,
		Kind:                    "external_cli",
		SupportsStreamingEvents: true, // via PTY screen & external lifecycle hooks
	}
	switch id {
	case "claude", "codex", "gemini", "opencode", "pi", "agy":
		caps.SupportsResume = true
		caps.SupportsApproval = true // via interactive PTY approval prompts / hooks
	}
	return caps
}

// AgentBackendEvent is a harness-free event emitted by a pluggable AgentSession.
type AgentBackendEvent struct {
	Kind         string // "text_delta" | "thinking_delta" | "tool_start" | "tool_done" | "system" | "usage" | "error"
	Text         string
	ToolCallID   string
	ToolName     string
	Title        string
	Detail       string
	IsError      bool
	InputTokens  int
	OutputTokens int
	CostUSD      float64
}

// AgentSessionCallbacks bridges a pluggable AgentSession back into Workbench
// Core (transcript rendering, interactive permissions, and ReviewController).
type AgentSessionCallbacks struct {
	OnEvent      func(AgentBackendEvent)
	OnPermission func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	OnWrite      func(out agent.WriteOutcome, agentName string)
}

// AgentSessionRequest configures opening or resuming a session on an AgentBackend.
type AgentSessionRequest struct {
	WorkspaceRoot string
	SessionID     string
	Mode          string
	Config        config.Config
	Backend       workspace.Backend
	Callbacks     AgentSessionCallbacks
}

// AgentSession is the execution session contract consumed by AgentController
// when backed by a pluggable AgentBackend (mock, native runtime, or adapter).
type AgentSession interface {
	SessionID() string
	Mode() string
	Send(ctx context.Context, prompt string, focusPaths []string) error
	Cancel()
	SetMode(mode string) error
	Rewind(ctx context.Context, checkpointID string) (string, error)
	Compact(ctx context.Context, focus string) (string, error)
	Capabilities() AgentBackendCapabilities
	Close()
}

// AgentBackend decouples Workbench Core from any concrete Native Agent
// implementation so workspace, orchestration, approval, and review tests can
// swap in a mock backend without real models or harness internals.
type AgentBackend interface {
	ID() string
	Capabilities() AgentBackendCapabilities
	OpenSession(ctx context.Context, req AgentSessionRequest) (AgentSession, error)
	SessionExists(workspaceRoot, sessionID string) (bool, error)
}

// PermissionResolveResult reports the atomic, deduplicated result of resolving
// an interactive tool permission request.
type PermissionResolveResult struct {
	PermissionID    string `json:"permissionId"`
	InstanceID      string `json:"instanceId"`
	Decision        string `json:"decision,omitempty"`
	ResolvedBy      string `json:"resolvedBy,omitempty"`
	Applied         bool   `json:"applied"`
	AlreadyResolved bool   `json:"alreadyResolved,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

func newControllerInstanceID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "cinst_" + hex.EncodeToString(b[:])
}

type customBackendRunner struct {
	sess AgentSession
	ctrl *AgentController
}

func (r *customBackendRunner) Send(ctx context.Context, prompt string, focusPaths []string) error {
	return r.sess.Send(ctx, prompt, focusPaths)
}

func (r *customBackendRunner) Cancel() { r.sess.Cancel() }

func (r *customBackendRunner) SetMode(mode string) error { return r.sess.SetMode(mode) }

func (r *customBackendRunner) Rewind(ctx context.Context, checkpointID string) (string, error) {
	return r.sess.Rewind(ctx, checkpointID)
}

func (r *customBackendRunner) Compact(ctx context.Context, focus string) (string, error) {
	return r.sess.Compact(ctx, focus)
}

func (r *customBackendRunner) Close() { r.sess.Close() }

// SetAgentBackend injects a pluggable AgentBackend into this AgentController.
// When non-nil, session creation and resume route through backend instead of
// directly instantiating the built-in harness session.
func (a *AgentController) SetAgentBackend(b AgentBackend) {
	if a == nil {
		return
	}
	var id, modelName string
	if b != nil {
		id = strings.TrimSpace(b.ID())
		modelName = strings.TrimSpace(b.Capabilities().Name)
	}
	a.mu.Lock()
	a.agentBackend = b
	if b != nil {
		if id != "" {
			a.providerID = id
		}
		if modelName != "" {
			a.model = modelName
		}
	} else {
		pid, _, mod := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
		a.providerID = pid
		a.model = mod
	}
	a.mu.Unlock()
}

// BackendCapabilities returns the declared capabilities of this controller's
// active execution backend.
func (a *AgentController) BackendCapabilities() AgentBackendCapabilities {
	if a == nil {
		return AgentBackendCapabilities{}
	}
	a.mu.RLock()
	b := a.agentBackend
	hasInbox := a.inboxHandler != nil
	hasGroup := a.toolScopeGroupMember
	hasOrch := a.toolScopeDispatchedWorker || len(a.orchestrationTools) > 0
	a.mu.RUnlock()
	if b != nil {
		return b.Capabilities()
	}
	return AgentBackendCapabilities{
		Name:                    config.NativeAgentID,
		Kind:                    "native",
		SupportsResume:          true,
		SupportsApproval:        true,
		SupportsRewind:          true,
		SupportsCompact:         true,
		SupportsGoal:            true,
		SupportsLoop:            true,
		SupportsStreamingEvents: true,
		HostInbox:               hasInbox,
		HostGroup:               hasGroup,
		HostOrchestration:       hasOrch,
	}
}

// InstanceID returns the current execution instance identifier for permission scoping.
func (a *AgentController) InstanceID() string {
	if a == nil {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.instanceID
}

// LookupResolvedPermission reports whether permID was already resolved on this
// controller instance so late replies from other clients can be deduplicated.
func (a *AgentController) LookupResolvedPermission(permID string) (PermissionResolveResult, bool) {
	if a == nil {
		return PermissionResolveResult{}, false
	}
	permID = strings.TrimSpace(permID)
	if permID == "" {
		return PermissionResolveResult{}, false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	res, ok := a.resolvedPerms[permID]
	return res, ok
}

// SessionExists reports whether sessionID exists in this controller's active
// execution backend (pluggable AgentBackend or default native session store).
func (a *AgentController) SessionExists(sessionID string) (bool, error) {
	if a == nil {
		return false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	a.mu.RLock()
	b := a.agentBackend
	root := a.root
	a.mu.RUnlock()
	if b != nil {
		return b.SessionExists(root, sessionID)
	}
	return nativeSessionExists(root, sessionID)
}

func (a *AgentController) openCustomBackendRunner(ctx context.Context, sessionID string) (*customBackendRunner, error) {
	a.mu.RLock()
	b := a.agentBackend
	root := a.root
	mode := a.mode
	cfg := a.cfg
	wsBackend := a.backend
	rev := a.review
	a.mu.RUnlock()
	if b == nil {
		return nil, fmt.Errorf("agent backend is not configured")
	}
	sess, err := b.OpenSession(ctx, AgentSessionRequest{
		WorkspaceRoot: root,
		SessionID:     sessionID,
		Mode:          mode,
		Config:        cfg,
		Backend:       wsBackend,
		Callbacks: AgentSessionCallbacks{
			OnEvent: a.handleBackendEvent,
			OnPermission: func(pctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
				return a.requestPermission(pctx, req)
			},
			OnWrite: func(out agent.WriteOutcome, agentName string) {
				if rev != nil {
					rev.recordWrite(out, agentName)
				}
			},
		},
	})
	if err != nil {
		return nil, err
	}
	return &customBackendRunner{sess: sess, ctrl: a}, nil
}

func (a *AgentController) handleBackendEvent(ev AgentBackendEvent) {
	a.mu.Lock()
	switch ev.Kind {
	case "text_delta":
		if ev.Text != "" {
			if n := len(a.items); n > 0 && a.items[n-1].Kind == ItemAssistant && !a.items[n-1].Finished {
				a.items[n-1].Text += ev.Text
				a.markItemsDirtyLocked()
			} else {
				a.appendItemLocked(TranscriptItem{Kind: ItemAssistant, Text: ev.Text, CreatedAt: time.Now()})
			}
		}
	case "thinking_delta":
		if ev.Text != "" {
			if n := len(a.items); n > 0 && a.items[n-1].Kind == ItemThinking && !a.items[n-1].Finished {
				a.items[n-1].Text += ev.Text
				a.markItemsDirtyLocked()
			} else {
				a.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: ev.Text, CreatedAt: time.Now()})
			}
		}
	case "tool_start":
		title := ev.Title
		if title == "" {
			title = ev.ToolName
		}
		a.appendItemLocked(TranscriptItem{
			Kind:       ItemToolCall,
			ID:         ev.ToolCallID,
			ToolName:   ev.ToolName,
			Title:      title,
			ToolStatus: "running",
			CreatedAt:  time.Now(),
		})
	case "tool_done":
		st := "done"
		if ev.IsError {
			st = "failed"
		}
		detail := ev.Detail
		if len(detail) > 32*1024 {
			detail = strings.ToValidUTF8(detail[:32*1024], "") + "\n…[truncated]"
		}
		updated := false
		for i := len(a.items) - 1; i >= 0; i-- {
			if a.items[i].Kind == ItemToolCall && a.items[i].ID == ev.ToolCallID && ev.ToolCallID != "" {
				a.items[i].ToolStatus = st
				a.items[i].Finished = true
				a.items[i].Detail = detail
				a.items[i].Summary = ev.Title
				a.markItemsDirtyLocked()
				updated = true
				break
			}
		}
		if !updated {
			a.appendItemLocked(TranscriptItem{
				Kind:       ItemToolCall,
				ID:         ev.ToolCallID,
				ToolName:   ev.ToolName,
				Title:      ev.Title,
				Detail:     detail,
				ToolStatus: st,
				Finished:   true,
				CreatedAt:  time.Now(),
			})
		}
	case "system":
		if ev.Text != "" {
			a.appendSystemLocked(ev.Text)
		}
	case "usage":
		a.inputTokens += ev.InputTokens
		a.outputTokens += ev.OutputTokens
		a.costUSD += ev.CostUSD
	case "error":
		if ev.Text != "" {
			a.lastError = ev.Text
			a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: ev.Text, CreatedAt: time.Now()})
		}
	}
	a.mu.Unlock()
	if ev.Kind == "text_delta" || ev.Kind == "thinking_delta" {
		a.emitStreamNotify()
	} else {
		a.emitNotify()
	}
}
