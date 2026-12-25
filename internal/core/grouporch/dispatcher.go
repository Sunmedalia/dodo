package grouporch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/group"
	"dodo/internal/terminal"
)

const (
	groupPendingCtxTTL   = 2 * time.Minute
	groupHookGraceWindow = 250 * time.Millisecond
	groupInlineCtxLimit  = 4096
	groupMaxCaptureBytes = 16 * 1024
	groupMemberQueueCap  = 32
)

type ownedGroupTurn struct {
	cancel   context.CancelFunc
	groupID  string
	memberID string
	root     int64
}

type groupDispatchJob struct {
	ctx      context.Context
	g        group.Group
	trigger  group.Message
	dispatch group.Dispatch
	done     chan struct{}
}

type pendingCtxEntry struct {
	dispatchID, sessionID, turnID string
	text, preview, activity       string
	markedReply                   bool
	createdAt                     time.Time
}

// SessionDigest tracks incremental context hashes already delivered to a live member session.
type SessionDigest struct {
	GroupID       string
	PaneUID       string
	StaticHash    string
	DecisionsHash string
	SummariesHash string
}

type groupMemberWorker struct {
	ch   chan groupDispatchJob
	once sync.Once
}

// Dispatcher implements group.Runtime, managing per-pane queues, bounded parallel
// dispatch execution, hook stop signals, terminal bindings, session digests,
// round summaries, auto-compaction, and active council pipelines.
type Dispatcher struct {
	svc    *Service
	engine *group.Engine

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu               sync.Mutex
	stopped          bool
	workers          map[string]*groupMemberWorker
	running          map[string]int
	slotsChanged     chan struct{}
	pendingCtx       map[string]pendingCtxEntry // paneUID -> context to inject on next turn-start hook
	activeCancels    map[string]ownedGroupTurn
	councils         map[string]ownedCouncil
	hookStopSignals  map[string]chan string // dispatchID -> Stop message ("" if empty)
	terminals        map[string]TerminalBinding
	sessions         map[string]SessionDigest
	groupSessionGen  map[string]uint64
	memberSessionGen map[string]uint64
	paneSessionGen   map[string]uint64
	summarizing      map[string]bool
	autoCompact      map[string]*memberAutoCompactState
	reopening        map[string]bool
	closedPanes      []string
	closedWake       chan struct{}
}

func newDispatcher(s *Service) *Dispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &Dispatcher{
		svc:              s,
		ctx:              ctx,
		cancel:           cancel,
		workers:          map[string]*groupMemberWorker{},
		running:          map[string]int{},
		slotsChanged:     make(chan struct{}),
		pendingCtx:       map[string]pendingCtxEntry{},
		activeCancels:    map[string]ownedGroupTurn{},
		councils:         map[string]ownedCouncil{},
		hookStopSignals:  map[string]chan string{},
		terminals:        map[string]TerminalBinding{},
		sessions:         map[string]SessionDigest{},
		groupSessionGen:  map[string]uint64{},
		memberSessionGen: map[string]uint64{},
		paneSessionGen:   map[string]uint64{},
		summarizing:      map[string]bool{},
		autoCompact:      map[string]*memberAutoCompactState{},
		reopening:        map[string]bool{},
		closedWake:       make(chan struct{}, 1),
	}
}

func (d *Dispatcher) start() {
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.watchClosedPanes()
	}()
}

func (d *Dispatcher) stop() {
	d.cancel()
	d.mu.Lock()
	d.stopped = true
	for id, turn := range d.activeCancels {
		turn.cancel()
		delete(d.activeCancels, id)
	}
	for id, c := range d.councils {
		c.cancel()
		delete(d.councils, id)
	}
	d.mu.Unlock()
	d.wg.Wait()
}

// RegisterHookStopSignalForTest installs a hook-stop channel for dispatchID in tests.
func (d *Dispatcher) RegisterHookStopSignalForTest(dispatchID string, ch chan string) {
	if d == nil || dispatchID == "" {
		return
	}
	d.mu.Lock()
	if ch == nil {
		delete(d.hookStopSignals, dispatchID)
	} else {
		d.hookStopSignals[dispatchID] = ch
	}
	d.mu.Unlock()
}

func (d *Dispatcher) enqueuePaneClosed(paneUID string) {
	if paneUID == "" {
		return
	}
	d.mu.Lock()
	d.closedPanes = append(d.closedPanes, paneUID)
	d.mu.Unlock()
	select {
	case d.closedWake <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) watchClosedPanes() {
	for {
		var uid string
		d.mu.Lock()
		if len(d.closedPanes) > 0 {
			uid = d.closedPanes[0]
			d.closedPanes[0] = ""
			d.closedPanes = d.closedPanes[1:]
		}
		d.mu.Unlock()
		if uid != "" {
			if d.ctx.Err() != nil {
				return
			}
			d.handlePaneClosed(uid)
			continue
		}
		select {
		case <-d.ctx.Done():
			return
		case <-d.closedWake:
		}
	}
}

// NotifyPaneClosed informs the group dispatcher that paneUID has closed.
func (s *Service) NotifyPaneClosed(paneUID string) {
	if s == nil || paneUID == "" {
		return
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	if d != nil {
		d.enqueuePaneClosed(paneUID)
	}
}

func (d *Dispatcher) handlePaneClosed(paneUID string) {
	if d.engine == nil {
		return
	}
	d.mu.Lock()
	d.paneSessionGen[paneUID]++
	for id, b := range d.terminals {
		if b.UID == paneUID {
			delete(d.terminals, id)
			delete(d.sessions, id)
			delete(d.autoCompact, id)
		}
	}
	for id, s := range d.sessions {
		if s.PaneUID == paneUID {
			delete(d.sessions, id)
		}
	}
	for id, st := range d.autoCompact {
		if st.paneUID == paneUID {
			delete(d.autoCompact, id)
		}
	}
	d.mu.Unlock()
	// A closed pane can belong to several groups, with multiple queued turns.
	members, err := d.engine.Store().FindMembersByPaneUID(paneUID)
	if err != nil {
		return
	}
	for _, mem := range members {
		if stopped, err := d.engine.DetachMemberPaneByID(mem.GroupID, mem.ID, paneUID); err == nil && stopped.Member.ID != "" {
			d.stopOwned(stopped)
			d.svc.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "offline", mem.AgentID)
		}
	}
	if d.svc != nil && d.svc.rt != nil {
		d.svc.rt.EmitChange()
	}
}

// OnGroupEvent implements group.Runtime.
func (d *Dispatcher) OnGroupEvent(evType, groupID, alias, detail, text string) {
	d.svc.publishGroupEvent(evType, groupID, alias, detail, text)
	if evType == "group.dispatch" {
		d.onDispatchEventForRoundSummary(groupID, detail, text)
		d.onDispatchEventForAutoCompact(groupID, detail)
	}
}

// EnqueueDispatches implements group.Runtime.
func (d *Dispatcher) EnqueueDispatches(g group.Group, trigger group.Message, dispatches []group.Dispatch) {
	if len(dispatches) == 0 {
		return
	}
	// Register deadlines before any per-pane, sequential or concurrency wait.
	root, err := d.engine.Store().GetMessageByRef(g.ID, fmt.Sprint(trigger.RoundSeq))
	if err != nil {
		for _, disp := range dispatches {
			_, _, _ = d.engine.MarkDispatchStatus(disp.ID, group.DispatchFailed, err.Error())
		}
		return
	}
	deadline := root.CreatedAt.Add(time.Duration(g.Policy.RoundTimeoutSec) * time.Second)
	jobs := make([]groupDispatchJob, 0, len(dispatches))
	for _, disp := range dispatches {
		ctx, cancel := context.WithDeadline(d.ctx, deadline)
		d.mu.Lock()
		if d.stopped || d.ctx.Err() != nil {
			d.mu.Unlock()
			cancel()
			_, _, _ = d.engine.MarkDispatchStatus(disp.ID, group.DispatchCancelled, "group dispatcher shutting down")
			continue
		}
		d.activeCancels[disp.ID] = ownedGroupTurn{cancel: cancel, groupID: g.ID, memberID: disp.MemberID, root: trigger.RoundSeq}
		d.mu.Unlock()
		context.AfterFunc(ctx, func() {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				_, _, _ = d.engine.MarkDispatchStatus(disp.ID, group.DispatchTimeout, "round deadline reached")
				d.cancelDispatch(disp.ID)
			}
		})
		jobs = append(jobs, groupDispatchJob{g: g, trigger: trigger, dispatch: disp, ctx: ctx})
	}
	if len(jobs) == 0 {
		return
	}
	if g.Policy.DispatchMode == group.DispatchModeSequential && trigger.Intent != group.IntentAny && len(jobs) > 1 {
		d.mu.Lock()
		if d.stopped || d.ctx.Err() != nil {
			d.mu.Unlock()
			for _, job := range jobs {
				_, _, _ = d.engine.MarkDispatchStatus(job.dispatch.ID, group.DispatchCancelled, "group dispatcher shutting down")
				d.cancelDispatch(job.dispatch.ID)
			}
			return
		}
		d.wg.Add(1)
		d.mu.Unlock()
		go func() {
			defer d.wg.Done()
			for _, job := range jobs {
				if d.ctx.Err() != nil {
					return
				}
				if job.ctx.Err() != nil {
					continue
				}
				job.done = make(chan struct{})
				d.enqueueOne(job)
				select {
				case <-job.done:
				case <-job.ctx.Done():
				case <-d.ctx.Done():
					return
				}
			}
		}()
		return
	}
	for _, job := range jobs {
		d.enqueueOne(job)
	}
}

func (d *Dispatcher) enqueueOne(job groupDispatchJob) {
	d.mu.Lock()
	if d.stopped || d.ctx.Err() != nil {
		d.mu.Unlock()
		_, _, _ = d.engine.MarkDispatchStatus(job.dispatch.ID, group.DispatchCancelled, "group dispatcher shutting down")
		d.cancelDispatch(job.dispatch.ID)
		if job.done != nil {
			close(job.done)
		}
		return
	}
	w, ok := d.workers[job.dispatch.PaneUID]
	if !ok {
		w = &groupMemberWorker{ch: make(chan groupDispatchJob, groupMemberQueueCap)}
		d.workers[job.dispatch.PaneUID] = w
	}
	startWorker := false
	w.once.Do(func() {
		d.wg.Add(1)
		startWorker = true
	})
	d.mu.Unlock()

	if startWorker {
		go func() {
			defer d.wg.Done()
			for {
				select {
				case <-d.ctx.Done():
					return
				case j := <-w.ch:
					d.runJob(j)
					if j.done != nil {
						close(j.done)
					}
				}
			}
		}()
	}

	select {
	case w.ch <- job:
	default:
		_, _, _ = d.engine.MarkDispatchStatus(job.dispatch.ID, group.DispatchFailed, "member queue full")
		d.cancelDispatch(job.dispatch.ID)
		if job.done != nil {
			close(job.done)
		}
	}
}

// ClearGroupSessions invalidates all cached session digests belonging to groupID.
func (d *Dispatcher) ClearGroupSessions(groupID string) {
	d.mu.Lock()
	d.groupSessionGen[groupID]++
	for id, s := range d.sessions {
		if s.GroupID == groupID {
			delete(d.sessions, id)
		}
	}
	d.mu.Unlock()
}

func (d *Dispatcher) clearGroupAutoCompact(groupID string) {
	d.mu.Lock()
	for id, st := range d.autoCompact {
		if st.groupID == groupID {
			delete(d.autoCompact, id)
		}
	}
	d.mu.Unlock()
}

// ClearMemberSession invalidates the cached session digest for memberID.
func (d *Dispatcher) ClearMemberSession(memberID string) {
	d.mu.Lock()
	d.memberSessionGen[memberID]++
	delete(d.sessions, memberID)
	d.mu.Unlock()
}

// ClearPaneSessions invalidates cached session digests for paneUID and resets auto-compact round counters.
func (d *Dispatcher) ClearPaneSessions(paneUID string) {
	if paneUID == "" {
		return
	}
	d.mu.Lock()
	d.paneSessionGen[paneUID]++
	for id, s := range d.sessions {
		if s.PaneUID == paneUID {
			delete(d.sessions, id)
		}
	}
	for _, st := range d.autoCompact {
		if st.paneUID == paneUID {
			st.roundsSinceCompact = 0
		}
	}
	d.mu.Unlock()
}

// ClearPaneSessionDigest invalidates cached session digests associated with paneUID.
func (s *Service) ClearPaneSessionDigest(paneUID string) {
	if s == nil || paneUID == "" {
		return
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	if d != nil {
		d.ClearPaneSessions(paneUID)
	}
}

// ClearMemberSessionDigest invalidates the cached session digest for memberID.
func (s *Service) ClearMemberSessionDigest(memberID string) {
	if s == nil || memberID == "" {
		return
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	if d != nil {
		d.ClearMemberSession(memberID)
	}
}

// SessionDigest returns the cached session digest for (memberID, paneUID) if valid.
func (d *Dispatcher) SessionDigest(memberID, paneUID string) (SessionDigest, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.sessions[memberID]
	if !ok || paneUID == "" || s.PaneUID != paneUID {
		return SessionDigest{}, false
	}
	return s, true
}

func (d *Dispatcher) sessionGeneration(groupID, memberID, paneUID string) (uint64, uint64, uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.groupSessionGen[groupID], d.memberSessionGen[memberID], d.paneSessionGen[paneUID]
}

// RecordSettledSession stores static and decisions digests for a settled member session.
func (d *Dispatcher) RecordSettledSession(groupID, memberID, paneUID, staticHash, decisionsHash string) {
	d.RecordSettledSessionWithSummaries(groupID, memberID, paneUID, staticHash, decisionsHash, "")
}

// RecordSettledSessionWithSummaries stores static, decisions, and summaries digests for a settled member session.
func (d *Dispatcher) RecordSettledSessionWithSummaries(groupID, memberID, paneUID, staticHash, decisionsHash, summariesHash string) {
	if memberID == "" || paneUID == "" || (staticHash == "" && decisionsHash == "" && summariesHash == "") {
		return
	}
	d.mu.Lock()
	d.sessions[memberID] = SessionDigest{
		GroupID:       groupID,
		PaneUID:       paneUID,
		StaticHash:    staticHash,
		DecisionsHash: decisionsHash,
		SummariesHash: summariesHash,
	}
	d.mu.Unlock()
}

func (d *Dispatcher) recordSettledSessionIfUnchanged(groupID, memberID, paneUID, staticHash, decisionsHash, summariesHash string, gGen, mGen, pGen uint64) {
	if memberID == "" || paneUID == "" || (staticHash == "" && decisionsHash == "" && summariesHash == "") {
		return
	}
	d.mu.Lock()
	if d.groupSessionGen[groupID] == gGen && d.memberSessionGen[memberID] == mGen && d.paneSessionGen[paneUID] == pGen {
		d.sessions[memberID] = SessionDigest{
			GroupID:       groupID,
			PaneUID:       paneUID,
			StaticHash:    staticHash,
			DecisionsHash: decisionsHash,
			SummariesHash: summariesHash,
		}
	}
	d.mu.Unlock()
}

func groupDigestHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// CancelOwnedDispatches implements group.Runtime. It cancels and interrupts
// ONLY the exact dispatches passed in (used by /any winner lock).
func (d *Dispatcher) CancelOwnedDispatches(dispatches []group.Dispatch, wasWorking map[string]bool) {
	d.cancelOwnedDispatches(dispatches, wasWorking)
}

func (d *Dispatcher) cancelOwnedDispatches(dispatches []group.Dispatch, wasWorking map[string]bool) {
	var interrupt []*terminal.Session
	for _, disp := range dispatches {
		if wasWorking[disp.ID] && disp.PaneUID != "" {
			d.mu.Lock()
			if b, ok := d.terminals[disp.MemberID]; ok && b.UID == disp.PaneUID && b.Session != nil {
				interrupt = append(interrupt, b.Session)
				if !b.groupSubmit.IsZero() && b.Session.LastSubmitAt().Equal(b.groupSubmit) {
					b.deferredAckSubmit = b.groupSubmit
					b.deferredAckAfter = time.Now()
					d.terminals[disp.MemberID] = b
				}
			}
			d.mu.Unlock()
		}
		d.cancelDispatch(disp.ID)
	}
	for _, sess := range interrupt {
		sess.SendEscape()
	}
}

// A native tool can post before the model stops. Keep the reply, but also
// cancel any still-owned invocation matching this exact stop scope.
func (d *Dispatcher) stopOwned(scope group.StopResult) []group.Dispatch {
	stopped := scope.Dispatches
	d.cancelOwnedDispatches(stopped, scope.WasWorking)
	var ids []string
	d.mu.Lock()
	for id, turn := range d.activeCancels {
		if turn.groupID == scope.GroupID && (scope.Root == 0 || scope.Root == turn.root) && (scope.Member.ID == "" || scope.Member.ID == turn.memberID) {
			ids = append(ids, id)
		}
	}
	if scope.Member.ID == "" {
		for code, c := range d.councils {
			if c.groupID == scope.GroupID && (scope.Root == 0 || scope.Root == c.root) {
				c.cancel()
				delete(d.councils, code)
			}
		}
	}
	d.mu.Unlock()
	for _, id := range ids {
		if cur, err := d.engine.Store().GetDispatch(id); err == nil && (cur.Status == group.DispatchReplied || cur.Status == group.DispatchSkipped) {
			d.cancelDispatch(id)
			stopped = append(stopped, cur)
		}
	}
	return stopped
}

func (d *Dispatcher) cancelDispatch(dispatchID string) {
	d.mu.Lock()
	if turn, ok := d.activeCancels[dispatchID]; ok {
		turn.cancel()
		delete(d.activeCancels, dispatchID)
	}
	for uid, entry := range d.pendingCtx {
		if entry.dispatchID == dispatchID {
			delete(d.pendingCtx, uid)
		}
	}
	delete(d.hookStopSignals, dispatchID)
	d.mu.Unlock()
}

// Explicit replies end external capture. Native workers hold their lane
// until sendTurn completes, even if a GroupPost tool has already replied.
func (d *Dispatcher) replyReceived(id string) {
	d.mu.Lock()
	_, external := d.hookStopSignals[id]
	d.mu.Unlock()
	if external {
		d.cancelDispatch(id)
	}
}

// SetPendingGroupContext registers pending group context text to inject on the next hook turn start.
func (d *Dispatcher) SetPendingGroupContext(uid, id, text string) {
	d.SetPendingGroupContextEntry(uid, id, text, false)
}

// SetPendingGroupContextEntry registers a pending group context entry with marked-reply correlation mode.
func (d *Dispatcher) SetPendingGroupContextEntry(uid, id, text string, markedReply bool) {
	d.mu.Lock()
	d.pendingCtx[uid] = pendingCtxEntry{text: text, dispatchID: id, markedReply: markedReply, createdAt: time.Now()}
	d.mu.Unlock()
}

func hookField(payload map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := payload[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// TakePendingGroupContext consumes pending context bound to uid when the hook prompt matches our dispatch token.
func (s *Service) TakePendingGroupContext(uid string, req HookRequest) string {
	if s == nil {
		return ""
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pendingCtx[uid]
	if !ok || entry.text == "" || time.Since(entry.createdAt) > groupPendingCtxTTL {
		return ""
	}
	prompt := hookField(req.Payload, "prompt", "lastUserInput", "user_prompt", "input")
	if prompt == "" {
		prompt = req.Message
	}
	if !strings.Contains(prompt, "dispatch "+entry.dispatchID+"]") {
		return ""
	}
	text := entry.text
	entry.text = ""
	entry.sessionID = req.SessionID
	entry.turnID = hookField(req.Payload, "turn_id", "turnId", "turn-id")
	d.pendingCtx[uid] = entry
	return text
}

// NotifyGroupHookStop delivers an external CLI Stop hook message to the active
// dispatch watcher when correlated by dispatch token, turn ID, or marked envelope.
func (s *Service) NotifyGroupHookStop(uid, message string, payload map[string]any) {
	if s == nil {
		return
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pendingCtx[uid]
	if !ok {
		return
	}
	session := hookField(payload, "session_id", "sessionId", "conversationId", "thread_id", "thread-id")
	turn := hookField(payload, "turn_id", "turnId", "turn-id")
	if session != "" && entry.sessionID != "" && session != entry.sessionID {
		return
	}
	if message == "" || (entry.markedReply && !hasMarkedGroupOutcome(entry.dispatchID, "", message)) {
		if final := hookField(payload, "last_assistant_message", "last-assistant-message", "assistant_message", "assistantMessage", "prompt_response", "response", "final_response", "finalResponse"); final != "" {
			message = final
		}
	}
	if entry.markedReply && !hasMarkedGroupOutcome(entry.dispatchID, "", message) {
		return
	}
	correlated := hookField(payload, "dispatch_id", "dispatchId") == entry.dispatchID ||
		(turn != "" && turn == entry.turnID && session == entry.sessionID) ||
		entry.markedReply
	if !correlated {
		return
	}
	select {
	case d.hookStopSignals[entry.dispatchID] <- message:
	default:
	}
}
