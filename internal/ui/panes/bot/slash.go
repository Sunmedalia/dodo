package bot

import (
	"fmt"
	"slices"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

type botCmdCategory struct {
	key   string
	title string
}

var botCmdCategories = []botCmdCategory{
	{"bot", "Bot & Harness"},
	{"session", "Session"},
	{"workbench", "Workbench"},
}

type botSlashSpec struct {
	cmd       string
	args      string
	category  string
	desc      string
	directRun bool // true = Enter executes when command takes no required args
	takesArgs bool // true = Tab inserts trailing space & opens arg popup
	secondary bool
}

var botSlashCommands = []botSlashSpec{
	// Bot & Harness
	{cmd: "/bot", args: "[id]", category: "bot", desc: "Switch active Bot", directRun: true, takesArgs: true},
	{cmd: "/new", args: "[harness] [name]", category: "bot", desc: "Create & switch to a Harness Bot", directRun: true, takesArgs: true},
	{cmd: "/harness", args: "<cli>", category: "bot", desc: "Switch current Bot harness CLI", directRun: false, takesArgs: true},
	{cmd: "/model", args: "[name]", category: "bot", desc: "Show or set Bot model override", directRun: true, takesArgs: true},
	{cmd: "/mode", args: "[bypass|confirm|read-only]", category: "bot", desc: "Set or cycle permission mode", directRun: true, takesArgs: true},
	{cmd: "/config", category: "bot", desc: "Open Bot settings", directRun: true},
	{cmd: "/settings", category: "bot", desc: "Open Bot settings", directRun: true, secondary: true},
	{cmd: "/delete", args: "[id]", category: "bot", desc: "Delete a non-default Bot", directRun: false, takesArgs: true},

	// Session
	{cmd: "/terminal", category: "session", desc: "Show or hide backing harness PTY", directRun: true},
	{cmd: "/pty", category: "session", desc: "Show or hide backing harness PTY", directRun: true, secondary: true},
	{cmd: "/restart", category: "session", desc: "Restart Bot session", directRun: true},
	{cmd: "/clear", category: "session", desc: "Clear transcript & reset session", directRun: true},
	{cmd: "/stop", category: "session", desc: "Stop active turn", directRun: true},
	{cmd: "/cancel", category: "session", desc: "Stop active turn", directRun: true, secondary: true},
	{cmd: "/help", category: "session", desc: "Show slash command reference", directRun: true},

	// Workbench shortcuts
	{cmd: "/ps", category: "workbench", desc: "Summarize workspaces, agents & git", directRun: true},
	{cmd: "/status", category: "workbench", desc: "Summarize workbench status", directRun: true, secondary: true},
	{cmd: "/ls", category: "workbench", desc: "List workspaces, tabs & panes", directRun: true},
	{cmd: "/panes", category: "workbench", desc: "List workspaces, tabs & panes", directRun: true, secondary: true},
	{cmd: "/diff", category: "workbench", desc: "Summarize git changes", directRun: true},
	{cmd: "/groups", category: "workbench", desc: "Open Group chat", directRun: true},
	{cmd: "/tasks", category: "workbench", desc: "Open Tasks dashboard", directRun: true},
	{cmd: "/wt", args: "[name]", category: "workbench", desc: "Open Worktrees or create one", directRun: true, takesArgs: true},
	{cmd: "/worktrees", category: "workbench", desc: "Open Worktrees", directRun: true, secondary: true},
	{cmd: "/inbox", category: "workbench", desc: "Show unread Inbox messages", directRun: true},
	{cmd: "/run", args: "<script>", category: "workbench", desc: "Run a project script", directRun: false, takesArgs: true},
	{cmd: "/ask", args: "<target> <prompt>", category: "workbench", desc: "Prompt another pane", directRun: false, takesArgs: true},
}

func (m *Model) executeSlashCommand(raw string, ctx pane.Context) runtime.Cmd {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	m.popupOpen = false
	fields := strings.Fields(text)
	cmdName := strings.ToLower(fields[0])
	arg := ""
	if len(fields) > 1 {
		arg = strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	}

	switch cmdName {
	case "/clear":
		return m.clearCmd()

	case "/restart":
		return m.restartCmd()

	case "/cancel", "/stop":
		return m.cancelCmd()

	case "/config", "/settings":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_settings", Target: "bot"})
		}
		return nil

	case "/terminal", "/pty":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "toggle_bot_terminal", Target: m.snap.BackingPaneUID})
		}
		return nil

	case "/groups":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_group"})
		}
		return nil

	case "/tasks":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_tasks"})
		}
		return nil

	case "/mode":
		if arg == "" {
			return m.setModeCmd(nextPermissionMode(m.effectivePermissionMode()), true)
		}
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case modeBypass:
			return m.setModeCmd(modeBypass, true)
		case modeConfirm:
			return m.setModeCmd(modeConfirm, true)
		case modeReadOnly, "ro":
			return m.setModeCmd(modeReadOnly, true)
		default:
			m.setNotice(kit.ToneWarning, "Usage: /mode [bypass|confirm|read-only]")
			return nil
		}

	case "/bot":
		if arg == "" {
			if len(m.bots) == 0 {
				return m.listBotsCmd()
			}
			names := make([]string, 0, len(m.bots))
			for _, b := range m.bots {
				mark := ""
				if strings.EqualFold(b.ID, m.BotID()) {
					mark = "*"
				}
				names = append(names, b.ID+mark)
			}
			m.setNotice(kit.ToneInfo, "Bots: "+strings.Join(names, ", "))
			return nil
		}
		target := strings.Fields(arg)[0]
		for _, b := range m.bots {
			if strings.EqualFold(b.ID, target) || strings.EqualFold(strings.TrimSpace(b.Name), arg) {
				target = b.ID
				break
			}
		}
		m.SetBotID(target)
		return runtime.Batch(m.loadSnapshotCmd(target), m.bindPaneCmd(target, m.paneUID, m.paneRef))

	case "/new":
		if arg == "" {
			if ctx.HostAction != nil {
				ctx.HostAction(pane.HostAction{Kind: "open_bot_editor"})
			}
			return nil
		}
		parts := strings.Fields(arg)
		harness := strings.ToLower(strings.TrimSpace(parts[0]))
		if m.hookedLoaded && !slices.Contains(m.hookedHarnesses, harness) {
			if len(m.hookedHarnesses) == 0 {
				m.setNotice(kit.ToneWarning, "No hooked harnesses installed — open /config to install hooks")
			} else {
				m.setNotice(kit.ToneWarning, fmt.Sprintf("Harness %q is not hooked (available: %s)", harness, strings.Join(m.hookedHarnesses, ", ")))
			}
			return nil
		}
		name := harness + " Bot"
		if len(parts) > 1 {
			name = strings.TrimSpace(strings.Join(parts[1:], " "))
		}
		return m.upsertBotCmd("new_bot", appport.BotProfileUpsertRequest{
			Name:           name,
			Driver:         "harness",
			Harness:        harness,
			PermissionMode: appport.BotPermBypass,
		})

	case "/harness":
		if arg == "" {
			m.setNotice(kit.ToneWarning, "Usage: /harness <cli>")
			return nil
		}
		harness := strings.ToLower(strings.Fields(arg)[0])
		if m.hookedLoaded && !slices.Contains(m.hookedHarnesses, harness) {
			if len(m.hookedHarnesses) == 0 {
				m.setNotice(kit.ToneWarning, "No hooked harnesses installed — open /config to install hooks")
			} else {
				m.setNotice(kit.ToneWarning, fmt.Sprintf("Harness %q is not hooked (available: %s)", harness, strings.Join(m.hookedHarnesses, ", ")))
			}
			return nil
		}
		botID := m.BotID()
		if botID == "" {
			botID = "default"
		}
		return m.upsertBotCmd("set_harness", appport.BotProfileUpsertRequest{
			ID:             botID,
			Name:           m.Title(),
			Driver:         "harness",
			Harness:        harness,
			Model:          strings.TrimSpace(m.snap.Model),
			PermissionMode: m.effectivePermissionMode(),
		})

	case "/model":
		if arg == "" {
			model := strings.TrimSpace(m.snap.Model)
			if model == "" {
				model = "(default)"
			}
			m.setNotice(kit.ToneInfo, "Model: "+model)
			return nil
		}
		botID := m.BotID()
		if botID == "" {
			botID = "default"
		}
		drv := strings.TrimSpace(m.snap.Driver)
		if drv == "" {
			drv = "llm"
		}
		return m.upsertBotCmd("set_model", appport.BotProfileUpsertRequest{
			ID:             botID,
			Name:           m.Title(),
			Driver:         drv,
			Harness:        strings.TrimSpace(m.snap.Harness),
			Kind:           strings.TrimSpace(m.snap.Kind),
			Model:          strings.TrimSpace(arg),
			PermissionMode: m.effectivePermissionMode(),
		})

	case "/delete":
		target := strings.TrimSpace(arg)
		if target == "" {
			target = m.BotID()
		}
		if target == "" || strings.EqualFold(target, "default") {
			m.setNotice(kit.ToneWarning, "Usage: /delete <bot-id> (default bot cannot be deleted)")
			return nil
		}
		return m.deleteBotCmd(target)

	case "/wt", "/worktrees":
		if arg == "" {
			if ctx.HostAction != nil {
				ctx.HostAction(pane.HostAction{Kind: "open_worktrees"})
			}
			return nil
		}
		return m.sendCmd("Create a new git worktree workspace named " + arg + " and report its ref and path.")

	case "/ps", "/status":
		return m.sendCmd("Summarize current workspaces, running/blocked agents, and git status concisely.")

	case "/ls", "/panes":
		return m.sendCmd("List all workspaces, tabs, and panes with refs and states.")

	case "/diff":
		return m.sendCmd("Inspect git status and diff in the active workspace and summarize key changes.")

	case "/inbox":
		return m.sendCmd("List unread Dodo inbox messages and summarize them.")

	case "/run":
		if arg == "" {
			return m.sendCmd("List available project scripts in the active workspace.")
		}
		return m.sendCmd("Run project script " + arg + " in the active workspace and report the result.")

	case "/ask":
		target, prompt, ok := strings.Cut(arg, " ")
		if !ok || strings.TrimSpace(prompt) == "" {
			m.setNotice(kit.ToneWarning, "Usage: /ask <target> <prompt>")
			return nil
		}
		return m.sendCmd(fmt.Sprintf("Prompt pane %s with %q and report its reply.", strings.TrimSpace(target), strings.TrimSpace(prompt)))

	case "/help":
		m.errText = ""
		m.snap.Messages = append(m.snap.Messages, appport.BotMessage{
			ID:       "local_help",
			Role:     "assistant",
			Finished: true,
			Text: "| Command | Action |\n| --- | --- |\n" +
				"| `/bot [id]` | Switch Bot |\n" +
				"| `/new [harness] [name]` | New Harness Bot |\n" +
				"| `/harness <cli>` | Switch Harness CLI |\n" +
				"| `/model [name]` | Show/set model |\n" +
				"| `/mode [bypass\\|confirm\\|read-only]` | Permission mode |\n" +
				"| `/terminal`, `/restart`, `/clear`, `/stop` | Backing PTY & turn control |\n" +
				"| `/ps`, `/ls`, `/diff`, `/groups`, `/tasks`, `/wt`, `/inbox`, `/run`, `/ask` | Workbench shortcuts |\n" +
				"| `/config`, `/delete [id]` | Settings & Bot removal |",
		})
		m.scroll = 0
		return nil

	default:
		// Pass unrecognized slash commands (e.g., Claude /compact, /cost) through to the active Bot/harness.
		return m.sendCmd(text)
	}
}
