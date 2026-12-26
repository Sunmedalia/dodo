package review

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) refreshCmd(wsID int) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	m.loadSeq++
	seq := m.loadSeq
	m.loading = true
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := port.ListReviewFiles(ctx, wsID)
		return reviewListLoadedMsg{
			paneUID:  paneUID,
			wsID:     wsID,
			seq:      seq,
			snapshot: snap,
			err:      err,
		}
	}
}

func (m *Model) decideFileCmd(action string, ctx pane.Context) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	if m.snapshot.Reloading {
		m.setBanner(kit.ToneWarning, "Review is reloading after checkout change — wait or press Ctrl+R", false, ctx)
		return nil
	}
	f, ok := m.SelectedFile()
	if !ok {
		return nil
	}
	decKey := fmt.Sprintf("%s#%d", f.Path, f.Revision)
	if m.decisionInFlight == decKey {
		return nil
	}
	m.decisionInFlight = decKey
	wsID := m.effectiveWorkspaceID(ctx)
	if wsID <= 0 {
		wsID = m.snapshot.WorkspaceID
	}
	dec := appport.ReviewDecision{
		WorkspaceID:      wsID,
		Path:             f.Path,
		Action:           action,
		ExpectedRevision: f.Revision,
		ExpectedHash:     f.ContentHash,
	}
	paneUID := m.paneUID
	relPath := displayPath(f)
	rev := f.Revision
	port := m.port
	return func(cmdCtx context.Context) runtime.Msg {
		if cmdCtx == nil {
			cmdCtx = context.Background()
		}
		res, err := port.DecideReviewFile(cmdCtx, dec)
		return reviewDecisionDoneMsg{
			paneUID:  paneUID,
			wsID:     wsID,
			path:     dec.Path,
			relPath:  relPath,
			revision: rev,
			hunkIdx:  -1,
			action:   action,
			result:   res,
			err:      err,
		}
	}
}

func (m *Model) decideHunkCmd(action string, ctx pane.Context) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	if m.snapshot.Reloading {
		m.setBanner(kit.ToneWarning, "Review is reloading after checkout change — wait or press Ctrl+R", false, ctx)
		return nil
	}
	f, ok := m.SelectedFile()
	if !ok {
		return nil
	}
	hunkIdx := m.diffView.CurrentHunk()
	if hunkIdx < 0 {
		if action != "undo_accept" {
			return nil
		}
		hunkIdx = 0
	}
	decKey := fmt.Sprintf("%s#%d", f.Path, f.Revision)
	if m.decisionInFlight == decKey {
		return nil
	}
	m.decisionInFlight = decKey
	wsID := m.effectiveWorkspaceID(ctx)
	if wsID <= 0 {
		wsID = m.snapshot.WorkspaceID
	}
	dec := appport.ReviewHunkDecision{
		WorkspaceID:      wsID,
		Path:             f.Path,
		HunkIndex:        hunkIdx,
		Action:           action,
		ExpectedRevision: f.Revision,
		ExpectedHash:     f.ContentHash,
	}
	paneUID := m.paneUID
	relPath := displayPath(f)
	rev := f.Revision
	port := m.port
	return func(cmdCtx context.Context) runtime.Msg {
		if cmdCtx == nil {
			cmdCtx = context.Background()
		}
		res, err := port.DecideReviewHunk(cmdCtx, dec)
		return reviewDecisionDoneMsg{
			paneUID:  paneUID,
			wsID:     wsID,
			path:     dec.Path,
			relPath:  relPath,
			revision: rev,
			hunkIdx:  hunkIdx,
			action:   action,
			result:   res,
			err:      err,
		}
	}
}

func (m *Model) expandContextCmd(ctx pane.Context) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	f, ok := m.SelectedFile()
	if !ok {
		return nil
	}
	hunkIdx := m.diffView.CurrentHunk()
	if hunkIdx < 0 {
		if len(f.Hunks) == 0 && m.diffView.HunkCount() == 0 {
			return nil
		}
		hunkIdx = 0
	}
	key := expandKey(f.Path, f.Revision, hunkIdx)
	if m.expandingKey == key {
		return nil
	}
	existing := m.expanded[key]
	if existing.HasAbove && existing.RemainingAbove == 0 && existing.HasBelow && existing.RemainingBelow == 0 {
		m.setBanner(kit.ToneInfo, "No additional context lines remaining", false, ctx)
		return nil
	}
	wsID := m.effectiveWorkspaceID(ctx)
	if wsID <= 0 {
		wsID = m.snapshot.WorkspaceID
	}
	dir := "both"
	offset := max(len(existing.Above), len(existing.Below))
	if existing.HasAbove && existing.RemainingAbove == 0 && (!existing.HasBelow || existing.RemainingBelow > 0) {
		dir = "down"
		offset = len(existing.Below)
	} else if existing.HasBelow && existing.RemainingBelow == 0 && (!existing.HasAbove || existing.RemainingAbove > 0) {
		dir = "up"
		offset = len(existing.Above)
	} else if len(existing.Above) != len(existing.Below) {
		// Expand the shorter side first so asymmetric offsets never skip lines.
		if len(existing.Above) < len(existing.Below) {
			dir = "up"
			offset = len(existing.Above)
		} else {
			dir = "down"
			offset = len(existing.Below)
		}
	}

	m.expandingKey = key
	req := appport.ReviewContextRequest{
		WorkspaceID: wsID,
		Path:        f.Path,
		HunkIndex:   hunkIdx,
		Direction:   dir,
		Lines:       defaultExpandLines,
		Offset:      offset,
	}
	paneUID := m.paneUID
	rev := f.Revision
	port := m.port
	return func(cmdCtx context.Context) runtime.Msg {
		if cmdCtx == nil {
			cmdCtx = context.Background()
		}
		res, err := port.ExpandReviewContext(cmdCtx, req)
		return reviewContextExpandedMsg{
			paneUID: paneUID,
			wsID:    wsID,
			path:    req.Path,
			rev:     rev,
			hunkIdx: hunkIdx,
			dir:     dir,
			res:     res,
			err:     err,
		}
	}
}

func (m *Model) handleListLoaded(msg reviewListLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.loadSeq {
		return nil
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if curWS > 0 {
		if msg.wsID > 0 && msg.wsID != curWS {
			return nil
		}
		if msg.snapshot.WorkspaceID > 0 && msg.snapshot.WorkspaceID != curWS {
			return nil
		}
	}
	m.loading = false
	m.hasLoaded = true
	if msg.err != nil {
		m.setBanner(kit.ToneError, "Review load failed: "+msg.err.Error(), false, ctx)
		return nil
	}

	prevPath := ""
	prevHunk := m.diffView.CurrentHunk()
	prevScrollY := m.diffView.ScrollY
	if cur, ok := m.SelectedFile(); ok {
		prevPath = cur.Path
	}

	m.snapshot = msg.snapshot
	m.allFiles = append([]appport.ReviewFileSummary(nil), msg.snapshot.Files...)
	m.files = filterReviewFiles(m.allFiles, m.queueFilterQuery)
	m.pruneExpanded()
	m.fileList.SetCount(len(m.files))

	if len(m.files) == 0 {
		m.selected = -1
		if m.activeTab == tabReview {
			m.diffView.SetUnifiedDiff("", "")
		}
		return nil
	}

	nextIdx := m.selected
	if prevPath != "" {
		for i, f := range m.files {
			if f.Path == prevPath {
				nextIdx = i
				break
			}
		}
	}
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(m.files) {
		nextIdx = len(m.files) - 1
	}
	sameFile := prevPath != "" && m.files[nextIdx].Path == prevPath
	m.selected = nextIdx
	m.fileList.Select(nextIdx)
	targetHunk := prevHunk
	if m.pendingAdvancePath != "" {
		advPath := m.pendingAdvancePath
		advHunk := m.pendingAdvanceHunk
		m.pendingAdvancePath = ""
		m.pendingAdvanceHunk = -1
		if sameFile && m.files[nextIdx].Path == advPath {
			if nextH := nextPendingHunkIndex(m.files[nextIdx], advHunk); nextH >= 0 {
				targetHunk = nextH
			}
		}
	}
	if m.activeTab == tabReview {
		m.syncDiffView(sameFile, targetHunk, prevScrollY)
	}
	return nil
}

func nextPendingHunkIndex(f appport.ReviewFileSummary, decidedIdx int) int {
	if len(f.Hunks) == 0 {
		return -1
	}
	if decidedIdx >= 0 && decidedIdx < len(f.Hunks) {
		st := strings.ToLower(strings.TrimSpace(f.Hunks[decidedIdx].Status))
		if st != "accepted" && st != "rejected" {
			return -1
		}
	}
	for i := decidedIdx + 1; i < len(f.Hunks); i++ {
		st := strings.ToLower(strings.TrimSpace(f.Hunks[i].Status))
		if st != "accepted" && st != "rejected" {
			return i
		}
	}
	for i := 0; i < len(f.Hunks); i++ {
		st := strings.ToLower(strings.TrimSpace(f.Hunks[i].Status))
		if st != "accepted" && st != "rejected" {
			return i
		}
	}
	return -1
}

func (m *Model) pruneExpanded() {
	if len(m.expanded) == 0 {
		return
	}
	valid := make(map[string]struct{}, len(m.files)*2)
	for _, f := range m.files {
		if len(f.Hunks) > 0 {
			for hi := range f.Hunks {
				valid[expandKey(f.Path, f.Revision, hi)] = struct{}{}
			}
		} else {
			prefix := fmt.Sprintf("%s#%d#", f.Path, f.Revision)
			for k := range m.expanded {
				if strings.HasPrefix(k, prefix) {
					valid[k] = struct{}{}
				}
			}
		}
	}
	for k := range m.expanded {
		if _, ok := valid[k]; !ok {
			delete(m.expanded, k)
		}
	}
}

func (m *Model) handleDecisionDone(msg reviewDecisionDoneMsg, ctx pane.Context) runtime.Cmd {
	decKey := fmt.Sprintf("%s#%d", msg.path, msg.revision)
	if m.decisionInFlight == decKey {
		m.decisionInFlight = ""
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if msg.wsID > 0 && curWS > 0 && msg.wsID != curWS {
		return nil
	}
	if msg.err != nil {
		if appport.IsCode(msg.err, appport.CodeStalePrecondition) {
			text := fmt.Sprintf("Stale review precondition (%s): %s — refreshed", msg.relPath, msg.err.Error())
			m.setBanner(kit.ToneWarning, text, true, ctx)
			return m.refreshCmd(msg.wsID)
		}
		m.setBanner(kit.ToneError, fmt.Sprintf("Review %s failed: %s", msg.action, msg.err.Error()), false, ctx)
		return nil
	}

	if !msg.result.Applied {
		detail := msg.result.Message
		if detail == "" {
			detail = "change not applied"
		}
		m.setBanner(kit.ToneWarning, fmt.Sprintf("Review %s: %s", msg.action, detail), false, ctx)
		return m.refreshCmd(msg.wsID)
	}

	label := msg.relPath
	if label == "" {
		label = msg.path
	}
	var notice string
	switch msg.action {
	case "accept":
		notice = "Accepted file " + label
	case "reject":
		notice = "Rejected file " + label
	case "accept_hunk":
		notice = fmt.Sprintf("Accepted hunk #%d in %s", msg.hunkIdx+1, label)
		m.pendingAdvancePath = msg.path
		m.pendingAdvanceHunk = msg.hunkIdx
	case "reject_hunk":
		notice = fmt.Sprintf("Rejected hunk #%d in %s", msg.hunkIdx+1, label)
		m.pendingAdvancePath = msg.path
		m.pendingAdvanceHunk = msg.hunkIdx
	case "undo_accept":
		notice = "Undid accept for " + label
	default:
		notice = fmt.Sprintf("Applied %s on %s", msg.action, label)
	}
	m.setBanner(kit.ToneSuccess, notice, false, ctx)
	return m.refreshCmd(msg.wsID)
}

func (m *Model) handleContextExpanded(msg reviewContextExpandedMsg, ctx pane.Context) runtime.Cmd {
	key := expandKey(msg.path, msg.rev, msg.hunkIdx)
	if m.expandingKey == key {
		m.expandingKey = ""
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if msg.wsID > 0 && curWS > 0 && msg.wsID != curWS {
		return nil
	}
	if msg.err != nil {
		m.setBanner(kit.ToneError, "Expand context failed: "+msg.err.Error(), false, ctx)
		return nil
	}
	cur := m.expanded[key]
	if len(msg.res.Above) > 0 {
		mergedAbove := make([]appport.ReviewDiffLine, 0, len(msg.res.Above)+len(cur.Above))
		mergedAbove = append(mergedAbove, msg.res.Above...)
		mergedAbove = append(mergedAbove, cur.Above...)
		cur.Above = mergedAbove
	}
	if len(msg.res.Below) > 0 {
		mergedBelow := make([]appport.ReviewDiffLine, 0, len(cur.Below)+len(msg.res.Below))
		mergedBelow = append(mergedBelow, cur.Below...)
		mergedBelow = append(mergedBelow, msg.res.Below...)
		cur.Below = mergedBelow
	}
	if msg.dir == "up" || msg.dir == "both" {
		cur.RemainingAbove = msg.res.RemainingAbove
		cur.HasAbove = true
	}
	if msg.dir == "down" || msg.dir == "both" {
		cur.RemainingBelow = msg.res.RemainingBelow
		cur.HasBelow = true
	}
	m.expanded[key] = cur

	if m.activeTab == tabReview {
		if f, ok := m.SelectedFile(); ok && f.Path == msg.path && f.Revision == msg.rev {
			prevScroll := m.diffView.ScrollY
			m.syncDiffView(true, msg.hunkIdx, prevScroll)
		}
	}
	m.setBanner(
		kit.ToneInfo,
		fmt.Sprintf("Expanded context (+%d above / +%d below)", len(msg.res.Above), len(msg.res.Below)),
		false,
		ctx,
	)
	return nil
}
