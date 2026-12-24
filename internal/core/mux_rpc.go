package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"dodo/internal/daemon"
	"dodo/internal/orchestration"
)

type muxRPCHandler func(m *WorkspaceManager, ctx context.Context, payload json.RawMessage) (json.RawMessage, error)

func muxRPC[Req, Resp any](fn func(*WorkspaceManager, Req) (Resp, error)) muxRPCHandler {
	return func(m *WorkspaceManager, _ context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req Req
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := fn(m, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)
	}
}

func muxRPCCtx[Req, Resp any](fn func(*WorkspaceManager, context.Context, Req) (Resp, error)) muxRPCHandler {
	return func(m *WorkspaceManager, ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req Req
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := fn(m, ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)
	}
}

var muxRPCHandlers = map[string]muxRPCHandler{
	orchestration.Action: func(m *WorkspaceManager, ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req orchestration.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.Orchestrate(ctx, req)
		if err != nil {
			return nil, invalidControl(err.Error())
		}
		return marshalControl(res)
	},
	daemon.ActionMuxList: func(m *WorkspaceManager, _ context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req daemon.MuxListRequest
		_ = decodeOptionalJSON(payload, &req)
		return marshalControl(m.muxList(req))
	},
	daemon.ActionMuxCapture:         muxRPC((*WorkspaceManager).muxCapture),
	daemon.ActionMuxSend:            muxRPCCtx((*WorkspaceManager).muxSend),
	daemon.ActionMuxWait:            muxRPCCtx((*WorkspaceManager).muxWait),
	daemon.ActionMuxExec:            muxRPCCtx((*WorkspaceManager).muxExec),
	daemon.ActionMuxSplit:           muxRPC((*WorkspaceManager).muxSplit),
	daemon.ActionMuxNewWorkspace:    muxRPCCtx((*WorkspaceManager).muxNewWorkspace),
	daemon.ActionMuxFocus:           muxRPC((*WorkspaceManager).muxFocus),
	daemon.ActionMuxZoom:            muxRPC((*WorkspaceManager).muxZoom),
	daemon.ActionMuxResize:          muxRPC((*WorkspaceManager).muxResize),
	daemon.ActionMuxLayout:          muxRPC((*WorkspaceManager).muxLayout),
	daemon.ActionMuxKillPane:        muxRPC((*WorkspaceManager).muxKillPane),
	daemon.ActionMuxKillWorkspace:   muxRPCCtx((*WorkspaceManager).muxKillWorkspace),
	daemon.ActionMuxHide:            muxRPC((*WorkspaceManager).muxHide),
	daemon.ActionMuxShow:            muxRPC((*WorkspaceManager).muxShow),
	daemon.ActionMuxToggle:          muxRPC((*WorkspaceManager).muxToggle),
	daemon.ActionMuxNewTab:          muxRPC((*WorkspaceManager).muxNewTab),
	daemon.ActionMuxListTabs:        muxRPC((*WorkspaceManager).muxListTabs),
	daemon.ActionMuxSwitchTab:       muxRPC((*WorkspaceManager).muxSwitchTab),
	daemon.ActionMuxRenameTab:       muxRPC((*WorkspaceManager).muxRenameTab),
	daemon.ActionMuxKillTab:         muxRPC((*WorkspaceManager).muxKillTab),
	daemon.ActionMuxRenameWorkspace: muxRPC((*WorkspaceManager).muxRenameWorkspace),
	daemon.ActionMuxRenamePane:      muxRPC((*WorkspaceManager).muxRenamePane),
	daemon.ActionMuxRespawnPane:     muxRPC((*WorkspaceManager).muxRespawnPane),
	daemon.ActionMuxSwapPane:        muxRPC((*WorkspaceManager).muxSwapPane),
	daemon.ActionMuxPermissions:     muxRPC((*WorkspaceManager).muxPermissions),
	daemon.ActionMuxApprove:         muxRPC((*WorkspaceManager).muxApprove),
	daemon.ActionMuxAgent:           muxRPCCtx((*WorkspaceManager).muxAgent),
	daemon.ActionMuxOpen:            muxRPCCtx((*WorkspaceManager).muxOpen),
	daemon.ActionMuxHook:            muxRPCCtx((*WorkspaceManager).muxHook),
	daemon.ActionMuxInbox:           muxRPC((*WorkspaceManager).muxInbox),
	daemon.ActionMuxGroup:           muxRPCCtx((*WorkspaceManager).muxGroup),
	daemon.ActionMuxDumpLayout:      muxRPC((*WorkspaceManager).muxDumpLayout),
	daemon.ActionMuxApplyLayout:     muxRPCCtx((*WorkspaceManager).muxApplyLayout),
	daemon.ActionMuxSaveSession:     muxRPC((*WorkspaceManager).muxSaveSession),
	daemon.ActionMuxRestoreSession:  muxRPCCtx((*WorkspaceManager).muxRestoreSession),
	daemon.ActionMuxBalanceLayout:   muxRPC((*WorkspaceManager).muxBalanceLayout),
	daemon.ActionMuxBreakPane:       muxRPC((*WorkspaceManager).muxBreakPane),
	daemon.ActionMuxJoinPane:        muxRPC((*WorkspaceManager).muxJoinPane),
	daemon.ActionMuxSyncInput:       muxRPC((*WorkspaceManager).muxSyncInput),
	daemon.ActionMuxPopup:           muxRPC((*WorkspaceManager).muxPopup),
	daemon.ActionMuxScripts:         muxRPC((*WorkspaceManager).muxScripts),
	daemon.ActionMuxRunScript:       muxRPCCtx((*WorkspaceManager).muxRunScript),
	daemon.ActionMuxPrompt:          muxRPCCtx((*WorkspaceManager).muxPrompt),
	daemon.ActionMuxPorts:           muxRPC((*WorkspaceManager).muxPorts),
	daemon.ActionMuxPS:              muxRPCCtx((*WorkspaceManager).muxPS),
}

// HandleControlRPC implements daemon.Server.SetControlHandler for all `dodo mux` actions.
func (m *WorkspaceManager) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	if action == daemon.ActionMuxBatch {
		var req daemon.MuxBatchRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxBatch(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)
	}
	h, ok := muxRPCHandlers[action]
	if !ok {
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlUnsupported,
			Message: fmt.Sprintf("unsupported control action %q", action),
		}
	}
	return h(m, ctx, payload)
}

func decodeOptionalJSON(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func marshalControl(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return b, err
}

func invalidControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: msg}
}

func notFoundControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: msg}
}

func busyControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlBusy, Message: msg}
}

// --- Batch RPC ---

func (m *WorkspaceManager) muxBatch(ctx context.Context, req daemon.MuxBatchRequest) (daemon.MuxBatchResponse, error) {
	if len(req.Items) == 0 {
		return daemon.MuxBatchResponse{OK: true, Results: []daemon.MuxBatchResult{}}, nil
	}
	resp := daemon.MuxBatchResponse{
		OK:      true,
		Results: make([]daemon.MuxBatchResult, 0, len(req.Items)),
	}
	for i, item := range req.Items {
		if ctx.Err() != nil {
			return resp, ctx.Err()
		}
		if item.Action == daemon.ActionMuxBatch {
			resp.OK = false
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   daemon.CodeControlInvalid,
				Error:  "nested mux.batch is not allowed",
			})
			if req.StopOnError {
				break
			}
			continue
		}
		raw, err := m.HandleControlRPC(ctx, item.Action, item.Payload)
		if err != nil {
			resp.OK = false
			code := ""
			var ce *daemon.ControlError
			if errors.As(err, &ce) {
				code = ce.Code
			}
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   code,
				Error:  err.Error(),
			})
			if req.StopOnError {
				break
			}
			continue
		}
		resp.Results = append(resp.Results, daemon.MuxBatchResult{
			Index:  i,
			Action: item.Action,
			OK:     true,
			Result: raw,
		})
	}
	return resp, nil
}
