package tui

import (
	"dodo/internal/core"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

// PaneWheelContext bundles normalized mouse-wheel coordinates and modifier state
// passed to a PaneController strategy.
type PaneWheelContext struct {
	Delta     int
	X, Y      int
	ShiftHeld bool
	Mods      tcell.ModMask
	UVWheel   uv.MouseButton
}

// PaneController implements the Strategy pattern for per-PaneKind UI behavior,
// eliminating scattered switch statements on core.PaneKind across TUI modules.
type PaneController interface {
	Kind() core.PaneKind
	DefaultFocus() FocusTarget
	ReconcileFocus(cur FocusTarget) FocusTarget
	Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool)
	HandleWheel(a *App, ws *core.Workspace, p *core.Pane, w PaneWheelContext)
	ComposerBuffer(a *App, paneID int) *composerBuffer
}

// RegisterPaneController installs or overrides the strategy for ctrl.Kind().
func (a *App) RegisterPaneController(ctrl PaneController) {
	if a == nil || ctrl == nil {
		return
	}
	if a.paneControllers == nil {
		a.paneControllers = defaultPaneControllers()
	}
	a.paneControllers[ctrl.Kind()] = ctrl
}

func (a *App) paneController(kind core.PaneKind) PaneController {
	if a != nil && a.paneControllers != nil {
		if ctrl, ok := a.paneControllers[kind]; ok && ctrl != nil {
			return ctrl
		}
	}
	return defaultPaneControllers()[kind]
}

func defaultPaneControllers() map[core.PaneKind]PaneController {
	ctrls := []PaneController{
		agentPaneController{},
		termPaneController{},
		diffPaneController{},
		filesPaneController{},
		configPaneController{},
		inboxPaneController{},
		groupPaneController{},
	}
	m := make(map[core.PaneKind]PaneController, len(ctrls))
	for _, c := range ctrls {
		m[c.Kind()] = c
	}
	return m
}

type agentPaneController struct{}

func (agentPaneController) Kind() core.PaneKind       { return core.PaneAgent }
func (agentPaneController) DefaultFocus() FocusTarget { return FocusAgentInput }
func (agentPaneController) ReconcileFocus(cur FocusTarget) FocusTarget {
	if cur == FocusAgentInput || cur == FocusAgentLog {
		return cur
	}
	return FocusAgentInput
}
func (agentPaneController) Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a.agentCtrl.drawAgentPane(ws, p, r, focused)
}
func (agentPaneController) HandleWheel(a *App, _ *core.Workspace, p *core.Pane, w PaneWheelContext) {
	handleAgentWheel(a, p, w)
}
func (agentPaneController) ComposerBuffer(a *App, paneID int) *composerBuffer {
	if v := a.agentCtrl.views[paneID]; v != nil {
		return &v.composerBuffer
	}
	return nil
}

type termPaneController struct{}

func (termPaneController) Kind() core.PaneKind                    { return core.PaneTerminal }
func (termPaneController) DefaultFocus() FocusTarget              { return FocusTerminal }
func (termPaneController) ReconcileFocus(FocusTarget) FocusTarget { return FocusTerminal }
func (termPaneController) Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a.termUI.drawTerminalPane(ws, p, r, focused)
}
func (termPaneController) HandleWheel(a *App, _ *core.Workspace, p *core.Pane, w PaneWheelContext) {
	handleTermWheel(a, p, w)
}
func (termPaneController) ComposerBuffer(*App, int) *composerBuffer { return nil }

type diffPaneController struct{}

func (diffPaneController) Kind() core.PaneKind                    { return core.PaneDiff }
func (diffPaneController) DefaultFocus() FocusTarget              { return FocusDiff }
func (diffPaneController) ReconcileFocus(FocusTarget) FocusTarget { return FocusDiff }
func (diffPaneController) Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a.diffCtrl.drawDiffPane(ws, p, r, focused)
}
func (diffPaneController) HandleWheel(a *App, _ *core.Workspace, p *core.Pane, w PaneWheelContext) {
	handleDiffWheel(a, p, w)
}
func (diffPaneController) ComposerBuffer(*App, int) *composerBuffer { return nil }

type filesPaneController struct{}

func (filesPaneController) Kind() core.PaneKind                    { return core.PaneFiles }
func (filesPaneController) DefaultFocus() FocusTarget              { return FocusFiles }
func (filesPaneController) ReconcileFocus(FocusTarget) FocusTarget { return FocusFiles }
func (filesPaneController) Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a.filesCtrl.drawFilesPane(ws, p, r, focused)
}
func (filesPaneController) HandleWheel(a *App, ws *core.Workspace, p *core.Pane, w PaneWheelContext) {
	handleFilesWheel(a, ws, p, w)
}
func (filesPaneController) ComposerBuffer(*App, int) *composerBuffer { return nil }

type configPaneController struct{}

func (configPaneController) Kind() core.PaneKind                    { return core.PaneConfig }
func (configPaneController) DefaultFocus() FocusTarget              { return FocusConfig }
func (configPaneController) ReconcileFocus(FocusTarget) FocusTarget { return FocusConfig }
func (configPaneController) Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a.settingsCtrl.drawConfigPane(ws, p, r, focused)
}
func (configPaneController) HandleWheel(a *App, _ *core.Workspace, p *core.Pane, w PaneWheelContext) {
	handleConfigWheel(a, p, w)
}
func (configPaneController) ComposerBuffer(*App, int) *composerBuffer { return nil }

type inboxPaneController struct{}

func (inboxPaneController) Kind() core.PaneKind                    { return core.PaneInbox }
func (inboxPaneController) DefaultFocus() FocusTarget              { return FocusInbox }
func (inboxPaneController) ReconcileFocus(FocusTarget) FocusTarget { return FocusInbox }
func (inboxPaneController) Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a.inboxCtrl.drawInboxPane(ws, p, r, focused)
}
func (inboxPaneController) HandleWheel(a *App, _ *core.Workspace, p *core.Pane, w PaneWheelContext) {
	handleInboxWheel(a, p, w)
}
func (inboxPaneController) ComposerBuffer(*App, int) *composerBuffer { return nil }

type groupPaneController struct{}

func (groupPaneController) Kind() core.PaneKind       { return core.PaneGroup }
func (groupPaneController) DefaultFocus() FocusTarget { return FocusGroupInput }
func (groupPaneController) ReconcileFocus(cur FocusTarget) FocusTarget {
	if cur == FocusGroupInput || cur == FocusGroupLog {
		return cur
	}
	return FocusGroupInput
}
func (groupPaneController) Draw(a *App, ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a.groupCtrl.drawGroupPane(ws, p, r, focused)
}
func (groupPaneController) HandleWheel(a *App, _ *core.Workspace, p *core.Pane, w PaneWheelContext) {
	handleGroupWheel(a, p, w)
}
func (groupPaneController) ComposerBuffer(a *App, paneID int) *composerBuffer {
	if v := a.groupCtrl.views[paneID]; v != nil {
		return &v.composerBuffer
	}
	return nil
}
