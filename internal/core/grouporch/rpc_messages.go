package grouporch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/group"
)

func isActiveGoalCoordForMsg(eng *group.Engine, groupID, msgCode, memberID string) bool {
	if eng == nil || groupID == "" || msgCode == "" || memberID == "" {
		return false
	}
	msg, err := eng.Store().GetMessageByRef(groupID, msgCode)
	if err != nil {
		return false
	}
	goal, gerr := eng.Store().ActiveGroupGoal(groupID, msg.RoundSeq)
	return gerr == nil && goal != nil && goal.CoordinatorMemberID == memberID
}

func (s *Service) resolveGroupCallerUID(req group.Request) string {
	callerRef := strings.TrimSpace(req.CallerPaneUID)
	if callerRef == "" {
		callerRef = strings.TrimSpace(req.CallerPaneRef)
	}
	if callerRef == "" {
		return ""
	}
	resolvedUID := callerRef
	if s != nil && s.panes != nil {
		if info, ok := s.panes.ResolvePane(callerRef); ok {
			resolvedUID = info.UID
		}
	}
	return resolvedUID
}

func (s *Service) groupRPCSend(ctx context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if req.CallerIsMCP {
		return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
	}
	senderType := group.SenderHuman
	senderAlias := s.ws.EffectiveUserName()
	senderAgentID := ""
	senderPaneUID := ""
	var callerMember *group.Member
	memberships, callerUID, operator, err := s.GroupCallerInfo(eng.Store(), req)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	if !operator {
		g, err := eng.Store().GetGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		for i := range memberships {
			if memberships[i].GroupID == g.ID {
				mem := memberships[i]
				callerMember = &mem
				senderType, senderAlias = group.SenderAgent, mem.Alias
				senderAgentID, senderPaneUID = mem.AgentID, mem.PaneUID
				break
			}
		}
		if senderType != group.SenderAgent {
			return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
		}
		if blind, berr := eng.Store().HasBlindActiveDispatchForPane(g.ID, callerUID); berr != nil {
			return group.Response{}, mapGroupErr(berr)
		} else if blind {
			return group.Response{}, invalidControl("group send is disabled during blind independent review or anonymous critique; reply to your active dispatch instead")
		}
		if callerMember != nil && strings.TrimSpace(req.ReplyTo) == "" {
			if activeDisp, ok, _ := eng.Store().FindActiveDispatchForPaneInGroup(g.ID, senderPaneUID); ok && (callerMember.Admin || isActiveGoalCoordForMsg(eng, g.ID, activeDisp.TriggerMsgCode, callerMember.ID)) {
				req.ReplyTo = activeDisp.TriggerMsgCode
			}
		}
		if req.Wait {
			pol := g.Policy.Normalize()
			if strings.TrimSpace(req.ReplyTo) != "" {
				if r, rerr := eng.Store().Round(g.ID, req.ReplyTo); rerr == nil && r.Mode != "" {
					pol.DispatchMode = r.Mode
				}
			}
			limit := pol.MaxParallelAgents
			if pol.DispatchMode == group.DispatchModeSequential {
				limit = 1
			}
			if limit <= 1 {
				if active, aerr := eng.Store().ActiveDispatches(g.ID); aerr == nil {
					for _, d := range active {
						if d.PaneUID == senderPaneUID && (d.Status == group.DispatchWorking || d.Status == group.DispatchDelivering || d.Status == group.DispatchPermission) {
							return group.Response{}, invalidControl("cannot use --wait while holding the only concurrency slot in this group; omit --wait or raise maxParallelAgents")
						}
					}
				}
			}
		}
	} else if strings.TrimSpace(req.Alias) != "" &&
		group.NormalizeAlias(req.Alias) != "human" &&
		!strings.EqualFold(config.SanitizeUserName(req.Alias), s.ws.EffectiveUserName()) {
		return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
	}

	res, err := eng.PostMessage(group.PostInput{
		GroupRef:        req.Group,
		SenderType:      senderType,
		Discuss:         req.Discuss,
		Any:             req.Any,
		SenderAlias:     senderAlias,
		SenderAgentID:   senderAgentID,
		SenderPaneUID:   senderPaneUID,
		ReplyToRef:      req.ReplyTo,
		Body:            req.Body,
		HandoffTo:       req.HandoffTo,
		HandoffExplicit: req.HandoffExplicit || len(req.HandoffTo) > 0,
		ReportBack:      req.ReportBack,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	warning := ""
	if !operator && callerMember != nil && !callerMember.Admin && len(res.Dispatches) == 0 && !res.LoopPaused && len(res.Message.Mentions) > 0 {
		goal, _ := eng.Store().ActiveGroupGoal(res.Group.ID, res.Message.RoundSeq)
		isCoord := goal != nil && goal.CoordinatorMemberID == callerMember.ID
		if !isCoord {
			warning = fmt.Sprintf("sent as note with 0 dispatches; non-admin group send does not wake peers (use GroupPost(handoff_to) / group reply --handoff during an active dispatch, or ask operator for /admin @%s)", callerMember.Alias)
		}
	}
	pauseReason := ""
	if res.LoopPaused {
		pauseReason = res.Group.LoopGuard.PauseReason
	}
	resp := group.Response{
		OK:              true,
		Group:           &res.Group,
		Message:         &res.Message,
		NoticeMessage:   res.NoticeMessage,
		Dispatches:      res.Dispatches,
		LoopPaused:      res.LoopPaused,
		PauseReason:     pauseReason,
		Warning:         warning,
		UnknownMentions: res.UnknownMentions,
		BatchID:         res.BatchID,
		Wave:            res.Wave,
	}
	if req.Wait && len(res.Dispatches) > 0 {
		timeout := time.Duration(req.TimeoutMs) * time.Millisecond
		if timeout <= 0 {
			timeout = time.Duration(res.Group.Policy.Normalize().ReplyTimeoutSec) * time.Second
		}
		deadline := time.Now().Add(timeout)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			allDone := true
			resp.Dispatches = nil
			for _, d := range res.Dispatches {
				latest, err := eng.Store().GetDispatch(d.ID)
				if err != nil {
					return group.Response{}, mapGroupErr(err)
				}
				resp.Dispatches = append(resp.Dispatches, latest)
				allDone = allDone && group.IsTerminalDispatchStatus(latest.Status)
			}
			if allDone {
				break
			}
			if !time.Now().Before(deadline) {
				resp.TimedOut = true
				resp.OK = false
				break
			}
			select {
			case <-ctx.Done():
				return resp, ctx.Err()
			case <-timer.C:
			case <-ticker.C:
			}
		}
		repliedCount, failedOrCancelled := 0, 0
		for _, d := range resp.Dispatches {
			switch d.Status {
			case group.DispatchReplied:
				repliedCount++
			case group.DispatchSkipped:
				// Thoughtful opt-out is not an error.
			case group.DispatchFailed, group.DispatchTimeout, group.DispatchCancelled:
				failedOrCancelled++
			}
			if d.ReplyMsgSeq == 0 {
				continue
			}
			msg, err := eng.Store().GetMessageByRef(d.GroupID, fmt.Sprint(d.ReplyMsgSeq))
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			resp.Messages = append(resp.Messages, msg)
		}
		if res.Message.Intent == group.IntentAny {
			if repliedCount == 0 && failedOrCancelled > 0 {
				resp.OK = false
			}
		} else if failedOrCancelled > 0 {
			resp.OK = false
		}
	}
	return resp, nil
}

func (s *Service) groupRPCReply(_ context.Context, eng *group.Engine, disp *Dispatcher, req group.Request) (group.Response, error) {
	resolvedUID := s.resolveGroupCallerUID(req)
	settleIn := group.SettleInput{
		GroupRef:        req.Group,
		DispatchID:      req.DispatchID,
		PaneUID:         resolvedUID,
		MemberAlias:     req.Alias,
		ReplyToRef:      req.ReplyTo,
		Body:            req.Body,
		CaptureSource:   group.CaptureCLIReply,
		HandoffTo:       req.HandoffTo,
		HandoffExplicit: req.HandoffExplicit,
		ReportBack:      req.ReportBack,
	}
	if resolvedUID == "" || strings.TrimSpace(req.DispatchID) == "" {
		return group.Response{}, invalidControl("reply requires a member pane and an explicit dispatch ID")
	}
	res, err := eng.SettleReplyDetailed(settleIn)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	if disp != nil && res.Dispatch.ID != "" && (res.Settled || group.IsTerminalDispatchStatus(res.Dispatch.Status)) {
		disp.replyReceived(res.Dispatch.ID)
	}
	return group.Response{
		OK:            true,
		Message:       &res.Message,
		Dispatch:      &res.Dispatch,
		Dispatches:    res.Dispatches,
		LoopPaused:    res.LoopPaused,
		PauseReason:   res.PauseReason,
		NoticeMessage: res.NoticeMessage,
		Warning:       res.Warning,
		Settled:       res.Settled,
		BatchID:       res.BatchID,
		Wave:          res.Wave,
	}, nil
}

func (s *Service) groupRPCPass(_ context.Context, eng *group.Engine, disp *Dispatcher, req group.Request) (group.Response, error) {
	resolvedUID := s.resolveGroupCallerUID(req)
	if resolvedUID == "" || strings.TrimSpace(req.DispatchID) == "" {
		return group.Response{}, invalidControl("pass requires a member pane and an explicit dispatch ID")
	}
	reason := req.Reason
	if strings.TrimSpace(reason) == "" {
		reason = req.Body
	}
	res, err := eng.SettlePass(group.PassInput{
		GroupRef:      req.Group,
		DispatchID:    req.DispatchID,
		PaneUID:       resolvedUID,
		MemberAlias:   req.Alias,
		Reason:        reason,
		CaptureSource: group.CaptureCLIReply,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	if disp != nil && res.Dispatch.ID != "" && (res.Settled || group.IsTerminalDispatchStatus(res.Dispatch.Status)) {
		disp.replyReceived(res.Dispatch.ID)
	}
	return group.Response{
		OK:            true,
		Dispatch:      &res.Dispatch,
		Settled:       res.Settled,
		AllPassed:     res.AllPassed,
		NoticeMessage: res.NoticeMessage,
	}, nil
}

func (s *Service) groupRPCClaim(_ context.Context, eng *group.Engine, disp *Dispatcher, req group.Request) (group.Response, error) {
	resolvedUID := s.resolveGroupCallerUID(req)
	if resolvedUID == "" || strings.TrimSpace(req.DispatchID) == "" {
		return group.Response{}, invalidControl("claim requires a member pane and an explicit dispatch ID")
	}
	res, err := eng.ClaimDispatch(group.ClaimInput{
		GroupRef:    req.Group,
		DispatchID:  req.DispatchID,
		PaneUID:     resolvedUID,
		MemberAlias: req.Alias,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	if disp != nil && !res.Claimed && res.Dispatch.ID != "" && group.IsTerminalDispatchStatus(res.Dispatch.Status) {
		disp.replyReceived(res.Dispatch.ID)
	}
	return group.Response{
		OK:          true,
		Claimed:     res.Claimed,
		WinnerAlias: res.WinnerAlias,
		Dispatch:    &res.Dispatch,
		Dispatches:  res.Cancelled,
	}, nil
}

func (s *Service) groupRPCRound(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	round, err := eng.Store().Round(req.Group, req.RoundRef)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Round: &round}, nil
}

func (s *Service) groupRPCSummarize(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	res, err := eng.Summarize(req.Group, req.RoundRef, req.Alias)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Message: &res.Message, Dispatches: res.Dispatches}, nil
}

func (s *Service) groupRPCCritique(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	anonymous := true
	if req.Anonymous != nil {
		anonymous = *req.Anonymous
	}
	res, err := eng.Critique(req.Group, req.RoundRef, req.Targets, anonymous)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &res.Group, Message: &res.Message, Dispatches: res.Dispatches}, nil
}

func (s *Service) groupRPCCouncil(ctx context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	anonymous := true
	if req.Anonymous != nil {
		anonymous = *req.Anonymous
	}
	res, err := s.StartCouncil(ctx, CouncilRequest{
		GroupRef:  req.Group,
		Reviewers: req.Reviewers,
		Chair:     req.Chair,
		Prompt:    req.Body,
		Anonymous: anonymous,
		Wait:      req.Wait,
		Timeout:   time.Duration(req.TimeoutMs) * time.Millisecond,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{
		OK:         res.OK,
		Group:      &res.Group,
		Message:    &res.Message,
		Dispatches: res.Dispatches,
		Messages:   res.Messages,
		TimedOut:   res.TimedOut,
		Council:    &res.Status,
	}, nil
}

func (s *Service) groupRPCGoal(ctx context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if strings.TrimSpace(req.Body) == "" && strings.TrimSpace(req.RoundRef) != "" {
		goal, err := eng.Store().GetGroupGoal(req.Group, req.RoundRef)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Goal: goal}, nil
	}
	var maxDispatches, roundTimeout int
	if req.PolicyPatch != nil {
		if req.PolicyPatch.MaxDispatchesPerRound != nil {
			maxDispatches = *req.PolicyPatch.MaxDispatchesPerRound
		}
		if req.PolicyPatch.RoundTimeoutSec != nil {
			roundTimeout = *req.PolicyPatch.RoundTimeoutSec
		}
	} else if req.Policy != nil {
		maxDispatches = req.Policy.MaxDispatchesPerRound
		roundTimeout = req.Policy.RoundTimeoutSec
	}
	res, err := eng.StartGroupGoal(group.GroupGoalInput{
		GroupRef:              req.Group,
		SenderAlias:           s.ws.EffectiveUserName(),
		Coordinator:           req.GoalCoordinator,
		Objective:             req.Body,
		MaxWaves:              req.MaxWaves,
		MaxDispatchesPerRound: maxDispatches,
		RoundTimeoutSec:       roundTimeout,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	resp := group.Response{
		OK:         true,
		Group:      &res.Group,
		Goal:       &res.Goal,
		Message:    &res.Message,
		Dispatches: res.Dispatches,
	}
	if req.Wait {
		timeout := time.Duration(req.TimeoutMs) * time.Millisecond
		if timeout <= 0 {
			timeout = time.Duration(res.Group.Policy.Normalize().RoundTimeoutSec) * time.Second
		}
		deadline := time.Now().Add(timeout)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			latestGoal, gerr := eng.Store().GetGroupGoal(res.Group.ID, res.Message.Code)
			if gerr == nil && latestGoal != nil {
				resp.Goal = latestGoal
				if latestGoal.Status != group.GroupGoalActive {
					break
				}
			}
			if r, rerr := eng.Store().Round(res.Group.ID, res.Message.Code); rerr == nil && r.Active == 0 {
				activeGoal, _ := eng.Store().ActiveGroupGoal(res.Group.ID, res.Message.RoundSeq)
				if activeGoal == nil {
					break
				}
			}
			if !time.Now().Before(deadline) {
				resp.TimedOut = true
				resp.OK = false
				break
			}
			select {
			case <-ctx.Done():
				return group.Response{}, ctx.Err()
			case <-timer.C:
				resp.TimedOut = true
				resp.OK = false
			case <-ticker.C:
			}
			if resp.TimedOut {
				break
			}
		}
	}
	return resp, nil
}

func (s *Service) groupRPCHistory(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if req.SinceSeq < 0 || req.BeforeSeq < 0 {
		return group.Response{}, invalidControl("sinceSeq and beforeSeq must be non-negative")
	}
	if req.Limit < 0 {
		return group.Response{}, invalidControl("limit must be non-negative")
	}
	if req.SinceSeq > 0 && req.BeforeSeq > 0 {
		return group.Response{}, invalidControl("sinceSeq and beforeSeq are mutually exclusive")
	}
	if req.BeforeSeq > 0 || req.SinceSeq <= 0 {
		msgs, hasMore, err := eng.Store().ListMessagesBefore(req.Group, req.BeforeSeq, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs, HasMore: hasMore}, nil
	}
	msgs, hasMore, err := eng.Store().ListMessagesSince(req.Group, req.SinceSeq, req.Limit)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Messages: msgs, HasMore: hasMore}, nil
}

func (s *Service) groupRPCSearch(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	msgs, err := eng.Store().SearchMessages(req.Group, req.Query, req.Limit)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Messages: msgs}, nil
}

func (s *Service) groupRPCDecisions(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	var roundSeq int64
	if strings.TrimSpace(req.RoundRef) != "" {
		r, err := eng.Store().Round(req.Group, req.RoundRef)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		roundSeq = r.Root
	}
	msgs, err := eng.Store().ListDecisionsWithOptions(req.Group, roundSeq, req.Limit, req.IncludeSuperseded)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Messages: msgs}, nil
}

func (s *Service) groupRPCRoundSummaries(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if req.Limit < 0 {
		return group.Response{}, invalidControl("limit must be non-negative")
	}
	summaries, err := eng.Store().ListRecentRoundSummaries(req.Group, 0, req.Limit)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, RoundSummaries: summaries}, nil
}

func (s *Service) groupRPCDecision(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if len(req.SupersedeRefs) > 0 {
		if _, err := eng.Store().ValidateDecisionRefs(req.Group, req.SupersedeRefs); err != nil {
			return group.Response{}, mapGroupErr(err)
		}
	}
	replyTo := ""
	if strings.TrimSpace(req.RoundRef) != "" {
		r, err := eng.Store().Round(req.Group, req.RoundRef)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		replyTo = r.Messages[0].Code
	} else if r, err := eng.Store().Round(req.Group, ""); err == nil {
		replyTo = r.Messages[0].Code
	} else if !errors.Is(err, group.ErrMessageNotFound) {
		return group.Response{}, mapGroupErr(err)
	}
	res, err := eng.PostMessage(group.PostInput{
		GroupRef:    req.Group,
		SenderType:  group.SenderHuman,
		SenderAlias: s.ws.EffectiveUserName(),
		ReplyToRef:  replyTo,
		Intent:      "decision",
		Body:        req.Body,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	var superseded []string
	if len(req.SupersedeRefs) > 0 {
		superseded, err = eng.Store().RecordDecisionSupersedes(res.Group.ID, res.Message.Code, req.SupersedeRefs)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
	}
	return group.Response{
		OK:              true,
		Group:           &res.Group,
		Message:         &res.Message,
		SupersededCodes: superseded,
	}, nil
}

func (s *Service) groupRPCContinue(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	res, err := eng.ContinueRound(req.Group, req.RoundRef, req.ExtraHops)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &res.Group, Message: &res.Message, Dispatches: res.Dispatches}, nil
}

func (s *Service) groupRPCStop(_ context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	cancelled, err := s.StopRoundDispatches(req.Group, req.RoundRef, req.Alias)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Dispatches: cancelled, Cancelled: len(cancelled)}, nil
}

func (s *Service) groupRPCClear(ctx context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	resetCount, err := s.ClearGroup(ctx, req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, ResetMembers: resetCount}, nil
}

func (s *Service) groupRPCCompact(ctx context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	compacted, err := s.CompactGroupMembers(ctx, req.Group, req.Alias)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, CompactedMembers: compacted}, nil
}

func (s *Service) groupRPCExport(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	md, err := eng.Store().ExportMarkdown(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Markdown: md}, nil
}
