package tui

import (
	"fmt"
	"os"
	"strings"

	"dodo/internal/config"
)

func (c *settingsController) installSingleHook(v *configPaneView, st config.ExternalHarnessStatus) {
	a := c.a
	bin, resolved := config.ResolveHookBinary(st.ID, "")
	res, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false)
	if err != nil {
		a.Toast("Install failed: " + err.Error())
		return
	}
	c.refreshConfigHarnesses(v)
	if res.AlreadyInstalled {
		a.Toast(st.Name + " hook already installed and up to date")
		return
	}
	msg := fmt.Sprintf("Installed %s hooks (%s)", st.Name, c.formatHookDisplayPath(res.Path))
	if res.Updated > 0 && res.Added == 0 {
		msg = fmt.Sprintf("Repaired %d %s hook(s) (%s)", res.Updated, st.Name, c.formatHookDisplayPath(res.Path))
	} else if res.Updated > 0 {
		msg = fmt.Sprintf("Installed %d & repaired %d %s hook(s) (%s)", res.Added, res.Updated, st.Name, c.formatHookDisplayPath(res.Path))
	}
	if !resolved {
		msg += fmt.Sprintf(" · warning: %q not in PATH", bin)
	}
	a.Toast(msg)
}

func (c *settingsController) openManageRepairHookModal(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	a := c.a
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", c.formatHookDisplayPath(st.SettingsPath)),
		"Detected issue(s):",
	}
	for _, issue := range st.HookIssues {
		lines = append(lines, "  ! "+issue)
	}
	a.modalCtrl.openModal(&Modal{
		Title:     "Manage " + st.Name + " Hooks",
		BodyLines: lines,
		Hint:      "Enter select · Esc cancel",
		Items: []ModalItem{
			{
				Label:  "Repair / Upgrade Hooks",
				Detail: "Fix invalid matchers, missing events, and resolve dodo binary path",
				Badge:  "Repair",
				Action: func() { c.installSingleHook(v, st) },
			},
			{
				Label:  "Test Hook Diagnostics",
				Detail: "Check settings file, binary path, and daemon reachability",
				Badge:  "Test",
				Action: func() { c.openHookDiagnosticsModal(v, []config.ExternalHarnessStatus{st}) },
			},
			{
				Label:  "Uninstall Hooks…",
				Detail: "Preview entries to remove and confirm",
				Badge:  "Uninstall",
				Action: func() { c.confirmUninstallSingleHook(v, st, scope) },
			},
			{
				Label:  "Cancel",
				Badge:  "Esc",
				Action: func() {},
			},
		},
		NoBack:      true,
		mouseSelect: true,
	})
}

func (c *settingsController) confirmUninstallSingleHook(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	a := c.a
	plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
	if err != nil {
		a.Toast("Uninstall preview failed: " + err.Error())
		return
	}
	if plan.NotFound || plan.Removed == 0 {
		c.refreshConfigHarnesses(v)
		a.Toast("No removable Dodo hooks found for " + st.Name)
		return
	}
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", c.formatHookDisplayPath(plan.Path)),
		fmt.Sprintf("Will remove %d Dodo hook(s):", plan.Removed),
	}
	lines = append(lines, wrapHookEventLines(plan.RemovedEvents, 64)...)
	if cmd := uniqueHookCommandsSummary(plan.RemovedEntries); cmd != "" {
		lines = append(lines, "Command: "+cmd)
	}
	if plan.PreservedUser {
		lines = append(lines, "(Other user settings & custom hooks will be preserved.)")
	}
	if plan.SkippedCombined > 0 {
		lines = append(lines, fmt.Sprintf("Note: %d combined shell command(s) will be kept untouched.", plan.SkippedCombined))
	}

	a.modalCtrl.openConfirmDetailsModal(
		"Confirm Uninstall: "+st.Name+" Hooks",
		lines,
		fmt.Sprintf("Yes, remove %d hook(s)", plan.Removed),
		func() {
			res, uErr := config.UninstallExternalHook(st.ID, st.SettingsPath)
			if uErr != nil {
				a.Toast("Uninstall failed: " + uErr.Error())
				return
			}
			c.refreshConfigHarnesses(v)
			if res.Removed == 0 {
				a.Toast("No Dodo hook removed for " + st.Name)
				return
			}
			dispPath := c.formatHookDisplayPath(res.Path)
			evSummary := strings.Join(res.RemovedEvents, ", ")
			a.Toast(fmt.Sprintf("Uninstalled %s (%d hook(s)) from %s [%s]", st.Name, res.Removed, dispPath, evSummary))
			summaryLines := []string{
				fmt.Sprintf("Deleted %d Dodo hook(s) for %s:", res.Removed, st.Name),
				fmt.Sprintf("File: %s", dispPath),
				"Removed events:",
			}
			summaryLines = append(summaryLines, wrapHookEventLines(res.RemovedEvents, 64)...)
			if res.PreservedUser {
				summaryLines = append(summaryLines, "(Other user settings & custom hooks were preserved.)")
			}
			a.modalCtrl.openInfoModal("Uninstalled "+st.Name+" Hooks", summaryLines)
		},
	)
}

func (c *settingsController) confirmUninstallAllHooks(v *configPaneView, scope string) {
	a := c.a
	type plannedHarness struct {
		status config.ExternalHarnessStatus
		plan   config.UninstallHookResult
	}
	var planned []plannedHarness
	var skipped []string
	totalEntries := 0
	for _, st := range v.harnesses {
		if !st.SupportsHook || !st.Hooked || st.SettingsPath == "" {
			continue
		}
		plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", st.Name, err))
			continue
		}
		if plan.Removed == 0 {
			continue
		}
		planned = append(planned, plannedHarness{status: st, plan: plan})
		totalEntries += plan.Removed
	}
	if len(planned) == 0 {
		if len(skipped) > 0 {
			a.Toast("Cannot auto-uninstall: " + skipped[0])
		} else {
			a.Toast("No removable Dodo hooks found")
		}
		return
	}

	lines := []string{
		fmt.Sprintf("Will remove %d Dodo hook(s) across %d file(s) (%s scope):", totalEntries, len(planned), scope),
	}
	for _, item := range planned {
		lines = append(lines, fmt.Sprintf("  • %s — %s (%d: %s)",
			item.status.Name,
			c.formatHookDisplayPath(item.plan.Path),
			item.plan.Removed,
			strings.Join(item.plan.RemovedEvents, ", "),
		))
	}
	for _, sk := range skipped {
		lines = append(lines, "  ! Skipped "+sk)
	}
	lines = append(lines, "(Other user settings & custom hooks will be preserved.)")

	a.modalCtrl.openConfirmDetailsModal(
		fmt.Sprintf("Confirm Uninstall All (%d harness(es))", len(planned)),
		lines,
		fmt.Sprintf("Yes, remove %d hook(s) from %d file(s)", totalEntries, len(planned)),
		func() {
			var deletedLines []string
			var failedLines []string
			removedFiles := 0
			removedEntries := 0
			for _, item := range planned {
				res, err := config.UninstallExternalHook(item.status.ID, item.status.SettingsPath)
				if err != nil {
					failedLines = append(failedLines, fmt.Sprintf("  ! %s: %v", item.status.Name, err))
					continue
				}
				if res.Removed > 0 {
					removedFiles++
					removedEntries += res.Removed
					deletedLines = append(deletedLines, fmt.Sprintf("  • %s — %s (%d: %s)",
						item.status.Name,
						c.formatHookDisplayPath(res.Path),
						res.Removed,
						strings.Join(res.RemovedEvents, ", "),
					))
				}
			}
			c.refreshConfigHarnesses(v)
			if len(failedLines) > 0 {
				a.Toast(fmt.Sprintf("Uninstalled %d hook(s) from %d file(s), %d failed", removedEntries, removedFiles, len(failedLines)))
			} else {
				a.Toast(fmt.Sprintf("Uninstalled %d Dodo hook(s) from %d file(s)", removedEntries, removedFiles))
			}
			summary := []string{
				fmt.Sprintf("Removed %d Dodo hook(s) from %d file(s):", removedEntries, removedFiles),
			}
			summary = append(summary, deletedLines...)
			summary = append(summary, failedLines...)
			summary = append(summary, "(Other user settings & custom hooks were preserved.)")
			a.modalCtrl.openInfoModal("Uninstall Complete", summary)
		},
	)
}

func (c *settingsController) openHookDiagnosticsModal(v *configPaneView, targets []config.ExternalHarnessStatus) {
	a := c.a
	c.refreshConfigHarnesses(v)
	byID := map[string]config.ExternalHarnessStatus{}
	for _, h := range v.harnesses {
		byID[h.ID] = h
	}
	var lines []string
	if a.daemon != nil {
		lines = append(lines, "[OK] Dodo daemon active (external hooks can reach this session)")
	} else {
		lines = append(lines, "! Running without daemon (--no-daemon): external hooks cannot connect")
	}
	for _, orig := range targets {
		st := orig
		if refreshed, ok := byID[orig.ID]; ok {
			st = refreshed
		}
		if !st.Hooked {
			lines = append(lines, fmt.Sprintf("! %s: not installed (%s)", st.Name, c.formatHookDisplayPath(st.SettingsPath)))
			continue
		}
		if st.NeedsRepair && len(st.HookIssues) > 0 {
			lines = append(lines, fmt.Sprintf("[FAIL] %s (%s): %s", st.Name, c.formatHookDisplayPath(st.SettingsPath), st.HookIssues[0]))
		} else {
			lines = append(lines, fmt.Sprintf("[OK] %s (%s): %d event(s) healthy", st.Name, c.formatHookDisplayPath(st.SettingsPath), len(st.HookEvents)))
		}
	}
	lines = append(lines, "(Tip: run `dodo hook test claude` in terminal for a full live round-trip.)")
	a.modalCtrl.openInfoModal("Agent Hook Diagnostics", lines)
}

func (c *settingsController) formatHookDisplayPath(p string) string {
	a := c.a
	if p == "" {
		return ""
	}
	if a.workspaceQueryPort() != nil {
		if ws := a.currentWorkspace(); ws != nil && ws.Root != "" {
			prefix := ws.Root
			if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
				prefix += string(os.PathSeparator)
			}
			if strings.HasPrefix(p, prefix) {
				return "./" + strings.TrimPrefix(p, prefix)
			}
		}
	}
	short := shortenHomePath(p)
	if len(short) <= 56 {
		return short
	}
	sep := string(os.PathSeparator)
	parts := strings.Split(short, sep)
	if len(parts) >= 3 {
		return "…" + sep + strings.Join(parts[len(parts)-2:], sep)
	}
	return short
}

func wrapHookEventLines(events []string, maxWidth int) []string {
	if len(events) == 0 {
		return nil
	}
	var lines []string
	cur := "  • "
	for i, ev := range events {
		sep := ""
		if cur != "  • " {
			sep = ", "
		}
		if cur != "  • " && len(cur)+len(sep)+len(ev) > maxWidth {
			lines = append(lines, cur)
			cur = "  • " + ev
		} else {
			cur += sep + ev
		}
		if i == len(events)-1 {
			lines = append(lines, cur)
		}
	}
	return lines
}

func uniqueHookCommandsSummary(entries []config.RemovedHookEntry) string {
	var cmds []string
	seen := map[string]bool{}
	for _, e := range entries {
		c := strings.TrimSpace(e.Command)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		cmds = append(cmds, c)
	}
	if len(cmds) == 0 {
		return ""
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return fmt.Sprintf("%s (+%d more)", cmds[0], len(cmds)-1)
}
