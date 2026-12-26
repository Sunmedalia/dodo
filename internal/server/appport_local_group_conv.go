package server

import (
	"dodo/internal/appport"
	"dodo/internal/group"
)

func groupPolicyToAppPort(p group.GroupPolicy) appport.GroupPolicy {
	return appport.GroupPolicy{
		RoundTimeoutSec:           p.RoundTimeoutSec,
		MaxParallelAgents:         p.MaxParallelAgents,
		MaxDispatchesPerRound:     p.MaxDispatchesPerRound,
		AutoAgentMentions:         p.AutoAgentMentions,
		AllowAgentBroadcast:       p.AllowAgentBroadcast,
		AllowAgentPass:            p.AllowAgentPass,
		ReportBackOnHandoff:       p.ReportBackOnHandoff,
		MaxReportBackWaves:        p.MaxReportBackWaves,
		RequireMention:            p.RequireMention,
		AllowAgentMentions:        p.AllowAgentMentions,
		MaxAgentHops:              p.MaxAgentHops,
		DispatchMode:              p.DispatchMode,
		ReplyTimeoutSec:           p.ReplyTimeoutSec,
		ContextWindowMsgs:         p.ContextWindowMsgs,
		ContextMaxBytes:           p.ContextMaxBytes,
		AutoRoundSummary:          p.AutoRoundSummary,
		RoundSummaryKeepRawRounds: p.RoundSummaryKeepRawRounds,
		AutoCompactMembers:        p.AutoCompactMembers,
		MemberCompactThreshold:    p.MemberCompactThreshold,
		MemberCompactEveryRounds:  p.MemberCompactEveryRounds,
	}
}

func groupPolicyPatchToAppPort(p *group.PolicyPatch) *appport.GroupPolicyPatch {
	if p == nil {
		return nil
	}
	return &appport.GroupPolicyPatch{
		RoundTimeoutSec:           p.RoundTimeoutSec,
		MaxParallelAgents:         p.MaxParallelAgents,
		MaxDispatchesPerRound:     p.MaxDispatchesPerRound,
		AutoAgentMentions:         p.AutoAgentMentions,
		AllowAgentBroadcast:       p.AllowAgentBroadcast,
		AllowAgentPass:            p.AllowAgentPass,
		ReportBackOnHandoff:       p.ReportBackOnHandoff,
		MaxReportBackWaves:        p.MaxReportBackWaves,
		RequireMention:            p.RequireMention,
		AllowAgentMentions:        p.AllowAgentMentions,
		MaxAgentHops:              p.MaxAgentHops,
		DispatchMode:              p.DispatchMode,
		ReplyTimeoutSec:           p.ReplyTimeoutSec,
		ContextWindowMsgs:         p.ContextWindowMsgs,
		ContextMaxBytes:           p.ContextMaxBytes,
		AutoRoundSummary:          p.AutoRoundSummary,
		RoundSummaryKeepRawRounds: p.RoundSummaryKeepRawRounds,
		AutoCompactMembers:        p.AutoCompactMembers,
		MemberCompactThreshold:    p.MemberCompactThreshold,
		MemberCompactEveryRounds:  p.MemberCompactEveryRounds,
	}
}

func groupPolicyFromAppPortPtr(p *appport.GroupPolicy) *group.GroupPolicy {
	if p == nil {
		return nil
	}
	out := group.GroupPolicy{
		RoundTimeoutSec:           p.RoundTimeoutSec,
		MaxParallelAgents:         p.MaxParallelAgents,
		MaxDispatchesPerRound:     p.MaxDispatchesPerRound,
		AutoAgentMentions:         p.AutoAgentMentions,
		AllowAgentBroadcast:       p.AllowAgentBroadcast,
		AllowAgentPass:            p.AllowAgentPass,
		ReportBackOnHandoff:       p.ReportBackOnHandoff,
		MaxReportBackWaves:        p.MaxReportBackWaves,
		RequireMention:            p.RequireMention,
		AllowAgentMentions:        p.AllowAgentMentions,
		MaxAgentHops:              p.MaxAgentHops,
		DispatchMode:              p.DispatchMode,
		ReplyTimeoutSec:           p.ReplyTimeoutSec,
		ContextWindowMsgs:         p.ContextWindowMsgs,
		ContextMaxBytes:           p.ContextMaxBytes,
		AutoRoundSummary:          p.AutoRoundSummary,
		RoundSummaryKeepRawRounds: p.RoundSummaryKeepRawRounds,
		AutoCompactMembers:        p.AutoCompactMembers,
		MemberCompactThreshold:    p.MemberCompactThreshold,
		MemberCompactEveryRounds:  p.MemberCompactEveryRounds,
	}
	return &out
}

func groupPolicyPatchFromAppPort(p *appport.GroupPolicyPatch) *group.PolicyPatch {
	if p == nil {
		return nil
	}
	return &group.PolicyPatch{
		RoundTimeoutSec:           p.RoundTimeoutSec,
		MaxParallelAgents:         p.MaxParallelAgents,
		MaxDispatchesPerRound:     p.MaxDispatchesPerRound,
		AutoAgentMentions:         p.AutoAgentMentions,
		AllowAgentBroadcast:       p.AllowAgentBroadcast,
		AllowAgentPass:            p.AllowAgentPass,
		ReportBackOnHandoff:       p.ReportBackOnHandoff,
		MaxReportBackWaves:        p.MaxReportBackWaves,
		RequireMention:            p.RequireMention,
		AllowAgentMentions:        p.AllowAgentMentions,
		MaxAgentHops:              p.MaxAgentHops,
		DispatchMode:              p.DispatchMode,
		ReplyTimeoutSec:           p.ReplyTimeoutSec,
		ContextWindowMsgs:         p.ContextWindowMsgs,
		ContextMaxBytes:           p.ContextMaxBytes,
		AutoRoundSummary:          p.AutoRoundSummary,
		RoundSummaryKeepRawRounds: p.RoundSummaryKeepRawRounds,
		AutoCompactMembers:        p.AutoCompactMembers,
		MemberCompactThreshold:    p.MemberCompactThreshold,
		MemberCompactEveryRounds:  p.MemberCompactEveryRounds,
	}
}

func groupLoopGuardToAppPort(l group.LoopGuardState) appport.GroupLoopGuardState {
	pending := make([]appport.GroupPendingTrigger, 0, len(l.Pending))
	for _, pt := range l.Pending {
		targets := make([]appport.GroupPendingTarget, 0, len(pt.Targets))
		for _, t := range pt.Targets {
			targets = append(targets, appport.GroupPendingTarget{MemberID: t.MemberID, PaneUID: t.PaneUID})
		}
		pending = append(pending, appport.GroupPendingTrigger{
			RoundSeq:       pt.RoundSeq,
			Reason:         pt.Reason,
			HopDepth:       pt.HopDepth,
			Targets:        targets,
			TriggerMsgSeq:  pt.TriggerMsgSeq,
			TriggerMsgCode: pt.TriggerMsgCode,
			SenderAlias:    pt.SenderAlias,
			TargetAliases:  append([]string(nil), pt.TargetAliases...),
		})
	}
	return appport.GroupLoopGuardState{
		ConsecutiveHops: l.ConsecutiveHops,
		Paused:          l.Paused,
		PauseReason:     l.PauseReason,
		Pending:         pending,
	}
}

func groupDispatchToAppPort(d group.Dispatch) appport.GroupDispatch {
	return appport.GroupDispatch{
		ID:             d.ID,
		GroupID:        d.GroupID,
		TriggerMsgSeq:  d.TriggerMsgSeq,
		TriggerMsgCode: d.TriggerMsgCode,
		MemberID:       d.MemberID,
		MemberAlias:    d.MemberAlias,
		PaneUID:        d.PaneUID,
		Status:         d.Status,
		HopDepth:       d.HopDepth,
		ReplyMsgSeq:    d.ReplyMsgSeq,
		CaptureSource:  d.CaptureSource,
		ErrorText:      d.ErrorText,
		CreatedAt:      d.CreatedAt,
		StartedAt:      d.StartedAt,
		FinishedAt:     d.FinishedAt,
	}
}

func groupGoalToAppPort(g *group.GroupGoal) *appport.GroupGoal {
	if g == nil {
		return nil
	}
	return &appport.GroupGoal{
		RootCode:            g.RootCode,
		GroupID:             g.GroupID,
		RoundSeq:            g.RoundSeq,
		CoordinatorMemberID: g.CoordinatorMemberID,
		CoordinatorAlias:    g.CoordinatorAlias,
		Objective:           g.Objective,
		MaxWaves:            g.MaxWaves,
		CurrentWave:         g.CurrentWave,
		Status:              g.Status,
		Summary:             g.Summary,
		CreatedAt:           g.CreatedAt,
		UpdatedAt:           g.UpdatedAt,
	}
}

func groupPostResultToAppPort(resp group.Response) appport.GroupPostResult {
	var grp *appport.GroupSummary
	if resp.Group != nil {
		g := groupToAppPort(*resp.Group)
		grp = &g
	}
	var msg *appport.GroupMessageSummary
	if resp.Message != nil {
		m := groupMessageToAppPort(*resp.Message)
		msg = &m
	}
	var notice *appport.GroupMessageSummary
	if resp.NoticeMessage != nil {
		m := groupMessageToAppPort(*resp.NoticeMessage)
		notice = &m
	}
	dispatches := make([]appport.GroupDispatch, 0, len(resp.Dispatches))
	for _, d := range resp.Dispatches {
		dispatches = append(dispatches, groupDispatchToAppPort(d))
	}
	return appport.GroupPostResult{
		Group:           grp,
		Message:         msg,
		NoticeMessage:   notice,
		Dispatches:      dispatches,
		LoopPaused:      resp.LoopPaused,
		PauseReason:     resp.PauseReason,
		Warning:         resp.Warning,
		UnknownMentions: append([]string(nil), resp.UnknownMentions...),
		BatchID:         resp.BatchID,
		Wave:            resp.Wave,
	}
}

func groupWakeResultToAppPort(groupRef string, resp group.Response) appport.GroupWakeResult {
	out := appport.GroupWakeResult{GroupID: groupRef}
	if resp.WakeResult == nil {
		return out
	}
	wr := resp.WakeResult
	out.GroupID = wr.GroupID
	out.ResumedCount = wr.ResumedCount
	out.AlreadyOnline = wr.AlreadyOnline
	out.AlreadyWaking = wr.AlreadyWaking
	for _, m := range wr.Woken {
		out.Woken = append(out.Woken, groupMemberToAppPort(m))
	}
	for _, f := range wr.Failed {
		out.Failed = append(out.Failed, appport.GroupMemberFailure{MemberID: f.MemberID, Alias: f.Alias, Error: f.Error})
	}
	return out
}

func groupHideResultToAppPort(groupRef string, resp group.Response) appport.GroupHideResult {
	out := appport.GroupHideResult{GroupID: groupRef}
	if resp.HideResult == nil {
		return out
	}
	hr := resp.HideResult
	out.GroupID = hr.GroupID
	out.Hidden = append([]string(nil), hr.Hidden...)
	out.AlreadyHidden = hr.AlreadyHidden
	out.Offline = hr.Offline
	for _, f := range hr.Failed {
		out.Failed = append(out.Failed, appport.GroupMemberFailure{MemberID: f.MemberID, Alias: f.Alias, Error: f.Error})
	}
	return out
}
