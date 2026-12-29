package config

import (
	"context"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

type botKeyUpdatedMsg struct {
	paneUID string
	op      string
	info    appport.BotConfigInfo
	err     error
}

func (m *Model) appendBotRows(rows []settingRow, srcBadge func(string) string) []settingRow {
	b := m.snap.Bot
	enabled := b.Enabled
	permMode := appport.NormalizeBotPermissionMode(b.PermissionMode)
	confirmDestructive := b.ConfirmDestructive
	if !m.hasLoaded {
		enabled = true
		permMode = appport.BotPermBypass
		confirmDestructive = false
	}
	keyVal := "(not set)"
	if b.HasAPIKey {
		if b.KeySource != "" {
			keyVal = "configured (" + b.KeySource + ")"
		} else {
			keyVal = "configured"
		}
	}
	maxSteps := b.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 20
	}
	timeoutSec := b.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 120
	}
	rows = append(rows,
		settingRow{
			id:          "bot:enabled",
			section:     secBot,
			label:       "Bot Enabled",
			description: "Enable the lightweight Dodo Operator Bot (^B b / Alt+B / dodo bot)",
			value:       boolLabel(enabled),
			boolVal:     enabled,
			kind:        rowBool,
			modified:    !enabled,
			badge:       srcBadge("bot.enabled"),
			sourceTag:   srcBadge("bot.enabled"),
		},
		settingRow{
			id:          "bot:kind",
			section:     secBot,
			label:       "Protocol Kind",
			description: "LLM wire protocol (openai-chat|openai-responses|anthropic|gemini)",
			value:       nonEmpty(b.Kind, "openai-chat"),
			options:     []string{"openai-chat", "openai-responses", "anthropic", "gemini"},
			kind:        rowEnum,
			modified:    b.Kind != "" && b.Kind != "openai-chat",
			badge:       srcBadge("bot.kind"),
			sourceTag:   srcBadge("bot.kind"),
		},
		settingRow{
			id:          "bot:baseUrl",
			section:     secBot,
			label:       "Base URL",
			description: "Provider endpoint URL (blank uses protocol default)",
			value:       nonEmpty(b.BaseURL, "(protocol default)"),
			kind:        rowText,
			modified:    b.BaseURL != "",
			badge:       srcBadge("bot.baseURL"),
			sourceTag:   srcBadge("bot.baseURL"),
		},
		settingRow{
			id:          "bot:model",
			section:     secBot,
			label:       "Model",
			description: "LLM model ID used by Dodo Bot (e.g. gpt-4o-mini, claude-sonnet-4-5)",
			value:       nonEmpty(b.Model, "(not set)"),
			kind:        rowText,
			modified:    b.Model != "",
			badge:       srcBadge("bot.model"),
			sourceTag:   srcBadge("bot.model"),
		},
		settingRow{
			id:          "bot:apiKey",
			section:     secBot,
			label:       "API Key",
			description: "Enter to store key in 0600 sidecar file; press d to delete stored key",
			value:       keyVal,
			kind:        rowText,
			modified:    b.HasAPIKey && b.KeySource == "secret-file",
		},
		settingRow{
			id:          "bot:apiKeyEnv",
			section:     secBot,
			label:       "API Key Env Var",
			description: "Environment variable name fallback (e.g. OPENAI_API_KEY)",
			value:       nonEmpty(b.APIKeyEnv, "(default for protocol)"),
			kind:        rowText,
			modified:    b.APIKeyEnv != "",
			badge:       srcBadge("bot.apiKeyEnv"),
			sourceTag:   srcBadge("bot.apiKeyEnv"),
		},
		settingRow{
			id:          "bot:permissionMode",
			section:     secBot,
			label:       "Permission Mode",
			description: "Tool & harness execution policy (bypass default | confirm | read-only)",
			value:       permMode,
			options:     []string{appport.BotPermBypass, appport.BotPermConfirm, appport.BotPermReadOnly},
			kind:        rowEnum,
			modified:    permMode != appport.BotPermBypass,
			badge:       srcBadge("bot.permissionMode"),
			sourceTag:   srcBadge("bot.permissionMode"),
		},
		settingRow{
			id:          "bot:confirmDestructive",
			section:     secBot,
			label:       "Confirm Destructive Ops",
			description: "Legacy boolean mirror of Permission Mode = confirm",
			value:       boolLabel(confirmDestructive),
			boolVal:     confirmDestructive,
			kind:        rowBool,
			modified:    confirmDestructive,
			badge:       srcBadge("bot.confirmDestructive"),
			sourceTag:   srcBadge("bot.confirmDestructive"),
		},
		settingRow{
			id:          "bot:maxSteps",
			section:     secBot,
			label:       "Max Tool Steps",
			description: "Maximum LLM tool-calling turns per prompt (1–50)",
			value:       strconv.Itoa(maxSteps),
			kind:        rowInt,
			modified:    maxSteps != 20,
			badge:       srcBadge("bot.maxSteps"),
			sourceTag:   srcBadge("bot.maxSteps"),
		},
		settingRow{
			id:          "bot:timeoutSec",
			section:     secBot,
			label:       "Request Timeout (sec)",
			description: "Per-LLM-request HTTP timeout in seconds (5–600)",
			value:       strconv.Itoa(timeoutSec),
			kind:        rowInt,
			modified:    timeoutSec != 120,
			badge:       srcBadge("bot.timeoutSec"),
			sourceTag:   srcBadge("bot.timeoutSec"),
		},
		settingRow{
			id:          "bot:allowInsecureHttp",
			section:     secBot,
			label:       "Allow Insecure HTTP",
			description: "Allow plain http:// endpoints for non-loopback local servers",
			value:       boolLabel(b.AllowInsecureHTTP),
			boolVal:     b.AllowInsecureHTTP,
			kind:        rowBool,
			modified:    b.AllowInsecureHTTP,
			badge:       srcBadge("bot.allowInsecureHTTP"),
			sourceTag:   srcBadge("bot.allowInsecureHTTP"),
		},
		settingRow{
			id:          "bot:promptCacheTtl",
			section:     secBot,
			label:       "Prompt Cache TTL",
			description: "Static prefix cache TTL for Bot LLM calls (auto | 5m | 1h | 24h)",
			value:       nonEmpty(b.PromptCacheTTL, "auto"),
			options:     []string{"auto", "5m", "1h", "24h"},
			kind:        rowEnum,
			modified:    b.PromptCacheTTL != "" && b.PromptCacheTTL != "auto",
			badge:       srcBadge("bot.promptCacheTTL"),
			sourceTag:   srcBadge("bot.promptCacheTTL"),
		},
		settingRow{
			id:          "bot:messageCacheTtl",
			section:     secBot,
			label:       "Message Cache TTL",
			description: "Rolling history cache TTL for Anthropic Bot calls (5m | 1h; 1h requires Prompt Cache TTL = 1h/24h)",
			value:       nonEmpty(b.MessageCacheTTL, "5m"),
			options:     []string{"5m", "1h"},
			kind:        rowEnum,
			modified:    b.MessageCacheTTL != "" && b.MessageCacheTTL != "5m",
			badge:       srcBadge("bot.messageCacheTTL"),
			sourceTag:   srcBadge("bot.messageCacheTTL"),
		},
	)
	return rows
}

func (m *Model) handleBotKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if name != "d" && name != "delete" {
		return nil, false
	}
	row, ok := m.selectedRow()
	if !ok || row.id != "bot:apiKey" {
		return nil, false
	}
	if m.snap.Bot.KeySource != "secret-file" {
		m.setNotice(kit.ToneInfo, "No stored secret-file API key to delete", ctx)
		return nil, true
	}
	cm := kit.NewConfirmModal(m.paneUID+":confirm", "Delete Dodo Bot API Key?", "")
	cm.Open(
		"Delete Dodo Bot API Key?",
		"Remove the stored Bot API key from the 0600 sidecar file?",
		nil,
		nil,
		kit.ConfirmOption{ID: "confirm", Key: "y", Label: "Delete Key", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.confirmModal = cm
	m.confirmKind = "delete_bot_key"
	return nil, true
}

func (m *Model) activateBotRow(row settingRow, _ pane.Context) (runtime.Cmd, bool) {
	if !strings.HasPrefix(row.id, "bot:") {
		return nil, false
	}
	switch row.id {
	case "bot:apiKey":
		fm := kit.NewFormModal(m.paneUID+":bot_key", "Set Dodo Bot API Key")
		fm.Open("Dodo Bot API Key", "Save Key", []kit.FormField{
			{
				ID:          "value",
				Label:       "API Key (blank clears stored key)",
				Kind:        kit.FieldText,
				Secret:      true,
				Placeholder: "sk-... (stored in 0600 sidecar file)",
			},
		}, row.id)
		cp := row
		m.editRow = &cp
		m.editForm = fm
		return nil, true
	case "bot:enabled":
		v := !row.boolVal
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{Enabled: &v, Persist: true}), true
	case "bot:confirmDestructive":
		v := !row.boolVal
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{ConfirmDestructive: &v, Persist: true}), true
	case "bot:permissionMode":
		curIdx := 0
		for i, opt := range row.options {
			if strings.EqualFold(opt, row.value) {
				curIdx = i
				break
			}
		}
		nextVal := row.options[(curIdx+1)%len(row.options)]
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{PermissionMode: &nextVal, Persist: true}), true
	case "bot:allowInsecureHttp":
		v := !row.boolVal
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{AllowInsecureHTTP: &v, Persist: true}), true
	case "bot:kind":
		curIdx := 0
		for i, opt := range row.options {
			if strings.EqualFold(opt, row.value) {
				curIdx = i
				break
			}
		}
		nextVal := row.options[(curIdx+1)%len(row.options)]
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{Kind: &nextVal, Persist: true}), true
	case "bot:promptCacheTtl":
		curIdx := 0
		for i, opt := range row.options {
			if strings.EqualFold(opt, row.value) {
				curIdx = i
				break
			}
		}
		nextVal := row.options[(curIdx+1)%len(row.options)]
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{PromptCacheTTL: &nextVal, Persist: true}), true
	case "bot:messageCacheTtl":
		curIdx := 0
		for i, opt := range row.options {
			if strings.EqualFold(opt, row.value) {
				curIdx = i
				break
			}
		}
		nextVal := row.options[(curIdx+1)%len(row.options)]
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{MessageCacheTTL: &nextVal, Persist: true}), true
	}
	return nil, false
}

func (m *Model) finishBotEdit(row settingRow, val string) (runtime.Cmd, string, bool) {
	if !strings.HasPrefix(row.id, "bot:") {
		return nil, "", false
	}
	switch row.id {
	case "bot:apiKey":
		if val == "" {
			return m.deleteBotAPIKeyCmd(), "", true
		}
		return m.setBotAPIKeyCmd(val), "", true
	case "bot:baseUrl":
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{BaseURL: &val, Persist: true}), "", true
	case "bot:model":
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{Model: &val, Persist: true}), "", true
	case "bot:apiKeyEnv":
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{APIKeyEnv: &val, Persist: true}), "", true
	case "bot:maxSteps":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 50 {
			return nil, "Enter Max Tool Steps between 1 and 50", true
		}
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{MaxSteps: &n, Persist: true}), "", true
	case "bot:timeoutSec":
		n, err := strconv.Atoi(val)
		if err != nil || n < 5 || n > 600 {
			return nil, "Enter Request Timeout between 5 and 600 seconds", true
		}
		return m.updateBotConfigCmd(appport.BotConfigUpdateRequest{TimeoutSec: &n, Persist: true}), "", true
	}
	return nil, "", false
}

func (m *Model) handleBotMsg(msg runtime.Msg, ctx pane.Context) (runtime.Cmd, bool) {
	ev, ok := msg.(botKeyUpdatedMsg)
	if !ok || ev.paneUID != m.paneUID {
		return nil, false
	}
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Bot "+ev.op+" failed: "+ev.err.Error(), ctx)
		return nil, true
	}
	m.snap.Bot = ev.info
	m.rebuildRows()
	switch ev.op {
	case "set_key":
		m.setNotice(kit.ToneSuccess, "Saved Dodo Bot API key", ctx)
	case "delete_key":
		m.setNotice(kit.ToneSuccess, "Cleared stored Dodo Bot API key", ctx)
	default:
		m.setNotice(kit.ToneSuccess, "Updated Dodo Bot configuration", ctx)
	}
	return nil, true
}

func (m *Model) updateBotConfigCmd(botReq appport.BotConfigUpdateRequest) runtime.Cmd {
	if adv := m.advPort(); adv != nil {
		paneUID := m.paneUID
		return func(ctx context.Context) runtime.Msg {
			if ctx == nil {
				ctx = context.Background()
			}
			info, err := adv.UpdateBotConfig(ctx, botReq)
			return botKeyUpdatedMsg{paneUID: paneUID, op: "update", info: info, err: err}
		}
	}
	return m.updateConfigCmd(appport.ConfigUpdateRequest{Bot: &botReq, Persist: true})
}

func (m *Model) setBotAPIKeyCmd(apiKey string) runtime.Cmd {
	if adv := m.advPort(); adv != nil {
		paneUID := m.paneUID
		return func(ctx context.Context) runtime.Msg {
			if ctx == nil {
				ctx = context.Background()
			}
			info, err := adv.SetBotAPIKey(ctx, apiKey)
			return botKeyUpdatedMsg{paneUID: paneUID, op: "set_key", info: info, err: err}
		}
	}
	return m.updateConfigCmd(appport.ConfigUpdateRequest{
		Bot:     &appport.BotConfigUpdateRequest{APIKey: &apiKey, Persist: true},
		Persist: true,
	})
}

func (m *Model) deleteBotAPIKeyCmd() runtime.Cmd {
	if adv := m.advPort(); adv != nil {
		paneUID := m.paneUID
		return func(ctx context.Context) runtime.Msg {
			if ctx == nil {
				ctx = context.Background()
			}
			info, err := adv.DeleteBotAPIKey(ctx)
			return botKeyUpdatedMsg{paneUID: paneUID, op: "delete_key", info: info, err: err}
		}
	}
	return m.updateConfigCmd(appport.ConfigUpdateRequest{
		Bot:     &appport.BotConfigUpdateRequest{ClearAPIKey: true, Persist: true},
		Persist: true,
	})
}
