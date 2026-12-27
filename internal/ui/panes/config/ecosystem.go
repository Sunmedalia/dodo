package config

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

type ecoLoadedMsg struct {
	paneUID string
	op      string
	eco     appport.EcosystemSnapshot
	err     error
}

type ecoFormKind uint8

const (
	ecoFormNone ecoFormKind = iota
	ecoFormHook
	ecoFormHookEdit
	ecoFormPath
	ecoFormTool
	ecoFormTrustedFolder
	ecoFormKeybinding
)

func (m *Model) advPort() appport.ConfigAdvancedPort {
	if m == nil || m.port == nil {
		return nil
	}
	adv, _ := m.port.(appport.ConfigAdvancedPort)
	return adv
}

func (m *Model) loadEcosystemCmd(op string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	uid := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		eco, err := adv.InspectEcosystem(ctx)
		return ecoLoadedMsg{paneUID: uid, op: op, eco: eco, err: err}
	}
}

func (m *Model) mutateEcosystemCmd(opLabel string, req appport.EcosystemMutationRequest) runtime.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	uid := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		eco, err := adv.MutateEcosystem(ctx, req)
		return ecoLoadedMsg{paneUID: uid, op: opLabel, eco: eco, err: err}
	}
}

func (m *Model) handleEcoMsg(msg runtime.Msg, ctx pane.Context) (runtime.Cmd, bool) {
	switch ev := msg.(type) {
	case ecoLoadedMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setNotice(kit.ToneError, "Settings "+ev.op+" failed: "+ev.err.Error(), ctx)
			return nil, true
		}
		m.eco = ev.eco
		m.ecoLoaded = true
		m.rebuildRows()
		m.syncThemePreview(ctx)
		if ev.op == "diagnostics" {
			if m.confirmModal != nil && m.confirmKind == "diagnostics" {
				m.openHookDiagnosticsModal(m.activeHookScope())
			}
			return nil, true
		}
		if ev.op != "" && ev.op != "load" {
			m.setNotice(kit.ToneSuccess, "Updated "+ev.op, ctx)
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) appendEcosystemRows(rows []settingRow) []settingRow {
	if m.advPort() == nil {
		return rows
	}
	eco := m.eco

	// Workspace: Trusted folders list
	for _, folder := range eco.TrustedFolders {
		rows = append(rows, settingRow{
			id:          "eco:trusted:" + folder,
			section:     secWorkspace,
			label:       "Trusted · " + folder,
			description: "Press 'a' to trust another folder, 'd' to remove",
			value:       "trusted",
			kind:        rowReadOnly,
			modified:    true,
		})
	}

	// Hooks: External CLI Harness Bridges (user / project scope)
	scope := m.hookScope
	if scope == "" {
		scope = "user"
	}
	rows = append(rows, settingRow{
		id:          "eco:ext_scope",
		section:     secHooks,
		label:       "External Hook Scope",
		description: "Install CLI harness bridges globally (user) or in workspace (project)",
		value:       scope,
		options:     []string{"user", "project"},
		kind:        rowEnum,
		modified:    scope == "project",
	})
	for _, h := range eco.ExternalHarnesses {
		if h.Scope != scope {
			continue
		}
		val := "not installed"
		rowKind := rowBool
		if !h.SupportsHook {
			rowKind = rowReadOnly
			if h.Detected {
				val = "detected"
			} else {
				val = "unsupported"
			}
		} else if h.NeedsRepair {
			val = "⚠ repair (Enter)"
		} else if h.Hooked {
			val = "✓ hooked"
		} else if h.Detected {
			val = "detected (Enter install)"
		}
		desc := h.SettingsPath
		if desc == "" {
			desc = h.Note
		}
		if len(h.HookIssues) > 0 {
			desc = h.HookIssues[0]
		}
		rows = append(rows, settingRow{
			id:          "eco:ext_hook:" + h.ID,
			section:     secHooks,
			label:       "CLI · " + nonEmpty(h.Name, h.ID),
			description: desc,
			value:       val,
			boolVal:     h.SupportsHook && h.Hooked && !h.NeedsRepair,
			kind:        rowKind,
			badge:       scope,
			modified:    h.Hooked,
		})
	}

	// Hooks: Dodo Lifecycle Hooks
	if len(eco.Hooks) == 0 {
		rows = append(rows, settingRow{id: "eco:hooks:empty", section: secHooks, label: "No Lifecycle Hooks", description: "Press 'a' to add a PreToolUse/PostToolUse/PostEdit/Stop hook", kind: rowReadOnly})
	} else {
		for _, h := range eco.Hooks {
			st := "enabled"
			if h.Disabled {
				st = "disabled"
			}
			desc := textutil.FormatShellCommand(h.Command, h.Args)
			if h.MatchTool != "" {
				desc = "[" + h.MatchTool + "] " + desc
			}
			if h.TimeoutSec > 0 {
				desc += fmt.Sprintf(" · %ds", h.TimeoutSec)
			}
			srcTag := ""
			if h.Source == "project" {
				srcTag = "[project]"
				desc += " · defined in project config"
			} else {
				desc += " (Enter toggle · e edit · d delete)"
			}
			rows = append(rows, settingRow{
				id:          fmt.Sprintf("eco:hook:%d", h.Index),
				section:     secHooks,
				label:       "Lifecycle · " + h.Event,
				description: desc,
				value:       st,
				boolVal:     !h.Disabled,
				kind:        rowBool,
				badge:       srcTag,
				sourceTag:   srcTag,
				modified:    true,
			})
		}
	}
	rows = append(rows, m.bulkHookRows()...)

	// PATH & Tools
	if len(eco.ExtraPaths) == 0 {
		rows = append(rows, settingRow{id: "eco:path:empty", section: secPaths, label: "No Extra PATH Entries", description: "Press 'a' to add an extra PATH directory", kind: rowReadOnly})
	} else {
		for _, ep := range eco.ExtraPaths {
			rows = append(rows, settingRow{
				id:          "eco:path:" + ep,
				section:     secPaths,
				label:       "PATH · " + ep,
				description: "Extra PATH directory ('a' add, 'd' remove)",
				value:       "active",
				kind:        rowReadOnly,
				modified:    true,
			})
		}
	}
	if len(eco.Tools) == 0 {
		rows = append(rows, settingRow{id: "eco:tool:empty", section: secPaths, label: "No Tool Binary Overrides", description: "Press 't' to override a tool binary (e.g. git, rg, gh)", kind: rowReadOnly})
	} else {
		toolNames := make([]string, 0, len(eco.Tools))
		for k := range eco.Tools {
			toolNames = append(toolNames, k)
		}
		sort.Strings(toolNames)
		for _, k := range toolNames {
			rows = append(rows, settingRow{
				id:          "eco:tool:" + k,
				section:     secPaths,
				label:       "Tool · " + k,
				description: "Binary override (Enter edit · d remove)",
				value:       eco.Tools[k],
				kind:        rowText,
				modified:    true,
			})
		}
	}

	// Keybindings
	if len(eco.Keybindings) == 0 {
		rows = append(rows, settingRow{id: "eco:kb:empty", section: secKeybindings, label: "No Custom Keybindings", description: "Press 'a' to add a custom chord override (e.g. ctrl+a -> app.prefix)", kind: rowReadOnly})
	} else {
		keys := make([]string, 0, len(eco.Keybindings))
		for k := range eco.Keybindings {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			rows = append(rows, settingRow{
				id:          "eco:kb:" + k,
				section:     secKeybindings,
				label:       k,
				description: "Custom keybinding override ('a' add, 'd' delete)",
				value:       eco.Keybindings[k],
				kind:        rowText,
				modified:    true,
			})
		}
	}

	return rows
}

func (m *Model) handleEcoKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if m.advPort() == nil {
		return nil, false
	}
	switch name {
	case "a":
		switch m.section {
		case secWorkspace:
			fm := kit.NewFormModal(m.paneUID+":trusted", "Add Trusted Folder")
			fm.Open("Add Trusted Folder", "Trust", []kit.FormField{
				{ID: "folder", Label: "Folder Path", Kind: kit.FieldText, Required: true, Placeholder: "/path/to/repo"},
			}, nil)
			m.ecoFormKind = ecoFormTrustedFolder
			m.editForm = fm
			return nil, true
		case secHooks:
			fm := kit.NewFormModal(m.paneUID+":hook", "Add Lifecycle Hook")
			fm.Open("Add Lifecycle Hook", "Add", []kit.FormField{
				{ID: "event", Label: "Event", Kind: kit.FieldSelect, Options: []string{"PreToolUse", "PostToolUse", "PostEdit", "Stop"}, Value: "PostEdit"},
				{ID: "match", Label: "Match Tool (optional)", Kind: kit.FieldText, Placeholder: "* or edit_file"},
				{ID: "command", Label: "Command", Kind: kit.FieldText, Required: true, Placeholder: "e.g. gofmt -w ."},
			}, nil)
			m.ecoFormKind = ecoFormHook
			m.editForm = fm
			return nil, true
		case secPaths:
			fm := kit.NewFormModal(m.paneUID+":path", "Add Extra PATH")
			fm.Open("Add Extra PATH Directory", "Add", []kit.FormField{
				{ID: "path", Label: "Directory Path", Kind: kit.FieldText, Required: true, Placeholder: "/opt/homebrew/bin"},
			}, nil)
			m.ecoFormKind = ecoFormPath
			m.editForm = fm
			return nil, true
		case secKeybindings:
			fm := kit.NewFormModal(m.paneUID+":kb", "Set Keybinding Override")
			fm.Open("Set Keybinding Override", "Save", []kit.FormField{
				{ID: "chord", Label: "Key / Chord", Kind: kit.FieldText, Required: true, Placeholder: "e.g. ctrl+b>v or prefix"},
				{ID: "action", Label: "Action (or 'unbind')", Kind: kit.FieldText, Required: true, Placeholder: "e.g. split_right_terminal"},
			}, nil)
			m.ecoFormKind = ecoFormKeybinding
			m.editForm = fm
			return nil, true
		}

	case "t":
		if m.section == secPaths {
			fm := kit.NewFormModal(m.paneUID+":tool", "Set Tool Binary Override")
			fm.Open("Set Tool Binary Override", "Save", []kit.FormField{
				{ID: "name", Label: "Tool Name", Kind: kit.FieldText, Required: true, Placeholder: "git, rg, gh"},
				{ID: "path", Label: "Executable Path", Kind: kit.FieldText, Required: true, Placeholder: "/opt/homebrew/bin/rg"},
			}, nil)
			m.ecoFormKind = ecoFormTool
			m.editForm = fm
			return nil, true
		}

	case "e":
		if row, ok := m.selectedRow(); ok && strings.HasPrefix(row.id, "eco:hook:") {
			idx := 0
			_, _ = fmt.Sscanf(strings.TrimPrefix(row.id, "eco:hook:"), "%d", &idx)
			if idx >= 0 && idx < len(m.eco.Hooks) {
				h := m.eco.Hooks[idx]
				if h.Source == "project" {
					m.setNotice(kit.ToneInfo, "Hook is defined in project config — edit project config directly", ctx)
					return nil, true
				}
				fm := kit.NewFormModal(m.paneUID+":hook_edit", "Edit Lifecycle Hook")
				fm.Open("Edit Lifecycle Hook", "Save", []kit.FormField{
					{ID: "event", Label: "Event", Kind: kit.FieldSelect, Options: []string{"PreToolUse", "PostToolUse", "PostEdit", "Stop"}, Value: h.Event},
					{ID: "match", Label: "Match Tool (optional)", Kind: kit.FieldText, Value: h.MatchTool},
					{ID: "command", Label: "Command", Kind: kit.FieldText, Required: true, Value: textutil.FormatShellCommand(h.Command, h.Args)},
					{ID: "timeout", Label: "Timeout Seconds (0-120)", Kind: kit.FieldText, Value: strconv.Itoa(h.TimeoutSec)},
				}, nil)
				m.ecoEditIdx = idx
				m.ecoFormKind = ecoFormHookEdit
				m.editForm = fm
				return nil, true
			}
		}

	case "d", "delete":
		row, ok := m.selectedRow()
		if !ok {
			return nil, false
		}
		if strings.HasPrefix(row.id, "eco:hook:") && row.id != "eco:hooks:empty" {
			idx := 0
			_, _ = fmt.Sscanf(strings.TrimPrefix(row.id, "eco:hook:"), "%d", &idx)
			if idx >= 0 && idx < len(m.eco.Hooks) && m.eco.Hooks[idx].Source == "project" {
				m.setNotice(kit.ToneInfo, "Hook is defined in project config — edit project config directly", ctx)
				return nil, true
			}
		}
		if m.confirmDeleteEcoRow(row) {
			return nil, true
		}
	}
	_ = ctx
	return nil, false
}

func (m *Model) activateEcoRow(row settingRow, ctx pane.Context) (runtime.Cmd, bool) {
	if !strings.HasPrefix(row.id, "eco:") || m.advPort() == nil {
		return nil, false
	}
	if cmd, handled := m.activateBulkHookRow(row, ctx); handled {
		return cmd, true
	}
	switch {
	case strings.HasPrefix(row.id, "eco:trusted:"):
		folder := strings.TrimPrefix(row.id, "eco:trusted:")
		if folder != "" && ctx.CopyText != nil {
			ctx.CopyText(folder)
			m.setNotice(kit.ToneInfo, "Copied "+folder, ctx)
		}
		return nil, true
	case strings.HasPrefix(row.id, "eco:path:") && row.id != "eco:path:empty":
		p := strings.TrimPrefix(row.id, "eco:path:")
		if p != "" && ctx.CopyText != nil {
			ctx.CopyText(p)
			m.setNotice(kit.ToneInfo, "Copied "+p, ctx)
		}
		return nil, true
	case row.id == "eco:ext_scope":
		if m.hookScope == "project" {
			m.hookScope = "user"
		} else {
			m.hookScope = "project"
		}
		m.rebuildRows()
		return nil, true
	case strings.HasPrefix(row.id, "eco:ext_hook:"):
		scope := m.activeHookScope()
		agentID := strings.TrimPrefix(row.id, "eco:ext_hook:")
		if h, ok := m.findExternalHarness(agentID, scope); ok {
			if !h.SupportsHook {
				m.setNotice(kit.ToneInfo, nonEmpty(h.Name, h.ID)+" does not support automatic Dodo hooks (run in a terminal pane)", ctx)
				return nil, true
			}
			if h.Hooked && h.NeedsRepair {
				m.openManageRepairHookModal(h, scope)
				return nil, true
			}
			if h.Hooked {
				m.confirmDeleteExternalHook(h, scope)
				return nil, true
			}
		} else if row.boolVal {
			m.confirmDeleteEcoRow(row)
			return nil, true
		}
		return m.mutateEcosystemCmd("external hook", appport.EcosystemMutationRequest{
			Op:        "install_ext_hook",
			Key:       agentID,
			Secondary: scope,
		}), true
	case strings.HasPrefix(row.id, "eco:tool:") && row.id != "eco:tool:empty":
		name := strings.TrimPrefix(row.id, "eco:tool:")
		fm := kit.NewFormModal(m.paneUID+":tool", "Edit Tool Override")
		fm.Open("Edit Tool Override", "Save", []kit.FormField{
			{ID: "name", Label: "Tool Name", Kind: kit.FieldText, Required: true, Value: name},
			{ID: "path", Label: "Executable Path (blank to delete)", Kind: kit.FieldText, Value: row.value},
		}, nil)
		m.ecoFormKind = ecoFormTool
		m.editForm = fm
		return nil, true
	case strings.HasPrefix(row.id, "eco:kb:") && row.id != "eco:kb:empty":
		chord := strings.TrimPrefix(row.id, "eco:kb:")
		fm := kit.NewFormModal(m.paneUID+":kb", "Edit Keybinding Override")
		fm.Open("Edit Keybinding Override", "Save", []kit.FormField{
			{ID: "chord", Label: "Key / Chord", Kind: kit.FieldText, Required: true, Value: chord},
			{ID: "action", Label: "Action (or 'unbind')", Kind: kit.FieldText, Required: true, Value: row.value},
		}, nil)
		m.ecoFormKind = ecoFormKeybinding
		m.editForm = fm
		return nil, true
	case strings.HasPrefix(row.id, "eco:hook:") && row.id != "eco:hooks:empty":
		idx := 0
		_, _ = fmt.Sscanf(strings.TrimPrefix(row.id, "eco:hook:"), "%d", &idx)
		if idx >= 0 && idx < len(m.eco.Hooks) && m.eco.Hooks[idx].Source == "project" {
			m.setNotice(kit.ToneInfo, "Hook is defined in project config — edit project config directly", ctx)
			return nil, true
		}
		return m.mutateEcosystemCmd("hook", appport.EcosystemMutationRequest{Op: "toggle_hook", Index: idx}), true
	}
	_ = ctx
	return nil, false
}

func (m *Model) finishEcoForm(res kit.FormResult) (runtime.Cmd, bool) {
	if m.ecoFormKind == ecoFormNone {
		return nil, false
	}
	if res.Canceled {
		m.ecoFormKind = ecoFormNone
		m.editForm = nil
		return nil, true
	}
	if !res.Submitted {
		return nil, true
	}
	kind := m.ecoFormKind
	if kind == ecoFormHookEdit {
		if rawTO := strings.TrimSpace(res.Values["timeout"]); rawTO != "" {
			sec, err := strconv.Atoi(rawTO)
			if err != nil || sec < 0 || sec > 120 {
				if m.editForm != nil {
					m.editForm.Error = "Timeout must be an integer between 0 and 120 seconds"
				}
				return nil, true
			}
		}
	}
	m.ecoFormKind = ecoFormNone
	m.editForm = nil
	switch kind {
	case ecoFormHook:
		cmdBin, args := textutil.SplitShellCommand(strings.TrimSpace(res.Values["command"]))
		matchTool := strings.TrimSpace(res.Values["match"])
		if matchTool == "*" {
			matchTool = ""
		}
		return m.mutateEcosystemCmd("hook", appport.EcosystemMutationRequest{
			Op:        "add_hook",
			Key:       strings.TrimSpace(res.Values["event"]),
			Secondary: matchTool,
			Value:     cmdBin,
			Args:      args,
		}), true
	case ecoFormHookEdit:
		cmdBin, args := textutil.SplitShellCommand(strings.TrimSpace(res.Values["command"]))
		matchTool := strings.TrimSpace(res.Values["match"])
		if matchTool == "*" {
			matchTool = ""
		}
		return m.mutateEcosystemCmd("hook", appport.EcosystemMutationRequest{
			Op:        "update_hook",
			Index:     m.ecoEditIdx,
			Key:       strings.TrimSpace(res.Values["event"]),
			Secondary: matchTool,
			Value:     cmdBin,
			Args:      args,
			Tertiary:  strings.TrimSpace(res.Values["timeout"]),
		}), true
	case ecoFormPath:
		return m.mutateEcosystemCmd("extra PATH", appport.EcosystemMutationRequest{
			Op:    "add_path",
			Value: strings.TrimSpace(res.Values["path"]),
		}), true
	case ecoFormTool:
		return m.mutateEcosystemCmd("tool override", appport.EcosystemMutationRequest{
			Op:    "set_tool",
			Key:   strings.TrimSpace(res.Values["name"]),
			Value: strings.TrimSpace(res.Values["path"]),
		}), true
	case ecoFormTrustedFolder:
		return m.mutateEcosystemCmd("trusted folder", appport.EcosystemMutationRequest{
			Op:    "add_trusted_folder",
			Value: strings.TrimSpace(res.Values["folder"]),
		}), true
	case ecoFormKeybinding:
		return m.mutateEcosystemCmd("keybinding", appport.EcosystemMutationRequest{
			Op:    "set_keybinding",
			Key:   strings.TrimSpace(res.Values["chord"]),
			Value: strings.TrimSpace(res.Values["action"]),
		}), true
	}
	return nil, true
}
