package agent

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	uirt "dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) applyRemoteModelSelection(ctx pane.Context) uirt.Cmd {
	rp := m.cfgOverlay.remote
	if rp == nil {
		return nil
	}
	var checkedIDs []string
	var checkedMods []appport.RemoteModelInfo
	var removeIDs []string
	toAdd, toRemove, kept := rp.syncCounts()
	for _, mod := range rp.models {
		key := normModelID(mod.ID)
		if rp.checked[key] {
			checkedIDs = append(checkedIDs, mod.ID)
			checkedMods = append(checkedMods, mod)
		} else if !rp.forFormDraft && rp.existing != nil && rp.existing[key] {
			removeIDs = append(removeIDs, mod.ID)
		}
	}
	pid := rp.providerID
	forDraft := rp.forFormDraft
	draftReq := rp.draftReq
	m.cfgOverlay.remote = nil

	if forDraft && m.cfgOverlay.form != nil && m.cfgOverlay.formKind == agentCfgFormProvider {
		if len(checkedIDs) == 0 {
			m.cfgOverlay.draftModels = draftSelection{}
			m.cfgOverlay.form.SetFieldValue("models", "")
			m.cfgOverlay.form.SetStatus("Cleared selected models", kit.ToneInfo)
			return nil
		}
		m.cfgOverlay.draftModels = selectDraftModels(draftReq, checkedMods)
		m.cfgOverlay.form.SetFieldValue("models", strings.Join(checkedIDs, ", "))
		m.cfgOverlay.form.SetStatus(fmt.Sprintf("✓ Selected %d model(s) with limits — Save to apply", len(checkedMods)), kit.ToneSuccess)
		return nil
	}
	if len(checkedIDs) == 0 && len(removeIDs) == 0 {
		m.setAgentCfgStatus("No models selected", kit.ToneInfo)
		m.setNotice("No models selected", kit.ToneInfo, ctx)
		return nil
	}
	var summaryParts []string
	if toAdd > 0 {
		summaryParts = append(summaryParts, fmt.Sprintf("+%d added", toAdd))
	}
	if toRemove > 0 {
		summaryParts = append(summaryParts, fmt.Sprintf("-%d removed", toRemove))
	}
	opLabel := "models"
	if len(summaryParts) > 0 {
		opLabel = fmt.Sprintf("%s (%s)", pid, strings.Join(summaryParts, ", "))
	} else if kept > 0 {
		opLabel = fmt.Sprintf("%s (%d synced)", pid, kept)
	}
	m.cfgOverlay.loading = true
	m.cfgOverlay.loadingText = "Updating models for " + pid + "…"
	return m.upsertAgentProviderCmd(opLabel, appport.ProviderUpsertRequest{
		ID:             pid,
		ModelIDs:       checkedIDs,
		Models:         checkedMods,
		RemoveModelIDs: removeIDs,
		MergeOnly:      true,
	})
}

func (m *Model) refreshRemoteModelsCmd(ctx pane.Context) uirt.Cmd {
	rp := m.cfgOverlay.remote
	if rp == nil {
		return nil
	}
	adv := m.cfgAdvPort()
	if adv == nil {
		return nil
	}
	req := appport.FetchModelsRequest{
		ProviderID:           rp.providerID,
		Draft:                rp.draftReq,
		ForceRefreshMetadata: true,
	}
	forDraft := rp.forFormDraft
	draftCopy := rp.draftReq
	m.cfgOverlay.remoteFetchSeq++
	seq := m.cfgOverlay.remoteFetchSeq
	m.cfgOverlay.loading = true
	m.cfgOverlay.loadingText = "Refreshing /models + metadata for " + rp.providerID + "…"
	m.setNotice("Refreshing /models + metadata for "+rp.providerID+"…", kit.ToneInfo, ctx)
	return func(c context.Context) uirt.Msg {
		res, err := adv.FetchProviderModelsWithOptions(ensureCtx(c), req)
		return agentCfgRemoteModelsMsg{seq: seq, refresh: rp, res: res, err: err, forFormDraft: forDraft, draftReq: draftCopy}
	}
}

func (m *Model) toggleAllFilteredRemoteModels() {
	rp := m.cfgOverlay.remote
	if rp == nil {
		return
	}
	filtered := m.filteredRemoteModels(rp)
	allOn := len(filtered) > 0
	for _, mod := range filtered {
		if !rp.checked[normModelID(mod.ID)] {
			allOn = false
			break
		}
	}
	for _, mod := range filtered {
		rp.checked[normModelID(mod.ID)] = !allOn
	}
}

func (m *Model) handleRemoteModelPickerKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	rp := m.cfgOverlay.remote
	if rp == nil {
		return nil
	}
	filtered := m.filteredRemoteModels(rp)
	name := kit.NormalizeKey(ev)
	switch name {
	case "escape":
		if rp.filter != nil && rp.filter.Value() != "" {
			rp.filter.SetValue("")
			rp.selected = 0
			rp.scroll = 0
			return nil
		}
		m.cfgOverlay.remote = nil
		return nil
	case "up", "ctrl+p", "ctrl+k":
		if rp.selected > 0 {
			rp.selected--
		}
		return nil
	case "down", "ctrl+n", "ctrl+j":
		if rp.selected+1 < len(filtered) {
			rp.selected++
		}
		return nil
	case "pageup":
		step := max(1, rp.lastListH-1)
		rp.selected = max(0, rp.selected-step)
		return nil
	case "pagedown":
		step := max(1, rp.lastListH-1)
		if len(filtered) > 0 {
			rp.selected = min(len(filtered)-1, rp.selected+step)
		}
		return nil
	case "space":
		if rp.selected >= 0 && rp.selected < len(filtered) {
			key := normModelID(filtered[rp.selected].ID)
			rp.checked[key] = !rp.checked[key]
		}
		return nil
	case "ctrl+a":
		m.toggleAllFilteredRemoteModels()
		return nil
	case "tab":
		rp.onlyNew = !rp.onlyNew
		rp.selected = 0
		rp.scroll = 0
		return nil
	case "ctrl+r":
		return m.refreshRemoteModelsCmd(ctx)
	case "enter":
		return m.applyRemoteModelSelection(ctx)
	default:
		if rp.filter == nil {
			rp.filter = newRemoteModelFilterInput()
		}
		if _, changed := rp.filter.HandleKey(ev, name); changed {
			rp.selected = 0
			rp.scroll = 0
		}
	}
	return nil
}

func (m *Model) handleRemoteModelPickerMouse(ev *tcell.EventMouse, primaryPressed bool, ctx pane.Context) uirt.Cmd {
	rp := m.cfgOverlay.remote
	if rp == nil {
		return nil
	}
	filtered := m.filteredRemoteModels(rp)
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		if rp.selected > 0 {
			rp.selected--
		}
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		if rp.selected+1 < len(filtered) {
			rp.selected++
		}
		return nil
	}
	x, y := ev.Position()
	if btns == tcell.ButtonNone {
		rp.hoverID = ""
		rp.hoverRow = -1
		if m.lastHits != nil {
			if target, ok := m.lastHits.Hit(x, y); ok {
				rp.hoverID = target.ID
				if d, ok := target.Data.(remoteModelRowHit); ok {
					rp.hoverRow = d.index
				}
			}
		}
		return nil
	}
	if !primaryPressed || m.lastHits == nil {
		return nil
	}
	if target, ok := m.lastHits.Hit(x, y); ok {
		switch d := target.Data.(type) {
		case agentCfgBackHit:
			m.cfgOverlay.remote = nil
			return nil
		case remoteModelRowHit:
			if d.index >= 0 && d.index < len(filtered) {
				rp.selected = d.index
				key := normModelID(filtered[d.index].ID)
				rp.checked[key] = !rp.checked[key]
			}
			return nil
		case remoteModelActionHit:
			switch d.action {
			case "apply":
				return m.applyRemoteModelSelection(ctx)
			case "only_new":
				rp.onlyNew = !rp.onlyNew
				rp.selected = 0
				rp.scroll = 0
				return nil
			case "refresh":
				return m.refreshRemoteModelsCmd(ctx)
			case "toggle_all":
				m.toggleAllFilteredRemoteModels()
				return nil
			case "back":
				m.cfgOverlay.remote = nil
				return nil
			}
		}
	}
	if m.cfgOverlay.modal != nil && m.cfgOverlay.modal.HandleMouse(ev, m.lastHits) {
		m.cfgOverlay.remote = nil
	}
	return nil
}

func (m *Model) renderRemoteModelPickerInRect(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	rp := m.cfgOverlay.remote
	if rp == nil {
		return
	}
	filtered := m.filteredRemoteModels(rp)
	toAdd, toRemove, kept := rp.syncCounts()
	checkedTotal := rp.checkedCount()

	applyLabel := "✓ Sync"
	if rp.forFormDraft {
		applyLabel = fmt.Sprintf("✓ Use %d", checkedTotal)
	} else {
		switch {
		case toAdd > 0 && toRemove > 0:
			applyLabel = fmt.Sprintf("✓ Apply +%d/-%d", toAdd, toRemove)
		case toAdd > 0:
			applyLabel = fmt.Sprintf("✓ Add +%d", toAdd)
		case toRemove > 0:
			applyLabel = fmt.Sprintf("✓ Remove -%d", toRemove)
		}
	}

	crumbs := []string{m.cfgTabLabel(m.cfgOverlay.tab), "Select Models · " + rp.providerID}
	if rp.forFormDraft && m.cfgOverlay.form != nil {
		crumbs = []string{"Providers", "Provider Form", "Select Models · " + rp.providerID}
	}
	rightBtns := []cfgBtnItem{
		{id: "agent:remote:act:only_new", label: "New Only", tone: kit.ToneInfo, active: rp.onlyNew, data: remoteModelActionHit{action: "only_new"}},
		{id: "agent:remote:act:refresh", label: "↻ Refresh", tone: kit.ToneNeutral, data: remoteModelActionHit{action: "refresh"}},
		{id: "agent:remote:act:apply", label: applyLabel, tone: kit.ToneAccent, primary: true, data: remoteModelActionHit{action: "apply"}},
	}
	area := m.renderAgentCfgBreadcrumb(body, hm, rect, bodyZ, th, rp.hoverID, crumbs, rightBtns)
	if area.W <= 0 || area.H <= 0 {
		return
	}

	bg := th.PopupBG()
	y := area.Y
	bottomY := area.Y + area.H

	if area.H >= 3 {
		filterRect := layout.Rect{X: area.X, Y: y, W: area.W, H: 1}
		body.Fill(filterRect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2))
		fx := area.X + 2
		avail := max(1, area.W-3)

		var metaParts []string
		if rp.onlyNew {
			metaParts = append(metaParts, "NEW ONLY")
		}
		metaParts = append(metaParts, fmt.Sprintf("%d/%d", len(filtered), len(rp.models)))
		if rp.forFormDraft {
			metaParts = append(metaParts, fmt.Sprintf("%d sel", checkedTotal))
		} else {
			var delta []string
			if toAdd > 0 {
				delta = append(delta, fmt.Sprintf("+%d add", toAdd))
			}
			if toRemove > 0 {
				delta = append(delta, fmt.Sprintf("-%d rem", toRemove))
			}
			if len(delta) > 0 {
				metaParts = append(metaParts, strings.Join(delta, " "))
			} else if kept > 0 {
				metaParts = append(metaParts, fmt.Sprintf("%d added", kept))
			}
		}
		if rp.latencyMs > 0 {
			metaParts = append(metaParts, fmt.Sprintf("%dms", rp.latencyMs))
		}
		if rp.enrichedFrom != "" {
			metaParts = append(metaParts, rp.enrichedFrom)
		}
		metaStr := strings.Join(metaParts, " · ")
		metaW := render.MeasureWidth(metaStr)
		if metaW+18 < avail {
			body.DrawText(area.X+area.W-1-metaW, y, metaW, metaStr, tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface2))
			avail -= metaW + 2
		}

		lbl := "Filter: "
		body.DrawText(fx, y, len(lbl), lbl, tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface2).Bold(true))
		fx += len(lbl)
		avail = max(1, avail-len(lbl))
		q := ""
		if rp.filter != nil {
			q = rp.filter.Value()
		}
		if q == "" {
			body.DrawTextEllipsis(fx, y, avail, "Type to filter models by ID or name…", tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface2))
			body.SetIMEAnchor(fx, y)
		} else {
			curOff := render.MeasureWidth(q)
			if rp.filter != nil {
				rs := rp.filter.Runes()
				cur := max(0, min(rp.filter.Cursor(), len(rs)))
				curOff = render.MeasureWidth(string(rs[:cur]))
			}
			body.DrawTextEllipsis(fx, y, avail, q, tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2))
			body.SetIMEAnchor(fx+min(curOff, avail-1), y)
		}
		y++
		body.DrawHLine(area.X, y, area.W, '─', th.RuleStyle())
		y++
	}
	if y >= bottomY {
		return
	}

	inspectorH := 0
	if bottomY-y >= 7 && len(filtered) > 0 {
		inspectorH = 2
	}
	showColHeader := bottomY-y-inspectorH >= 4 && len(filtered) > 0
	listTopY := y
	if showColHeader {
		listTopY++
	}
	listH := max(1, bottomY-inspectorH-listTopY)
	rp.lastListH = listH

	if len(filtered) == 0 {
		emptyMsg := "No matching remote models"
		if rp.onlyNew {
			emptyMsg = "All remote models are already added (press Tab to show all)"
		}
		body.DrawTextEllipsis(area.X+2, y, max(1, area.W-4), emptyMsg, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}

	if rp.selected >= len(filtered) {
		rp.selected = len(filtered) - 1
	}
	if rp.selected < 0 {
		rp.selected = 0
	}
	if rp.selected < rp.scroll {
		rp.scroll = rp.selected
	}
	if rp.selected >= rp.scroll+listH {
		rp.scroll = rp.selected - listH + 1
	}
	rp.scroll = max(0, min(rp.scroll, max(0, len(filtered)-listH)))

	hasScroll := len(filtered) > listH && area.W > 4
	contentW := area.W
	if hasScroll {
		contentW--
	}

	const (
		statusW = 7
		ctxW    = 6
		outW    = 6
		thinkW  = 2
		priceW  = 11
	)
	colRight := area.X + contentW - 1
	priceX, thinkX, outX, ctxX, statusX := -1, -1, -1, -1, -1
	if contentW >= 92 {
		priceX = colRight - priceW
		colRight = priceX - 2
	}
	if contentW >= 68 {
		thinkX = colRight - thinkW
		colRight = thinkX - 1
	}
	if contentW >= 78 {
		outX = colRight - outW
		colRight = outX - 2
	}
	if contentW >= 60 {
		ctxX = colRight - ctxW
		colRight = ctxX - 2
	}
	if contentW >= 46 {
		statusX = colRight - statusW
		colRight = statusX - 2
	}
	modelX := area.X + 6
	modelW := max(1, colRight-modelX)

	if showColHeader {
		hdrSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg).Bold(true)
		body.Fill(layout.Rect{X: area.X, Y: y, W: contentW, H: 1}, ' ', hdrSt)
		body.DrawTextEllipsis(modelX, y, modelW, "MODEL", hdrSt)
		if statusX >= 0 {
			drawRightAligned(body, statusX, y, statusW, "STATUS", hdrSt)
		}
		if ctxX >= 0 {
			drawRightAligned(body, ctxX, y, ctxW, "CTX", hdrSt)
		}
		if outX >= 0 {
			drawRightAligned(body, outX, y, outW, "OUT", hdrSt)
		}
		if thinkX >= 0 {
			body.DrawText(thinkX, y, thinkW, "⚡", hdrSt)
		}
		if priceX >= 0 {
			drawRightAligned(body, priceX, y, priceW, "PRICE", hdrSt)
		}
	}

	q := ""
	if rp.filter != nil {
		q = strings.TrimSpace(rp.filter.Value())
	}

	for vi := 0; vi < listH && rp.scroll+vi < len(filtered); vi++ {
		idx := rp.scroll + vi
		mod := filtered[idx]
		ry := listTopY + vi
		rowRect := layout.Rect{X: area.X, Y: ry, W: contentW, H: 1}
		sel := idx == rp.selected
		hov := !sel && idx == rp.hoverRow
		rowBG := bg
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
		if sel {
			rowBG = th.SurfaceAccent
			st = th.SelectionStyle()
		} else if hov {
			rowBG = th.Surface2
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
		}
		body.Fill(rowRect, ' ', st)
		if sel {
			body.SetCell(area.X, ry, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		}

		key := normModelID(mod.ID)
		isExisting := rp.existing != nil && rp.existing[key]
		isChecked := rp.checked[key]
		mark, markSt, statusLbl, statusSt := remoteModelMarkAndStatus(isChecked, isExisting, rp.forFormDraft, rowBG, th)
		body.DrawText(area.X+2, ry, 3, mark, markSt)

		hlSt := tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true)
		used := drawFuzzyOrPlain(body, modelX, ry, modelW, mod.ID, q, st.Bold(sel), hlSt)
		if mod.Name != "" && !strings.EqualFold(mod.Name, mod.ID) && modelW-used > 5 {
			mutedSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
			sepW := body.DrawText(modelX+used, ry, modelW-used, " · ", mutedSt)
			if remW := modelW - used - sepW; remW > 1 {
				drawFuzzyOrPlain(body, modelX+used+sepW, ry, remW, mod.Name, q, mutedSt, hlSt)
			}
		}

		mutedColSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG)
		dimColSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
		if statusX >= 0 && statusLbl != "" {
			drawRightAligned(body, statusX, ry, statusW, statusLbl, statusSt)
		}
		if ctxX >= 0 {
			drawOptionalRightCol(body, ctxX, ry, ctxW, formatModelLimitCompact(mod.ContextWindow), mutedColSt, dimColSt)
		}
		if outX >= 0 {
			drawOptionalRightCol(body, outX, ry, outW, formatModelLimitCompact(mod.MaxOutputTokens), mutedColSt, dimColSt)
		}
		if thinkX >= 0 && mod.SupportsThinking != nil && *mod.SupportsThinking {
			body.DrawText(thinkX, ry, thinkW, "⚡", tcell.StyleDefault.Foreground(th.Warning).Background(rowBG))
		}
		if priceX >= 0 {
			priceTxt := ""
			if mod.InputPricePerMTok > 0 || mod.OutputPricePerMTok > 0 {
				priceTxt = fmt.Sprintf("%s/%s", nonEmpty(formatPriceShort(mod.InputPricePerMTok), "$0"), nonEmpty(formatPriceShort(mod.OutputPricePerMTok), "$0"))
			}
			drawOptionalRightCol(body, priceX, ry, priceW, priceTxt, mutedColSt, dimColSt)
		}

		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("agent:remote:row:%d", idx),
				Index:  idx,
				Data:   remoteModelRowHit{index: idx},
				ZIndex: bodyZ + 1,
			})
		}
	}

	if hasScroll {
		sbRect := layout.Rect{X: area.X + area.W - 1, Y: listTopY, W: 1, H: listH}
		body.DrawScrollbar(sbRect, len(filtered), listH, rp.scroll,
			tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg),
			tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		)
	}

	if inspectorH == 2 && rp.selected >= 0 && rp.selected < len(filtered) {
		iy := listTopY + listH
		body.DrawHLine(area.X, iy, area.W, '─', th.RuleStyle())
		body.Fill(layout.Rect{X: area.X, Y: iy + 1, W: area.W, H: 1}, ' ', tcell.StyleDefault.Background(bg))
		body.DrawTextEllipsis(area.X+2, iy+1, max(1, area.W-3), formatRemoteModelInspector(filtered[rp.selected]), tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg))
	}
}

func remoteModelMarkAndStatus(isChecked, isExisting, forDraft bool, rowBG tcell.Color, th theme.Theme) (string, tcell.Style, string, tcell.Style) {
	mark := "[ ]"
	markSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
	statusLbl := ""
	statusSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
	switch {
	case isChecked && !isExisting:
		if forDraft {
			mark = "[✓]"
		} else {
			mark = "[+]"
		}
		markSt = tcell.StyleDefault.Foreground(th.Success).Background(rowBG).Bold(true)
		statusLbl = "+add"
		statusSt = tcell.StyleDefault.Foreground(th.Success).Background(rowBG).Bold(true)
	case !isChecked && isExisting && !forDraft:
		mark = "[×]"
		markSt = tcell.StyleDefault.Foreground(th.Error).Background(rowBG).Bold(true)
		statusLbl = "remove"
		statusSt = tcell.StyleDefault.Foreground(th.Error).Background(rowBG).Bold(true)
	case isChecked && isExisting:
		mark = "[✓]"
		markSt = tcell.StyleDefault.Foreground(th.Success).Background(rowBG)
		statusLbl = "added"
		statusSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
	}
	return mark, markSt, statusLbl, statusSt
}

func drawFuzzyOrPlain(body *render.Canvas, x, y, w int, text, q string, baseSt, hlSt tcell.Style) int {
	if q != "" {
		if _, indices, matched := kit.FuzzyMatch(q, text, false); matched {
			return kit.DrawFuzzyHighlightedText(body, x, y, w, text, indices, baseSt, hlSt)
		}
	}
	return body.DrawTextEllipsis(x, y, w, text, baseSt)
}

func drawOptionalRightCol(c *render.Canvas, x, y, w int, text string, valSt, dimSt tcell.Style) {
	if text == "" {
		drawRightAligned(c, x, y, w, "—", dimSt)
		return
	}
	drawRightAligned(c, x, y, w, text, valSt)
}

func drawRightAligned(c *render.Canvas, x, y, w int, text string, st tcell.Style) {
	if w <= 0 || text == "" {
		return
	}
	tw := render.MeasureWidth(text)
	if tw >= w {
		c.DrawTextEllipsis(x, y, w, text, st)
		return
	}
	c.DrawText(x+(w-tw), y, tw, text, st)
}

func formatRemoteModelInspector(mod appport.RemoteModelInfo) string {
	var parts []string
	head := mod.ID
	if mod.Name != "" && !strings.EqualFold(mod.Name, mod.ID) {
		head += " (" + mod.Name + ")"
	}
	parts = append(parts, head)
	if mod.ContextWindow > 0 {
		parts = append(parts, fmt.Sprintf("Context %s", formatModelLimitCompact(mod.ContextWindow)))
	}
	if mod.MaxInputTokens > 0 && mod.MaxInputTokens != mod.ContextWindow {
		parts = append(parts, fmt.Sprintf("Max In %s", formatModelLimitCompact(mod.MaxInputTokens)))
	}
	if mod.MaxOutputTokens > 0 {
		parts = append(parts, fmt.Sprintf("Max Out %s", formatModelLimitCompact(mod.MaxOutputTokens)))
	}
	if mod.SupportsThinking != nil && *mod.SupportsThinking {
		parts = append(parts, "Thinking ⚡")
	}
	if mod.InputPricePerMTok > 0 || mod.OutputPricePerMTok > 0 {
		parts = append(parts, fmt.Sprintf("%s/%s per MTok", nonEmpty(formatPriceShort(mod.InputPricePerMTok), "$0"), nonEmpty(formatPriceShort(mod.OutputPricePerMTok), "$0")))
	}
	if mod.MetadataSource != "" {
		parts = append(parts, mod.MetadataSource)
	}
	return strings.Join(parts, " · ")
}
