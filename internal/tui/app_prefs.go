package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/terminal"
)

func (a *App) persistUserName(name string) error {
	if err := config.ValidateUserName(name); err != nil {
		return err
	}
	clean := config.SanitizeUserName(name)
	if clean == "" {
		clean = config.DefaultUserName
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveUserName(a.cfg.FilePath, clean); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.UserName = clean
	a.updateManagerConfig()
	for _, gv := range a.groupCtrl.views {
		if gv != nil {
			gv.rendered = nil
		}
	}
	return nil
}

func (a *App) shouldPromptUserName() bool {
	return a.cfg.FilePath != "" && !a.cfg.HasConfiguredUserName() && !a.userNamePrompted && a.modal == nil && a.formModal == nil
}

func (a *App) openUserNamePromptModal(firstRun bool) {
	a.userNamePrompted = true
	title := "Set Your Name"
	escHint := "Esc cancel"
	instructions := `Type a custom name below. Leave blank to use "human".`
	if firstRun {
		title = "Welcome to Dodo — Choose Your Name"
		escHint = "Esc use human"
		instructions = `Type a custom name below. Leave blank or press Esc to use "human".`
	}

	var reopen func(initial string)
	applyChoice := func(raw string, skipped bool) {
		if err := a.persistUserName(raw); err != nil {
			a.ToastError(err.Error())
			// OnCancel runs before the modal is removed. Reopening it from
			// here would recursively cancel it if the config isn't writable.
			if !skipped {
				reopen(raw)
			}
			return
		}
		if skipped || strings.EqualFold(a.cfg.EffectiveUserName(), config.DefaultUserName) {
			a.ToastInfo(`Using default name "human" (change anytime in Settings -> General)`)
		} else if firstRun {
			a.ToastSuccess(fmt.Sprintf("Welcome, %s!", a.cfg.EffectiveUserName()))
		} else {
			a.ToastSuccess(fmt.Sprintf("User name set to %s", a.cfg.EffectiveUserName()))
		}
	}

	reopen = func(initial string) {
		m := &Modal{
			Title:       title,
			Input:       initial,
			Placeholder: "Type your name (leave empty for human)...",
			Hint:        "Type name + Enter" + a.dotSep() + escHint,
			BodyLines: []string{
				"Choose how agents address you in groups and discussions.",
				instructions,
			},
			NoBack:      firstRun,
			mouseSelect: true,
		}
		m.textInput.SetValue(initial)
		buildItems := func(input string) {
			trimmed := config.SanitizeUserName(input)
			items := make([]ModalItem, 0, 2)
			useDefault := ModalItem{
				Label:     `Use "human"`,
				Detail:    "Default name (changeable in Settings)",
				BadgeTone: toneMuted,
				Action:    func() { applyChoice(config.DefaultUserName, true) },
			}
			if trimmed != "" {
				chosen := trimmed
				items = append(items, ModalItem{
					Label:     fmt.Sprintf("Use %q", chosen),
					Detail:    "Save as your display name",
					Badge:     "Enter",
					BadgeTone: toneAccent,
					Action:    func() { applyChoice(chosen, false) },
				})
				if !strings.EqualFold(trimmed, config.DefaultUserName) {
					items = append(items, useDefault)
				}
			} else {
				items = append(items, useDefault)
			}
			m.Items = items
			m.Visible = items
			m.Selected = 0
		}
		m.OnInputChange = func(input string) {
			buildItems(input)
		}
		m.OnSubmit = func(input string) {
			applyChoice(input, strings.TrimSpace(input) == "")
		}
		if firstRun {
			m.OnCancel = func() { applyChoice(config.DefaultUserName, true) }
		}
		buildItems(initial)
		a.modalCtrl.openModal(m)
	}
	reopen("")
}

func (a *App) persistActivityIcons(mode string) error {
	if !config.ValidActivityIconMode(mode) {
		return config.SaveActivityIcons("", mode)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveActivityIcons(a.cfg.FilePath, mode); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.ActivityIcons = mode
	a.syncEffectiveASCII()
	a.updateManagerConfig()
	return nil
}

// syncEffectiveASCII resolves a.ascii per attached client without reading a
// mutated global daemon environment. When multiple clients are attached in
// mirror mode, any ASCII-only client safely degrades the shared canvas until
// it detaches.
func (a *App) syncEffectiveASCII() {
	if a.mirror != nil && a.mirror.count() > 0 {
		for _, c := range a.mirror.clients {
			c.ascii = config.ResolveActivityIcons(a.cfg.ActivityIcons, c.iconCaps) == "ascii"
		}
		a.ascii = a.mirror.anyClientASCII()
		return
	}
	caps := terminal.DetectCurrentIconCapabilities()
	a.ascii = config.ResolveActivityIcons(a.cfg.ActivityIcons, caps) == "ascii"
}

func (a *App) persistMouseCapture(enabled bool) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveMouseCapture(a.cfg.FilePath, enabled); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.MouseCapture = enabled
	a.setMouseCapture(enabled)
	a.updateManagerConfig()
	return nil
}

func (a *App) persistSidebarShowPanes(enabled bool) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveSidebarShowPanes(a.cfg.FilePath, enabled); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.SidebarShowPanes = enabled
	a.updateManagerConfig()
	return nil
}

func (a *App) expandAllSidebarNodes() {
	if a.sidebarExpanded == nil {
		a.sidebarExpanded = map[int]bool{}
	}
	if a.sidebarTabExpanded == nil {
		a.sidebarTabExpanded = map[sidebarTabKey]bool{}
	}
	for _, st := range a.workspaceQueryPort().WorkspaceStatuses() {
		if len(st.Tabs) > 1 || (len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1) {
			a.sidebarExpanded[st.WorkspaceID] = true
		}
		for _, tab := range st.Tabs {
			if len(tab.Panes) > 1 {
				a.sidebarTabExpanded[sidebarTabKey{wsID: st.WorkspaceID, tabID: tab.ID}] = true
			}
		}
	}
}

func (a *App) collapseAllSidebarNodes() {
	a.sidebarExpanded = map[int]bool{}
	a.sidebarTabExpanded = map[sidebarTabKey]bool{}
}

func (a *App) focusLabel() string {
	if a.focus == FocusSidebar {
		return sidebarNames[a.sidebarMode]
	}
	return a.focus.Label()
}

func (a *App) anySidebarNodeExpanded() bool {
	for _, open := range a.sidebarExpanded {
		if open {
			return true
		}
	}
	for _, open := range a.sidebarTabExpanded {
		if open {
			return true
		}
	}
	return false
}

func (a *App) toggleSidebarExpandAll() {
	if a.anySidebarNodeExpanded() {
		a.collapseAllSidebarNodes()
		a.sidebarScroll = 0
		a.sidebarFollowCursor = true
		a.Toast("Collapsed all spaces")
		return
	}
	a.expandAllSidebarNodes()
	a.sidebarFollowCursor = true
	a.Toast("Expanded all spaces")
}

func (a *App) toggleSidebarShowPanes() {
	next := !a.cfg.SidebarShowPanes
	if err := a.persistSidebarShowPanes(next); err != nil {
		a.Toast("Save failed: " + err.Error())
		return
	}
	if next {
		a.expandAllSidebarNodes()
		a.Toast("Sidebar panes: Expanded")
	} else {
		a.collapseAllSidebarNodes()
		a.Toast("Sidebar panes: Collapsed")
	}
}

func (a *App) persistDesktopNotifications(mode string) error {
	if !config.ValidDesktopNotificationMode(mode) {
		return config.SaveDesktopNotifications("", mode)
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if a.cfg.FilePath != "" {
		if err := config.SaveDesktopNotifications(a.cfg.FilePath, mode); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.DesktopNotifications = mode
	a.updateManagerConfig()
	return nil
}

func (a *App) setMouseCapture(enabled bool) {
	if a.mirror != nil {
		a.mirror.setMouseCapture(enabled)
		return
	}
	if a.rawScreen != nil {
		if enabled {
			a.rawScreen.EnableMouse(defaultMouseFlags)
		} else {
			a.rawScreen.DisableMouse()
		}
	}
}

func (a *App) isTerminalFocused() bool {
	return a.termUI.anyWindowFocused()
}

func (a *App) hasActiveSpinner() bool {
	if a.hasEdgeAutoScroll() {
		return true
	}
	if (a.workspaceQueryPort() != nil && a.workspaceQueryPort().GlobalStats().RunningAgents > 0) ||
		(a.groupDispatchPort() != nil && a.groupDispatchPort().HasActiveGroupDispatches()) {
		return true
	}
	if len(a.groupCtrl.waking) > 0 {
		return true
	}
	if a.gitCtrl.hasLoadingPR() || a.diffCtrl.hasRefreshingDiff() || a.filesCtrl.hasLoadingFiles() || a.settingsCtrl.hasLoadingConfig() {
		return true
	}
	if a.modal != nil && a.modal.Loading {
		return true
	}
	if wq := a.workspaceQueryPort(); wq != nil {
		for _, ws := range wq.Workspaces() {
			if rev := workspaceReviewPort(ws); rev != nil && rev.Reloading() {
				return true
			}
		}
	}
	return false
}

func stopTimerClean(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func (a *App) attachedClientCount() int {
	a.screenMu.Lock()
	n := a.attachedCount
	a.screenMu.Unlock()
	return n
}

func (a *App) setAttachedClientCount(n int) {
	a.screenMu.Lock()
	a.attachedCount = n
	a.screenMu.Unlock()
}

func (a *App) persistTerminalScrollback(lines int) error {
	if lines < 500 || lines > 100000 {
		return config.SaveTerminalScrollback("", lines)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveTerminalScrollback(a.cfg.FilePath, lines); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.TerminalScrollback = lines
	a.updateManagerConfig()
	return nil
}

func (a *App) persistShell(shell string) error {
	shell = strings.TrimSpace(shell)
	if a.cfg.FilePath != "" {
		if err := config.SaveShell(a.cfg.FilePath, shell); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	if shell == "" {
		a.cfg.Shell = terminal.DefaultShell()
	} else {
		a.cfg.Shell = shell
	}
	a.updateManagerConfig()
	return nil
}

func (a *App) persistExtraPaths(paths []string) error {
	return a.mutateExtraPaths(func(_ []string) ([]string, error) {
		return paths, nil
	})
}

func (a *App) mutateExtraPaths(mutate func(paths []string) ([]string, error)) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateExtraPathsConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			if next, err := mutate(append([]string(nil), a.cfg.ExtraPaths...)); err == nil {
				a.cfg.ExtraPaths = next
				a.updateManagerConfig()
			}
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	next, err := mutate(append([]string(nil), a.cfg.ExtraPaths...))
	if err != nil {
		return err
	}
	cleaned := make([]string, 0, len(next))
	seen := make(map[string]bool, len(next))
	for _, raw := range next {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	a.cfg.ExtraPaths = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) mutateAgentReview(mutate func(r *config.AgentReviewConfig) error) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateAgentReviewConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			next := a.cfg.AgentReview
			if err := mutate(&next); err == nil {
				a.cfg.AgentReview = next
				split := next.EffectiveViewMode() == "split"
				for _, dv := range a.diffCtrl.views {
					dv.sideBySide = split
				}
				a.updateManagerConfig()
			}
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	next := a.cfg.AgentReview
	if err := mutate(&next); err != nil {
		return err
	}
	a.cfg.AgentReview = next
	split := next.EffectiveViewMode() == "split"
	for _, dv := range a.diffCtrl.views {
		dv.sideBySide = split
	}
	a.updateManagerConfig()
	return nil
}

func (a *App) persistTrustedFolders(folders []string) error {
	cleaned := make([]string, 0, len(folders))
	seen := make(map[string]bool, len(folders))
	for _, raw := range folders {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveTrustedFolders(a.cfg.FilePath, cleaned); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.cfg.TrustedFolders = cleaned
			a.updateManagerConfig()
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	a.cfg.TrustedFolders = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) persistTools(tools map[string]string) error {
	return a.mutateTools(func(m map[string]string) error {
		for k := range m {
			delete(m, k)
		}
		for k, v := range tools {
			m[k] = v
		}
		return nil
	})
}

func (a *App) mutateTools(mutate func(tools map[string]string) error) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateToolsConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.updateManagerConfig()
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	candidate := make(map[string]string, len(a.cfg.Tools))
	for k, v := range a.cfg.Tools {
		candidate[k] = v
	}
	if err := mutate(candidate); err != nil {
		return err
	}
	cleaned := make(map[string]string, len(candidate))
	for rawID, rawCmd := range candidate {
		id := strings.TrimSpace(rawID)
		cmd := strings.TrimSpace(rawCmd)
		if id == "" || cmd == "" {
			continue
		}
		cleaned[id] = cmd
	}
	if err := config.ValidateTools(cleaned); err != nil {
		return err
	}
	a.cfg.Tools = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) persistShellArgs(args []string) error {
	cleaned := make([]string, 0, len(args))
	for _, arg := range args {
		if arg != "" {
			cleaned = append(cleaned, arg)
		}
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveShellArgs(a.cfg.FilePath, cleaned); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.ShellArgs = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) persistAgentSecrets(mutate func(secrets map[string]string) error) error {
	candidate := make(map[string]string, len(a.cfg.AgentSecrets))
	for k, v := range a.cfg.AgentSecrets {
		candidate[k] = v
	}
	if err := mutate(candidate); err != nil {
		return err
	}
	cfgPath := a.cfg.FilePath
	if cfgPath == "" {
		cfgPath = config.ResolveGlobalConfigPath("")
	}
	store, openWarns := config.OpenSecretStore(cfgPath, a.cfg.SecretBackend)
	if err := store.SaveProviders(candidate); err != nil {
		return err
	}
	a.markConfigSelfWrite()
	if a.cfg.FilePath == "" {
		a.cfg.FilePath = cfgPath
	}
	a.cfg.AgentSecrets = candidate
	if len(openWarns) > 0 {
		a.cfg.LoadWarnings = append(a.cfg.LoadWarnings, openWarns...)
		a.Toast("Warning: " + openWarns[0])
	}
	a.updateManagerConfig()
	a.notifyConfigChanged(a.cfg.FilePath)
	return nil
}

func (a *App) persistAgentMCPSecrets(mutate func(mcpSecrets map[string]config.BoundMCPSecret) error) error {
	candidate := config.CloneAgentMCPSecrets(a.cfg.AgentMCPSecrets)
	if candidate == nil {
		candidate = map[string]config.BoundMCPSecret{}
	}
	if err := mutate(candidate); err != nil {
		return err
	}
	cfgPath := a.cfg.FilePath
	if cfgPath == "" {
		cfgPath = config.ResolveGlobalConfigPath("")
	}
	store, openWarns := config.OpenSecretStore(cfgPath, a.cfg.SecretBackend)
	if err := store.SaveMCPSecrets(candidate); err != nil {
		return err
	}
	a.markConfigSelfWrite()
	if a.cfg.FilePath == "" {
		a.cfg.FilePath = cfgPath
	}
	a.cfg.AgentMCPSecrets = candidate
	if len(openWarns) > 0 {
		a.cfg.LoadWarnings = append(a.cfg.LoadWarnings, openWarns...)
		a.Toast("Warning: " + openWarns[0])
	}
	a.updateManagerConfig()
	a.notifyConfigChanged(a.cfg.FilePath)
	return nil
}
