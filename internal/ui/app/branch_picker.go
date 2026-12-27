package app

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
)

type branchPickerState struct {
	picker  *kit.FuzzyPicker
	wsID    int
	wsRef   string
	loading bool
}

func (m *WorkbenchModel) initBranchPicker() {
	fp := kit.NewFuzzyPicker("workbench:branchpicker", "Switch or Create Git Branch")
	fp.Placeholder = "Filter local & remote branches by name, subject, or worktree…"
	m.branchPicker.picker = fp
}

func (m *WorkbenchModel) openBranchPicker(_, _ int) runtime.Cmd {
	if m.branchPicker.picker == nil {
		m.initBranchPicker()
	}
	ws := m.store.ActiveWorkspace()
	curBranch := ""
	wsID := 0
	wsRef := m.activeWorkspaceRef()
	if ws != nil {
		curBranch = ws.Branch
		wsID = ws.ID
	}
	m.branchPicker.wsID = wsID
	m.branchPicker.wsRef = wsRef
	m.branchPicker.loading = m.opts.Client.Git != nil

	var items []kit.PickerItem
	if curBranch != "" {
		items = append(items, kit.PickerItem{
			ID:           "git:noop:" + curBranch,
			Title:        curBranch,
			Detail:       "current branch",
			Category:     "CUR",
			CategoryTone: kit.ToneSuccess,
		})
	}
	if m.branchPicker.loading {
		items = append(items, kit.PickerItem{
			ID:           "git:loading",
			Title:        "Loading branches…",
			Category:     "WAIT",
			CategoryTone: kit.ToneNeutral,
		})
	}
	items = append(items, kit.PickerItem{
		ID:           "git:new_branch",
		Title:        "+ New Branch…",
		Detail:       "Create a new local or tracking branch",
		Category:     "NEW",
		CategoryTone: kit.ToneAccent,
		Keywords:     "create checkout new branch",
	}, kit.PickerItem{
		ID:           "git:history",
		Title:        "Manage Branches & History…",
		Detail:       "Open Git History, Branches & Stashes view",
		Category:     "GIT",
		CategoryTone: kit.ToneInfo,
		Keywords:     "manage branches history log stashes",
	})
	m.branchPicker.picker.SetItems(items)
	m.branchPicker.picker.Reset()
	m.prefixArmed = false
	m.overlay = overlayBranchPicker
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}

	if m.opts.Client.Git == nil {
		return nil
	}
	port := m.opts.Client.Git
	return func(ctx context.Context) runtime.Msg {
		res, err := port.GitBranches(ctx, appport.GitTargetRequest{
			Workspace:   wsRef,
			WorkspaceID: wsID,
		})
		return gitBranchesLoadedMsg{wsID: wsID, result: res, err: err}
	}
}

func (m *WorkbenchModel) populateBranchPicker(msg gitBranchesLoadedMsg) {
	if m.overlay != overlayBranchPicker || m.branchPicker.picker == nil {
		return
	}
	if ws := m.store.ActiveWorkspace(); ws == nil || (msg.wsID > 0 && ws.ID != msg.wsID) {
		return
	}
	m.branchPicker.loading = false
	if msg.err != nil {
		m.branchPicker.picker.SetItems([]kit.PickerItem{
			{
				ID:           "git:err",
				Title:        "Git branches unavailable",
				Detail:       msg.err.Error(),
				Category:     "ERR",
				CategoryTone: kit.ToneError,
			},
			{
				ID:           "git:new_branch",
				Title:        "+ New Branch…",
				Detail:       "Create a new branch",
				Category:     "NEW",
				CategoryTone: kit.ToneAccent,
			},
		})
		return
	}

	items := make([]kit.PickerItem, 0, len(msg.result.Branches)+2)
	for _, b := range msg.result.Branches {
		cat := "LOCAL"
		tone := kit.ToneInfo
		if b.Current {
			cat = "CUR"
			tone = kit.ToneSuccess
		} else if b.Worktree != "" {
			cat = "WT"
			tone = kit.ToneWarning
		} else if b.Remote {
			cat = "REMOTE"
			tone = kit.ToneNeutral
		}

		var detParts []string
		if h := strings.TrimSpace(b.Hash); h != "" {
			if len(h) > 7 {
				h = h[:7]
			}
			detParts = append(detParts, h)
		}
		if b.Upstream != "" {
			detParts = append(detParts, "-> "+b.Upstream)
		}
		if b.Worktree != "" {
			detParts = append(detParts, "[in worktree "+b.Worktree+"]")
		}
		if b.Subject != "" {
			detParts = append(detParts, b.Subject)
		}
		kw := b.Name + " " + b.Ref + " " + b.Subject + " " + b.Upstream + " " + b.Worktree
		items = append(items, kit.PickerItem{
			ID:           "branch:" + b.Name + ":" + b.Ref,
			Title:        b.Name,
			Detail:       strings.Join(detParts, " · "),
			Category:     cat,
			CategoryTone: tone,
			Keywords:     kw,
			Data:         b,
		})
	}
	items = append(items, kit.PickerItem{
		ID:           "git:new_branch",
		Title:        "+ New Branch…",
		Detail:       "Create a new local or upstream-tracking branch",
		Category:     "NEW",
		CategoryTone: kit.ToneAccent,
		Keywords:     "new create branch track",
	}, kit.PickerItem{
		ID:           "git:history",
		Title:        "Manage Branches & History…",
		Detail:       "Open Git History, Branches & Stashes view",
		Category:     "GIT",
		CategoryTone: kit.ToneInfo,
		Keywords:     "manage branches history log stashes",
	})
	m.branchPicker.picker.SetItems(items)
}

func shortRemoteBranchName(name string) string {
	n := strings.TrimSpace(name)
	if _, rest, ok := strings.Cut(n, "/"); ok && rest != "" {
		return rest
	}
	return n
}

func (m *WorkbenchModel) handleBranchPickerAction(act kit.PickerAction) runtime.Cmd {
	if act.Canceled {
		m.closeOverlay()
		return nil
	}
	if !act.Confirmed {
		return nil
	}
	id := act.Item.ID
	if id == "git:loading" || id == "git:err" || strings.HasPrefix(id, "git:noop:") {
		m.closeOverlay()
		return nil
	}
	if id == "git:new_branch" {
		m.closeOverlay()
		m.openCreateBranchForm("", "", true, false)
		return nil
	}
	if id == "git:history" {
		m.closeOverlay()
		return m.dispatchGitFocusAction("git.history")
	}
	b, ok := act.Item.Data.(appport.GitBranchInfo)
	if !ok {
		m.closeOverlay()
		return nil
	}
	m.closeOverlay()
	if b.Current {
		return m.pushToast(kit.ToastInfo, "Git Branch", "Already on "+b.Name)
	}
	if strings.TrimSpace(b.Worktree) != "" {
		return m.pushToast(kit.ToastWarning, "Git Branch", fmt.Sprintf("%s is checked out in worktree %s", b.Name, b.Worktree))
	}
	if b.Remote {
		m.openCreateBranchForm(shortRemoteBranchName(b.Name), b.Ref, true, true)
		return nil
	}
	wsID := m.branchPicker.wsID
	if wsID <= 0 {
		if ws := m.store.ActiveWorkspace(); ws != nil {
			wsID = ws.ID
		}
	}
	m.confirmModal.Open(
		"Switch Branch?",
		fmt.Sprintf("Switch workspace to branch %q? Review baselines will rebuild.", b.Name),
		nil,
		confirmPayload{kind: confirmSwitchBranch, wsID: wsID, tabRef: b.Name},
		kit.ConfirmOption{ID: "switch", Key: "y", Label: "Switch Branch", Tone: kit.ToneAccent, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.overlay = overlayConfirm
	return nil
}
