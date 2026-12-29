package bot

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

func (m *Model) loadSnapshotCmd(botID string) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	port := m.port
	targetID := botID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := port.BotSnapshot(ctx, targetID)
		return botSnapshotMsg{botID: targetID, snap: snap, err: err}
	}
}

func (m *Model) bindPaneCmd(botID, selfUID, selfRef string) runtime.Cmd {
	if m.port == nil || strings.TrimSpace(selfUID) == "" {
		return nil
	}
	port := m.port
	req := appport.BotBindPaneRequest{
		BotID:       botID,
		SelfPaneUID: selfUID,
		SelfPaneRef: selfRef,
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotBindPane(ctx, req)
		return botActionMsg{op: "bind", botID: req.BotID, res: res, err: err}
	}
}

func (m *Model) listBotsCmd() runtime.Cmd {
	if m.port == nil {
		return nil
	}
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotList(ctx)
		return botListMsg{res: res, err: err}
	}
}

func (m *Model) loadHookedHarnessesCmd() runtime.Cmd {
	adv, ok := m.cfgPort.(appport.ConfigAdvancedPort)
	if !ok || adv == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		eco, err := adv.InspectEcosystem(ctx)
		if err != nil {
			return botHarnessesMsg{err: err}
		}
		seen := make(map[string]bool)
		var ids []string
		for _, h := range eco.ExternalHarnesses {
			if !h.Hooked || !filepath.IsAbs(strings.TrimSpace(h.BinaryPath)) {
				continue
			}
			id := strings.ToLower(strings.TrimSpace(h.ID))
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
		return botHarnessesMsg{ids: ids}
	}
}

func (m *Model) upsertBotCmd(op string, req appport.BotProfileUpsertRequest) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotUpsertProfile(ctx, req)
		return botProfileSavedMsg{
			op:          op,
			targetBotID: req.ID,
			harness:     req.Harness,
			name:        req.Name,
			res:         res,
			err:         err,
		}
	}
}

func (m *Model) deleteBotCmd(botID string) runtime.Cmd {
	if m.port == nil || strings.TrimSpace(botID) == "" {
		return nil
	}
	port := m.port
	target := strings.TrimSpace(botID)
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotDeleteProfile(ctx, target)
		return botProfileSavedMsg{
			op:          "delete_bot",
			targetBotID: target,
			res:         res,
			err:         err,
		}
	}
}

func (m *Model) sendCmd(prompt string) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	m.sending = true
	m.errText = ""
	m.snap.LastError = ""
	m.streamingText = ""
	m.liveToolNote = ""
	m.livePhase = "Starting…"
	m.runStartedAt = time.Now()
	m.scroll = 0
	port := m.port
	// Leave PermissionMode unset so a stale snapshot cannot override the server.
	req := appport.BotSendRequest{
		BotID:       m.BotID(),
		Prompt:      prompt,
		SelfPaneUID: m.paneUID,
		SelfPaneRef: m.paneRef,
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotSend(ctx, req)
		return botActionMsg{op: "send", botID: req.BotID, res: res, err: err}
	}
}

func (m *Model) cancelCmd() runtime.Cmd {
	if m.port == nil {
		return nil
	}
	port := m.port
	targetID := m.BotID()
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotCancel(ctx, targetID)
		return botActionMsg{op: "cancel", botID: targetID, res: res, err: err}
	}
}

func (m *Model) clearCmd() runtime.Cmd {
	if m.port == nil {
		return nil
	}
	m.streamingText = ""
	m.liveToolNote = ""
	m.errText = ""
	m.snap.LastError = ""
	m.scroll = 0
	if m.mdCache != nil {
		m.mdCache.Clear()
	}
	port := m.port
	targetID := m.BotID()
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotClear(ctx, targetID)
		return botActionMsg{op: "clear", botID: targetID, res: res, err: err}
	}
}

func (m *Model) restartCmd() runtime.Cmd {
	if m.port == nil {
		return nil
	}
	m.streamingText = ""
	m.liveToolNote = ""
	m.errText = ""
	m.snap.LastError = ""
	port := m.port
	targetID := m.BotID()
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotRestart(ctx, targetID)
		return botActionMsg{op: "restart", botID: targetID, res: res, err: err}
	}
}

func (m *Model) confirmCmd(confirmID string, allow bool) runtime.Cmd {
	if m.port == nil || strings.TrimSpace(confirmID) == "" {
		return nil
	}
	port := m.port
	targetID := m.BotID()
	op := "deny"
	if allow {
		op = "allow"
	}
	req := appport.BotConfirmRequest{
		BotID:     targetID,
		ConfirmID: confirmID,
		Allow:     allow,
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotConfirm(ctx, req)
		return botActionMsg{op: op, botID: targetID, res: res, err: err}
	}
}

func (m *Model) setModeCmd(mode string, persist bool) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	norm := appport.NormalizeBotPermissionMode(mode)
	if m.modePending {
		return nil
	}
	m.modePending = true
	port := m.port
	req := appport.BotSetModeRequest{
		BotID:          m.BotID(),
		PermissionMode: norm,
		Persist:        persist,
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotSetMode(ctx, req)
		return botActionMsg{op: "mode", botID: req.BotID, res: res, err: err}
	}
}

func nextPermissionMode(cur string) string {
	switch appport.NormalizeBotPermissionMode(cur) {
	case modeBypass:
		return modeConfirm
	case modeConfirm:
		return modeReadOnly
	default:
		return modeBypass
	}
}

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if ev == nil {
		return nil
	}
	name := kit.NormalizeKey(ev)
	inputEmpty := m.composer.Empty()

	// Quick confirmation keys when paused and composer is empty.
	if m.snap.PendingConfirm != nil && inputEmpty {
		switch name {
		case "y", "shift+y":
			return m.confirmCmd(m.snap.PendingConfirm.ID, true)
		case "n", "shift+n":
			return m.confirmCmd(m.snap.PendingConfirm.ID, false)
		}
	}

	// Quick Settings shortcut when unconfigured and composer is empty.
	if m.loaded && !m.snap.Configured && m.snap.Driver != "harness" && inputEmpty && (name == "s" || name == "shift+s") {
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_settings", Target: "bot"})
		}
		return nil
	}

	if cmd, handled := m.handlePopupKey(name, ctx); handled {
		return cmd
	}

	switch name {
	case "enter":
		if m.modePending {
			return nil
		}
	case "ctrl+c":
		if m.isBusy() {
			return m.cancelCmd()
		}
		m.composer.Clear()
		m.popupOpen = false
		return nil
	case "ctrl+l":
		return m.clearCmd()
	case "pageup", "alt+up":
		m.scroll = min(m.maxScroll, m.scroll+max(3, m.txRect.H/2))
		return nil
	case "pagedown", "alt+down":
		m.scroll = max(0, m.scroll-max(3, m.txRect.H/2))
		return nil
	case "home":
		if inputEmpty {
			m.scroll = m.maxScroll
			return nil
		}
	case "end":
		if inputEmpty {
			m.scroll = 0
			return nil
		}
	}

	act := m.composer.HandleKey(ev)
	if act.Submitted {
		m.popupOpen = false
		return m.handleSubmit(act.Text, ctx)
	}
	if act.Changed {
		m.syncSlashPopup()
	}
	return nil
}

func (m *Model) handleSubmit(raw string, ctx pane.Context) runtime.Cmd {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	if strings.HasPrefix(text, "/") {
		return m.executeSlashCommand(text, ctx)
	}
	return m.sendCmd(text)
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if ev == nil {
		return nil
	}
	btns := ev.Buttons()
	prev := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prev&tcell.ButtonPrimary == 0
	x, y := ev.Position()

	if m.draggingSB {
		if btns&tcell.ButtonPrimary == 0 {
			m.draggingSB = false
			return nil
		}
		m.scrubScrollbar(y)
		return nil
	}
	if primaryPressed && m.sbRect.W > 0 && m.sbRect.Contains(x, y) {
		m.draggingSB = true
		m.scrubScrollbar(y)
		return nil
	}

	if btns&tcell.WheelUp != 0 {
		m.scroll = min(m.maxScroll, m.scroll+3)
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		m.scroll = max(0, m.scroll-3)
		return nil
	}

	if primaryPressed && m.hits != nil {
		if target, ok := m.hits.Hit(x, y); ok {
			if rest, okP := strings.CutPrefix(target.ID, m.paneUID+":popup:"); okP {
				if idx, err := strconv.Atoi(rest); err == nil && idx >= 0 && idx < len(m.popupItems) {
					it := m.popupItems[idx]
					return m.acceptPopupItem(it, it.directRun && (!it.takesArgs || it.argMode), ctx)
				}
				return nil
			}
			if target.ID == m.btnID("popup_box") {
				return nil
			}
			switch target.ID {
			case m.btnID("mode"):
				return m.setModeCmd(nextPermissionMode(m.effectivePermissionMode()), true)
			case m.btnID("terminal"):
				if ctx.HostAction != nil {
					ctx.HostAction(pane.HostAction{Kind: "toggle_bot_terminal", Target: m.snap.BackingPaneUID})
				}
				return nil
			case m.btnID("restart"):
				return m.restartCmd()
			case m.btnID("clear"):
				return m.clearCmd()
			case m.btnID("config"), m.btnID("settings"):
				if ctx.HostAction != nil {
					ctx.HostAction(pane.HostAction{Kind: "open_settings", Target: "bot"})
				}
				return nil
			case m.btnID("confirm_allow"):
				if m.snap.PendingConfirm != nil {
					return m.confirmCmd(m.snap.PendingConfirm.ID, true)
				}
				return nil
			case m.btnID("confirm_deny"):
				if m.snap.PendingConfirm != nil {
					return m.confirmCmd(m.snap.PendingConfirm.ID, false)
				}
				return nil
			case m.btnID("jump_latest"):
				m.scroll = 0
				return nil
			}
		}
	}
	if primaryPressed && m.popupOpen {
		m.popupOpen = false
	}

	m.composer.HandleMouse(ev, m.hits)
	return nil
}

func (m *Model) scrubScrollbar(y int) {
	if m.sbRect.H <= 1 || m.maxScroll <= 0 {
		m.scroll = 0
		return
	}
	rel := y - m.sbRect.Y
	if rel <= 0 {
		m.scroll = m.maxScroll
		return
	}
	if rel >= m.sbRect.H-1 {
		m.scroll = 0
		return
	}
	frac := float64(rel) / float64(m.sbRect.H-1)
	m.scroll = max(0, min(m.maxScroll, int(float64(m.maxScroll)*(1.0-frac)+0.5)))
}
