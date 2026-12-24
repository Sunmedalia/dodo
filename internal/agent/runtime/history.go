package runtime

import (
	"encoding/json"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
)

// HistoryItem is a harness-free projected transcript entry returned when
// replaying a resumed or rewound session's active lineage.
type HistoryItem struct {
	Kind       string          `json:"kind"` // "user" | "assistant" | "thinking" | "tool_use" | "tool_result" | "system" | "checkpoint"
	Text       string          `json:"text,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
	Redacted   bool            `json:"redacted,omitempty"`
	CreatedAt  time.Time       `json:"createdAt,omitempty"`
}

// SessionExists reports whether sessionID exists in storage for workspaceRoot.
func SessionExists(sessionDir, workspaceRoot, sessionID string) (bool, error) {
	ws, err := resolveWorkspaceDir(workspaceRoot)
	if err != nil {
		return false, err
	}
	return harness.SessionExists(sessionDir, ws, sessionID)
}

// SearchSessions performs full-text search across saved Native Agent sessions.
func SearchSessions(opts harness.SessionSearchOptions) ([]harness.SessionSearchHit, error) {
	return harness.SearchSessions(opts)
}

// ReplayTranscript projects the active session lineage into harness-free
// HistoryItem entries so hosts (such as Workbench Core) can render resumed or
// rewound conversations without importing harness.SessionNode or harness.SessionStore.
func (s *Session) ReplayTranscript() []HistoryItem {
	if s == nil || s.sess == nil || s.sess.Store() == nil {
		return nil
	}
	lineage := s.sess.Store().ActiveLineageNodes()
	var out []HistoryItem
	appendMsg := func(msg llm.Message, ts time.Time) {
		switch msg.Role {
		case llm.RoleUser:
			if text := harness.ExtractUserPromptText(msg.Parts); strings.TrimSpace(text) != "" {
				out = append(out, HistoryItem{
					Kind:      "user",
					Text:      text,
					CreatedAt: ts,
				})
			}
		case llm.RoleAssistant:
			for _, p := range msg.Parts {
				switch p.Type {
				case "thinking":
					if p.Text != "" {
						out = append(out, HistoryItem{Kind: "thinking", Text: p.Text, CreatedAt: ts})
					}
				case "redacted_thinking":
					out = append(out, HistoryItem{Kind: "thinking", Text: "[Encrypted reasoning (redacted)]", Redacted: true, CreatedAt: ts})
				case "text":
					if p.Text != "" {
						out = append(out, HistoryItem{Kind: "assistant", Text: p.Text, CreatedAt: ts})
					}
				case "tool_use":
					out = append(out, HistoryItem{
						Kind:       "tool_use",
						ToolCallID: p.ToolCallID,
						ToolName:   p.ToolName,
						RawInput:   append(json.RawMessage(nil), p.Input...),
						CreatedAt:  ts,
					})
				}
			}
		case llm.RoleTool:
			for _, p := range msg.Parts {
				if p.Type != "tool_result" {
					continue
				}
				out = append(out, HistoryItem{
					Kind:       "tool_result",
					ToolCallID: p.ToolCallID,
					ToolName:   p.ToolName,
					Text:       p.Text,
					IsError:    p.IsError,
					CreatedAt:  ts,
				})
			}
		}
	}
	for _, node := range lineage {
		switch node.Kind {
		case harness.NodeCompaction:
			if strings.TrimSpace(node.Summary) != "" {
				out = append(out, HistoryItem{
					Kind:      "system",
					Text:      "Context compacted:\n" + node.Summary,
					CreatedAt: node.Timestamp,
				})
			}
			for _, tm := range node.PreservedTail {
				appendMsg(tm, node.Timestamp)
			}
		case harness.NodeMessage:
			if node.Message != nil {
				appendMsg(*node.Message, node.Timestamp)
			}
		case harness.NodeCheckpoint:
			if node.CheckpointID != "" {
				txt := "Checkpoint " + node.CheckpointID
				if label := strings.TrimSpace(node.Label); label != "" {
					txt = "Checkpoint " + node.CheckpointID + " (" + label + ")"
				}
				out = append(out, HistoryItem{
					Kind:      "checkpoint",
					Text:      txt,
					CreatedAt: node.Timestamp,
				})
			}
		}
	}
	return out
}
