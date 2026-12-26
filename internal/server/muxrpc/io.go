package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// CaptureRequest describes a transport-free pane screen/transcript capture request.
type CaptureRequest struct {
	Target          string
	ScrollbackLines int
	LastLines       int
	ANSI            bool
	Raw             bool
	JoinWrapped     bool
	LastCommand     bool
	Full            bool
	SinceHash       string
	SinceSeq        uint64
}

// AgentToolCallInfo summarizes one tool call in an agent pane capture.
type AgentToolCallInfo struct {
	ID         string
	Name       string
	Title      string
	Status     string
	DurationMs int64
}

// AgentCapture summarizes native agent state included in a pane capture.
type AgentCapture struct {
	AgentID           string
	AgentName         string
	ProviderID        string
	Model             string
	Mode              string
	State             string
	TurnActive        bool
	LastAssistantText string
	ToolCalls         []AgentToolCallInfo
	Permissions       []appport.PermissionItem
	InputTokens       int
	OutputTokens      int
	CostUSD           float64
	Verification      string
	LastError         string
	Queued            []string
}

// CaptureResult holds transport-free screen/transcript content and pane state.
type CaptureResult struct {
	DaemonID               string
	WorkspaceRef           string
	TabRef                 string
	PaneRef                string
	PaneUID                string
	WorkspaceID            int
	WorkspaceTitle         string
	TabID                  int
	PaneID                 int
	Kind                   string
	Focused                bool
	Width                  int
	Height                 int
	Cursor                 *CursorInfo
	AltScreen              bool
	BracketedPaste         bool
	CWD                    string
	Title                  string
	Foreground             string
	DetectedAgent          *AgentBadge
	Idle                   *bool
	Exited                 bool
	ExitCode               int
	ScrollbackLen          int
	FeedSeq                uint64
	ShellState             string
	CmdSeq                 uint64
	LastExitCode           *int
	AgentID                string
	AgentState             string
	AgentTurnActive        bool
	PendingPermissions     int
	Blocked                bool
	BlockSource            string
	BlockKind              string
	BlockSummary           string
	ExternalAgent          string
	ExternalAgentState     string
	ExternalAgentUpdatedMs int64
	State                  string
	Agent                  *AgentCapture
	Hash                   string
	Changed                bool
	Text                   string
	Lines                  []string
}

// BlockInfo describes why a waited/prompted pane is blocked on user input.
type BlockInfo struct {
	Source       string
	Kind         string
	Summary      string
	PermissionID string
}

// StallInfo describes silence metadata when a waited/prompted pane stalls.
type StallInfo struct {
	SilentMs    int64
	LastFeedSeq uint64
	Foreground  string
}

// WaitRequest describes transport-free pane wait conditions.
type WaitRequest struct {
	Target               string
	Match                string
	Idle                 bool
	Permission           bool
	Blocked              bool
	StallMs              int
	Error                bool
	StableMs             int
	Exit                 bool
	ExternalState        string
	ExternalAgentReady   bool
	PreExternalUpdatedMs int64
	IntervalMs           int
	TimeoutMs            int
	Capture              bool
	ScrollbackLines      int
	LastLines            int
	JoinWrapped          bool
	LastCommand          bool
	AfterSend            bool
	WaitForCommand       bool
	PreFeedSeq           uint64
	PreCmdSeq            uint64
	PreEventSeq          uint64
	HasPreEventSeq       bool
}

// WaitResult reports the outcome of a pane wait operation.
type WaitResult struct {
	PaneRef            string
	PaneUID            string
	WorkspaceRef       string
	PaneID             int
	WorkspaceID        int
	Matched            bool
	State              string
	Reason             string
	ExternalAgent      string
	ExternalAgentState string
	MatchedLine        string
	ErrorMessage       string
	BlockInfo          *BlockInfo
	StallInfo          *StallInfo
	ElapsedMs          int64
	Capture            *CaptureResult
}

// WaitTimeoutError carries a partial WaitResult alongside a timeout AppError so
// wire adapters (mux.wait / mux.send) can emit structured timeout payloads
// without core importing daemon.ControlError.
type WaitTimeoutError struct {
	Message string
	Result  WaitResult
}

func (e *WaitTimeoutError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return "mux wait timed out"
}

func (e *WaitTimeoutError) Unwrap() error {
	if e == nil {
		return nil
	}
	return appport.NewError(appport.CodeTimeout, e.Error())
}

// SendRequest describes sending keys, literal text, or paste input to a pane.
type SendRequest struct {
	Target            string
	Args              []string
	Literal           bool
	Paste             bool
	Enter             bool
	DelayMs           int
	WaitMatch         string
	WaitIdle          bool
	WaitPermission    bool
	WaitExternalState string
	StableMs          int
	WaitExit          bool
	TimeoutMs         int
	Capture           bool
	ScrollbackLines   int
	LastLines         int
	JoinWrapped       bool
	LastCommand       bool
}

// SendResult reports delivered input actions plus optional post-send wait/capture.
type SendResult struct {
	PaneRef      string
	PaneUID      string
	WorkspaceRef string
	PaneID       int
	WorkspaceID  int
	Kind         string
	SentActions  int
	EventSeq     uint64
	Wait         *WaitResult
	Capture      *CaptureResult
}

// ExecRequest describes executing a shell command in a workspace or terminal pane.
type ExecRequest struct {
	Target    string
	Command   string
	TimeoutMs int
	Create    bool
	InPane    bool
}

// ExecResult reports exit code, output, and elapsed time of an exec command.
type ExecResult struct {
	PaneRef      string
	WorkspaceRef string
	PaneID       int
	WorkspaceID  int
	ExitCode     int
	Output       string
	ElapsedMs    int64
	InPane       bool
}

// PromptRequest describes prompting a native or external agent pane.
type PromptRequest struct {
	Target          string
	Prompt          string
	FocusPaths      []string
	Attachments     []appport.PromptAttachment
	Wait            bool
	TimeoutMs       int
	StallMs         int
	Capture         bool
	ScrollbackLines int
	LastLines       int
	JoinWrapped     bool
}

// PromptResult reports prompt delivery and optional waited completion outcome.
type PromptResult struct {
	OK           bool
	WorkspaceRef string
	PaneRef      string
	PaneUID      string
	WorkspaceID  int
	PaneID       int
	Kind         string
	State        string
	ElapsedMs    int64
	BlockInfo    *BlockInfo
	StallInfo    *StallInfo
	ErrorMessage string
	Reply        string
	Wait         *WaitResult
	Capture      *CaptureResult
}

// IOBackend exposes transport-free capture, input, wait, exec, and prompt operations.
type IOBackend interface {
	CapturePaneDomain(req CaptureRequest) (CaptureResult, error)
	SendToPaneDomain(ctx context.Context, req SendRequest) (SendResult, error)
	WaitPaneDomain(ctx context.Context, req WaitRequest) (WaitResult, error)
	ExecCommandDomain(ctx context.Context, req ExecRequest) (ExecResult, error)
	PromptPaneDomain(ctx context.Context, req PromptRequest) (PromptResult, error)
}

// IOHandler translates daemon wire DTOs for capture, send, wait, exec, and prompt RPCs.
type IOHandler struct {
	backend IOBackend
}

// NewIOHandler constructs a daemon wire adapter for pane IO RPCs.
func NewIOHandler(backend IOBackend) *IOHandler {
	return &IOHandler{backend: backend}
}

func agentCaptureToDTO(a *AgentCapture) *daemon.MuxAgentCapture {
	if a == nil {
		return nil
	}
	var calls []daemon.MuxAgentToolCallInfo
	if len(a.ToolCalls) > 0 {
		calls = make([]daemon.MuxAgentToolCallInfo, 0, len(a.ToolCalls))
		for _, tc := range a.ToolCalls {
			calls = append(calls, daemon.MuxAgentToolCallInfo{
				ID:         tc.ID,
				Name:       tc.Name,
				Title:      tc.Title,
				Status:     tc.Status,
				DurationMs: tc.DurationMs,
			})
		}
	}
	var perms []daemon.MuxPermissionInfo
	if len(a.Permissions) > 0 {
		perms = make([]daemon.MuxPermissionInfo, 0, len(a.Permissions))
		for _, p := range a.Permissions {
			perms = append(perms, permissionItemToDTO(p))
		}
	}
	return &daemon.MuxAgentCapture{
		AgentID:           a.AgentID,
		AgentName:         a.AgentName,
		ProviderID:        a.ProviderID,
		Model:             a.Model,
		Mode:              a.Mode,
		State:             a.State,
		TurnActive:        a.TurnActive,
		LastAssistantText: a.LastAssistantText,
		ToolCalls:         calls,
		Permissions:       perms,
		InputTokens:       a.InputTokens,
		OutputTokens:      a.OutputTokens,
		CostUSD:           a.CostUSD,
		Verification:      a.Verification,
		LastError:         a.LastError,
		Queued:            append([]string(nil), a.Queued...),
	}
}

func captureResultToDTO(c CaptureResult) daemon.MuxCaptureResponse {
	var idle *bool
	if c.Idle != nil {
		v := *c.Idle
		idle = &v
	}
	var lastEC *int
	if c.LastExitCode != nil {
		v := *c.LastExitCode
		lastEC = &v
	}
	var lines []string
	if c.Lines != nil {
		lines = append([]string(nil), c.Lines...)
	}
	return daemon.MuxCaptureResponse{
		DaemonID:               c.DaemonID,
		WorkspaceRef:           c.WorkspaceRef,
		TabRef:                 c.TabRef,
		PaneRef:                c.PaneRef,
		PaneUID:                c.PaneUID,
		WorkspaceID:            c.WorkspaceID,
		WorkspaceTitle:         c.WorkspaceTitle,
		TabID:                  c.TabID,
		PaneID:                 c.PaneID,
		Kind:                   c.Kind,
		Focused:                c.Focused,
		Width:                  c.Width,
		Height:                 c.Height,
		Cursor:                 cursorInfoToDTO(c.Cursor),
		AltScreen:              c.AltScreen,
		BracketedPaste:         c.BracketedPaste,
		CWD:                    c.CWD,
		Title:                  c.Title,
		Foreground:             c.Foreground,
		DetectedAgent:          agentBadgeToDTO(c.DetectedAgent),
		Idle:                   idle,
		Exited:                 c.Exited,
		ExitCode:               c.ExitCode,
		ScrollbackLen:          c.ScrollbackLen,
		FeedSeq:                c.FeedSeq,
		ShellState:             c.ShellState,
		CmdSeq:                 c.CmdSeq,
		LastExitCode:           lastEC,
		AgentID:                c.AgentID,
		AgentState:             c.AgentState,
		AgentTurnActive:        c.AgentTurnActive,
		PendingPermissions:     c.PendingPermissions,
		Blocked:                c.Blocked,
		BlockSource:            c.BlockSource,
		BlockKind:              c.BlockKind,
		BlockSummary:           c.BlockSummary,
		ExternalAgent:          c.ExternalAgent,
		ExternalAgentState:     c.ExternalAgentState,
		ExternalAgentUpdatedMs: c.ExternalAgentUpdatedMs,
		State:                  c.State,
		Agent:                  agentCaptureToDTO(c.Agent),
		Hash:                   c.Hash,
		Changed:                c.Changed,
		Text:                   c.Text,
		Lines:                  lines,
	}
}

func blockInfoToDTO(b *BlockInfo) *daemon.MuxBlockInfo {
	if b == nil {
		return nil
	}
	return &daemon.MuxBlockInfo{
		Source:       b.Source,
		Kind:         b.Kind,
		Summary:      b.Summary,
		PermissionID: b.PermissionID,
	}
}

func stallInfoToDTO(s *StallInfo) *daemon.MuxStallInfo {
	if s == nil {
		return nil
	}
	return &daemon.MuxStallInfo{
		SilentMs:    s.SilentMs,
		LastFeedSeq: s.LastFeedSeq,
		Foreground:  s.Foreground,
	}
}

func waitResultToDTO(w WaitResult) daemon.MuxWaitResponse {
	resp := daemon.MuxWaitResponse{
		PaneRef:            w.PaneRef,
		PaneUID:            w.PaneUID,
		WorkspaceRef:       w.WorkspaceRef,
		PaneID:             w.PaneID,
		WorkspaceID:        w.WorkspaceID,
		Matched:            w.Matched,
		State:              w.State,
		Reason:             w.Reason,
		ExternalAgent:      w.ExternalAgent,
		ExternalAgentState: w.ExternalAgentState,
		MatchedLine:        w.MatchedLine,
		ErrorMessage:       w.ErrorMessage,
		BlockInfo:          blockInfoToDTO(w.BlockInfo),
		StallInfo:          stallInfoToDTO(w.StallInfo),
		ElapsedMs:          w.ElapsedMs,
	}
	if w.Capture != nil {
		c := captureResultToDTO(*w.Capture)
		resp.Capture = &c
	}
	return resp
}

func (h *IOHandler) Capture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxCaptureResponse{}, InvalidControl("io service unavailable")
	}
	res, err := h.backend.CapturePaneDomain(CaptureRequest{
		Target:          req.Target,
		ScrollbackLines: req.ScrollbackLines,
		LastLines:       req.LastLines,
		ANSI:            req.ANSI,
		Raw:             req.Raw,
		JoinWrapped:     req.JoinWrapped,
		LastCommand:     req.LastCommand,
		Full:            req.Full,
		SinceHash:       req.SinceHash,
		SinceSeq:        req.SinceSeq,
	})
	if err != nil {
		return daemon.MuxCaptureResponse{}, MapDomainError(err)
	}
	return captureResultToDTO(res), nil
}

func (h *IOHandler) Send(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxSendResponse{}, InvalidControl("io service unavailable")
	}
	res, err := h.backend.SendToPaneDomain(ctx, SendRequest{
		Target:            req.Target,
		Args:              req.Args,
		Literal:           req.Literal,
		Paste:             req.Paste,
		Enter:             req.Enter,
		DelayMs:           req.DelayMs,
		WaitMatch:         req.WaitMatch,
		WaitIdle:          req.WaitIdle,
		WaitPermission:    req.WaitPermission,
		WaitExternalState: req.WaitExternalState,
		StableMs:          req.StableMs,
		WaitExit:          req.WaitExit,
		TimeoutMs:         req.TimeoutMs,
		Capture:           req.Capture,
		ScrollbackLines:   req.ScrollbackLines,
		LastLines:         req.LastLines,
		JoinWrapped:       req.JoinWrapped,
		LastCommand:       req.LastCommand,
	})
	out := daemon.MuxSendResponse{
		PaneRef:      res.PaneRef,
		PaneUID:      res.PaneUID,
		WorkspaceRef: res.WorkspaceRef,
		PaneID:       res.PaneID,
		WorkspaceID:  res.WorkspaceID,
		Kind:         res.Kind,
		SentActions:  res.SentActions,
		EventSeq:     res.EventSeq,
	}
	if res.Wait != nil {
		w := waitResultToDTO(*res.Wait)
		out.Wait = &w
	}
	if res.Capture != nil {
		c := captureResultToDTO(*res.Capture)
		out.Capture = &c
	}
	if err != nil {
		return out, MapDomainError(err)
	}
	return out, nil
}

func (h *IOHandler) Wait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxWaitResponse{}, InvalidControl("io service unavailable")
	}
	res, err := h.backend.WaitPaneDomain(ctx, WaitRequest{
		Target:               req.Target,
		Match:                req.Match,
		Idle:                 req.Idle,
		Permission:           req.Permission,
		Blocked:              req.Blocked,
		StallMs:              req.StallMs,
		Error:                req.Error,
		StableMs:             req.StableMs,
		Exit:                 req.Exit,
		ExternalState:        req.ExternalState,
		ExternalAgentReady:   req.ExternalAgentReady,
		PreExternalUpdatedMs: req.PreExternalUpdatedMs,
		IntervalMs:           req.IntervalMs,
		TimeoutMs:            req.TimeoutMs,
		Capture:              req.Capture,
		ScrollbackLines:      req.ScrollbackLines,
		LastLines:            req.LastLines,
		JoinWrapped:          req.JoinWrapped,
		LastCommand:          req.LastCommand,
		AfterSend:            req.AfterSend,
		WaitForCommand:       req.WaitForCommand,
		PreFeedSeq:           req.PreFeedSeq,
		PreCmdSeq:            req.PreCmdSeq,
		PreEventSeq:          req.PreEventSeq,
		HasPreEventSeq:       req.HasPreEventSeq,
	})
	out := waitResultToDTO(res)
	if err != nil {
		return out, MapDomainError(err)
	}
	return out, nil
}

func (h *IOHandler) Exec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxExecResponse{}, InvalidControl("io service unavailable")
	}
	res, err := h.backend.ExecCommandDomain(ctx, ExecRequest{
		Target:    req.Target,
		Command:   req.Command,
		TimeoutMs: req.TimeoutMs,
		Create:    req.Create,
		InPane:    req.InPane,
	})
	if err != nil {
		return daemon.MuxExecResponse{}, MapDomainError(err)
	}
	return daemon.MuxExecResponse{
		PaneRef:      res.PaneRef,
		WorkspaceRef: res.WorkspaceRef,
		PaneID:       res.PaneID,
		WorkspaceID:  res.WorkspaceID,
		ExitCode:     res.ExitCode,
		Output:       res.Output,
		ElapsedMs:    res.ElapsedMs,
		InPane:       res.InPane,
	}, nil
}

func (h *IOHandler) Prompt(ctx context.Context, req daemon.MuxPromptRequest) (daemon.MuxPromptResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxPromptResponse{}, InvalidControl("io service unavailable")
	}
	res, err := h.backend.PromptPaneDomain(ctx, PromptRequest{
		Target:          req.Target,
		Prompt:          req.Prompt,
		FocusPaths:      req.FocusPaths,
		Attachments:     req.Attachments,
		Wait:            req.Wait,
		TimeoutMs:       req.TimeoutMs,
		StallMs:         req.StallMs,
		Capture:         req.Capture,
		ScrollbackLines: req.ScrollbackLines,
		LastLines:       req.LastLines,
		JoinWrapped:     req.JoinWrapped,
	})
	out := daemon.MuxPromptResponse{
		OK:           res.OK,
		WorkspaceRef: res.WorkspaceRef,
		PaneRef:      res.PaneRef,
		PaneUID:      res.PaneUID,
		WorkspaceID:  res.WorkspaceID,
		PaneID:       res.PaneID,
		Kind:         res.Kind,
		State:        res.State,
		ElapsedMs:    res.ElapsedMs,
		BlockInfo:    blockInfoToDTO(res.BlockInfo),
		StallInfo:    stallInfoToDTO(res.StallInfo),
		ErrorMessage: res.ErrorMessage,
		Reply:        res.Reply,
	}
	if res.Wait != nil {
		w := waitResultToDTO(*res.Wait)
		out.Wait = &w
	}
	if res.Capture != nil {
		c := captureResultToDTO(*res.Capture)
		out.Capture = &c
	}
	if err != nil {
		return out, MapDomainError(err)
	}
	return out, nil
}

// RegisterIOHandlers registers screen capture, send, wait, exec, and prompt actions on r.
func RegisterIOHandlers(r *Router, backend IOBackend) {
	h := NewIOHandler(backend)
	HandleTyped(r, daemon.ActionMuxCapture, func(_ context.Context, req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
		return h.Capture(req)
	})
	HandleTyped(r, daemon.ActionMuxSend, h.Send)
	HandleTyped(r, daemon.ActionMuxWait, h.Wait)
	HandleTyped(r, daemon.ActionMuxExec, h.Exec)
	HandleTyped(r, daemon.ActionMuxPrompt, h.Prompt)
}
