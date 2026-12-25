package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
)

func (c *groupController) drawGroupActivity(r core.Rect, id string, rows []groupMemberRow) {
	a := c.a
	x, end := r.X+1, r.X+r.W-1
	for _, m := range rows {
		if !m.needsAttention() || end-x < 8 {
			break
		}
		glyph, col := c.groupMemberGlyph(m.Status)
		label := glyph + " @" + m.Alias + " " + m.statusText()
		if !m.started.IsZero() && m.Status != group.DispatchPermission {
			d := max(time.Duration(0), time.Since(m.started)).Truncate(time.Second).String()
			if displayWidth(label)+1+len(d) <= end-x || x == r.X+1 {
				label += " " + d
			}
		}
		if x > r.X+1 && displayWidth(label) > end-x {
			break
		}
		w := a.put(x, r.Y, end-x, a.fit(label, end-x), a.styles.Base.Foreground(col))
		c.groupMemberHit(core.Rect{X: x, Y: r.Y, W: w, H: 1}, id, m.Member)
		x += w + 3
	}
}

func groupPrivilegeField(options []string, mode string) FormField {
	if mode == "" {
		mode = options[0]
	}
	idx := slices.Index(options, mode)
	if idx < 0 {
		idx = slices.Index(options, "default")
	}
	return newSelectField("privilegeMode", "Privilege mode (full = bypass where supported)", options, idx)
}

func (c *groupController) editGroupMember(m group.Member) {
	a := c.a
	fields := []FormField{
		newTextField("alias", "Alias", "Handle", m.Alias, true),
		newTextField("role", "Role", "Optional", m.Role, false),
		newToggleField("history", "Send chat history", !m.SkipHistory),
		newToggleField("admin", "Group admin (can dispatch tasks & @all)", m.Admin),
	}
	online := m.Status != "offline" && m.PaneRef != ""
	isSpawned := m.Source == group.SourceSpawned
	if isSpawned {
		supportsModel, efforts := core.GroupLaunchOptions(m.AgentID)
		if m.AgentID == config.NativeAgentID {
			options := []string{"Default"}
			current := ""
			if m.ProviderOverride != "" && m.ModelOverride != "" {
				current = m.ProviderOverride + "/" + m.ModelOverride
			}
			for _, mdl := range a.cfg.NativeAgent.EffectiveModels() {
				if provider, ok := a.cfg.NativeAgent.EffectiveProviderConfig(mdl.Provider); ok && !provider.Disabled && !mdl.Disabled {
					opt := mdl.Provider + "/" + mdl.ID
					if !slices.Contains(options, opt) {
						options = append(options, opt)
					}
				}
			}
			if current != "" && !slices.Contains(options, current) {
				options = append(options, current)
			}
			idx := 0
			if current != "" {
				if i := slices.Index(options, current); i >= 0 {
					idx = i
				}
			}
			fields = append(fields, newSelectField("model", "Model", options, idx))
		} else if supportsModel {
			fields = append(fields, newTextField("model", "Model", "CLI default (or enter model ID)", m.ModelOverride, false))
		}
		if len(efforts) > 0 {
			options := append([]string{"Default"}, efforts...)
			if m.ReasoningEffort != "" && !slices.Contains(options, m.ReasoningEffort) {
				options = append(options, m.ReasoningEffort)
			}
			idx := max(0, slices.Index(options, m.ReasoningEffort))
			fields = append(fields, newSelectField("effort", "Reasoning effort", options, idx))
		}
		if modes := config.GroupPrivilegeModes(m.AgentID); len(modes) > 0 {
			fields = append(fields, groupPrivilegeField(modes, m.PrivilegeMode))
		}
		wtIdx := 0
		if m.WorktreeMode == group.WorktreeIsolated {
			wtIdx = 1
		}
		fields = append(fields, newSelectField("worktree", "Workspace", []string{"Shared workspace", "New Git worktree"}, wtIdx))
		if online {
			fields = append(fields, newSelectField("apply", "Apply changes", []string{"Save (next Reopen)", "Save & Restart now"}, 0))
		}
	}

	subtitle := "Enter choose   Tab next   Ctrl+S save"
	if isSpawned && online {
		subtitle = "Save applies on next Reopen, or choose Restart to apply immediately"
	} else if !isSpawned {
		subtitle = "Attached session — launch settings are owned by the running pane"
	}

	fm := &FormModal{
		Title:       "Edit @" + m.Alias,
		Subtitle:    a.cleanASCII(subtitle),
		SubmitLabel: "Save",
		Fields:      fields,
		OnSubmit: func(v map[string]string, bools map[string]bool) error {
			alias := group.NormalizeAlias(v["alias"])
			if !group.ValidAlias(alias) {
				return fmt.Errorf("invalid alias %q", v["alias"])
			}
			role := strings.TrimSpace(v["role"])
			skipHistory := !bools["history"]
			admin := bools["admin"]
			req := group.UpdateMemberRequest{
				Group:       m.GroupID,
				Member:      m.ID,
				NewAlias:    alias,
				Role:        &role,
				Admin:       &admin,
				SkipHistory: &skipHistory,
			}
			if isSpawned {
				if rawModel, hasModel := v["model"]; hasModel {
					trimmed := strings.TrimSpace(rawModel)
					if trimmed == "" || trimmed == "Default" {
						empty := ""
						req.ProviderOverride = &empty
						req.ModelOverride = &empty
					} else if m.AgentID == config.NativeAgentID {
						prov, mdl, ok := strings.Cut(trimmed, "/")
						if !ok || strings.TrimSpace(prov) == "" || strings.TrimSpace(mdl) == "" {
							return fmt.Errorf("invalid model %q (expected provider/model)", trimmed)
						}
						prov, mdl = strings.TrimSpace(prov), strings.TrimSpace(mdl)
						req.ProviderOverride = &prov
						req.ModelOverride = &mdl
					} else {
						req.ModelOverride = &trimmed
					}
				}
				if rawEffort, hasEffort := v["effort"]; hasEffort {
					trimmed := strings.TrimSpace(rawEffort)
					if trimmed == "" || trimmed == "Default" {
						empty := ""
						req.ReasoningEffort = &empty
					} else {
						req.ReasoningEffort = &trimmed
					}
				}
				if mode, ok := v["privilegeMode"]; ok {
					req.PrivilegeMode = &mode
				}
				if rawWT, hasWT := v["worktree"]; hasWT {
					wt := group.WorktreeShared
					if rawWT == "New Git worktree" {
						wt = group.WorktreeIsolated
					}
					req.WorktreeMode = &wt
				}
				if v["apply"] == "Save & Restart now" {
					req.Restart = true
				}
			}

			mp, err := requireGroupMemberPort(a.groupMemberPort())
			if err != nil {
				return err
			}
			if req.Restart {
				post := a.modalCtrl.groupModalPost()
				a.Toast("Restarting @" + alias + "…")
				a.spawnBG(func(ctx context.Context) {
					updated, err := mp.UpdateGroupMember(ctx, req)
					post(func() {
						if err != nil {
							a.Toast("Update failed: " + err.Error())
							return
						}
						a.groupList = sidebarGroupList{}
						if updated.SessionResumed {
							a.Toast("Updated & restarted @" + updated.Alias + " (session resumed)")
						} else {
							a.Toast("Updated & restarted @" + updated.Alias)
						}
					})
				})
				return nil
			}
			updated, err := mp.UpdateGroupMember(context.Background(), req)
			if err != nil {
				return err
			}
			a.groupList = sidebarGroupList{}
			launchChanged := isSpawned && (req.ProviderOverride != nil && *req.ProviderOverride != m.ProviderOverride ||
				req.ModelOverride != nil && *req.ModelOverride != m.ModelOverride ||
				req.ReasoningEffort != nil && *req.ReasoningEffort != m.ReasoningEffort ||
				req.PrivilegeMode != nil && *req.PrivilegeMode != m.PrivilegeMode ||
				req.WorktreeMode != nil && *req.WorktreeMode != m.WorktreeMode)
			if isSpawned && online && launchChanged {
				a.Toast("Saved @" + updated.Alias + " (new launch settings apply on next Reopen)")
			} else {
				a.Toast("Updated @" + updated.Alias)
			}
			return nil
		},
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		f.picker = f.Kind == FormFieldSelect || f.Key == "model"
		if f.Key == "model" && f.Kind == FormFieldText {
			f.Options = []string{""}
		}
	}
	a.gitCtrl.openFormModal(fm)
	if isSpawned && m.AgentID != config.NativeAgentID {
		if supportsModel, _ := core.GroupLaunchOptions(m.AgentID); supportsModel {
			c.loadGroupMemberEditModels(fm, m)
		}
	}
}

func (ctrl *groupController) loadGroupMemberEditModels(fm *FormModal, m group.Member) {
	a := ctrl.a
	mp := a.groupMemberPort()
	if mp == nil {
		return
	}
	post := a.modalCtrl.groupModalPost()
	a.spawnBG(func(ctx context.Context) {
		cands, err := mp.ListGroupCandidates(m.GroupID)
		if err != nil {
			return
		}
		var match group.AgentCandidate
		for _, c := range cands {
			if c.Kind == "installed_cli" && strings.EqualFold(c.AgentID, m.AgentID) {
				match = c
				break
			}
		}
		if match.AgentID == "" {
			return
		}
		post(func() {
			if a.formModal != fm && (a.modal == nil || a.modal.formOwner != fm) {
				return
			}
			ctrl.loadGroupModels(fm, match)
		})
	})
}
