package grouporch

import (
	"dodo/internal/core/groupctx"
	"dodo/internal/group"
)

const (
	groupMaxRefBytes       = groupctx.MaxRefBytes
	groupMaxRefFileBytes   = groupctx.MaxRefFileBytes
	groupDecisionsMaxBytes = groupctx.DecisionsMaxBytes
)

var ansiEscapeRe = groupctx.ANSIEscapeRe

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

func isChromeOrDividerLine(line string) bool {
	return groupctx.IsChromeOrDividerLine(line)
}

func isBarePromptLine(t string) bool {
	return groupctx.IsBarePromptLine(t)
}

func groupFocusPathsWithRanges(wsRoot string, refs []group.FileRef) []string {
	return groupctx.FocusPathsWithRanges(wsRoot, refs)
}

// ExtractPTYReplyDelta extracts and cleans the newly appended assistant output
// between beforeText and afterText, stripping ANSI sequences, echoed trigger
// lines, and terminal box-drawing chrome.
func ExtractPTYReplyDelta(beforeText, afterText, triggerLine string) string {
	return groupctx.ExtractPTYReplyDelta(beforeText, afterText, triggerLine, groupMaxCaptureBytes)
}

// PinnedDecisionsResult captures rendered pinned decisions and injected message seqs.
type PinnedDecisionsResult struct {
	Block    string
	Injected map[int64]bool
}

// RenderPinnedDecisions renders active pinned decisions for g/trigger under pol.
func (d *Dispatcher) RenderPinnedDecisions(g group.Group, trigger group.Message, pol group.GroupPolicy) PinnedDecisionsResult {
	if d == nil || d.engine == nil {
		return PinnedDecisionsResult{}
	}
	res := groupctx.RenderPinnedDecisions(d.engine.Store(), g, trigger, pol)
	return PinnedDecisionsResult{Block: res.Block, Injected: res.Injected}
}

// EnvelopeBuild captures the rendered dispatch envelope along with its
// incremental session-dedup digest hashes.
type EnvelopeBuild struct {
	Envelope      string
	StaticHash    string
	DecisionsHash string
	SummariesHash string
}

func (d *Dispatcher) workspaceRootForMember(paneUID string) string {
	if d == nil || d.svc == nil || d.svc.ws == nil {
		return ""
	}
	return d.svc.ws.WorkspaceRootForPane(paneUID)
}

// BuildContextEnvelope renders the dispatch context envelope using default options.
func (d *Dispatcher) BuildContextEnvelope(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative bool) string {
	res := d.BuildContextEnvelopeDetailed(g, members, self, trigger, disp, isNative, false)
	return res.Envelope
}

// BuildContextEnvelopeWithDigest renders the dispatch envelope and returns static/decisions digests.
func (d *Dispatcher) BuildContextEnvelopeWithDigest(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative bool) (string, string, string) {
	return d.BuildContextEnvelopeWithOptions(g, members, self, trigger, disp, isNative, false)
}

// BuildContextEnvelopeWithOptions renders the dispatch envelope with optional system-prompt static protocol hoisting.
func (d *Dispatcher) BuildContextEnvelopeWithOptions(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative, staticProtocolInSystem bool) (string, string, string) {
	res := d.BuildContextEnvelopeDetailed(g, members, self, trigger, disp, isNative, staticProtocolInSystem)
	return res.Envelope, res.StaticHash, res.DecisionsHash
}

// BuildContextEnvelopeDetailed renders the full dispatch context envelope and
// returns all incremental dedup hashes.
func (d *Dispatcher) BuildContextEnvelopeDetailed(g group.Group, members []group.Member, self group.Member, trigger group.Message, disp group.Dispatch, isNative, staticProtocolInSystem bool) EnvelopeBuild {
	if d == nil || d.engine == nil {
		return EnvelopeBuild{}
	}
	prev, hasPrev := d.SessionDigest(self.ID, self.PaneUID)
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
			StaticHash:    prev.StaticHash,
			DecisionsHash: prev.DecisionsHash,
			SummariesHash: prev.SummariesHash,
		},
		HasPrevDigest: hasPrev,
	})
	return EnvelopeBuild{
		Envelope:      res.Envelope,
		StaticHash:    res.StaticHash,
		DecisionsHash: res.DecisionsHash,
		SummariesHash: res.SummariesHash,
	}
}
