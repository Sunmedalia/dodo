package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/config"
)

func (c *settingsController) cachedWorkspaceMCP(v *configPaneView, wsRoot string) []config.DiscoveredMCPServer {
	a := c.a
	if v == nil || wsRoot == "" || a.catalogPort() == nil {
		return nil
	}
	if v.wsMCPDone && v.wsMCPRoot == wsRoot {
		return v.wsMCP
	}
	v.wsMCP = a.catalogPort().DiscoverWorkspaceMCP(context.Background(), wsRoot, false)
	v.wsMCPRoot = wsRoot
	v.wsMCPDone = true
	return v.wsMCP
}

func (ctrl *settingsController) buildMCPConfigItems(v *configPaneView) []configItem {
	a := ctrl.a
	wsRoot := a.activeWorkspaceRoot()
	var activeWSMCP []config.DiscoveredMCPServer
	var untrustedWSMCP []config.DiscoveredMCPServer
	if wsRoot != "" && a.catalogPort() != nil {
		wsMCP := ctrl.cachedWorkspaceMCP(v, wsRoot)
		if trusted, _, _ := ctrl.cachedWorkspaceTrustDetail(v, wsRoot); trusted {
			activeWSMCP = wsMCP
		} else {
			untrustedWSMCP = wsMCP
		}
	}
	entries := config.MergeMCPServers(a.cfg.NativeAgent.MCPServers, activeWSMCP)

	liveByID := map[string]contract.MCPServerStatus{}
	if ag := a.modalCtrl.activeAgent(); ag != nil {
		for _, st := range ag.MCPStatus() {
			liveByID[st.ID] = st
		}
	}

	items := make([]configItem, 0, len(entries)+len(untrustedWSMCP)+4)
	for _, entry := range entries {
		ent := entry
		sid := ent.ID
		srv := ent.Config
		tr := srv.EffectiveTransport()
		target := srv.Command
		if len(srv.Args) > 0 {
			target += " " + strings.Join(srv.Args, " ")
		}
		if tr == "http" {
			target = srv.URL
		}
		bound, rebindReq := config.ResolveBoundMCPSecrets(ent, a.cfg.AgentMCPSecrets)
		live, hasLive := liveByID[sid]
		if hasLive && live.SecretRebindRequired {
			rebindReq = true
		}

		lbl := sid
		if !srv.Disabled {
			lbl = "* " + lbl
		}
		detailParts := []string{tr, fallback(target, "(unset)"), fmt.Sprintf("%ds", srv.EffectiveTimeoutSec())}
		srcTag := ""
		if ent.EffectiveSource() != "global" {
			detailParts = append(detailParts, ent.EffectiveSource())
			srcTag = "[project]"
		}
		if rebindReq {
			detailParts = append(detailParts, "! rebind secret")
		} else if len(bound) > 0 {
			detailParts = append(detailParts, fmt.Sprintf("%d secret(s)", len(bound)))
		}
		badge := boolBadge(!srv.Disabled)
		bStyle := boolBadgeStyle(!srv.Disabled)
		if hasLive && !srv.Disabled {
			switch live.State {
			case contract.MCPStateConnected:
				badge = fmt.Sprintf("connected (%d)", len(live.Tools))
				bStyle = "success"
			case contract.MCPStateConnecting:
				badge = "connecting"
				bStyle = "accent"
			case contract.MCPStateError:
				badge = "error"
				bStyle = "warning"
			}
		}
		if rebindReq {
			badge = "rebind!"
			bStyle = "warning"
		}
		items = append(items, configItem{
			id:         "mcp." + sid,
			category:   "MCP",
			label:      lbl,
			detail:     strings.Join(detailParts, " · "),
			badge:      badge,
			badgeStyle: bStyle,
			sourceTag:  srcTag,
			modified:   true,
			keywords:   "mcp server " + sid + " " + tr,
			action:     func() { ctrl.openManageMCPServerModal(v, ent, live, hasLive) },
		})
	}

	for _, disc := range untrustedWSMCP {
		ent := disc
		items = append(items, configItem{
			id:         "mcp.ws.untrusted." + ent.ID,
			category:   "MCP",
			label:      fmt.Sprintf("[ws] %s", ent.ID),
			detail:     fmt.Sprintf("%s · %s (trust workspace to enable)", ent.EffectiveSource(), config.MCPTargetIdentity(ent.Config)),
			badge:      "untrusted",
			badgeStyle: "warning",
			sourceTag:  "[project]",
			action:     func() { ctrl.openManageMCPServerModal(v, ent, contract.MCPServerStatus{}, false) },
		})
	}

	items = append(items,
		configItem{
			id:         "mcp.add.stdio",
			category:   "MCP",
			label:      "+ Add Stdio MCP Server…",
			detail:     "<name> <cmd> [args…]",
			badge:      "Add stdio",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Add Stdio MCP Server",
					placeholder: `<name> <command> [args…]`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							v.setEditError(err.Error())
							a.Toast(err.Error())
							return false
						}
						if len(fields) < 2 || strings.TrimSpace(fields[0]) == "" || strings.TrimSpace(fields[1]) == "" {
							v.setEditError("Format: <name> <command> [args…]")
							a.Toast("Format: <name> <command> [args…]")
							return false
						}
						name := strings.TrimSpace(fields[0])
						srv := config.MCPServerConfig{
							Transport: "stdio",
							Command:   fields[1],
							Args:      fields[2:],
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							if c.MCPServers == nil {
								c.MCPServers = map[string]config.MCPServerConfig{}
							}
							if _, exists := c.MCPServers[name]; exists {
								return fmt.Errorf("MCP server %q already exists — select it above to edit", name)
							}
							c.MCPServers[name] = srv
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast("Added stdio MCP server: " + name)
						return true
					},
				})
			},
		},
		configItem{
			id:         "mcp.add.http",
			category:   "MCP",
			label:      "+ Add HTTP MCP Server…",
			detail:     "<name> <https://url>",
			badge:      "Add http",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Add HTTP MCP Server",
					placeholder: `<name> https://example.com/mcp`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							v.setEditError(err.Error())
							a.Toast(err.Error())
							return false
						}
						if len(fields) != 2 || strings.TrimSpace(fields[0]) == "" || strings.TrimSpace(fields[1]) == "" {
							v.setEditError("Format: <name> <url>")
							a.Toast("Format: <name> <url>")
							return false
						}
						name := strings.TrimSpace(fields[0])
						srv := config.MCPServerConfig{
							Transport: "http",
							URL:       strings.TrimSpace(fields[1]),
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							if c.MCPServers == nil {
								c.MCPServers = map[string]config.MCPServerConfig{}
							}
							if _, exists := c.MCPServers[name]; exists {
								return fmt.Errorf("MCP server %q already exists — select it above to edit", name)
							}
							c.MCPServers[name] = srv
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast("Added HTTP MCP server: " + name)
						return true
					},
				})
			},
		},
	)
	return items
}

func (ctrl *settingsController) openManageMCPServerModal(v *configPaneView, entry config.DiscoveredMCPServer, live contract.MCPServerStatus, hasLive bool) {
	a := ctrl.a
	id := entry.ID
	srv := entry.Config
	isGlobal := entry.EffectiveSource() == "global"
	tr := srv.EffectiveTransport()
	argsJSON := formatArgsJSON(srv.Args)
	target := srv.Command
	if len(srv.Args) > 0 {
		target += " " + argsJSON
	}
	if tr == "http" {
		target = srv.URL
	}
	boundSecrets, rebindReq := config.ResolveBoundMCPSecrets(entry, a.cfg.AgentMCPSecrets)
	if hasLive && live.SecretRebindRequired {
		rebindReq = true
	}

	secretSummary := "none"
	if len(boundSecrets) > 0 {
		skeys := make([]string, 0, len(boundSecrets))
		for k := range boundSecrets {
			skeys = append(skeys, k)
		}
		sort.Strings(skeys)
		secretSummary = strings.Join(skeys, ", ") + " (bound, 0600)"
	} else if rebindReq {
		secretSummary = "! rebind required (source or target changed)"
	}

	bodyLines := []string{
		fmt.Sprintf("Source: %s · Transport: %s · Timeout: %ds · Status: %s", entry.EffectiveSource(), tr, srv.EffectiveTimeoutSec(), boolBadge(!srv.Disabled)),
	}
	if tr == "http" {
		bodyLines = append(bodyLines, "Endpoint:  "+fallback(srv.URL, "(unset)"))
	} else {
		bodyLines = append(bodyLines, "Command:   "+fallback(srv.Command, "(unset)"))
		bodyLines = append(bodyLines, "Args:      "+argsJSON)
	}
	bodyLines = append(bodyLines, "Secrets:   "+secretSummary)
	if hasLive {
		liveLine := fmt.Sprintf("Runtime:   %s (%d tool(s), %d resource(s), %d prompt(s))", live.State, len(live.Tools), len(live.Resources), len(live.Prompts))
		if live.LastError != "" {
			liveLine += " · " + live.LastError
		}
		bodyLines = append(bodyLines, liveLine)
	}

	updateMCP := func(mutate func(*config.MCPServerConfig) error) error {
		return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			cur, ok := c.MCPServers[id]
			if !ok {
				return fmt.Errorf("MCP server %q not found", id)
			}
			if err := mutate(&cur); err != nil {
				return err
			}
			c.MCPServers[id] = cur
			return nil
		})
	}

	var items []ModalItem
	if isGlobal {
		toggleLbl := "Disable Server"
		if srv.Disabled {
			toggleLbl = "Enable Server"
		}
		items = append(items, ModalItem{
			Label:  toggleLbl,
			Detail: "Toggle this MCP server ON / OFF in config.json",
			Badge:  boolBadge(srv.Disabled),
			Action: func() {
				nextDisabled := !srv.Disabled
				if err := updateMCP(func(s *config.MCPServerConfig) error { s.Disabled = nextDisabled; return nil }); err != nil {
					a.Toast("Save MCP failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("MCP %s: %s", id, boolBadge(!nextDisabled)))
			},
		})
	}
	if isGlobal && tr == "http" {
		items = append(items,
			ModalItem{
				Label:  "Edit Endpoint URL…",
				Detail: fallback(srv.URL, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP " + id + " (http)",
						placeholder: "https://example.com/mcp",
						value:       srv.URL,
						onSubmit: func(raw string) bool {
							raw = strings.TrimSpace(raw)
							if raw == "" {
								v.setEditError("Endpoint URL cannot be empty")
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.URL = raw; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated MCP server: " + id)
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Edit HTTP Headers…",
				Detail: fmt.Sprintf("%d header(s) (supports ${env:VAR} and ${secret:KEY})", len(srv.Headers)),
				Badge:  "Headers",
				Action: func() { v.push(configPageFrame{kind: configPageMCPHeaders, mcpID: id}) },
			},
		)
	} else if isGlobal {
		items = append(items,
			ModalItem{
				Label:  "Edit Command…",
				Detail: fallback(srv.Command, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP Command (" + id + ")",
						placeholder: "Executable path or command name",
						value:       srv.Command,
						onSubmit: func(raw string) bool {
							cmd := strings.TrimSpace(raw)
							if cmd == "" {
								v.setEditError("Command cannot be empty")
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.Command = cmd; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated MCP command: " + id)
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Edit Arguments…",
				Detail: argsJSON,
				Badge:  "JSON",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP Arguments (" + id + ")",
						placeholder: `JSON array e.g. ["--dir","/tmp/My Project",""] (empty clears)`,
						value:       argsJSON,
						onSubmit: func(raw string) bool {
							args, err := parseArgsJSON(raw)
							if err != nil {
								v.setEditError("Invalid args: " + err.Error())
								a.Toast("Invalid args: " + err.Error())
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.Args = args; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated MCP arguments: " + id)
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Edit Env Variables…",
				Detail: fmt.Sprintf("%d var(s) (supports ${env:VAR} and ${secret:KEY})", len(srv.Env)),
				Badge:  "Env",
				Action: func() { v.push(configPageFrame{kind: configPageMCPEnv, mcpID: id}) },
			},
		)
	}

	defaultSecretKey := "MCP_API_TOKEN"
	secretPlaceholder := "Token value (or KEY=VALUE for ${secret:KEY})"
	if tr == "http" {
		defaultSecretKey = "Authorization"
		secretPlaceholder = "Bearer <token> (or KEY=VALUE for ${secret:KEY})"
	}
	secretBadge := fmt.Sprintf("%d key(s)", len(boundSecrets))
	if rebindReq {
		secretBadge = "rebind!"
	}
	items = append(items,
		ModalItem{
			Label:  "Set Bound Secret / Token…",
			Detail: fmt.Sprintf("Bound to %s target in 0600 secret store (default key: %s)", entry.EffectiveSource(), defaultSecretKey),
			Badge:  secretBadge,
			Action: func() {
				v.startEdit(&configInlineEdit{
					title:       "MCP Secret (" + id + ")",
					placeholder: secretPlaceholder,
					secret:      true,
					onSubmit: func(raw string) bool {
						secKey, secVal, ok := parseMCPSecretInput(raw, defaultSecretKey)
						if !ok {
							v.setEditError("Secret value cannot be empty")
							a.Toast("Secret value cannot be empty")
							return false
						}
						if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
							next := config.SetBoundMCPSecret(store, entry, secKey, secVal)
							for k2, v2 := range next {
								store[k2] = v2
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save MCP secret failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Saved bound MCP secret %s for %s (0600)", secKey, id))
						return true
					},
				})
			},
		},
		ModalItem{
			Label:  "Bound Secrets (0600)…",
			Detail: "Inspect, add, or rebind SHA-256 target-bound secrets for ${secret:KEY}",
			Badge:  secretBadge,
			Action: func() { ctrl.openManageBoundMCPSecretsModal(v, entry) },
		},
	)
	hasScopedStale := false
	if rebindReq {
		for _, rec := range a.cfg.AgentMCPSecrets {
			if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) && len(rec.Secrets) > 0 {
				hasScopedStale = true
				break
			}
		}
	}
	if len(boundSecrets) > 0 || hasScopedStale {
		items = append(items, ModalItem{
			Label:  "Clear Bound Secrets",
			Detail: "Remove saved credentials bound to this MCP server (" + entry.EffectiveSource() + ")",
			Badge:  "Clear",
			Action: func() {
				if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
					for bk, rec := range store {
						if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) {
							delete(store, bk)
						}
					}
					return nil
				}); err != nil {
					a.Toast("Clear MCP secret failed: " + err.Error())
					return
				}
				a.Toast("Cleared bound MCP secrets for " + id)
			},
		})
	}
	if ag := a.modalCtrl.activeAgent(); ag != nil && !srv.Disabled {
		items = append(items, ModalItem{
			Label:  "Reconnect Server",
			Detail: "Reconnect this MCP server in the active native agent session",
			Badge:  "Live",
			Action: func() {
				a.Toast("Reconnecting MCP " + id + "…")
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					msg, err := ag.ReconnectMCPServer(ctx, id)
					a.Post(func() {
						if err != nil {
							a.Toast("MCP reconnect failed: " + err.Error())
						} else if strings.TrimSpace(msg) != "" {
							a.Toast(msg)
						} else {
							a.Toast("Reconnected MCP: " + id)
						}
					})
				}()
			},
		})
	}
	if isGlobal {
		items = append(items,
			ModalItem{
				Label:  "Edit Timeout (sec)…",
				Detail: "0 = default 30s (2..300s)",
				Badge:  fmt.Sprintf("%ds", srv.EffectiveTimeoutSec()),
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP Timeout (" + id + ")",
						placeholder: "0 = default 30s (2..300)",
						value:       strconv.Itoa(srv.TimeoutSec),
						onSubmit: func(raw string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil || n < 0 || n > 300 {
								v.setEditError("Enter seconds between 0 and 300")
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.TimeoutSec = n; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("MCP %s timeout: %ds", id, n))
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Delete Server…",
				Detail: "Remove this server from nativeAgent.mcpServers in config.json",
				Badge:  "Delete",
				Action: func() {
					a.modalCtrl.openConfirmDetailsModal(
						"Delete MCP Server?",
						[]string{"Server: " + id, "Target: " + fallback(target, "(unset)")},
						"Yes, delete "+id,
						func() {
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								delete(c.MCPServers, id)
								return nil
							}); err != nil {
								a.Toast("Delete MCP failed: " + err.Error())
								return
							}
							_ = a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
								for bk, rec := range store {
									if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) {
										delete(store, bk)
									}
								}
								return nil
							})
							a.Toast("Deleted MCP server: " + id)
						},
					)
				},
			},
		)
	}
	items = append(items, ModalItem{Label: "Cancel", Badge: "Esc", Action: func() {}})
	a.modalCtrl.openModal(&Modal{
		Title:       "MCP Server: " + id,
		BodyLines:   bodyLines,
		Hint:        "Enter select · Esc cancel",
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}
