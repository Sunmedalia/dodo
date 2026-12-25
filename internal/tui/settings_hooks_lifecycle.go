package tui

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/config"
)

var lifecycleHookEvents = []struct {
	id, detail string
}{
	{"PreToolUse", "Run before a Native Agent tool executes"},
	{"PostToolUse", "Run after a Native Agent tool finishes"},
	{"PostEdit", "Run after file edits (e.g. gofmt / prettier / linter)"},
	{"Stop", "Run when a Native Agent turn finishes"},
}

func (ctrl *settingsController) openAddLifecycleHookModal(v *configPaneView) {
	a := ctrl.a
	items := make([]ModalItem, 0, len(lifecycleHookEvents))
	for _, ev := range lifecycleHookEvents {
		eventID := ev.id
		items = append(items, ModalItem{
			Label:  eventID,
			Detail: ev.detail,
			Action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Hook Command (" + eventID + ")",
					placeholder: `e.g. gofmt -w $DODO_FILE  or  "/path/with space/hook.sh" "--dir" "/tmp/My Project"`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							v.setEditError(err.Error())
							a.Toast(err.Error())
							return false
						}
						if len(fields) == 0 || strings.TrimSpace(fields[0]) == "" {
							v.setEditError("Enter a command to execute")
							a.Toast("Enter a command to execute")
							return false
						}
						hk := config.AgentHookConfig{
							Event:   eventID,
							Command: fields[0],
							Args:    fields[1:],
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.Hooks = append(c.Hooks, hk)
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save hook failed: " + err.Error())
							return false
						}
						a.Toast("Added lifecycle hook: " + eventID)
						return true
					},
				})
			},
		})
	}
	a.modalCtrl.openModal(&Modal{
		Title:       "Add Dodo Lifecycle Hook",
		Placeholder: "Select hook event…",
		Hint:        "Enter chooses event · Esc cancels",
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

func (ctrl *settingsController) openManageLifecycleHookModal(v *configPaneView, idx int, h config.AgentHookConfig) {
	a := ctrl.a
	tool := fallback(h.MatchTool, "*")
	argsJSON := formatArgsJSON(h.Args)
	cmdLine := h.Command
	if len(h.Args) > 0 {
		cmdLine += " " + argsJSON
	}
	toggleLbl := "Disable Hook"
	if h.Disabled {
		toggleLbl = "Enable Hook"
	}
	a.modalCtrl.openModal(&Modal{
		Title: fmt.Sprintf("Lifecycle Hook: %s (%s)", h.Event, tool),
		BodyLines: []string{
			"Command: " + fallback(h.Command, "(unset)"),
			"Args:    " + argsJSON,
			fmt.Sprintf("Matcher: %s · Timeout: %ds · Status: %s", tool, h.EffectiveTimeoutSec(), boolBadge(!h.Disabled)),
		},
		Hint: "Enter select · Esc cancel",
		Items: []ModalItem{
			{
				Label:  toggleLbl,
				Detail: "Switch this lifecycle hook ON / OFF in config.json",
				Badge:  boolBadge(h.Disabled),
				Action: func() {
					nextDisabled := !h.Disabled
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						if idx < 0 || idx >= len(c.Hooks) {
							return fmt.Errorf("hook index %d out of range", idx)
						}
						c.Hooks[idx].Disabled = nextDisabled
						return nil
					}); err != nil {
						a.Toast("Save hook failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("Hook %s: %s", h.Event, boolBadge(!nextDisabled)))
				},
			},
			{
				Label:  "Change Event…",
				Detail: "Switch hook trigger event without deleting (" + h.Event + ")",
				Badge:  h.Event,
				Action: func() {
					evItems := make([]ModalItem, 0, len(lifecycleHookEvents))
					for _, ev := range lifecycleHookEvents {
						evID := ev.id
						evItems = append(evItems, ModalItem{
							Label:  evID,
							Detail: ev.detail,
							Action: func() {
								if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
									if idx < 0 || idx >= len(c.Hooks) {
										return fmt.Errorf("hook index %d out of range", idx)
									}
									c.Hooks[idx].Event = evID
									return nil
								}); err != nil {
									a.Toast("Save hook failed: " + err.Error())
									return
								}
								a.Toast("Updated hook event: " + evID)
							},
						})
					}
					a.modalCtrl.openModal(&Modal{
						Title:       "Select Hook Event",
						Items:       evItems,
						NoBack:      true,
						mouseSelect: true,
					})
				},
			},
			{
				Label:  "Edit Command…",
				Detail: fallback(h.Command, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Hook Command (" + h.Event + ")",
						placeholder: "Executable path or command name",
						value:       h.Command,
						onSubmit: func(raw string) bool {
							cmd := strings.TrimSpace(raw)
							if cmd == "" {
								v.setEditError("Command is required")
								a.Toast("Command is required")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].Command = cmd
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook command")
							return true
						},
					})
				},
			},
			{
				Label:  "Edit Arguments…",
				Detail: argsJSON,
				Badge:  "JSON",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Hook Arguments (" + h.Event + ")",
						placeholder: `JSON array e.g. ["--dir","/tmp/My Project",""] (empty clears)`,
						value:       argsJSON,
						onSubmit: func(raw string) bool {
							args, err := parseArgsJSON(raw)
							if err != nil {
								v.setEditError("Invalid args: " + err.Error())
								a.Toast("Invalid args: " + err.Error())
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].Args = args
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook arguments")
							return true
						},
					})
				},
			},
			{
				Label:  "Edit Tool Matcher…",
				Detail: "Exact tool name (e.g. Bash, Write, Edit) or * for all tools",
				Badge:  tool,
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Tool Matcher (" + h.Event + ")",
						placeholder: "* or tool name (empty = all)",
						value:       h.MatchTool,
						onSubmit: func(raw string) bool {
							m := strings.TrimSpace(raw)
							if m == "*" {
								m = ""
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].MatchTool = m
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook matcher: " + fallback(m, "*"))
							return true
						},
					})
				},
			},
			{
				Label:  "Edit Timeout (sec)…",
				Detail: "0 = default 15s (1..120s)",
				Badge:  fmt.Sprintf("%ds", h.EffectiveTimeoutSec()),
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Hook Timeout (seconds)",
						placeholder: "0 = default 15s (1..120)",
						value:       strconv.Itoa(h.TimeoutSec),
						onSubmit: func(raw string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil || n < 0 || n > 120 {
								v.setEditError("Enter seconds between 0 and 120")
								a.Toast("Enter seconds between 0 and 120")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].TimeoutSec = n
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("Hook timeout: %ds", n))
							return true
						},
					})
				},
			},
			{
				Label:  "Delete Hook…",
				Detail: "Remove this hook from nativeAgent.hooks in config.json",
				Badge:  "Delete",
				Action: func() {
					a.modalCtrl.openConfirmDetailsModal(
						"Delete Lifecycle Hook?",
						[]string{
							fmt.Sprintf("Event:   %s (%s)", h.Event, tool),
							fmt.Sprintf("Command: %s", cmdLine),
						},
						"Yes, delete hook",
						func() {
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks = append(c.Hooks[:idx], c.Hooks[idx+1:]...)
								return nil
							}); err != nil {
								a.Toast("Delete hook failed: " + err.Error())
								return
							}
							a.Toast("Deleted lifecycle hook: " + h.Event)
						},
					)
				},
			},
			{
				Label:  "Cancel",
				Badge:  "Esc",
				Action: func() {},
			},
		},
		NoBack:      true,
		mouseSelect: true,
	})
}
