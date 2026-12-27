package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type workbenchTab uint8

const (
	tabReview workbenchTab = iota
	tabGitChanges
	tabGitHistory
	tabGitPRs
	tabGitIssues
)

type gitStatusLoadedMsg struct {
	paneUID string
	wsID    int
	seq     uint64
	res     appport.GitStatusResult
	err     error
}

type gitDiffLoadedMsg struct {
	paneUID string
	wsID    int
	seq     uint64
	path    string
	staged  bool
	res     appport.GitDiffResult
	err     error
}

type gitLogLoadedMsg struct {
	paneUID string
	wsID    int
	seq     uint64
	res     appport.GitLogResult
	err     error
}

type gitBranchesLoadedMsg struct {
	paneUID string
	wsID    int
	seq     uint64
	res     appport.GitBranchesResult
	err     error
}

type gitActionDoneMsg struct {
	paneUID string
	wsID    int
	op      string
	summary string
	err     error
}

type gitModalKind uint8

const (
	gitModalNone gitModalKind = iota
	gitModalCommit
	gitModalDiscard
	gitModalNewBranch
	gitModalRenameBranch
	gitModalDeleteBranch
	gitModalPush
	gitModalAbortMerge
	gitModalSwitchBranch
	gitModalMergeBranch
	gitModalStashPop
	gitModalStashDrop
	gitModalPRCheckout
	gitModalPRToggleState
	gitModalIssueToggleState
)

// SetGitPort wires appport.GitPort into the Review pane, enabling Git status
// badges, staging/unstaging, commits, discard confirmation, log, and branches.
func (m *Model) SetGitPort(git appport.GitPort) {
	if m == nil {
		return
	}
	m.gitPort = git
}

func (m *Model) effectiveChangesStaged(f appport.GitFileStatus) bool {
	return (m.gitDiffStaged && f.Staged) || (f.Staged && !f.Changed)
}

func (m *Model) toggleChangesStagedDiff(wsID int, ctx pane.Context) runtime.Cmd {
	if f, ok := m.selectedGitFile(); ok {
		if !f.Staged {
			m.gitDiffStaged = false
			m.setBanner(kit.ToneInfo, f.Path+" has no staged changes", false, ctx)
			return nil
		}
		if f.Staged && !f.Changed {
			m.gitDiffStaged = true
			m.setBanner(kit.ToneInfo, f.Path+" has only staged changes", false, ctx)
			return m.gitDiffCmd(wsID, f.Path, true)
		}
		m.gitDiffStaged = !m.gitDiffStaged
		return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
	}
	m.gitDiffStaged = !m.gitDiffStaged
	return nil
}

func (m *Model) gitFileStatusFor(relPath string) (appport.GitFileStatus, bool) {
	for _, gf := range m.gitStatus.Files {
		if gf.Path == relPath {
			return gf, true
		}
	}
	return appport.GitFileStatus{}, false
}

func (m *Model) switchWorkbenchTab(tab workbenchTab, ctx pane.Context) runtime.Cmd {
	if m.gitPort == nil && tab != tabReview {
		return nil
	}
	m.activeTab = tab
	m.gitExt.prShowDiff = false
	wsID := m.effectiveWorkspaceID(ctx)
	switch tab {
	case tabGitChanges:
		return m.gitStatusCmd(wsID)
	case tabGitHistory:
		m.historyFocus = histFocusList
		m.historyFocusBranches = (m.historySub == histSubBranches)
		return runtime.Batch(m.gitLogCmd(wsID), m.gitBranchesCmd(wsID), m.gitListStashesCmd(wsID))
	case tabGitPRs:
		return m.gitListPRsCmd(wsID)
	case tabGitIssues:
		return m.gitListIssuesCmd(wsID)
	default:
		if _, ok := m.SelectedFile(); ok {
			m.syncDiffView(true, m.diffView.CurrentHunk(), m.diffView.ScrollY)
		} else {
			m.diffView.SetUnifiedDiff("", "")
		}
		return m.refreshCmd(wsID)
	}
}

func (m *Model) handleGitMsg(msg runtime.Msg, ctx pane.Context) (runtime.Cmd, bool) {
	if cmd, handled := m.handleGitExtMsg(msg, ctx); handled {
		return cmd, true
	}
	curWS := m.effectiveWorkspaceID(ctx)
	switch ev := msg.(type) {
	case gitStatusLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.seq != 0 && ev.seq < m.gitStatusSeq {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git status failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitStatus = ev.res
		m.rebuildFilteredChanges()
		if len(m.gitFilesFiltered) == 0 {
			return nil, true
		}
		if m.activeTab == tabGitChanges {
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(m.effectiveWorkspaceID(ctx), f.Path, m.effectiveChangesStaged(f)), true
			}
		}
		return nil, true

	case gitDiffLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.seq != 0 && ev.seq < m.gitDiffSeq {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git diff failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		if m.activeTab == tabGitChanges {
			if cur, ok := m.selectedGitFile(); ok && cur.Path != ev.path {
				return nil, true
			}
			m.gitDiffBinary = ev.res.Binary
			m.diffView.SetUnifiedDiff(ev.path, ev.res.Diff)
			if m.searchQuery != "" {
				m.diffView.SetSearch(m.searchQuery)
			}
			if m.pendingGitHunk == -1 {
				if hc := m.diffView.HunkCount(); hc > 0 {
					m.diffView.SelectHunk(hc - 1)
				}
			} else if m.pendingGitHunk > 0 {
				m.diffView.SelectHunk(m.pendingGitHunk)
			}
			m.pendingGitHunk = 0
		} else if m.activeTab == tabGitHistory && m.historySub == histSubCommits {
			if m.gitExt.commitFileSel >= 0 && m.gitExt.commitFileSel < len(m.gitExt.commitFiles) && m.gitExt.commitFiles[m.gitExt.commitFileSel].Path != ev.path {
				return nil, true
			}
			m.gitExt.commitDiffBinary = ev.res.Binary
			m.diffView.SetUnifiedDiff(ev.path, ev.res.Diff)
			if m.searchQuery != "" {
				m.diffView.SetSearch(m.searchQuery)
			}
		}
		return nil, true

	case gitLogLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.seq != 0 && ev.seq < m.gitLogSeq {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git log failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitLog = ev.res
		m.clampHistorySelections()
		if cm, ok := m.selectedCommit(); ok && m.activeTab == tabGitHistory && m.historySub == histSubCommits {
			return m.gitCommitFilesCmd(m.effectiveWorkspaceID(ctx), cm.Hash), true
		}
		return nil, true

	case gitBranchesLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.seq != 0 && ev.seq < m.gitBranchesSeq {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git branches failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitBranches = ev.res
		m.clampHistorySelections()
		return nil, true

	case gitActionDoneMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.op == "push" {
			m.gitPushing = false
		} else {
			m.gitMutating = false
		}
		wsID := m.effectiveWorkspaceID(ctx)
		if ev.err != nil {
			m.setBanner(kit.ToneError, fmt.Sprintf("Git %s failed: %v", ev.op, ev.err), false, ctx)
			if opMayMutateCheckout(ev.op) {
				cmds := []runtime.Cmd{m.gitStatusCmd(wsID), m.gitBranchesCmd(wsID), m.refreshCmd(wsID)}
				if m.activeTab == tabGitHistory {
					cmds = append(cmds, m.gitLogCmd(wsID), m.gitListStashesCmd(wsID))
				}
				return runtime.Batch(cmds...), true
			}
			return nil, true
		}
		if ev.summary != "" {
			m.setBanner(kit.ToneSuccess, ev.summary, false, ctx)
		}
		cmds := []runtime.Cmd{m.gitStatusCmd(wsID)}
		if m.activeTab == tabGitHistory {
			cmds = append(cmds, m.gitLogCmd(wsID), m.gitBranchesCmd(wsID), m.gitListStashesCmd(wsID))
		}
		if opMayMutateCheckout(ev.op) {
			cmds = append(cmds, m.refreshCmd(wsID))
		}
		return runtime.Batch(cmds...), true
	}
	return nil, false
}

func opMayMutateCheckout(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "pull", "merge", "abort_merge", "switch", "create", "commit", "discard", "stash push", "stash pop", "stash apply", "stash drop":
		return true
	}
	return false
}

func (m *Model) selectedGitFile() (appport.GitFileStatus, bool) {
	if m.gitFileList == nil {
		return appport.GitFileStatus{}, false
	}
	files := m.gitFilesFiltered
	idx := m.gitFileList.Selection
	if idx < 0 || idx >= len(files) {
		return appport.GitFileStatus{}, false
	}
	return files[idx], true
}

func (m *Model) filteredCommits() []appport.GitCommitSummary {
	q := strings.ToLower(strings.TrimSpace(m.historyFilterQuery))
	if q == "" {
		return m.gitLog.Commits
	}
	var out []appport.GitCommitSummary
	for _, c := range m.gitLog.Commits {
		hay := strings.ToLower(c.Hash + " " + c.Subject + " " + c.Author + " " + c.Refs)
		if strings.Contains(hay, q) {
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) filteredBranches() []appport.GitBranchInfo {
	q := strings.TrimSpace(m.historyFilterQuery)
	if q == "" {
		return m.gitBranches.Branches
	}
	var out []appport.GitBranchInfo
	for _, b := range m.gitBranches.Branches {
		target := b.Name + " " + b.Subject + " " + b.Upstream
		if fuzzyMatched(q, b.Name, false) || strings.Contains(strings.ToLower(target), strings.ToLower(q)) {
			out = append(out, b)
		}
	}
	return out
}

func (m *Model) filteredStashes() []appport.GitStashEntry {
	q := strings.ToLower(strings.TrimSpace(m.historyFilterQuery))
	if q == "" {
		return m.gitExt.stashes
	}
	var out []appport.GitStashEntry
	for _, s := range m.gitExt.stashes {
		if strings.Contains(strings.ToLower(s.Ref+" "+s.Message), q) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Model) clampHistorySelections() {
	commits := m.filteredCommits()
	if m.gitLogList != nil {
		m.gitLogList.SetCount(len(commits))
		if len(commits) == 0 {
			m.gitLogList.Select(-1)
		} else if m.gitLogList.Selection < 0 || m.gitLogList.Selection >= len(commits) {
			m.gitLogList.Select(clampInt(m.gitLogList.Selection, 0, len(commits)-1))
		}
	}
	branches := m.filteredBranches()
	if m.gitBranchList != nil {
		m.gitBranchList.SetCount(len(branches))
		if len(branches) == 0 {
			m.gitBranchList.Select(-1)
		} else if m.gitBranchList.Selection < 0 || m.gitBranchList.Selection >= len(branches) {
			m.gitBranchList.Select(clampInt(m.gitBranchList.Selection, 0, len(branches)-1))
		}
	}
	stashes := m.filteredStashes()
	if m.gitStashList != nil {
		m.gitStashList.SetCount(len(stashes))
		if len(stashes) == 0 {
			m.gitStashList.Select(-1)
		} else if m.gitStashList.Selection < 0 || m.gitStashList.Selection >= len(stashes) {
			m.gitStashList.Select(clampInt(m.gitStashList.Selection, 0, len(stashes)-1))
		}
	}
}

func (m *Model) selectedCommit() (appport.GitCommitSummary, bool) {
	commits := m.filteredCommits()
	if m.gitLogList == nil || m.gitLogList.Selection < 0 || m.gitLogList.Selection >= len(commits) {
		return appport.GitCommitSummary{}, false
	}
	return commits[m.gitLogList.Selection], true
}

func (m *Model) selectedGitBranch() (appport.GitBranchInfo, bool) {
	branches := m.filteredBranches()
	if m.gitBranchList == nil || m.gitBranchList.Selection < 0 || m.gitBranchList.Selection >= len(branches) {
		return appport.GitBranchInfo{}, false
	}
	return branches[m.gitBranchList.Selection], true
}

func (m *Model) selectedStash() (appport.GitStashEntry, bool) {
	stashes := m.filteredStashes()
	if m.gitStashList == nil || m.gitStashList.Selection < 0 || m.gitStashList.Selection >= len(stashes) {
		return appport.GitStashEntry{}, false
	}
	return stashes[m.gitStashList.Selection], true
}

func (m *Model) handleGitChangesKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "/":
		m.openChangesFilter()
	case "tab":
		if m.focus == focusQueue {
			m.focus = focusDiff
		} else {
			m.focus = focusQueue
		}
	case "j", "down":
		if m.focus == focusQueue {
			if m.gitFileList.SelectNext() {
				if f, ok := m.selectedGitFile(); ok {
					return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
				}
			}
		} else {
			m.diffView.ScrollBy(1)
		}
	case "k", "up":
		if m.focus == focusQueue {
			if m.gitFileList.SelectPrev() {
				if f, ok := m.selectedGitFile(); ok {
					return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
				}
			}
		} else {
			m.diffView.ScrollBy(-1)
		}
	case "pageup":
		if m.focus == focusQueue {
			for i := 0; i < 10; i++ {
				m.gitFileList.SelectPrev()
			}
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
			}
		} else {
			m.diffView.PageUp()
		}
	case "pagedown":
		if m.focus == focusQueue {
			for i := 0; i < 10; i++ {
				m.gitFileList.SelectNext()
			}
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
			}
		} else {
			m.diffView.PageDown()
		}
	case "ctrl+u":
		if m.focus == focusQueue {
			for i := 0; i < 10; i++ {
				m.gitFileList.SelectPrev()
			}
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
			}
		} else {
			m.diffView.ScrollBy(-max(1, m.lastHeight/2))
		}
	case "ctrl+d":
		if m.focus == focusQueue {
			for i := 0; i < 10; i++ {
				m.gitFileList.SelectNext()
			}
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
			}
		} else {
			m.diffView.ScrollBy(max(1, m.lastHeight/2))
		}
	case "l", "right", "enter":
		if m.focus == focusQueue {
			m.focus = focusDiff
		} else {
			m.diffView.ScrollHorizontal(4)
		}
	case "h", "left":
		if m.focus == focusDiff && m.diffView.ScrollX == 0 {
			m.focus = focusQueue
		} else {
			m.diffView.ScrollHorizontal(-4)
		}
	case "H", "shift+h", "shift+left":
		m.diffView.ScrollHorizontal(-12)
	case "L", "shift+l", "shift+right":
		m.diffView.ScrollHorizontal(12)
	case "0":
		if !m.diffView.WrapLines {
			m.diffView.ScrollX = 0
		}
	case "backspace":
		if m.focus == focusDiff {
			m.focus = focusQueue
		}
	case "home":
		if m.focus == focusDiff {
			m.diffView.Top()
		} else if len(m.gitFilesFiltered) > 0 {
			m.gitFileList.Select(0)
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
			}
		}
	case "end", "G", "shift+g":
		if m.focus == focusDiff {
			m.diffView.Bottom()
		} else if len(m.gitFilesFiltered) > 0 {
			m.gitFileList.Select(len(m.gitFilesFiltered) - 1)
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
			}
		}
	case "escape":
		if m.changesFilterQuery != "" {
			m.applyChangesFilter("")
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f))
			}
			return nil
		}
		if m.focus == focusDiff && m.lastWidth < responsiveQueueMin {
			m.focus = focusQueue
		}
	case "d":
		return m.toggleChangesStagedDiff(wsID, ctx)
	case "s":
		if f, ok := m.selectedGitFile(); ok {
			op := "stage"
			if f.Staged && !f.Changed {
				op = "unstage"
			}
			return m.gitStageCmd(wsID, op, f.Path)
		}
	case "S", "shift+s":
		return m.gitStageCmd(wsID, "stage_all", "")
	case "U", "shift+u":
		return m.gitStageCmd(wsID, "unstage_all", "")
	case "x":
		if f, ok := m.selectedGitFile(); ok {
			m.openDiscardFileConfirm(f, ctx)
		}
	case "c":
		m.openCommitModal()
	case "v":
		m.toggleDiffMode(ctx)
	case "w":
		m.diffView.ToggleWrap()
	case "o":
		if f, ok := m.selectedGitFile(); ok && ctx.OpenFile != nil {
			ctx.OpenFile(f.Path, m.diffView.CurrentHunkLine())
		}
	case "]", "n":
		return m.stepChangesHunk(1, ctx)
	case "[", "N", "shift+n":
		return m.stepChangesHunk(-1, ctx)
	case "g", "ctrl+r":
		return m.gitStatusCmd(wsID)
	}
	return nil
}

func (m *Model) openHistoryFilter() {
	m.historyFilterEditing = true
	m.historyFilterInput.SetValue(m.historyFilterQuery)
}

func (m *Model) syncHistoryCommitFilesCmd(wsID int) runtime.Cmd {
	if m.activeTab != tabGitHistory || m.historySub != histSubCommits {
		return nil
	}
	cm, ok := m.selectedCommit()
	if !ok {
		m.gitExt.commitHash = ""
		m.gitExt.commitFiles = nil
		m.gitExt.commitFileSel = 0
		m.gitExt.commitDiffBinary = false
		if m.gitCommitFilesList != nil {
			m.gitCommitFilesList.SetCount(0)
		}
		m.diffView.SetUnifiedDiff("", "")
		return nil
	}
	if cm.Hash == m.gitExt.commitHash {
		return nil
	}
	m.gitExt.commitDiffBinary = false
	return m.gitCommitFilesCmd(wsID, cm.Hash)
}

func (m *Model) handleHistoryFilterKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "escape":
		m.historyFilterEditing = false
		m.historyFilterInput.Clear()
		m.historyFilterQuery = ""
		m.clampHistorySelections()
		return m.syncHistoryCommitFilesCmd(wsID)
	case "enter":
		m.historyFilterEditing = false
		m.historyFilterQuery = m.historyFilterInput.Value()
		m.clampHistorySelections()
		return m.syncHistoryCommitFilesCmd(wsID)
	default:
		if handleSingleLineEditKey(&m.historyFilterInput, ev, name) {
			m.historyFilterQuery = m.historyFilterInput.Value()
			m.clampHistorySelections()
			return m.syncHistoryCommitFilesCmd(wsID)
		}
		return nil
	}
}

func (m *Model) handleGitHistoryKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "/":
		m.openHistoryFilter()
		return nil
	case "{":
		m.historySub = historySubTab((int(m.historySub) + 2) % 3)
		m.historyFocusBranches = (m.historySub == histSubBranches)
		return m.syncHistoryCommitFilesCmd(wsID)
	case "}":
		m.historySub = historySubTab((int(m.historySub) + 1) % 3)
		m.historyFocusBranches = (m.historySub == histSubBranches)
		return m.syncHistoryCommitFilesCmd(wsID)
	case "A", "shift+a":
		if m.gitStatus.MergeInProgress {
			m.openAbortMergeConfirm()
			return nil
		}
	case "escape":
		if m.historyFilterQuery != "" {
			m.historyFilterQuery = ""
			m.historyFilterInput.Clear()
			m.clampHistorySelections()
			return m.syncHistoryCommitFilesCmd(wsID)
		}
		if m.historySub == histSubCommits && m.historyFocus > histFocusList {
			m.historyFocus--
			return nil
		}
	case "c":
		m.openCommitModal()
		return nil
	case "ctrl+r":
		return runtime.Batch(m.gitLogCmd(wsID), m.gitBranchesCmd(wsID), m.gitListStashesCmd(wsID))
	}

	switch m.historySub {
	case histSubBranches:
		switch name {
		case "j", "down":
			m.gitBranchList.SelectNext()
		case "k", "up":
			m.gitBranchList.SelectPrev()
		case "pagedown", "ctrl+d":
			for i := 0; i < 10; i++ {
				m.gitBranchList.SelectNext()
			}
		case "pageup", "ctrl+u":
			for i := 0; i < 10; i++ {
				m.gitBranchList.SelectPrev()
			}
		case "enter":
			if b, ok := m.selectedGitBranch(); ok {
				return m.requestBranchActivate(b, ctx)
			}
		case "m":
			if b, ok := m.selectedGitBranch(); ok {
				m.openMergeBranchConfirm(b, ctx)
			}
		case "n":
			fromRef := ""
			if b, ok := m.selectedGitBranch(); ok {
				fromRef = strings.TrimSpace(b.Ref)
				if fromRef == "" {
					fromRef = b.Name
				}
			}
			m.openNewBranchModalFrom(fromRef)
		case "R", "shift+r":
			if b, ok := m.selectedGitBranch(); ok && !b.Remote {
				m.openRenameBranchModal(b.Name)
			}
		case "D", "shift+d":
			if b, ok := m.selectedGitBranch(); ok && !b.Current && !b.Remote {
				m.openDeleteBranchConfirm(b.Name)
			}
		}
		return nil

	case histSubStashes:
		switch name {
		case "j", "down":
			m.gitStashList.SelectNext()
		case "k", "up":
			m.gitStashList.SelectPrev()
		case "pagedown", "ctrl+d":
			for i := 0; i < 10; i++ {
				m.gitStashList.SelectNext()
			}
		case "pageup", "ctrl+u":
			for i := 0; i < 10; i++ {
				m.gitStashList.SelectPrev()
			}
		case "s":
			m.openStashPushModal()
		case "p":
			if s, ok := m.selectedStash(); ok {
				m.openStashPopConfirm(s.Ref, s.Message)
			}
		case "a", "y":
			if s, ok := m.selectedStash(); ok {
				return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: "apply", Ref: s.Ref})
			}
		case "d", "x":
			if s, ok := m.selectedStash(); ok {
				m.openStashDropConfirm(s.Ref, s.Message)
			}
		}
		return nil

	default: // histSubCommits
		switch name {
		case "tab":
			m.historyFocus = historyPaneFocus((int(m.historyFocus) + 1) % 3)
		case "l", "right":
			if m.historyFocus < histFocusDiff {
				m.historyFocus++
			} else {
				m.diffView.ScrollHorizontal(4)
			}
		case "h", "left":
			if m.historyFocus == histFocusDiff && m.diffView.ScrollX > 0 {
				m.diffView.ScrollHorizontal(-4)
			} else if m.historyFocus > histFocusList {
				m.historyFocus--
			}
		case "H", "shift+h", "shift+left":
			if m.historyFocus == histFocusDiff {
				m.diffView.ScrollHorizontal(-12)
			}
		case "L", "shift+l", "shift+right":
			if m.historyFocus == histFocusDiff {
				m.diffView.ScrollHorizontal(12)
			}
		case "0":
			if m.historyFocus == histFocusDiff && !m.diffView.WrapLines {
				m.diffView.ScrollX = 0
			}
		case "backspace":
			if m.historyFocus > histFocusList {
				m.historyFocus--
			}
		case "enter":
			if m.historyFocus == histFocusList {
				m.historyFocus = histFocusFiles
			} else if m.historyFocus == histFocusFiles {
				m.historyFocus = histFocusDiff
			}
		case "m":
			m.historyLimit += defaultHistLimit
			return m.gitLogCmd(wsID)
		case "v":
			m.toggleDiffMode(ctx)
		case "w":
			m.diffView.ToggleWrap()
		case "j", "down":
			switch m.historyFocus {
			case histFocusList:
				if m.gitLogList.SelectNext() {
					if cm, ok := m.selectedCommit(); ok {
						return m.gitCommitFilesCmd(wsID, cm.Hash)
					}
				}
			case histFocusFiles:
				if m.gitCommitFilesList.SelectNext() {
					idx := m.gitCommitFilesList.Selection
					m.gitExt.commitFileSel = idx
					if idx >= 0 && idx < len(m.gitExt.commitFiles) {
						return m.gitCommitFileDiffCmd(wsID, m.gitExt.commitHash, m.gitExt.commitFiles[idx])
					}
				}
			case histFocusDiff:
				m.diffView.ScrollBy(1)
			}
		case "k", "up":
			switch m.historyFocus {
			case histFocusList:
				if m.gitLogList.SelectPrev() {
					if cm, ok := m.selectedCommit(); ok {
						return m.gitCommitFilesCmd(wsID, cm.Hash)
					}
				}
			case histFocusFiles:
				if m.gitCommitFilesList.SelectPrev() {
					idx := m.gitCommitFilesList.Selection
					m.gitExt.commitFileSel = idx
					if idx >= 0 && idx < len(m.gitExt.commitFiles) {
						return m.gitCommitFileDiffCmd(wsID, m.gitExt.commitHash, m.gitExt.commitFiles[idx])
					}
				}
			case histFocusDiff:
				m.diffView.ScrollBy(-1)
			}
		case "pagedown", "ctrl+d":
			switch m.historyFocus {
			case histFocusList:
				prev := m.gitLogList.Selection
				for i := 0; i < 10; i++ {
					m.gitLogList.SelectNext()
				}
				if m.gitLogList.Selection != prev {
					return m.syncHistoryCommitFilesCmd(wsID)
				}
			case histFocusFiles:
				prev := m.gitCommitFilesList.Selection
				for i := 0; i < 10; i++ {
					m.gitCommitFilesList.SelectNext()
				}
				if m.gitCommitFilesList.Selection != prev {
					idx := m.gitCommitFilesList.Selection
					m.gitExt.commitFileSel = idx
					if idx >= 0 && idx < len(m.gitExt.commitFiles) {
						return m.gitCommitFileDiffCmd(wsID, m.gitExt.commitHash, m.gitExt.commitFiles[idx])
					}
				}
			case histFocusDiff:
				m.diffView.ScrollBy(max(1, m.lastHeight/2))
			}
		case "pageup", "ctrl+u":
			switch m.historyFocus {
			case histFocusList:
				prev := m.gitLogList.Selection
				for i := 0; i < 10; i++ {
					m.gitLogList.SelectPrev()
				}
				if m.gitLogList.Selection != prev {
					return m.syncHistoryCommitFilesCmd(wsID)
				}
			case histFocusFiles:
				prev := m.gitCommitFilesList.Selection
				for i := 0; i < 10; i++ {
					m.gitCommitFilesList.SelectPrev()
				}
				if m.gitCommitFilesList.Selection != prev {
					idx := m.gitCommitFilesList.Selection
					m.gitExt.commitFileSel = idx
					if idx >= 0 && idx < len(m.gitExt.commitFiles) {
						return m.gitCommitFileDiffCmd(wsID, m.gitExt.commitHash, m.gitExt.commitFiles[idx])
					}
				}
			case histFocusDiff:
				m.diffView.ScrollBy(-max(1, m.lastHeight/2))
			}
		}
		return nil
	}
}
