package clientapp

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/tui/composer"
	"github.com/gdamore/tcell/v3"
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
	ModeLabel          string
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
	ConnMaxAttempts    int
	ConnNextRetry      time.Duration
	ConnLastError      string
	ExitReason         ExitReason
	SearchActive       bool
	SearchEditing      bool
	SearchLocked       bool
	SearchQuery        string
	SearchMatchIdx     int
	SearchMatchTotal   int
}

// viewCallbacks provides optional, nil-safe host notifications so sub-views
// remain completely decoupled from App and independently testable.
type viewCallbacks struct {
	setError            func(error)
	setNotice           func(string)
	setPersistentNotice func(string)
	openPrompt          func(action, title string, binding promptBinding)
	onSearchInvalidate  func(ViewMode)
}

func (c viewCallbacks) err(e error) {
	if c.setError != nil {
		c.setError(e)
	}
}

func (c viewCallbacks) clearErr() {
	if c.setError != nil {
		c.setError(nil)
	}
}

func (c viewCallbacks) notice(msg string) {
	if c.setNotice != nil {
		c.setNotice(msg)
	}
}

func (c viewCallbacks) persistentNotice(msg string) {
	if c.setPersistentNotice != nil {
		c.setPersistentNotice(msg)
	}
}

func (c viewCallbacks) prompt(action, title string, binding promptBinding) {
	if c.openPrompt != nil {
		c.openPrompt(action, title, binding)
	}
}

func (c viewCallbacks) invalidateSearch(v ViewMode) {
	if c.onSearchInvalidate != nil {
		c.onSearchInvalidate(v)
	}
}

// draftController manages the local draft composer input and bracketed paste accumulation.
type draftController struct {
	input       composer.TextInput
	gen         uint64
	pasteActive bool
	pastePrevCR bool
	pasteBuf    strings.Builder
}

func (d *draftController) setValue(text string) string {
	d.gen++
	d.input.SetValue(text)
	return d.input.Value()
}

func (d *draftController) clear() {
	d.gen++
	d.input.Clear()
}

func (d *draftController) insert(curText, text string) string {
	d.input.SyncFrom(curText)
	if d.input.Insert(text) {
		d.gen++
	}
	return d.input.Value()
}

func (d *draftController) handleEditKey(curText string, ev *tcell.EventKey) (val string, handled bool) {
	d.input.SyncFrom(curText)
	handled, changed := d.input.HandleKey(ev, draftKeyName(ev))
	if changed {
		d.gen++
	}
	return d.input.Value(), handled
}

func (d *draftController) startPaste() {
	d.pasteBuf.Reset()
	d.pasteActive = true
	d.pastePrevCR = false
}

func (d *draftController) finishPaste() (string, bool) {
	if !d.pasteActive {
		return "", false
	}
	text := d.pasteBuf.String()
	d.pasteBuf.Reset()
	d.pasteActive = false
	d.pastePrevCR = false
	return text, text != ""
}

func (d *draftController) appendPasteKey(ev *tcell.EventKey) {
	if ev == nil {
		return
	}
	switch ev.Key() {
	case tcell.KeyEnter:
		d.pasteBuf.WriteByte('\n')
		d.pastePrevCR = true
	case tcell.KeyCtrlJ:
		if d.pastePrevCR {
			d.pastePrevCR = false
			return
		}
		d.pasteBuf.WriteByte('\n')
	case tcell.KeyTab:
		d.pasteBuf.WriteByte('\t')
		d.pastePrevCR = false
	case tcell.KeyRune:
		d.pasteBuf.WriteString(ev.Str())
		d.pastePrevCR = false
	default:
		d.pastePrevCR = false
	}
}

// --- Pure Workspace / Tab / Pane Snapshot Lookups ---

func findWorkspace(ws appport.WorkspaceSnapshot, wsID int) *appport.WorkspaceInfo {
	for i := range ws.Workspaces {
		if ws.Workspaces[i].ID == wsID {
			return &ws.Workspaces[i]
		}
	}
	if len(ws.Workspaces) > 0 {
		return &ws.Workspaces[0]
	}
	return nil
}

func workspaceRef(ws appport.WorkspaceSnapshot, wsID int) string {
	if w := findWorkspace(ws, wsID); w != nil {
		if w.Ref != "" {
			return w.Ref
		}
		return fmt.Sprintf("w%d", w.ID)
	}
	return ""
}

func findActiveTab(ws *appport.WorkspaceInfo, focusedTabID int) *appport.TabInfo {
	if ws == nil || len(ws.Tabs) == 0 {
		return nil
	}
	if focusedTabID > 0 {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == focusedTabID {
				return &ws.Tabs[i]
			}
		}
	}
	for i := range ws.Tabs {
		if ws.Tabs[i].Active || ws.Tabs[i].ID == ws.ActiveTabID {
			return &ws.Tabs[i]
		}
	}
	return &ws.Tabs[0]
}

func findPaneByID(ws appport.WorkspaceSnapshot, paneID int) *appport.PaneInfo {
	for i := range ws.Panes {
		if ws.Panes[i].PaneID == paneID {
			return &ws.Panes[i]
		}
	}
	return nil
}

func findPaneByUID(ws appport.WorkspaceSnapshot, uid string) *appport.PaneInfo {
	for i := range ws.Panes {
		if ws.Panes[i].UID == uid {
			return &ws.Panes[i]
		}
	}
	return nil
}
