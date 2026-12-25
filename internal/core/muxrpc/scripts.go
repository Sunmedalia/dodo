package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// Compatibility wire aliases preserved so *core.WorkspaceManager continues
// satisfying internal/tui.WorkspaceOpsPort without importing internal/daemon.
type (
	ScriptsResponseDTO   = daemon.MuxScriptsResponse
	RunScriptRequestDTO  = daemon.MuxRunScriptRequest
	RunScriptResponseDTO = daemon.MuxRunScriptResponse
)

// RunScriptInput describes a transport-free project script execution request.
type RunScriptInput struct {
	Workspace         string
	Name              string
	Restart           bool
	Popup             bool
	InPane            bool
	Wait              bool
	TimeoutMs         int
	AllowDiscovered   *bool
	AllowUntrustedRun bool
}

// ScriptsBackend exposes transport-free project script discovery and execution.
type ScriptsBackend interface {
	ListScriptsDomain(workspace string, includeDiscovered bool) (appport.ScriptsListResult, error)
	RunScriptDomain(ctx context.Context, req RunScriptInput) (appport.RunScriptResult, error)
}

// ScriptsHandler translates daemon project-script RPC DTOs to ScriptsBackend.
type ScriptsHandler struct {
	backend ScriptsBackend
}

// NewScriptsHandler constructs a daemon wire adapter for project script RPCs.
func NewScriptsHandler(backend ScriptsBackend) *ScriptsHandler {
	return &ScriptsHandler{backend: backend}
}

func scriptInfoToDTO(s appport.ScriptInfo) daemon.MuxScriptInfo {
	var env map[string]string
	if len(s.Env) > 0 {
		env = make(map[string]string, len(s.Env))
		for k, v := range s.Env {
			env[k] = v
		}
	}
	return daemon.MuxScriptInfo{
		Name:        s.Name,
		Cmd:         s.Cmd,
		CWD:         s.CWD,
		Env:         env,
		Mode:        s.Mode,
		Title:       s.Title,
		Description: s.Description,
		Source:      s.Source,
		Trusted:     s.Trusted,
	}
}

// ScriptsListResultToDTO converts a transport-free ScriptsListResult to daemon DTO.
func ScriptsListResultToDTO(res appport.ScriptsListResult) daemon.MuxScriptsResponse {
	scripts := make([]daemon.MuxScriptInfo, 0, len(res.Scripts))
	for _, s := range res.Scripts {
		scripts = append(scripts, scriptInfoToDTO(s))
	}
	return daemon.MuxScriptsResponse{
		WorkspaceRef:     res.WorkspaceRef,
		WorkspaceID:      res.WorkspaceID,
		WorkspaceRoot:    res.WorkspaceRoot,
		WorkspaceTrusted: res.WorkspaceTrusted,
		Scripts:          scripts,
	}
}

func runScriptResultToDTO(res appport.RunScriptResult) daemon.MuxRunScriptResponse {
	var ec *int
	if res.ExitCode != nil {
		v := *res.ExitCode
		ec = &v
	}
	return daemon.MuxRunScriptResponse{
		OK:           res.OK,
		WorkspaceRef: res.WorkspaceRef,
		WorkspaceID:  res.WorkspaceID,
		PaneRef:      res.PaneRef,
		PaneUID:      res.PaneUID,
		PaneID:       res.PaneID,
		Script:       scriptInfoToDTO(res.Script),
		Reused:       res.Reused,
		Popup:        res.Popup,
		ExitCode:     ec,
		Output:       res.Output,
		ElapsedMs:    res.ElapsedMs,
	}
}

// Scripts handles `mux.scripts`.
func (h *ScriptsHandler) Scripts(req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxScriptsResponse{}, InvalidControl("scripts service unavailable")
	}
	inc := true
	if req.IncludeDiscovered != nil {
		inc = *req.IncludeDiscovered
	}
	res, err := h.backend.ListScriptsDomain(req.Workspace, inc)
	if err != nil {
		return daemon.MuxScriptsResponse{}, MapDomainError(err)
	}
	return ScriptsListResultToDTO(res), nil
}

// ListWithDiscovered lists scripts with an explicit includeDiscovered flag.
func (h *ScriptsHandler) ListWithDiscovered(workspace string, includeDiscovered bool) (daemon.MuxScriptsResponse, error) {
	return h.Scripts(daemon.MuxScriptsRequest{
		Workspace:         workspace,
		IncludeDiscovered: &includeDiscovered,
	})
}

// RunScript handles `mux.run_script`.
func (h *ScriptsHandler) RunScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxRunScriptResponse{}, InvalidControl("scripts service unavailable")
	}
	res, err := h.backend.RunScriptDomain(ctx, RunScriptInput{
		Workspace:         req.Workspace,
		Name:              req.Name,
		Restart:           req.Restart,
		Popup:             req.Popup,
		InPane:            req.InPane,
		Wait:              req.Wait,
		TimeoutMs:         req.TimeoutMs,
		AllowDiscovered:   req.AllowDiscovered,
		AllowUntrustedRun: req.AllowUntrustedRun,
	})
	if err != nil {
		return runScriptResultToDTO(res), MapDomainError(err)
	}
	return runScriptResultToDTO(res), nil
}

// RegisterScriptsHandlers registers project script actions on r.
func RegisterScriptsHandlers(r *Router, backend ScriptsBackend) {
	h := NewScriptsHandler(backend)
	HandleTyped(r, daemon.ActionMuxScripts, func(_ context.Context, req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error) {
		return h.Scripts(req)
	})
	HandleTyped(r, daemon.ActionMuxRunScript, h.RunScript)
}
