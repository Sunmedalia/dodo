package tui

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
)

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

	return []configItem{
		{
			id:         "modelDetail.setActive",
			category:   "Model",
			label:      "Use as Active Model",
			detail:     fmt.Sprintf("%s / %s", pID, mID),
			badge:      boolBadge(isActive),
			badgeStyle: boolBadgeStyle(isActive),
			action: func() {
				a.selectConfiguredModel(ag, pID, mID)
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
					placeholder: "e.g. Model A (empty uses model ID)",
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
				if err := a.persistModelAvailabilityChange(func(na *config.NativeAgentConfig) {
					cur, found := na.FindModel(pID, mID)
					if !found {
						cur = mc
					}
					cur.Disabled = next
					na.UpsertModel(cur)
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
