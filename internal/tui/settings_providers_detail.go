package tui

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/config"
)

func (ctrl *settingsController) buildProviderDetailConfigItems(v *configPaneView, pID string) []configItem {
	a := ctrl.a
	navGlyph := ctrl.navGlyph()
	pc, ok := a.cfg.NativeAgent.Providers[pID]
	if !ok {
		return []configItem{{label: "Provider not found: " + pID, badgeStyle: "warning", action: func() { v.pop() }}}
	}
	updateProv := func(mutate func(*config.LLMProviderConfig) error) error {
		return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			cur := resolveEditableProvider(c, pID, pc)
			if err := mutate(&cur); err != nil {
				return err
			}
			c.Providers[pID] = cur
			return nil
		})
	}

	_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
	keyBadge, keyStyle := "missing", "muted"
	keyDetail := "Stored in secrets"
	if keySrc != "" {
		keyBadge, keyStyle = keySrc, "success"
		if keySrc == "secrets" && a.cfg.SecretBackend == "keychain" {
			keyBadge = "keychain"
		}
		if strings.HasPrefix(keySrc, "env:") && strings.TrimSpace(a.cfg.AgentSecrets[pID]) != "" {
			keyDetail = "Env overrides stored"
		}
	} else if config.ProviderIsLocal(pc) {
		keyBadge, keyStyle = "local", "accent"
	}

	boundModels := a.cfg.NativeAgent.ModelsForProvider(pID)

	// Keep item 0 as "Base URL" for navigation consistency.
	items := []configItem{
		{
			id:         "provider." + pID + ".baseURL",
			category:   "Providers",
			label:      "Base URL",
			detail:     fallback(pc.BaseURL, "(missing)"),
			badge:      "Edit",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       pID + " Base URL",
					placeholder: "https://api.example.com/v1",
					value:       pc.BaseURL,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if err := updateProv(func(p *config.LLMProviderConfig) error { p.BaseURL = val; return nil }); err != nil {
							v.setEditError(err.Error())
							a.Toast("Invalid endpoint: " + err.Error())
							return false
						}
						a.Toast("Updated " + pID + " baseURL")
						return true
					},
				})
			},
		},
		{
			id:         "provider." + pID + ".apiKey",
			category:   "Providers",
			label:      "API Key (Secret)",
			detail:     keyDetail,
			badge:      keyBadge,
			badgeStyle: keyStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "API Key for " + pID,
					placeholder: "Paste API key (empty clears saved key)…",
					secret:      true,
					onSubmit: func(raw string) bool {
						key := strings.TrimSpace(raw)
						if err := a.persistAgentSecrets(func(secrets map[string]string) error {
							if key == "" {
								delete(secrets, pID)
							} else {
								secrets[pID] = key
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save key failed: " + err.Error())
							return false
						}
						if key == "" {
							a.Toast("Cleared saved API key for " + pID)
						} else {
							a.Toast("Saved API key for " + pID + " (applied live)")
						}
						return true
					},
				})
			},
		},
		{
			id:         "provider." + pID + ".kind",
			category:   "Providers",
			label:      "API Protocol",
			detail:     "API wire format",
			badge:      fallback(pc.Kind, "openai-chat"),
			badgeStyle: "accent",
			action: func() {
				next := nextProviderKind(pc.Kind)
				if err := updateProv(func(p *config.LLMProviderConfig) error { p.Kind = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s protocol: %s", pID, next))
			},
		},
		advancedProviderItem(v),
	}
	if v.current().advanced {
		items = append(items, []configItem{
			{
				id:         "provider." + pID + ".name",
				category:   "Providers",
				label:      "Display Name",
				detail:     "Picker label",
				badge:      pc.EffectiveName(pID),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " Display Name",
						placeholder: "e.g. Work Relay",
						value:       pc.Name,
						onSubmit: func(raw string) bool {
							val := strings.TrimSpace(raw)
							if err := updateProv(func(p *config.LLMProviderConfig) error { p.Name = val; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated " + pID + " display name")
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".apiKeyEnv",
				category:   "Providers",
				label:      "API Key Env Variable",
				detail:     "Env var name (empty = stored secret only)",
				badge:      fallback(pc.APIKeyEnv, "(none)"),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " API Key Env Var",
						placeholder: "e.g. MY_API_KEY (empty clears)",
						value:       pc.APIKeyEnv,
						onSubmit: func(raw string) bool {
							val := strings.TrimSpace(raw)
							if err := updateProv(func(p *config.LLMProviderConfig) error { p.APIKeyEnv = val; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated " + pID + " apiKeyEnv")
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".allowInsecureHTTP",
				category:   "Providers",
				label:      "Allow Insecure HTTP (LAN)",
				detail:     "Allow plain http:// on LAN",
				badge:      boolBadge(pc.AllowInsecureHTTP),
				badgeStyle: boolBadgeStyle(pc.AllowInsecureHTTP),
				action: func() {
					next := !pc.AllowInsecureHTTP
					if err := updateProv(func(p *config.LLMProviderConfig) error { p.AllowInsecureHTTP = next; return nil }); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("%s AllowInsecureHTTP: %s", pID, boolBadge(next)))
				},
			},
			{
				id:         "provider." + pID + ".timeoutSec",
				category:   "Providers",
				label:      "HTTP Timeout (sec)",
				detail:     "0 = 180s default",
				badge:      fmt.Sprintf("%ds", pc.EffectiveTimeoutSec()),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " Timeout (sec)",
						placeholder: "0 = default 180s (10..600)",
						value:       strconv.Itoa(pc.TimeoutSec),
						onSubmit: func(raw string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil || n < 0 || n > 600 {
								v.setEditError("Enter seconds between 0 and 600")
								return false
							}
							if err := updateProv(func(p *config.LLMProviderConfig) error { p.TimeoutSec = n; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("%s timeout: %ds", pID, n))
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".contextWindow",
				category:   "Providers",
				label:      "Default Context Window / Max Output",
				detail:     fmt.Sprintf("Ctx %s · Out %s (fallback for models)", formatOptionalTokens(pc.ContextWindow), formatOptionalTokens(pc.MaxOutputTokens)),
				badge:      formatOptionalTokens(pc.ContextWindow),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " Context & Max Output",
						placeholder: "e.g. 200000 16384 (or 0 0 to clear)",
						value:       fmt.Sprintf("%d %d", pc.ContextWindow, pc.MaxOutputTokens),
						onSubmit: func(raw string) bool {
							fields := strings.Fields(raw)
							if len(fields) < 1 || len(fields) > 2 {
								v.setEditError("Format: <contextWindow> [maxOutputTokens]")
								return false
							}
							cw, err := strconv.Atoi(fields[0])
							if err != nil || cw < 0 {
								v.setEditError("Invalid contextWindow integer")
								return false
							}
							mo := pc.MaxOutputTokens
							if len(fields) == 2 {
								mo, err = strconv.Atoi(fields[1])
								if err != nil || mo < 0 {
									v.setEditError("Invalid maxOutputTokens integer")
									return false
								}
							}
							if err := updateProv(func(p *config.LLMProviderConfig) error {
								p.ContextWindow = cw
								p.MaxOutputTokens = mo
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated " + pID + " token limits")
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".headers",
				category:   "Providers",
				label:      "Custom HTTP Headers",
				detail:     "Extra request headers",
				badge:      fmt.Sprintf("%d header(s) %s", len(pc.Headers), navGlyph),
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageProviderHeaders, providerID: pID}) },
			},
		}...)
	}
	items = append(items, ctrl.buildProviderModelsConfigItems(v, pID)...)
	return append(items, []configItem{
		{
			id:         "provider." + pID + ".enabled",
			category:   "Providers",
			label:      "Provider Enabled",
			detail:     "Show bound models in model pickers",
			badge:      boolBadge(!pc.Disabled),
			badgeStyle: boolBadgeStyle(!pc.Disabled),
			action: func() {
				next := !pc.Disabled
				if err := ctrl.persistModelAvailabilityChange(func(c *config.NativeAgentConfig) {
					cur := resolveEditableProvider(c, pID, pc)
					c.Providers[pID] = cur
					c.SetProviderDisabled(pID, next)
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Provider %s: %s", pID, boolBadge(!next)))
			},
		},
		{
			id:         "provider." + pID + ".delete",
			category:   "Providers",
			label:      "× Delete Provider…",
			detail:     "Remove provider and its bound models",
			badge:      "Delete",
			badgeStyle: "warning",
			action: func() {
				details := []string{
					"Provider: " + pID,
					"BaseURL:  " + pc.BaseURL,
				}
				if len(boundModels) > 0 {
					details = append(details, fmt.Sprintf("Models:   %d bound model(s) will also be removed", len(boundModels)))
				}
				a.modalCtrl.openConfirmDetailsModal("Delete Provider?", details, "Yes, delete "+pID, func() {
					var removedModels int
					if err := ctrl.persistModelAvailabilityChange(func(c *config.NativeAgentConfig) {
						removedModels = c.RemoveProviderCascade(pID)
					}); err != nil {
						a.Toast("Delete provider failed: " + err.Error())
						return
					}
					if strings.TrimSpace(a.cfg.AgentSecrets[pID]) != "" {
						_ = a.persistAgentSecrets(func(secrets map[string]string) error {
							delete(secrets, pID)
							return nil
						})
					}
					v.pop()
					if removedModels > 0 {
						a.Toast(fmt.Sprintf("Deleted provider %s and %d model(s)", pID, removedModels))
					} else {
						a.Toast("Deleted provider: " + pID)
					}
				})
			},
		},
	}...)
}

func (ctrl *settingsController) buildProviderHeadersConfigItems(v *configPaneView, pID string) []configItem {
	a := ctrl.a
	pc := a.cfg.NativeAgent.Providers[pID]
	return ctrl.buildStringMapItems(
		v,
		"Providers",
		pID+" HTTP Header",
		"Header=Value",
		pc.Headers,
		func(next map[string]string) error {
			return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
				cur := resolveEditableProvider(c, pID, pc)
				cur.Headers = next
				c.Providers[pID] = cur
				return nil
			})
		},
	)
}

func (c *settingsController) buildProviderModelsConfigItems(v *configPaneView, pID string) []configItem {
	a := c.a
	navGlyph := c.navGlyph()
	models := a.cfg.NativeAgent.ModelsForProvider(pID)
	activePID, _, activeModel := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	if ag := a.modalCtrl.activeAgent(); ag != nil {
		snap := ag.Snapshot()
		if snap.ProviderID != "" {
			activePID = snap.ProviderID
		}
		if snap.Model != "" {
			activeModel = snap.Model
		}
	}

	items := []configItem{
		{
			id:         "provider." + pID + ".model.add",
			category:   "Models",
			label:      "+ Add Model…",
			detail:     "Fetch /models or enter an ID",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			action:     func() { v.openAddModelPage(pID) },
		},
	}
	if a.cfg.NativeAgent.Providers[pID].Disabled {
		items = nil
	}
	for _, m := range models {
		mc := m
		isCur := pID == activePID && strings.EqualFold(mc.ID, activeModel)
		lbl := mc.EffectiveName()
		if !strings.EqualFold(lbl, mc.ID) {
			lbl = fmt.Sprintf("%s (%s)", lbl, mc.ID)
		}
		badge, bStyle := "Edit "+navGlyph, "muted"
		if mc.Disabled {
			badge, bStyle = "disabled "+navGlyph, "warning"
		} else if isCur {
			lbl = "* " + lbl
			badge, bStyle = "Active "+navGlyph, "accent"
		}
		detail := fmt.Sprintf("ctx=%s · out=%s", formatOptionalTokens(mc.ContextWindow), formatOptionalTokens(mc.MaxOutputTokens))
		items = append(items, configItem{
			id:         fmt.Sprintf("provider.%s.model.%s", pID, mc.ID),
			category:   "Models",
			label:      lbl,
			detail:     detail,
			badge:      badge,
			badgeStyle: bStyle,
			action: func() {
				v.push(configPageFrame{kind: configPageModelDetail, providerID: pID, modelID: mc.ID})
			},
			deleteAction: func() {
				c.confirmDeleteModel(pID, mc.ID, nil)
			},
		})
	}
	return items
}

func (ctrl *settingsController) confirmDeleteModel(pID, mID string, onDeleted func()) {
	a := ctrl.a
	a.modalCtrl.openConfirmDetailsModal("Remove Model?", []string{
		"Model:    " + mID,
		"Provider: " + pID,
	}, "Yes, remove "+mID, func() {
		if err := ctrl.persistModelAvailabilityChange(func(c *config.NativeAgentConfig) {
			c.RemoveModel(pID, mID)
		}); err != nil {
			a.Toast("Remove model failed: " + err.Error())
			return
		}
		if onDeleted != nil {
			onDeleted()
		}
		a.Toast("Removed model: " + mID)
	})
}

func (c *settingsController) buildAddModelConfigItems(v *configPaneView, paneID int, pID string, ag AgentPanePort) []configItem {
	a := c.a
	pc, ok := a.cfg.NativeAgent.Providers[pID]
	if !ok || pc.Disabled {
		return []configItem{{label: "Provider unavailable", action: func() { v.pop() }}}
	}
	fetchLabel := "↻ Fetch Live Models from " + pID + " (/models API)…"
	fetchBadge := "Fetch"
	if v.remoteLoading && v.remotePID == pID {
		fetchLabel = spinnerGlyph(a.animFrame, a.ascii) + " Fetching models from " + pID + a.ellipsis()
		fetchBadge = "Loading"
	}

	items := []configItem{
		{
			id:         "addModel.fetch",
			category:   "Model",
			label:      fetchLabel,
			detail:     "Discover available models dynamically from provider endpoint (shortcut: f)",
			badge:      fetchBadge,
			badgeStyle: "accent",
			keywords:   "fetch live remote models api discover",
			action: func() {
				c.fetchConfigPaneModels(paneID, pID)
			},
		},
		{
			id:         "addModel.custom",
			category:   "Model",
			label:      "+ Enter Custom Model ID…",
			detail:     "Manually type any model ID to bind to " + pID,
			badge:      "Manual",
			badgeStyle: "accent",
			keywords:   "custom manual model id type",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Add Custom Model ID (" + pID + ")",
					placeholder: "e.g. model-a",
					onSubmit: func(raw string) bool {
						mID := strings.TrimSpace(raw)
						if mID == "" {
							v.setEditError("Model ID is required")
							return false
						}
						if _, exists := a.cfg.NativeAgent.FindModel(pID, mID); exists {
							v.setEditError("Model already configured")
							return false
						}
						if err := c.commitConfiguredModels(ag, config.ModelConfig{
							ID:       mID,
							Provider: pID,
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Add model failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Added model: %s / %s", pID, mID))
						return true
					},
				})
			},
		},
	}

	if v.remotePID != pID {
		return items
	}
	frame := v.current()
	if frame.selectedModels == nil {
		frame.selectedModels = map[string]bool{}
	}
	selected := frame.selectedModels
	seen := map[string]bool{}
	for _, m := range a.cfg.NativeAgent.ModelsForProvider(pID) {
		seen[strings.ToLower(m.ID)] = true
	}
	var batch []config.ModelConfig
	for _, rm := range v.remoteModels {
		id := strings.TrimSpace(rm.ID)
		key := strings.ToLower(id)
		if id == "" || seen[key] {
			continue
		}
		seen[key] = true

		badge := "[ ]"
		if selected[id] {
			badge = "[x]"
			batch = append(batch, config.ModelConfig{Provider: pID, ID: id, Name: rm.DisplayName, ContextWindow: rm.ContextWindow, MaxOutputTokens: rm.MaxOutputTokens})
		}
		items = append(items, configItem{
			id:         "addModel.item." + id,
			category:   "Model",
			label:      id,
			detail:     rm.DisplayName,
			badge:      badge,
			badgeStyle: "accent",
			action:     func() { selected[id] = !selected[id] },
		})
	}
	if len(items) > 2 {
		save := configItem{
			id: "addModel.save", category: "Model",
			label: "Save Selected", badge: fmt.Sprint(len(batch)), badgeStyle: "success",
			action: func() {
				if len(batch) == 0 {
					a.Toast("Select models first")
					return
				}
				if err := c.commitConfiguredModels(ag, batch...); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				v.pop()
			}}
		items = append([]configItem{save}, items...)
	}
	return items
}
