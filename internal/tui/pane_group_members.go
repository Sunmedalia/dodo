package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
)

func (c *groupController) jumpToLiveGroupMember(m group.Member) {
	a := c.a
	if m.PaneUID == "" {
		a.Toast("@" + m.Alias + " has no bound pane")
		return
	}
	if c.focusPaneByUID(m.PaneUID) && m.GroupID != "" {
		a.paneReturn.groupID = m.GroupID
		a.paneReturn.to = a.workspaceQueryPort().WorkerPaneID(m.PaneUID)
	}
}

func (c *groupController) jumpToGroupMember(m group.Member) {
	a := c.a
	if m.Status == "offline" || m.PaneUID == "" || m.PaneRef == "" || a.workspaceQueryPort().WorkerPaneID(m.PaneUID) == 0 {
		c.reopenGroupMember(m, true)
		return
	}
	c.jumpToLiveGroupMember(m)
}

func (c *groupController) wakeGroupMembers(groupID string, aliases []string) {
	a := c.a
	mp := a.groupMemberPort()
	if mp == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	if a.groupWaking == nil {
		a.groupWaking = map[string]bool{}
	}
	if a.groupWaking[groupID] {
		a.ToastInfo("Already waking offline member(s)…")
		return
	}
	a.groupWaking[groupID] = true
	post := a.modalCtrl.groupModalPostWithCleanup(func() {
		delete(a.groupWaking, groupID)
		a.groupList = sidebarGroupList{}
	})
	a.ToastInfo("Waking offline member(s)…")
	a.spawnBG(func(ctx context.Context) {
		res, err := mp.WakeGroupMembers(ctx, groupID, aliases, config.BoolPtr(true))
		post(func() {
			for _, gv := range a.groupViews {
				if gv != nil && gv.groupID == groupID {
					gv.cacheValid = false
				}
			}
			if err != nil {
				a.ToastError("Wake failed: " + err.Error())
				return
			}
			switch {
			case len(res.Woken) > 0 && len(res.Failed) > 0:
				msg := fmt.Sprintf("Woke %d member(s), %d failed (%s: %s)", len(res.Woken), len(res.Failed), "@"+res.Failed[0].Alias, res.Failed[0].Error)
				a.ToastWarn(msg)
			case len(res.Woken) > 0:
				msg := fmt.Sprintf("Woke %d member(s)", len(res.Woken))
				if res.ResumedCount > 0 {
					msg += fmt.Sprintf(" · %d resumed", res.ResumedCount)
				}
				a.ToastSuccess(msg)
			case len(res.Failed) > 0:
				a.ToastError(fmt.Sprintf("Wake failed for %d member(s) (%s: %s)", len(res.Failed), "@"+res.Failed[0].Alias, res.Failed[0].Error))
			case res.AlreadyWaking > 0:
				a.ToastInfo(fmt.Sprintf("%d member(s) already waking", res.AlreadyWaking))
			default:
				a.ToastInfo(fmt.Sprintf("All %d member(s) are already online", res.AlreadyOnline))
			}
		})
	})
}

func (c *groupController) hideGroupMembers(groupID string, aliases []string) {
	a := c.a
	mp := a.groupMemberPort()
	if mp == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	res, err := mp.HideGroupSessions(groupID, aliases)
	if err != nil {
		a.ToastError("Hide failed: " + err.Error())
		return
	}
	if a.paneReturn.groupID == groupID {
		a.paneReturn = notificationReturn{}
	}
	a.groupList = sidebarGroupList{}
	for _, gv := range a.groupViews {
		if gv != nil && gv.groupID == groupID {
			gv.cacheValid = false
		}
	}
	a.SyncFocusWithActivePane()
	switch {
	case len(res.Hidden) > 0 && len(res.Failed) > 0:
		a.ToastWarn(fmt.Sprintf("Hidden %d member pane(s), %d failed (%s: %s)", len(res.Hidden), len(res.Failed), "@"+res.Failed[0].Alias, res.Failed[0].Error))
	case len(res.Hidden) > 0:
		a.ToastSuccess(fmt.Sprintf("Hidden %d member pane(s) · still running", len(res.Hidden)))
	case len(res.Failed) > 0:
		a.ToastError(fmt.Sprintf("Hide failed for %d member(s) (%s: %s)", len(res.Failed), "@"+res.Failed[0].Alias, res.Failed[0].Error))
	case res.AlreadyHidden > 0:
		a.ToastInfo(fmt.Sprintf("All %d online member(s) are already hidden", res.AlreadyHidden))
	default:
		a.ToastInfo("No visible online member panes to hide")
	}
}

func (c *groupController) reopenGroupMember(m group.Member, focusPane bool) {
	a := c.a
	mp := a.groupMemberPort()
	if mp == nil || m.GroupID == "" || (m.ID == "" && m.Alias == "") {
		return
	}
	ref := m.ID
	if ref == "" {
		ref = m.Alias
	}
	var forceHidden *bool
	if !focusPane {
		h := true
		forceHidden = &h
	}
	post := a.modalCtrl.groupModalPost()
	a.Toast("Reopening @" + m.Alias + "…")
	a.spawnBG(func(ctx context.Context) {
		reopened, err := mp.ReopenGroupMember(ctx, m.GroupID, ref, forceHidden)
		post(func() {
			if err != nil {
				a.Toast("Reopen failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			if reopened.SessionResumed {
				a.Toast("Resumed @" + reopened.Alias + " · previous session restored")
			} else {
				a.Toast("Reopened @" + reopened.Alias + " · group context on next request")
			}
			if focusPane {
				c.jumpToLiveGroupMember(reopened)
			}
		})
	})
}

func (c *groupController) hideGroupSession(id int, groupID string) {
	a := c.a
	mp := a.groupMemberPort()
	if mp == nil {
		return
	}
	if err := mp.HideGroupSession(id, groupID); err != nil {
		a.Toast(err.Error())
		return
	}
	jump := a.paneReturn
	a.paneReturn = notificationReturn{}
	qp := a.groupQueryPort()
	if jump.to != id || qp == nil || qp.GroupPaneID(jump.from) != groupID || !a.agentCtrl.focusPaneByID(jump.from, jump.zoomed) {
		c.openGroupPaneWithID(groupID)
	}
	a.Toast("Session hidden · still running")
}

func (c *groupController) focusPaneByUID(uid string) bool {
	a := c.a
	if a.workspaceQueryPort() == nil || strings.TrimSpace(uid) == "" {
		return false
	}
	from := a.currentView()
	id := a.workspaceQueryPort().WorkerPaneID(uid)
	if id == 0 {
		a.Toast("Member pane is offline or closed")
		return false
	}
	if a.agentCtrl.focusPaneByID(id, false) {
		a.rememberNotificationJump(from, id)
		if from.ActivePaneID != id && a.groupQueryPort() != nil {
			a.paneReturn.groupID = a.groupQueryPort().GroupPaneID(from.ActivePaneID)
		}
		return true
	}
	return false
}

func parseCritiqueSlashArgs(arg, defaultRound string) (targets []string, roundRef string, anonymous bool, err error) {
	anonymous = true
	roundRef = defaultRound
	roundSet := false
	for _, f := range strings.Fields(arg) {
		switch {
		case f == "--no-anonymous" || f == "--attributed":
			anonymous = false
		case strings.HasPrefix(f, "@"):
			for _, part := range strings.Split(f, ",") {
				if a := strings.TrimSpace(part); a != "" {
					targets = append(targets, a)
				}
			}
		case !roundSet && !strings.HasPrefix(f, "-"):
			roundRef = f
			roundSet = true
		default:
			return nil, "", false, fmt.Errorf("Usage: /critique [@a @b] [round] [--no-anonymous]")
		}
	}
	return targets, roundRef, anonymous, nil
}

func parseCouncilSlashArgs(groupID, arg string) (core.CouncilRequest, error) {
	req := core.CouncilRequest{
		GroupRef:  groupID,
		Anonymous: true,
	}
	fields := strings.Fields(arg)
	var promptParts []string
	inPrompt := false
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if !inPrompt {
			switch {
			case f == "--chair" && i+1 < len(fields):
				i++
				req.Chair = group.NormalizeAlias(fields[i])
				continue
			case strings.HasPrefix(f, "--chair="):
				req.Chair = group.NormalizeAlias(strings.TrimPrefix(f, "--chair="))
				continue
			case f == "--no-anonymous" || f == "--attributed":
				req.Anonymous = false
				continue
			case strings.HasPrefix(f, "@"):
				for _, part := range strings.Split(f, ",") {
					if a := group.NormalizeAlias(part); a != "" {
						req.Reviewers = append(req.Reviewers, a)
					}
				}
				continue
			}
		}
		inPrompt = true
		promptParts = append(promptParts, f)
	}
	req.Prompt = strings.TrimSpace(strings.Join(promptParts, " "))
	if len(req.Reviewers) < group.MinCritiqueResponses || req.Chair == "" || req.Prompt == "" {
		return core.CouncilRequest{}, fmt.Errorf("Usage: /council @a @b --chair @c <prompt>")
	}
	return req, nil
}

func parseDecisionSlashArgs(arg string) (supersedeRefs []string, body string, err error) {
	rest := strings.TrimSpace(arg)
	nextToken := func(s string) (tok, tail string) {
		s = strings.TrimLeft(s, " \t\r\n")
		if s == "" {
			return "", ""
		}
		for i, r := range s {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return s[:i], strings.TrimLeft(s[i:], " \t\r\n")
			}
		}
		return s, ""
	}
	appendRefs := func(raw string) error {
		for _, part := range strings.Split(raw, ",") {
			ref := strings.TrimSpace(part)
			if ref == "" {
				return errors.New("Usage: /decision [--supersede <ref[,ref...]>] <outcome>")
			}
			supersedeRefs = append(supersedeRefs, ref)
		}
		return nil
	}
	for rest != "" {
		tok, afterTok := nextToken(rest)
		switch {
		case tok == "--supersede":
			val, afterVal := nextToken(afterTok)
			if val == "" {
				return nil, "", errors.New("Usage: /decision [--supersede <ref[,ref...]>] <outcome>")
			}
			if err := appendRefs(val); err != nil {
				return nil, "", err
			}
			rest = afterVal
		case strings.HasPrefix(tok, "--supersede="):
			val := strings.TrimPrefix(tok, "--supersede=")
			if err := appendRefs(val); err != nil {
				return nil, "", err
			}
			rest = afterTok
		default:
			return supersedeRefs, strings.TrimSpace(rest), nil
		}
	}
	if len(supersedeRefs) > 0 {
		return nil, "", errors.New("Usage: /decision [--supersede <ref[,ref...]>] <outcome>")
	}
	return nil, "", nil
}

func (c *groupController) confirmClearGroup(id string) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	a.modalCtrl.openConfirmModal("Clear this group?", "Cancel dispatches, delete messages, and reset spawned member sessions.", "Clear history", func() {
		post := a.modalCtrl.groupModalPost()
		a.spawnBG(func(ctx context.Context) {
			resetCount, err := a.groupMessagingPort().ClearGroup(ctx, id)
			post(func() {
				if err != nil {
					a.Toast(err.Error())
					return
				}
				for _, v := range a.groupViews {
					if v == nil || v.groupID != id {
						continue
					}
					v.roundRef = ""
					v.historyFromSeq = 0
					v.hasMoreHistory = false
					v.lastEarliestSeq = 0
					v.lastFirstCode = ""
					v.anchorCode = ""
					v.forceAnchor = false
					v.scrollLines = 0
					v.rendered = nil
					v.cacheValid = false
				}
				if resetCount > 0 {
					a.Toast(fmt.Sprintf("Cleared group history · reset %d member(s)", resetCount))
				} else {
					a.Toast("Cleared group history")
				}
			})
		})
	})
}
