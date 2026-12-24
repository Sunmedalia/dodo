package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// RefreshInbox loads shared inbox messages via appport.InboxPort.
func (a *App) RefreshInbox(ctx context.Context) error {
	if a.client.Inbox == nil {
		return nil
	}
	res, err := a.client.Inbox.ListInbox(ctx, appport.InboxListRequest{
		AllWorkspaces: true,
		Limit:         100,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.inbox = res
	if a.view.SelectedInboxIdx >= len(res.Messages) {
		a.view.SelectedInboxIdx = max(0, len(res.Messages)-1)
	}
	a.mu.Unlock()
	return nil
}

// AckSelectedInbox marks the currently selected inbox message as read.
func (a *App) AckSelectedInbox(ctx context.Context) error {
	if a.client.Inbox == nil {
		return appport.NewError(appport.CodeUnavailable, "inbox port unavailable")
	}
	a.mu.RLock()
	idx := a.view.SelectedInboxIdx
	msgs := a.inbox.Messages
	a.mu.RUnlock()
	if idx < 0 || idx >= len(msgs) {
		return appport.NewError(appport.CodeNotFound, "no inbox message selected")
	}
	m := msgs[idx]
	req := appport.InboxAckRequest{Reader: "human"}
	if m.Code != "" {
		req.MessageRefs = []string{m.Code}
	} else {
		req.IDs = []uint64{m.ID}
	}
	if _, err := a.client.Inbox.AckInbox(ctx, req); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Marked inbox message read"
	a.mu.Unlock()
	return a.RefreshInbox(ctx)
}

// RefreshGroups loads project groups and the selected group's recent messages via appport.GroupPort.
func (a *App) RefreshGroups(ctx context.Context) error {
	if a.client.Groups == nil {
		return nil
	}
	listed, err := a.client.Groups.ListGroups(ctx, false)
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.groups = listed.Groups
	if len(listed.Groups) == 0 {
		a.view.SelectedGroupIdx = 0
		a.groupDetail = appport.GroupDetailResult{}
		a.mu.Unlock()
		return nil
	}
	if a.view.SelectedGroupIdx >= len(listed.Groups) {
		a.view.SelectedGroupIdx = len(listed.Groups) - 1
	}
	a.mu.Unlock()

	a.loadSelectedGroupDetail(ctx)
	return nil
}

func (a *App) loadSelectedGroupDetail(ctx context.Context) {
	if a.client.Groups == nil {
		return
	}
	a.mu.RLock()
	idx := a.view.SelectedGroupIdx
	var groupID string
	if idx >= 0 && idx < len(a.groups) {
		groupID = a.groups[idx].ID
	}
	a.mu.RUnlock()
	if groupID == "" {
		a.mu.Lock()
		a.groupDetail = appport.GroupDetailResult{}
		a.mu.Unlock()
		return
	}
	detail, err := a.client.Groups.GetGroup(ctx, groupID, 40)
	if err != nil {
		a.setError(err)
		return
	}
	a.mu.Lock()
	// Ensure selection did not move while GetGroup was in flight.
	if a.view.SelectedGroupIdx >= 0 && a.view.SelectedGroupIdx < len(a.groups) && a.groups[a.view.SelectedGroupIdx].ID == groupID {
		a.groupDetail = detail
	}
	a.mu.Unlock()
}

// PostSelectedGroupMessage posts body to the currently selected group channel.
func (a *App) PostSelectedGroupMessage(ctx context.Context, body string) error {
	if a.client.Groups == nil {
		return appport.NewError(appport.CodeUnavailable, "group port unavailable")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	a.mu.RLock()
	idx := a.view.SelectedGroupIdx
	var groupID string
	if idx >= 0 && idx < len(a.groups) {
		groupID = a.groups[idx].ID
	}
	a.mu.RUnlock()
	if groupID == "" {
		err := appport.NewError(appport.CodeNotFound, "no group selected")
		a.setError(err)
		return err
	}
	if _, err := a.client.Groups.PostGroupMessage(ctx, appport.GroupPostRequest{
		Group: groupID,
		Body:  body,
	}); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Posted message to group"
	a.mu.Unlock()
	return a.RefreshGroups(ctx)
}

func (a *App) drawInboxInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.RLock()
	box := a.inbox
	sel := a.view.SelectedInboxIdx
	a.mu.RUnlock()

	hdr := fmt.Sprintf("Inbox (%d total · %d unread) — ↑/↓:select  a:ack  r:refresh", box.Total, box.Unread)
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, tcell.StyleDefault.Bold(true))
	if r.H < 2 {
		return
	}
	if len(box.Messages) == 0 {
		drawClippedText(a.screen, r.X, r.Y+1, r.W, "(no inbox messages)", tcell.StyleDefault.Dim(true))
		return
	}
	bodyH := r.H - 1
	start := max(0, sel-(bodyH/2))
	if start+bodyH > len(box.Messages) {
		start = max(0, len(box.Messages)-bodyH)
	}
	y := r.Y + 1
	for i := start; i < len(box.Messages) && y < r.Y+r.H; i++ {
		m := box.Messages[i]
		mark := "  "
		st := tcell.StyleDefault
		if i == sel {
			mark = "> "
			st = st.Bold(true).Foreground(tcell.ColorAqua)
		}
		id := m.Code
		if id == "" {
			id = fmt.Sprintf("M%03d", m.ID)
		}
		summary := m.Title
		if summary == "" {
			summary = oneLinePreview(m.Body, r.W-30)
		}
		drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("%s%s [%s -> %s] (%s) %s", mark, id, m.From, m.To, m.Kind, summary), st)
		y++
	}
}

func (a *App) drawGroupsInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.RLock()
	groups := a.groups
	sel := a.view.SelectedGroupIdx
	detail := a.groupDetail
	a.mu.RUnlock()

	hdr := fmt.Sprintf("Groups (%d) — ↑/↓:select  p:post  c:create  r:refresh", len(groups))
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, tcell.StyleDefault.Bold(true))
	if r.H < 2 {
		return
	}
	if len(groups) == 0 {
		drawClippedText(a.screen, r.X, r.Y+1, r.W, "(no groups; press 'c' to create one)", tcell.StyleDefault.Dim(true))
		return
	}
	listW := max(22, r.W*28/100)
	if r.W < 52 {
		listW = r.W
	}
	bodyH := r.H - 1
	listStart := max(0, sel-(bodyH/2))
	if listStart+bodyH > len(groups) {
		listStart = max(0, len(groups)-bodyH)
	}
	y := r.Y + 1
	for i := listStart; i < len(groups) && y < r.Y+r.H; i++ {
		g := groups[i]
		mark := "  "
		st := tcell.StyleDefault
		if i == sel {
			mark = "> "
			st = st.Bold(true).Foreground(tcell.ColorAqua)
		}
		drawClippedText(a.screen, r.X, y, listW, fmt.Sprintf("%s#%s (%d)", mark, g.Name, g.MemberCount), st)
		y++
	}
	if r.W < 52 {
		return
	}
	for sepY := r.Y + 1; sepY < r.Y+r.H; sepY++ {
		a.screen.Put(r.X+listW, sepY, "│", tcell.StyleDefault.Dim(true))
	}
	msgX := r.X + listW + 1
	msgW := r.W - listW - 1
	my := r.Y + 1
	if detail.Group.ID != "" {
		drawClippedText(a.screen, msgX, my, msgW, fmt.Sprintf("#%s · %s (%d members)", detail.Group.Name, detail.Group.Topic, len(detail.Members)), tcell.StyleDefault.Bold(true))
		my++
	}
	msgs := detail.Messages
	avail := r.Y + r.H - my
	start := 0
	if len(msgs) > avail && avail > 0 {
		start = len(msgs) - avail
	}
	for _, m := range msgs[start:] {
		if my >= r.Y+r.H {
			break
		}
		drawClippedText(a.screen, msgX, my, msgW, fmt.Sprintf("@%s: %s", m.SenderAlias, oneLinePreview(m.Body, msgW-len(m.SenderAlias)-3)), tcell.StyleDefault)
		my++
	}
}
