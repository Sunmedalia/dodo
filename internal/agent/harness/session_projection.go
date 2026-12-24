package harness

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/textutil"
)

func (s *SessionStore) Nodes() []SessionNode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SessionNode(nil), s.nodes...)
}

// ActiveLineageNodes returns the active branch from the latest Compaction node
// (inclusive) or root through leafID in chronological order, preserving timestamps,
// usage, checkpoints, and tool calls for faithful UI replay and preview.
func (s *SessionStore) ActiveLineageNodes() []SessionNode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lineageLocked()
}

func (s *SessionStore) lineageLocked() []SessionNode {
	if s.leafID == "" {
		return nil
	}
	var chain []SessionNode
	cur := s.leafID
	visited := make(map[string]bool)
	for cur != "" && !visited[cur] {
		visited[cur] = true
		idx, ok := s.byID[cur]
		if !ok {
			break
		}
		n := s.nodes[idx]
		if n.Message != nil {
			cloned := cloneMessage(*n.Message)
			n.Message = &cloned
		}
		if len(n.PreservedTail) > 0 {
			clonedTail := make([]llm.Message, len(n.PreservedTail))
			for i, tm := range n.PreservedTail {
				clonedTail[i] = cloneMessage(tm)
			}
			n.PreservedTail = clonedTail
		}
		if n.Usage != nil {
			uCopy := *n.Usage
			n.Usage = &uCopy
		}
		chain = append(chain, n)
		if n.Kind == NodeCompaction {
			break
		}
		cur = n.ParentID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// ensureRecoveredLocked populates the cached, capacity-capped immutable
// recovered message view, aligned anchors, per-message token estimates, and sum.
func (s *SessionStore) ensureRecoveredLocked() {
	if !s.projected {
		s.active, s.activeAnchors = s.projectLocked()
		if len(s.active) > 0 {
			s.activeTokens = make([]int, len(s.active))
			for i, m := range s.active {
				s.activeTokens[i] = llm.EstimateMessageTokens(m)
			}
		} else {
			s.activeTokens = nil
		}
		s.projected = true
		s.invalidateRecoveredLocked()
	}
	if !s.recoveredValid {
		rec, anchors, toks, total := recoverToolResultsWithAnchorsAndTokens(s.active, s.activeAnchors, s.activeTokens)
		if len(rec) > 0 {
			rec = rec[:len(rec):len(rec)]
		} else {
			rec = nil
		}
		if len(anchors) > 0 {
			anchors = anchors[:len(anchors):len(anchors)]
		} else {
			anchors = nil
		}
		if len(toks) > 0 {
			toks = toks[:len(toks):len(toks)]
		} else {
			toks = nil
		}
		s.recovered = rec
		s.recoveredAnchors = anchors
		s.recoveredTokens = toks
		s.recoveredTotal = total
		s.recoveredValid = true
	}
}

// ActiveMessagesView returns immutable, capacity-capped slices of the recovered
// active branch messages, their aligned token estimates, and the total tokens.
// Callers MUST treat the returned slices and their elements as read-only.
func (s *SessionStore) ActiveMessagesView() (msgs []llm.Message, msgTokens []int, totalTokens int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureRecoveredLocked()
	return s.recovered, s.recoveredTokens, s.recoveredTotal
}

// ActiveMessages reconstructs the active branch from the latest Compaction node
// (or root) through leafID into normalized llm.Message slices ready for inference.
func (s *SessionStore) ActiveMessages() []llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureRecoveredLocked()
	out := make([]llm.Message, len(s.recovered))
	for i, m := range s.recovered {
		out[i] = cloneMessage(m)
	}
	return out
}

func (s *SessionStore) projectLocked() ([]llm.Message, []msgAnchor) {
	chain := s.lineageLocked()
	if len(chain) == 0 {
		return nil, nil
	}
	out := make([]llm.Message, 0, len(chain))
	anchors := make([]msgAnchor, 0, len(chain))
	for _, n := range chain {
		switch n.Kind {
		case NodeCompaction:
			sub := 0
			if strings.TrimSpace(n.Summary) != "" {
				out = append(out, llm.Message{
					Role: llm.RoleUser,
					Parts: []llm.ContentPart{{
						Type: "text",
						Text: "[Compacted Session Context Handoff]\n" + n.Summary + n.Task.render(),
					}},
				})
				anchors = append(anchors, msgAnchor{nodeID: n.ID, subIdx: sub})
				sub++
			}
			for _, tm := range n.PreservedTail {
				out = append(out, tm)
				anchors = append(anchors, msgAnchor{nodeID: n.ID, subIdx: sub})
				sub++
			}
		case NodeMessage:
			if n.Message != nil {
				out = append(out, *n.Message)
				anchors = append(anchors, msgAnchor{nodeID: n.ID, subIdx: 0})
			}
		}
	}
	return out, anchors
}

// recoverToolResults repairs the model projection without changing the journal
// or guessing whether an interrupted tool already changed the workspace.
func recoverToolResults(messages []llm.Message) []llm.Message {
	out, _ := recoverToolResultsWithAnchors(messages, nil)
	return out
}

func recoverToolResultsWithAnchors(messages []llm.Message, anchors []msgAnchor) ([]llm.Message, []msgAnchor) {
	out, outAnchors, _, _ := recoverToolResultsWithAnchorsAndTokens(messages, anchors, nil)
	return out, outAnchors
}

func recoverToolResultsWithAnchorsAndTokens(messages []llm.Message, anchors []msgAnchor, inTokens []int) ([]llm.Message, []msgAnchor, []int, int) {
	out := make([]llm.Message, 0, len(messages))
	outAnchors := make([]msgAnchor, 0, len(messages))
	outTokens := make([]int, 0, len(messages))
	total := 0
	anchorAt := func(idx int) msgAnchor {
		if idx >= 0 && idx < len(anchors) {
			return anchors[idx]
		}
		return msgAnchor{}
	}
	tokenAt := func(idx int, m llm.Message) int {
		if idx >= 0 && idx < len(inTokens) {
			return inTokens[idx]
		}
		return llm.EstimateMessageTokens(m)
	}
	appendMsg := func(m llm.Message, a msgAnchor, tok int) {
		out = append(out, m)
		outAnchors = append(outAnchors, a)
		outTokens = append(outTokens, tok)
		total += tok
	}
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role == llm.RoleTool {
			continue
		}
		a := anchorAt(i)
		appendMsg(msg, a, tokenAt(i, msg))
		if msg.Role != llm.RoleAssistant {
			continue
		}

		// The common case is one result message, in the original call order.
		if i+1 < len(messages) && messages[i+1].Role == llm.RoleTool &&
			pairedToolResults(msg.Parts, messages[i+1].Parts) {
			i++
			appendMsg(messages[i], anchorAt(i), tokenAt(i, messages[i]))
			continue
		}

		var results map[string]llm.ContentPart
		lastToolAnchor := msgAnchor{nodeID: a.nodeID + ":recovered", subIdx: a.subIdx}
		for i+1 < len(messages) && messages[i+1].Role == llm.RoleTool {
			i++
			lastToolAnchor = anchorAt(i)
			if results == nil {
				results = make(map[string]llm.ContentPart)
			}
			for _, part := range messages[i].Parts {
				if _, seen := results[part.ToolCallID]; part.Type == "tool_result" && !seen {
					results[part.ToolCallID] = part
				}
			}
		}
		var paired []llm.ContentPart
		for _, call := range msg.Parts {
			if call.Type != "tool_use" {
				continue
			}
			result, ok := results[call.ToolCallID]
			if !ok {
				result = llm.ContentPart{
					Type: "tool_result", ToolCallID: call.ToolCallID, ToolName: call.ToolName,
					Text:    "Execution outcome unknown after an interrupted step. Inspect the workspace before attempting this action again.",
					IsError: true,
				}
			}
			paired = append(paired, result)
		}
		if len(paired) > 0 {
			recMsg := llm.Message{Role: llm.RoleTool, Parts: paired}
			appendMsg(recMsg, lastToolAnchor, llm.EstimateMessageTokens(recMsg))
		}
	}
	return out, outAnchors, outTokens, total
}

func pairedToolResults(assistant, results []llm.ContentPart) bool {
	n := 0
	for _, call := range assistant {
		if call.Type != "tool_use" {
			continue
		}
		if n >= len(results) || results[n].Type != "tool_result" || results[n].ToolCallID != call.ToolCallID {
			return false
		}
		n++
	}
	return n > 0 && n == len(results)
}

// Fork creates a new session file seeded with the active lineage up to fromNodeID
// (defaulting to current leaf), allowing safe parallel exploration.
func (s *SessionStore) Fork(baseDir, workspaceKey, fromNodeID string) (*SessionStore, error) {
	s.mu.Lock()
	target := fromNodeID
	if target == "" {
		target = s.leafID
	}
	var chain []SessionNode
	cur := target
	seen := map[string]bool{}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		idx, ok := s.byID[cur]
		if !ok {
			break
		}
		chain = append(chain, s.nodes[idx])
		cur = s.nodes[idx].ParentID
	}
	s.mu.Unlock()

	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	child, err := OpenSessionStore(baseDir, workspaceKey, "")
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		if _, err := child.Append(SessionNode{
			Kind:  NodeMeta,
			Label: "Forked from " + s.SessionID(),
		}); err != nil {
			return nil, err
		}
		return child, nil
	}
	for _, n := range chain {
		n.ParentID = child.LeafID()
		if _, err := child.Append(n); err != nil {
			return nil, err
		}
	}
	return child, nil
}

const sessionTitleMetaPrefix = "title:"

func summarizeSessionNodes(sid, leafID string, nodes []SessionNode) SessionSummary {
	sum := SessionSummary{
		SessionID: sid,
		NodeCount: len(nodes),
		LeafID:    leafID,
		CreatedAt: nodes[0].Timestamp,
		UpdatedAt: nodes[len(nodes)-1].Timestamp,
	}
	var totalCostNano int64
	var firstUserTitle string
	for _, n := range nodes {
		if n.Provider != "" {
			sum.Provider = n.Provider
		}
		if n.Model != "" {
			sum.Model = n.Model
		}
		if n.Mode != "" {
			sum.Mode = n.Mode
		}
		if n.Usage != nil {
			totalCostNano += n.Usage.EstimatedCostNano
		}
		if n.Kind == NodeMeta && strings.HasPrefix(n.Label, sessionTitleMetaPrefix) {
			if custom := strings.TrimSpace(strings.TrimPrefix(n.Label, sessionTitleMetaPrefix)); custom != "" {
				sum.Title = custom
				sum.CustomTitle = true
			}
		}
		if n.Kind == NodeMessage && n.Message != nil {
			sum.MessageCount++
			if n.Message.Role == llm.RoleUser {
				sum.TurnCount++
				if prompt := strings.TrimSpace(ExtractUserPromptText(n.Message.Parts)); prompt != "" {
					line, _, _ := strings.Cut(prompt, "\n")
					if len(line) > 72 {
						line = safeUTF8Prefix(line, 72) + "…"
					}
					if firstUserTitle == "" {
						firstUserTitle = line
					}
					sum.PreviewSnippet = line
				}
			} else if n.Message.Role == llm.RoleAssistant {
				for _, p := range n.Message.Parts {
					if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
						line, _, _ := strings.Cut(strings.TrimSpace(p.Text), "\n")
						if len(line) > 96 {
							line = safeUTF8Prefix(line, 96) + "…"
						}
						sum.PreviewSnippet = line
						break
					}
				}
			}
		}
	}
	sum.TotalCostUSD = float64(totalCostNano) / 1e9
	if sum.Title == "" {
		sum.Title = firstUserTitle
	}
	if sum.Title == "" {
		sum.Title = "Session " + sid[:min(8, len(sid))]
	}
	return sum
}

// PreviewFromStore extracts summary metadata and bounded transcript preview entries
// from an already-opened SessionStore without re-reading or re-parsing JSONL from disk.
func PreviewFromStore(st *SessionStore, maxEntries int) (SessionSummary, []SessionPreviewEntry) {
	if st == nil {
		return SessionSummary{}, nil
	}
	if maxEntries <= 0 {
		maxEntries = 32
	}
	sessionID := st.SessionID()
	allNodes := st.Nodes()
	if len(allNodes) == 0 {
		return SessionSummary{SessionID: sessionID, Title: "Empty session"}, nil
	}
	sum := summarizeSessionNodes(sessionID, st.LeafID(), allNodes)
	lineage := st.ActiveLineageNodes()
	var entries []SessionPreviewEntry
	for _, n := range lineage {
		switch n.Kind {
		case NodeCompaction:
			entries = append(entries, SessionPreviewEntry{
				Role:      "compaction",
				Title:     "Context Compacted",
				Text:      truncatePreview(n.Summary, 220),
				Timestamp: n.Timestamp,
			})
		case NodeCheckpoint:
			entries = append(entries, SessionPreviewEntry{
				Role:      "checkpoint",
				Title:     "Checkpoint " + n.CheckpointID,
				Text:      n.Label,
				Timestamp: n.Timestamp,
			})
		case NodeMessage:
			if n.Message == nil {
				continue
			}
			switch n.Message.Role {
			case llm.RoleUser:
				// Last non-placeholder text part is the actual user prompt
				// (earlier parts may be injected context; image placeholders may trail in older logs).
				prompt := ExtractUserPromptText(n.Message.Parts)
				if prompt != "" {
					entries = append(entries, SessionPreviewEntry{
						Role:      "user",
						Title:     "You",
						Text:      truncatePreview(prompt, 320),
						Timestamp: n.Timestamp,
					})
				}
			case llm.RoleAssistant:
				var thinkChars int
				var toolNames []string
				var textBuf strings.Builder
				for _, p := range n.Message.Parts {
					switch p.Type {
					case "thinking":
						thinkChars += len(strings.TrimSpace(p.Text))
					case "redacted_thinking":
						thinkChars += 1
					case "tool_use":
						if p.ToolName != "" {
							toolNames = append(toolNames, p.ToolName)
						}
					case "text":
						textBuf.WriteString(p.Text)
					}
				}
				if thinkChars > 0 {
					entries = append(entries, SessionPreviewEntry{
						Role:      "thinking",
						Title:     "Thinking",
						Text:      fmt.Sprintf("%d chars of reasoning", thinkChars),
						Timestamp: n.Timestamp,
					})
				}
				if len(toolNames) > 0 {
					entries = append(entries, SessionPreviewEntry{
						Role:      "tool",
						Title:     fmt.Sprintf("Tools (%d)", len(toolNames)),
						Text:      strings.Join(toolNames, ", "),
						Timestamp: n.Timestamp,
					})
				}
				if s := strings.TrimSpace(textBuf.String()); s != "" {
					entries = append(entries, SessionPreviewEntry{
						Role:      "assistant",
						Title:     "Assistant",
						Text:      truncatePreview(s, 360),
						Timestamp: n.Timestamp,
					})
				}
			}
		}
	}
	if len(entries) > maxEntries {
		entries = entries[len(entries)-maxEntries:]
	}
	return sum, entries
}

func truncatePreview(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxChars {
		return s
	}
	return strings.TrimSpace(textutil.SafeUTF8Prefix(s, maxChars)) + "…"
}

// The directory index is disposable. A changed journal is always re-read.
type indexedSummary struct {
	info    os.FileInfo
	summary SessionSummary
}

var historyIndex = struct {
	sync.Mutex
	entries map[string]indexedSummary
}{entries: make(map[string]indexedSummary)}

func cachedSummary(baseDir, key, sid, path string, info os.FileInfo) (SessionSummary, bool) {
	historyIndex.Lock()
	item, ok := historyIndex.entries[path]
	historyIndex.Unlock()
	if ok && item.info.Size() == info.Size() && item.info.ModTime() == info.ModTime() && os.SameFile(item.info, info) {
		return item.summary, true
	}
	st, err := OpenSessionStore(baseDir, key, sid)
	if err != nil || len(st.nodes) == 0 {
		return SessionSummary{}, false
	}
	sum := summarizeSessionNodes(sid, st.leafID, st.nodes)
	historyIndex.Lock()
	if len(historyIndex.entries) >= 4096 {
		clear(historyIndex.entries)
	}
	historyIndex.entries[path] = indexedSummary{info, sum}
	historyIndex.Unlock()
	return sum, true
}

// ListWorkspaceSessions scans saved JSONL sessions for workspaceKey sorted newest-first.
func ListWorkspaceSessions(baseDir, workspaceKey string, limit int) ([]SessionSummary, error) {
	baseDir = defaultSessionBaseDir(baseDir)
	dir := filepath.Join(baseDir, hashShort(workspaceKey))
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []SessionSummary
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		sid := strings.TrimSuffix(e.Name(), ".jsonl")
		if !ValidSessionID(sid) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if sum, ok := cachedSummary(baseDir, workspaceKey, sid, filepath.Join(dir, e.Name()), info); ok {
			out = append(out, sum)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *SessionStore) load() error {
	f, err := os.Open(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			var n SessionNode
			if json.Unmarshal([]byte(trimmed), &n) == nil && n.ID != "" {
				if n.Kind == NodeMeta && n.MetaKind == "leaf" {
					if _, ok := s.byID[n.LeafID]; ok || n.LeafID == "" {
						s.leafID = n.LeafID
					}
				} else if n.Kind == NodeMeta && n.MetaKind == "micro_compact" {
					s.microCompactNodeID = n.CutoffNodeID
					s.microCompactOffset = n.CutoffOffset
				} else {
					s.byID[n.ID] = len(s.nodes)
					s.nodes = append(s.nodes, n)
					if n.Kind == NodeCompaction {
						s.microCompactNodeID = ""
						s.microCompactOffset = 0
					}
					if n.Kind != NodeMeta || (!strings.HasPrefix(n.MetaKind, "usage:") && n.MetaKind != "goal_state") {
						s.leafID = n.ID
					}
				}
			} else {
				s.corruptLines++
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func cloneMessage(m llm.Message) llm.Message {
	parts := make([]llm.ContentPart, len(m.Parts))
	for i, p := range m.Parts {
		parts[i] = p
		if len(p.Input) > 0 {
			parts[i].Input = append(json.RawMessage(nil), p.Input...)
		}
	}
	return llm.Message{Role: m.Role, Parts: parts}
}

func newSessionID() string {
	return time.Now().UTC().Format("20060102-150405") + "-" + randomHex(4)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func hashShort(s string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(s)))
	return hex.EncodeToString(sum[:8])
}
