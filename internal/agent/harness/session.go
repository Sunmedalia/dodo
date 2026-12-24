package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"dodo/internal/agent/llm"
)

// SessionNodeKind classifies nodes stored in the append-only session tree.
type SessionNodeKind string

const (
	NodeMeta       SessionNodeKind = "meta"
	NodeMessage    SessionNodeKind = "message"
	NodeCompaction SessionNodeKind = "compaction"
	NodeCheckpoint SessionNodeKind = "checkpoint"
)

// SessionNode is one immutable record in the workspace session tree (inspired by Pi).
// Branching is represented via ParentID so /fork and /rewind never destroy prior work.
type SessionNode struct {
	Task          *TaskState      `json:"task,omitempty"`
	Goal          *GoalState      `json:"goal,omitempty"`
	ID            string          `json:"id"`
	ParentID      string          `json:"parentId,omitempty"`
	Kind          SessionNodeKind `json:"kind"`
	Timestamp     time.Time       `json:"timestamp"`
	Mode          string          `json:"mode,omitempty"`
	Provider      string          `json:"provider,omitempty"`
	Model         string          `json:"model,omitempty"`
	Message       *llm.Message    `json:"message,omitempty"`
	Summary       string          `json:"summary,omitempty"`
	PreservedTail []llm.Message   `json:"preservedTail,omitempty"`
	CheckpointID  string          `json:"checkpointId,omitempty"`
	Label         string          `json:"label,omitempty"`
	MetaKind      string          `json:"metaKind,omitempty"`
	LeafID        string          `json:"leafId,omitempty"`
	CutoffNodeID  string          `json:"cutoffNodeId,omitempty"`
	CutoffOffset  int             `json:"cutoffOffset,omitempty"`
	Usage         *llm.Usage      `json:"usage,omitempty"`

	// Display-only estimate. Never add this value to billable Usage.
	EstimatedPromptTokens int `json:"estimatedPromptTokens,omitempty"`
}

// SessionSummary summarizes a saved session on disk for History browsing.
type SessionSummary struct {
	SessionID      string
	Title          string
	CustomTitle    bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
	NodeCount      int
	MessageCount   int
	TurnCount      int
	LeafID         string
	Provider       string
	Model          string
	Mode           string
	TotalCostUSD   float64
	PreviewSnippet string
}

// SessionPreviewEntry is one concise transcript item displayed in the History preview pane.
type SessionPreviewEntry struct {
	Role      string // "user" | "assistant" | "thinking" | "tool" | "compaction" | "checkpoint"
	Title     string
	Text      string
	Timestamp time.Time
	IsError   bool
}

type msgAnchor struct {
	nodeID string
	subIdx int
}

// SessionStore persists append-only JSONL branching session trees per workspace.
type SessionStore struct {
	active             []llm.Message
	activeAnchors      []msgAnchor
	activeTokens       []int
	projected          bool
	recovered          []llm.Message
	recoveredAnchors   []msgAnchor
	recoveredTokens    []int
	recoveredTotal     int
	recoveredValid     bool
	mu                 sync.Mutex
	dir                string
	sessionID          string
	path               string
	nodes              []SessionNode
	byID               map[string]int
	leafID             string
	microCompactNodeID string
	microCompactOffset int
	corruptLines       int
}

func (s *SessionStore) invalidateRecoveredLocked() {
	s.recoveredValid = false
	s.recovered = nil
	s.recoveredAnchors = nil
	s.recoveredTokens = nil
	s.recoveredTotal = 0
}

func (s *SessionStore) invalidateProjectionLocked() {
	s.projected = false
	s.active = nil
	s.activeAnchors = nil
	s.activeTokens = nil
	s.invalidateRecoveredLocked()
}

// CorruptLineCount returns the number of malformed JSONL lines skipped when loading the session.
func (s *SessionStore) CorruptLineCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.corruptLines
}

// ErrInvalidSessionID is returned when a session ID could escape its storage
// directory or otherwise fails the strict identifier format.
var ErrInvalidSessionID = errors.New("invalid session id (expected 1-64 chars of [A-Za-z0-9_-])")

var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidSessionID reports whether id is safe to embed in file system paths.
func ValidSessionID(id string) bool {
	return sessionIDPattern.MatchString(id)
}

func defaultSessionBaseDir(baseDir string) string {
	if baseDir != "" {
		return baseDir
	}
	ucd, err := os.UserConfigDir()
	if err != nil || ucd == "" {
		ucd = os.TempDir()
	}
	return filepath.Join(ucd, "Dodo", "agent-sessions")
}

// SessionExists reports whether a persisted session file exists for sessionID.
func SessionExists(baseDir, workspaceKey, sessionID string) (bool, error) {
	if !ValidSessionID(sessionID) {
		return false, ErrInvalidSessionID
	}
	p := filepath.Join(defaultSessionBaseDir(baseDir), hashShort(workspaceKey), sessionID+".jsonl")
	st, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return st.Mode().IsRegular(), nil
}

// OpenSessionStore initializes or loads a session JSONL file under baseDir.
func OpenSessionStore(baseDir, workspaceKey, sessionID string) (*SessionStore, error) {
	if strings.TrimSpace(sessionID) == "" {
		sessionID = newSessionID()
	} else if !ValidSessionID(sessionID) {
		return nil, ErrInvalidSessionID
	}
	baseDir = defaultSessionBaseDir(baseDir)
	wsHash := hashShort(workspaceKey)
	dir := filepath.Join(baseDir, wsHash)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create session dir: %w", err)
	}
	s := &SessionStore{
		dir:       dir,
		sessionID: sessionID,
		path:      filepath.Join(dir, sessionID+".jsonl"),
		byID:      make(map[string]int),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *SessionStore) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

func (s *SessionStore) Path() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.path
}

func (s *SessionStore) LeafID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.leafID
}

// HasNode reports whether nodeID exists in the tree ("" denotes the empty root).
func (s *SessionStore) HasNode(nodeID string) bool {
	if nodeID == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.byID[nodeID]
	return ok
}

func (s *SessionStore) SetLeaf(nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if nodeID != "" {
		if _, ok := s.byID[nodeID]; !ok {
			return fmt.Errorf("session node %q not found", nodeID)
		}
	}
	// Persist branch pointer before mutating in-memory leafID so a write failure
	// cannot leave memory and disk out of sync.
	if s.path != "" {
		meta := SessionNode{
			ID:        fmt.Sprintf("meta-%s", randomHex(4)),
			Kind:      NodeMeta,
			MetaKind:  "leaf",
			LeafID:    nodeID,
			Timestamp: time.Now().UTC(),
		}
		if err := appendSessionRecord(s.path, meta, true); err != nil {
			return fmt.Errorf("persist branch pointer: %w", err)
		}
	}
	s.invalidateProjectionLocked()
	s.leafID = nodeID
	return nil
}

// SetMicroCompactCutoff persists the active branch's Stage-1 micro-compaction
// boundary (node ID + sub-index within that node) as non-branch-advancing
// metadata so session reloads preserve the exact pruned prefix even across
// NodeCompaction preserved tails and recoverToolResults repairs.
func (s *SessionStore) SetMicroCompactCutoff(cutoffNodeID string, cutoffOffset int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cutoffNodeID == "" {
		cutoffOffset = 0
	}
	if s.microCompactNodeID == cutoffNodeID && s.microCompactOffset == cutoffOffset {
		return nil
	}
	if s.path != "" {
		meta := SessionNode{
			ID:           fmt.Sprintf("meta-%s", randomHex(4)),
			Kind:         NodeMeta,
			MetaKind:     "micro_compact",
			CutoffNodeID: cutoffNodeID,
			CutoffOffset: cutoffOffset,
			Timestamp:    time.Now().UTC(),
		}
		if err := appendSessionRecord(s.path, meta, false); err != nil {
			return fmt.Errorf("persist micro-compact cutoff: %w", err)
		}
	}
	s.microCompactNodeID = cutoffNodeID
	s.microCompactOffset = cutoffOffset
	return nil
}

// MicroCompactCutoffAnchor returns the last persisted (nodeID, subOffset) cutoff anchor.
func (s *SessionStore) MicroCompactCutoffAnchor() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.microCompactNodeID, s.microCompactOffset
}

// CutoffAnchorAtMessageIndex returns the exact post-recovery (nodeID, subOffset)
// anchor of the last pruned message (cutoff-1) in ActiveMessages().
func (s *SessionStore) CutoffAnchorAtMessageIndex(cutoff int) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cutoff <= 0 {
		return "", 0
	}
	s.ensureRecoveredLocked()
	anchors := s.recoveredAnchors
	if cutoff > len(anchors) {
		cutoff = len(anchors)
	}
	if cutoff <= 0 {
		return "", 0
	}
	a := anchors[cutoff-1]
	return a.nodeID, a.subIdx
}

// ResolveMicroCompactCutoffIndex maps a persisted (nodeID, subOffset) cutoff
// anchor back to its exact message slice cutoff index in ActiveMessages().
func (s *SessionStore) ResolveMicroCompactCutoffIndex(cutoffNodeID string, cutoffOffset int) int {
	if cutoffNodeID == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureRecoveredLocked()
	for i, a := range s.recoveredAnchors {
		if a.nodeID == cutoffNodeID && a.subIdx == cutoffOffset {
			return i + 1
		}
	}
	return 0
}

func (s *SessionStore) Append(node SessionNode) (SessionNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if node.ID == "" {
		node.ID = fmt.Sprintf("n%d-%s", len(s.nodes)+1, randomHex(3))
	}
	if node.ParentID == "" && s.leafID != "" {
		node.ParentID = s.leafID
	}
	if node.Timestamp.IsZero() {
		node.Timestamp = time.Now().UTC()
	}
	durable := node.Kind == NodeCompaction || node.Kind == NodeCheckpoint
	if err := appendSessionRecord(s.path, node, durable); err != nil {
		return node, err
	}
	s.byID[node.ID] = len(s.nodes)
	s.nodes = append(s.nodes, node)
	if node.Kind == NodeMeta && (strings.HasPrefix(node.MetaKind, "usage:") || node.MetaKind == "micro_compact" || node.MetaKind == "goal_state") {
		if node.MetaKind == "micro_compact" {
			s.microCompactNodeID = node.CutoffNodeID
			s.microCompactOffset = node.CutoffOffset
		}
		return node, nil
	}
	if node.ParentID != s.leafID || node.Kind == NodeCompaction {
		s.invalidateProjectionLocked()
		if node.Kind == NodeCompaction {
			s.microCompactNodeID = ""
			s.microCompactOffset = 0
		}
	} else if s.projected && node.Kind == NodeMessage && node.Message != nil {
		cloned := cloneMessage(*node.Message)
		s.active = append(s.active, cloned)
		s.activeAnchors = append(s.activeAnchors, msgAnchor{nodeID: node.ID, subIdx: 0})
		s.activeTokens = append(s.activeTokens, llm.EstimateMessageTokens(cloned))
		s.invalidateRecoveredLocked()
	}
	s.leafID = node.ID
	return node, nil
}

// IsOmittedImagePlaceholder reports whether text is the session-log placeholder
// written by sanitizeMessageForDisk when omitting raw base64 image payloads.
func IsOmittedImagePlaceholder(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "[Attached image (") && strings.HasSuffix(t, ") omitted from session log]")
}

// ExtractUserPromptText returns the actual user prompt text from a RoleUser
// message's parts, skipping trailing omitted-image placeholders written by
// sanitizeMessageForDisk so titles, previews, rewind points, and replayed
// transcripts recover the real prompt even for older persisted JSONL logs.
func ExtractUserPromptText(parts []llm.ContentPart) string {
	fallback := ""
	for i := len(parts) - 1; i >= 0; i-- {
		p := parts[i]
		if p.Type != "text" || strings.TrimSpace(p.Text) == "" {
			continue
		}
		if isRuntimeStateUpdateText(p.Text) {
			continue
		}
		if IsOmittedImagePlaceholder(p.Text) {
			if fallback == "" {
				fallback = p.Text
			}
			continue
		}
		return p.Text
	}
	return fallback
}

func sanitizeMessageForDisk(msg llm.Message) (llm.Message, bool) {
	hasImage := false
	for _, p := range msg.Parts {
		if len(p.Images) > 0 || (p.Type == "image" && p.Data != "") {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return msg, false
	}
	parts := make([]llm.ContentPart, len(msg.Parts))
	for i, p := range msg.Parts {
		if p.Type == "image" && p.Data != "" {
			mime := p.MimeType
			if mime == "" {
				mime = "image"
			}
			parts[i] = llm.ContentPart{
				Type: "text",
				Text: fmt.Sprintf("[Attached image (%s) omitted from session log]", mime),
			}
			continue
		}
		// Keep the tool result and its textual summary, never the image payload.
		if len(p.Images) > 0 {
			p.Text += fmt.Sprintf("\n[%d attached image(s) omitted from session log]", len(p.Images))
			p.Images = nil
		}
		parts[i] = p
	}
	msg.Parts = parts
	return msg, true
}

func sanitizeNodeForDisk(node SessionNode) SessionNode {
	if node.Message != nil {
		if sanitized, changed := sanitizeMessageForDisk(*node.Message); changed {
			node.Message = &sanitized
		}
	}
	if len(node.PreservedTail) > 0 {
		var tailCopy []llm.Message
		for i, m := range node.PreservedTail {
			if sanitized, changed := sanitizeMessageForDisk(m); changed {
				if tailCopy == nil {
					tailCopy = append([]llm.Message(nil), node.PreservedTail...)
				}
				tailCopy[i] = sanitized
			}
		}
		if tailCopy != nil {
			node.PreservedTail = tailCopy
		}
	}
	return node
}

func appendSessionRecord(path string, node SessionNode, durable bool) (err error) {
	raw, err := json.Marshal(sanitizeNodeForDisk(node))
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, f.Close())
	}()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if size := info.Size(); size > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], size-1); err != nil {
			return err
		}
		// Isolate an interrupted record from the next append. A complete
		// record without a newline also stays readable.
		if last[0] != '\n' {
			raw = append([]byte{'\n'}, raw...)
		}
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		return err
	}
	if durable {
		return f.Sync()
	}
	return nil
}
