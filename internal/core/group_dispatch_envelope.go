package core

import (
	"dodo/internal/core/groupctx"
	"dodo/internal/group"
)

func buildCompactTriggerLine(g group.Group, trigger group.Message, disp group.Dispatch, member group.Member) string {
	return groupctx.BuildCompactTriggerLine(g, trigger, disp, member)
}

func buildInlineEchoMarker(g group.Group, trigger group.Message, disp group.Dispatch) string {
	return groupctx.BuildInlineEchoMarker(g, trigger, disp)
}

func nativeGroupStaticProtocol() string {
	return groupctx.NativeStaticProtocol()
}

func buildGroupCompactionFocus(g group.Group, self group.Member) string {
	return groupctx.BuildCompactionFocus(g, self)
}

func nativeGroupPolicyNote(pol group.GroupPolicy, self group.Member, trigger group.Message) string {
	return groupctx.NativePolicyNote(pol, self, trigger)
}

func historyMessageTags(m group.Message) (string, string) {
	return groupctx.HistoryMessageTags(m)
}

func compactGroupHistory(msgs []group.Message, trigger group.Message, budget int) string {
	return groupctx.CompactHistory(msgs, trigger, budget)
}

func compressVerboseHistoryBody(raw string, limit int) string {
	return groupctx.CompressVerboseHistoryBody(raw, limit)
}

func compactEscapedBody(body string, limit int) string {
	return groupctx.CompactEscapedBody(body, limit)
}

func summaryContext(r group.Round, trigger group.Message, budget int) string {
	return groupctx.SummaryContext(r, trigger, budget)
}

func critiqueContext(r group.Round, members []group.Member, self group.Member, trigger group.Message, anonymous bool, budget int) string {
	return groupctx.CritiqueContext(r, members, self, trigger, anonymous, budget)
}

func escapedGroupBody(text string, limit int) string {
	return groupctx.EscapedBody(text, limit)
}

func delegationReportContext(g group.Group, batch *group.DelegationBatch, items []group.DelegationItem, r group.Round, self group.Member, marked bool, budget int) string {
	return groupctx.DelegationReportContext(g, batch, items, r, self, marked, budget)
}

const groupDecisionsMaxBytes = groupctx.DecisionsMaxBytes

var ansiEscapeRe = groupctx.ANSIEscapeRe

func isChromeOrDividerLine(line string) bool {
	return groupctx.IsChromeOrDividerLine(line)
}

func isBarePromptLine(t string) bool {
	return groupctx.IsBarePromptLine(t)
}

// ExtractPTYReplyDelta extracts and cleans the newly appended assistant output
// between beforeText and afterText, stripping ANSI sequences, echoed trigger
// lines, and terminal box-drawing chrome.
func ExtractPTYReplyDelta(beforeText, afterText, triggerLine string) string {
	return groupctx.ExtractPTYReplyDelta(beforeText, afterText, triggerLine, groupMaxCaptureBytes)
}

type pinnedDecisionsResult struct {
	block    string
	injected map[int64]bool
}

func (d *groupDispatcher) renderPinnedDecisions(g group.Group, trigger group.Message, pol group.GroupPolicy) pinnedDecisionsResult {
	if d == nil || d.engine == nil {
		return pinnedDecisionsResult{}
	}
	res := groupctx.RenderPinnedDecisions(d.engine.Store(), g, trigger, pol)
	return pinnedDecisionsResult{block: res.Block, injected: res.Injected}
}

type groupEnvelopeBuild struct {
	envelope      string
	staticHash    string
	decisionsHash string
	summariesHash string
}

func (d *groupDispatcher) buildContextEnvelope(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative bool) string {
	res := d.buildContextEnvelopeDetailed(g, members, self, trigger, disp, isNative, false)
	return res.envelope
}

func (d *groupDispatcher) buildContextEnvelopeWithDigest(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative bool) (string, string, string) {
	return d.buildContextEnvelopeWithOptions(g, members, self, trigger, disp, isNative, false)
}

func (d *groupDispatcher) buildContextEnvelopeWithOptions(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative, staticProtocolInSystem bool) (string, string, string) {
	res := d.buildContextEnvelopeDetailed(g, members, self, trigger, disp, isNative, staticProtocolInSystem)
	return res.envelope, res.staticHash, res.decisionsHash
}

func (d *groupDispatcher) buildContextEnvelopeDetailed(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative, staticProtocolInSystem bool) groupEnvelopeBuild {
	if d == nil || d.engine == nil {
		return groupEnvelopeBuild{}
	}
	prev, hasPrev := d.sessionDigest(self.ID, self.PaneUID)
	wsRoot := ""
	if len(trigger.Attachments) > 0 {
		wsRoot = d.workspaceRootForMember(self.PaneUID)
	}
	res := groupctx.BuildContextEnvelope(groupctx.EnvelopeInput{
		Store:                  d.engine.Store(),
		Group:                  g,
		Members:                members,
		Self:                   self,
		Trigger:                trigger,
		Dispatch:               disp,
		IsNative:               isNative,
		StaticProtocolInSystem: staticProtocolInSystem,
		WorkspaceRoot:          wsRoot,
		PrevDigest: groupctx.SessionDigest{
			StaticHash:    prev.staticHash,
			DecisionsHash: prev.decisionsHash,
			SummariesHash: prev.summariesHash,
		},
		HasPrevDigest: hasPrev,
	})
	return groupEnvelopeBuild{
		envelope:      res.Envelope,
		staticHash:    res.StaticHash,
		decisionsHash: res.DecisionsHash,
		summariesHash: res.SummariesHash,
	}
}
