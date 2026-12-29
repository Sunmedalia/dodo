package app

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	botpane "dodo/internal/ui/panes/bot"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

type botListLoadedMsg struct {
	res appport.BotListResult
	err error
}

type botSidebarActionMsg struct {
	op    string
	botID string
	res   appport.BotActionResult
	err   error
}

type botProfileMutatedMsg struct {
	op  string
	res appport.BotListResult
	err error
}

func (m *WorkbenchModel) loadBotListCmd() runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return nil
	}
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotList(ctx)
		return botListLoadedMsg{res: res, err: err}
	}
}

func (m *WorkbenchModel) setBotModeCmd(botID, mode string) runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return nil
	}
	port := m.opts.Client.Bot
	norm := appport.NormalizeBotPermissionMode(mode)
	req := appport.BotSetModeRequest{
		BotID:          botID,
		PermissionMode: norm,
		Persist:        true,
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotSetMode(ctx, req)
		return botSidebarActionMsg{op: "mode", botID: botID, res: res, err: err}
	}
}

func (m *WorkbenchModel) restartBotCmd(botID string) runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return nil
	}
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotRestart(ctx, botID)
		return botSidebarActionMsg{op: "restart", botID: botID, res: res, err: err}
	}
}

func (m *WorkbenchModel) clearBotCmd(botID string) runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return nil
	}
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotClear(ctx, botID)
		return botSidebarActionMsg{op: "clear", botID: botID, res: res, err: err}
	}
}

func (m *WorkbenchModel) upsertBotProfileCmd(req appport.BotProfileUpsertRequest) runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return m.pushToast(kit.ToastError, "Bots", "Bot service unavailable")
	}
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotUpsertProfile(ctx, req)
		return botProfileMutatedMsg{op: "upsert", res: res, err: err}
	}
}

func (m *WorkbenchModel) deleteBotProfileCmd(botID string) runtime.Cmd {
	if m.opts.Client.Bot == nil {
		return nil
	}
	port := m.opts.Client.Bot
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.BotDeleteProfile(ctx, botID)
		return botProfileMutatedMsg{op: "delete", res: res, err: err}
	}
}

func (m *WorkbenchModel) handleBotMsg(msg runtime.Msg) (runtime.Cmd, bool) {
	switch ev := msg.(type) {
	case botListLoadedMsg:
		if ev.err != nil {
			return nil, true
		}
		m.botsLoaded = true
		m.defaultBotID = ev.res.DefaultBotID
		m.bots = append([]appport.BotSummary(nil), ev.res.Bots...)
		return nil, true

	case botProfileMutatedMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Bot Profile", ev.err.Error()), true
		}
		m.botsLoaded = true
		m.defaultBotID = ev.res.DefaultBotID
		m.bots = append([]appport.BotSummary(nil), ev.res.Bots...)
		title := "Bot Saved"
		if ev.op == "delete" {
			title = "Bot Deleted"
		}
		return m.pushToast(kit.ToastSuccess, title, fmt.Sprintf("%d bots configured", len(m.bots))), true

	case botSidebarActionMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Bot", ev.err.Error()), true
		}
		return m.loadBotListCmd(), true
	}
	return nil, false
}

func (m *WorkbenchModel) handleBotEvent(ev appport.EventEnvelope) runtime.Cmd {
	var cmds []runtime.Cmd
	evMsg := store.EventEnvelopeMsg{Event: ev}
	for uid, pm := range m.panes {
		if pm != nil && canonicalKind(pm.Kind()) == "bot" {
			if cmd := m.forwardToPaneUID(uid, evMsg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	botID := strings.TrimSpace(ev.BotID)
	if botID == "" {
		botID = m.effectiveDefaultBotID()
	}

	setBotBusy := func(id string, busy bool) bool {
		for i := range m.bots {
			if strings.EqualFold(m.bots[i].ID, id) {
				m.bots[i].Busy = busy
				return true
			}
		}
		return false
	}

	switch ev.Type {
	case "bot.done":
		setBotBusy(botID, false)
		if !m.isFocusedBotPane(botID) {
			if m.botUnread == nil {
				m.botUnread = make(map[string]int)
			}
			m.botUnread[botID]++
		}
		if lc := m.loadBotListCmd(); lc != nil {
			cmds = append(cmds, lc)
		}
	case "bot.error":
		setBotBusy(botID, false)
		if strings.TrimSpace(ev.Text) != "" {
			cmds = append(cmds, m.pushToast(kit.ToastError, "Bot", strings.TrimSpace(ev.Text)))
		}
		if lc := m.loadBotListCmd(); lc != nil {
			cmds = append(cmds, lc)
		}
	case "bot.confirm":
		if !m.isFocusedBotPane(botID) {
			summary := strings.TrimSpace(ev.Text)
			if summary == "" {
				summary = "Bot action requires confirmation"
			}
			cmds = append(cmds, m.pushNotification(kit.ToastWarning, "Bot Confirm", summary))
		}
		if lc := m.loadBotListCmd(); lc != nil {
			cmds = append(cmds, lc)
		}
	case "bot.updated":
		if strings.HasPrefix(ev.Detail, "phase:") || ev.Detail == "streaming" {
			if !setBotBusy(botID, true) {
				if lc := m.loadBotListCmd(); lc != nil {
					cmds = append(cmds, lc)
				}
			}
			break
		}
		if ev.Detail == "started" {
			setBotBusy(botID, true)
		}
		if lc := m.loadBotListCmd(); lc != nil {
			cmds = append(cmds, lc)
		}
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) effectiveDefaultBotID() string {
	if strings.TrimSpace(m.defaultBotID) != "" {
		return strings.TrimSpace(m.defaultBotID)
	}
	return "default"
}

func (m *WorkbenchModel) isFocusedBotPane(botID string) bool {
	if m.overlay != overlayNone || m.sidebarFocused {
		return false
	}
	fp := m.store.FocusedPane()
	if fp == nil || canonicalKind(fp.Kind) != "bot" {
		return false
	}
	return m.paneMatchesBotID(*fp, botID)
}

func (m *WorkbenchModel) paneMatchesBotID(p appport.PaneInfo, botID string) bool {
	want := strings.TrimSpace(botID)
	if want == "" {
		want = m.effectiveDefaultBotID()
	}
	pid := strings.TrimSpace(p.BotID)
	if pid == "" {
		if pm, ok := m.panes[p.UID].(*botpane.Model); ok {
			pid = strings.TrimSpace(pm.BotID())
		}
	}
	if pid == "" {
		pid = m.effectiveDefaultBotID()
	}
	return strings.EqualFold(pid, want)
}

func (m *WorkbenchModel) findBotSummary(botID string) *appport.BotSummary {
	want := strings.TrimSpace(botID)
	if want == "" {
		want = m.effectiveDefaultBotID()
	}
	for i := range m.bots {
		if strings.EqualFold(m.bots[i].ID, want) {
			cp := m.bots[i]
			return &cp
		}
	}
	return nil
}

func (m *WorkbenchModel) openOrFocusBotPane(botID string) runtime.Cmd {
	targetID := strings.TrimSpace(botID)
	if targetID == "" {
		targetID = m.effectiveDefaultBotID()
	}
	if m.botUnread != nil {
		delete(m.botUnread, targetID)
	}

	ws := m.store.ActiveWorkspace()
	// 1. Prefer an existing visible or hidden PaneBot matching targetID in active workspace.
	var fallback *appport.PaneInfo
	for i := range m.store.Snapshot.Panes {
		p := &m.store.Snapshot.Panes[i]
		if canonicalKind(p.Kind) != "bot" || !m.paneMatchesBotID(*p, targetID) {
			continue
		}
		if ws != nil && p.WorkspaceID == ws.ID {
			if p.Collapsed {
				m.pendingFocusUID = p.UID
				return store.ShowPaneCmd(m.opts.Client, p.UID)
			}
			return m.focusPaneByUID(p.UID)
		}
		if fallback == nil {
			cp := *p
			fallback = &cp
		}
	}
	if fallback != nil {
		if fallback.Collapsed {
			m.pendingFocusUID = fallback.UID
			return store.ShowPaneCmd(m.opts.Client, fallback.UID)
		}
		return m.focusPaneByUID(fallback.UID)
	}

	title := "Dodo Bot"
	if sum := m.findBotSummary(targetID); sum != nil && strings.TrimSpace(sum.Name) != "" {
		title = strings.TrimSpace(sum.Name)
	} else if targetID != "" && targetID != "default" {
		title = targetID
	}
	focus := true
	return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
		Workspace: m.activeWorkspaceRef(),
		Kind:      "bot",
		BotID:     targetID,
		Title:     title,
		Focus:     &focus,
	})
}

func (m *WorkbenchModel) splitBotPane(targetUID, dir, botID string) runtime.Cmd {
	targetID := strings.TrimSpace(botID)
	if targetID == "" {
		targetID = m.effectiveDefaultBotID()
	}
	title := "Dodo Bot"
	if sum := m.findBotSummary(targetID); sum != nil && strings.TrimSpace(sum.Name) != "" {
		title = strings.TrimSpace(sum.Name)
	} else if targetID != "" && targetID != "default" {
		title = targetID
	}
	if targetUID == "" {
		targetUID = m.focusedPaneTarget()
	}
	focus := true
	return store.SplitPaneCmd(m.opts.Client, appport.SplitRequest{
		Target:    targetUID,
		Direction: dir,
		Kind:      "bot",
		BotID:     targetID,
		Title:     title,
		Focus:     &focus,
	})
}

func (m *WorkbenchModel) toggleBotBackingTerminal(backingUID string) runtime.Cmd {
	uid := strings.TrimSpace(backingUID)
	if uid == "" {
		return m.pushToast(kit.ToastInfo, "Bot Terminal", "Backing harness PTY starts automatically on first message")
	}
	info := m.lookupPaneInfo(uid)
	if info == nil {
		return m.pushToast(kit.ToastInfo, "Bot Terminal", "Backing harness PTY is not currently running")
	}
	if info.Collapsed {
		m.pendingFocusUID = uid
		return store.ShowPaneCmd(m.opts.Client, uid)
	}
	// When the backing PTY is in a multi-pane tab, hide it back cleanly.
	all := m.activeTabAllPanes()
	if len(all) > 1 {
		return store.HidePaneCmd(m.opts.Client, uid)
	}
	return m.focusPaneByUID(uid)
}

func (m *WorkbenchModel) sidebarBotsLiveCounts() (busy, unread, errs int) {
	for _, b := range m.bots {
		if b.Busy {
			busy++
		}
		if strings.TrimSpace(b.LastError) != "" {
			errs++
		}
		if m.botUnread != nil {
			unread += m.botUnread[b.ID]
		}
	}
	return busy, unread, errs
}

func (m *WorkbenchModel) sidebarBotsTabLabel() string {
	busy, unread, errs := m.sidebarBotsLiveCounts()
	if errs > 0 {
		return fmt.Sprintf("Bots·!%d", errs)
	}
	if busy > 0 {
		return fmt.Sprintf("Bots·%d", busy)
	}
	if unread > 0 {
		return fmt.Sprintf("Bots·%d", unread)
	}
	return "Bots"
}

func (m *WorkbenchModel) buildBotSidebarRows(rows []sidebarRow) []sidebarRow {
	bots := m.bots
	if len(bots) == 0 {
		bots = []appport.BotSummary{{
			ID:             "default",
			Name:           "Dodo Bot",
			Driver:         "llm",
			PermissionMode: appport.BotPermBypass,
			Enabled:        true,
			Default:        true,
		}}
	}
	fp := m.store.FocusedPane()
	for _, b := range bots {
		active := fp != nil && canonicalKind(fp.Kind) == "bot" && m.paneMatchesBotID(*fp, b.ID)
		sub := b.Driver
		if strings.EqualFold(b.Driver, "harness") && b.Harness != "" {
			sub = b.Harness
		} else if b.Model != "" {
			sub = b.Model
		}
		unread := b.UnreadCount
		if m.botUnread != nil {
			unread += m.botUnread[b.ID]
		}
		rows = append(rows, sidebarRow{
			Kind:          sidebarRowBot,
			ID:            "sidebar:bot:" + b.ID,
			Label:         nonEmptyStr(b.Name, b.ID),
			Sublabel:      sub,
			Active:        active,
			BotID:         b.ID,
			BotDriver:     b.Driver,
			BotHarness:    b.Harness,
			BotPermMode:   appport.NormalizeBotPermissionMode(b.PermissionMode),
			BotBusy:       b.Busy,
			BotBackingUID: b.BackingPaneUID,
			BotError:      strings.TrimSpace(b.LastError) != "",
			UnreadDone:    unread,
		})
	}
	return rows
}

const noHookedHarnessOption = "(no hooked harness)"

func (m *WorkbenchModel) botHarnessDropdownOptions(existingHarness string) ([]string, bool) {
	seen := make(map[string]bool)
	var opts []string
	for _, tool := range m.hookedLaunchTools() {
		id := strings.TrimSpace(tool.ID)
		if id == "" {
			continue
		}
		low := strings.ToLower(id)
		if seen[low] {
			continue
		}
		seen[low] = true
		opts = append(opts, id)
	}
	hasHooked := len(opts) > 0
	if cur := strings.TrimSpace(existingHarness); cur != "" && !seen[strings.ToLower(cur)] {
		opts = append(opts, cur)
	}
	if len(opts) == 0 {
		return []string{noHookedHarnessOption}, false
	}
	return opts, hasHooked
}

func (m *WorkbenchModel) refreshBotProfileFormHarnesses() {
	if m.overlay != overlayForm || m.formModal == nil || m.formModal.Data != formBotUpsert {
		return
	}
	existingHarness := ""
	if m.editingBotID != "" {
		if sum := m.findBotSummary(m.editingBotID); sum != nil {
			existingHarness = strings.TrimSpace(sum.Harness)
		}
	}
	opts, _ := m.botHarnessDropdownOptions(existingHarness)
	m.formModal.SetFieldOptions("harness", opts, true)
	if m.formModal.OnChange != nil {
		m.formModal.OnChange("harness", m.formModal)
	}
}

func (m *WorkbenchModel) openBotProfileForm(existing *appport.BotSummary) runtime.Cmd {
	if m.formModal == nil {
		return nil
	}
	title := "New Bot"
	submit := "Create"
	nameVal := ""
	driverVal := "harness"
	existingHarness := ""
	modelVal := ""
	modeVal := appport.BotPermBypass
	m.editingBotID = ""
	if existing != nil {
		m.editingBotID = existing.ID
		title = "Edit Bot: " + nonEmptyStr(existing.Name, existing.ID)
		submit = "Save"
		nameVal = existing.Name
		if existing.Driver != "" {
			driverVal = existing.Driver
		}
		existingHarness = strings.TrimSpace(existing.Harness)
		modelVal = existing.Model
		if existing.PermissionMode != "" {
			modeVal = appport.NormalizeBotPermissionMode(existing.PermissionMode)
		}
	}

	harnessOpts, _ := m.botHarnessDropdownOptions(existingHarness)
	harnessVal := harnessOpts[0]
	if existingHarness != "" {
		harnessVal = existingHarness
	}

	m.formModal.Open(title, submit, []kit.FormField{
		{ID: "name", Label: "Name", Kind: kit.FieldText, Value: nameVal, Required: true, Placeholder: "e.g. Codex Ops"},
		{ID: "driver", Label: "Driver", Kind: kit.FieldSelect, Dropdown: true, Value: driverVal, Options: []string{"harness", "llm"}},
		{ID: "harness", Label: "Harness", Kind: kit.FieldSelect, Dropdown: true, Value: harnessVal, Options: harnessOpts},
		{ID: "model", Label: "Model", Kind: kit.FieldText, Value: modelVal, Placeholder: "optional"},
		{ID: "permissionMode", Label: "Mode", Kind: kit.FieldSelect, Dropdown: true, Value: modeVal, Options: []string{appport.BotPermBypass, appport.BotPermConfirm, appport.BotPermReadOnly}},
		{ID: "apiKey", Label: "API Key", Kind: kit.FieldText, Secret: true, Placeholder: "LLM only (optional)"},
	}, formBotUpsert)

	syncBotFormStatus := func(fm *kit.FormModal) {
		if fm == nil {
			return
		}
		drv := strings.ToLower(strings.TrimSpace(fm.FieldValue("driver")))
		har := strings.TrimSpace(fm.FieldValue("harness"))
		if drv == "harness" && (har == "" || har == noHookedHarnessOption) {
			fm.SetStatus("No hooked harnesses — install hooks in Settings -> Ecosystem or switch Driver to llm", kit.ToneWarning)
			return
		}
		fm.SetStatus("", kit.ToneNeutral)
	}
	m.formModal.OnChange = func(_ string, fm *kit.FormModal) {
		syncBotFormStatus(fm)
	}
	m.formModal.Validate = func(values map[string]string, _ map[string]bool) string {
		drv := strings.ToLower(strings.TrimSpace(values["driver"]))
		if drv == "" {
			drv = "harness"
		}
		har := strings.TrimSpace(values["harness"])
		if drv == "harness" && (har == "" || har == noHookedHarnessOption) {
			return "No hooked harness selected — install hooks in Settings -> Ecosystem or choose llm driver"
		}
		return ""
	}
	syncBotFormStatus(m.formModal)
	m.overlay = overlayForm
	return m.refreshLaunchToolsCmd()
}

func (m *WorkbenchModel) executeBotFormResult(kind formActionKind, res kit.FormResult) (runtime.Cmd, bool) {
	if kind != formBotUpsert {
		return nil, false
	}
	name := strings.TrimSpace(res.Values["name"])
	if name == "" {
		return nil, true
	}
	driver := strings.ToLower(strings.TrimSpace(res.Values["driver"]))
	if driver == "" {
		driver = "harness"
	}
	harness := strings.TrimSpace(res.Values["harness"])
	if driver == "harness" && (harness == "" || harness == noHookedHarnessOption) {
		return m.pushToast(kit.ToastWarning, "Bot Profile", "No hooked harness selected"), true
	}
	if driver != "harness" {
		harness = ""
	}
	req := appport.BotProfileUpsertRequest{
		ID:             m.editingBotID,
		Name:           name,
		Driver:         driver,
		Harness:        harness,
		Model:          strings.TrimSpace(res.Values["model"]),
		PermissionMode: appport.NormalizeBotPermissionMode(res.Values["permissionMode"]),
	}
	if key := strings.TrimSpace(res.Values["apiKey"]); key != "" {
		req.APIKey = key
	}
	m.editingBotID = ""
	return m.upsertBotProfileCmd(req), true
}

func (m *WorkbenchModel) openBotSidebarContextMenu(row sidebarRow, anchorX, anchorY int) {
	id := row.BotID
	data := menuTargetData{botID: id}
	isBypass := row.BotPermMode == appport.BotPermBypass
	isConfirm := row.BotPermMode == appport.BotPermConfirm
	isRO := row.BotPermMode == appport.BotPermReadOnly

	items := []kit.MenuItem{
		{ID: "bot:open", Label: "Open Bot Chat", Icon: "◈", Data: data},
		{ID: "bot:split_right", Label: "Split Right", Icon: "◫", Data: data},
		{Divider: true},
		{Header: true, Label: "PERMISSION MODE"},
		{ID: "bot:mode:bypass", Label: "Bypass (Default)", Checked: isBypass, Data: data},
		{ID: "bot:mode:confirm", Label: "Confirm Destructive", Checked: isConfirm, Data: data},
		{ID: "bot:mode:read-only", Label: "Read-Only", Checked: isRO, Data: data},
		{Divider: true},
	}
	if row.BotDriver == "harness" {
		lbl := "Show Backing Terminal"
		if info := m.lookupPaneInfo(row.BotBackingUID); info != nil && !info.Collapsed {
			lbl = "Hide Backing Terminal"
		}
		items = append(items, kit.MenuItem{
			ID:    "bot:terminal",
			Label: lbl,
			Icon:  "▸",
			Data:  menuTargetData{botID: id, paneUID: row.BotBackingUID},
		})
	}
	items = append(items,
		kit.MenuItem{ID: "bot:restart", Label: "Restart Session", Icon: "↺", Data: data},
		kit.MenuItem{ID: "bot:clear", Label: "Clear History", Icon: "⌫", Data: data},
		kit.MenuItem{ID: "bot:edit", Label: "Edit Profile…", Icon: "✎", Data: data},
	)
	if id != "" && id != "default" {
		items = append(items, kit.MenuItem{ID: "bot:delete", Label: "Delete Bot", Icon: "×", Tone: kit.ToneError, Data: data})
	}
	m.contextMenu.Open(row.Label, anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) executeBotSidebarMenuAction(item kit.MenuItem) (runtime.Cmd, bool) {
	data, _ := item.Data.(menuTargetData)
	switch item.ID {
	case "bot:open":
		return m.openOrFocusBotPane(data.botID), true
	case "bot:split_right":
		return m.splitBotPane("", "right", data.botID), true
	case "bot:mode:bypass":
		return m.setBotModeCmd(data.botID, appport.BotPermBypass), true
	case "bot:mode:confirm":
		return m.setBotModeCmd(data.botID, appport.BotPermConfirm), true
	case "bot:mode:read-only":
		return m.setBotModeCmd(data.botID, appport.BotPermReadOnly), true
	case "bot:terminal":
		return m.toggleBotBackingTerminal(data.paneUID), true
	case "bot:restart":
		return m.restartBotCmd(data.botID), true
	case "bot:clear":
		return m.clearBotCmd(data.botID), true
	case "bot:edit":
		return m.openBotProfileForm(m.findBotSummary(data.botID)), true
	case "bot:delete":
		return m.deleteBotProfileCmd(data.botID), true
	}
	return nil, false
}
