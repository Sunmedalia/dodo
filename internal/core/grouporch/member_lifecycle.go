package grouporch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/config"
	"dodo/internal/group"
)

// ReopenGroupMember launches a fresh pane for an offline group member using its
// saved configuration (agent, provider/model, reasoning effort, worktree mode).
func (s *Service) ReopenGroupMember(ctx context.Context, groupRef, memberRef string, forceHidden *bool) (group.Member, error) {
	eng, disp, err := s.Engine()
	if err != nil {
		return group.Member{}, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	norm := group.NormalizeAlias(memberRef)
	var mem group.Member
	found := false
	for _, cand := range members {
		if cand.ID == strings.TrimSpace(memberRef) || group.NormalizeAlias(cand.Alias) == norm {
			mem = cand
			found = true
			break
		}
	}
	if !found {
		return group.Member{}, group.ErrMemberNotFound
	}

	disp.mu.Lock()
	if disp.reopening[mem.ID] {
		disp.mu.Unlock()
		return group.Member{}, errors.New("member is already reopening")
	}
	disp.reopening[mem.ID] = true
	disp.mu.Unlock()
	defer func() {
		disp.mu.Lock()
		delete(disp.reopening, mem.ID)
		disp.mu.Unlock()
	}()
	return s.reopenGroupMemberHeld(ctx, eng, disp, g.ID, mem.ID, forceHidden)
}

// reopenGroupMemberHeld reopens memberID while caller already holds disp.reopening[memberID].
func (s *Service) reopenGroupMemberHeld(ctx context.Context, eng *group.Engine, disp *Dispatcher, groupID, memberID string, forceHidden *bool) (group.Member, error) {
	g, err := eng.Store().GetGroup(groupID)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	var mem group.Member
	found := false
	for _, cand := range members {
		if cand.ID == memberID {
			mem = cand
			found = true
			break
		}
	}
	if !found {
		return group.Member{}, group.ErrMemberNotFound
	}

	enriched := s.enrichMembers(g.ID, []group.Member{mem})[0]
	if enriched.Status != "offline" && enriched.PaneRef != "" {
		return enriched, nil
	}

	oldPaneID := 0
	if mem.PaneUID != "" && s.panes != nil {
		if info, ok := s.panes.ResolvePane(mem.PaneUID); ok && info.Kind == PaneKindTerminal && mem.Source == group.SourceSpawned {
			if info.TerminalExited || info.TerminalSession == nil {
				oldPaneID = info.ID
			}
		}
	}

	memory, err := eng.Store().MemberMemory(mem.ID)
	if err != nil {
		return group.Member{}, err
	}
	// Adopt the new default on the next managed launch, never on attach.
	if mem.Source == group.SourceSpawned {
		mem.PrivilegeMode = groupLaunchPrivilege(mem.AgentID, mem.PrivilegeMode)
	} else if len(config.GroupPrivilegeModes(mem.AgentID)) > 0 {
		mem.PrivilegeMode = "default"
	}
	managedHidden := mem.ManagedHidden
	if forceHidden != nil {
		managedHidden = *forceHidden
	}
	targetPane, wsUID, binding, err := s.spawnGroupMemberPane(ctx, groupSpawnSpec{
		group:            g,
		memberID:         mem.ID,
		alias:            mem.Alias,
		agentID:          mem.AgentID,
		providerOverride: mem.ProviderOverride,
		modelOverride:    mem.ModelOverride,
		reasoningEffort:  mem.ReasoningEffort,
		privilegeMode:    mem.PrivilegeMode,
		worktreeMode:     mem.WorktreeMode,
		workspaceUID:     mem.WorkspaceUID,
		managedHidden:    managedHidden,
		admin:            mem.Admin,
	})
	if err != nil {
		return group.Member{}, err
	}

	// Resume only this member's exact session in the target workspace. A
	// missing session or unavailable provider falls back to group context.
	resumed := false
	if mem.Source == group.SourceSpawned && targetPane.Agent != nil && memory.NativeSession != "" {
		resumed = targetPane.Agent.ResumeSession(memory.NativeSession) == nil
	}
	if resumed && mem.ReasoningEffort != "" {
		_ = targetPane.Agent.SetReasoningEffort(mem.ReasoningEffort)
	}
	if resumed && mem.PrivilegeMode == "full" {
		_ = targetPane.Agent.SetMode("bypass")
	}
	updated, err := eng.Store().UpdateMember(g.ID, mem.ID, func(target *group.Member) error {
		if target.ID != mem.ID {
			return group.ErrMemberNotFound
		}
		// A close may have cleared the old UID. Never overwrite a newer binding.
		if target.PaneUID != "" && target.PaneUID != mem.PaneUID {
			return errors.New("member pane changed while reopening")
		}
		if !resumed {
			// Reuse normal policy-aware context selection on the next dispatch.
			// Never submit a synthetic turn or replay old commands on reopen.
			target.LastSeenSeq = min(target.LastSeenSeq, memory.JoinedSeq)
		}
		target.PaneUID = targetPane.UID
		target.WorkspaceUID = wsUID
		target.Source = group.SourceSpawned
		target.ManagedHidden = managedHidden
		target.PrivilegeMode = mem.PrivilegeMode
		return nil
	})
	if err != nil {
		_ = s.panes.ClosePane(targetPane.ID, false)
		return group.Member{}, err
	}
	BindGroupSession(eng.Store(), disp, updated, targetPane.UID, targetPane.Kind, targetPane.Agent)
	if binding != nil {
		disp.BindTerminal(updated.ID, *binding)
	}
	if oldPaneID > 0 && oldPaneID != targetPane.ID {
		_ = s.panes.ClosePane(oldPaneID, true)
	}
	s.publishGroupEvent("group.member", g.ID, updated.Alias, "reopened", updated.AgentID)
	result := s.enrichMembers(g.ID, []group.Member{updated})[0]
	result.SessionResumed = resumed
	return result, nil
}

// selectGroupMembers resolves all targets before any pane changes. Only an
// omitted target list means everyone, never an explicitly empty selection.
func selectGroupMembers(members []group.Member, targets []string) ([]group.Member, error) {
	if len(targets) == 0 {
		return members, nil
	}
	byAlias := make(map[string]int, len(members))
	byID := make(map[string]int, len(members))
	for i, mem := range members {
		byAlias[group.NormalizeAlias(mem.Alias)] = i
		byID[mem.ID] = i
	}
	var selected []group.Member
	seen := make(map[int]bool)
	for _, target := range targets {
		for _, raw := range strings.Split(target, ",") {
			ref := strings.TrimSpace(raw)
			if ref == "" {
				continue
			}
			idx, ok := byID[ref]
			if !ok {
				idx, ok = byAlias[group.NormalizeAlias(ref)]
			}
			if !ok {
				return nil, fmt.Errorf("%w: %s", group.ErrMemberNotFound, ref)
			}
			if !seen[idx] {
				selected = append(selected, members[idx])
				seen[idx] = true
			}
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("%w: empty member list", group.ErrMemberNotFound)
	}
	return selected, nil
}

// WakeGroupMembers reopens offline group members concurrently (bounded worker pool).
// When aliases is empty, all offline members are targeted.
func (s *Service) WakeGroupMembers(ctx context.Context, groupRef string, aliases []string, forceHidden *bool) (group.WakeResult, error) {
	if err := ctx.Err(); err != nil {
		return group.WakeResult{}, err
	}
	eng, disp, err := s.Engine()
	if err != nil {
		return group.WakeResult{}, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return group.WakeResult{}, err
	}
	if g.Archived {
		return group.WakeResult{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.WakeResult{}, err
	}
	selected, err := selectGroupMembers(members, aliases)
	if err != nil {
		return group.WakeResult{}, err
	}
	selected = s.enrichMembers(g.ID, selected)

	res := group.WakeResult{GroupID: g.ID}
	var offline []group.Member
	for _, mem := range selected {
		if mem.Status != "offline" && mem.PaneRef != "" {
			res.AlreadyOnline++
			continue
		}
		offline = append(offline, mem)
	}
	if len(offline) == 0 {
		return res, nil
	}

	type wakeOutcome struct {
		woken         bool
		alreadyWaking bool
		member        group.Member
		err           error
	}
	outcomes := make([]wakeOutcome, len(offline))
	workers := max(1, min(4, len(offline)))
	jobs := make(chan int, len(offline))
	for i := range offline {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if err := ctx.Err(); err != nil {
					outcomes[idx] = wakeOutcome{err: err}
					continue
				}
				mem := offline[idx]
				disp.mu.Lock()
				if disp.reopening[mem.ID] {
					disp.mu.Unlock()
					outcomes[idx] = wakeOutcome{alreadyWaking: true}
					continue
				}
				disp.reopening[mem.ID] = true
				disp.mu.Unlock()

				reopened, rerr := func() (group.Member, error) {
					defer func() {
						disp.mu.Lock()
						delete(disp.reopening, mem.ID)
						disp.mu.Unlock()
					}()
					return s.reopenGroupMemberHeld(ctx, eng, disp, g.ID, mem.ID, forceHidden)
				}()
				if rerr != nil {
					outcomes[idx] = wakeOutcome{err: rerr}
				} else {
					outcomes[idx] = wakeOutcome{woken: true, member: reopened}
				}
			}
		}()
	}
	wg.Wait()

	for i, out := range outcomes {
		switch {
		case out.alreadyWaking:
			res.AlreadyWaking++
		case out.woken:
			res.Woken = append(res.Woken, out.member)
			if out.member.SessionResumed {
				res.ResumedCount++
			}
		case out.err != nil:
			res.Failed = append(res.Failed, group.WakeMemberFailure{
				MemberID: offline[i].ID,
				Alias:    offline[i].Alias,
				Error:    out.err.Error(),
			})
		}
	}
	if len(res.Woken) > 0 {
		s.publishGroupEvent("group.updated", g.ID, "", "woke", fmt.Sprintf("%d", len(res.Woken)))
	}
	return res, nil
}

// RemoveGroupMember removes alias from groupRef, cancels active dispatches,
// and closes the backing pane ONLY when source=="spawned" and closePane==true.
func (s *Service) RemoveGroupMember(groupRef, alias string, closePane bool) (group.Member, error) {
	return s.removeGroupMember(groupRef, alias, "", closePane)
}

// RemoveGroupMemberByID removes a member by ID from groupRef, cancelling active dispatches.
func (s *Service) RemoveGroupMemberByID(groupRef, id string, closePane bool) (group.Member, error) {
	if id == "" {
		return group.Member{}, group.ErrMemberNotFound
	}
	return s.removeGroupMember(groupRef, "", id, closePane)
}

func (s *Service) removeGroupMember(groupRef, alias, id string, closePane bool) (group.Member, error) {
	eng, disp, err := s.Engine()
	if err != nil {
		return group.Member{}, err
	}
	var stopped group.StopResult
	if id != "" {
		stopped, err = eng.RemoveMemberByID(groupRef, id)
	} else {
		stopped, err = eng.Stop(groupRef, "", alias, true)
	}
	if err != nil {
		return group.Member{}, err
	}
	disp.stopOwned(stopped)
	mem := stopped.Member
	disp.BindTerminal(mem.ID, TerminalBinding{})
	if mem.Source == group.SourceSpawned && mem.PaneUID != "" && s.panes != nil {
		if closePane {
			if info, ok := s.panes.ResolvePane(mem.PaneUID); ok && info.ID > 0 {
				_ = s.panes.ClosePane(info.ID, false)
			}
		} else {
			s.panes.ClearPaneOwnerGroup(mem.PaneUID, mem.GroupID)
		}
	}
	if !closePane && mem.PaneUID != "" && s.panes != nil {
		if info, ok := s.panes.ResolvePane(mem.PaneUID); ok {
			syncNativeGroupToolScope(eng.Store(), info.UID, info.Kind, info.Agent)
		}
	}
	disp.ClearMemberSession(mem.ID)
	s.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "removed", mem.AgentID)
	return mem, nil
}

// HideGroupSession keeps the member's pane alive, including when it is the
// only visible pane of its tab. Never migrate a PTY between workspaces.
func (s *Service) HideGroupSession(id int, groupID string) error {
	if s == nil || s.panes == nil {
		return errServiceUnavailable
	}
	var groupTitle string
	s.state.mu.Lock()
	eng := s.state.engine
	s.state.mu.Unlock()
	if eng != nil && groupID != "" {
		if g, gerr := eng.Store().GetGroup(groupID); gerr == nil && g.Name != "" {
			groupTitle = "#" + g.Name
		}
	}
	return s.panes.HideGroupSession(id, groupID, groupTitle)
}

// HideGroupSessions hides all visible online member panes (or the specified aliases)
// into the background while keeping their sessions alive.
func (s *Service) HideGroupSessions(groupRef string, aliases []string) (group.HideResult, error) {
	eng, _, err := s.Engine()
	if err != nil {
		return group.HideResult{}, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return group.HideResult{}, err
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.HideResult{}, err
	}
	selected, err := selectGroupMembers(members, aliases)
	if err != nil {
		return group.HideResult{}, err
	}
	selected = s.enrichMembers(g.ID, selected)

	res := group.HideResult{GroupID: g.ID}
	seenPane := make(map[int]bool, len(selected))
	for _, mem := range selected {
		if mem.Status == "offline" || mem.PaneRef == "" || mem.PaneUID == "" {
			res.Offline++
			continue
		}
		if mem.Hidden {
			res.AlreadyHidden++
			continue
		}
		paneID := 0
		if s.panes != nil {
			if info, ok := s.panes.ResolvePane(mem.PaneUID); ok {
				paneID = info.ID
			}
		}
		if paneID <= 0 {
			res.Offline++
			continue
		}
		if seenPane[paneID] {
			res.AlreadyHidden++
			continue
		}
		seenPane[paneID] = true
		if herr := s.HideGroupSession(paneID, g.ID); herr != nil {
			res.Failed = append(res.Failed, group.WakeMemberFailure{
				MemberID: mem.ID,
				Alias:    mem.Alias,
				Error:    herr.Error(),
			})
			continue
		}
		res.Hidden = append(res.Hidden, mem.Alias)
	}
	if len(res.Hidden) > 0 {
		s.publishGroupEvent("group.updated", g.ID, "", "hidden", fmt.Sprintf("%d", len(res.Hidden)))
	}
	return res, nil
}
