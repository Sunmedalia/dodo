package config

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"dodo/internal/appport"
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

type remoteModelsLoadedMsg struct {
	paneUID string
	res     appport.FetchModelsResult
	err     error
}

type ecoFormKind uint8

const (
	ecoFormNone ecoFormKind = iota
	ecoFormProvider
	ecoFormHook
	ecoFormPath
	ecoFormKeybinding
	ecoFormAccent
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

func (m *Model) upsertProviderCmd(req appport.ProviderUpsertRequest) runtime.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	uid := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := adv.UpsertProvider(ctx, req)
		return configLoadedMsg{paneUID: uid, op: "update", snap: snap, err: err}
	}
}

func (m *Model) deleteProviderCmd(providerID string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	uid := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := adv.DeleteProvider(ctx, providerID)
		return configLoadedMsg{paneUID: uid, op: "update", snap: snap, err: err}
	}
}

func (m *Model) fetchProviderModelsCmd(providerID string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	uid := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := adv.FetchProviderModels(ctx, providerID)
		return remoteModelsLoadedMsg{paneUID: uid, res: res, err: err}
	}
}

func (m *Model) handleEcoMsg(msg runtime.Msg, ctx pane.Context) (runtime.Cmd, bool) {
	switch ev := msg.(type) {
	case ecoLoadedMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setNotice(kit.ToneError, "Ecosystem "+ev.op+" failed: "+ev.err.Error(), ctx)
			return nil, true
		}
		m.eco = ev.eco
		m.ecoLoaded = true
		m.rebuildRows()
		if ev.op != "" && ev.op != "load" {
			m.setNotice(kit.ToneSuccess, "Updated "+ev.op, ctx)
		}
		return nil, true

	case remoteModelsLoadedMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setNotice(kit.ToneError, "Fetch /models failed: "+ev.err.Error(), ctx)
			return nil, true
		}
		if len(ev.res.Models) == 0 {
			m.setNotice(kit.ToneInfo, "No remote models returned for "+ev.res.ProviderID, ctx)
			return nil, true
		}
		ids := make([]string, 0, min(len(ev.res.Models), 50))
		for i := 0; i < len(ev.res.Models) && i < 50; i++ {
			ids = append(ids, ev.res.Models[i].ID)
		}
		m.setNotice(kit.ToneSuccess, fmt.Sprintf("Fetched %d models for %s", len(ev.res.Models), ev.res.ProviderID), ctx)
		return m.upsertProviderCmd(appport.ProviderUpsertRequest{
			ID:        ev.res.ProviderID,
			ModelIDs:  ids,
			MergeOnly: true,
		}), true
	}
	return nil, false
}

func (m *Model) appendEcosystemRows(rows []settingRow) []settingRow {
	if m.advPort() == nil {
		return rows
	}
	eco := m.eco

	// Themes custom accent override.
	rows = append(rows, settingRow{
		id:          "eco:accent",
		section:     secThemes,
		label:       "Custom Accent Color",
		description: "Hex override (#rrggbb) for active theme accent",
		value:       nonEmpty(eco.ThemeAccentOverride, "(theme default)"),
		kind:        rowText,
		modified:    eco.ThemeAccentOverride != "",
	})

	// Secrets 0600 audit under Providers.
	if eco.SecretsPath != "" {
		val := "✓ 0600 ok"
		if !eco.SecretsModeOK {
			val = "⚠ " + eco.SecretsWarning + " (Enter to fix)"
		}
		rows = append(rows, settingRow{
			id:          "eco:secrets_audit",
			section:     secProviders,
			label:       "Secrets File Audit",
			description: eco.SecretsPath,
			value:       val,
			kind:        rowText,
			modified:    !eco.SecretsModeOK,
		})
	}

	// Hooks
	if len(eco.Hooks) == 0 {
		rows = append(rows, settingRow{id: "eco:hooks:empty", section: secHooks, label: "No Lifecycle Hooks", description: "Press 'a' to add a PreToolUse/PostToolUse/PostEdit/Stop hook", kind: rowReadOnly})
	} else {
		for _, h := range eco.Hooks {
			st := "enabled"
			if h.Disabled {
				st = "disabled"
			}
			desc := h.Command
			if h.MatchTool != "" {
				desc = "[" + h.MatchTool + "] " + desc
			}
			rows = append(rows, settingRow{
				id:          fmt.Sprintf("eco:hook:%d", h.Index),
				section:     secHooks,
				label:       h.Event,
				description: desc,
				value:       st,
				boolVal:     !h.Disabled,
				kind:        rowBool,
				modified:    true,
			})
		}
	}

	// MCP & Skills
	for _, srv := range eco.MCPServers {
		st := "enabled"
		if srv.Disabled {
			st = "disabled"
		}
		if !srv.Trusted {
			st += " (untrusted)"
		}
		rows = append(rows, settingRow{
			id:          "eco:mcp:" + srv.ID,
			section:     secMCP,
			label:       "MCP · " + srv.ID,
			description: fmt.Sprintf("%s · %s", nonEmpty(srv.Transport, "stdio"), nonEmpty(srv.Command, srv.URL)),
			value:       st,
			boolVal:     !srv.Disabled,
			kind:        rowBool,
			badge:       srv.Source,
		})
	}
	for _, sk := range eco.Skills {
		st := "enabled"
		if sk.Disabled {
			st = "disabled"
		}
		rows = append(rows, settingRow{
			id:          "eco:skill:" + sk.Name,
			section:     secMCP,
			label:       "Skill · " + sk.Name,
			description: sk.Description,
			value:       st,
			boolVal:     !sk.Disabled,
			kind:        rowBool,
			badge:       sk.Source,
		})
	}
	if len(eco.MCPServers) == 0 && len(eco.Skills) == 0 {
		rows = append(rows, settingRow{id: "eco:mcp:empty", section: secMCP, label: "No MCP Servers or Skills", description: "Configure mcpServers in config.jsonc or .dodo/mcp.json", kind: rowReadOnly})
	}

	// Safety & Extra PATHs
	rows = append(rows,
		settingRow{id: "eco:safety:sandbox", section: secSafety, label: "Sandbox Shell Commands", description: "Restrict agent shell execution inside workspace sandbox", value: boolLabel(eco.SandboxCommands), boolVal: eco.SandboxCommands, kind: rowBool, modified: eco.SandboxCommands},
		settingRow{id: "eco:safety:require_perm", section: secSafety, label: "Require Command Permission", description: "Prompt before running shell commands", value: boolLabel(eco.RequireCmdPermission), boolVal: eco.RequireCmdPermission, kind: rowBool},
		settingRow{id: "eco:safety:sensitive", section: secSafety, label: "Sensitive File Policy", description: "Handling for .env, keys, and credentials", value: nonEmpty(eco.SensitiveFilePolicy, "confirm"), options: []string{"confirm", "block", "allow"}, kind: rowEnum, modified: eco.SensitiveFilePolicy != "" && eco.SensitiveFilePolicy != "confirm"},
	)
	for _, ep := range eco.ExtraPaths {
		rows = append(rows, settingRow{
			id:          "eco:path:" + ep,
			section:     secSafety,
			label:       "PATH · " + ep,
			description: "Extra PATH directory ('a' add, 'd' remove)",
			value:       "active",
			kind:        rowReadOnly,
			modified:    true,
		})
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
		case secProviders:
			fm := kit.NewFormModal(m.paneUID+":provider", "Add / Update LLM Provider")
			fm.Open("Add / Update LLM Provider", "Save", []kit.FormField{
				{ID: "id", Label: "Provider ID", Kind: kit.FieldText, Required: true, Placeholder: "e.g. openai, anthropic, gemini"},
				{ID: "name", Label: "Display Name", Kind: kit.FieldText, Placeholder: "e.g. OpenAI"},
				{ID: "kind", Label: "API Kind", Kind: kit.FieldSelect, Options: []string{"anthropic", "openai-chat", "openai-responses", "gemini"}, Value: "openai-chat"},
				{ID: "base_url", Label: "Base URL (optional)", Kind: kit.FieldText},
				{ID: "api_key_env", Label: "API Key Env Var", Kind: kit.FieldText, Placeholder: "e.g. OPENAI_API_KEY"},
				{ID: "api_key", Label: "API Key (stored in 0600 sidecar)", Kind: kit.FieldText},
				{ID: "models", Label: "Model IDs (comma-separated)", Kind: kit.FieldText, Placeholder: "e.g. gpt-5, gpt-4o"},
			}, nil)
			m.ecoFormKind = ecoFormProvider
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
		case secSafety:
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

	case "d":
		row, ok := m.selectedRow()
		if !ok || row.kind == rowReadOnly {
			return nil, false
		}
		switch {
		case strings.HasPrefix(row.id, "provider:"):
			return m.deleteProviderCmd(strings.TrimPrefix(row.id, "provider:")), true
		case strings.HasPrefix(row.id, "eco:hook:"):
			idx := 0
			_, _ = fmt.Sscanf(strings.TrimPrefix(row.id, "eco:hook:"), "%d", &idx)
			return m.mutateEcosystemCmd("hook", appport.EcosystemMutationRequest{Op: "delete_hook", Index: idx}), true
		case strings.HasPrefix(row.id, "eco:path:"):
			return m.mutateEcosystemCmd("extra PATH", appport.EcosystemMutationRequest{Op: "remove_path", Value: strings.TrimPrefix(row.id, "eco:path:")}), true
		case strings.HasPrefix(row.id, "eco:kb:") && row.id != "eco:kb:empty":
			return m.mutateEcosystemCmd("keybinding", appport.EcosystemMutationRequest{Op: "delete_keybinding", Key: strings.TrimPrefix(row.id, "eco:kb:")}), true
		}

	case "f":
		if row, ok := m.selectedRow(); ok && strings.HasPrefix(row.id, "provider:") {
			pid := strings.TrimPrefix(row.id, "provider:")
			m.setNotice(kit.ToneInfo, "Fetching /models for "+pid+"…", ctx)
			return m.fetchProviderModelsCmd(pid), true
		}
	}
	return nil, false
}

func (m *Model) activateEcoRow(row settingRow, ctx pane.Context) (runtime.Cmd, bool) {
	if row.kind == rowReadOnly || !strings.HasPrefix(row.id, "eco:") || m.advPort() == nil {
		return nil, false
	}
	switch {
	case row.id == "eco:secrets_audit":
		return m.mutateEcosystemCmd("secrets permissions", appport.EcosystemMutationRequest{Op: "fix_secrets_perm"}), true
	case row.id == "eco:accent":
		fm := kit.NewFormModal(m.paneUID+":accent", "Custom Theme Accent")
		fm.Open("Custom Theme Accent", "Save", []kit.FormField{
			{ID: "accent", Label: "Hex Color (#rrggbb, blank to reset)", Kind: kit.FieldText, Value: m.eco.ThemeAccentOverride},
		}, nil)
		m.ecoFormKind = ecoFormAccent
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
		return m.mutateEcosystemCmd("hook", appport.EcosystemMutationRequest{Op: "toggle_hook", Index: idx}), true
	case strings.HasPrefix(row.id, "eco:mcp:") && row.id != "eco:mcp:empty":
		return m.mutateEcosystemCmd("MCP server", appport.EcosystemMutationRequest{Op: "toggle_mcp", Key: strings.TrimPrefix(row.id, "eco:mcp:")}), true
	case strings.HasPrefix(row.id, "eco:skill:"):
		return m.mutateEcosystemCmd("skill", appport.EcosystemMutationRequest{Op: "toggle_skill", Key: strings.TrimPrefix(row.id, "eco:skill:")}), true
	case row.id == "eco:safety:sandbox":
		return m.mutateEcosystemCmd("safety", appport.EcosystemMutationRequest{Op: "set_safety", Key: "sandbox", BoolVal: !row.boolVal}), true
	case row.id == "eco:safety:require_perm":
		return m.mutateEcosystemCmd("safety", appport.EcosystemMutationRequest{Op: "set_safety", Key: "require_cmd_permission", BoolVal: !row.boolVal}), true
	case row.id == "eco:safety:sensitive":
		next := "block"
		if row.value == "block" {
			next = "allow"
		} else if row.value == "allow" {
			next = "confirm"
		}
		return m.mutateEcosystemCmd("safety", appport.EcosystemMutationRequest{Op: "set_safety", Key: "sensitive_file_policy", Value: next}), true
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
	m.ecoFormKind = ecoFormNone
	m.editForm = nil
	switch kind {
	case ecoFormProvider:
		var mids []string
		for _, part := range strings.Split(res.Values["models"], ",") {
			if p := strings.TrimSpace(part); p != "" {
				mids = append(mids, p)
			}
		}
		return m.upsertProviderCmd(appport.ProviderUpsertRequest{
			ID:        strings.TrimSpace(res.Values["id"]),
			Name:      strings.TrimSpace(res.Values["name"]),
			Kind:      strings.TrimSpace(res.Values["kind"]),
			BaseURL:   strings.TrimSpace(res.Values["base_url"]),
			APIKeyEnv: strings.TrimSpace(res.Values["api_key_env"]),
			APIKey:    strings.TrimSpace(res.Values["api_key"]),
			ModelIDs:  mids,
		}), true
	case ecoFormHook:
		return m.mutateEcosystemCmd("hook", appport.EcosystemMutationRequest{
			Op:        "add_hook",
			Key:       strings.TrimSpace(res.Values["event"]),
			Secondary: strings.TrimSpace(res.Values["match"]),
			Value:     strings.TrimSpace(res.Values["command"]),
		}), true
	case ecoFormPath:
		return m.mutateEcosystemCmd("extra PATH", appport.EcosystemMutationRequest{
			Op:    "add_path",
			Value: strings.TrimSpace(res.Values["path"]),
		}), true
	case ecoFormKeybinding:
		return m.mutateEcosystemCmd("keybinding", appport.EcosystemMutationRequest{
			Op:    "set_keybinding",
			Key:   strings.TrimSpace(res.Values["chord"]),
			Value: strings.TrimSpace(res.Values["action"]),
		}), true
	case ecoFormAccent:
		return m.mutateEcosystemCmd("theme accent", appport.EcosystemMutationRequest{
			Op:    "set_accent",
			Value: strings.TrimSpace(res.Values["accent"]),
		}), true
	}
	return nil, true
}
