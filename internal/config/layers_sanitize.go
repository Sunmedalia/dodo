package config

import (
	"encoding/json"
	"fmt"
	"strings"
)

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

func sanitizeUntrustedProjectLayer(_ *Config, rawMap map[string]json.RawMessage) (map[string]json.RawMessage, []string, error) {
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
		default:
			cleanTop[ck] = v
		}
	}
	return cleanTop, skipped, nil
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
	if raw, ok := canonTop["bot"]; ok {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("bot: %w", err)
		}
		if obj != nil {
			cObj, bCols := canonicalizeKnownKeys(obj, botCanonicalKeys)
			if len(bCols) > 0 {
				return nil, fmt.Errorf("bot: duplicate case-colliding key(s): %s", strings.Join(bCols, ", "))
			}
			if enc, err := json.Marshal(cObj); err == nil {
				canonTop["bot"] = enc
			}
		}
	}
	if raw, ok := canonTop["bots"]; ok {
		var arr []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, fmt.Errorf("bots: %w", err)
		}
		for i, obj := range arr {
			if obj == nil {
				continue
			}
			cObj, bCols := canonicalizeKnownKeys(obj, botCanonicalKeys)
			if len(bCols) > 0 {
				return nil, fmt.Errorf("bots[%d]: duplicate case-colliding key(s): %s", i, strings.Join(bCols, ", "))
			}
			arr[i] = cObj
		}
		if enc, err := json.Marshal(arr); err == nil {
			canonTop["bots"] = enc
		}
	}
	return canonTop, nil
}
