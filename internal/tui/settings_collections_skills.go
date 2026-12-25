package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"dodo/internal/config"
)

func (ctrl *settingsController) buildSkillsConfigItems(v *configPaneView) []configItem {
	a := ctrl.a
	if !v.skillsDone && !v.skillsLoading {
		ctrl.refreshConfigSkills(v)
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
			detail:     "Skip .claude / .agents",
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
				ctrl.refreshConfigSkills(v)
				a.Toast("Disable compat dirs: " + boolBadge(next))
			},
		},
		{
			id:         "skills.extraDirs",
			category:   "Skills",
			label:      "Extra Skill Directories",
			detail:     "Additional skill paths",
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
						ctrl.refreshConfigSkills(v)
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
				ctrl.refreshConfigSkills(v)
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
				ctrl.refreshConfigSkills(v)
				a.Toast(fmt.Sprintf("Skill %s: %s", s.Name, boolBadge(!nextDisable)))
			},
		})
	}
	return items
}

// buildStringMapItems renders a reusable key=value editor subpage (Headers / Env).
func (c *settingsController) buildStringMapItems(
	v *configPaneView,
	category, title, hint string,
	cur map[string]string,
	save func(next map[string]string) error,
) []configItem {
	a := c.a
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
			detail:     shownVal,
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
