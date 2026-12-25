package tui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/config"
)

func isValidMCPSecretKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter && c != '_' {
			return false
		}
		if !isLetter && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func parseMCPSecretInput(raw, defaultKey string) (key, value string, ok bool) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", "", false
	}
	if k, rhs, hasEq := strings.Cut(val, "="); hasEq {
		k = strings.TrimSpace(k)
		rhs = strings.TrimSpace(rhs)
		// Avoid misinterpreting base64 padding (e.g. "dGVzdA==") as KEY=VALUE.
		if isValidMCPSecretKey(k) && rhs != "" && strings.Trim(rhs, "=") != "" {
			return k, rhs, true
		}
	}
	return defaultKey, val, true
}

func parseToolOverrideInput(raw string) (toolID, target string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	idx := strings.IndexAny(s, " \t\r\n")
	if idx <= 0 {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	toolID = strings.TrimSpace(s[:idx])
	rest := strings.TrimSpace(s[idx:])
	if toolID == "" || rest == "" {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	if rest[0] == '"' || rest[0] == '\'' {
		quote := rest[0]
		if len(rest) < 2 || rest[len(rest)-1] != quote || strings.IndexByte(rest[1:len(rest)-1], quote) >= 0 {
			return "", "", fmt.Errorf("unterminated or invalid quotes in tool path")
		}
		rest = strings.TrimSpace(rest[1 : len(rest)-1])
		if rest == "" {
			return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
		}
	}
	return toolID, rest, nil
}

func (ctrl *settingsController) buildMCPEnvConfigItems(v *configPaneView, mcpID string) []configItem {
	a := ctrl.a
	srv := a.cfg.NativeAgent.MCPServers[mcpID]
	return ctrl.buildStringMapItems(
		v,
		"MCP",
		"MCP "+mcpID+" Env",
		"KEY=VALUE",
		srv.Env,
		func(next map[string]string) error {
			return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
				cur, ok := c.MCPServers[mcpID]
				if !ok {
					return fmt.Errorf("MCP server %q not found", mcpID)
				}
				cur.Env = next
				c.MCPServers[mcpID] = cur
				return nil
			})
		},
	)
}

func (ctrl *settingsController) buildMCPHeadersConfigItems(v *configPaneView, mcpID string) []configItem {
	a := ctrl.a
	srv := a.cfg.NativeAgent.MCPServers[mcpID]
	return ctrl.buildStringMapItems(
		v,
		"MCP",
		"MCP "+mcpID+" Header",
		"Header=Value",
		srv.Headers,
		func(next map[string]string) error {
			return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
				cur, ok := c.MCPServers[mcpID]
				if !ok {
					return fmt.Errorf("MCP server %q not found", mcpID)
				}
				cur.Headers = next
				c.MCPServers[mcpID] = cur
				return nil
			})
		},
	)
}

func (c *settingsController) openManageBoundMCPSecretsModal(v *configPaneView, entry config.DiscoveredMCPServer) {
	a := c.a
	bound, rebindReq := config.ResolveBoundMCPSecrets(entry, a.cfg.AgentMCPSecrets)
	var keys []string
	for k := range bound {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var items []ModalItem
	if rebindReq {
		items = append(items, ModalItem{
			Label:  "↻ Rebind Existing Secrets to Current Target",
			Detail: "Target changed; re-bind stored credentials to " + config.MCPTargetIdentity(entry.Config),
			Badge:  "Rebind",
			Action: func() {
				if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
					var oldSecrets map[string]string
					var oldKeys []string
					for bk, rec := range store {
						if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) && len(rec.Secrets) > 0 {
							oldKeys = append(oldKeys, bk)
							if oldSecrets == nil {
								oldSecrets = map[string]string{}
							}
							for sk, sv := range rec.Secrets {
								oldSecrets[sk] = sv
							}
						}
					}
					if len(oldSecrets) == 0 {
						return fmt.Errorf("no prior bound secrets in %s scope (add a new bound secret instead)", entry.EffectiveSource())
					}
					for _, bk := range oldKeys {
						delete(store, bk)
					}
					for sk, sv := range oldSecrets {
						next := config.SetBoundMCPSecret(store, entry, sk, sv)
						for k2, v2 := range next {
							store[k2] = v2
						}
					}
					return nil
				}); err != nil {
					a.Toast("Rebind failed: " + err.Error())
					return
				}
				a.Toast("Rebound secrets for MCP " + entry.ID)
			},
		})
	}
	for _, k := range keys {
		sk := k
		items = append(items, ModalItem{
			Label:  sk,
			Detail: "Bound secret key (stored in 0600 secret store) · Enter to update or clear",
			Badge:  "••••",
			Action: func() {
				v.startEdit(&configInlineEdit{
					title:       fmt.Sprintf("MCP Secret %s:%s", entry.ID, sk),
					placeholder: "Enter new secret value (empty removes key)",
					secret:      true,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
							if val == "" {
								bk := config.MCPSecretBindingKey(entry)
								if rec, ok := store[bk]; ok {
									delete(rec.Secrets, sk)
									if len(rec.Secrets) == 0 {
										delete(store, bk)
									} else {
										store[bk] = rec
									}
								}
								return nil
							}
							next := config.SetBoundMCPSecret(store, entry, sk, val)
							for k2, v2 := range next {
								store[k2] = v2
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if val == "" {
							a.Toast("Removed MCP secret " + sk)
						} else {
							a.Toast("Updated MCP secret " + sk)
						}
						return true
					},
				})
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "+ Add Bound Secret…",
		Detail: "Format: KEY=VALUE (referenced as ${secret:KEY} in env/headers)",
		Badge:  "Add",
		Action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add MCP Secret (" + entry.ID + ")",
				placeholder: "KEY=VALUE (e.g. Authorization=Bearer xxx)",
				secret:      true,
				onSubmit: func(raw string) bool {
					k, val, ok := strings.Cut(raw, "=")
					k = strings.TrimSpace(k)
					val = strings.TrimSpace(val)
					if !ok || k == "" || val == "" {
						v.setEditError("Format: KEY=VALUE")
						return false
					}
					if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
						next := config.SetBoundMCPSecret(store, entry, k, val)
						for k2, v2 := range next {
							store[k2] = v2
						}
						return nil
					}); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Saved bound MCP secret: " + k)
					return true
				},
			})
		},
	})
	if len(keys) > 0 || rebindReq {
		items = append(items, ModalItem{
			Label:  "Clear All Bound Secrets",
			Detail: "Delete all stored credentials for " + entry.ID,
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
					a.Toast("Clear MCP secrets failed: " + err.Error())
					return
				}
				a.Toast("Cleared bound secrets for MCP " + entry.ID)
			},
		})
	}
	a.modalCtrl.openModal(&Modal{
		Title:       "Bound MCP Secrets: " + entry.ID,
		Hint:        "Target: " + config.MCPTargetIdentity(entry.Config),
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

func (c *settingsController) buildExtraPathsConfigItems(v *configPaneView) []configItem {
	a := c.a
	items := make([]configItem, 0, len(a.cfg.ExtraPaths)+1)
	for _, raw := range a.cfg.ExtraPaths {
		p := raw
		items = append(items, configItem{
			id:         "extraPaths." + p,
			category:   "General",
			label:      shortenHomePath(p),
			detail:     "Enter removes",
			badge:      "Remove",
			badgeStyle: "warning",
			modified:   true,
			action: func() {
				if err := a.mutateExtraPaths(func(cur []string) ([]string, error) {
					var next []string
					for _, item := range cur {
						if item != p {
							next = append(next, item)
						}
					}
					return next, nil
				}); err != nil {
					a.Toast("Save extraPaths failed: " + err.Error())
					return
				}
				a.Toast("Removed PATH dir: " + shortenHomePath(p))
			},
		})
	}
	items = append(items, configItem{
		id:         "extraPaths.add",
		category:   "General",
		label:      "+ Add PATH Directory…",
		detail:     "Add bin directory",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add Extra PATH Directory",
				placeholder: "/path/to/bin or ~/bin",
				onSubmit: func(raw string) bool {
					dir := strings.TrimSpace(raw)
					if dir == "" {
						v.setEditError("Directory path cannot be empty")
						return false
					}
					if err := a.mutateExtraPaths(func(cur []string) ([]string, error) {
						return append(cur, dir), nil
					}); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added PATH dir: " + shortenHomePath(dir))
					return true
				},
			})
		},
	})
	return items
}

func (c *settingsController) buildToolsConfigItems(v *configPaneView) []configItem {
	a := c.a
	ids := make([]string, 0, len(a.cfg.Tools))
	for id := range a.cfg.Tools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := make([]configItem, 0, len(ids)+1)
	for _, id := range ids {
		tid := id
		target := a.cfg.Tools[id]
		items = append(items, configItem{
			id:         "tools." + tid,
			category:   "General",
			label:      tid,
			detail:     shortenHomePath(target),
			badge:      "Remove",
			badgeStyle: "warning",
			modified:   true,
			action: func() {
				if err := a.mutateTools(func(m map[string]string) error {
					delete(m, tid)
					return nil
				}); err != nil {
					a.Toast("Save tools failed: " + err.Error())
					return
				}
				a.Toast("Removed tool override: " + tid)
			},
		})
	}
	items = append(items, configItem{
		id:         "tools.add",
		category:   "General",
		label:      "+ Set Tool Override…",
		detail:     "<toolID> <path|cmd>",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Set Tool Override",
				placeholder: "<toolID> <absolute-path | ~/path | command>",
				onSubmit: func(raw string) bool {
					tid, cmdPath, err := parseToolOverrideInput(raw)
					if err != nil {
						v.setEditError(err.Error())
						a.Toast(err.Error())
						return false
					}
					if err := a.mutateTools(func(m map[string]string) error {
						m[tid] = cmdPath
						return nil
					}); err != nil {
						v.setEditError(err.Error())
						a.Toast("Save tools failed: " + err.Error())
						return false
					}
					a.Toast("Set tool override: " + tid)
					return true
				},
			})
		},
	})
	return items
}

func (c *settingsController) buildTrustedFoldersConfigItems(v *configPaneView) []configItem {
	a := c.a
	wsRoot := a.activeWorkspaceRoot()
	items := make([]configItem, 0, len(a.cfg.TrustedFolders)+1)
	for _, tf := range a.cfg.TrustedFolders {
		folder := tf
		detail := "Trusted folder"
		if wsRoot != "" && config.IsLocalFolderTrusted([]string{folder}, wsRoot) {
			detail = "Matches workspace"
		}
		items = append(items, configItem{
			id:         "trustedFolders." + folder,
			category:   "General",
			label:      shortenHomePath(folder),
			detail:     detail,
			badge:      "Remove",
			badgeStyle: "warning",
			modified:   true,
			action: func() {
				var next []string
				for _, cur := range a.cfg.TrustedFolders {
					if cur != folder {
						next = append(next, cur)
					}
				}
				if err := a.persistTrustedFolders(next); err != nil {
					a.Toast("Save trustedFolders failed: " + err.Error())
					return
				}
				a.Toast("Removed trusted folder: " + shortenHomePath(folder))
			},
		})
	}
	items = append(items, configItem{
		id:         "trustedFolders.add",
		category:   "General",
		label:      "+ Add Trusted Folder…",
		detail:     "Trust project directory",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add Trusted Folder",
				placeholder: "/path/to/workspace",
				value:       wsRoot,
				onSubmit: func(raw string) bool {
					dir := strings.TrimSpace(raw)
					if dir == "" {
						v.setEditError("Folder path cannot be empty")
						return false
					}
					if abs, err := filepath.Abs(dir); err == nil {
						dir = filepath.Clean(abs)
					}
					next := append(append([]string(nil), a.cfg.TrustedFolders...), dir)
					if err := a.persistTrustedFolders(next); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added trusted folder: " + shortenHomePath(dir))
					return true
				},
			})
		},
	})
	return items
}
