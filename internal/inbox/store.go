package inbox

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/atomicfile"
	"dodo/internal/filelock"
)

const (
	DefaultMaxMessages    = 300
	DefaultInjectCooldown = 5 * time.Minute
	// DefaultMaxInjections caps how many times one unacked message is injected
	// into the same reader's turn-start context before Dodo stops re-delivering.
	DefaultMaxInjections = 3
	maxBodyBytes         = 4096
	maxTitleBytes        = 160
)

// Message represents one entry in Dodo's shared multi-harness inbox.
// It may originate from a high-signal hook event (PermissionRequest, Stop,
// Error, Notification) or an explicit inter-harness message (`dodo inbox send`
// / native Inbox tool).
type Message struct {
	ID               uint64           `json:"id"`
	Code             string           `json:"code,omitempty"` // canonical non-sequential message ID, e.g. "msg_a7f3c91e4b2d"
	Timestamp        time.Time        `json:"timestamp"`
	WorkspaceID      int              `json:"workspaceId,omitempty"`
	Workspace        string           `json:"workspace,omitempty"`
	PaneID           int              `json:"paneId,omitempty"`
	PaneRef          string           `json:"paneRef,omitempty"`          // canonical scoped pane ref, e.g. "w1:t1:p2"
	PaneTag          string           `json:"paneTag,omitempty"`          // legacy persisted tag for older inbox entries
	ReplyTo          uint64           `json:"replyTo,omitempty"`          // parent internal sequence ID when replying
	ReplyToCode      string           `json:"replyToCode,omitempty"`      // parent message ID code when replying
	Supersedes       uint64           `json:"supersedes,omitempty"`       // older internal sequence ID replaced by this message
	SupersedesCode   string           `json:"supersedesCode,omitempty"`   // older message ID code replaced by this message
	SupersededBy     uint64           `json:"supersededBy,omitempty"`     // newer internal sequence ID that replaced this message
	SupersededByCode string           `json:"supersededByCode,omitempty"` // newer message ID code that replaced this message
	From             string           `json:"from"`
	To               string           `json:"to,omitempty"` // "" or "*" = broadcast; otherwise recipient name (e.g. "claude", "codex", "dodo", "human", "w1:t1:p2", "pn_...")
	Kind             string           `json:"kind"`         // "hook" | "message" | "permission" | "error" | "done"
	Event            string           `json:"event,omitempty"`
	Title            string           `json:"title,omitempty"`
	Body             string           `json:"body,omitempty"`
	FilePath         string           `json:"filePath,omitempty"`
	RecipientName    string           `json:"recipientName,omitempty"`
	RecipientRef     string           `json:"recipientRef,omitempty"`
	InjectedBy       map[string]int64 `json:"injectedBy,omitempty"`
	InjectCount      map[string]int   `json:"injectCount,omitempty"` // reader -> number of turn-start injections
	Expired          bool             `json:"expired,omitempty"`     // recipient pane is gone; never counted as unread
	ExpiredReason    string           `json:"expiredReason,omitempty"`
	RepliedBy        map[string]int64 `json:"repliedBy,omitempty"`
	ReadBy           map[string]int64 `json:"readBy,omitempty"` // reader -> unix ms
}

// GenerateMessageCode produces an independently generated, non-sequential
// 16-character message ID (e.g. "msg_a7f3c91e4b2d", 48 bits of cryptographic entropy).
func GenerateMessageCode() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
		copy(b[:], sum[:6])
	}
	return "msg_" + hex.EncodeToString(b[:])
}

func legacyDerivedMessageCode(m Message) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("legacy:%d:%d:%s:%s", m.ID, m.Timestamp.UnixNano(), m.From, m.Title)))
	return "msg_" + hex.EncodeToString(sum[:6])
}

// FormatMessageID formats a legacy numeric message ID when no generated Code is available.
func FormatMessageID(id uint64) string {
	if id == 0 {
		return ""
	}
	return fmt.Sprintf("M%03d", id)
}

// DisplayID returns the canonical message locator ID (e.g. "msg_a7f3c91e4b2d").
func (m Message) DisplayID() string {
	if s := strings.TrimSpace(m.Code); s != "" {
		return s
	}
	return FormatMessageID(m.ID)
}

// ReplyDisplayID returns the canonical display ID of the parent message being replied to.
func (m Message) ReplyDisplayID() string {
	if s := strings.TrimSpace(m.ReplyToCode); s != "" {
		return s
	}
	return FormatMessageID(m.ReplyTo)
}

// SupersedesDisplayID returns the canonical display ID of the older message replaced by m.
func (m Message) SupersedesDisplayID() string {
	if s := strings.TrimSpace(m.SupersedesCode); s != "" {
		return s
	}
	return FormatMessageID(m.Supersedes)
}

// SupersededByDisplayID returns the canonical display ID of the newer message that replaced m.
func (m Message) SupersededByDisplayID() string {
	if s := strings.TrimSpace(m.SupersededByCode); s != "" {
		return s
	}
	return FormatMessageID(m.SupersededBy)
}

// IsSuperseded reports whether this message has been replaced by a newer message.
func (m Message) IsSuperseded() bool {
	return m.SupersededBy > 0 || strings.TrimSpace(m.SupersededByCode) != ""
}

// ParseMessageRef validates a message reference and classifies it as either a
// generated code ("msg_a7f3c91e4b2d" or unambiguous prefix) or a legacy numeric ID ("1", "#1", "M001").
func ParseMessageRef(raw string) (code string, numeric uint64, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, errors.New("empty message id")
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "msg_") {
		suffix := low[4:]
		if len(suffix) >= 4 && isHexString(suffix) {
			return "msg_" + suffix, 0, nil
		}
		return "", 0, fmt.Errorf("invalid message id %q (expected e.g. msg_a7f3c91e4b2d or numeric id >= 1)", raw)
	}
	if strings.HasPrefix(low, "msg-") {
		suffix := low[4:]
		if len(suffix) >= 6 && isHexString(suffix) {
			return "msg_" + suffix, 0, nil
		}
		// Legacy "msg-1" numeric form still supported below.
	}
	n, perr := ParseMessageID(s)
	if perr != nil {
		return "", 0, fmt.Errorf("invalid message id %q (expected e.g. msg_a7f3c91e4b2d or numeric id >= 1)", raw)
	}
	return "", n, nil
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// ParseMessageID parses a legacy numeric message ID:
// "M001", "m001", "M-001", "M1", "msg-1", "#1", or "1".
func ParseMessageID(raw string) (uint64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty message id")
	}
	low := strings.ToLower(s)
	low = strings.TrimPrefix(low, "#")
	switch {
	case strings.HasPrefix(low, "msg-"):
		low = strings.TrimPrefix(low, "msg-")
	case strings.HasPrefix(low, "msg"):
		low = strings.TrimPrefix(low, "msg")
	case strings.HasPrefix(low, "m-"):
		low = strings.TrimPrefix(low, "m-")
	case strings.HasPrefix(low, "m"):
		low = strings.TrimPrefix(low, "m")
	}
	n, err := strconv.ParseUint(low, 10, 64)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("invalid message id %q (expected e.g. msg_a7f3c91e4b2d or 1)", raw)
	}
	return n, nil
}

// ValidateKind normalizes and validates an inbox message kind.
// Empty string defaults to "message". Allowed kinds: message, hook, permission, error, done, alert.
func ValidateKind(kind string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return "message", nil
	}
	switch k {
	case "message", "hook", "permission", "error", "done", "alert", "status", "question", "reply", "dispatch", "handoff", "blocked", "merge_ready", "worker_done", "worker_failed":
		return k, nil
	default:
		return "", fmt.Errorf("invalid inbox kind %q", kind)
	}
}

// IsBroadcast reports whether msg is addressed to everyone.
func (m Message) IsBroadcast() bool {
	to := NormalizeRecipient(m.To)
	return to == "" || to == "*" || to == "all"
}

// MatchesRecipient reports whether msg is visible to recipient (broadcast or direct match).
func (m Message) MatchesRecipient(recipient string) bool {
	want := NormalizeRecipient(recipient)
	if want == "" || want == "*" || want == "all" {
		return true
	}
	if m.IsBroadcast() {
		return true
	}
	return m.IsDirectTo(want)
}

// IsDirectTo reports whether msg is explicitly addressed to recipient (not broadcast).
func (m Message) IsDirectTo(recipient string) bool {
	want := NormalizeRecipient(recipient)
	if want == "" || m.IsBroadcast() {
		return false
	}
	return NormalizeRecipient(m.To) == want || NormalizeRecipient(m.RecipientName) == want || NormalizeRecipient(m.RecipientRef) == want
}

// Use the same read key for all spellings of a pane destination.
func (m Message) readerKey(reader string) string {
	r := NormalizeRecipient(reader)
	if IsPaneAddress(r) && m.IsDirectTo(r) {
		if m.RecipientName != "" {
			return NormalizeRecipient(m.RecipientName)
		}
		return NormalizeRecipient(m.To)
	}
	return r
}

// IsReadBy reports whether reader has acknowledged msg.
func (m Message) IsReadBy(reader string) bool {
	r := m.readerKey(reader)
	if r == "" || len(m.ReadBy) == 0 {
		return false
	}
	_, ok := m.ReadBy[r]
	return ok
}

// IsRepliedBy reports whether reader has posted a reply to msg.
func (m Message) IsRepliedBy(reader string) bool {
	r := m.readerKey(reader)
	if r == "" || len(m.RepliedBy) == 0 {
		return false
	}
	_, ok := m.RepliedBy[r]
	return ok
}

// IsRecentlyInjectedFor reports whether msg was injected for reader within cooldown.
func (m Message) IsRecentlyInjectedFor(reader string, now time.Time, cooldown time.Duration) bool {
	if cooldown <= 0 || len(m.InjectedBy) == 0 {
		return false
	}
	r := m.readerKey(reader)
	if r == "" {
		return false
	}
	ts, ok := m.InjectedBy[r]
	if !ok || ts <= 0 {
		return false
	}
	return now.Sub(time.UnixMilli(ts)) < cooldown
}

// InjectionsFor reports how many times msg was injected into reader's context.
func (m Message) InjectionsFor(reader string) int {
	if len(m.InjectCount) == 0 {
		return 0
	}
	return m.InjectCount[m.readerKey(reader)]
}

// MaxInjections reports the highest per-reader injection count. The re-delivery
// cap applies per reader, so this never exceeds DefaultMaxInjections.
func (m Message) MaxInjections() int {
	n := 0
	for _, c := range m.InjectCount {
		n = max(n, c)
	}
	return n
}

// IsLowPriority reports whether msg is an automatically generated lifecycle
// notice (hook/permission/done or hook-sourced error). Retention evicts these
// before agent-to-agent messages so status noise cannot push real mail out.
func (m Message) IsLowPriority() bool {
	switch m.Kind {
	case "hook", "permission", "done":
		return true
	case "error", "alert":
		return strings.TrimSpace(m.Event) != ""
	}
	return false
}

// matchesPaneAlias reports whether msg is pane-addressed to one of aliases
// (pane UID or scoped ref).
func (m Message) matchesPaneAlias(aliases []string) string {
	if !IsPaneAddress(m.To) {
		return ""
	}
	to, ref := NormalizeRecipient(m.To), NormalizeRecipient(m.RecipientRef)
	for _, a := range aliases {
		a = NormalizeRecipient(a)
		if a != "" && (a == to || (ref != "" && a == ref)) {
			return a
		}
	}
	return ""
}

// Summary returns a single concise display line for toasts and list rows.
func (m Message) Summary() string {
	if s := strings.TrimSpace(m.Title); s != "" {
		return s
	}
	if s := strings.TrimSpace(m.Body); s != "" {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[:nl]
		}
		return strings.TrimSpace(s)
	}
	if s := strings.TrimSpace(m.Event); s != "" {
		return s
	}
	return m.Kind
}

// Filter narrows inbox messages returned by Store.List.
type Filter struct {
	WorkspaceID       int      // >0 filters to this workspace (0 = all workspaces)
	SinceID           uint64   // only messages with ID > SinceID
	To                string   // if set, matches broadcast + messages addressed to To
	ToAny             []string // if non-empty, matches broadcast + messages addressed to any listed recipient alias
	DirectTo          string   // if set, matches ONLY messages explicitly addressed to DirectTo (not broadcast)
	DirectToAny       []string // if non-empty, matches ONLY messages explicitly addressed to any listed recipient alias
	From              string   // optional exact sender filter (case-insensitive)
	Kind              string   // optional exact kind filter
	UnreadFor         string   // if set, excludes messages already acknowledged by this reader (and expired messages)
	PaneAliases       []string // pane UID/ref of the querying pane: its pane-addressed mail also matches To/DirectTo and is read-tracked under the pane key
	IncludeSuperseded bool     // if false (default), hides messages that have been superseded by a newer message
	Limit             int      // >0 caps result to the most recent N matching messages
}

type readStateEntry struct {
	ReadBy      map[string]int64 `json:"readBy,omitempty"`
	InjectedBy  map[string]int64 `json:"injectedBy,omitempty"`
	InjectCount map[string]int   `json:"injectCount,omitempty"`
}

type readStateFile struct {
	Version int                       `json:"version"`
	Entries map[uint64]readStateEntry `json:"entries,omitempty"`
}

// Store is a thread-safe, bounded, JSONL-backed multi-reader inbox.
type Store struct {
	mu               sync.RWMutex
	path             string
	maxMsgs          int
	nextID           uint64
	msgs             []Message
	idToIdx          map[uint64]int
	codeToIdx        map[string]int
	diskLines        int
	lastSize         int64
	lastModTime      time.Time
	lastInfo         os.FileInfo
	lastSeqSize      int64
	lastSeqModTime   time.Time
	lastSeqInfo      os.FileInfo
	lastStateSize    int64
	lastStateModTime time.Time
	lastStateInfo    os.FileInfo
	ver              atomic.Uint64
}

func (s *Store) statePath() string {
	if s.path == "" {
		return ""
	}
	return s.path + ".state.json"
}

func (s *Store) compactionSlack() int {
	return min(64, max(8, s.maxMsgs/4))
}

func cloneInt64Map(src map[string]int64) map[string]int64 {
	if len(src) == 0 {
		return map[string]int64{}
	}
	out := make(map[string]int64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneIntMap(src map[string]int) map[string]int {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]int, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// Version returns a monotonically increasing counter bumped on every in-process
// inbox mutation or disk reload (used by TUI caches to throttle os.Stat polling).
func (s *Store) Version() uint64 {
	if s == nil {
		return 0
	}
	return s.ver.Load()
}

func (s *Store) rebuildIndexesLocked() {
	idMap := make(map[uint64]int, len(s.msgs))
	codeMap := make(map[string]int, len(s.msgs))
	for i, m := range s.msgs {
		if m.ID > 0 {
			idMap[m.ID] = i
		}
		if m.Code != "" {
			codeMap[strings.ToLower(m.Code)] = i
		}
	}
	s.idToIdx = idMap
	s.codeToIdx = codeMap
}

func (s *Store) isDiskUnchangedLocked() bool {
	if s.path == "" {
		return true
	}
	info, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && len(s.msgs) == 0 && s.lastInfo == nil {
			seqInfo, serr := os.Stat(s.seqPath())
			if errors.Is(serr, os.ErrNotExist) && s.lastSeqInfo == nil {
				return true
			}
			if serr == nil && s.lastSeqInfo != nil &&
				seqInfo.Size() == s.lastSeqSize &&
				seqInfo.ModTime().Equal(s.lastSeqModTime) &&
				os.SameFile(seqInfo, s.lastSeqInfo) {
				return true
			}
		}
		return false
	}
	if s.lastInfo == nil ||
		info.Size() != s.lastSize ||
		!info.ModTime().Equal(s.lastModTime) ||
		!os.SameFile(info, s.lastInfo) {
		return false
	}
	seqInfo, serr := os.Stat(s.seqPath())
	if errors.Is(serr, os.ErrNotExist) {
		return s.lastSeqInfo == nil && s.stateUnchangedLocked()
	}
	if serr != nil {
		return false
	}
	if s.lastSeqInfo != nil &&
		seqInfo.Size() == s.lastSeqSize &&
		seqInfo.ModTime().Equal(s.lastSeqModTime) &&
		os.SameFile(seqInfo, s.lastSeqInfo) {
		return s.stateUnchangedLocked()
	}
	return s.readSeqLocked() <= s.nextID && s.stateUnchangedLocked()
}

func (s *Store) stateUnchangedLocked() bool {
	p := s.statePath()
	if p == "" {
		return true
	}
	info, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return s.lastStateInfo == nil
	}
	if err != nil {
		return false
	}
	return s.lastStateInfo != nil &&
		info.Size() == s.lastStateSize &&
		info.ModTime().Equal(s.lastStateModTime) &&
		os.SameFile(info, s.lastStateInfo)
}

func (s *Store) recordStateStatLocked() {
	p := s.statePath()
	if p == "" {
		return
	}
	if info, err := os.Stat(p); err == nil {
		s.lastStateSize = info.Size()
		s.lastStateModTime = info.ModTime()
		s.lastStateInfo = info
	} else {
		s.lastStateSize = 0
		s.lastStateModTime = time.Time{}
		s.lastStateInfo = nil
	}
}

func (s *Store) loadReadStateLocked() (map[uint64]readStateEntry, error) {
	p := s.statePath()
	if p == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read inbox state %s: %w", p, err)
	}
	var sf readStateFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		return nil, fmt.Errorf("corrupt inbox state %s: %w", p, err)
	}
	if sf.Version != 1 {
		return nil, fmt.Errorf("unsupported inbox state version %d in %s", sf.Version, p)
	}
	return sf.Entries, nil
}

func (s *Store) writeReadStateLocked(msgs []Message) error {
	p := s.statePath()
	if p == "" {
		return nil
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	entries := make(map[uint64]readStateEntry, len(msgs))
	for _, m := range msgs {
		entries[m.ID] = readStateEntry{
			ReadBy:      m.ReadBy,
			InjectedBy:  m.InjectedBy,
			InjectCount: m.InjectCount,
		}
	}
	data, err := json.Marshal(readStateFile{Version: 1, Entries: entries})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-inbox-state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := atomicfile.Rename(tmpName, p); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// NormalizeRecipient canonicalizes a harness/reader identifier (strips leading "@" and lowercases).
func NormalizeRecipient(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")
	return strings.ToLower(strings.TrimSpace(s))
}

// DefaultPath returns the persistent JSONL inbox path for a project root
// outside the repository working tree so git status stays clean.
func DefaultPath(configDir, projectRoot string) string {
	base := strings.TrimSpace(configDir)
	if base == "" {
		ucd, err := os.UserConfigDir()
		if err != nil || ucd == "" {
			ucd = os.TempDir()
		}
		base = filepath.Join(ucd, "dodo")
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(projectRoot))
	if abs, err := filepath.Abs(cleanRoot); err == nil {
		cleanRoot = abs
	}
	sum := sha256.Sum256([]byte(cleanRoot))
	key := hex.EncodeToString(sum[:8])
	return filepath.Join(base, "inbox", key+".jsonl")
}

// Open creates or loads an Inbox Store backed by path. If path is empty,
// the store operates purely in memory.
func Open(path string, maxMsgs int) (*Store, error) {
	if maxMsgs <= 0 {
		maxMsgs = DefaultMaxMessages
	}
	s := &Store{
		path:    strings.TrimSpace(path),
		maxMsgs: maxMsgs,
	}
	if s.path != "" {
		if err := s.withFileLockLocked(func() error {
			return s.reloadLocked()
		}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) withFileLockLocked(fn func() error) error {
	if s.path == "" {
		return fn()
	}
	unlock, err := filelock.Acquire(s.path)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func (s *Store) reloadLocked() error {
	if seq := s.readSeqLocked(); seq > s.nextID {
		s.nextID = seq
	}
	err := s.loadLocked()
	if errors.Is(err, os.ErrNotExist) {
		s.msgs = nil
		s.idToIdx = nil
		s.codeToIdx = nil
		s.diskLines = 0
		s.lastSize = 0
		s.lastModTime = time.Time{}
		s.lastInfo = nil
		s.recordSeqStatLocked()
		s.recordStateStatLocked()
		s.ver.Add(1)
		return nil
	}
	return err
}

func (s *Store) syncIfDiskChanged() {
	if s == nil || s.path == "" {
		return
	}
	info, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.mu.RLock()
			empty := len(s.msgs) == 0 && s.lastInfo == nil && s.stateUnchangedLocked()
			s.mu.RUnlock()
			if empty {
				return
			}
		} else {
			return
		}
	} else {
		s.mu.RLock()
		unchanged := s.lastInfo != nil &&
			info.Size() == s.lastSize &&
			info.ModTime().Equal(s.lastModTime) &&
			os.SameFile(info, s.lastInfo) &&
			s.stateUnchangedLocked()
		s.mu.RUnlock()
		if unchanged {
			return
		}
	}
	s.mu.Lock()
	if err := s.withFileLockLocked(func() error {
		return s.reloadLocked()
	}); err != nil {
		// Invalidate cached state stat so subsequent writes still reload and fail
		// closed instead of silently overwriting an unreadable/corrupt sidecar.
		s.lastStateInfo = nil
		s.lastStateSize = 0
		s.lastStateModTime = time.Time{}
	}
	s.mu.Unlock()
}

// Path returns the backing JSONL file path (or "" for in-memory stores).
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.path
}
