package config

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) activeHookScope() string {
	if m.hookScope == "project" {
		return "project"
	}
	return "user"
}

func (m *Model) bulkHookRows() []settingRow {
	scope := m.activeHookScope()
	detectedCount := 0
	hookedCount := 0
	repairCount := 0
	for _, h := range m.eco.ExternalHarnesses {
		if h.Scope != scope || !h.SupportsHook {
			continue
		}
		if h.Detected {
			detectedCount++
		}
		if h.Hooked {
			hookedCount++
		}
		if h.NeedsRepair {
			repairCount++
		}
	}

	repairVal := "all healthy"
	if repairCount > 0 {
		repairVal = fmt.Sprintf("%d need repair", repairCount)
	}
	installVal := fmt.Sprintf("%d detected", detectedCount)
	uninstallVal := fmt.Sprintf("%d installed", hookedCount)
	return []settingRow{
		{
			id:          "eco:ext_repair_all",
			section:     secHooks,
			label:       "Hooks · Repair All Installed",
			description: "Re-sync Dodo bridge entries in all hooked CLI configs (" + scope + " scope)",
			value:       repairVal,
			kind:        rowText,
			modified:    repairCount > 0,
		},
		{
			id:          "eco:ext_install_all",
			section:     secHooks,
			label:       "Hooks · Install All Detected",
			description: "Install Dodo hooks for all detected CLIs in " + scope + " scope",
			value:       installVal,
			kind:        rowText,
		},
		{
			id:          "eco:ext_test",
			section:     secHooks,
			label:       "Hooks · Test & Diagnostics",
			description: "Inspect external CLI detection, hook health, and config paths",
			value:       "Inspect…",
			kind:        rowText,
		},
		{
			id:          "eco:ext_uninstall_all",
			section:     secHooks,
			label:       "Hooks · Uninstall All Hooks",
			description: "Remove Dodo bridge hooks from all external CLIs (" + scope + " scope)",
			value:       uninstallVal,
			kind:        rowText,
			modified:    hookedCount > 0,
		},
	}
}

func (m *Model) findExternalHarness(agentID, scope string) (appport.EcosystemExternalHarnessInfo, bool) {
	for _, h := range m.eco.ExternalHarnesses {
		if h.Scope == scope && strings.EqualFold(h.ID, agentID) {
			return h, true
		}
	}
	return appport.EcosystemExternalHarnessInfo{}, false
}

func (m *Model) confirmEcosystemMutation(title, msg string, details []string, confirmLabel string, req appport.EcosystemMutationRequest, opLabel string) {
	if m.confirmModal == nil {
		m.confirmModal = kit.NewConfirmModal(m.paneUID+":confirm", title, msg)
	}
	m.confirmKind = "mutate"
	m.confirmHarness = nil
	m.confirmScope = ""
	m.confirmReq = &req
	m.confirmLabel = opLabel
	m.confirmModal.Open(title, msg, details, opLabel,
		kit.ConfirmOption{ID: "confirm", Key: "y", Label: confirmLabel, Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
}

func (m *Model) confirmDeleteExternalHook(h appport.EcosystemExternalHarnessInfo, scope string) {
	name := nonEmpty(h.Name, h.ID)
	details := []string{
		fmt.Sprintf("Target: %s (%s scope)", name, scope),
	}
	if h.SettingsPath != "" {
		details = append(details, "File:   "+h.SettingsPath)
	}
	if h.UninstallRemoved > 0 {
		details = append(details, fmt.Sprintf("Will remove %d Dodo hook(s): %s", h.UninstallRemoved, strings.Join(h.UninstallEvents, ", ")))
	} else if len(h.HookEvents) > 0 {
		details = append(details, "Events: "+strings.Join(h.HookEvents, ", "))
	}
	if h.UninstallCommand != "" {
		details = append(details, "Command: "+h.UninstallCommand)
	}
	if h.UninstallPreservedUser {
		details = append(details, "(Other user settings & custom hooks will be preserved.)")
	}
	if h.UninstallSkippedCombined > 0 {
		details = append(details, fmt.Sprintf("Note: %d combined shell command(s) will be kept untouched.", h.UninstallSkippedCombined))
	}
	confirmLbl := "Uninstall"
	if h.UninstallRemoved > 0 {
		confirmLbl = fmt.Sprintf("Remove %d hook(s)", h.UninstallRemoved)
	}
	m.confirmEcosystemMutation(
		"Uninstall External Hook",
		fmt.Sprintf("Remove Dodo hooks for %s (%s scope)?", name, scope),
		details,
		confirmLbl,
		appport.EcosystemMutationRequest{Op: "uninstall_ext_hook", Key: h.ID, Secondary: scope},
		"external hook",
	)
}

func (m *Model) openManageRepairHookModal(h appport.EcosystemExternalHarnessInfo, scope string) {
	name := nonEmpty(h.Name, h.ID)
	details := []string{
		fmt.Sprintf("Target: %s (%s scope)", name, scope),
	}
	if h.SettingsPath != "" {
		details = append(details, "File:   "+h.SettingsPath)
	}
	if len(h.HookIssues) > 0 {
		details = append(details, "Detected issue(s):")
		for _, issue := range h.HookIssues {
			details = append(details, "  ! "+issue)
		}
	}
	if m.confirmModal == nil {
		m.confirmModal = kit.NewConfirmModal(m.paneUID+":confirm", "Manage "+name+" Hooks", "")
	}
	cp := h
	m.confirmKind = "repair_hook"
	m.confirmHarness = &cp
	m.confirmScope = scope
	m.confirmReq = nil
	m.confirmLabel = ""
	m.confirmModal.Open(
		"Manage "+name+" Hooks",
		"Choose an action for this outdated external CLI hook:",
		details,
		nil,
		kit.ConfirmOption{ID: "repair", Key: "r", Label: "Repair / Upgrade", Tone: kit.ToneAccent, Primary: true},
		kit.ConfirmOption{ID: "diagnostics", Key: "t", Label: "Diagnostics", Tone: kit.ToneInfo},
		kit.ConfirmOption{ID: "uninstall", Key: "u", Label: "Uninstall…", Tone: kit.ToneError},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
}

func (m *Model) confirmDeleteEcoRow(row settingRow) bool {
	scope := m.activeHookScope()
	switch {
	case strings.HasPrefix(row.id, "eco:ext_hook:"):
		agentID := strings.TrimPrefix(row.id, "eco:ext_hook:")
		if h, ok := m.findExternalHarness(agentID, scope); ok {
			if !h.SupportsHook || !h.Hooked {
				return false
			}
			m.confirmDeleteExternalHook(h, scope)
			return true
		}
		m.confirmEcosystemMutation(
			"Uninstall External Hook",
			fmt.Sprintf("Remove Dodo hook for %s (%s scope)?", agentID, scope),
			[]string{row.description},
			"Uninstall",
			appport.EcosystemMutationRequest{Op: "uninstall_ext_hook", Key: agentID, Secondary: scope},
			"external hook",
		)
		return true
	case strings.HasPrefix(row.id, "eco:hook:") && row.id != "eco:hooks:empty":
		idx := 0
		_, _ = fmt.Sscanf(strings.TrimPrefix(row.id, "eco:hook:"), "%d", &idx)
		m.confirmEcosystemMutation(
			"Delete Lifecycle Hook",
			fmt.Sprintf("Delete %s?", row.label),
			[]string{row.description},
			"Delete",
			appport.EcosystemMutationRequest{Op: "delete_hook", Index: idx},
			"hook",
		)
		return true
	case strings.HasPrefix(row.id, "eco:path:") && row.id != "eco:path:empty":
		p := strings.TrimPrefix(row.id, "eco:path:")
		m.confirmEcosystemMutation(
			"Remove Extra PATH",
			"Remove extra PATH directory?",
			[]string{p},
			"Remove",
			appport.EcosystemMutationRequest{Op: "remove_path", Value: p},
			"extra PATH",
		)
		return true
	case strings.HasPrefix(row.id, "eco:tool:") && row.id != "eco:tool:empty":
		k := strings.TrimPrefix(row.id, "eco:tool:")
		m.confirmEcosystemMutation(
			"Remove Tool Override",
			fmt.Sprintf("Remove override for %q?", k),
			[]string{row.value},
			"Remove",
			appport.EcosystemMutationRequest{Op: "delete_tool", Key: k},
			"tool override",
		)
		return true
	case strings.HasPrefix(row.id, "eco:trusted:"):
		folder := strings.TrimPrefix(row.id, "eco:trusted:")
		m.confirmEcosystemMutation(
			"Remove Trusted Folder",
			"Stop auto-trusting this folder?",
			[]string{folder},
			"Remove",
			appport.EcosystemMutationRequest{Op: "remove_trusted_folder", Value: folder},
			"trusted folder",
		)
		return true
	case strings.HasPrefix(row.id, "eco:kb:") && row.id != "eco:kb:empty":
		k := strings.TrimPrefix(row.id, "eco:kb:")
		m.confirmEcosystemMutation(
			"Delete Keybinding Override",
			fmt.Sprintf("Remove custom keybinding for %q?", k),
			[]string{k + " -> " + row.value},
			"Delete",
			appport.EcosystemMutationRequest{Op: "delete_keybinding", Key: k},
			"keybinding",
		)
		return true
	}
	return false
}

func (m *Model) activateBulkHookRow(row settingRow, ctx pane.Context) (runtime.Cmd, bool) {
	scope := m.activeHookScope()
	switch row.id {
	case "eco:ext_repair_all":
		return m.mutateEcosystemCmd("repair external hooks", appport.EcosystemMutationRequest{
			Op:        "repair_all_ext_hooks",
			Secondary: scope,
		}), true
	case "eco:ext_install_all":
		return m.mutateEcosystemCmd("install all external hooks", appport.EcosystemMutationRequest{
			Op:        "install_all_ext_hooks",
			Secondary: scope,
		}), true
	case "eco:ext_uninstall_all":
		m.confirmEcosystemMutation(
			"Uninstall All External Hooks",
			fmt.Sprintf("Remove all Dodo external CLI hooks in %s scope?", scope),
			[]string{"Hooked external CLIs will stop sending Dodo readiness and status events."},
			"Uninstall All",
			appport.EcosystemMutationRequest{Op: "uninstall_all_ext_hooks", Secondary: scope},
			"uninstall all external hooks",
		)
		return nil, true
	case "eco:ext_test":
		m.openHookDiagnosticsModal(scope)
		return m.loadEcosystemCmd("diagnostics"), true
	}
	_ = ctx
	return nil, false
}

func (m *Model) openHookDiagnosticsModal(scope string) {
	var details []string
	if m.eco.DaemonActive {
		details = append(details, "[OK] Dodo daemon active (external hooks can reach this session)")
	} else {
		details = append(details, "! Running without daemon: external hooks cannot connect")
	}
	for _, h := range m.eco.ExternalHarnesses {
		if h.Scope != scope {
			continue
		}
		state := "not detected"
		switch {
		case !h.SupportsHook:
			state = "unsupported"
		case h.NeedsRepair:
			state = "NEEDS REPAIR"
		case h.Hooked:
			if len(h.HookEvents) > 0 {
				state = fmt.Sprintf("OK (hooked · %d event(s))", len(h.HookEvents))
			} else {
				state = "OK (hooked)"
			}
		case h.Detected:
			state = "detected, not hooked"
		}
		line := fmt.Sprintf("%-14s [%s]", nonEmpty(h.Name, h.ID), state)
		if h.SettingsPath != "" {
			line += " · " + h.SettingsPath
		}
		details = append(details, line)
		for _, issue := range h.HookIssues {
			details = append(details, "  ! "+issue)
		}
		if h.Note != "" {
			details = append(details, "  - "+h.Note)
		}
	}
	if len(details) <= 1 {
		details = append(details, "No external CLI harnesses reported in "+scope+" scope.")
	}
	details = append(details, "(Tip: run `dodo hook test claude` in terminal for a full live round-trip.)")
	if m.confirmModal == nil {
		m.confirmModal = kit.NewConfirmModal(m.paneUID+":confirm", "External Hook Diagnostics", "")
	}
	m.confirmKind = "diagnostics"
	m.confirmHarness = nil
	m.confirmScope = scope
	m.confirmReq = nil
	m.confirmLabel = ""
	m.confirmModal.Open(
		"External Hook Diagnostics ("+scope+")",
		"Inspected external CLI hook integrations:",
		details,
		nil,
		kit.ConfirmOption{ID: "close", Key: "enter", Label: "Close", Tone: kit.ToneAccent, Primary: true},
	)
}

func (m *Model) handleConfirmResult(res kit.ConfirmResult, ctx pane.Context) runtime.Cmd {
	if res.Canceled {
		m.confirmModal = nil
		m.confirmKind = ""
		m.confirmHarness = nil
		m.confirmScope = ""
		m.confirmReq = nil
		m.confirmLabel = ""
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	kind := m.confirmKind
	harness := m.confirmHarness
	scope := m.confirmScope
	req := m.confirmReq
	label := m.confirmLabel
	m.confirmModal = nil
	m.confirmKind = ""
	m.confirmHarness = nil
	m.confirmScope = ""
	m.confirmReq = nil
	m.confirmLabel = ""

	if kind == "delete_bot_key" {
		if res.OptionID == "confirm" {
			return m.deleteBotAPIKeyCmd()
		}
		return nil
	}
	if kind == "repair_hook" && harness != nil {
		switch res.OptionID {
		case "repair":
			return m.mutateEcosystemCmd("repair external hook", appport.EcosystemMutationRequest{
				Op:        "install_ext_hook",
				Key:       harness.ID,
				Secondary: scope,
			})
		case "diagnostics":
			m.openHookDiagnosticsModal(scope)
			return m.loadEcosystemCmd("diagnostics")
		case "uninstall":
			m.confirmDeleteExternalHook(*harness, scope)
			return nil
		}
		return nil
	}
	if res.OptionID != "confirm" || req == nil {
		return nil
	}
	_ = ctx
	return m.mutateEcosystemCmd(label, *req)
}
