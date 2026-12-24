package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/tui/md"
	"github.com/gdamore/tcell/v3"
)

// CancelFocused cancels the active turn on the focused Agent pane.
func (a *App) CancelFocused(ctx context.Context) error {
	if a.client.Agent == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		target = "agent"
	}
	if _, err := a.client.Agent.CancelAgent(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Cancel requested"
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// SubmitDraft sends the client's local draft text to the focused Agent pane
// and clears the draft on success.
func (a *App) SubmitDraft(ctx context.Context) error {
	a.mu.RLock()
	draft := strings.TrimSpace(a.view.DraftText)
	target := a.view.FocusedPaneUID
	turnActive := a.agent.TurnActive
	a.mu.RUnlock()
	if draft == "" {
		return nil
	}
	if a.client.Agent == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	if target == "" {
		target = "agent"
	}
	var err error
	if turnActive {
		_, err = a.client.Agent.QueuePrompt(ctx, target, draft, false)
	} else {
		err = a.client.Agent.SendPrompt(ctx, appport.PromptRequest{
			Target: target,
			Prompt: draft,
		})
	}
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.draftInput.Clear()
	a.view.DraftText = ""
	a.saveViewToFocusedPaneStateLocked()
	if turnActive {
		a.view.StatusNotice = "Steer prompt queued"
	} else {
		a.view.StatusNotice = "Prompt sent"
	}
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// CycleAgentMode cycles through auto -> plan -> ask -> bypass on the focused Agent pane.
func (a *App) CycleAgentMode(ctx context.Context) error {
	if a.client.Agent == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	cur := a.agent.Mode
	a.mu.RUnlock()
	if target == "" {
		target = "agent"
	}
	next := map[string]string{
		"auto":   "plan",
		"plan":   "ask",
		"ask":    "bypass",
		"bypass": "auto",
	}[cur]
	if next == "" {
		next = "auto"
	}
	res, err := a.client.Agent.SetAgentMode(ctx, target, next)
	if err != nil {
		a.setError(err)
		return err
	}
	if res.Mode != "" {
		next = res.Mode
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Mode: " + next
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// CompactFocused triggers conversation compaction on the focused Agent pane.
func (a *App) CompactFocused(ctx context.Context, focus string) (string, error) {
	if a.client.Agent == nil {
		return "", appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		target = "agent"
	}
	res, err := a.client.Agent.CompactAgent(ctx, target, focus)
	if err != nil {
		a.setError(err)
		return "", err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = res.Message
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res.Message, nil
}

// RewindFocused triggers conversation/checkpoint rewind on the focused Agent pane.
func (a *App) RewindFocused(ctx context.Context, checkpointID string) (string, error) {
	if a.client.Agent == nil {
		return "", appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		target = "agent"
	}
	res, err := a.client.Agent.RewindAgent(ctx, target, checkpointID)
	if err != nil {
		a.setError(err)
		return "", err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = res.Message
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res.Message, nil
}

// ClearFocusedAgent clears the focused Agent conversation.
func (a *App) ClearFocusedAgent(ctx context.Context) error {
	if a.client.Agent == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		target = "agent"
	}
	if _, err := a.client.Agent.ClearAgent(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.ScrollOffset = 0
	a.saveViewToFocusedPaneStateLocked()
	a.view.StatusNotice = "Conversation cleared"
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// ToggleLatestBlock expands or collapses the most recent thinking/tool block in the focused agent pane.
func (a *App) ToggleLatestBlock() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.ensurePaneStateLocked(a.view.FocusedPaneUID)
	for i := len(a.agent.Items) - 1; i >= 0; i-- {
		it := a.agent.Items[i]
		if it.Kind == "thinking" || it.Kind == "tool" {
			key := it.ID
			if key == "" {
				key = fmt.Sprintf("idx:%d", i)
			}
			st.ExpandedItems[key] = !st.ExpandedItems[key]
			return true
		}
	}
	return false
}

// ResolveTopPermission resolves the first pending permission on the focused
// agent pane using this client's ClientID for multi-client deduplication.
func (a *App) ResolveTopPermission(ctx context.Context, decision string) (appport.ApprovalResult, error) {
	if a.client.Approvals == nil {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeUnavailable, "approval port unavailable")
	}
	a.mu.RLock()
	clientID := a.view.ClientID
	target := a.view.FocusedPaneUID
	var permID string
	if len(a.agent.Permissions) > 0 {
		permID = a.agent.Permissions[0].ID
	}
	a.mu.RUnlock()
	if permID == "" {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeNotFound, "no pending permission")
	}

	res, err := a.client.Approvals.ResolvePermission(ctx, appport.ApprovalDecision{
		Target:       target,
		PermissionID: permID,
		Decision:     decision,
		ClientID:     clientID,
	})
	if err != nil {
		if appport.IsCode(err, appport.CodeAlreadyResolved) {
			a.mu.Lock()
			a.lastErr = ""
			a.view.StatusNotice = "Already resolved by " + res.ResolvedBy
			a.mu.Unlock()
			_ = a.RefreshFocused(ctx)
			return res, err
		}
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Permission " + decision
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

func (a *App) drawAgentInRect(r Rect, paneUID string, focused bool) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.RLock()
	ag := a.agent
	if paneUID != "" && a.agents != nil {
		if cached, ok := a.agents[paneUID]; ok {
			ag = cached
		}
	}
	st := a.paneStates[paneUID]
	scroll := a.view.ScrollOffset
	if st != nil && paneUID != a.view.FocusedPaneUID {
		scroll = st.ScrollOffset
	}
	var expanded map[string]bool
	if st != nil && len(st.ExpandedItems) > 0 {
		expanded = make(map[string]bool, len(st.ExpandedItems))
		for k, v := range st.ExpandedItems {
			expanded[k] = v
		}
	}
	mdr := a.mdRenderer
	a.mu.RUnlock()
	if mdr == nil {
		mdr = newClientMDRenderer()
	}

	y := r.Y
	hdrStyle := tcell.StyleDefault.Bold(true)
	if focused {
		hdrStyle = hdrStyle.Foreground(tcell.ColorAqua)
	}
	meta := fmt.Sprintf("Agent %s (%s) state=%s items=%d perms=%d tok=%d/%d",
		ag.Model, ag.Mode, ag.State, len(ag.Items), len(ag.Permissions), ag.InputTokens, ag.OutputTokens)
	if ag.CostUSD > 0 {
		meta += fmt.Sprintf(" $%.4f", ag.CostUSD)
	}
	drawClippedText(a.screen, r.X, y, r.W, meta, hdrStyle)
	y++

	// Render pending permission approval cards prominently.
	for _, p := range ag.Permissions {
		if y >= r.Y+r.H {
			break
		}
		permStyle := tcell.StyleDefault.Bold(true).Foreground(tcell.ColorYellow)
		opts := "y:once n:deny"
		if p.CanAlways {
			opts = "y:once a:always n:deny"
		}
		drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("[PERMISSION %s] %s (%s) — %s", p.ID, p.Title, p.ToolName, opts), permStyle)
		y++
		if p.Detail != "" && y < r.Y+r.H {
			drawClippedText(a.screen, r.X+2, y, r.W-2, strings.ReplaceAll(p.Detail, "\n", " "), tcell.StyleDefault.Dim(true))
			y++
		}
	}

	bodyH := r.Y + r.H - y
	if bodyH <= 0 {
		return
	}

	// Flatten rendered lines across all transcript items (with real Markdown
	// wrapping for assistant blocks) so scrolling works cleanly inside long items.
	type agentLine struct {
		indent int
		mdLine *md.RenderedLine
		text   string
		style  tcell.Style
	}
	var allLines []agentLine
	addPlain := func(indent int, text string, st tcell.Style) {
		allLines = append(allLines, agentLine{indent: indent, text: text, style: st})
	}
	for i, it := range ag.Items {
		key := it.ID
		if key == "" {
			key = fmt.Sprintf("idx:%d", i)
		}
		isExp := expanded[key]
		switch it.Kind {
		case "thinking":
			badge := "▸"
			if isExp {
				badge = "▾"
			}
			addPlain(0, fmt.Sprintf("%s thinking: %s", badge, oneLinePreview(it.Text, r.W-14)), tcell.StyleDefault.Dim(true))
			if isExp {
				for _, ln := range strings.Split(it.Text, "\n") {
					addPlain(2, ln, tcell.StyleDefault.Dim(true))
				}
			}
		case "tool":
			badge := "▸"
			if isExp {
				badge = "▾"
			}
			title := it.Title
			if title == "" {
				title = it.ToolName
			}
			stStyle := tcell.StyleDefault.Foreground(tcell.ColorSilver)
			if it.ToolStatus == "failed" {
				stStyle = tcell.StyleDefault.Foreground(tcell.ColorRed)
			} else if it.ToolStatus == "running" {
				stStyle = tcell.StyleDefault.Foreground(tcell.ColorYellow)
			}
			line := fmt.Sprintf("%s [%s] %s", badge, it.ToolStatus, title)
			if it.Summary != "" {
				line += " · " + it.Summary
			}
			addPlain(0, line, stStyle)
			if isExp && it.Detail != "" {
				for _, ln := range strings.Split(it.Detail, "\n") {
					dStyle := tcell.StyleDefault.Dim(true)
					if strings.HasPrefix(ln, "+") {
						dStyle = tcell.StyleDefault.Foreground(tcell.ColorGreen)
					} else if strings.HasPrefix(ln, "-") {
						dStyle = tcell.StyleDefault.Foreground(tcell.ColorRed)
					}
					addPlain(2, ln, dStyle)
				}
			}
		case "error":
			addPlain(0, "error: "+oneLinePreview(it.Text, r.W-8), tcell.StyleDefault.Foreground(tcell.ColorRed))
		case "user":
			for li, ln := range strings.Split(it.Text, "\n") {
				if li == 0 {
					addPlain(0, "user: "+ln, tcell.StyleDefault.Bold(true))
				} else {
					addPlain(2, ln, tcell.StyleDefault.Bold(true))
				}
			}
		case "assistant":
			mdLines := mdr.Render(it.Text, max(8, r.W-2), md.RenderOpts{AgentOutput: true}, nil)
			if len(mdLines) == 0 {
				addPlain(0, "assistant: ", tcell.StyleDefault)
			} else {
				for li := range mdLines {
					ml := mdLines[li]
					if li == 0 {
						allLines = append(allLines, agentLine{indent: 0, mdLine: &ml})
					} else {
						allLines = append(allLines, agentLine{indent: 2, mdLine: &ml})
					}
				}
			}
		default:
			prefix := it.Kind + ": "
			for li, ln := range strings.Split(it.Text, "\n") {
				if li == 0 {
					addPlain(0, prefix+ln, tcell.StyleDefault)
				} else {
					addPlain(2, ln, tcell.StyleDefault)
				}
			}
		}
	}

	maxScroll := max(0, len(allLines)-bodyH)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	if focused {
		a.mu.Lock()
		a.agentLineCount = len(allLines)
		a.agentBodyH = bodyH
		if a.view.ScrollOffset > maxScroll {
			a.view.ScrollOffset = maxScroll
			a.saveViewToFocusedPaneStateLocked()
		}
		a.mu.Unlock()
	}
	for idx := scroll; idx < len(allLines) && y < r.Y+r.H; idx++ {
		ln := allLines[idx]
		x := r.X + ln.indent
		availW := r.W - ln.indent
		if availW <= 0 {
			continue
		}
		if ln.mdLine != nil {
			drawRenderedMDLine(a.screen, x, y, availW, *ln.mdLine)
		} else {
			drawClippedText(a.screen, x, y, availW, ln.text, ln.style)
		}
		y++
	}
}

func oneLinePreview(s string, maxChars int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if maxChars <= 4 {
		return s
	}
	rs := []rune(s)
	if len(rs) > maxChars {
		return string(rs[:maxChars-1]) + "…"
	}
	return s
}
