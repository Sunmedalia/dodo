package runtime

import (
	"errors"
	"fmt"
	"strings"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

// ProviderFactory constructs an LLM provider from normalized configuration.
type ProviderFactory func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)

// ResolvedProviders holds the resolved primary, subagent, compaction, and
// fallback providers for a Native Agent execution instance.
type ResolvedProviders struct {
	PrimaryID         string
	PrimaryCfg        config.LLMProviderConfig
	Primary           llm.Provider
	Model             string
	SubagentProvider  llm.Provider
	SubagentModel     string
	CompactionProv    llm.Provider
	CompactionProvCfg config.LLMProviderConfig
	CompactionModel   string
	Fallbacks         []harness.FallbackEntry
}

// ProviderResolveOptions controls provider/model selection and override behavior.
type ProviderResolveOptions struct {
	NativeConfig     config.NativeAgentConfig
	Secrets          map[string]string
	OverrideProvider string
	OverrideModel    string
	// StrictOverride rejects an unavailable override provider or model instead
	// of falling back to the default configured active provider.
	StrictOverride bool
	Factory        ProviderFactory
}

// ResolveProviders resolves primary, subagent, compaction, and fallback LLM
// providers using one shared policy across standalone CLI, workbench Core,
// dodo-agent, and the public Go Agent SDK.
func ResolveProviders(opts ProviderResolveOptions) (ResolvedProviders, error) {
	factory := opts.Factory
	if factory == nil {
		factory = llm.NewProvider
	}
	na := opts.NativeConfig
	overrideProv := strings.TrimSpace(opts.OverrideProvider)
	overrideModel := strings.TrimSpace(opts.OverrideModel)
	if overrideProv != "" {
		na.DefaultProvider = overrideProv
	}
	if overrideModel != "" {
		na.DefaultModel = overrideModel
	}

	provID, provCfg, model := config.ResolveActiveNativeProvider(na, opts.Secrets)
	if opts.StrictOverride {
		if overrideProv != "" && overrideProv != provID {
			return ResolvedProviders{}, fmt.Errorf("provider %q has no enabled model", overrideProv)
		}
		if overrideModel != "" && !strings.EqualFold(overrideModel, model) {
			return ResolvedProviders{}, fmt.Errorf("model %q is not configured or is disabled for provider %q", overrideModel, provID)
		}
	} else {
		if overrideProv != "" {
			if pc, ok := na.EffectiveProviderConfig(overrideProv); ok && !pc.Disabled {
				provID, provCfg = overrideProv, pc
				if overrideModel != "" {
					model = overrideModel
				} else if m := na.DefaultModelForProvider(overrideProv); m != "" {
					model = m
				}
			}
		} else if overrideModel != "" && provID != "" {
			model = overrideModel
		}
	}
	if provID == "" || model == "" {
		return ResolvedProviders{}, errors.New("no LLM provider/model configured; configure nativeAgent.providers.<id>.models in config.json or via Settings -> Providers")
	}

	apiKey, _ := config.ResolveProviderAPIKey(provID, provCfg, opts.Secrets)
	primary, err := factory(provID, config.ExpandProviderConfigHeaders(provCfg, opts.Secrets), apiKey, "")
	if err != nil {
		return ResolvedProviders{}, fmt.Errorf("init %s provider: %w", provID, err)
	}

	subProv, subModel := ResolveSubagentProvider(na, opts.Secrets, factory)
	compProv, compProvCfg, compModel, fallbacks := ResolveCompactionAndFallbacks(
		na, opts.Secrets, provID, provCfg, primary, factory,
	)

	return ResolvedProviders{
		PrimaryID:         provID,
		PrimaryCfg:        provCfg,
		Primary:           primary,
		Model:             model,
		SubagentProvider:  subProv,
		SubagentModel:     subModel,
		CompactionProv:    compProv,
		CompactionProvCfg: compProvCfg,
		CompactionModel:   compModel,
		Fallbacks:         fallbacks,
	}, nil
}

// ResolveSubagentProvider builds the optional secondary provider for subagents.
func ResolveSubagentProvider(
	na config.NativeAgentConfig,
	secrets map[string]string,
	factory ProviderFactory,
) (llm.Provider, string) {
	if factory == nil {
		return nil, ""
	}
	subModel := strings.TrimSpace(na.SubagentModel)
	spID := strings.TrimSpace(na.SubagentProvider)
	if spID == "" {
		return nil, subModel
	}
	spCfg, ok := na.EffectiveProviderConfig(spID)
	if !ok || spCfg.Disabled {
		return nil, subModel
	}
	spKey, _ := config.ResolveProviderAPIKey(spID, spCfg, secrets)
	sp, err := factory(spID, config.ExpandProviderConfigHeaders(spCfg, secrets), spKey, "")
	if err != nil {
		return nil, subModel
	}
	if subModel == "" {
		subModel = na.DefaultModelForProvider(spID)
	}
	return sp, subModel
}

// ResolveCompactionAndFallbacks resolves optional compaction and fallback
// providers while reusing primaryProv when provider IDs match.
func ResolveCompactionAndFallbacks(
	na config.NativeAgentConfig,
	secrets map[string]string,
	primaryProvID string,
	primaryProvCfg config.LLMProviderConfig,
	primaryProv llm.Provider,
	factory ProviderFactory,
) (llm.Provider, config.LLMProviderConfig, string, []harness.FallbackEntry) {
	var compProv llm.Provider
	var compProvCfg config.LLMProviderConfig
	compModel := strings.TrimSpace(na.CompactionModel)
	if cpID := strings.TrimSpace(na.CompactionProvider); cpID != "" {
		if cpCfg, ok := na.EffectiveProviderConfig(cpID); ok && !cpCfg.Disabled {
			if cpID == primaryProvID && primaryProv != nil {
				compProv = primaryProv
				compProvCfg = cpCfg
				if compModel == "" {
					compModel = na.DefaultModelForProvider(cpID)
				}
			} else if factory != nil {
				cpKey, _ := config.ResolveProviderAPIKey(cpID, cpCfg, secrets)
				if cp, cpErr := factory(cpID, config.ExpandProviderConfigHeaders(cpCfg, secrets), cpKey, ""); cpErr == nil {
					compProv = cp
					compProvCfg = cpCfg
					if compModel == "" {
						compModel = na.DefaultModelForProvider(cpID)
					}
				}
			}
		}
	} else if compModel != "" && primaryProv != nil {
		compProv = primaryProv
		compProvCfg = primaryProvCfg
	}
	if compProv == nil {
		compModel = ""
	}

	var fallbacks []harness.FallbackEntry
	seen := make(map[string]bool, len(na.FallbackModels))
	for _, fb := range na.FallbackModels {
		fbID := strings.TrimSpace(fb.Provider)
		if fbID == "" {
			continue
		}
		fbCfg, ok := na.EffectiveProviderConfig(fbID)
		if !ok || fbCfg.Disabled {
			continue
		}
		fbModel := strings.TrimSpace(fb.Model)
		if fbModel == "" {
			fbModel = na.DefaultModelForProvider(fbID)
		}
		if fbModel == "" {
			continue
		}
		key := fbID + "\x00" + fbModel
		if seen[key] {
			continue
		}
		seen[key] = true
		if fbID == primaryProvID && primaryProv != nil {
			fallbacks = append(fallbacks, harness.FallbackEntry{
				ProviderID:  fbID,
				ProviderCfg: fbCfg,
				Provider:    primaryProv,
				Model:       fbModel,
			})
			continue
		}
		if factory == nil {
			continue
		}
		fbKey, _ := config.ResolveProviderAPIKey(fbID, fbCfg, secrets)
		if fp, fpErr := factory(fbID, config.ExpandProviderConfigHeaders(fbCfg, secrets), fbKey, ""); fpErr == nil {
			fallbacks = append(fallbacks, harness.FallbackEntry{
				ProviderID:  fbID,
				ProviderCfg: fbCfg,
				Provider:    fp,
				Model:       fbModel,
			})
		}
	}
	return compProv, compProvCfg, compModel, fallbacks
}
