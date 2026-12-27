package agent

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type detectedCLI struct {
	id    string
	label string
}

type welcomeTool struct {
	id     string
	label  string
	path   string
	hooked bool
}

type welcomeRow struct {
	id         string
	label      string
	hint       string
	accentHint bool
	hooked     bool
	wsID       int
}

type welcomeRowHit struct {
	id string
}

type welcomePaletteHit struct{}

type welcomeToolsLoadedMsg struct {
	items           []welcomeTool
	thinkingDisplay string
	autoVerify      string
	goalMaxIters    int
	loopMaxIters    int
	showToolArgs    bool
	showTimestamps  bool
	showTokenSpeed  bool
	hasEco          bool
	err             error
}

var (
	detectCLIsOnce sync.Once
	cachedCLIs     []detectedCLI
)

func detectInstalledCLIs() []detectedCLI {
	detectCLIsOnce.Do(func() {
		candidates := []struct {
			id, bin, label string
		}{
			{"claude", "claude", "Claude Code"},
			{"codex", "codex", "Codex"},
			{"gemini", "gemini", "Gemini CLI"},
			{"opencode", "opencode", "OpenCode"},
			{"pi", "pi", "Pi"},
		}
		for _, c := range candidates {
			if _, err := exec.LookPath(c.bin); err == nil {
				cachedCLIs = append(cachedCLIs, detectedCLI{id: c.id, label: c.label})
			}
		}
	})
	return cachedCLIs
}

func (m *Model) maybeFetchWelcomeTools() runtime.Cmd {
	if m == nil || m.welcomeChecked || m.welcomeLoading {
		return nil
	}
	adv := m.cfgAdvPort()
	if adv == nil {
		return nil
	}
	m.welcomeLoading = true
	return func(ctx context.Context) runtime.Msg {
		eco, err := adv.InspectEcosystem(ensureCtx(ctx))
		if err != nil {
			return welcomeToolsLoadedMsg{err: err}
		}
		return welcomeToolsLoadedMsg{
			items:           collectWelcomeTools(eco.ExternalHarnesses),
			thinkingDisplay: eco.ThinkingDisplay,
			autoVerify:      eco.AutoVerify,
			goalMaxIters:    eco.GoalMaxIterations,
			loopMaxIters:    eco.LoopDefaultMaxIters,
			showToolArgs:    eco.ShowToolArgs,
			showTimestamps:  eco.ShowTimestamps,
			showTokenSpeed:  eco.ShowTokenSpeed,
			hasEco:          true,
		}
	}
}

func collectWelcomeTools(harnesses []appport.EcosystemExternalHarnessInfo) []welcomeTool {
	byID := make(map[string]welcomeTool, len(harnesses))
	order := make([]string, 0, len(harnesses))
	for _, h := range harnesses {
		id := strings.ToLower(strings.TrimSpace(h.ID))
		if id == "" || (!h.Detected && !h.Hooked) {
			continue
		}
		label := strings.TrimSpace(h.Name)
		if label == "" {
			label = id
		}
		hooked := h.Hooked && filepath.IsAbs(strings.TrimSpace(h.BinaryPath))
		// Keep legacy Welcome visibility: installed claude/codex/gemini plus any hooked CLI.
		if !hooked && id != "claude" && id != "codex" && id != "gemini" {
			continue
		}
		cand := welcomeTool{
			id:     id,
			label:  label,
			path:   strings.TrimSpace(h.BinaryPath),
			hooked: hooked,
		}
		prev, seen := byID[id]
		if !seen {
			byID[id] = cand
			order = append(order, id)
			continue
		}
		if (!prev.hooked && cand.hooked) || (prev.path == "" && cand.path != "") {
			byID[id] = cand
		}
	}
	out := make([]welcomeTool, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func (m *Model) handleWelcomeToolsMsg(msg welcomeToolsLoadedMsg) {
	m.welcomeLoading = false
	m.welcomeChecked = true
	if msg.err != nil {
		return
	}
	m.welcomeTools = msg.items
	if msg.hasEco {
		m.ecoLoaded = true
		m.showToolArgs = msg.showToolArgs
		m.showTimestamps = msg.showTimestamps
		m.showTokenSpeed = msg.showTokenSpeed
		if msg.autoVerify != "" {
			m.depth.autoVerify = msg.autoVerify
		}
		if msg.goalMaxIters > 0 {
			m.depth.goalMaxIters = msg.goalMaxIters
		}
		if msg.loopMaxIters > 0 {
			m.depth.loopMaxIters = msg.loopMaxIters
		}
		if msg.thinkingDisplay != "" && m.depth.thinkingDisplay == "" {
			m.depth.thinkingDisplay = msg.thinkingDisplay
		}
		m.invalidateAllCards()
	}
}

func (m *Model) welcomeLauncherVisible() bool {
	if m == nil || len(m.items) > 0 || m.turnActive || len(m.permissions) > 0 || !m.composer.Empty() || len(m.composer.Attachments) > 0 || m.hasOverlayFocus() {
		return false
	}
	return true
}

func (m *Model) welcomeRows(ctx pane.Context) []welcomeRow {
	var rows []welcomeRow
	if m.welcomeChecked {
		for _, t := range m.welcomeTools {
			hint := ""
			if !t.hooked {
				hint = "setup hook"
			} else if t.path != "" && !strings.EqualFold(t.label, t.id) {
				hint = t.id
			}
			rows = append(rows, welcomeRow{
				id:     t.id,
				label:  t.label,
				hint:   hint,
				hooked: t.hooked,
			})
		}
	} else if m.cfgAdvPort() == nil {
		for _, c := range detectInstalledCLIs() {
			hint := ""
			if !strings.EqualFold(c.label, c.id) {
				hint = c.id
			}
			rows = append(rows, welcomeRow{
				id:     c.id,
				label:  c.label,
				hint:   hint,
				hooked: false,
			})
		}
	}

	nativeHint := strings.TrimSpace(m.model)
	needsModel := nativeHint == ""
	if needsModel {
		nativeHint = "Choose model"
	}
	rows = append(rows,
		welcomeRow{id: "native", label: "dodo", hint: nativeHint, accentHint: needsModel},
		welcomeRow{id: "shell", label: "Terminal", hint: "Shell"},
		welcomeRow{id: "workspace", label: "New workspace", hint: "^B W"},
		welcomeRow{id: "resume", label: "Resume a conversation", hint: "/resume"},
	)

	for _, ws := range ctx.RecentWorkspaces {
		if ws.ID <= 0 || ws.ID == m.workspaceID {
			continue
		}
		title := strings.TrimSpace(ws.Title)
		if title == "" {
			title = ws.Ref
		}
		if title == "" {
			continue
		}
		rows = append(rows, welcomeRow{
			id:    "ws-" + strconv.Itoa(ws.ID),
			label: "Recent  " + title,
			wsID:  ws.ID,
		})
	}
	return rows
}

func (m *Model) handleWelcomeKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if !m.welcomeLauncherVisible() || !m.composerFocused || m.atPopup.open || m.slashPopup.open {
		m.welcomeChoice = ""
		return nil, false
	}
	if name == "up" && m.welcomeChoice == "" {
		m.ensureHistoryLoaded()
		if len(m.composer.HistoryEntries()) > 0 {
			return nil, false
		}
	}
	if name != "up" && name != "down" && name != "enter" {
		m.welcomeChoice = ""
		return nil, false
	}
	rows := m.welcomeRows(ctx)
	if len(rows) == 0 {
		m.welcomeChoice = ""
		return nil, false
	}
	idx := -1
	for i, r := range rows {
		if r.id == m.welcomeChoice {
			idx = i
			break
		}
	}
	if name == "enter" {
		if idx < 0 {
			return nil, false
		}
		chosen := rows[idx]
		m.welcomeChoice = ""
		return m.activateWelcomeRow(chosen, ctx), true
	}
	if name == "up" {
		if idx <= 0 {
			idx = len(rows)
		}
		idx--
	} else {
		idx = (idx + 1) % len(rows)
	}
	m.welcomeChoice = rows[idx].id
	return nil, true
}

func (m *Model) activateWelcomeChoice(id string, ctx pane.Context) runtime.Cmd {
	for _, r := range m.welcomeRows(ctx) {
		if r.id == id {
			m.welcomeChoice = ""
			return m.activateWelcomeRow(r, ctx)
		}
	}
	return nil
}

func (m *Model) activateWelcomeRow(row welcomeRow, ctx pane.Context) runtime.Cmd {
	if row.wsID > 0 {
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "switch_workspace", WorkspaceID: row.wsID})
		}
		return nil
	}
	switch row.id {
	case "native":
		m.composerFocused = true
		m.composer.Focused = true
		if strings.TrimSpace(m.model) == "" {
			ax, ay := m.anchorForDropdown(dropdownModel)
			return m.openModelDropdown(ax, ay, false)
		}
		return nil
	case "shell":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "new_tab", Target: "terminal"})
		} else {
			m.setNotice("Use ^B c to open a Terminal tab", kit.ToneInfo, ctx)
		}
		return nil
	case "workspace":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "new_workspace"})
		} else {
			m.setNotice("Use ^B W to create a workspace", kit.ToneInfo, ctx)
		}
		return nil
	case "resume":
		m.openResumePicker()
		return m.listAgentSessionsCmd()
	default:
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "launch_cli", Target: row.id, Title: row.label})
			return nil
		}
		m.setNotice("CLI launcher unavailable for "+row.label, kit.ToneWarning, ctx)
		return nil
	}
}

func (m *Model) renderWelcome(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if rect.H < 3 || rect.W < 14 {
		return
	}
	title := "◆ Ready to collaborate"
	if !m.welcomeLauncherVisible() {
		lines := []struct {
			text  string
			style tcell.Style
		}{
			{title, th.AccentStyle()},
			{"Ask anything · @path to attach files · /commands to control session", th.SecondaryStyle()},
		}
		startY := rect.Y + max(0, (rect.H-len(lines))/2)
		for i, ln := range lines {
			y := startY + i
			if y >= rect.Y+rect.H {
				break
			}
			w := render.MeasureWidth(ln.text)
			x := rect.X + max(0, (rect.W-w)/2)
			c.DrawTextEllipsis(x, y, rect.W-(x-rect.X), ln.text, ln.style)
		}
		return
	}

	rows := m.welcomeRows(ctx)
	w := min(44, rect.W-2)
	x := rect.X + max(0, (rect.W-w)/2)
	totalNeeded := len(rows) + 4
	y := rect.Y + max(0, (rect.H-totalNeeded)/2)
	if y >= rect.Y+rect.H {
		y = rect.Y
	}

	// Title stays unhit-wrapped so plain mouse drag/double/triple-click selection works natively.
	c.DrawTextEllipsis(x, y, max(1, w-7), title, th.AccentStyle().Bold(true))
	if w >= 33 && ctx.HostAction != nil {
		hint := "^B :"
		hw := render.MeasureWidth(hint)
		hx := x + w - hw - 1
		if hx > x+render.MeasureWidth(title)+1 {
			hRect := layout.Rect{X: hx, Y: y, W: hw, H: 1}
			hSt := th.MutedStyle()
			if ctx.HasHover && hRect.Contains(ctx.HoverX, ctx.HoverY) {
				hSt = th.AccentStyle()
			}
			c.DrawText(hx, y, hw, hint, hSt)
			if hits != nil {
				hits.Add(render.HitTarget{
					Rect:   hRect,
					Kind:   render.HitButton,
					ID:     "agent:welcome:palette",
					Data:   welcomePaletteHit{},
					ZIndex: 6,
				})
			}
		}
	}
	y += 2

	availRows := max(0, rect.Y+rect.H-y-1)
	n := min(len(rows), availRows)
	if n == 0 {
		return
	}
	first := 0
	for i, r := range rows {
		if r.id == m.welcomeChoice {
			first = max(0, i-n+1)
			break
		}
	}

	for _, r := range rows[first : first+n] {
		line := layout.Rect{X: x, Y: y, W: w, H: 1}
		selected := r.id == m.welcomeChoice
		hovered := ctx.HasHover && line.Contains(ctx.HoverX, ctx.HoverY)
		st := th.BaseStyle()
		rowBG := th.Surface0
		if selected {
			rowBG = th.SurfaceAccent
			st = th.SelectionStyle().Bold(true)
			c.Fill(line, ' ', st)
			c.DrawText(x, y, 1, ">", tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		} else if hovered {
			rowBG = th.Surface1
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
			c.Fill(line, ' ', st)
			c.DrawText(x, y, 1, ">", tcell.StyleDefault.Foreground(th.Accent).Background(rowBG))
		}

		labelW := max(1, w-3)
		hintText := strings.TrimSpace(r.hint)
		lblMeas := render.MeasureWidth(r.label)
		if hintText != "" {
			if free := w - lblMeas - 5; free >= 6 {
				hw := min(free, render.MeasureWidth(hintText))
				hintSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
				if r.accentHint {
					hintSt = tcell.StyleDefault.Foreground(th.Warning).Background(rowBG).Bold(true)
				} else if selected {
					hintSt = tcell.StyleDefault.Foreground(th.Accent).Background(rowBG)
				}
				c.DrawTextEllipsis(x+w-hw-1, y, hw, hintText, hintSt)
				labelW = max(1, w-hw-4)
			}
		}
		c.DrawTextEllipsis(x+2, y, labelW, r.label, st)

		if hits != nil {
			hits.Add(render.HitTarget{
				Rect:   line,
				Kind:   render.HitButton,
				ID:     "agent:welcome:row:" + r.id,
				Data:   welcomeRowHit{id: r.id},
				ZIndex: 6,
			})
		}
		y++
	}

	if y+1 < rect.Y+rect.H {
		hint := "↑↓ Select   Enter Open"
		if ctx.ASCII {
			hint = "Up/Down Select   Enter Open"
		}
		if w >= 36 {
			hint += "   Type to chat"
		}
		c.DrawTextEllipsis(x, y+1, w, hint, th.MutedStyle())
	}
}
