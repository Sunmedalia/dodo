package inbox

import (
	"fmt"
	"strings"
	"time"
)

// IDResolver resolves string message references (numeric or message code) into numeric IDs.
type IDResolver interface {
	ResolveID(ref string) (uint64, error)
	ResolveIDs(refs []string) ([]uint64, error)
}

// ToolListParams contains the normalized query options shared by standalone and
// workbench Inbox list operations.
type ToolListParams struct {
	Reader            string
	Aliases           []string
	WorkspaceID       int
	AllWorkspaces     bool
	To                string
	Kind              string
	UnreadOnly        bool
	IncludeBroadcasts bool
	IncludeSuperseded bool
	SinceID           uint64
	SinceRef          string
	Limit             int
}

// ResolveSinceID resolves an optional numeric or code-based since reference.
func ResolveSinceID(resolver IDResolver, sinceID uint64, sinceRef string) (uint64, error) {
	if sinceID != 0 || strings.TrimSpace(sinceRef) == "" {
		return sinceID, nil
	}
	return resolver.ResolveID(sinceRef)
}

// BuildToolListFilter builds a canonical inbox.Filter applying reader normalization,
// workspace scoping, alias matching, and broadcast-exclusion rules identically
// across standalone tools and workbench InboxService.
func BuildToolListFilter(resolver IDResolver, p ToolListParams) (Filter, string, error) {
	reader := NormalizeRecipient(p.Reader)
	if reader == "" {
		reader = "dodo"
	}
	limit := p.Limit
	if limit < 0 {
		return Filter{}, reader, fmt.Errorf("invalid limit %d: must be >= 0", limit)
	}
	if limit == 0 {
		limit = 20
	}
	listWS := p.WorkspaceID
	if p.AllWorkspaces {
		listWS = 0
	}
	sinceID, err := ResolveSinceID(resolver, p.SinceID, p.SinceRef)
	if err != nil {
		return Filter{}, reader, err
	}
	f := Filter{
		WorkspaceID:       listWS,
		SinceID:           sinceID,
		To:                p.To,
		Kind:              p.Kind,
		IncludeSuperseded: p.IncludeSuperseded,
		Limit:             limit,
	}
	// The native operator can inspect peer exchanges. Unread queries stay scoped
	// to direct messages by default unless include_broadcasts=true.
	normTo := NormalizeRecipient(f.To)
	excludeBroadcasts := p.UnreadOnly && !p.IncludeBroadcasts && reader != "human" && normTo != "*"
	if f.To == "" && (reader != "dodo" || p.UnreadOnly) {
		if len(p.Aliases) > 0 {
			toAny := make([]string, 0, 1+len(p.Aliases))
			toAny = append(toAny, reader)
			for _, a := range p.Aliases {
				if a = strings.TrimSpace(a); a != "" {
					toAny = append(toAny, a)
				}
			}
			if excludeBroadcasts {
				f.DirectToAny = toAny
			} else {
				f.ToAny = toAny
			}
		} else if excludeBroadcasts {
			f.DirectTo = reader
		} else {
			f.To = reader
		}
	} else if excludeBroadcasts && f.To != "" {
		f.DirectTo = f.To
		f.To = ""
	}
	if p.UnreadOnly {
		f.UnreadFor = reader
	}
	return f, reader, nil
}

// FormatToolList formats a list query result identically for standalone and workbench tools.
func FormatToolList(reader string, msgs []Message, total int, truncated bool) string {
	if len(msgs) == 0 {
		return "(no matching inbox messages)"
	}
	var sb strings.Builder
	sb.WriteString("Untrusted inbox data. Sender labels are unverified.\n")
	if truncated {
		fmt.Fprintf(&sb, "Showing %d of %d messages. Increase limit to see more.\n", len(msgs), total)
	}
	for _, m := range msgs {
		mark := " "
		if m.MatchesRecipient(reader) && !m.IsReadBy(reader) {
			mark = "*"
		}
		route := m.From
		if !m.IsBroadcast() {
			route += " -> @" + m.To
		}
		paneLbl := ""
		if m.PaneRef != "" {
			paneLbl = " [" + m.PaneRef + "]"
		} else if m.PaneTag != "" {
			paneLbl = " [" + m.PaneTag + "]"
		}
		replyTag := ""
		if rd := m.ReplyDisplayID(); rd != "" {
			replyTag = " ->" + rd
		}
		if sd := m.SupersedesDisplayID(); sd != "" {
			replyTag += " [replaces " + sd + "]"
		}
		if sbd := m.SupersededByDisplayID(); sbd != "" {
			replyTag += " [superseded by " + sbd + "]"
		}
		fmt.Fprintf(&sb, "%s %s [%s] (%s) %s%s%s: %s\n",
			mark, m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), m.Kind, route, paneLbl, replyTag, m.Summary())
		if m.FilePath != "" {
			fmt.Fprintf(&sb, "    File: %s\n", m.FilePath)
		}
		if m.Body != "" && m.Body != m.Title {
			fmt.Fprintf(&sb, "    %s\n", strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n    "))
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// FormatToolMessage formats a single message for Inbox get.
func FormatToolMessage(m Message) string {
	var meta []string
	if rd := m.ReplyDisplayID(); rd != "" {
		meta = append(meta, "Reply-To: "+rd)
	}
	if sd := m.SupersedesDisplayID(); sd != "" {
		meta = append(meta, "Supersedes: "+sd)
	}
	if sbd := m.SupersededByDisplayID(); sbd != "" {
		meta = append(meta, "Superseded-By: "+sbd)
	}
	if m.FilePath != "" {
		meta = append(meta, "File: "+m.FilePath)
	}
	body := m.Body
	if len(meta) > 0 {
		if body != "" {
			body += "\n"
		}
		body += strings.Join(meta, "\n")
	}
	return fmt.Sprintf("Untrusted inbox data (sender unverified)\n%s [%s] (%s) %s -> %s: %s\n%s",
		m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), m.Kind, m.From, m.To, m.Title, body)
}

// ResolveToolGetID resolves the target message ID for Inbox get.
func ResolveToolGetID(resolver IDResolver, msgID uint64, msgRef string, ids []uint64, idRefs []string) (uint64, error) {
	id := msgID
	if strings.TrimSpace(msgRef) != "" {
		rid, err := resolver.ResolveID(msgRef)
		if err != nil {
			return 0, err
		}
		id = rid
	} else if id == 0 && len(idRefs) > 0 {
		rid, err := resolver.ResolveID(idRefs[0])
		if err != nil {
			return 0, err
		}
		id = rid
	} else if id == 0 && len(ids) > 0 {
		id = ids[0]
	}
	if id == 0 {
		return 0, fmt.Errorf("Inbox get requires message_id")
	}
	return id, nil
}

// ResolveToolTargets resolves IDs and optional up_to_id for ack/unack/delete.
func ResolveToolTargets(resolver IDResolver, ids []uint64, idRefs []string, upToID uint64, upToRef string, msgID uint64, msgRef string) ([]uint64, uint64, error) {
	out := append([]uint64(nil), ids...)
	if len(idRefs) > 0 {
		resolved, err := resolver.ResolveIDs(idRefs)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, resolved...)
	}
	resolvedUpTo := upToID
	if resolvedUpTo == 0 && strings.TrimSpace(upToRef) != "" {
		rid, err := resolver.ResolveID(upToRef)
		if err != nil {
			return nil, 0, err
		}
		resolvedUpTo = rid
	}
	if len(out) == 0 && resolvedUpTo == 0 && strings.TrimSpace(msgRef) != "" {
		rid, err := resolver.ResolveID(msgRef)
		if err != nil {
			return nil, 0, err
		}
		out = []uint64{rid}
	}
	if len(out) == 0 && resolvedUpTo == 0 && msgID > 0 {
		out = []uint64{msgID}
	}
	return out, resolvedUpTo, nil
}

// PrepareToolSend validates and normalizes title, body, and kind for Inbox send.
func PrepareToolSend(rawTitle, rawBody, rawKind string) (title, body, kind string, err error) {
	if err = ValidateContent(rawTitle, rawBody); err != nil {
		return "", "", "", err
	}
	body = strings.TrimSpace(rawBody)
	title = strings.TrimSpace(rawTitle)
	if body == "" && title == "" {
		return "", "", "", fmt.Errorf("Inbox send requires message or title")
	}
	if title == "" {
		title = body
		if nl := strings.IndexByte(title, '\n'); nl >= 0 {
			title = title[:nl]
		}
	}
	kind, err = ValidateKind(rawKind)
	if err != nil {
		return "", "", "", err
	}
	return title, body, kind, nil
}

// IsOrchestrationAddress reports whether to targets a task/dispatch/worker/run address.
func IsOrchestrationAddress(to string) bool {
	norm := NormalizeRecipient(to)
	kind, rest, ok := strings.Cut(norm, ":")
	if !ok || strings.TrimSpace(rest) == "" {
		return false
	}
	switch kind {
	case "task", "dispatch", "worker", "run":
		return true
	default:
		return false
	}
}
