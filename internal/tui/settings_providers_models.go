package tui

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"dodo/internal/config"
)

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

func (c *settingsController) buildEndpointsConfigItems(v *configPaneView) []configItem {
	a := c.a
	navGlyph := c.navGlyph()
	providers := a.cfg.NativeAgent.Providers
	items := []configItem{
		{
			id:         "provider.add",
			category:   "Providers",
			label:      "+ Add Provider…",
			detail:     "Set protocol, endpoint and credentials",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			keywords:   "add new custom provider endpoint baseurl api proxy llm",
			action: func() {
				v.openNewProviderPage()
			},
		},
	}
	items = append(items, c.secretPermissionItems(v)...)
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
		detail := fallback(pc.BaseURL, "(missing endpoint)")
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
		kw := "provider endpoint baseurl header api key " + pID + " " + pc.Kind + " " + pc.Name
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

func nextProviderKind(current string) string {
	kinds := []string{"openai-chat", "openai-responses", "anthropic", "gemini"}
	for i, k := range kinds {
		if strings.EqualFold(current, k) {
			return kinds[(i+1)%len(kinds)]
		}
	}
	return kinds[0]
}

func advancedProviderItem(v *configPaneView) configItem {
	badge := "Show"
	if v.current().advanced {
		badge = "Hide"
	}
	return configItem{id: "provider.advanced", category: "Providers", label: "Advanced", badge: badge, action: func() { v.current().advanced = !v.current().advanced }}
}

func (ctrl *settingsController) buildNewProviderConfigItems(v *configPaneView) []configItem {
	a := ctrl.a
	d := &v.newProvider
	if d.kind == "" {
		d.kind = "openai-chat"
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
	createBadge, createStyle := "Fill Name & URL", "warning"
	createDetail := "Fill Name & URL first"
	if canCreate && needsInsecureHTTP {
		createBadge, createStyle = "Enable HTTP", "warning"
		createDetail = "Enable HTTP in Advanced"
	} else if canCreate {
		createBadge, createStyle = "Next "+ctrl.navGlyph(), "success"
		createDetail = "Save & add models"
	}

	saveProvider := func() {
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
				Kind:              kind,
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
		v.pop()
		v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID})
		if secretErr != nil {
			a.Toast(fmt.Sprintf("Saved provider %s, but saving API key failed: %v", pID, secretErr))
		} else {
			v.openAddModelPage(pID)
			a.Toast("Saved provider " + pID + " — now add models")
		}
	}

	items := []configItem{
		{
			id:         "newProvider.id",
			category:   "Providers",
			label:      "Name",
			detail:     "Unique provider ID",
			badge:      idBadge,
			badgeStyle: idStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Name",
					placeholder: "e.g. my-api",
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
			id:         "newProvider.kind",
			category:   "Providers",
			label:      "API Protocol",
			detail:     "API wire format",
			badge:      d.kind,
			badgeStyle: "accent",
			action: func() {
				next := nextProviderKind(d.kind)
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
					placeholder: "https://example.com/v1",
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
		advancedProviderItem(v),
	}
	if v.current().advanced {
		items = append(items, []configItem{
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
						placeholder: "e.g. MY_API_KEY (empty = stored secret only)",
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
		}...)
	}
	return append(items, configItem{
		id:         "newProvider.createAndModels",
		category:   "Providers",
		label:      "✓ Save Provider & Add Models…",
		detail:     createDetail,
		badge:      createBadge,
		badgeStyle: createStyle,
		action:     saveProvider,
	})
}

// The settings view has access to saved credentials. Resolve ambiguous
// replacements here before writing the new default pair to disk.
func (c *settingsController) persistModelAvailabilityChange(change func(*config.NativeAgentConfig)) error {
	a := c.a
	return a.persistNativeConfig(func(n *config.NativeAgentConfig) error {
		previous := n.DefaultProvider
		change(n)
		if previous != "" && n.DefaultProvider == "" {
			n.DefaultProvider, _, n.DefaultModel = config.ResolveActiveNativeProvider(*n, a.cfg.AgentSecrets)
		}
		return nil
	})
}
