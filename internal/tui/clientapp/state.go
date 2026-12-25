package clientapp

import (
	"dodo/internal/appport"
)

// ViewMode selects which structured panel is displayed by the independent client.
type ViewMode string

const (
	ViewAgent     ViewMode = "agent"
	ViewReview    ViewMode = "review"
	ViewTasks     ViewMode = "tasks"
	ViewTerminal  ViewMode = "terminal"
	ViewWorkbench ViewMode = "workbench"
	ViewInbox     ViewMode = "inbox"
	ViewGroups    ViewMode = "groups"
	ViewFiles     ViewMode = "files"
	ViewGit       ViewMode = "git"
	ViewSettings  ViewMode = "settings"
)

// OverlayMode identifies an active modal overlay on top of the main layout.
type OverlayMode string

const (
	OverlayNone        OverlayMode = ""
	OverlayPalette     OverlayMode = "palette"
	OverlayPrompt      OverlayMode = "prompt"
	OverlayDiagnostics OverlayMode = "diagnostics"
	OverlayRestore     OverlayMode = "restore"
)

// expandedHunkContext tracks incrementally fetched context lines around one hunk.
type expandedHunkContext struct {
	Above          []appport.ReviewDiffLine
	Below          []appport.ReviewDiffLine
	RemainingAbove int
	RemainingBelow int
	HasAbove       bool
	HasBelow       bool
}

// PaneViewState holds per-pane presentation state isolated strictly to this client.
type PaneViewState struct {
	ScrollOffset     int
	TermScrollOffset int
	TermSelectedLine int
	DraftText        string
	ExpandedItems    map[string]bool
	TermInputMode    bool
}

// LocalViewState holds per-client presentation state isolated strictly to this
// client instance (never shared with other connected clients).
type LocalViewState struct {
	ClientID           string
	ActiveView         ViewMode
	FocusedWorkspaceID int
	FocusedTabID       int
	FocusedPaneUID     string
	ScrollOffset       int
	TermScrollOffset   int
	TermSelectedLine   int
	DraftText          string
	SelectedReviewIdx  int
	SelectedHunkIdx    int
	SelectedRunIdx     int
	SelectedTaskIdx    int
	SelectedInboxIdx   int
	SelectedGroupIdx   int
	TermFocusMode      bool
	Overlay            OverlayMode
	PaletteQuery       string
	PaletteIdx         int
	PromptAction       string
	PromptTitle        string
	PromptValue        string
	LastEventSeq       uint64
	DaemonID           string
	ResyncCount        int
	StatusNotice       string
	ConnState          ConnectionState
	ConnRetryAttempt   int
	ConnLastError      string
	SearchActive       bool
	SearchEditing      bool
	SearchLocked       bool
	SearchQuery        string
	SearchMatchIdx     int
	SearchMatchTotal   int
}

func (a *App) ensurePaneStateLocked(paneUID string) *PaneViewState {
	if a.paneStates == nil {
		a.paneStates = make(map[string]*PaneViewState)
	}
	if paneUID == "" {
		paneUID = "_default"
	}
	st, ok := a.paneStates[paneUID]
	if !ok {
		st = &PaneViewState{
			TermSelectedLine: -1,
			ExpandedItems:    make(map[string]bool),
		}
		a.paneStates[paneUID] = st
	}
	return st
}

func (a *App) syncFocusedPaneStateToViewLocked() {
	st := a.ensurePaneStateLocked(a.view.FocusedPaneUID)
	a.view.ScrollOffset = st.ScrollOffset
	a.view.TermScrollOffset = st.TermScrollOffset
	a.view.TermSelectedLine = st.TermSelectedLine
	a.view.TermFocusMode = st.TermInputMode
}

func (a *App) saveViewToFocusedPaneStateLocked() {
	st := a.ensurePaneStateLocked(a.view.FocusedPaneUID)
	st.ScrollOffset = a.view.ScrollOffset
	st.TermScrollOffset = a.view.TermScrollOffset
	st.TermSelectedLine = a.view.TermSelectedLine
	st.DraftText = a.view.DraftText
	st.TermInputMode = a.view.TermFocusMode
}

func (a *App) switchFocusedPaneLocked(paneUID string) {
	if paneUID == a.view.FocusedPaneUID {
		return
	}
	a.saveViewToFocusedPaneStateLocked()
	a.view.FocusedPaneUID = paneUID
	// Failed or delayed refreshes must not leave the previous pane's
	// permissions, turn state or terminal capture active on the new target.
	a.agent = a.agents[paneUID]
	a.terminal = a.terminals[paneUID]
	a.syncFocusedPaneStateToViewLocked()
	if a.search.Active && a.search.PaneUID != "" && paneUID != "" && a.search.PaneUID != paneUID {
		a.clearSearchLocked()
	}
}
