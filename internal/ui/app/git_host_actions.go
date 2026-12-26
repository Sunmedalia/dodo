package app

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *WorkbenchModel) dispatchGitFocusAction(action string) runtime.Cmd {
	action = strings.TrimSpace(action)
	if action == "" {
		return nil
	}
	var cmds []runtime.Cmd
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "diff" {
			if cmd := m.focusPaneByUID(p.UID); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if cmd := m.forwardToPaneUID(p.UID, pane.FocusActionMsg{PaneUID: p.UID, Action: action}); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return runtime.Batch(cmds...)
		}
	}
	m.pendingDiffAction = action
	return m.splitFocused("right", "diff")
}

func (m *WorkbenchModel) flushPendingDiffAction() runtime.Cmd {
	if strings.TrimSpace(m.pendingDiffAction) == "" {
		return nil
	}
	for _, p := range m.store.VisiblePanes() {
		if canonicalKind(p.Kind) == "diff" {
			act := m.pendingDiffAction
			m.pendingDiffAction = ""
			return m.forwardToPaneUID(p.UID, pane.FocusActionMsg{
				PaneUID: p.UID,
				Action:  act,
			})
		}
	}
	return nil
}

func (m *WorkbenchModel) openCreateBranchForm(prefillName, from string, switchTo, track bool) {
	title := "New Git Branch"
	submit := "Create"
	if from != "" && track {
		title = "Track Remote Branch " + from
		submit = "Create & Track"
	}
	m.formModal.Open(title, submit, []kit.FormField{
		{ID: "name", Label: "Branch Name", Kind: kit.FieldText, Value: prefillName, Required: true, Placeholder: "feat/my-branch"},
		{ID: "from", Label: "Base / Remote Ref (optional)", Kind: kit.FieldText, Value: from, Placeholder: "HEAD"},
		{ID: "switch", Label: "Switch to branch", Kind: kit.FieldToggle, BoolValue: switchTo},
		{ID: "track", Label: "Track upstream (-t)", Kind: kit.FieldToggle, BoolValue: track},
	}, formCreateBranch)
	m.prefixArmed = false
	m.overlay = overlayForm
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) executeBranchFormResult(res kit.FormResult) runtime.Cmd {
	name := strings.TrimSpace(res.Values["name"])
	if name == "" || m.opts.Client.Git == nil {
		return nil
	}
	port := m.opts.Client.Git
	wsRef := m.activeWorkspaceRef()
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	from := strings.TrimSpace(res.Values["from"])
	switchTo := res.Bools["switch"]
	track := res.Bools["track"]
	return func(ctx context.Context) runtime.Msg {
		actionRes, err := port.GitBranchAction(ctx, appport.GitBranchActionRequest{
			Workspace:   wsRef,
			WorkspaceID: wsID,
			Op:          "create",
			Name:        name,
			From:        from,
			SwitchTo:    switchTo,
			Track:       track,
		})
		return gitBranchActionDoneMsg{op: "create", branch: name, res: actionRes, err: err}
	}
}
