package inbox

import (
	"fmt"
	"strings"
)

// ToolRequest describes one operation invoked via the host-attached Inbox tool.
type ToolRequest struct {
	Action            string
	To                string
	UnreadOnly        bool
	IncludeBroadcasts bool
	IncludeSuperseded bool
	AllWorkspaces     bool
	SinceID           uint64
	SinceRef          string
	MessageID         uint64
	MessageRef        string
	ReplyTo           uint64
	ReplyToRef        string
	Supersedes        uint64
	SupersedesRef     string
	Limit             int
	Kind              string
	Title             string
	Message           string
	IDs               []uint64
	IDRefs            []string
	UpToID            uint64
	UpToRef           string
}

// ExecuteToolRequest executes a ToolRequest against st and returns a concise
// human- and LLM-friendly text summary.
func ExecuteToolRequest(st *Store, agentName string, wsID int, wsTitle string, paneID int, req ToolRequest) (string, error) {
	return ExecuteToolRequestWithAliases(st, agentName, nil, wsID, wsTitle, paneID, req)
}

// ExecuteToolRequestWithAliases executes a ToolRequest while also matching
// messages addressed to any of the caller's canonical pane aliases (e.g. "w1:t1:p1", "pn_7c1e4a09").
func ExecuteToolRequestWithAliases(st *Store, agentName string, aliases []string, wsID int, wsTitle string, paneID int, req ToolRequest) (string, error) {
	if st == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	reader := NormalizeRecipient(agentName)
	if reader == "" {
		reader = "dodo"
	}
	switch req.Action {
	case "list":
		f, normReader, err := BuildToolListFilter(st, ToolListParams{
			Reader:            reader,
			Aliases:           aliases,
			WorkspaceID:       wsID,
			AllWorkspaces:     req.AllWorkspaces,
			To:                req.To,
			Kind:              req.Kind,
			UnreadOnly:        req.UnreadOnly,
			IncludeBroadcasts: req.IncludeBroadcasts,
			IncludeSuperseded: req.IncludeSuperseded,
			SinceID:           req.SinceID,
			SinceRef:          req.SinceRef,
			Limit:             req.Limit,
		})
		if err != nil {
			return "", err
		}
		msgs, total, truncated := st.ListWithMeta(f)
		return FormatToolList(normReader, msgs, total, truncated), nil

	case "get":
		id, err := ResolveToolGetID(st, req.MessageID, req.MessageRef, req.IDs, req.IDRefs)
		if err != nil {
			return "", err
		}
		m, ok := st.Get(id)
		if !ok {
			return "", fmt.Errorf("inbox message %s not found", FormatMessageID(id))
		}
		return FormatToolMessage(m), nil

	case "send":
		if IsOrchestrationAddress(req.To) {
			return "", fmt.Errorf("standalone Inbox tool cannot schedule orchestration recipient %q (requires live Dodo workbench daemon)", req.To)
		}
		if IsPaneAddress(req.To) {
			return "", fmt.Errorf("standalone Inbox tool cannot resolve pane recipient %q (requires live Dodo workbench daemon)", req.To)
		}
		title, body, kind, err := PrepareToolSend(req.Title, req.Message, req.Kind)
		if err != nil {
			return "", err
		}
		saved, err := st.Post(Message{
			WorkspaceID:    wsID,
			Workspace:      wsTitle,
			PaneID:         paneID,
			ReplyTo:        req.ReplyTo,
			ReplyToCode:    strings.TrimSpace(req.ReplyToRef),
			Supersedes:     req.Supersedes,
			SupersedesCode: strings.TrimSpace(req.SupersedesRef),
			From:           reader,
			To:             req.To,
			Kind:           kind,
			Title:          title,
			Body:           body,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Posted inbox %s (%s -> %s): %s", saved.DisplayID(), saved.From, saved.To, saved.Summary()), nil

	case "ack":
		ids, upToID, err := ResolveToolTargets(st, req.IDs, req.IDRefs, req.UpToID, req.UpToRef, req.MessageID, req.MessageRef)
		if err != nil {
			return "", err
		}
		n, err := st.SetRead(ReadChange{Reader: reader, Aliases: aliases, WorkspaceID: wsID, UpTo: upToID, IDs: ids})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) read for %s (%d remaining unread)", n, reader, st.UnreadCount(reader, wsID)), nil

	case "unack":
		ids, _, err := ResolveToolTargets(st, req.IDs, req.IDRefs, 0, "", req.MessageID, req.MessageRef)
		if err != nil {
			return "", err
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox unack requires ids or message_id")
		}
		n, err := st.SetRead(ReadChange{Reader: reader, Aliases: aliases, WorkspaceID: wsID, IDs: ids, Unread: true})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) unread for %s (%d unread)", n, reader, st.UnreadCount(reader, wsID)), nil

	case "delete":
		ids, _, err := ResolveToolTargets(st, req.IDs, req.IDRefs, 0, "", req.MessageID, req.MessageRef)
		if err != nil {
			return "", err
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox delete requires ids or message_id")
		}
		n, err := st.Delete(ids)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %d inbox message(s)", n), nil

	default:
		return "", fmt.Errorf("unknown Inbox action %q (expected list|get|send|ack|unack|delete)", req.Action)
	}
}
