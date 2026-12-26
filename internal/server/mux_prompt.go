package server

import (
	"context"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/core/agentctrl"
	"dodo/internal/server/muxrpc"
)

const defaultPromptTimeoutMs = 10 * 60 * 1000 // 10m

// PromptPaneDomain provides a first-class agent prompting primitive that works
// across both built-in dodo Agent panes and external CLI agents running inside
// Terminal panes, optionally waiting and classifying completion vs blocked vs stalled.
func (d *ControlDispatcher) PromptPaneDomain(ctx context.Context, req muxrpc.PromptRequest) (muxrpc.PromptResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.PromptResult{}, err
	}
	prompt := strings.TrimSpace(req.Prompt)
	hasImageData := false
	for _, att := range req.Attachments {
		if strings.TrimSpace(att.Data) != "" {
			hasImageData = true
			break
		}
	}
	if prompt == "" && !hasImageData {
		return muxrpc.PromptResult{}, invalidControl("prompt text is required")
	}

	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	ioPane, err := d.k.ResolvePaneForIO(target)
	if err != nil {
		return muxrpc.PromptResult{}, err
	}
	rp := ioPane.Pane
	if prompt == "" && rp.Kind != core.PaneAgent {
		return muxrpc.PromptResult{}, invalidControl("prompt text is required")
	}
	preEventSeq := ioPane.PreEventSeq
	var preFeedSeq, preCmdSeq uint64

	switch rp.Kind {
	case core.PaneAgent:
		if ioPane.Agent == nil {
			return muxrpc.PromptResult{}, invalidControl("agent pane has no controller")
		}
		preFeedSeq = ioPane.Agent.Revision()
		if len(req.Attachments) > 0 {
			imgs := make([]agentctrl.ImageAttachment, 0, len(req.Attachments))
			focusPaths := append([]string(nil), req.FocusPaths...)
			for _, att := range req.Attachments {
				if att.Data != "" {
					imgs = append(imgs, agentctrl.ImageAttachment{
						Path:     att.Path,
						Label:    att.Label,
						MimeType: att.MimeType,
						Data:     att.Data,
					})
				} else if att.Path != "" {
					focusPaths = append(focusPaths, att.Path)
				}
			}
			if err := ioPane.Agent.SendWithAttachments(prompt, focusPaths, imgs); err != nil {
				return muxrpc.PromptResult{}, invalidControl(err.Error())
			}
		} else if err := ioPane.Agent.Send(prompt, req.FocusPaths); err != nil {
			return muxrpc.PromptResult{}, invalidControl(err.Error())
		}
	case core.PaneTerminal:
		if ioPane.Session == nil {
			return muxrpc.PromptResult{}, invalidControl("terminal pane has no running shell/agent")
		}
		preFeedSeq = ioPane.Session.CurrentFeedSeq()
		preCmdSeq = ioPane.Session.OSC133State().CmdSeq
		ioPane.Session.Paste(prompt)
		submitDelay := 180 * time.Millisecond
		if len(prompt) > 120 || strings.ContainsAny(prompt, "\r\n") {
			submitDelay = 300 * time.Millisecond
		}
		select {
		case <-time.After(submitDelay):
		case <-ctx.Done():
			return muxrpc.PromptResult{}, ctx.Err()
		}
		ioPane.Session.SendEnter()
	default:
		return muxrpc.PromptResult{}, invalidControl("cannot prompt pane of kind " + string(rp.Kind))
	}

	res := muxrpc.PromptResult{
		OK:           true,
		WorkspaceRef: rp.WorkspaceRef,
		PaneRef:      rp.PaneRef,
		PaneUID:      rp.PaneUID,
		WorkspaceID:  rp.WorkspaceID,
		PaneID:       rp.PaneID,
		Kind:         string(rp.Kind),
		State:        "sent",
	}

	if !req.Wait {
		if req.Capture {
			if cap, cerr := d.CapturePaneDomain(muxrpc.CaptureRequest{
				Target:          rp.PaneRef,
				ScrollbackLines: req.ScrollbackLines,
				LastLines:       req.LastLines,
				JoinWrapped:     req.JoinWrapped,
			}); cerr == nil {
				res.Capture = &cap
				res.Reply = extractPromptReply(&cap)
			}
		}
		return res, nil
	}

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultPromptTimeoutMs
	}
	wres, werr := d.WaitPaneDomain(ctx, muxrpc.WaitRequest{
		Target:               rp.PaneRef,
		Idle:                 true,
		Blocked:              true,
		Error:                true,
		Exit:                 true,
		StallMs:              req.StallMs,
		TimeoutMs:            timeoutMs,
		Capture:              true,
		ScrollbackLines:      req.ScrollbackLines,
		LastLines:            req.LastLines,
		JoinWrapped:          req.JoinWrapped,
		AfterSend:            true,
		PreFeedSeq:           preFeedSeq,
		PreCmdSeq:            preCmdSeq,
		PreExternalUpdatedMs: rp.ExternalAgentUpdatedMs,
		PreEventSeq:          preEventSeq,
		HasPreEventSeq:       true,
	})
	if werr != nil {
		if appport.IsCode(werr, appport.CodeTimeout) {
			res.OK = false
			res.State = "timeout"
			res.ElapsedMs = wres.ElapsedMs
			res.Wait = &wres
			res.Capture = wres.Capture
			res.Reply = extractPromptReply(wres.Capture)
			return res, nil
		}
		return res, werr
	}

	res.Wait = &wres
	res.ElapsedMs = wres.ElapsedMs
	res.State = wres.State
	if res.State == "" {
		res.State = wres.Reason
	}
	res.BlockInfo = wres.BlockInfo
	res.StallInfo = wres.StallInfo
	res.ErrorMessage = wres.ErrorMessage
	res.Capture = wres.Capture
	res.Reply = extractPromptReply(wres.Capture)
	res.OK = res.State == "completed" || res.State == "idle"
	return res, nil
}

func extractPromptReply(cap *muxrpc.CaptureResult) string {
	if cap == nil {
		return ""
	}
	if cap.Agent != nil && strings.TrimSpace(cap.Agent.LastAssistantText) != "" {
		return strings.TrimSpace(cap.Agent.LastAssistantText)
	}
	return strings.TrimSpace(cap.Text)
}
