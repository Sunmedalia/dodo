package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/core"
)

// --- Providers / Endpoints / Headers / Models ---

func validateCustomProviderID(raw string, existing map[string]config.LLMProviderConfig) (string, error) {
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
	for k := range config.DefaultNativeAgentProviders() {
		if strings.EqualFold(k, pID) {
			return "", fmt.Errorf("provider %q already exists (built-in)", k)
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

func (a *App) buildEndpointsConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	defaults := config.DefaultNativeAgentProviders()
	items := []configItem{
		{
			id:         "provider.add",
			category:   "Providers",
			label:      "+ Add Custom Provider…",
			detail:     "Create a custom LLM provider (ID, protocol, BaseURL, API key, default model)",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			keywords:   "add new custom provider endpoint baseurl api openai anthropic gemini openrouter vllm proxy llm",
			action: func() {
				v.openNewProviderPage()
			},
		},
	}
	for _, pid := range config.SortedProviderIDs(providers) {
		pID := pid
		pc := providers[pid]
		_, isBuiltin := defaults[pID]
		badge := pc.Kind
		bStyle := "muted"
		if pc.Disabled {
			badge = "disabled"
			bStyle = "warning"
		} else if pc.AllowInsecureHTTP {
			badge = pc.Kind + " · http"
			bStyle = "warning"
		} else if !isBuiltin {
			badge = "custom · " + pc.Kind
			bStyle = "accent"
		}
		detail := fallback(pc.BaseURL, "(default endpoint)")
		if _, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets); keySrc != "" {
			detail += " · key: " + keySrc
		}
		if len(pc.Headers) > 0 {
			detail += fmt.Sprintf(" · %d header(s)", len(pc.Headers))
		}
		kw := "provider endpoint baseurl model header api key " + pID + " " + pc.Kind + " " + pc.Name
		if !isBuiltin {
			kw += " custom"
		}
		items = append(items, configItem{
			id:         "provider." + pID,
			category:   "Providers",
			label:      pID,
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

func (a *App) buildNewProviderConfigItems(v *configPaneView, ag *core.AgentController) []configItem {
	d := &v.newProvider
	if d.kind == "" {
		d.kind = "openai-chat"
	}
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}

	idBadge, idStyle := "required", "warning"
	if strings.TrimSpace(d.id) != "" {
		idBadge, idStyle = strings.TrimSpace(d.id), "accent"
	}
	urlBadge, urlStyle := "required", "warning"
	urlDetail := "API endpoint URL (e.g. https://openrouter.ai/api/v1, https://api.example.com/v1)"
	if strings.TrimSpace(d.baseURL) != "" {
		urlBadge, urlStyle = "Edit", "accent"
		urlDetail = strings.TrimSpace(d.baseURL) + " · Enter to edit"
	}
	keyBadge, keyStyle := "(optional)", "muted"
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
	createDetail := "Enter Provider ID and Base URL above, then press Enter to create"
	if canCreate && needsInsecureHTTP {
		createBadge, createStyle = "Enable HTTP", "warning"
		createDetail = "Enable 'Allow Insecure HTTP (LAN)' above to create a plain http:// LAN endpoint"
	} else if canCreate {
		createBadge, createStyle = "Create", "success"
		createDetail = fmt.Sprintf("Save %s (%s → %s)", strings.TrimSpace(d.id), d.kind, strings.TrimSpace(d.baseURL))
		if strings.TrimSpace(d.defaultModel) != "" {
			createDetail += " · model: " + strings.TrimSpace(d.defaultModel)
		}
	}

	return []configItem{
		{
			id:         "newProvider.id",
			category:   "Providers",
			label:      "Provider ID",
			detail:     "Unique identifier (e.g. openrouter, siliconflow, vllm, my-api)",
			badge:      idBadge,
			badgeStyle: idStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Custom Provider ID",
					placeholder: "e.g. openrouter, siliconflow, vllm, my-proxy",
					value:       d.id,
					onSubmit: func(raw string) bool {
						pID, err := validateCustomProviderID(raw, providers)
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
			id:         "newProvider.kind",
			category:   "Providers",
			label:      "Protocol Kind",
			detail:     "Wire protocol: openai-chat ↔ openai-responses ↔ anthropic ↔ gemini",
			badge:      d.kind,
			badgeStyle: "accent",
			action: func() {
				kinds := []string{"openai-chat", "openai-responses", "anthropic", "gemini"}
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
					title:       "Custom Provider Base URL",
					placeholder: "e.g. https://openrouter.ai/api/v1 or http://192.168.1.10:8000/v1",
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
			id:         "newProvider.defaultModel",
			category:   "Providers",
			label:      "Default Model",
			detail:     "Model ID to use (e.g. anthropic/claude-sonnet-4, gpt-4o, qwen3:32b)",
			badge:      fallback(strings.TrimSpace(d.defaultModel), "(optional)"),
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Default Model ID",
					placeholder: "e.g. anthropic/claude-sonnet-4, deepseek-chat, qwen3:32b",
					value:       d.defaultModel,
					onSubmit: func(raw string) bool {
						d.defaultModel = strings.TrimSpace(raw)
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.apiKey",
			category:   "Providers",
			label:      "API Key (Secret)",
			detail:     "Saved securely to 0600 secrets store (leave empty for local/keyless endpoints)",
			badge:      keyBadge,
			badgeStyle: keyStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Custom Provider API Key",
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
			detail:     "Optional env var checked before stored secret (e.g. OPENROUTER_API_KEY)",
			badge:      fallback(strings.TrimSpace(d.apiKeyEnv), "(none)"),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "API Key Env Variable",
					placeholder: "e.g. OPENROUTER_API_KEY (optional)",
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
			id:         "newProvider.name",
			category:   "Providers",
			label:      "Display Name",
			detail:     "Optional friendly label shown in pickers (defaults to Provider ID)",
			badge:      fallback(strings.TrimSpace(d.name), fallback(strings.TrimSpace(d.id), "(auto)")),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Display Name",
					placeholder: "e.g. OpenRouter, Local vLLM (optional)",
					value:       d.name,
					onSubmit: func(raw string) bool {
						d.name = strings.TrimSpace(raw)
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.allowInsecureHTTP",
			category:   "Providers",
			label:      "Allow Insecure HTTP (LAN)",
			detail:     "Permit plain http:// for trusted private LAN endpoints (never remote internet)",
			badge:      boolBadge(d.allowInsecureHTTP),
			badgeStyle: boolBadgeStyle(d.allowInsecureHTTP),
			action: func() {
				d.allowInsecureHTTP = !d.allowInsecureHTTP
			},
		},
		{
			id:         "newProvider.setAsActive",
			category:   "Providers",
			label:      "Set as Active Provider",
			detail:     "Switch Dodo Agent to this provider & default model immediately on create",
			badge:      boolBadge(d.setAsActive),
			badgeStyle: boolBadgeStyle(d.setAsActive),
			action: func() {
				d.setAsActive = !d.setAsActive
			},
		},
		{
			id:         "newProvider.create",
			category:   "Providers",
			label:      "✓ Create Custom Provider",
			detail:     createDetail,
			badge:      createBadge,
			badgeStyle: createStyle,
			action: func() {
				pID, err := validateCustomProviderID(d.id, a.cfg.NativeAgent.Providers)
				if err != nil {
					a.Toast(err.Error())
					return
				}
				baseURL := strings.TrimSpace(d.baseURL)
				if baseURL == "" {
					a.Toast("Base URL is required")
					return
				}
				if _, err := validateDraftBaseURLSyntax(baseURL); err != nil {
					a.Toast("Base URL: " + err.Error())
					return
				}
				kind := strings.ToLower(strings.TrimSpace(d.kind))
				if !config.ValidProviderKind(kind) {
					kind = "openai-chat"
				}
				defModel := strings.TrimSpace(d.defaultModel)
				dispName := strings.TrimSpace(d.name)
				if dispName == "" {
					dispName = pID
				}
				apiKeyEnv := strings.TrimSpace(d.apiKeyEnv)
				apiKey := strings.TrimSpace(d.apiKey)
				allowHTTP := d.allowInsecureHTTP
				activate := d.setAsActive

				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					if c.Providers == nil {
						c.Providers = map[string]config.LLMProviderConfig{}
					}
					if _, err := validateCustomProviderID(pID, c.Providers); err != nil {
						return err
					}
					pc := config.LLMProviderConfig{
						Kind:              kind,
						Name:              dispName,
						BaseURL:           baseURL,
						APIKeyEnv:         apiKeyEnv,
						DefaultModel:      defModel,
						AllowInsecureHTTP: allowHTTP,
					}
					if defModel != "" {
						pc.Models = []config.ModelConfig{{ID: defModel}}
					}
					c.Providers[pID] = pc
					if activate {
						c.DefaultProvider = pID
						c.DefaultModel = defModel
					}
					return nil
				}); err != nil {
					a.Toast("Create provider failed: " + err.Error())
					return
				}

				secretErr := error(nil)
				if apiKey != "" {
					secretErr = a.persistAgentSecrets(func(secrets map[string]string) error {
						secrets[pID] = apiKey
						return nil
					})
				}

				var activateErr error
				if activate && ag != nil && defModel != "" {
					activateErr = ag.SetNativeProviderModel(pID, defModel)
				}

				// Replace the New Custom Provider page with the created provider's detail page.
				v.newProvider = defaultNewProviderDraft()
				v.edit = nil
				if len(v.stack) > 0 {
					v.stack[len(v.stack)-1] = configPageFrame{kind: configPageProviderDetail, providerID: pID}
				} else {
					v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID})
				}

				if secretErr != nil {
					a.Toast(fmt.Sprintf("Created provider %s, but saving API key failed: %v", pID, secretErr))
				} else if activateErr != nil {
					a.Toast(fmt.Sprintf("Created provider %s (live switch skipped: %v)", pID, activateErr))
				} else if activate && defModel != "" {
					a.Toast(fmt.Sprintf("Created & activated provider: %s / %s", pID, defModel))
				} else if activate && defModel == "" {
					a.Toast("Created provider " + pID + " — set Default Model or Fetch Live Models to start using it")
				} else {
					a.Toast("Created custom provider: " + pID)
				}
			},
		},
	}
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

func resolveEditableProvider(c *config.NativeAgentConfig, pID string, fallbackCfg config.LLMProviderConfig, isBuiltin bool) config.LLMProviderConfig {
	if c.Providers == nil {
		c.Providers = map[string]config.LLMProviderConfig{}
	}
	cur, exists := c.Providers[pID]
	if !exists && !isBuiltin {
		cur = cloneProviderConfig(fallbackCfg)
	}
	return cur
}

func (a *App) buildProviderDetailConfigItems(v *configPaneView, paneID int, pID string, ag *core.AgentController) []configItem {
	navGlyph := a.navGlyph()
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pc, ok := providers[pID]
	if !ok {
		return []configItem{{label: "Provider not found: " + pID, badgeStyle: "warning", action: func() { v.pop() }}}
	}
	_, isBuiltin := config.DefaultNativeAgentProviders()[pID]
	updateProv := func(mutate func(*config.LLMProviderConfig) error) error {
		return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			cur := resolveEditableProvider(c, pID, pc, isBuiltin)
			if err := mutate(&cur); err != nil {
				return err
			}
			c.Providers[pID] = cur
			return nil
		})
	}

	// Keep item 0 as "Base URL" for backward compatibility with navigation tests.
	_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
	keyBadge, keyStyle := "missing", "muted"
	keyDetail := "Saved in 0600 secrets store · Enter to set or clear"
	if keySrc != "" {
		keyBadge, keyStyle = keySrc, "success"
		if keySrc == "secrets" && a.cfg.SecretBackend == "keychain" {
			keyBadge = "keychain"
		}
		if strings.HasPrefix(keySrc, "env:") && strings.TrimSpace(a.cfg.AgentSecrets[pID]) != "" {
			keyDetail = "Env overrides stored secret · Enter to edit stored secret"
		}
	} else if pID == "ollama" {
		keyBadge, keyStyle = "local", "accent"
	}

	activePID, _, _ := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	if ag != nil {
		if sp := ag.Snapshot().ProviderID; sp != "" {
			activePID = sp
		}
	}
	isActiveProvider := activePID == pID && !pc.Disabled

	items := []configItem{
		{
			id:         "provider." + pID + ".baseURL",
			category:   "Providers",
			label:      "Base URL",
			detail:     fallback(pc.BaseURL, "(default)") + " · Enter to edit",
			badge:      "Edit",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       pID + " Base URL",
					placeholder: "https://api.example.com/v1 (empty resets to default)",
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
			id:         "provider." + pID + ".setActive",
			category:   "Providers",
			label:      "Use as Active Provider",
			detail:     "Switch Dodo Agent to " + pID + " (uses default model or first configured model)",
			badge:      boolBadge(isActiveProvider),
			badgeStyle: boolBadgeStyle(isActiveProvider),
			action: func() {
				if pc.Disabled {
					a.Toast("Enable provider " + pID + " first")
					return
				}
				targetModel := strings.TrimSpace(pc.DefaultModel)
				if targetModel == "" && len(pc.Models) > 0 {
					targetModel = strings.TrimSpace(pc.Models[0].ID)
				}
				if targetModel == "" {
					if cat := catalogModelsForProvider(pID, pc.Kind); len(cat) > 0 {
						targetModel = cat[0]
					}
				}
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					c.DefaultProvider = pID
					c.DefaultModel = targetModel
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				if ag != nil && targetModel != "" {
					if err := ag.SetNativeProviderModel(pID, targetModel); err != nil {
						a.Toast(err.Error())
						return
					}
				}
				if targetModel != "" {
					a.Toast(fmt.Sprintf("Active provider: %s / %s", pID, targetModel))
				} else {
					a.Toast("Active provider: " + pID + " (set a Default Model or Custom Model ID)")
				}
			},
		},
		{
			id:         "provider." + pID + ".name",
			category:   "Providers",
			label:      "Display Name",
			detail:     "Friendly name shown in pickers",
			badge:      pc.EffectiveName(pID),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       pID + " Display Name",
					placeholder: "e.g. OpenRouter, Local vLLM",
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
			id:         "provider." + pID + ".allowInsecureHTTP",
			category:   "Providers",
			label:      "Allow Insecure HTTP (LAN)",
			detail:     "Permit plain http:// for trusted private LAN endpoints (never remote internet)",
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
			id:         "provider." + pID + ".enabled",
			category:   "Providers",
			label:      "Provider Enabled",
			detail:     "Enable or disable this provider in model pickers & auto-selection",
			badge:      boolBadge(!pc.Disabled),
			badgeStyle: boolBadgeStyle(!pc.Disabled),
			action: func() {
				next := !pc.Disabled
				if err := updateProv(func(p *config.LLMProviderConfig) error { p.Disabled = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Provider %s: %s", pID, boolBadge(!next)))
			},
		},
		{
			id:         "provider." + pID + ".kind",
			category:   "Providers",
			label:      "Protocol Kind",
			detail:     "Wire protocol: anthropic ↔ openai-chat ↔ openai-responses ↔ gemini",
			badge:      fallback(pc.Kind, "openai-chat"),
			badgeStyle: "accent",
			action: func() {
				kinds := []string{"anthropic", "openai-chat", "openai-responses", "gemini"}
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
			detail:     "Environment variable name checked before stored secrets",
			badge:      fallback(pc.APIKeyEnv, "(none)"),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       pID + " API Key Env Var",
					placeholder: "e.g. OPENAI_API_KEY, OPENROUTER_API_KEY",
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
			id:         "provider." + pID + ".defaultModel",
			category:   "Providers",
			label:      "Default Model",
			detail:     "Default model ID when this provider is selected",
			badge:      fallback(pc.DefaultModel, "(unset)"),
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       pID + " Default Model",
					placeholder: "e.g. gpt-5.4, claude-sonnet-4-6",
					value:       pc.DefaultModel,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							cur := resolveEditableProvider(c, pID, pc, isBuiltin)
							cur.DefaultModel = val
							c.Providers[pID] = cur
							if c.DefaultProvider == pID {
								c.DefaultModel = val
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if isActiveProvider && ag != nil && val != "" {
							if err := ag.SetNativeProviderModel(pID, val); err != nil {
								a.Toast(fmt.Sprintf("Updated %s defaultModel (live switch skipped: %v)", pID, err))
								return true
							}
						}
						a.Toast("Updated " + pID + " defaultModel")
						return true
					},
				})
			},
		},
		{
			id:         "provider." + pID + ".timeoutSec",
			category:   "Providers",
			label:      "HTTP Timeout (sec)",
			detail:     "0 = default 180s (10..600s)",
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
			label:      "Provider Context Window / Max Output",
			detail:     fmt.Sprintf("Context=%s · MaxOut=%s (Enter sets '<ctx> <maxOut>', 0=default)", formatOptionalTokens(pc.ContextWindow), formatOptionalTokens(pc.MaxOutputTokens)),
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
			detail:     "Supports ${env:VAR} and ${secret:KEY} expansion (e.g. Authorization, x-api-key)",
			badge:      fmt.Sprintf("%d header(s) %s", len(pc.Headers), navGlyph),
			badgeStyle: "muted",
			action:     func() { v.push(configPageFrame{kind: configPageProviderHeaders, providerID: pID}) },
		},
		{
			id:         "provider." + pID + ".models",
			category:   "Providers",
			label:      "Configured Models",
			detail:     "Add, edit context/output limits, or remove per-provider models",
			badge:      fmt.Sprintf("%d model(s) %s", len(pc.Models), navGlyph),
			badgeStyle: "muted",
			action:     func() { v.push(configPageFrame{kind: configPageProviderModels, providerID: pID}) },
		},
		{
			id:         "provider." + pID + ".customModel",
			category:   "Providers",
			label:      "+ Set Custom Model ID…",
			detail:     "Add & switch to any model ID for " + pID,
			badge:      "Custom",
			badgeStyle: "accent",
			action:     func() { a.startConfigCustomModelEdit(v, ag, pID) },
		},
		{
			id:         "provider." + pID + ".fetch",
			category:   "Providers",
			label:      "↻ Fetch Live Models…",
			detail:     "Query " + pID + " /models endpoint and jump to Model picker",
			badge:      "Live",
			badgeStyle: "accent",
			action: func() {
				a.fetchConfigPaneModels(paneID, pID)
				v.push(configPageFrame{kind: configPageModel})
			},
		},
	}
	if !isBuiltin {
		items = append(items, configItem{
			id:         "provider." + pID + ".delete",
			category:   "Providers",
			label:      "× Delete Custom Provider…",
			detail:     "Remove custom provider " + pID + " from config",
			badge:      "Delete",
			badgeStyle: "warning",
			action: func() {
				a.openConfirmDetailsModal("Delete Custom Provider?", []string{"Provider: " + pID, "BaseURL:  " + pc.BaseURL}, "Yes, delete "+pID, func() {
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						delete(c.Providers, pID)
						if c.DefaultProvider == pID {
							c.DefaultProvider = ""
							c.DefaultModel = ""
						}
						return nil
					}); err != nil {
						a.Toast("Delete provider failed: " + err.Error())
						return
					}
					v.pop()
					a.Toast("Deleted provider: " + pID)
				})
			},
		})
	}
	return items
}

func (a *App) buildProviderHeadersConfigItems(v *configPaneView, pID string) []configItem {
	pc := a.cfg.NativeAgent.Providers[pID]
	_, isBuiltin := config.DefaultNativeAgentProviders()[pID]
	return a.buildStringMapItems(
		v,
		"Providers",
		pID+" HTTP Header",
		"Format: Header-Name=Value (supports ${env:VAR} and ${secret:KEY})",
		pc.Headers,
		func(next map[string]string) error {
			return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
				cur := resolveEditableProvider(c, pID, pc, isBuiltin)
				cur.Headers = next
				c.Providers[pID] = cur
				return nil
			})
		},
	)
}

func (a *App) buildProviderModelsConfigItems(v *configPaneView, pID string) []configItem {
	pc := a.cfg.NativeAgent.Providers[pID]
	_, isBuiltin := config.DefaultNativeAgentProviders()[pID]
	items := make([]configItem, 0, len(pc.Models)+1)
	for i, m := range pc.Models {
		idx := i
		mc := m
		detail := fmt.Sprintf("ctx=%s · out=%s · Enter to edit/remove", formatOptionalTokens(mc.ContextWindow), formatOptionalTokens(mc.MaxOutputTokens))
		items = append(items, configItem{
			id:         fmt.Sprintf("provider.%s.model.%d", pID, idx),
			category:   "Providers",
			label:      mc.ID,
			detail:     detail,
			badge:      "Manage",
			badgeStyle: "muted",
			action: func() {
				a.openModal(&Modal{
					Title: "Model: " + mc.ID,
					Items: []ModalItem{
						{
							Label:  "Edit Context Window & Max Output…",
							Detail: fmt.Sprintf("Current: %d %d", mc.ContextWindow, mc.MaxOutputTokens),
							Action: func() {
								v.startEdit(&configInlineEdit{
									title:       mc.ID + " Context & MaxOut",
									placeholder: "<contextWindow> <maxOutputTokens> (0 = default)",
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
										if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
											cur := resolveEditableProvider(c, pID, pc, isBuiltin)
											if len(cur.Models) == 0 {
												if def, ok := config.DefaultNativeAgentProviders()[pID]; ok {
													cur.Models = append([]config.ModelConfig(nil), def.Models...)
												}
											}
											if idx < len(cur.Models) {
												cur.Models[idx].ContextWindow = cw
												cur.Models[idx].MaxOutputTokens = mo
											}
											c.Providers[pID] = cur
											return nil
										}); err != nil {
											v.setEditError(err.Error())
											return false
										}
										a.Toast("Updated model " + mc.ID)
										return true
									},
								})
							},
						},
						{
							Label:  "Remove Model",
							Detail: "Delete " + mc.ID + " from " + pID + ".models",
							Badge:  "Delete",
							Action: func() {
								if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
									cur := resolveEditableProvider(c, pID, pc, isBuiltin)
									if len(cur.Models) == 0 {
										if def, ok := config.DefaultNativeAgentProviders()[pID]; ok {
											cur.Models = append([]config.ModelConfig(nil), def.Models...)
										}
									}
									if idx >= 0 && idx < len(cur.Models) {
										cur.Models = append(cur.Models[:idx], cur.Models[idx+1:]...)
									}
									c.Providers[pID] = cur
									return nil
								}); err != nil {
									a.Toast("Remove failed: " + err.Error())
									return
								}
								a.Toast("Removed model " + mc.ID)
							},
						},
					},
					NoBack:      true,
					mouseSelect: true,
				})
			},
		})
	}
	items = append(items, configItem{
		id:         "provider." + pID + ".model.add",
		category:   "Providers",
		label:      "+ Add Model Entry…",
		detail:     "Format: <modelID> [contextWindow] [maxOutputTokens]",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add Model (" + pID + ")",
				placeholder: "e.g. gpt-5.4 400000 32768",
				onSubmit: func(raw string) bool {
					fields := strings.Fields(raw)
					if len(fields) == 0 {
						v.setEditError("Model ID is required")
						return false
					}
					mc := config.ModelConfig{ID: fields[0]}
					if len(fields) >= 2 {
						n, err := strconv.Atoi(fields[1])
						if err != nil || n < 0 {
							v.setEditError("Invalid contextWindow")
							return false
						}
						mc.ContextWindow = n
					}
					if len(fields) >= 3 {
						n, err := strconv.Atoi(fields[2])
						if err != nil || n < 0 {
							v.setEditError("Invalid maxOutputTokens")
							return false
						}
						mc.MaxOutputTokens = n
					}
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						cur := resolveEditableProvider(c, pID, pc, isBuiltin)
						if len(cur.Models) == 0 {
							if def, ok := config.DefaultNativeAgentProviders()[pID]; ok {
								cur.Models = append([]config.ModelConfig(nil), def.Models...)
							}
						}
						cur.Models = append(cur.Models, mc)
						c.Providers[pID] = cur
						return nil
					}); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added model: " + mc.ID)
					return true
				},
			})
		},
	})
	return items
}

func formatOptionalTokens(n int) string {
	if n <= 0 {
		return "auto"
	}
	return formatCompactTokens(n)
}

// --- ACP Agents ---

func (a *App) buildAgentsConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	agents := a.cfg.Agents
	if len(agents) == 0 {
		agents = config.DefaultAgents()
	}
	var items []configItem
	for _, id := range config.SortedAgentIDs(agents) {
		aid := id
		ag := agents[id]
		badge := "enabled"
		bStyle := "success"
		if ag.Disabled {
			badge = "disabled"
			bStyle = "muted"
		} else if a.cfg.DefaultAgent == aid {
			badge = "default"
			bStyle = "accent"
		}
		detail := ag.Command
		if len(ag.Args) > 0 {
			detail += " " + strings.Join(ag.Args, " ")
		}
		if ag.InheritHooks {
			detail += " · inheritHooks"
		}
		items = append(items, configItem{
			id:         "agent." + aid,
			category:   "ACP Agents",
			label:      fmt.Sprintf("%s (%s)", ag.EffectiveName(aid), aid),
			detail:     detail,
			badge:      badge + " " + navGlyph,
			badgeStyle: bStyle,
			keywords:   "acp agent " + aid + " " + ag.Command,
			action:     func() { v.push(configPageFrame{kind: configPageAgentDetail, agentID: aid}) },
		})
	}
	items = append(items, configItem{
		id:         "agent.add",
		category:   "ACP Agents",
		label:      "+ Add Custom ACP Agent…",
		detail:     "Format: <id> <command> [args…] (e.g. myagent my-acp-bin --stdio)",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add Custom ACP Agent",
				placeholder: `<id> <command> [args…]`,
				onSubmit: func(raw string) bool {
					fields, err := splitCommandArgs(raw)
					if err != nil {
						v.setEditError(err.Error())
						return false
					}
					if len(fields) < 2 {
						v.setEditError("Format: <id> <command> [args…]")
						return false
					}
					aid := strings.TrimSpace(fields[0])
					if err := a.persistAgentsConfig(func(m map[string]config.AgentConfig) error {
						if _, exists := m[aid]; exists {
							return fmt.Errorf("ACP agent %q already exists", aid)
						}
						m[aid] = config.AgentConfig{
							Name:    aid,
							Command: fields[1],
							Args:    fields[2:],
						}
						return nil
					}); err != nil {
						v.setEditError(err.Error())
						a.Toast("Add agent failed: " + err.Error())
						return false
					}
					a.Toast("Added ACP agent: " + aid)
					return true
				},
			})
		},
	})
	return items
}

func (a *App) buildAgentDetailConfigItems(v *configPaneView, aid string) []configItem {
	navGlyph := a.navGlyph()
	agents := a.cfg.Agents
	if len(agents) == 0 {
		agents = config.DefaultAgents()
	}
	ag, ok := agents[aid]
	if !ok {
		return []configItem{{label: "ACP agent not found: " + aid, badgeStyle: "warning", action: func() { v.pop() }}}
	}
	_, isPreset := config.DefaultAgents()[aid]
	argsJSON := formatArgsJSON(ag.Args)
	sens := ag.EffectiveSensitiveFilePolicy()
	updateAgent := func(mutate func(*config.AgentConfig) error) error {
		return a.persistAgentsConfig(func(m map[string]config.AgentConfig) error {
			cur := m[aid]
			if err := mutate(&cur); err != nil {
				return err
			}
			m[aid] = cur
			return nil
		})
	}

	items := []configItem{
		{
			id:         "agent." + aid + ".setDefault",
			category:   "ACP Agents",
			label:      "Set as Default Agent",
			detail:     "Use " + aid + " for newly created Agent panes & workspaces",
			badge:      boolBadge(a.cfg.DefaultAgent == aid),
			badgeStyle: boolBadgeStyle(a.cfg.DefaultAgent == aid),
			action: func() {
				if err := a.persistDefaultAgent(aid); err != nil {
					a.Toast("Save defaultAgent failed: " + err.Error())
					return
				}
				a.Toast("Default agent: " + aid)
			},
		},
		{
			id:         "agent." + aid + ".enabled",
			category:   "ACP Agents",
			label:      "Enabled",
			detail:     "Enable or disable this external ACP agent",
			badge:      boolBadge(!ag.Disabled),
			badgeStyle: boolBadgeStyle(!ag.Disabled),
			action: func() {
				next := !ag.Disabled
				if err := updateAgent(func(c *config.AgentConfig) error { c.Disabled = next; return nil }); err != nil {
					a.Toast("Save agent failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s: %s", aid, boolBadge(!next)))
			},
		},
		{
			id:         "agent." + aid + ".name",
			category:   "ACP Agents",
			label:      "Display Name",
			detail:     "Friendly label shown in pickers and headers",
			badge:      ag.EffectiveName(aid),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       aid + " Display Name",
					placeholder: "e.g. Claude Code (ACP)",
					value:       ag.Name,
					onSubmit: func(raw string) bool {
						if err := updateAgent(func(c *config.AgentConfig) error { c.Name = strings.TrimSpace(raw); return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated agent name")
						return true
					},
				})
			},
		},
		{
			id:         "agent." + aid + ".command",
			category:   "ACP Agents",
			label:      "Command",
			detail:     fallback(ag.Command, "(unset)") + " · Enter to edit",
			badge:      "Edit",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       aid + " Command",
					placeholder: "Executable path or command name",
					value:       ag.Command,
					onSubmit: func(raw string) bool {
						cmd := strings.TrimSpace(raw)
						if cmd == "" {
							v.setEditError("Command cannot be empty")
							return false
						}
						if err := updateAgent(func(c *config.AgentConfig) error { c.Command = cmd; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated " + aid + " command")
						return true
					},
				})
			},
		},
		{
			id:         "agent." + aid + ".args",
			category:   "ACP Agents",
			label:      "Arguments",
			detail:     argsJSON,
			badge:      "JSON",
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       aid + " Arguments",
					placeholder: `JSON array e.g. ["--experimental-acp"] (empty clears)`,
					value:       argsJSON,
					onSubmit: func(raw string) bool {
						args, err := parseArgsJSON(raw)
						if err != nil {
							v.setEditError("Invalid args: " + err.Error())
							a.Toast("Invalid args: " + err.Error())
							return false
						}
						if err := updateAgent(func(c *config.AgentConfig) error { c.Args = args; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated " + aid + " arguments")
						return true
					},
				})
			},
		},
		{
			id:         "agent." + aid + ".env",
			category:   "ACP Agents",
			label:      "Environment Variables",
			detail:     "Subprocess env vars (supports ${env:VAR} and ${secret:KEY})",
			badge:      fmt.Sprintf("%d var(s) %s", len(ag.Env), navGlyph),
			badgeStyle: "muted",
			action:     func() { v.push(configPageFrame{kind: configPageAgentEnv, agentID: aid}) },
		},
		{
			id:         "agent." + aid + ".sensitiveFilePolicy",
			category:   "ACP Agents",
			label:      "Sensitive File Policy",
			detail:     "Cycle confirm → block → allow for .env / secrets / SSH files",
			badge:      sens,
			badgeStyle: "accent",
			action: func() {
				next := map[string]string{"confirm": "block", "block": "allow", "allow": "confirm"}[sens]
				if next == "" {
					next = "confirm"
				}
				if err := updateAgent(func(c *config.AgentConfig) error { c.SensitiveFilePolicy = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s sensitiveFilePolicy: %s", aid, next))
			},
		},
		{
			id:         "agent." + aid + ".permissionTimeout",
			category:   "ACP Agents",
			label:      "Permission Timeout (sec)",
			detail:     "0 = default 600s (30..3600s)",
			badge:      fmt.Sprintf("%ds", ag.EffectivePermissionTimeoutSec()),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       aid + " Permission Timeout (sec)",
					placeholder: "0 = default 600s (30..3600)",
					value:       strconv.Itoa(ag.PermissionTimeoutSec),
					onSubmit: func(raw string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(raw))
						if err != nil || n < 0 || n > 3600 {
							v.setEditError("Enter seconds between 0 and 3600")
							return false
						}
						if err := updateAgent(func(c *config.AgentConfig) error { c.PermissionTimeoutSec = n; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("%s permissionTimeoutSec: %ds", aid, n))
						return true
					},
				})
			},
		},
		{
			id:         "agent." + aid + ".initTimeout",
			category:   "ACP Agents",
			label:      "Init Handshake Timeout (sec)",
			detail:     "0 = default 20s (5..120s)",
			badge:      fmt.Sprintf("%ds", ag.EffectiveInitTimeoutSec()),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       aid + " Init Timeout (sec)",
					placeholder: "0 = default 20s (5..120)",
					value:       strconv.Itoa(ag.InitTimeoutSec),
					onSubmit: func(raw string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(raw))
						if err != nil || n < 0 || n > 120 {
							v.setEditError("Enter seconds between 0 and 120")
							return false
						}
						if err := updateAgent(func(c *config.AgentConfig) error { c.InitTimeoutSec = n; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("%s initTimeoutSec: %ds", aid, n))
						return true
					},
				})
			},
		},
		{
			id:         "agent." + aid + ".enableFS",
			category:   "ACP Agents",
			label:      "Enable Filesystem Capability",
			detail:     "Allow ACP agent to read/write files through Dodo host",
			badge:      boolBadge(ag.FSEnabled()),
			badgeStyle: boolBadgeStyle(ag.FSEnabled()),
			action: func() {
				next := !ag.FSEnabled()
				if err := updateAgent(func(c *config.AgentConfig) error { c.EnableFS = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s EnableFS: %s", aid, boolBadge(next)))
			},
		},
		{
			id:         "agent." + aid + ".enableTerminal",
			category:   "ACP Agents",
			label:      "Enable Terminal Capability",
			detail:     "Allow ACP agent to execute commands through Dodo host",
			badge:      boolBadge(ag.TerminalEnabled()),
			badgeStyle: boolBadgeStyle(ag.TerminalEnabled()),
			action: func() {
				next := !ag.TerminalEnabled()
				if err := updateAgent(func(c *config.AgentConfig) error { c.EnableTerminal = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s EnableTerminal: %s", aid, boolBadge(next)))
			},
		},
		{
			id:         "agent." + aid + ".requireTermPerm",
			category:   "ACP Agents",
			label:      "Require Terminal Permission",
			detail:     "Prompt before executing unprompted ACP terminal commands",
			badge:      boolBadge(ag.RequiresTerminalPermission()),
			badgeStyle: boolBadgeStyle(ag.RequiresTerminalPermission()),
			action: func() {
				next := !ag.RequiresTerminalPermission()
				if err := updateAgent(func(c *config.AgentConfig) error { c.RequireTerminalPermission = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s RequireTerminalPermission: %s", aid, boolBadge(next)))
			},
		},
		{
			id:         "agent." + aid + ".inheritHooks",
			category:   "ACP Agents",
			label:      "Inherit Native Lifecycle Hooks",
			detail:     "Also run nativeAgent.hooks around this ACP agent's host tool calls",
			badge:      boolBadge(ag.InheritHooks),
			badgeStyle: boolBadgeStyle(ag.InheritHooks),
			action: func() {
				next := !ag.InheritHooks
				if err := updateAgent(func(c *config.AgentConfig) error { c.InheritHooks = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s inheritHooks: %s", aid, boolBadge(next)))
			},
		},
		{
			id:         "agent." + aid + ".hooks",
			category:   "ACP Agents",
			label:      "Per-Agent Lifecycle Hooks",
			detail:     "Manage hooks specific to " + aid,
			badge:      fmt.Sprintf("%d hook(s) %s", len(ag.Hooks), navGlyph),
			badgeStyle: "muted",
			action:     func() { v.push(configPageFrame{kind: configPageAgentHooks, agentID: aid}) },
		},
	}
	if !isPreset {
		items = append(items, configItem{
			id:         "agent." + aid + ".delete",
			category:   "ACP Agents",
			label:      "× Delete Custom ACP Agent…",
			detail:     "Remove " + aid + " from config.agents",
			badge:      "Delete",
			badgeStyle: "warning",
			action: func() {
				a.openConfirmDetailsModal("Delete ACP Agent?", []string{"Agent:   " + aid, "Command: " + ag.Command}, "Yes, delete "+aid, func() {
					if err := a.persistAgentsConfig(func(m map[string]config.AgentConfig) error {
						delete(m, aid)
						return nil
					}); err != nil {
						a.Toast("Delete agent failed: " + err.Error())
						return
					}
					v.pop()
					a.Toast("Deleted ACP agent: " + aid)
				})
			},
		})
	}
	return items
}

func (a *App) buildAgentEnvConfigItems(v *configPaneView, aid string) []configItem {
	ag := a.cfg.Agents[aid]
	return a.buildStringMapItems(
		v,
		"ACP Agents",
		aid+" Env",
		"Format: KEY=VALUE (supports ${env:VAR} and ${secret:KEY})",
		ag.Env,
		func(next map[string]string) error {
			return a.persistAgentsConfig(func(m map[string]config.AgentConfig) error {
				cur := m[aid]
				cur.Env = next
				m[aid] = cur
				return nil
			})
		},
	)
}

func (a *App) buildAgentHooksConfigItems(v *configPaneView, aid string) []configItem {
	ag := a.cfg.Agents[aid]
	items := make([]configItem, 0, len(ag.Hooks)+1)
	for i, hk := range ag.Hooks {
		idx := i
		h := hk
		items = append(items, configItem{
			id:         fmt.Sprintf("agent.%s.hook.%d", aid, idx),
			category:   "ACP Agents",
			label:      fmt.Sprintf("%s (%s)", h.Event, fallback(h.MatchTool, "*")),
			detail:     h.Command + " " + formatArgsJSON(h.Args) + " · Enter to toggle/delete",
			badge:      boolBadge(!h.Disabled),
			badgeStyle: boolBadgeStyle(!h.Disabled),
			action: func() {
				a.openModal(&Modal{
					Title: fmt.Sprintf("%s Hook: %s", aid, h.Event),
					Items: []ModalItem{
						{
							Label: "Toggle Enabled",
							Badge: boolBadge(h.Disabled),
							Action: func() {
								nextDisabled := !h.Disabled
								if err := a.persistAgentsConfig(func(m map[string]config.AgentConfig) error {
									cur := m[aid]
									if idx < len(cur.Hooks) {
										cur.Hooks[idx].Disabled = nextDisabled
									}
									m[aid] = cur
									return nil
								}); err != nil {
									a.Toast("Save agent hook failed: " + err.Error())
									return
								}
								a.Toast("Agent hook: " + boolBadge(!nextDisabled))
							},
						},
						{
							Label: "Delete Hook",
							Badge: "Delete",
							Action: func() {
								if err := a.persistAgentsConfig(func(m map[string]config.AgentConfig) error {
									cur := m[aid]
									if idx < len(cur.Hooks) {
										cur.Hooks = append(cur.Hooks[:idx], cur.Hooks[idx+1:]...)
									}
									m[aid] = cur
									return nil
								}); err != nil {
									a.Toast("Delete agent hook failed: " + err.Error())
									return
								}
								a.Toast("Deleted agent hook")
							},
						},
					},
					NoBack:      true,
					mouseSelect: true,
				})
			},
		})
	}
	items = append(items, configItem{
		id:         "agent." + aid + ".hook.add",
		category:   "ACP Agents",
		label:      "+ Add Agent Hook…",
		detail:     "Format: <PreToolUse|PostToolUse|PostEdit|Stop> <command> [args…]",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add Hook for " + aid,
				placeholder: "e.g. PostEdit gofmt -w $DODO_FILE",
				onSubmit: func(raw string) bool {
					fields, err := splitCommandArgs(raw)
					if err != nil {
						v.setEditError(err.Error())
						return false
					}
					if len(fields) < 2 {
						v.setEditError("Format: <Event> <command> [args…]")
						return false
					}
					hk := config.AgentHookConfig{Event: fields[0], Command: fields[1], Args: fields[2:]}
					if err := a.persistAgentsConfig(func(m map[string]config.AgentConfig) error {
						cur := m[aid]
						cur.Hooks = append(cur.Hooks, hk)
						m[aid] = cur
						return nil
					}); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added hook for " + aid)
					return true
				},
			})
		},
	})
	return items
}

// --- MCP Servers & Bound Secrets ---

func (a *App) cachedWorkspaceMCP(v *configPaneView, wsRoot string) []config.DiscoveredMCPServer {
	if v == nil || wsRoot == "" || a.mgr == nil {
		return nil
	}
	if v.wsMCPDone && v.wsMCPRoot == wsRoot {
		return v.wsMCP
	}
	v.wsMCP = tools.DiscoverWorkspaceMCP(context.Background(), a.mgr.Backend(), wsRoot, false)
	v.wsMCPRoot = wsRoot
	v.wsMCPDone = true
	return v.wsMCP
}

func (a *App) buildMCPConfigItems(v *configPaneView) []configItem {
	wsRoot := a.activeWorkspaceRoot()
	var activeWSMCP []config.DiscoveredMCPServer
	var untrustedWSMCP []config.DiscoveredMCPServer
	if wsRoot != "" && a.mgr != nil {
		wsMCP := a.cachedWorkspaceMCP(v, wsRoot)
		if trusted, _, _ := a.cachedWorkspaceTrustDetail(v, wsRoot); trusted {
			activeWSMCP = wsMCP
		} else {
			untrustedWSMCP = wsMCP
		}
	}
	entries := config.MergeMCPServers(a.cfg.NativeAgent.MCPServers, activeWSMCP)

	liveByID := map[string]tools.MCPServerStatus{}
	if ag := a.activeAgent(); ag != nil {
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
			case tools.MCPStateConnected:
				badge = fmt.Sprintf("connected (%d)", len(live.Tools))
				bStyle = "success"
			case tools.MCPStateConnecting:
				badge = "connecting"
				bStyle = "accent"
			case tools.MCPStateError:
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
			action:     func() { a.openManageMCPServerModal(v, ent, live, hasLive) },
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
			action:     func() { a.openManageMCPServerModal(v, ent, tools.MCPServerStatus{}, false) },
		})
	}

	items = append(items,
		configItem{
			id:         "mcp.add.stdio",
			category:   "MCP",
			label:      "+ Add Stdio MCP Server…",
			detail:     "Format: <name> <command> [args…] (e.g. fs npx -y @modelcontextprotocol/server-filesystem .)",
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
			detail:     "Format: <name> <https://url> (Streamable HTTP JSON-RPC)",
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

func (a *App) openManageMCPServerModal(v *configPaneView, entry config.DiscoveredMCPServer, live tools.MCPServerStatus, hasLive bool) {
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
			Action: func() { a.openManageBoundMCPSecretsModal(v, entry) },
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
	if ag := a.activeAgent(); ag != nil && !srv.Disabled {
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
					a.openConfirmDetailsModal(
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
	a.openModal(&Modal{
		Title:       "MCP Server: " + id,
		BodyLines:   bodyLines,
		Hint:        "Enter select · Esc cancel",
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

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

func (a *App) buildMCPEnvConfigItems(v *configPaneView, mcpID string) []configItem {
	srv := a.cfg.NativeAgent.MCPServers[mcpID]
	return a.buildStringMapItems(
		v,
		"MCP",
		"MCP "+mcpID+" Env",
		"Format: KEY=VALUE (supports ${env:VAR} and ${secret:KEY})",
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

func (a *App) buildMCPHeadersConfigItems(v *configPaneView, mcpID string) []configItem {
	srv := a.cfg.NativeAgent.MCPServers[mcpID]
	return a.buildStringMapItems(
		v,
		"MCP",
		"MCP "+mcpID+" Header",
		"Format: Header-Name=Value (supports ${env:VAR} and ${secret:KEY})",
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

func (a *App) openManageBoundMCPSecretsModal(v *configPaneView, entry config.DiscoveredMCPServer) {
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
	a.openModal(&Modal{
		Title:       "Bound MCP Secrets: " + entry.ID,
		Hint:        "Target: " + config.MCPTargetIdentity(entry.Config),
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

// --- Extra PATHs, Tools, Trusted Folders & Skills ---

func (a *App) buildExtraPathsConfigItems(v *configPaneView) []configItem {
	items := make([]configItem, 0, len(a.cfg.ExtraPaths)+1)
	for _, raw := range a.cfg.ExtraPaths {
		p := raw
		items = append(items, configItem{
			id:         "extraPaths." + p,
			category:   "General",
			label:      shortenHomePath(p),
			detail:     "Enter removes this directory from extraPaths",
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
		detail:     "e.g. /opt/homebrew/bin, ~/.local/bin, ~/.cargo/bin",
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

func (a *App) buildToolsConfigItems(v *configPaneView) []configItem {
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
			detail:     shortenHomePath(target) + " · Enter to remove",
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
		detail:     "Format: <toolID> <path|command> (e.g. git /opt/homebrew/bin/git, acp:claude ~/bin/claude-acp)",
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

func (a *App) buildTrustedFoldersConfigItems(v *configPaneView) []configItem {
	wsRoot := a.activeWorkspaceRoot()
	items := make([]configItem, 0, len(a.cfg.TrustedFolders)+1)
	for _, tf := range a.cfg.TrustedFolders {
		folder := tf
		detail := "Enter removes from trustedFolders"
		if wsRoot != "" && config.IsLocalFolderTrusted([]string{folder}, wsRoot) {
			detail = "Grants trust to current workspace · Enter removes"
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
		detail:     "Trust a directory (and its subdirectories) for project hooks, MCP, and tools",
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

func (a *App) buildSkillsConfigItems(v *configPaneView) []configItem {
	if !v.skillsDone && !v.skillsLoading {
		a.refreshConfigSkills(v)
	}
	sk := a.cfg.NativeAgent.Skills
	disabledSet := map[string]bool{}
	for _, d := range sk.Disabled {
		disabledSet[strings.ToLower(strings.TrimSpace(d))] = true
	}
	extraLabel := "none"
	if len(sk.ExtraDirs) > 0 {
		extraLabel = fmt.Sprintf("%d dir(s)", len(sk.ExtraDirs))
	}
	items := []configItem{
		{
			id:         "skills.disableCompatDirs",
			category:   "Skills",
			label:      "Disable Compat Directories",
			detail:     "Skip .claude/skills & .agents/skills auto-discovery (only load .dodo/skills & extraDirs)",
			badge:      boolBadge(sk.DisableCompatDirs),
			badgeStyle: boolBadgeStyle(sk.DisableCompatDirs),
			modified:   sk.DisableCompatDirs,
			action: func() {
				next := !sk.DisableCompatDirs
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					c.Skills.DisableCompatDirs = next
					return nil
				}); err != nil {
					a.Toast("Save skills failed: " + err.Error())
					return
				}
				a.refreshConfigSkills(v)
				a.Toast("Disable compat dirs: " + boolBadge(next))
			},
		},
		{
			id:         "skills.extraDirs",
			category:   "Skills",
			label:      "Extra Skill Directories",
			detail:     "Comma-separated directories scanned for SKILL.md files",
			badge:      extraLabel,
			badgeStyle: "muted",
			modified:   len(sk.ExtraDirs) > 0,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Extra Skill Directories",
					placeholder: "Comma-separated paths (empty clears)",
					value:       strings.Join(sk.ExtraDirs, ", "),
					onSubmit: func(raw string) bool {
						var dirs []string
						for _, part := range strings.Split(raw, ",") {
							if p := strings.TrimSpace(part); p != "" {
								dirs = append(dirs, p)
							}
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.Skills.ExtraDirs = dirs
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.refreshConfigSkills(v)
						a.Toast(fmt.Sprintf("Extra skill dirs: %d", len(dirs)))
						return true
					},
				})
			},
		},
		{
			id:         "skills.rescan",
			category:   "Skills",
			label:      "↻ Rescan Workspace & User Skills",
			detail:     fmt.Sprintf("%d skill(s) discovered", len(v.skills)),
			badge:      "Rescan",
			badgeStyle: "muted",
			action: func() {
				a.refreshConfigSkills(v)
				a.Toast(fmt.Sprintf("Discovered %d skill(s)", len(v.skills)))
			},
		},
	}
	for _, skill := range v.skills {
		s := skill
		isDis := disabledSet[strings.ToLower(s.ID)] || disabledSet[strings.ToLower(s.Name)]
		detail := s.Description
		if scopeStr := string(s.Scope); scopeStr != "" {
			if detail != "" {
				detail = "[" + scopeStr + "] " + detail
			} else {
				detail = "[" + scopeStr + "]"
			}
		}
		items = append(items, configItem{
			id:         "skills.item." + s.ID,
			category:   "Skills",
			label:      s.Name,
			detail:     detail,
			badge:      boolBadge(!isDis),
			badgeStyle: boolBadgeStyle(!isDis),
			modified:   isDis,
			action: func() {
				nextDisable := !isDis
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					var out []string
					for _, d := range c.Skills.Disabled {
						if !strings.EqualFold(strings.TrimSpace(d), s.ID) && !strings.EqualFold(strings.TrimSpace(d), s.Name) {
							out = append(out, d)
						}
					}
					if nextDisable {
						out = append(out, s.ID)
					}
					c.Skills.Disabled = out
					return nil
				}); err != nil {
					a.Toast("Save skills failed: " + err.Error())
					return
				}
				a.refreshConfigSkills(v)
				a.Toast(fmt.Sprintf("Skill %s: %s", s.Name, boolBadge(!nextDisable)))
			},
		})
	}
	return items
}

// buildStringMapItems renders a reusable key=value editor subpage (Headers / Env).
func (a *App) buildStringMapItems(
	v *configPaneView,
	category, title, hint string,
	cur map[string]string,
	save func(next map[string]string) error,
) []configItem {
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]configItem, 0, len(keys)+1)
	for _, k := range keys {
		key := k
		val := cur[k]
		shownVal := val
		if strings.Contains(strings.ToLower(key), "auth") || strings.Contains(strings.ToLower(key), "key") || strings.Contains(strings.ToLower(key), "token") {
			if !strings.Contains(val, "${") && len(val) > 8 {
				shownVal = val[:4] + "••••"
			}
		}
		items = append(items, configItem{
			id:         category + ".kv." + key,
			category:   category,
			label:      key,
			detail:     shownVal + " · Enter edits (empty removes)",
			badge:      "Edit",
			badgeStyle: "muted",
			modified:   true,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       title + ": " + key,
					placeholder: "Value (empty deletes key; supports ${env:VAR} / ${secret:KEY})",
					value:       val,
					onSubmit: func(raw string) bool {
						next := make(map[string]string, len(cur))
						for ek, ev := range cur {
							next[ek] = ev
						}
						if strings.TrimSpace(raw) == "" {
							delete(next, key)
						} else {
							next[key] = raw
						}
						if err := save(next); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if strings.TrimSpace(raw) == "" {
							a.Toast("Removed " + key)
						} else {
							a.Toast("Updated " + key)
						}
						return true
					},
				})
			},
		})
	}
	items = append(items, configItem{
		id:         category + ".kv.add",
		category:   category,
		label:      "+ Add Entry…",
		detail:     hint,
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add " + title,
				placeholder: "KEY=VALUE (e.g. Authorization=Bearer ${secret:token})",
				onSubmit: func(raw string) bool {
					k, val, ok := strings.Cut(raw, "=")
					k = strings.TrimSpace(k)
					if !ok || k == "" || val == "" {
						v.setEditError("Format: KEY=VALUE")
						return false
					}
					next := make(map[string]string, len(cur)+1)
					for ek, ev := range cur {
						next[ek] = ev
					}
					next[k] = val
					if err := save(next); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added " + k)
					return true
				},
			})
		},
	})
	return items
}

// --- Lossless args formatting & parsing helpers ---

func formatArgsJSON(args []string) string {
	if len(args) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func parseArgsJSON(raw string) ([]string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "[]" {
		return nil, nil
	}
	if strings.HasPrefix(s, "[") {
		var ptrs []*string
		if err := json.Unmarshal([]byte(s), &ptrs); err != nil {
			return nil, fmt.Errorf("invalid JSON string array: %w", err)
		}
		if len(ptrs) == 0 {
			return nil, nil
		}
		out := make([]string, len(ptrs))
		for i, p := range ptrs {
			if p == nil {
				return nil, fmt.Errorf("argument %d must be a JSON string, not null", i)
			}
			out[i] = *p
		}
		return out, nil
	}
	return splitCommandArgs(s)
}

// splitCommandArgs tokenizes a command line while honoring single/double quotes,
// backslash escapes, and explicit empty quoted tokens ("" or ”).
func splitCommandArgs(raw string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false

	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		switch quote {
		case '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			inToken = true
		case '"':
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
			inToken = true
		default:
			switch r {
			case ' ', '\t', '\n', '\r':
				if inToken {
					args = append(args, cur.String())
					cur.Reset()
					inToken = false
				}
			case '\'', '"':
				quote = r
				inToken = true
			case '\\':
				escaped = true
				inToken = true
			default:
				cur.WriteRune(r)
				inToken = true
			}
		}
	}
	if escaped {
		return nil, fmt.Errorf("trailing backslash escape")
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}
