package app

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

type botSnapshotLoadedMsg struct {
	snap appport.BotSnapshot
	err  error
}

type botActionResultMsg struct {
	op  string
	res appport.BotActionResult
	err error
}

type botModalState struct {
	modal         *kit.Modal
	snap          appport.BotSnapshot
	loaded        bool
	loading       bool
	sending       bool
	errText       string
	streamingText string
	liveToolNote  string
	scroll        int // lines scrolled upward from the bottom (0 = follow latest)
	maxScroll     int
	input         inputbuf.TextInput
	history       []string
	histIdx       int
}

func (m *WorkbenchModel) initBotModal() {
	bm := kit.NewModal("workbench:bot", "Dodo Bot")
	bm.WidthPct = 82
	bm.HeightPct = 84
	bm.MaxWidth = 108
	bm.MaxHeight = 36
	bm.FooterHints = []kit.KeyHint{
		{Key: "Enter", Label: "Send"},
		{Key: "PgUp/Dn", Label: "Scroll"},
		{Key: "^C", Label: "Cancel"},
		{Key: "^L", Label: "Clear"},
		{Key: "Esc", Label: "Hide"},
	}
	m.bot.modal = bm
	m.bot.histIdx = -1
}

func (m *WorkbenchModel) openBotModal() runtime.Cmd {
	if m.bot.modal == nil {
		m.initBotModal()
	}
	m.prefixArmed = false
	m.overlay = overlayBot
	m.bot.scroll = 0
	m.bot.errText = ""
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
	return m.loadBotSnapshotCmd()
}

func (m *WorkbenchModel) loadBotSnapshotCmd() runtime.Cmd {
	if m.opts.Client.Bot == nil {
		m.bot.loaded = true
		m.bot.loading = false
		m.bot.errText = "Dodo Bot service is unavailable on this connection"
		return nil
	}
	m.bot.loading = true
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := port.BotSnapshot(ctx)
		return botSnapshotLoadedMsg{snap: snap, err: err}
	}
}

func (m *WorkbenchModel) sendBotCmd(prompt string) runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return m.pushToast(kit.ToastError, "Dodo Bot", "Bot service unavailable")
	}
	m.bot.sending = true
	m.bot.errText = ""
	m.bot.streamingText = ""
	m.bot.liveToolNote = ""
	wsRef := m.activeWorkspaceRef()
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotSend(ctx, appport.BotSendRequest{
			Prompt:    prompt,
			Workspace: wsRef,
		})
		return botActionResultMsg{op: "send", res: res, err: err}
	}
}

func (m *WorkbenchModel) cancelBotCmd() runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return nil
	}
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotCancel(ctx)
		return botActionResultMsg{op: "cancel", res: res, err: err}
	}
}

func (m *WorkbenchModel) clearBotCmd() runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return nil
	}
	m.bot.streamingText = ""
	m.bot.liveToolNote = ""
	m.bot.errText = ""
	m.bot.scroll = 0
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotClear(ctx)
		return botActionResultMsg{op: "clear", res: res, err: err}
	}
}

func (m *WorkbenchModel) confirmBotCmd(confirmID string, allow bool) runtime.Cmd {
	if m.opts.Client.Bot == nil || strings.TrimSpace(confirmID) == "" {
		return nil
	}
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotConfirm(ctx, appport.BotConfirmRequest{
			ConfirmID: confirmID,
			Allow:     allow,
		})
		op := "deny"
		if allow {
			op = "allow"
		}
		return botActionResultMsg{op: op, res: res, err: err}
	}
}

func (m *WorkbenchModel) handleBotMsg(msg runtime.Msg) (runtime.Cmd, bool) {
	switch ev := msg.(type) {
	case botSnapshotLoadedMsg:
		m.bot.loading = false
		m.bot.loaded = true
		if ev.err != nil {
			m.bot.errText = ev.err.Error()
			return nil, true
		}
		if ev.snap.Revision > 0 && ev.snap.Revision < m.bot.snap.Revision {
			return nil, true
		}
		m.bot.errText = ""
		m.bot.snap = ev.snap
		// Snapshot already includes all streamed deltas up to ev.snap.Revision.
		m.bot.streamingText = ""
		if !ev.snap.Busy {
			m.bot.sending = false
			m.bot.liveToolNote = ""
		}
		return nil, true

	case botActionResultMsg:
		m.bot.sending = false
		if ev.err != nil {
			m.bot.errText = ev.err.Error()
			return m.pushToast(kit.ToastError, "Dodo Bot", ev.err.Error()), true
		}
		m.bot.errText = ""
		if ev.res.Snapshot != nil {
			if ev.res.Snapshot.Revision == 0 || ev.res.Snapshot.Revision >= m.bot.snap.Revision {
				m.bot.snap = *ev.res.Snapshot
				m.bot.loaded = true
				m.bot.streamingText = ""
				if !ev.res.Snapshot.Busy {
					m.bot.liveToolNote = ""
				}
			}
			return nil, true
		}
		return m.loadBotSnapshotCmd(), true
	}
	return nil, false
}

func (m *WorkbenchModel) handleBotEvent(ev appport.EventEnvelope) runtime.Cmd {
	switch ev.Type {
	case "bot.delta":
		m.bot.snap.Busy = true
		if ev.Text != "" {
			m.bot.streamingText += ev.Text
		}
		return nil
	case "bot.tool":
		m.bot.snap.Busy = true
		if ev.Detail != "" {
			m.bot.liveToolNote = ev.Detail
		}
		if m.overlay == overlayBot {
			return m.loadBotSnapshotCmd()
		}
		return nil
	case "bot.confirm":
		var cmds []runtime.Cmd
		if m.overlay == overlayBot {
			cmds = append(cmds, m.loadBotSnapshotCmd())
		} else {
			summary := strings.TrimSpace(ev.Text)
			if summary == "" {
				summary = "Action requires confirmation — press ^B b"
			}
			cmds = append(cmds, m.pushNotification(kit.ToastWarning, "Dodo Bot Confirm", summary))
		}
		return runtime.Batch(cmds...)
	case "bot.updated":
		if ev.Detail != "started" {
			m.bot.sending = false
		}
		if ev.Detail == "cleared" || ev.Detail == "cancelling" {
			m.bot.streamingText = ""
			m.bot.liveToolNote = ""
		}
		if m.overlay == overlayBot {
			return m.loadBotSnapshotCmd()
		}
		return nil
	case "bot.done", "bot.error":
		m.bot.sending = false
		m.bot.streamingText = ""
		m.bot.liveToolNote = ""
		m.bot.snap.Busy = false
		if ev.Type == "bot.error" && strings.TrimSpace(ev.Text) != "" {
			m.bot.errText = strings.TrimSpace(ev.Text)
		}
		if m.overlay == overlayBot {
			return m.loadBotSnapshotCmd()
		}
		if ev.Type == "bot.error" && strings.TrimSpace(ev.Text) != "" {
			return m.pushToast(kit.ToastError, "Dodo Bot", strings.TrimSpace(ev.Text))
		}
		return nil
	}
	return nil
}

func (m *WorkbenchModel) handleBotKey(ev *tcell.EventKey) runtime.Cmd {
	if ev == nil {
		return nil
	}
	name := kit.NormalizeKey(ev)
	inputEmpty := strings.TrimSpace(m.bot.input.Value()) == ""

	// Quick confirmation keys when a destructive action is paused and input is empty.
	if m.bot.snap.PendingConfirm != nil && inputEmpty {
		switch name {
		case "y", "Y", "shift+y":
			return m.confirmBotCmd(m.bot.snap.PendingConfirm.ID, true)
		case "n", "N", "shift+n":
			return m.confirmBotCmd(m.bot.snap.PendingConfirm.ID, false)
		}
	}

	// Setup shortcut when Bot is not yet configured and input is empty.
	if m.bot.loaded && !m.bot.snap.Configured && inputEmpty && (name == "s" || name == "S" || name == "shift+s") {
		m.closeOverlay()
		return m.openSettingsSection("bot")
	}

	switch name {
	case "escape":
		m.closeOverlay()
		return nil
	case "alt+b":
		if inputEmpty {
			m.closeOverlay()
			return nil
		}
		m.bot.input.HandleKey(ev, name)
		return nil
	case "ctrl+c":
		if m.bot.snap.Busy || m.bot.sending {
			return m.cancelBotCmd()
		}
		m.bot.input.Clear()
		m.bot.histIdx = -1
		return nil
	case "ctrl+l":
		return m.clearBotCmd()
	case "pageup", "alt+up":
		m.bot.scroll = min(m.bot.maxScroll, m.bot.scroll+6)
		return nil
	case "pagedown", "alt+down":
		m.bot.scroll = max(0, m.bot.scroll-6)
		return nil
	case "up":
		if len(m.bot.history) > 0 && (inputEmpty || m.bot.histIdx >= 0) {
			if m.bot.histIdx < 0 {
				m.bot.histIdx = len(m.bot.history) - 1
			} else if m.bot.histIdx > 0 {
				m.bot.histIdx--
			}
			m.bot.input.SetValue(m.bot.history[m.bot.histIdx])
			return nil
		}
		m.bot.scroll = min(m.bot.maxScroll, m.bot.scroll+2)
		return nil
	case "down":
		if m.bot.histIdx >= 0 {
			if m.bot.histIdx < len(m.bot.history)-1 {
				m.bot.histIdx++
				m.bot.input.SetValue(m.bot.history[m.bot.histIdx])
			} else {
				m.bot.histIdx = -1
				m.bot.input.Clear()
			}
			return nil
		}
		m.bot.scroll = max(0, m.bot.scroll-2)
		return nil
	case "enter":
		return m.submitBotInput()
	default:
		m.bot.histIdx = -1
		m.bot.input.HandleKey(ev, name)
		return nil
	}
}

func (m *WorkbenchModel) submitBotInput() runtime.Cmd {
	raw := strings.TrimSpace(m.bot.input.Value())
	if raw == "" {
		return nil
	}

	switch strings.ToLower(raw) {
	case "/clear", "/reset":
		m.bot.input.Clear()
		m.bot.histIdx = -1
		m.bot.scroll = 0
		return m.clearBotCmd()
	case "/cancel", "/stop":
		m.bot.input.Clear()
		m.bot.histIdx = -1
		return m.cancelBotCmd()
	case "/settings", "/config":
		m.bot.input.Clear()
		m.bot.histIdx = -1
		m.closeOverlay()
		return m.openSettingsSection("bot")
	}

	if m.bot.snap.Busy || m.bot.sending {
		return m.pushToast(kit.ToastWarning, "Dodo Bot", "Bot is busy — press Ctrl+C to cancel first")
	}

	m.bot.input.Clear()
	m.bot.histIdx = -1
	m.bot.scroll = 0
	if len(m.bot.history) == 0 || m.bot.history[len(m.bot.history)-1] != raw {
		m.bot.history = append(m.bot.history, raw)
		if len(m.bot.history) > 50 {
			m.bot.history = m.bot.history[len(m.bot.history)-50:]
		}
	}
	return m.sendBotCmd(raw)
}

func (m *WorkbenchModel) handleBotPaste(clean string) {
	if clean == "" {
		return
	}
	m.bot.histIdx = -1
	m.bot.input.Insert(clean)
}

func (m *WorkbenchModel) handleBotMouse(ev *tcell.EventMouse) runtime.Cmd {
	if ev == nil {
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		m.bot.scroll = min(m.bot.maxScroll, m.bot.scroll+3)
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		m.bot.scroll = max(0, m.bot.scroll-3)
		return nil
	}
	if btns&tcell.ButtonPrimary == 0 {
		return nil
	}
	x, y := ev.Position()
	target, ok := m.hits.Hit(x, y)
	if !ok {
		return nil
	}
	if target.Kind == render.HitBackdrop || target.ID == "workbench:bot:close" {
		m.closeOverlay()
		return nil
	}
	switch target.ID {
	case "bot:confirm:allow":
		if m.bot.snap.PendingConfirm != nil {
			return m.confirmBotCmd(m.bot.snap.PendingConfirm.ID, true)
		}
	case "bot:confirm:deny":
		if m.bot.snap.PendingConfirm != nil {
			return m.confirmBotCmd(m.bot.snap.PendingConfirm.ID, false)
		}
	case "bot:open_settings":
		m.closeOverlay()
		return m.openSettingsSection("bot")
	}
	return nil
}
