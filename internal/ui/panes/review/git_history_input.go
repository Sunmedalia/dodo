package review

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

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
