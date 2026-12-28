package daemon

import "dodo/internal/appport"

// Control actions backing Dodo Operator Bot and Bot config over daemon RPC.
const (
	ActionMuxBotSnapshot     = "mux.bot.snapshot"
	ActionMuxBotSend         = "mux.bot.send"
	ActionMuxBotCancel       = "mux.bot.cancel"
	ActionMuxBotClear        = "mux.bot.clear"
	ActionMuxBotConfirm      = "mux.bot.confirm"
	ActionMuxBotConfigGet    = "mux.bot.config.get"
	ActionMuxBotConfigUpdate = "mux.bot.config.update"
	ActionMuxBotKeySet       = "mux.bot.key.set"
	ActionMuxBotKeyDelete    = "mux.bot.key.delete"
)

type (
	MuxBotToolCall            = appport.BotToolCall
	MuxBotMessage             = appport.BotMessage
	MuxBotPendingConfirm      = appport.BotPendingConfirm
	MuxBotSnapshot            = appport.BotSnapshot
	MuxBotSendRequest         = appport.BotSendRequest
	MuxBotConfirmRequest      = appport.BotConfirmRequest
	MuxBotActionResult        = appport.BotActionResult
	MuxBotConfigInfo          = appport.BotConfigInfo
	MuxBotConfigUpdateRequest = appport.BotConfigUpdateRequest
)

// MuxBotKeySetRequest sets the sidecar Bot API key over daemon RPC.
type MuxBotKeySetRequest struct {
	APIKey string `json:"apiKey"`
}
