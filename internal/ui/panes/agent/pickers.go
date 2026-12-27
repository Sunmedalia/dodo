package agent

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) openRewindPicker() {
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerRewind
	m.pickerBusy = true
	p := kit.NewFuzzyPicker("agent-rewind:"+m.paneUID, "Rewind Checkpoint")
	p.Placeholder = "Filter checkpoints…"
	p.EmptyText = "Loading checkpoints…"
	p.Modal.WidthPct = 82
	p.Modal.HeightPct = 70
	m.picker = p
}

func (m *Model) openResumePicker() {
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerResume
	m.pickerBusy = true
	p := kit.NewFuzzyPicker("agent-resume:"+m.paneUID, "Resume Session")
	p.Placeholder = "Filter saved sessions…"
	p.EmptyText = "Loading sessions…"
	p.Modal.WidthPct = 82
	p.Modal.HeightPct = 70
	m.picker = p
}

func (m *Model) handleRewindPointsMsg(msg rewindPointsMsg, ctx pane.Context) {
	if m.activePicker != pickerRewind || m.picker == nil {
		return
	}
	m.pickerBusy = false
	if msg.err != nil {
		m.activePicker = pickerNone
		m.setNotice(fmt.Sprintf("Rewind list failed: %v", msg.err), kit.ToneError, ctx)
		return
	}
	m.depth.rewindCache = append(m.depth.rewindCache[:0], msg.points...)
	items := make([]kit.PickerItem, 0, len(msg.points))
	for _, pt := range msg.points {
		id := pt.CheckpointID
		if id == "" {
			id = pt.ID
		}
		title := strings.TrimSpace(pt.Prompt)
		if title == "" {
			title = id
		}
		cat := "chat"
		detail := "conversation only"
		if pt.FilesCount > 0 {
			cat = fmt.Sprintf("%df", pt.FilesCount)
			previewFiles := pt.Files
			if len(previewFiles) > 3 {
				previewFiles = previewFiles[:3]
			}
			if len(previewFiles) > 0 {
				detail = fmt.Sprintf("%d file(s): %s", pt.FilesCount, strings.Join(previewFiles, ", "))
				if pt.FilesCount > 3 {
					detail += "…"
				}
			} else {
				detail = fmt.Sprintf("%d file(s)", pt.FilesCount)
			}
		}
		if strings.TrimSpace(pt.CreatedAt) != "" {
			detail = strings.TrimSpace(pt.CreatedAt) + " · " + detail
		}
		items = append(items, kit.PickerItem{
			ID:           id,
			Title:        title,
			Category:     cat,
			CategoryTone: kit.ToneInfo,
			Detail:       detail,
			Keywords:     strings.Join(pt.Files, " ") + " " + pt.ID,
			Data:         pt,
		})
	}
	m.picker.EmptyText = "No rewind checkpoints available"
	m.picker.SetItems(items)
}

func (m *Model) handleAgentSessionsMsg(msg agentSessionsMsg, ctx pane.Context) {
	if m.activePicker != pickerResume || m.picker == nil {
		return
	}
	m.pickerBusy = false
	if msg.err != nil {
		m.activePicker = pickerNone
		m.setNotice(fmt.Sprintf("Session list failed: %v", msg.err), kit.ToneError, ctx)
		return
	}
	items := make([]kit.PickerItem, 0, len(msg.sessions)+1)
	if len(msg.sessions) > 0 {
		items = append(items, kit.PickerItem{
			ID:           "__search_sessions",
			Title:        "Search Across All Transcripts (Full-Text)…",
			Category:     "search",
			CategoryTone: kit.ToneInfo,
			Detail:       "Search message bodies, tool calls, and outputs across saved sessions",
			Keywords:     "search grep find full text transcripts",
		})
	}
	for _, sess := range msg.sessions {
		title := strings.TrimSpace(sess.Title)
		if title == "" {
			title = sess.ID
		}
		isCur := m.sessionID != "" && sess.ID == m.sessionID
		cat := sess.Model
		tone := kit.ToneAccent
		if isCur {
			title = "* " + title
			cat = "current"
			tone = kit.ToneSuccess
		}
		var details []string
		if sess.MessageCount > 0 {
			details = append(details, fmt.Sprintf("%d msgs", sess.MessageCount))
		}
		if sess.Model != "" && isCur {
			details = append(details, sess.Model)
		}
		if sess.UpdatedAt != "" {
			details = append(details, sess.UpdatedAt)
		}
		items = append(items, kit.PickerItem{
			ID:           sess.ID,
			Title:        title,
			Category:     cat,
			CategoryTone: tone,
			Detail:       strings.Join(details, " · "),
			Keywords:     sess.ID + " " + sess.ProviderID + " " + sess.Model,
		})
	}
	m.picker.EmptyText = "No saved sessions available"
	m.picker.SetItems(items)
}

func (m *Model) handlePickerKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.picker == nil {
		m.activePicker = pickerNone
		return nil
	}
	if m.activePicker == pickerModel {
		switch kit.NormalizeKey(ev) {
		case "ctrl+f":
			pid := m.activeModelPickerProviderID()
			m.activePicker = pickerNone
			m.composerFocused = true
			m.composer.Focused = true
			cmd := m.openAgentConfigOverlay(agentCfgProviders)
			return runtime.Batch(cmd, m.fetchAgentCfgRemoteModelsForProvider(pid, false, ctx))
		case "ctrl+o":
			m.activePicker = pickerNone
			m.composerFocused = true
			m.composer.Focused = true
			return m.openAgentConfigOverlay(agentCfgProviders)
		}
	}
	if m.activePicker == pickerHistory && kit.NormalizeKey(ev) == "tab" {
		ev = tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
	}
	act := m.picker.HandleKey(ev)
	if act.Canceled {
		m.activePicker = pickerNone
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	}
	if act.TabChanged && m.activePicker == pickerModel {
		m.populateModelPickerItems()
		return nil
	}
	if act.Confirmed {
		return m.confirmPickerItem(act.Item, ctx)
	}
	return nil
}

func (m *Model) activeModelPickerProviderID() string {
	if m.picker != nil && m.picker.ActiveTab > 0 && m.picker.ActiveTab < len(m.modelPickerProvTabs) {
		return m.modelPickerProvTabs[m.picker.ActiveTab]
	}
	if m.providerID != "" {
		return m.providerID
	}
	if len(m.cfgOverlay.snap.Providers) > 0 {
		return m.cfgOverlay.snap.Providers[0].ID
	}
	return ""
}

func (m *Model) confirmPickerItem(item kit.PickerItem, ctx pane.Context) runtime.Cmd {
	mode := m.activePicker
	m.activePicker = pickerNone
	m.composerFocused = true
	m.composer.Focused = true

	if item.ID == "" {
		return nil
	}
	switch mode {
	case pickerRewind:
		if pt, ok := item.Data.(appport.RewindPointInfo); ok && m.advPort() != nil {
			if pt.FilesCount > 0 {
				m.openRewindConfirm(pt)
				return nil
			}
			// Conversation-only rewind point (node:<id>): restore prompt only after RPC succeeds.
			m.depth.pendingRewindPrompt = strings.TrimSpace(pt.Prompt)
			m.setNotice("Rewinding conversation…", kit.ToneInfo, ctx)
			return m.rewindWithOptionsCmd(item.ID, false)
		}
		m.setNotice("Rewinding…", kit.ToneInfo, ctx)
		return m.rewindAgentCmd(item.ID)
	case pickerResume, pickerSessionSearch:
		if item.ID == "__search_sessions" {
			m.openSessionSearchForm()
			return nil
		}
		if m.turnActive {
			m.setNotice("Cancel active turn (Esc/Ctrl+C) before resuming another session", kit.ToneWarning, ctx)
			return nil
		}
		m.setNotice("Resuming session…", kit.ToneInfo, ctx)
		return m.resumeAgentSessionCmd(item.ID)
	case pickerHistory:
		if raw, ok := item.Data.(string); ok && raw != "" {
			m.composer.SetValue(raw)
		}
		return nil
	case pickerVerify:
		cmd, _ := m.applyVerifyPolicy(item.ID, ctx)
		return cmd
	case pickerThinking:
		cmd, _ := m.setThinkingDisplayCmd(item.ID, ctx)
		return cmd
	case pickerModel:
		switch item.ID {
		case "__fetch_models":
			pid := m.activeModelPickerProviderID()
			cmd := m.openAgentConfigOverlay(agentCfgProviders)
			return runtime.Batch(cmd, m.fetchAgentCfgRemoteModelsForProvider(pid, false, ctx))
		case "__add_model":
			cmd := m.openAgentConfigOverlay(agentCfgModels)
			m.openModelForm(nil)
			return cmd
		case "__add_provider":
			cmd := m.openAgentConfigOverlay(agentCfgProviders)
			m.openProviderPresetPicker()
			return cmd
		case "__manage_cfg":
			return m.openAgentConfigOverlay(agentCfgProviders)
		}
		if mc, ok := item.Data.(modelChoiceData); ok && mc.modelID != "" {
			return m.selectModelAndPersistCmd(mc.providerID, mc.modelID)
		}
		return nil
	}
	return nil
}
