package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/tui/md"
)

type agentPaneState struct {
	scrollOffset  int
	expandedItems map[string]bool
}

// agentView is a cohesive, independently testable sub-view for Agent transcripts
// and tool approvals depending strictly on appport.AgentSessionPort and
// appport.ApprovalPort.
type agentView struct {
	mu         sync.RWMutex
	port       appport.AgentSessionPort
	approvals  appport.ApprovalPort
	cb         viewCallbacks
	onRefresh  func(context.Context) error
	minSeq     uint64
	snapshot   appport.AgentTranscriptSnapshot
	snapshots  map[string]appport.AgentTranscriptSnapshot
	paneStates map[string]*agentPaneState
	mdRenderer *md.Renderer
	lineCount  int
	bodyH      int
	renderW    int
}

func newAgentView(port appport.AgentSessionPort, approvals appport.ApprovalPort, th Theme, cb viewCallbacks, onRefresh func(context.Context) error) *agentView {
	return &agentView{
		port:       port,
		approvals:  approvals,
		cb:         cb,
		onRefresh:  onRefresh,
		snapshots:  make(map[string]appport.AgentTranscriptSnapshot),
		paneStates: make(map[string]*agentPaneState),
		mdRenderer: newClientMDRendererWithTheme(th),
	}
}

func (v *agentView) ensurePaneStateLocked(paneUID string) *agentPaneState {
	if v.paneStates == nil {
		v.paneStates = make(map[string]*agentPaneState)
	}
	if paneUID == "" {
		paneUID = "_default"
	}
	st, ok := v.paneStates[paneUID]
	if !ok {
		st = &agentPaneState{expandedItems: make(map[string]bool)}
		v.paneStates[paneUID] = st
	}
	return st
}

func (v *agentView) refreshAfterMutation(ctx context.Context, target string) error {
	if v.onRefresh != nil {
		return v.onRefresh(ctx)
	}
	_, err := v.RefreshPanes(ctx, []string{target}, target, 0)
	return err
}

// SetTheme updates the markdown renderer to match th.
func (v *agentView) SetTheme(th Theme) {
	v.mu.Lock()
	v.mdRenderer = newClientMDRendererWithTheme(th)
	v.mu.Unlock()
}

// BeginFocus records the minimum refresh sequence eligible to overwrite snapshots.
func (v *agentView) BeginFocus(seq uint64) {
	v.mu.Lock()
	if seq > v.minSeq {
		v.minSeq = seq
	}
	v.mu.Unlock()
}

// SelectPane switches active cached transcript state to paneUID and advances minSeq.
func (v *agentView) SelectPane(paneUID string, seq uint64) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if seq > v.minSeq {
		v.minSeq = seq
	}
	v.snapshot = v.snapshots[paneUID]
	return v.ensurePaneStateLocked(paneUID).scrollOffset
}

// Snapshot returns the latest cached focused AgentTranscriptSnapshot.
func (v *agentView) Snapshot() appport.AgentTranscriptSnapshot {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.snapshot
}

// HasPermissions reports whether the focused agent snapshot has pending approvals.
func (v *agentView) HasPermissions() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.snapshot.Permissions) > 0
}

// ScrollOffset returns the saved scroll offset for paneUID.
func (v *agentView) ScrollOffset(paneUID string) int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	key := paneUID
	if key == "" {
		key = "_default"
	}
	if st := v.paneStates[key]; st != nil {
		return st.scrollOffset
	}
	return 0
}

// SetScroll sets the scroll offset for paneUID.
func (v *agentView) SetScroll(paneUID string, offset int) int {
	if offset < 0 {
		offset = 0
	}
	v.mu.Lock()
	st := v.ensurePaneStateLocked(paneUID)
	st.scrollOffset = offset
	v.mu.Unlock()
	return offset
}

// ScrollDelta adjusts scroll offset for paneUID within rendered bounds.
func (v *agentView) ScrollDelta(paneUID string, delta int) int {
	v.mu.Lock()
	st := v.ensurePaneStateLocked(paneUID)
	next := st.scrollOffset + delta
	if next < 0 {
		next = 0
	}
	limit := v.lineCount
	if limit == 0 {
		limit = len(v.snapshot.Items)
	}
	maxScroll := max(0, limit-max(1, v.bodyH))
	if next > maxScroll {
		next = maxScroll
	}
	st.scrollOffset = next
	v.mu.Unlock()
	return next
}

// RefreshPanes loads snapshots for visible agent panes via appport.AgentSessionPort.
func (v *agentView) RefreshPanes(ctx context.Context, targets []string, focusedPaneUID string, seq uint64) (discoveredPaneUID string, transientErr error) {
	if v.port == nil {
		return "", nil
	}
	if len(targets) == 0 {
		target := focusedPaneUID
		if target == "" {
			target = "agent"
		}
		targets = []string{target}
	}
	for _, target := range targets {
		agSnap, err := v.port.AgentSnapshot(ctx, target)
		if err != nil {
			if transientErr == nil && isTransientRPCError(err) {
				transientErr = err
			}
			continue
		}
		v.mu.Lock()
		if seq != 0 && seq < v.minSeq {
			v.mu.Unlock()
			return discoveredPaneUID, nil
		}
		if agSnap.PaneUID != "" {
			v.snapshots[agSnap.PaneUID] = agSnap
		}
		if target == focusedPaneUID || focusedPaneUID == "" || target == "agent" {
			v.snapshot = agSnap
			if agSnap.PaneUID != "" && focusedPaneUID == "" {
				discoveredPaneUID = agSnap.PaneUID
			}
			if len(agSnap.Items) == 0 {
				paneKey := focusedPaneUID
				if paneKey == "" {
					paneKey = agSnap.PaneUID
				}
				v.ensurePaneStateLocked(paneKey).scrollOffset = 0
			}
		}
		v.mu.Unlock()
		v.cb.invalidateSearch(ViewAgent)
	}
	return discoveredPaneUID, transientErr
}

// Cancel cancels the active turn on the target Agent pane.
func (v *agentView) Cancel(ctx context.Context, target string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	if target == "" {
		target = "agent"
	}
	if _, err := v.port.CancelAgent(ctx, target); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Cancel requested")
	return v.refreshAfterMutation(ctx, target)
}

// SubmitDraft sends or queues draft text to the target Agent pane.
func (v *agentView) SubmitDraft(ctx context.Context, target, draft string) (queued bool, err error) {
	draft = strings.TrimSpace(draft)
	if draft == "" {
		return false, nil
	}
	if v.port == nil {
		return false, appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	if target == "" {
		target = "agent"
	}
	v.mu.RLock()
	turnActive := v.snapshot.TurnActive
	v.mu.RUnlock()

	if turnActive {
		_, err = v.port.QueuePrompt(ctx, target, draft, false)
	} else {
		err = v.port.SendPrompt(ctx, appport.PromptRequest{
			Target: target,
			Prompt: draft,
		})
	}
	if err != nil {
		v.cb.err(err)
		return false, err
	}
	v.cb.clearErr()
	if turnActive {
		v.cb.persistentNotice("Steer prompt queued")
	} else {
		v.cb.persistentNotice("Prompt sent")
	}
	return turnActive, nil
}

// CycleMode cycles auto -> plan -> ask -> bypass on the target Agent pane.
func (v *agentView) CycleMode(ctx context.Context, target string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	if target == "" {
		target = "agent"
	}
	v.mu.RLock()
	cur := v.snapshot.Mode
	v.mu.RUnlock()
	next := map[string]string{
		"auto":   "plan",
		"plan":   "ask",
		"ask":    "bypass",
		"bypass": "auto",
	}[cur]
	if next == "" {
		next = "auto"
	}
	res, err := v.port.SetAgentMode(ctx, target, next)
	if err != nil {
		v.cb.err(err)
		return err
	}
	if res.Mode != "" {
		next = res.Mode
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Mode: " + next)
	return v.refreshAfterMutation(ctx, target)
}

// SetModel applies a provider/model spec on the target Agent pane.
func (v *agentView) SetModel(ctx context.Context, target, spec string) error {
	if v.port == nil || strings.TrimSpace(spec) == "" {
		return nil
	}
	prov, mod := "", strings.TrimSpace(spec)
	if p, m, ok := strings.Cut(mod, "/"); ok {
		prov, mod = strings.TrimSpace(p), strings.TrimSpace(m)
	}
	return v.SetProviderModel(ctx, target, prov, mod)
}

// SetProviderModel applies explicit provider and model IDs on target.
func (v *agentView) SetProviderModel(ctx context.Context, target, prov, mod string) error {
	if v.port == nil {
		return nil
	}
	res, err := v.port.SetAgentModel(ctx, target, prov, mod)
	if err != nil {
		v.cb.err(err)
		return err
	}
	shown := res.Model
	if shown == "" {
		shown = mod
	}
	v.cb.notice("Model: " + shown)
	return v.refreshAfterMutation(ctx, target)
}

// ResumeSession resumes a saved agent session ID on target.
func (v *agentView) ResumeSession(ctx context.Context, target, sessionID string) error {
	if v.port == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	res, err := v.port.ResumeAgentSession(ctx, target, sessionID)
	if err != nil {
		v.cb.err(err)
		return err
	}
	msg := res.Message
	if msg == "" {
		msg = "Resumed session " + sessionID
	}
	v.cb.notice(msg)
	return v.refreshAfterMutation(ctx, target)
}

// OpenResumeSessionPrompt lists saved sessions and requests a modal prompt.
func (v *agentView) OpenResumeSessionPrompt(ctx context.Context, target string) {
	if v.port == nil {
		return
	}
	sessions, err := v.port.ListAgentSessions(ctx, target)
	if err != nil {
		v.cb.err(err)
		return
	}
	lines := make([]string, 0, len(sessions))
	for _, s := range sessions {
		lines = append(lines, fmt.Sprintf("%s · %s (%d msgs)", s.ID, s.Title, s.MessageCount))
	}
	if len(lines) == 0 {
		lines = []string{"(no saved sessions)"}
	}
	v.cb.prompt("resume_session", "Resume Session ID", promptBinding{lines: lines})
}

// OpenRewindPointsPrompt lists checkpoints and requests a modal prompt.
func (v *agentView) OpenRewindPointsPrompt(ctx context.Context, target string) {
	if v.port == nil {
		return
	}
	pts, err := v.port.ListRewindPoints(ctx, target)
	if err != nil {
		v.cb.err(err)
		return
	}
	lines := make([]string, 0, len(pts))
	for _, pt := range pts {
		lines = append(lines, fmt.Sprintf("%s · %d files · %s", pt.ID, pt.FilesCount, oneLinePreview(pt.Prompt, 42)))
	}
	if len(lines) == 0 {
		lines = []string{"(no rewind points)"}
	}
	v.cb.prompt("rewind_checkpoint", "Rewind Checkpoint ID (blank = latest)", promptBinding{lines: lines})
}

// ShowCapabilities fetches backend capabilities and shows them as a notice.
func (v *agentView) ShowCapabilities(ctx context.Context, target string) {
	if v.port == nil {
		return
	}
	caps, err := v.port.AgentCapabilities(ctx, target)
	if err != nil {
		v.cb.err(err)
		return
	}
	v.cb.notice(fmt.Sprintf("%s (%s) resume=%v rewind=%v compact=%v goal=%v loop=%v",
		caps.Name, caps.Kind, caps.SupportsResume, caps.SupportsRewind, caps.SupportsCompact, caps.SupportsGoal, caps.SupportsLoop))
}

// Compact triggers conversation compaction on target.
func (v *agentView) Compact(ctx context.Context, target, focus string) (string, error) {
	if v.port == nil {
		return "", appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	if target == "" {
		target = "agent"
	}
	res, err := v.port.CompactAgent(ctx, target, focus)
	if err != nil {
		v.cb.err(err)
		return "", err
	}
	v.cb.clearErr()
	v.cb.persistentNotice(res.Message)
	_ = v.refreshAfterMutation(ctx, target)
	return res.Message, nil
}

// Rewind triggers checkpoint rewind on target.
func (v *agentView) Rewind(ctx context.Context, target, checkpointID string) (string, error) {
	if v.port == nil {
		return "", appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	if target == "" {
		target = "agent"
	}
	res, err := v.port.RewindAgent(ctx, target, checkpointID)
	if err != nil {
		v.cb.err(err)
		return "", err
	}
	v.cb.clearErr()
	v.cb.persistentNotice(res.Message)
	_ = v.refreshAfterMutation(ctx, target)
	return res.Message, nil
}

// Clear clears the conversation on target and resets scroll offset.
func (v *agentView) Clear(ctx context.Context, target string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	reqTarget := target
	if reqTarget == "" {
		reqTarget = "agent"
	}
	if _, err := v.port.ClearAgent(ctx, reqTarget); err != nil {
		v.cb.err(err)
		return err
	}
	v.SetScroll(target, 0)
	v.cb.clearErr()
	v.cb.persistentNotice("Conversation cleared")
	return v.refreshAfterMutation(ctx, reqTarget)
}

// ToggleLatestBlock expands or collapses the most recent thinking/tool block.
func (v *agentView) ToggleLatestBlock(paneUID string) bool {
	v.mu.Lock()
	st := v.ensurePaneStateLocked(paneUID)
	toggled := false
	for i := len(v.snapshot.Items) - 1; i >= 0; i-- {
		it := v.snapshot.Items[i]
		if it.Kind == "thinking" || it.Kind == "tool" {
			key := it.ID
			if key == "" {
				key = fmt.Sprintf("idx:%d", i)
			}
			st.expandedItems[key] = !st.expandedItems[key]
			toggled = true
			break
		}
	}
	v.mu.Unlock()
	if toggled {
		v.cb.invalidateSearch(ViewAgent)
	}
	return toggled
}

// ResolveTopPermission resolves the first pending permission on the focused agent pane.
func (v *agentView) ResolveTopPermission(ctx context.Context, target, clientID, decision string) (appport.ApprovalResult, error) {
	if v.approvals == nil {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeUnavailable, "approval port unavailable")
	}
	v.mu.RLock()
	var permID string
	if len(v.snapshot.Permissions) > 0 {
		permID = v.snapshot.Permissions[0].ID
	}
	v.mu.RUnlock()
	if permID == "" {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeNotFound, "no pending permission")
	}
	res, err := v.approvals.ResolvePermission(ctx, appport.ApprovalDecision{
		Target:       target,
		PermissionID: permID,
		Decision:     decision,
		ClientID:     clientID,
	})
	if err != nil {
		if appport.IsCode(err, appport.CodeAlreadyResolved) {
			v.cb.clearErr()
			v.cb.persistentNotice("Already resolved by " + res.ResolvedBy)
			_ = v.refreshAfterMutation(ctx, target)
			return res, err
		}
		v.cb.err(err)
		return res, err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Permission " + decision)
	_ = v.refreshAfterMutation(ctx, target)
	return res, nil
}
