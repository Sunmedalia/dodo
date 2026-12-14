package tui

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
)

// --- Providers & Models Management (Preset -> Provider -> Models) ---

func validateProviderID(raw string, existing map[string]config.LLMProviderConfig) (string, error) {
	pID := strings.TrimSpace(raw)
	if pID == "" {
		return "", fmt.Errorf("Provider ID is required")
	}
	if strings.ContainsAny(pID, " \t\r\n\x00/\\{}$") {
		return "", fmt.Errorf("Provider ID cannot contain spaces, slashes, or braces")
	}
	for k := range existing {
		if strings.EqualFold(k, pID) {
			return "", fmt.Errorf("provider %q already exists", k)
		}
	}
	return pID, nil
}

func validateDraftBaseURLSyntax(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("Base URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("must be a valid http(s):// URL without credentials or fragments")
	}
	if port := u.Port(); port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("invalid port %q", port)
		}
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func cloneProviderConfig(pc config.LLMProviderConfig) config.LLMProviderConfig {
	out := pc
	if pc.Models != nil {
		out.Models = append([]config.ModelConfig(nil), pc.Models...)
	}
	if pc.Headers != nil {
		out.Headers = make(map[string]string, len(pc.Headers))
		for k, v := range pc.Headers {
			out.Headers[k] = v
		}
	}
	return out
}

func resolveEditableProvider(c *config.NativeAgentConfig, pID string, fallbackCfg config.LLMProviderConfig) config.LLMProviderConfig {
	if c.Providers == nil {
		c.Providers = map[string]config.LLMProviderConfig{}
	}
	cur, exists := c.Providers[pID]
	if !exists {
		cur = cloneProviderConfig(fallbackCfg)
	}
	return cur
}

func (a *App) buildEndpointsConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	providers := a.cfg.NativeAgent.Providers
	items := []configItem{
		{
			id:         "provider.add",
			category:   "Providers",
			label:      "+ Add Provider…",
			detail:     "Anthropic, OpenAI, Gemini, DeepSeek, Ollama, or Custom",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			keywords:   "add new custom provider preset endpoint baseurl api openai anthropic gemini deepseek ollama openrouter vllm proxy llm",
			action: func() {
				v.openProviderPresetsPage()
			},
		},
	}
	if len(providers) == 0 {
		items = append(items, configItem{
			id:         "provider.empty",
			category:   "Providers",
			label:      "No providers configured yet",
			detail:     "Press Enter to pick a provider preset (Anthropic, OpenAI, Gemini, DeepSeek, Ollama, Custom)",
			badge:      "Start " + navGlyph,
			badgeStyle: "warning",
			keywords:   "empty setup start provider",
			action: func() {
				v.openProviderPresetsPage()
			},
		})
		return items
	}
	for _, pid := range config.SortedProviderIDs(providers) {
		pID := pid
		pc := providers[pid]
		badge := pc.Kind
		bStyle := "accent"
		if pc.Disabled {
			badge = "disabled"
			bStyle = "warning"
		} else if pc.AllowInsecureHTTP {
			badge = pc.Kind + " · http"
			bStyle = "warning"
		}
		label := pID
		if name := strings.TrimSpace(pc.Name); name != "" && !strings.EqualFold(name, pID) {
			label = fmt.Sprintf("%s (%s)", name, pID)
		}
		detail := fallback(pc.BaseURL, "(default endpoint)")
		if _, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets); keySrc != "" {
			detail += " · key: " + keySrc
		} else if config.ProviderIsLocal(pc) {
			detail += " · local"
		} else {
			detail += " · no key"
		}
		modelCount := len(a.cfg.NativeAgent.ModelsForProvider(pID))
		detail += fmt.Sprintf(" · %d model(s)", modelCount)
		if len(pc.Headers) > 0 {
			detail += fmt.Sprintf(" · %d header(s)", len(pc.Headers))
		}
		kw := "provider endpoint baseurl header api key " + pID + " " + pc.Kind + " " + pc.Name + " " + pc.Preset
		items = append(items, configItem{
			id:         "provider." + pID,
			category:   "Providers",
			label:      label,
			detail:     detail,
			badge:      badge + " " + navGlyph,
			badgeStyle: bStyle,
			keywords:   kw,
			action: func() {
				v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID})
			},
		})
	}
	return items
}

func (a *App) buildProviderPresetsConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	presets := config.BuiltinProviderPresets()
	items := make([]configItem, 0, len(presets))
	for _, pr := range presets {
		preset := pr
		badge := "Preset " + navGlyph
		bStyle := "accent"
		if preset.LocalNoKey {
			badge = "Local " + navGlyph
			bStyle = "success"
		} else if preset.ID == "custom" {
			badge = "Custom " + navGlyph
			bStyle = "muted"
		}
		items = append(items, configItem{
			id:         "preset." + preset.ID,
			category:   "Providers",
			label:      preset.Label,
			detail:     preset.Description,
			badge:      badge,
			badgeStyle: bStyle,
			keywords:   "preset provider template " + preset.ID + " " + preset.Label + " " + preset.Kind + " " + preset.BaseURL,
			action: func() {
				v.openNewProviderFromPreset(preset, a.cfg.NativeAgent.Providers)
			},
		})
	}
	return items
}

func (a *App) buildNewProviderConfigItems(v *configPaneView, ag *core.AgentController) []configItem {
	d := &v.newProvider
	if d.kind == "" {
		d.kind = "openai-chat"
	}
	if d.preset == "" {
		d.preset = "custom"
	}
	presetLabel := d.preset
	isLocalPreset := d.preset == "ollama"
	if pr, ok := config.LookupProviderPreset(d.preset); ok {
		presetLabel = pr.Label
		isLocalPreset = pr.LocalNoKey
	}

	idBadge, idStyle := "required", "warning"
	if strings.TrimSpace(d.id) != "" {
		idBadge, idStyle = strings.TrimSpace(d.id), "accent"
	}
	urlBadge, urlStyle := "required", "warning"
	urlDetail := "API endpoint URL"
	if strings.TrimSpace(d.baseURL) != "" {
		urlBadge, urlStyle = "Edit", "accent"
		urlDetail = strings.TrimSpace(d.baseURL)
	}
	keyBadge, keyStyle := "(optional)", "muted"
	keyDetail := "Stored in secrets"
	if isLocalPreset {
		keyBadge = "local"
	}
	if strings.TrimSpace(d.apiKey) != "" {
		keyBadge, keyStyle = "set", "success"
	}

	canCreate := strings.TrimSpace(d.id) != "" && strings.TrimSpace(d.baseURL) != ""
	needsInsecureHTTP := false
	if strings.TrimSpace(d.baseURL) != "" && !d.allowInsecureHTTP {
		if u, err := validateDraftBaseURLSyntax(d.baseURL); err == nil && u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
			needsInsecureHTTP = true
		}
	}
	createBadge, createStyle := "Fill ID & URL", "warning"
	createDetail := "Fill ID & URL first"
	if canCreate && needsInsecureHTTP {
		createBadge, createStyle = "Enable HTTP", "warning"
		createDetail = "Enable LAN HTTP above"
	} else if canCreate {
		createBadge, createStyle = "Next " + a.navGlyph(), "success"
		createDetail = "Save & add models"
	}

	saveProvider := func(openAddModels bool) {
		pID, err := validateProviderID(d.id, a.cfg.NativeAgent.Providers)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		baseURL := strings.TrimSpace(d.baseURL)
		if baseURL == "" {
			a.Toast("Base URL is required")
			return
		}
		u, err := validateDraftBaseURLSyntax(baseURL)
		if err != nil {
			a.Toast("Base URL: " + err.Error())
			return
		}
		if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) && !d.allowInsecureHTTP {
			a.Toast("Enable 'Allow Insecure HTTP (LAN)' for plain http:// LAN endpoints")
			return
		}
		kind := strings.ToLower(strings.TrimSpace(d.kind))
		if !config.ValidProviderKind(kind) {
			kind = "openai-chat"
		}
		preset := strings.ToLower(strings.TrimSpace(d.preset))
		if !config.ValidProviderPreset(preset) {
			preset = "custom"
		}
		dispName := strings.TrimSpace(d.name)
		if dispName == "" {
			dispName = pID
		}
		apiKeyEnv := strings.TrimSpace(d.apiKeyEnv)
		apiKey := strings.TrimSpace(d.apiKey)
		allowHTTP := d.allowInsecureHTTP

		if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			if c.Providers == nil {
				c.Providers = map[string]config.LLMProviderConfig{}
			}
			if _, err := validateProviderID(pID, c.Providers); err != nil {
				return err
			}
			c.Providers[pID] = config.LLMProviderConfig{
				Preset:            preset,
				Kind:              kind,
				Name:              dispName,
				BaseURL:           baseURL,
				APIKeyEnv:         apiKeyEnv,
				AllowInsecureHTTP: allowHTTP,
			}
			return nil
		}); err != nil {
			a.Toast("Create provider failed: " + err.Error())
			return
		}

		var secretErr error
		if apiKey != "" {
			secretErr = a.persistAgentSecrets(func(secrets map[string]string) error {
				secrets[pID] = apiKey
				return nil
			})
		}

		v.newProvider = defaultNewProviderDraft()
		v.edit = nil
		// Replace the New Provider (and optional Preset selector) stack frames cleanly.
		for len(v.stack) > 1 && (v.stack[len(v.stack)-1].kind == configPageNewProvider || v.stack[len(v.stack)-1].kind == configPageProviderPresets) {
			v.stack = v.stack[:len(v.stack)-1]
		}
		if openAddModels {
			v.openAddModelPage(pID)
		} else {
			v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID})
		}

		if secretErr != nil {
			a.Toast(fmt.Sprintf("Saved provider %s, but saving API key failed: %v", pID, secretErr))
		} else if openAddModels {
			a.Toast("Saved provider " + pID + " — now add models")
		} else {
			a.Toast("Saved provider: " + pID)
		}
	}

	_ = ag
	return []configItem{
		{
			id:         "newProvider.preset",
			category:   "Providers",
			label:      "Provider Preset",
			detail:     "Auto-fill template",
			badge:      presetLabel,
			badgeStyle: "accent",
			action: func() {
				presets := config.BuiltinProviderPresets()
				modalItems := make([]ModalItem, 0, len(presets))
				for _, pr := range presets {
					preset := pr
					modalItems = append(modalItems, ModalItem{
						Label:  preset.Label,
						Detail: preset.Description,
						Badge:  preset.Kind,
						Action: func() {
							savedKey := d.apiKey
							*d = newProviderDraftFromPreset(preset, a.cfg.NativeAgent.Providers)
							d.apiKey = savedKey
							a.Toast("Applied preset: " + preset.Label)
						},
					})
				}
				a.openModal(&Modal{
					Title:       "Switch Provider Preset",
					Placeholder: "Choose preset…",
					Hint:        "Re-fills ID, Base URL, protocol & env var while preserving typed API key",
					Items:       modalItems,
					mouseSelect: true,
				})
			},
		},
		{
			id:         "newProvider.id",
			category:   "Providers",
			label:      "Provider ID",
			detail:     "Unique provider ID",
			badge:      idBadge,
			badgeStyle: idStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Provider ID",
					placeholder: "e.g. anthropic, openai-relay, openrouter, local-ollama",
					value:       d.id,
					onSubmit: func(raw string) bool {
						pID, err := validateProviderID(raw, a.cfg.NativeAgent.Providers)
						if err != nil {
							v.setEditError(err.Error())
							return false
						}
						d.id = pID
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.name",
			category:   "Providers",
			label:      "Display Name",
			detail:     "Label shown in pickers",
			badge:      fallback(strings.TrimSpace(d.name), fallback(strings.TrimSpace(d.id), "(auto)")),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Display Name",
					placeholder: "e.g. Anthropic Official, Company Relay, Local Ollama",
					value:       d.name,
					onSubmit: func(raw string) bool {
						d.name = strings.TrimSpace(raw)
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.kind",
			category:   "Providers",
			label:      "Protocol Kind",
			detail:     "API wire format",
			badge:      d.kind,
			badgeStyle: "accent",
			action: func() {
				kinds := []string{"anthropic", "openai-responses", "openai-chat", "gemini"}
				next := kinds[0]
				for i, k := range kinds {
					if strings.EqualFold(d.kind, k) {
						next = kinds[(i+1)%len(kinds)]
						break
					}
				}
				d.kind = next
				a.Toast("Protocol kind: " + next)
			},
		},
		{
			id:         "newProvider.baseURL",
			category:   "Providers",
			label:      "Base URL",
			detail:     urlDetail,
			badge:      urlBadge,
			badgeStyle: urlStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Provider Base URL",
					placeholder: "e.g. https://api.anthropic.com or https://openrouter.ai/api/v1",
					value:       d.baseURL,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						u, err := validateDraftBaseURLSyntax(val)
						if err != nil {
							v.setEditError(err.Error())
							return false
						}
						d.baseURL = val
						if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) && !d.allowInsecureHTTP {
							a.Toast("Tip: enable 'Allow Insecure HTTP (LAN)' below for plain http:// LAN endpoints")
						}
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.apiKey",
			category:   "Providers",
			label:      "API Key (Secret)",
			detail:     keyDetail,
			badge:      keyBadge,
			badgeStyle: keyStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Provider API Key",
					placeholder: "Paste API key (empty clears)…",
					value:       d.apiKey,
					secret:      true,
					onSubmit: func(raw string) bool {
						d.apiKey = strings.TrimSpace(raw)
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.apiKeyEnv",
			category:   "Providers",
			label:      "API Key Env Variable",
			detail:     "Env var name (optional)",
			badge:      fallback(strings.TrimSpace(d.apiKeyEnv), "(none)"),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "API Key Env Variable",
					placeholder: "e.g. ANTHROPIC_API_KEY (empty = stored secret only)",
					value:       d.apiKeyEnv,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if val != "" && strings.ContainsAny(val, "=\x00 \t\r\n") {
							v.setEditError("Invalid env var name (no spaces or '=')")
							return false
						}
						d.apiKeyEnv = val
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.allowInsecureHTTP",
			category:   "Providers",
			label:      "Allow Insecure HTTP (LAN)",
			detail:     "Allow plain http:// on LAN",
			badge:      boolBadge(d.allowInsecureHTTP),
			badgeStyle: boolBadgeStyle(d.allowInsecureHTTP),
			action: func() {
				d.allowInsecureHTTP = !d.allowInsecureHTTP
			},
		},
		{
			id:         "newProvider.createAndModels",
			category:   "Providers",
			label:      "✓ Save Provider & Add Models…",
			detail:     createDetail,
			badge:      createBadge,
			badgeStyle: createStyle,
			action:     func() { saveProvider(true) },
		},
		{
			id:         "newProvider.create",
			category:   "Providers",
			label:      "✓ Save Provider Only",
			detail:     "Save without adding models",
			badge:      "Save",
			badgeStyle: "muted",
			action:     func() { saveProvider(false) },
		},
	}
}

func (a *App) buildProviderDetailConfigItems(v *configPaneView, paneID int, pID string, ag *core.AgentController) []configItem {
	navGlyph := a.navGlyph()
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
	_ = paneID
	_ = ag

	// Keep item 0 as "Base URL" for navigation consistency.
	return []configItem{
		{
			id:         "provider." + pID + ".baseURL",
			category:   "Providers",
			label:      "Base URL",
			detail:     fallback(pc.BaseURL, "(default)"),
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
			id:         "provider." + pID + ".name",
			category:   "Providers",
			label:      "Display Name",
			detail:     "Picker label",
			badge:      pc.EffectiveName(pID),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       pID + " Display Name",
					placeholder: "e.g. Anthropic Relay, OpenRouter",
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
			id:         "provider." + pID + ".kind",
			category:   "Providers",
			label:      "Protocol Kind",
			detail:     "API wire format",
			badge:      fallback(pc.Kind, "openai-chat"),
			badgeStyle: "accent",
			action: func() {
				kinds := []string{"anthropic", "openai-responses", "openai-chat", "gemini"}
				next := kinds[0]
				for i, k := range kinds {
					if strings.EqualFold(pc.Kind, k) {
						next = kinds[(i+1)%len(kinds)]
						break
					}
				}
				if err := updateProv(func(p *config.LLMProviderConfig) error { p.Kind = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s protocol: %s", pID, next))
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
					placeholder: "e.g. OPENAI_API_KEY (empty clears)",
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
			id:         "provider." + pID + ".enabled",
			category:   "Providers",
			label:      "Provider Enabled",
			detail:     "Show bound models in model pickers",
			badge:      boolBadge(!pc.Disabled),
			badgeStyle: boolBadgeStyle(!pc.Disabled),
			action: func() {
				next := !pc.Disabled
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					cur := resolveEditableProvider(c, pID, pc)
					cur.Disabled = next
					c.Providers[pID] = cur
					if next && strings.TrimSpace(c.DefaultProvider) == pID {
						c.DefaultProvider = ""
						c.DefaultModel = ""
					}
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Provider %s: %s", pID, boolBadge(!next)))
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
		{
			id:         "provider." + pID + ".models",
			category:   "Providers",
			label:      "Bound Models",
			detail:     "View or edit models bound to this provider",
			badge:      fmt.Sprintf("%d model(s) %s", len(boundModels), navGlyph),
			badgeStyle: "accent",
			action:     func() { v.push(configPageFrame{kind: configPageProviderModels, providerID: pID}) },
		},
		{
			id:         "provider." + pID + ".addModel",
			category:   "Providers",
			label:      "+ Add Models to " + pID + "…",
			detail:     "Pick preset models, fetch /models API, or enter custom ID",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			action:     func() { v.openAddModelPage(pID) },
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
				a.openConfirmDetailsModal("Delete Provider?", details, "Yes, delete "+pID, func() {
					var removedModels int
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						removedModels = c.RemoveProviderCascade(pID)
						return nil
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
	}
}

func (a *App) buildProviderHeadersConfigItems(v *configPaneView, pID string) []configItem {
	pc := a.cfg.NativeAgent.Providers[pID]
	return a.buildStringMapItems(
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

func (a *App) buildProviderModelsConfigItems(v *configPaneView, pID string) []configItem {
	navGlyph := a.navGlyph()
	models := a.cfg.NativeAgent.ModelsForProvider(pID)
	activePID, _, activeModel := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	if ag := a.activeAgent(); ag != nil {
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
			label:      "+ Add Models to " + pID + "…",
			detail:     "Preset suggestions, live /models fetch, or custom ID",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			action:     func() { v.openAddModelPage(pID) },
		},
	}
	if len(models) == 0 {
		items = append(items, configItem{
			id:         "provider." + pID + ".model.empty",
			category:   "Models",
			label:      "No models bound to " + pID + " yet",
			detail:     "Press Enter to add models to this provider",
			badge:      "Add " + navGlyph,
			badgeStyle: "warning",
			action:     func() { v.openAddModelPage(pID) },
		})
		return items
	}
	for _, m := range models {
		mc := m
		isCur := pID == activePID && strings.EqualFold(mc.ID, activeModel)
		lbl := mc.EffectiveName()
		if !strings.EqualFold(lbl, mc.ID) {
			lbl = fmt.Sprintf("%s (%s)", lbl, mc.ID)
		}
		badge, bStyle := "Edit " + navGlyph, "muted"
		if mc.Disabled {
			badge, bStyle = "disabled " + navGlyph, "warning"
		} else if isCur {
			lbl = "* " + lbl
			badge, bStyle = "Active " + navGlyph, "accent"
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
				a.confirmDeleteModel(pID, mc.ID, nil)
			},
		})
	}
	return items
}

func (a *App) confirmDeleteModel(pID, mID string, onDeleted func()) {
	a.openConfirmDetailsModal("Remove Model?", []string{
		"Model:    " + mID,
		"Provider: " + pID,
	}, "Yes, remove "+mID, func() {
		if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			c.RemoveModel(pID, mID)
			return nil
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

func (a *App) buildModelsConfigItems(v *configPaneView, ag *core.AgentController) []configItem {
	navGlyph := a.navGlyph()
	enabledProviders := a.enabledProviderIDs()
	choices, _, activePID := a.buildModelChoices(ag)

	openAddModel := func() {
		if len(enabledProviders) == 0 {
			a.Toast("Add a provider first before adding models")
			v.openProviderPresetsPage()
			return
		}
		if len(enabledProviders) == 1 {
			v.openAddModelPage(enabledProviders[0])
			return
		}
		target := activePID
		if target == "" {
			target = enabledProviders[0]
		}
		a.openAddModelProviderPicker(v, target, func(pid string) {
			v.openAddModelPage(pid)
		})
	}

	provBadge := fmt.Sprintf("%d configured %s", len(a.cfg.NativeAgent.Providers), navGlyph)
	provStyle := "muted"
	if len(a.cfg.NativeAgent.Providers) == 0 {
		provBadge = "0 configured " + navGlyph
		provStyle = "warning"
	}

	items := []configItem{
		{
			id:         "model.add",
			category:   "Model",
			label:      "+ Add Model…",
			detail:     "Pick preset models, fetch /models API, or enter custom ID",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			keywords:   "add new model custom fetch live preset",
			action:     openAddModel,
		},
		{
			id:         "model.manageProviders",
			category:   "Model",
			label:      "Manage Providers…",
			detail:     "Add or edit API providers & credentials",
			badge:      provBadge,
			badgeStyle: provStyle,
			keywords:   "manage providers endpoints baseurl headers api key anthropic openai gemini deepseek ollama",
			action:     func() { v.push(configPageFrame{kind: configPageEndpoints}) },
		},
	}
	if len(choices) == 0 {
		if len(enabledProviders) == 0 {
			items = append(items, configItem{
				id:         "model.empty",
				category:   "Model",
				label:      "No providers or models configured yet",
				detail:     "Press Enter to add a Provider (Anthropic, OpenAI, Gemini, DeepSeek, Ollama, Custom)",
				badge:      "Add Provider " + navGlyph,
				badgeStyle: "warning",
				action:     func() { v.openProviderPresetsPage() },
			})
		} else {
			items = append(items, configItem{
				id:         "model.empty",
				category:   "Model",
				label:      "No models configured yet",
				detail:     "Press Enter to add a model to a configured provider",
				badge:      "Add Model " + navGlyph,
				badgeStyle: "warning",
				action:     openAddModel,
			})
		}
		return items
	}
	for _, c := range choices {
		ch := c
		it := ch.toConfigItem("Model")
		it.keywords = "model switch " + ch.providerID + " " + ch.modelID
		it.editAction = func() {
			v.push(configPageFrame{kind: configPageModelDetail, providerID: ch.providerID, modelID: ch.modelID})
		}
		it.deleteAction = func() {
			a.confirmDeleteModel(ch.providerID, ch.modelID, nil)
		}
		items = append(items, it)
	}
	return items
}

func (a *App) buildAddModelConfigItems(v *configPaneView, paneID int, pID string, ag *core.AgentController) []configItem {
	navGlyph := a.navGlyph()
	enabledProviders := a.enabledProviderIDs()
	if len(enabledProviders) == 0 {
		return []configItem{{
			id:         "addModel.noProviders",
			category:   "Model",
			label:      "+ Add Provider First…",
			detail:     "No enabled providers found — choose Anthropic, OpenAI, Gemini, DeepSeek, Ollama, or Custom",
			badge:      "Add " + navGlyph,
			badgeStyle: "warning",
			action:     func() { v.openProviderPresetsPage() },
		}}
	}
	pc, ok := a.cfg.NativeAgent.Providers[pID]
	if !ok || pc.Disabled {
		pID = enabledProviders[0]
		pc = a.cfg.NativeAgent.Providers[pID]
		v.current().providerID = pID
	}

	provDetail := fallback(pc.BaseURL, "(default)")
	if len(enabledProviders) > 1 {
		provDetail += " · Enter to switch provider"
	}
	provBadge := fmt.Sprintf("%s (%s)", pc.EffectiveName(pID), pID)
	if strings.EqualFold(pc.EffectiveName(pID), pID) {
		provBadge = pID
	}

	fetchLabel := "↻ Fetch Live Models from " + pID + " (/models API)…"
	fetchBadge := "Fetch"
	if v.remoteLoading && v.remotePID == pID {
		fetchLabel = spinnerGlyph(a.animFrame, a.ascii) + " Fetching models from " + pID + a.ellipsis()
		fetchBadge = "Loading"
	}

	items := []configItem{
		{
			id:         "addModel.provider",
			category:   "Model",
			label:      "Target Provider",
			detail:     provDetail,
			badge:      provBadge,
			badgeStyle: "accent",
			action: func() {
				a.openAddModelProviderPicker(v, pID, func(nextPID string) {
					v.current().providerID = nextPID
					if v.remotePID != nextPID {
						v.remoteSeq++
						v.remoteLoading = false
						v.remotePID = ""
						v.remoteModels = nil
					}
				})
			},
		},
		{
			id:         "addModel.fetch",
			category:   "Model",
			label:      fetchLabel,
			detail:     "Discover available models dynamically from provider endpoint (shortcut: f)",
			badge:      fetchBadge,
			badgeStyle: "accent",
			keywords:   "fetch live remote models api discover",
			action: func() {
				a.fetchConfigPaneModels(paneID, pID)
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
					placeholder: "e.g. claude-sonnet-4-6, gpt-5.4, deepseek-reasoner, qwen3:32b",
					onSubmit: func(raw string) bool {
						mID := strings.TrimSpace(raw)
						if mID == "" {
							v.setEditError("Model ID is required")
							return false
						}
						if err := a.commitConfiguredModel(ag, config.ModelConfig{
							ID:       mID,
							Provider: pID,
						}, false); err != nil {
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

	type candidate struct {
		id              string
		displayName     string
		contextWindow   int
		maxOutputTokens int
		source          string
	}
	seen := map[string]bool{}
	var candidates []candidate
	if v.remotePID == pID {
		for _, rm := range v.remoteModels {
			key := strings.ToLower(strings.TrimSpace(rm.ID))
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			candidates = append(candidates, candidate{
				id:              rm.ID,
				displayName:     rm.DisplayName,
				contextWindow:   rm.ContextWindow,
				maxOutputTokens: rm.MaxOutputTokens,
				source:          "remote /models",
			})
		}
	}
	for _, sm := range config.SuggestedModelsForProvider(pc) {
		key := strings.ToLower(strings.TrimSpace(sm))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		candidates = append(candidates, candidate{
			id:     sm,
			source: "preset",
		})
	}
	// Also surface already-configured models on this provider that weren't in suggestions/remote.
	for _, cm := range a.cfg.NativeAgent.ModelsForProvider(pID) {
		key := strings.ToLower(strings.TrimSpace(cm.ID))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		candidates = append(candidates, candidate{
			id:              cm.ID,
			displayName:     cm.Name,
			contextWindow:   cm.ContextWindow,
			maxOutputTokens: cm.MaxOutputTokens,
			source:          "configured",
		})
	}

	for _, cand := range candidates {
		c := cand
		existing, added := a.cfg.NativeAgent.FindModel(pID, c.id)
		isDisabled := added && existing.Disabled
		badge, bStyle := "+ Add", "accent"
		if isDisabled {
			badge, bStyle = "Disabled", "warning"
		} else if added {
			badge, bStyle = "Added ✓", "success"
		}
		info := llm.ResolveModelInfo(c.id, pc)
		ctxWin := c.contextWindow
		if ctxWin <= 0 {
			ctxWin = info.ContextWindow
		}
		detail := c.source
		if c.displayName != "" && !strings.EqualFold(c.displayName, c.id) {
			detail = c.displayName + " · " + detail
		}
		if ctxWin > 0 {
			detail = fmt.Sprintf("%s · %s", formatCompactTokens(ctxWin), detail)
		}
		mcToAdd := config.ModelConfig{
			ID:              c.id,
			Provider:        pID,
			Name:            c.displayName,
			ContextWindow:   c.contextWindow,
			MaxOutputTokens: c.maxOutputTokens,
		}
		if isDisabled {
			mcToAdd = existing
			mcToAdd.Disabled = false
		}
		items = append(items, configItem{
			id:         "addModel.item." + c.id,
			category:   "Model",
			label:      c.id,
			detail:     detail,
			badge:      badge,
			badgeStyle: bStyle,
			keywords:   "model add " + c.id + " " + c.displayName + " " + c.source,
			action: func() {
				if isDisabled {
					if err := a.commitConfiguredModel(ag, mcToAdd, false); err != nil {
						a.Toast("Enable model failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("Enabled model: %s / %s", pID, c.id))
					return
				}
				if added {
					if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
						na.RemoveModel(pID, c.id)
						return nil
					}); err != nil {
						a.Toast("Remove model failed: " + err.Error())
						return
					}
					a.Toast("Removed model: " + c.id)
					return
				}
				if err := a.commitConfiguredModel(ag, mcToAdd, false); err != nil {
					a.Toast("Add model failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Added model: %s / %s", pID, c.id))
			},
			activateAction: func() {
				if err := a.commitConfiguredModel(ag, mcToAdd, true); err != nil {
					a.Toast("Activate model failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Active model: %s / %s", pID, c.id))
			},
		})
	}
	return items
}

func (a *App) buildModelDetailConfigItems(v *configPaneView, pID, mID string, ag *core.AgentController) []configItem {
	mc, ok := a.cfg.NativeAgent.FindModel(pID, mID)
	if !ok {
		return []configItem{{label: "Model not found: " + mID, badgeStyle: "warning", action: func() { v.pop() }}}
	}
	activePID, _, activeModel := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	if ag != nil {
		snap := ag.Snapshot()
		if snap.ProviderID != "" {
			activePID = snap.ProviderID
		}
		if snap.Model != "" {
			activeModel = snap.Model
		}
	}
	isActive := pID == activePID && strings.EqualFold(mID, activeModel) && !mc.Disabled

	updateModel := func(mutate func(*config.ModelConfig)) error {
		return a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
			cur, found := na.FindModel(pID, mID)
			if !found {
				cur = mc
			}
			mutate(&cur)
			na.UpsertModel(cur)
			return nil
		})
	}

	thinkingBadge := "auto"
	thinkingStyle := "muted"
	if mc.SupportsThinking != nil {
		thinkingBadge = boolBadge(*mc.SupportsThinking)
		thinkingStyle = boolBadgeStyle(*mc.SupportsThinking)
	}

	enabledProviders := a.enabledProviderIDs()
	provDetail := "Provider owning this model"
	if len(enabledProviders) > 1 {
		provDetail = "Enter to move model to another configured provider"
	}

	return []configItem{
		{
			id:         "modelDetail.setActive",
			category:   "Model",
			label:      "Use as Active Model",
			detail:     fmt.Sprintf("%s / %s", pID, mID),
			badge:      boolBadge(isActive),
			badgeStyle: boolBadgeStyle(isActive),
			action: func() {
				if mc.Disabled {
					a.Toast("Enable model " + mID + " first")
					return
				}
				if pc, ok := a.cfg.NativeAgent.Providers[pID]; !ok || pc.Disabled {
					a.Toast("Enable provider " + pID + " first")
					return
				}
				if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
					na.DefaultProvider = pID
					na.DefaultModel = mID
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				if ag != nil {
					if err := ag.SetNativeProviderModel(pID, mID); err != nil {
						a.Toast(err.Error())
						return
					}
				}
				a.Toast(fmt.Sprintf("Active model: %s / %s", pID, mID))
			},
		},
		{
			id:         "modelDetail.name",
			category:   "Model",
			label:      "Display Name",
			detail:     "Friendly label shown in model pickers",
			badge:      fallback(mc.Name, "(auto: "+mc.ID+")"),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       mID + " Display Name",
					placeholder: "e.g. Claude Sonnet 4.6 (empty uses model ID)",
					value:       mc.Name,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if err := updateModel(func(m *config.ModelConfig) { m.Name = val }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated display name")
						return true
					},
				})
			},
		},
		{
			id:         "modelDetail.provider",
			category:   "Model",
			label:      "Provider",
			detail:     provDetail,
			badge:      pID,
			badgeStyle: "accent",
			action: func() {
				if len(enabledProviders) <= 1 {
					a.Toast("Only one enabled provider configured")
					return
				}
				a.openAddModelProviderPicker(v, pID, func(nextPID string) {
					if nextPID == pID {
						return
					}
					var movedActive bool
					if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
						cur, found := na.FindModel(pID, mID)
						if !found {
							cur = mc
						}
						movedActive = strings.TrimSpace(na.DefaultProvider) == pID && strings.EqualFold(strings.TrimSpace(na.DefaultModel), mID)
						na.RemoveModel(pID, mID)
						cur.Provider = nextPID
						na.UpsertModel(cur)
						if movedActive {
							na.DefaultProvider = nextPID
							na.DefaultModel = mID
						}
						return nil
					}); err != nil {
						a.Toast("Move model failed: " + err.Error())
						return
					}
					if (movedActive || isActive) && ag != nil && !mc.Disabled {
						_ = ag.SetNativeProviderModel(nextPID, mID)
					}
					v.current().providerID = nextPID
					a.Toast(fmt.Sprintf("Moved %s to provider %s", mID, nextPID))
				})
			},
		},
		{
			id:         "modelDetail.limits",
			category:   "Model",
			label:      "Context Window / Max Output",
			detail:     fmt.Sprintf("Ctx %s · Out %s", formatOptionalTokens(mc.ContextWindow), formatOptionalTokens(mc.MaxOutputTokens)),
			badge:      formatOptionalTokens(mc.ContextWindow),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       mID + " Context & Max Output",
					placeholder: "<contextWindow> [maxOutputTokens] (0 = auto)",
					value:       fmt.Sprintf("%d %d", mc.ContextWindow, mc.MaxOutputTokens),
					onSubmit: func(raw string) bool {
						fields := strings.Fields(raw)
						if len(fields) < 1 || len(fields) > 2 {
							v.setEditError("Format: <contextWindow> [maxOutputTokens]")
							return false
						}
						cw, err := strconv.Atoi(fields[0])
						if err != nil || cw < 0 {
							v.setEditError("Invalid contextWindow")
							return false
						}
						mo := mc.MaxOutputTokens
						if len(fields) == 2 {
							mo, err = strconv.Atoi(fields[1])
							if err != nil || mo < 0 {
								v.setEditError("Invalid maxOutputTokens")
								return false
							}
						}
						if err := updateModel(func(m *config.ModelConfig) {
							m.ContextWindow = cw
							m.MaxOutputTokens = mo
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated token limits for " + mID)
						return true
					},
				})
			},
		},
		{
			id:         "modelDetail.thinking",
			category:   "Model",
			label:      "Supports Thinking",
			detail:     "Override reasoning/thinking capability detection",
			badge:      thinkingBadge,
			badgeStyle: thinkingStyle,
			action: func() {
				var next *bool
				if mc.SupportsThinking == nil {
					t := true
					next = &t
				} else if *mc.SupportsThinking {
					f := false
					next = &f
				}
				if err := updateModel(func(m *config.ModelConfig) { m.SupportsThinking = next }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				lbl := "auto"
				if next != nil {
					lbl = boolBadge(*next)
				}
				a.Toast("Supports thinking: " + lbl)
			},
		},
		{
			id:         "modelDetail.enabled",
			category:   "Model",
			label:      "Model Enabled",
			detail:     "Show in model switcher & dropdown",
			badge:      boolBadge(!mc.Disabled),
			badgeStyle: boolBadgeStyle(!mc.Disabled),
			action: func() {
				next := !mc.Disabled
				if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
					cur, found := na.FindModel(pID, mID)
					if !found {
						cur = mc
					}
					cur.Disabled = next
					na.UpsertModel(cur)
					if next && strings.TrimSpace(na.DefaultProvider) == pID && strings.EqualFold(strings.TrimSpace(na.DefaultModel), mID) {
						na.DefaultModel = na.DefaultModelForProvider(pID)
						if na.DefaultModel == "" {
							na.DefaultProvider = ""
						}
					}
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Model %s: %s", mID, boolBadge(!next)))
			},
		},
		{
			id:         "modelDetail.delete",
			category:   "Model",
			label:      "× Remove Model…",
			detail:     fmt.Sprintf("Remove %s from %s", mID, pID),
			badge:      "Delete",
			badgeStyle: "warning",
			action: func() {
				a.confirmDeleteModel(pID, mID, func() {
					v.pop()
				})
			},
		},
	}
}

func formatOptionalTokens(n int) string {
	if n <= 0 {
		return "auto"
	}
	return formatCompactTokens(n)
}
