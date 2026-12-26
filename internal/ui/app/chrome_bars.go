package app

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) renderChromeHairlines(c *render.Canvas, bounds layout.Rect) {
	if m.topRuleY < 0 && m.botRuleY < 0 {
		return
	}
	ruleSt := m.theme.RuleStyle()
	if m.topRuleY >= 0 {
		c.DrawHLine(bounds.X, m.topRuleY, bounds.W, '─', ruleSt)
		if m.sidebarEdgeRect.W > 0 {
			c.SetCell(m.sidebarEdgeRect.X, m.topRuleY, '┬', ruleSt)
		}
	}
	if m.botRuleY >= 0 {
		c.DrawHLine(bounds.X, m.botRuleY, bounds.W, '─', ruleSt)
		if m.sidebarEdgeRect.W > 0 {
			c.SetCell(m.sidebarEdgeRect.X, m.botRuleY, '┴', ruleSt)
		}
	}
	for _, div := range m.splitView.LastLayout().Dividers {
		if div.Axis != layout.SplitHorizontal {
			continue
		}
		if m.topRuleY >= 0 && div.Rect.Y == m.mainRect.Y {
			c.SetCell(div.Rect.X, m.topRuleY, '┬', ruleSt)
		}
		if m.botRuleY >= 0 && div.Rect.Y+div.Rect.H == m.mainRect.Y+m.mainRect.H {
			c.SetCell(div.Rect.X, m.botRuleY, '┴', ruleSt)
		}
	}
}

func (m *WorkbenchModel) renderFloatingPopup(c *render.Canvas, hm *render.HitMap, area layout.Rect) {
	m.floatingBoxRect = layout.Rect{}
	m.floatingRect = layout.Rect{}
	ws := m.store.ActiveWorkspace()
	if ws == nil || ws.Floating == nil || !ws.Floating.Visible || area.W < 10 || area.H < 5 {
		return
	}
	f := ws.Floating
	w := f.Width
	if w <= 0 {
		w = area.W * 80 / 100
	}
	h := f.Height
	if h <= 0 {
		h = area.H * 75 / 100
	}
	w = min(max(24, w), area.W-2)
	h = min(max(6, h), area.H-2)
	boxRect := clampRect(layout.Rect{
		X: area.X + (area.W-w)/2,
		Y: area.Y + (area.H-h)/2,
		W: w,
		H: h,
	}, area)
	m.floatingBoxRect = boxRect

	th := m.theme
	bg := th.PopupBG()
	const popupZ = 80
	if hm != nil {
		// Full-screen backdrop prevents clicks/wheels outside popup from bleeding through.
		hm.Add(render.HitTarget{
			Rect:   c.Bounds(),
			Kind:   render.HitBackdrop,
			ID:     "popup:backdrop",
			ZIndex: popupZ - 1,
		})
		hm.Add(render.HitTarget{
			Rect:   boxRect,
			Kind:   render.HitModal,
			ID:     "popup:frame",
			ZIndex: popupZ,
		})
	}

	focused := m.store.FocusedPaneUID == f.PaneUID
	borderFG := th.BorderUnfocused
	if focused {
		borderFG = th.BorderFocused
	}
	borderSt := tcell.StyleDefault.Foreground(borderFG).Background(bg)
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	title := f.Title
	if title == "" {
		title = "Floating Popup"
	}
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:       render.BorderRounded,
		Focused:      focused,
		BorderStyle:  borderSt,
		FocusedStyle: borderSt,
		Fill:         true,
		FillStyle:    fillSt,
	})

	hy := boxRect.Y
	hx := boxRect.X + 2
	hEnd := boxRect.X + boxRect.W - 2
	if hEnd-3 > hx+4 {
		cx := hEnd - 3
		kit.DrawButton(c, hm, cx, hy, 3, kit.ButtonSpec{
			ID:      "popup:close",
			Label:   "×",
			Tone:    kit.ToneError,
			Hovered: m.hoverHitID == "popup:close",
			ZIndex:  popupZ + 5,
		}, th)
		hEnd = cx - 1
	}
	if hEnd > hx {
		hx += kit.DrawStatusChip(c, hx, hy, hEnd-hx, "❏ POPUP ·", title, kit.ToneInfo, th)
	}
	if boxRect.H >= 4 && boxRect.W >= 24 {
		hint := " Esc / ^B u close "
		hintW := render.MeasureWidth(hint)
		if boxRect.W > hintW+4 {
			c.DrawText(boxRect.X+boxRect.W-hintW-2, boxRect.Y+boxRect.H-1, hintW, hint, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		}
	}

	if inner.W <= 0 || inner.H <= 0 {
		return
	}
	m.floatingRect = inner
	m.paneRects[f.PaneUID] = inner
	m.paneSizes[f.PaneUID] = [2]int{inner.W, inner.H}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   inner,
			Kind:   render.HitPane,
			ID:     "popup:" + f.PaneUID,
			Data:   f.PaneUID,
			ZIndex: popupZ + 1,
		})
	}

	info := appport.PaneInfo{
		WorkspaceID:    ws.ID,
		WorkspaceTitle: ws.Title,
		PaneID:         f.PaneID,
		UID:            f.PaneUID,
		Kind:           f.Kind,
		Title:          title,
		Width:          inner.W,
		Height:         inner.H,
	}
	if pm := m.ensurePane(info); pm != nil {
		ctx := m.paneContextFor(info, inner.W, inner.H, focused, false, nil)
		ctx.MultiPane = false
		pm.View(c.Sub(inner), hm, ctx)
	}
}

func (m *WorkbenchModel) renderStatusBar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	prefixLbl := "^B PREFIX"
	if m.keys != nil {
		if pl := m.keys.pendingLabel(); pl != "" {
			prefixLbl = pl
		}
	}
	sb := &kit.StatusBar{
		ID:           "workbench:statusbar",
		PrefixActive: m.prefixArmed,
		PrefixLabel:  prefixLbl,
		HoverID:      m.hoverHitID,
		MinGap:       2,
		ZIndex:       10,
	}

	if m.prefixArmed {
		sb.Left = append(sb.Left, kit.StatusSegment{
			KeyHints: []kit.KeyHint{
				{Key: "v/%", Label: "Split→"},
				{Key: "s/\"", Label: "Split↓"},
				{Key: "c", Label: "Tab"},
				{Key: "z", Label: "Zoom"},
				{Key: "G", Label: "Lock"},
				{Key: ":", Label: "Palette"},
				{Key: "?", Label: "Help"},
				{Key: "Esc", Label: "Cancel"},
			},
		})
	} else {
		sb.Left = append(sb.Left, kit.StatusSegment{
			ID:          "status:menu",
			Text:        "Menu ▴",
			Interactive: true,
		})

		if m.termLocked {
			lockLbl := "LOCKED"
			if m.keys != nil && m.keys.lockChord != "" {
				lockLbl = "LOCKED · " + m.keys.lockChord
			}
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:lock",
				Badge:       lockLbl,
				Tone:        kit.ToneWarning,
				Interactive: true,
			})
		}

		if m.store.EffectiveZoomPaneUID() != "" {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:unzoom",
				Text:        "⤢ Zoomed",
				Tone:        kit.ToneWarning,
				Interactive: true,
			})
		}

		if tab := m.store.ActiveTab(); tab != nil && tab.SyncInput {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:sync_input",
				Text:        "⇄ SYNC",
				Tone:        kit.ToneWarning,
				Interactive: true,
			})
		}

		perms, _, done, reviews := m.globalLiveCounts()
		if perms > 0 {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:approvals",
				Text:        fmt.Sprintf("⚠ %d", perms),
				Tone:        kit.ToneWarning,
				Interactive: true,
			})
		}
		if done > 0 {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:done",
				Text:        fmt.Sprintf("✓ %d done", done),
				Tone:        kit.ToneSuccess,
				Interactive: true,
			})
		}
		if reviews > 0 {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:reviews",
				Text:        fmt.Sprintf("Δ%d", reviews),
				Tone:        kit.ToneNeutral,
				Interactive: true,
			})
		}
		if m.ops.inboxUnread > 0 {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:inbox",
				Text:        fmt.Sprintf("✉ %d", m.ops.inboxUnread),
				Tone:        kit.ToneInfo,
				Interactive: true,
			})
		}

		activeToasts := m.toasts.Active(m.now())
		if len(activeToasts) > 0 {
			latest := activeToasts[len(activeToasts)-1]
			txt := latest.Message
			if latest.Title != "" && txt != "" {
				txt = latest.Title + ": " + txt
			} else if latest.Title != "" {
				txt = latest.Title
			}
			icon := "·"
			tone := kit.ToneNeutral
			switch latest.Level {
			case kit.ToastSuccess:
				icon = "✓"
			case kit.ToastWarning:
				icon = "⚠"
				tone = kit.ToneWarning
			case kit.ToastError:
				icon = "✗"
				tone = kit.ToneError
			}
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:toast",
				Text:        icon + " " + txt,
				Tone:        tone,
				Interactive: true,
			})
		}
	}

	if ws := m.store.ActiveWorkspace(); ws != nil && ws.Branch != "" {
		sb.Right = append(sb.Right, kit.StatusSegment{
			ID:          "status:branch",
			Text:        "⎇ " + ws.Branch + " ▴",
			Tone:        kit.ToneNeutral,
			Interactive: true,
		})
	}

	sb.Render(c, hm, rect, th)
}

func (m *WorkbenchModel) workspaceLiveCounts(ws *appport.WorkspaceInfo) (perms, running, reviews int) {
	if ws != nil {
		reviews = ws.PendingReviews
	}
	for _, p := range m.store.Snapshot.Panes {
		if ws != nil && p.WorkspaceID != ws.ID {
			continue
		}
		if p.PendingPermissions > 0 {
			perms += p.PendingPermissions
		}
		if p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") {
			running++
		}
	}
	return perms, running, reviews
}

func (m *WorkbenchModel) themeIconGlyph() string {
	if m.opts.ASCII {
		switch m.themeName {
		case "light":
			return "L"
		case "dark":
			return "D"
		case "high-contrast":
			return "H"
		default:
			return "A"
		}
	}
	switch m.themeName {
	case "light":
		return "☀"
	case "dark":
		return "☾"
	case "high-contrast":
		return "◈"
	default:
		return "◐"
	}
}

func (m *WorkbenchModel) asciiGlyph(unicodeGlyph, asciiFallback string) string {
	if m.opts.ASCII {
		return asciiFallback
	}
	return unicodeGlyph
}

func (m *WorkbenchModel) connectionStatus() (icon, label string, tone kit.BadgeTone) {
	switch m.store.ConnState {
	case store.ConnConnected:
		return "", "", kit.ToneSuccess
	case store.ConnConnecting:
		return m.asciiGlyph("◐", "~"), "connecting", kit.ToneWarning
	case store.ConnReconnecting:
		if m.store.ReconnectAttempt > 1 {
			return m.asciiGlyph("◐", "~"), fmt.Sprintf("reconnecting (%d)", m.store.ReconnectAttempt), kit.ToneWarning
		}
		return m.asciiGlyph("◐", "~"), "reconnecting", kit.ToneWarning
	default:
		if m.store.HasSnapshot && m.store.LastError == nil {
			return "", "", kit.ToneSuccess
		}
		if !m.store.HasSnapshot && m.store.LastError == nil {
			return m.asciiGlyph("◐", "~"), "connecting", kit.ToneWarning
		}
		return m.asciiGlyph("✗", "x"), "offline", kit.ToneError
	}
}

func statusToneColor(tone string, th theme.Theme) tcell.Color {
	switch tone {
	case "success":
		return th.Success
	case "info":
		return th.Info
	case "warning":
		return th.Warning
	case "error":
		return th.Error
	default:
		return th.TextSecondary
	}
}

func (m *WorkbenchModel) paneGlyph(kind string) string {
	if m.opts.ASCII {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "agent":
			return "*"
		case "terminal":
			return ">"
		case "files":
			return "F"
		case "diff", "review":
			return "D"
		case "inbox":
			return "@"
		case "group":
			return "#"
		case "config", "settings":
			return "S"
		default:
			return "-"
		}
	}
	return paneKindGlyph(kind)
}

func paneKindGlyph(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "agent":
		return "◆"
	case "terminal":
		return "▸"
	case "files":
		return "▤"
	case "diff", "review":
		return "±"
	case "inbox":
		return "✉"
	case "group":
		return "#"
	case "config", "settings":
		return "⚙"
	default:
		return "▪"
	}
}

func normalizeThemeName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "dark":
		return "dark"
	case "light":
		return "light"
	case "high-contrast", "high_contrast", "highcontrast", "hc":
		return "high-contrast"
	case "", "auto":
		return "auto"
	default:
		return "dark"
	}
}

func (m *WorkbenchModel) setAndPersistTheme(name string) runtime.Cmd {
	m.setThemeName(name)
	label := m.themeName
	if m.themeName == "auto" {
		label = fmt.Sprintf("auto (%s)", m.theme.Name)
	}
	return runtime.Batch(
		m.persistThemeCmd(m.themeName),
		m.pushToast(kit.ToastInfo, "Theme", "Switched to "+label),
	)
}

func (m *WorkbenchModel) persistThemeCmd(mode string) runtime.Cmd {
	if m.opts.Client.Config == nil {
		return nil
	}
	port := m.opts.Client.Config
	val := mode
	return func(ctx context.Context) runtime.Msg {
		_, err := port.UpdateConfig(ctx, appport.ConfigUpdateRequest{
			ThemeMode: &val,
			Persist:   true,
		})
		return themePersistResultMsg{Err: err}
	}
}

func (m *WorkbenchModel) cycleTheme() runtime.Cmd {
	order := []string{"dark", "light", "high-contrast", "auto"}
	idx := 0
	for i, name := range order {
		if name == m.themeName {
			idx = (i + 1) % len(order)
			break
		}
	}
	return m.setAndPersistTheme(order[idx])
}
