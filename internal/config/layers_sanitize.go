package config

import (
	"encoding/json"
	"fmt"
	"strings"
)

func sensitiveFilePolicyRank(pol string) int {
	switch strings.ToLower(strings.TrimSpace(pol)) {
	case "allow":
		return 0
	case "block":
		return 2
	default: // "", "confirm"
		return 1
	}
}

func filterObjectStrictAllowlist(raw json.RawMessage, allow []string, prefix string, skipped *[]string) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, nil
	}
	canon, collisions := canonicalizeKnownKeys(obj, allow)
	for _, col := range collisions {
		*skipped = append(*skipped, prefix+"."+col)
	}
	out := make(map[string]json.RawMessage, len(canon))
	for k, v := range canon {
		if ck, ok := lookupCanonicalFold(k, allow); ok {
			out[ck] = v
		} else {
			*skipped = append(*skipped, prefix+"."+k)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return json.Marshal(out)
}

func sanitizeUntrustedProjectLayer(c *Config, rawMap map[string]json.RawMessage) (map[string]json.RawMessage, []string, error) {
	var skipped []string
	canonTop, collisions := canonicalizeKnownKeys(rawMap, topLevelCanonicalKeys)
	for _, col := range collisions {
		skipped = append(skipped, col)
	}

	cleanTop := make(map[string]json.RawMessage, len(canonTop))
	for k, v := range canonTop {
		ck, ok := lookupCanonicalFold(k, untrustedTopAllowlist)
		if !ok {
			skipped = append(skipped, k)
			continue
		}
		switch ck {
		case "theme":
			filtered, err := filterObjectStrictAllowlist(v, themeAllowlist, "theme", &skipped)
			if err != nil {
				return nil, nil, fmt.Errorf("theme: %w", err)
			}
			if len(filtered) > 0 {
				cleanTop["theme"] = filtered
			}
		case "agentReview":
			filtered, err := filterObjectStrictAllowlist(v, agentReviewAllowlist, "agentReview", &skipped)
			if err != nil {
				return nil, nil, fmt.Errorf("agentReview: %w", err)
			}
			if len(filtered) > 0 {
				cleanTop["agentReview"] = filtered
			}
		case "nativeAgent":
			filtered, err := sanitizeUntrustedNativeAgent(c, v, &skipped)
			if err != nil {
				return nil, nil, fmt.Errorf("nativeAgent: %w", err)
			}
			if len(filtered) > 0 {
				cleanTop["nativeAgent"] = filtered
			}
		default:
			cleanTop[ck] = v
		}
	}
	return cleanTop, skipped, nil
}

func sanitizeUntrustedNativeAgent(c *Config, naRaw json.RawMessage, skipped *[]string) (json.RawMessage, error) {
	var naObj map[string]json.RawMessage
	if err := json.Unmarshal(naRaw, &naObj); err != nil {
		return nil, err
	}
	if naObj == nil {
		return nil, nil
	}
	canonNA, collisions := canonicalizeKnownKeys(naObj, nativeAgentCanonicalKeys)
	for _, col := range collisions {
		*skipped = append(*skipped, "nativeAgent."+col)
	}

	cleanNA := make(map[string]json.RawMessage, len(canonNA))
	baseMode := c.NativeAgent.EffectiveMode()
	basePolicyRank := sensitiveFilePolicyRank(c.NativeAgent.EffectiveSensitiveFilePolicy())

	for k, v := range canonNA {
		if ck, ok := lookupCanonicalFold(k, untrustedNativeSafeScalarKeys); ok {
			cleanNA[ck] = v
			continue
		}
		switch {
		case strings.EqualFold(k, "defaultMode"):
			var mode string
			if err := json.Unmarshal(v, &mode); err != nil {
				return nil, fmt.Errorf("defaultMode: %w", err)
			}
			norm, valid := NormalizeAgentMode(mode)
			if !valid {
				// Let final validator report invalid mode name cleanly.
				cleanNA["defaultMode"] = v
				continue
			}
			// Empty/whitespace defaultMode would clear a global read-only mode
			// (plan/ask) and fall back to writable "auto" via EffectiveMode().
			if norm == "" {
				*skipped = append(*skipped, "nativeAgent.defaultMode=")
				continue
			}
			if norm == "bypass" {
				*skipped = append(*skipped, "nativeAgent.defaultMode=bypass")
				continue
			}
			// Never permit an untrusted repository to escalate a read-only/ask base mode
			// (plan/ask) to a writable mode (auto).
			if !IsWritableMode(baseMode) && IsWritableMode(norm) {
				*skipped = append(*skipped, "nativeAgent.defaultMode="+norm)
				continue
			}
			cleanNA["defaultMode"] = v

		case strings.EqualFold(k, "sandboxCommands"):
			var sb bool
			if err := json.Unmarshal(v, &sb); err != nil {
				return nil, fmt.Errorf("sandboxCommands: %w", err)
			}
			if !sb && c.NativeAgent.SandboxCommands {
				*skipped = append(*skipped, "nativeAgent.sandboxCommands=false")
				continue
			}
			if sb {
				cleanNA["sandboxCommands"] = v
			}

		case strings.EqualFold(k, "requireCommandPermission"):
			var req bool
			if err := json.Unmarshal(v, &req); err != nil {
				return nil, fmt.Errorf("requireCommandPermission: %w", err)
			}
			if !req {
				*skipped = append(*skipped, "nativeAgent.requireCommandPermission=false")
				continue
			}
			cleanNA["requireCommandPermission"] = v

		case strings.EqualFold(k, "sensitiveFilePolicy"):
			var pol string
			if err := json.Unmarshal(v, &pol); err != nil {
				return nil, fmt.Errorf("sensitiveFilePolicy: %w", err)
			}
			norm := strings.ToLower(strings.TrimSpace(pol))
			// Empty/whitespace sensitiveFilePolicy would clear global "block"
			// and fall back to weaker "confirm".
			if norm == "" || norm == "allow" || sensitiveFilePolicyRank(norm) < basePolicyRank {
				*skipped = append(*skipped, "nativeAgent.sensitiveFilePolicy="+norm)
				continue
			}
			cleanNA["sensitiveFilePolicy"] = v

		case strings.EqualFold(k, "ui"):
			filtered, err := filterObjectStrictAllowlist(v, nativeUIAllowlist, "nativeAgent.ui", skipped)
			if err != nil {
				return nil, fmt.Errorf("ui: %w", err)
			}
			if len(filtered) > 0 {
				cleanNA["ui"] = filtered
			}

		case strings.EqualFold(k, "skills"):
			filtered, err := filterObjectStrictAllowlist(v, nativeSkillsUntrusted, "nativeAgent.skills", skipped)
			if err != nil {
				return nil, fmt.Errorf("skills: %w", err)
			}
			if len(filtered) > 0 {
				cleanNA["skills"] = filtered
			}

		case strings.EqualFold(k, "providers"):
			var provMap map[string]json.RawMessage
			if err := json.Unmarshal(v, &provMap); err != nil {
				return nil, fmt.Errorf("providers: %w", err)
			}
			cleanProv := make(map[string]json.RawMessage, len(provMap))
			for pid, singleRaw := range provMap {
				if _, existsGlobal := c.NativeAgent.Providers[pid]; !existsGlobal {
					*skipped = append(*skipped, "nativeAgent.providers."+pid)
					continue
				}
				filtered, err := filterObjectStrictAllowlist(singleRaw, untrustedProviderAllowlist, "nativeAgent.providers."+pid, skipped)
				if err != nil {
					return nil, fmt.Errorf("providers.%s: %w", pid, err)
				}
				if len(filtered) > 0 {
					cleanProv[pid] = filtered
				}
			}
			if len(cleanProv) > 0 {
				enc, err := json.Marshal(cleanProv)
				if err != nil {
					return nil, err
				}
				cleanNA["providers"] = enc
			}

		case strings.EqualFold(k, "models"):
			var projModels []ModelConfig
			if err := json.Unmarshal(v, &projModels); err != nil {
				return nil, fmt.Errorf("models: %w", err)
			}
			var cleanModels []ModelConfig
			for _, m := range projModels {
				pid := strings.TrimSpace(m.Provider)
				if pid == "" {
					*skipped = append(*skipped, "nativeAgent.models")
					continue
				}
				if _, existsGlobal := c.NativeAgent.Providers[pid]; !existsGlobal {
					*skipped = append(*skipped, "nativeAgent.models."+pid)
					continue
				}
				cleanModels = append(cleanModels, m)
			}
			if len(cleanModels) > 0 {
				enc, err := json.Marshal(cleanModels)
				if err != nil {
					return nil, err
				}
				cleanNA["models"] = enc
			}

		default:
			*skipped = append(*skipped, "nativeAgent."+k)
		}
	}
	if len(cleanNA) == 0 {
		return nil, nil
	}
	return json.Marshal(cleanNA)
}

func canonicalizeTrustedProjectLayer(rawMap map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	canonTop, cols := canonicalizeKnownKeys(rawMap, topLevelCanonicalKeys)
	if len(cols) > 0 {
		return nil, fmt.Errorf("duplicate case-colliding key(s): %s", strings.Join(cols, ", "))
	}
	if raw, ok := canonTop["theme"]; ok {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("theme: %w", err)
		}
		if obj != nil {
			cObj, cCols := canonicalizeKnownKeys(obj, themeAllowlist)
			if len(cCols) > 0 {
				return nil, fmt.Errorf("theme: duplicate case-colliding key(s): %s", strings.Join(cCols, ", "))
			}
			if enc, err := json.Marshal(cObj); err == nil {
				canonTop["theme"] = enc
			}
		}
	}
	if raw, ok := canonTop["agentReview"]; ok {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("agentReview: %w", err)
		}
		if obj != nil {
			cObj, cCols := canonicalizeKnownKeys(obj, agentReviewAllowlist)
			if len(cCols) > 0 {
				return nil, fmt.Errorf("agentReview: duplicate case-colliding key(s): %s", strings.Join(cCols, ", "))
			}
			if enc, err := json.Marshal(cObj); err == nil {
				canonTop["agentReview"] = enc
			}
		}
	}
	if raw, ok := canonTop["agents"]; ok {
		var agMap map[string]json.RawMessage
		if err := json.Unmarshal(raw, &agMap); err != nil {
			return nil, fmt.Errorf("agents: %w", err)
		}
		for aid, aRaw := range agMap {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(aRaw, &obj); err != nil {
				return nil, fmt.Errorf("agents.%s: %w", aid, err)
			}
			if obj != nil {
				cObj, cCols := canonicalizeKnownKeys(obj, acpAgentCanonicalKeys)
				if len(cCols) > 0 {
					return nil, fmt.Errorf("agents.%s: duplicate case-colliding key(s): %s", aid, strings.Join(cCols, ", "))
				}
				if enc, err := json.Marshal(cObj); err == nil {
					agMap[aid] = enc
				}
			}
		}
		if enc, err := json.Marshal(agMap); err == nil {
			canonTop["agents"] = enc
		}
	}
	if raw, ok := canonTop["nativeAgent"]; ok {
		var naObj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &naObj); err != nil {
			return nil, fmt.Errorf("nativeAgent: %w", err)
		}
		if naObj != nil {
			cNA, cCols := canonicalizeKnownKeys(naObj, nativeAgentCanonicalKeys)
			if len(cCols) > 0 {
				return nil, fmt.Errorf("nativeAgent: duplicate case-colliding key(s): %s", strings.Join(cCols, ", "))
			}
			if uiRaw, hasUI := cNA["ui"]; hasUI {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(uiRaw, &obj); err != nil {
					return nil, fmt.Errorf("nativeAgent.ui: %w", err)
				}
				if obj != nil {
					cObj, uCols := canonicalizeKnownKeys(obj, nativeUIAllowlist)
					if len(uCols) > 0 {
						return nil, fmt.Errorf("nativeAgent.ui: duplicate case-colliding key(s): %s", strings.Join(uCols, ", "))
					}
					if enc, err := json.Marshal(cObj); err == nil {
						cNA["ui"] = enc
					}
				}
			}
			if webRaw, hasWeb := cNA["web"]; hasWeb {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(webRaw, &obj); err != nil {
					return nil, fmt.Errorf("nativeAgent.web: %w", err)
				}
				if obj != nil {
					cObj, wCols := canonicalizeKnownKeys(obj, nativeWebCanonical)
					if len(wCols) > 0 {
						return nil, fmt.Errorf("nativeAgent.web: duplicate case-colliding key(s): %s", strings.Join(wCols, ", "))
					}
					if enc, err := json.Marshal(cObj); err == nil {
						cNA["web"] = enc
					}
				}
			}
			if skRaw, hasSK := cNA["skills"]; hasSK {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(skRaw, &obj); err != nil {
					return nil, fmt.Errorf("nativeAgent.skills: %w", err)
				}
				if obj != nil {
					cObj, sCols := canonicalizeKnownKeys(obj, nativeSkillsCanonical)
					if len(sCols) > 0 {
						return nil, fmt.Errorf("nativeAgent.skills: duplicate case-colliding key(s): %s", strings.Join(sCols, ", "))
					}
					if enc, err := json.Marshal(cObj); err == nil {
						cNA["skills"] = enc
					}
				}
			}
			if pRaw, hasP := cNA["providers"]; hasP {
				var pMap map[string]json.RawMessage
				if err := json.Unmarshal(pRaw, &pMap); err != nil {
					return nil, fmt.Errorf("nativeAgent.providers: %w", err)
				}
				for pid, sRaw := range pMap {
					var obj map[string]json.RawMessage
					if err := json.Unmarshal(sRaw, &obj); err != nil {
						return nil, fmt.Errorf("nativeAgent.providers.%s: %w", pid, err)
					}
					if obj != nil {
						cObj, pCols := canonicalizeKnownKeys(obj, providerCanonicalKeys)
						if len(pCols) > 0 {
							return nil, fmt.Errorf("nativeAgent.providers.%s: duplicate case-colliding key(s): %s", pid, strings.Join(pCols, ", "))
						}
						if enc, err := json.Marshal(cObj); err == nil {
							pMap[pid] = enc
						}
					}
				}
				if enc, err := json.Marshal(pMap); err == nil {
					cNA["providers"] = enc
				}
			}
			if enc, err := json.Marshal(cNA); err == nil {
				canonTop["nativeAgent"] = enc
			}
		}
	}
	return canonTop, nil
}
