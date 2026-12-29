package daemon

import "dodo/internal/appport"

// Control actions backing Dodo Operator Bot and Bot config over daemon RPC.
const (
	ActionMuxBotList         = "mux.bot.list"
	ActionMuxBotSnapshot     = "mux.bot.snapshot"
	ActionMuxBotSend         = "mux.bot.send"
	ActionMuxBotCancel       = "mux.bot.cancel"
	ActionMuxBotClear        = "mux.bot.clear"
	ActionMuxBotRestart      = "mux.bot.restart"
	ActionMuxBotConfirm      = "mux.bot.confirm"
	ActionMuxBotMode         = "mux.bot.mode"
	ActionMuxBotBindPane     = "mux.bot.bind_pane"
	ActionMuxBotUpsert       = "mux.bot.upsert"
	ActionMuxBotDelete       = "mux.bot.delete"
	ActionMuxBotConfigGet    = "mux.bot.config.get"
	ActionMuxBotConfigUpdate = "mux.bot.config.update"
	ActionMuxBotKeySet       = "mux.bot.key.set"
	ActionMuxBotKeyDelete    = "mux.bot.key.delete"
)

type (
	MuxBotToolCall             = appport.BotToolCall
	MuxBotMessage              = appport.BotMessage
	MuxBotPendingConfirm       = appport.BotPendingConfirm
	MuxBotUsage                = appport.BotUsage
	MuxBotSummary              = appport.BotSummary
	MuxBotListResult           = appport.BotListResult
	MuxBotSnapshot             = appport.BotSnapshot
	MuxBotSendRequest          = appport.BotSendRequest
	MuxBotConfirmRequest       = appport.BotConfirmRequest
	MuxBotActionRequest        = appport.BotActionRequest
	MuxBotSetModeRequest       = appport.BotSetModeRequest
	MuxBotBindPaneRequest      = appport.BotBindPaneRequest
	MuxBotProfileUpsertRequest = appport.BotProfileUpsertRequest
	MuxBotActionResult         = appport.BotActionResult
	MuxBotConfigInfo           = appport.BotConfigInfo
	MuxBotConfigUpdateRequest  = appport.BotConfigUpdateRequest
)

// MuxBotKeySetRequest sets a sidecar Bot API key over daemon RPC.
type MuxBotKeySetRequest struct {
	BotID  string `json:"botId,omitempty"`
	APIKey string `json:"apiKey"`
}
