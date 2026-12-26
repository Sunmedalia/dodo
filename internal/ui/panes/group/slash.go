package group

import (
	"fmt"
	"strings"
	"unicode"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) syncTriggers() {
	tr, ok := m.composer.ActiveTrigger()
	if !ok {
		m.popupOpen = false
		return
	}
	q := strings.ToLower(strings.TrimSpace(tr.Query))
	var items []popupItem
	switch tr.Kind {
	case '@':
		if q == "" || strings.Contains("all", q) {
			items = append(items, popupItem{label: "@all", detail: "Notify all group members", insert: "@all "})
		}
		for _, mem := range m.members {
			alias := strings.TrimSpace(mem.Alias)
			if alias == "" {
				continue
			}
			if q == "" || strings.Contains(strings.ToLower(alias), q) || strings.Contains(strings.ToLower(mem.DisplayName), q) {
				det := mem.Role
				if det == "" {
					det = mem.AgentID
				}
				items = append(items, popupItem{label: "@" + alias, detail: det, insert: "@" + alias + " "})
			}
		}
	case '/':
		for _, sc := range groupSlashCommands {
			cmdName := strings.TrimPrefix(sc.cmd, "/")
			if q == "" || strings.HasPrefix(cmdName, q) || strings.Contains(cmdName, q) {
				ins := sc.cmd
				if sc.args != "" {
					ins += " "
				}
				items = append(items, popupItem{label: sc.cmd + " " + sc.args, detail: sc.desc, insert: ins})
			}
		}
	}
	if len(items) == 0 {
		m.popupOpen = false
		return
	}
	m.popupOpen = true
	m.popupKind = tr.Kind
	m.popupItems = items
	if m.popupSelected < 0 || m.popupSelected >= len(items) {
		m.popupSelected = 0
	}
}

func (m *Model) submitComposerText(text string, ctx pane.Context) runtime.Cmd {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "/") {
		return m.executeSlashCommand(trimmed, ctx)
	}
	if m.activeGroupID == "" {
		m.setNotice(kit.ToneWarning, "No group selected — use /new to create one", ctx)
		return nil
	}
	targets := extractMentions(trimmed)
	replyTo := m.replyToCode
	m.replyToCode = ""
	m.followBottom = true
	return m.postMessageCmd(appport.GroupPostRequest{
		Group:   m.activeGroupID,
		Body:    trimmed,
		ReplyTo: replyTo,
		Targets: targets,
	})
}

func extractMentions(text string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, f := range strings.Fields(text) {
		if !strings.HasPrefix(f, "@") || len(f) <= 1 {
			continue
		}
		tok := strings.TrimRight(f[1:], ".,;:!?)")
		if tok == "" || strings.Contains(tok, "/") {
			continue
		}
		low := strings.ToLower(tok)
		if !seen[low] {
			seen[low] = true
			out = append(out, tok)
		}
	}
	return out
}

func (m *Model) executeSlashCommand(line string, ctx pane.Context) runtime.Cmd {
	cmdName := line
	arg := ""
	if idx := strings.IndexFunc(line, unicode.IsSpace); idx >= 0 {
		cmdName = line[:idx]
		arg = strings.TrimSpace(line[idx:])
	}
	cmdName = strings.ToLower(strings.TrimSpace(cmdName))

	switch cmdName {
	case "/discuss":
		if m.activeGroupID == "" {
			m.setNotice(kit.ToneWarning, "No active group", ctx)
			return nil
		}
		if arg == "" {
			m.setNotice(kit.ToneWarning, "Usage: /discuss <topic or question>", ctx)
			return nil
		}
		m.followBottom = true
		return m.postMessageCmd(appport.GroupPostRequest{
			Group:   m.activeGroupID,
			Body:    arg,
			Targets: extractMentions(arg),
			Discuss: true,
		})
	case "/stop":
		if m.activeGroupID == "" {
			return nil
		}
		return m.stopGroupCmd(m.activeGroupID)
	case "/clear":
		if m.activeGroupID == "" {
			return nil
		}
		m.activeModal = modalConfirmClear
		m.confirmModal = kit.NewConfirmModal(
			m.paneUID+":clear",
			"Clear Group History",
			fmt.Sprintf("Clear all messages in #%s?", m.activeGroup.Name),
			kit.ConfirmOption{ID: "clear", Key: "y", Label: "Clear", Tone: kit.ToneError, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		return nil
	case "/topic":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			m.openEditTopicModal()
			return nil
		}
		return m.updateTopicCmd(m.activeGroupID, arg)
	case "/add":
		return m.openAddMemberPickerCmd(ctx)
	case "/remove":
		if arg == "" || m.activeGroupID == "" {
			m.setNotice(kit.ToneWarning, "Usage: /remove <alias>", ctx)
			return nil
		}
		return m.removeMemberCmd(m.activeGroupID, strings.TrimPrefix(arg, "@"))
	case "/wake":
		if m.activeGroupID == "" {
			return nil
		}
		var aliases []string
		if arg != "" {
			aliases = []string{strings.TrimPrefix(arg, "@")}
		}
		return m.wakeMembersCmd(m.activeGroupID, aliases)
	case "/hide":
		if m.activeGroupID == "" {
			return nil
		}
		var aliases []string
		if arg != "" {
			aliases = []string{strings.TrimPrefix(arg, "@")}
		}
		return m.hideMembersCmd(m.activeGroupID, aliases)
	case "/filter":
		m.filterSender = strings.TrimPrefix(arg, "@")
		m.rebuildFiltered()
		if m.filterSender == "" {
			m.setNotice(kit.ToneInfo, "Cleared sender filter", ctx)
		} else {
			m.setNotice(kit.ToneInfo, "Filtered by @"+m.filterSender, ctx)
		}
		return nil
	case "/search":
		m.searchQuery = arg
		m.rebuildFiltered()
		if arg == "" {
			m.setNotice(kit.ToneInfo, "Cleared search", ctx)
		} else {
			m.setNotice(kit.ToneInfo, fmt.Sprintf("%d matching messages", len(m.filtered)), ctx)
		}
		return nil
	case "/new":
		m.openCreateGroupModal()
		return nil
	case "/switch":
		m.openSwitchGroupPicker()
		return nil
	case "/archive":
		if m.activeGroupID == "" {
			return nil
		}
		return m.archiveGroupCmd(m.activeGroupID, !m.activeGroup.Archived)
	case "/delete":
		if m.activeGroupID == "" {
			return nil
		}
		m.activeModal = modalConfirmDelete
		m.confirmModal = kit.NewConfirmModal(
			m.paneUID+":delete",
			"Delete Group",
			fmt.Sprintf("Permanently delete group #%s?", m.activeGroup.Name),
			kit.ConfirmOption{ID: "delete", Key: "y", Label: "Delete", Tone: kit.ToneError, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		return nil
	default:
		m.setNotice(kit.ToneWarning, "Unknown group command: "+cmdName, ctx)
		return nil
	}
}
