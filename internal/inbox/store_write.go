package inbox

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/atomicfile"
	"dodo/internal/textutil"
)

// Post appends a message to the inbox, enforces retention bounds, and persists to disk.
func (s *Store) Post(msg Message) (Message, error) {
	if s == nil {
		return Message{}, errors.New("inbox store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var saved Message
	err := s.withFileLockLocked(func() error {
		if s.path != "" && !s.isDiskUnchangedLocked() {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		if s.nextID == ^uint64(0) {
			return errors.New("inbox sequence exhausted")
		}
		nextID := s.nextID + 1
		msg.ID = nextID
		if strings.TrimSpace(msg.Code) == "" {
			for {
				cand := GenerateMessageCode()
				if _, exists := s.codeToIdx[cand]; !exists {
					msg.Code = cand
					break
				}
			}
		} else {
			msg.Code = strings.ToLower(strings.TrimSpace(msg.Code))
		}
		if strings.TrimSpace(msg.ReplyToCode) != "" {
			pid, rerr := s.resolveIDLocked(msg.ReplyToCode)
			if rerr != nil {
				return rerr
			}
			msg.ReplyTo = pid
			msg.ReplyToCode = ""
			if idx, ok := s.idToIdx[pid]; ok {
				msg.ReplyToCode = s.msgs[idx].DisplayID()
			}
		} else if msg.ReplyTo > 0 {
			idx, ok := s.idToIdx[msg.ReplyTo]
			if !ok {
				return fmt.Errorf("inbox message %s not found", FormatMessageID(msg.ReplyTo))
			}
			msg.ReplyToCode = s.msgs[idx].DisplayID()
		}
		var supersededTarget *Message
		if strings.TrimSpace(msg.SupersedesCode) != "" {
			sid, serr := s.resolveIDLocked(msg.SupersedesCode)
			if serr != nil {
				return serr
			}
			msg.Supersedes = sid
			msg.SupersedesCode = ""
			if idx, ok := s.idToIdx[sid]; ok {
				msg.SupersedesCode = s.msgs[idx].DisplayID()
				cp := s.msgs[idx]
				supersededTarget = &cp
			}
		} else if msg.Supersedes > 0 {
			idx, ok := s.idToIdx[msg.Supersedes]
			if !ok {
				return fmt.Errorf("inbox message %s not found", FormatMessageID(msg.Supersedes))
			}
			msg.SupersedesCode = s.msgs[idx].DisplayID()
			cp := s.msgs[idx]
			supersededTarget = &cp
		}
		if msg.Timestamp.IsZero() {
			msg.Timestamp = time.Now().UTC()
		}
		if msg.From != "" && !ValidIdentity(msg.From) {
			return fmt.Errorf("invalid inbox sender %q", msg.From)
		}
		if msg.To != "" && msg.To != "*" && !ValidIdentity(msg.To) {
			return fmt.Errorf("invalid inbox recipient %q", msg.To)
		}
		msg.Sanitize()
		msg.From = strings.TrimSpace(msg.From)
		if msg.From == "" {
			msg.From = "unknown"
		}
		if supersededTarget != nil {
			if supersededTarget.IsSuperseded() {
				by := supersededTarget.SupersededByDisplayID()
				return fmt.Errorf("message %s is already superseded by %s; supersede %s instead", supersededTarget.DisplayID(), by, by)
			}
			senderNorm := NormalizeRecipient(msg.From)
			origNorm := NormalizeRecipient(supersededTarget.From)
			samePane := msg.PaneRef != "" && supersededTarget.PaneRef != "" && strings.EqualFold(msg.PaneRef, supersededTarget.PaneRef)
			if senderNorm != "human" && senderNorm != origNorm && !samePane {
				return fmt.Errorf("cannot supersede message %s sent by %s", supersededTarget.DisplayID(), supersededTarget.From)
			}
		}
		msg.To = NormalizeRecipient(msg.To)
		if msg.To == "" || msg.To == "all" {
			msg.To = "*"
		}
		kind, err := ValidateKind(msg.Kind)
		if err != nil {
			return err
		}
		msg.Kind = kind
		msg.Title = truncateUTF8(strings.TrimSpace(msg.Title), maxTitleBytes)
		msg.Body = truncateUTF8(strings.TrimSpace(msg.Body), maxBodyBytes)
		msg.FilePath = strings.TrimSpace(msg.FilePath)
		msg.Event = strings.TrimSpace(msg.Event)
		if msg.ReadBy == nil {
			msg.ReadBy = map[string]int64{}
		}
		// Two panes can run the same agent. A sender-name ack on a
		// pane-addressed message could hide it from the intended recipient.
		if sender := NormalizeRecipient(msg.From); sender != "" && (!IsPaneAddress(msg.To) || (msg.RecipientName != "" && !msg.IsDirectTo(sender))) {
			msg.ReadBy[sender] = msg.Timestamp.UnixMilli()
		}

		candidate := make([]Message, len(s.msgs)+1)
		copy(candidate, s.msgs)
		candidate[len(s.msgs)] = cloneMessage(msg)
		rewrite := false
		if msg.ReplyTo > 0 {
			if i, ok := s.idToIdx[msg.ReplyTo]; ok {
				parent := cloneMessage(candidate[i])
				if parent.RepliedBy == nil {
					parent.RepliedBy = map[string]int64{}
				}
				parent.RepliedBy[NormalizeRecipient(msg.From)] = msg.Timestamp.UnixMilli()
				candidate[i] = parent
				rewrite = true
			}
		}
		if msg.Supersedes > 0 {
			if i, ok := s.idToIdx[msg.Supersedes]; ok {
				old := cloneMessage(candidate[i])
				old.SupersededBy = msg.ID
				old.SupersededByCode = msg.Code
				candidate[i] = old
				rewrite = true
			}
		}
		trimmed := false
		if len(candidate) > s.maxMsgs {
			candidate = trimRetention(candidate, s.maxMsgs)
			trimmed = true
		}
		nextDiskLines := s.diskLines + 1
		if nextDiskLines >= s.maxMsgs+s.compactionSlack() {
			rewrite = true
		}

		if s.path != "" {
			if rewrite {
				if err := s.rewriteMsgsLocked(candidate); err != nil {
					return err
				}
				nextDiskLines = len(candidate)
			} else {
				if err := s.appendFileLocked(msg); err != nil {
					return err
				}
			}
			if err := s.writeSeqLocked(nextID); err != nil {
				return err
			}
		}
		s.diskLines = nextDiskLines
		s.nextID = nextID
		s.msgs = candidate
		if trimmed || s.idToIdx == nil || s.codeToIdx == nil {
			s.rebuildIndexesLocked()
		} else {
			idx := len(s.msgs) - 1
			s.idToIdx[msg.ID] = idx
			if msg.Code != "" {
				s.codeToIdx[strings.ToLower(msg.Code)] = idx
			}
		}
		if s.path != "" {
			s.recordDiskStatLocked()
		}
		s.ver.Add(1)
		saved = cloneMessage(msg)
		return nil
	})
	return saved, err
}

// Unack removes reader's read acknowledgement for the given message IDs.
func (s *Store) Unack(reader string, ids []uint64) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	return s.SetRead(ReadChange{Reader: reader, IDs: ids, Unread: true})
}

// DeleteAvailable skips bad or stale references only when explicitly requested.
func (s *Store) DeleteAvailable(refs []string) (int, []string, error) {
	if s == nil {
		return 0, nil, errors.New("inbox store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	var skipped []string
	err := s.withFileLockLocked(func() error {
		if s.path != "" {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		idSet := make(map[uint64]bool, len(refs))
		for _, ref := range refs {
			id, err := s.resolveIDLocked(ref)
			if err != nil {
				skipped = append(skipped, ref)
				continue
			}
			idSet[id] = true
		}
		if len(idSet) == 0 {
			return errors.New("no valid inbox message IDs to delete")
		}
		kept := make([]Message, 0, len(s.msgs))
		for _, m := range s.msgs {
			if idSet[m.ID] {
				removed++
				continue
			}
			kept = append(kept, cloneMessage(m))
		}
		if removed > 0 && s.path != "" {
			if err := s.rewriteMsgsLocked(kept); err != nil {
				removed = 0
				return err
			}
			if s.nextID > 0 {
				_ = s.writeSeqLocked(s.nextID)
			}
		}
		if removed > 0 {
			s.msgs = kept
			s.rebuildIndexesLocked()
			if s.path != "" {
				s.recordDiskStatLocked()
			}
			s.ver.Add(1)
		}
		return nil
	})
	return removed, skipped, err
}

// Delete permanently removes specific messages by ID and persists the update.
func (s *Store) Delete(ids []uint64) (int, error) {
	if s == nil || len(ids) == 0 {
		return 0, nil
	}
	idSet := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		if id == 0 {
			return 0, errors.New("invalid message id 0: message IDs must be >= 1")
		}
		idSet[id] = true
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	err := s.withFileLockLocked(func() error {
		if s.path != "" && !s.isDiskUnchangedLocked() {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		foundIDs := make(map[uint64]bool, len(idSet))
		kept := make([]Message, 0, len(s.msgs))
		for _, m := range s.msgs {
			if idSet[m.ID] {
				foundIDs[m.ID] = true
				removed++
				continue
			}
			kept = append(kept, cloneMessage(m))
		}
		if len(foundIDs) < len(idSet) {
			var missing []string
			seenMissing := make(map[uint64]bool)
			for _, id := range ids {
				if !foundIDs[id] && !seenMissing[id] {
					seenMissing[id] = true
					missing = append(missing, FormatMessageID(id))
				}
			}
			removed = 0
			return fmt.Errorf("inbox message not found: %s", strings.Join(missing, ", "))
		}
		if removed > 0 && s.path != "" {
			if err := s.rewriteMsgsLocked(kept); err != nil {
				removed = 0
				return err
			}
			if s.nextID > 0 {
				_ = s.writeSeqLocked(s.nextID)
			}
		}
		if removed > 0 {
			s.msgs = kept
			s.rebuildIndexesLocked()
			if s.path != "" {
				s.recordDiskStatLocked()
			}
			s.ver.Add(1)
		}
		return nil
	})
	return removed, err
}

// Clear removes all messages (or only those matching workspaceID when > 0).
func (s *Store) Clear(workspaceID int) (int, error) {
	if s == nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	err := s.withFileLockLocked(func() error {
		if s.path != "" && !s.isDiskUnchangedLocked() {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		var kept []Message
		if workspaceID <= 0 {
			removed = len(s.msgs)
			kept = nil
		} else {
			kept = make([]Message, 0, len(s.msgs))
			for _, m := range s.msgs {
				if m.WorkspaceID == workspaceID {
					removed++
					continue
				}
				kept = append(kept, m)
			}
		}
		if removed > 0 && s.path != "" {
			// Persist the allocated high-water mark before rewriting so clearing
			// all messages (or clearing a workspace holding the highest ID) never
			// causes reopened stores to reuse IDs and break --since cursors.
			if s.nextID > 0 {
				if err := s.writeSeqLocked(s.nextID); err != nil {
					removed = 0
					return err
				}
			}
			if err := s.rewriteMsgsLocked(kept); err != nil {
				removed = 0
				return err
			}
		}
		if removed > 0 {
			s.msgs = kept
			s.rebuildIndexesLocked()
			if s.path != "" {
				s.recordDiskStatLocked()
			}
			s.ver.Add(1)
		}
		return nil
	})
	return removed, err
}

func (s *Store) loadLocked() error {
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 512*1024)
	var loaded []Message
	var maxID uint64
	rawLines := 0
	seen := map[uint64]bool{}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		rawLines++
		var m Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		m.Sanitize()
		if m.ID == 0 || seen[m.ID] {
			return fmt.Errorf("invalid or duplicate inbox sequence %d", m.ID)
		}
		seen[m.ID] = true
		if m.ID > maxID {
			maxID = m.ID
		}
		if strings.TrimSpace(m.Code) == "" && m.ID > 0 {
			m.Code = legacyDerivedMessageCode(m)
		}
		loaded = append(loaded, m)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	stateEntries, err := s.loadReadStateLocked()
	if err != nil {
		return err
	}
	if stateEntries != nil {
		for i := range loaded {
			if ent, ok := stateEntries[loaded[i].ID]; ok {
				loaded[i].ReadBy = cloneInt64Map(ent.ReadBy)
				loaded[i].InjectedBy = cloneInt64Map(ent.InjectedBy)
				loaded[i].InjectCount = cloneIntMap(ent.InjectCount)
			}
		}
	}
	// Backfill ReplyToCode for legacy JSONL replies referencing numeric IDs.
	codeByID := make(map[uint64]string, len(loaded))
	for _, m := range loaded {
		if m.ID > 0 && m.Code != "" {
			codeByID[m.ID] = m.Code
		}
	}
	for i := range loaded {
		if loaded[i].ReplyTo > 0 && strings.TrimSpace(loaded[i].ReplyToCode) == "" {
			if c := codeByID[loaded[i].ReplyTo]; c != "" {
				loaded[i].ReplyToCode = c
			}
		}
		if loaded[i].Supersedes > 0 && strings.TrimSpace(loaded[i].SupersedesCode) == "" {
			if c := codeByID[loaded[i].Supersedes]; c != "" {
				loaded[i].SupersedesCode = c
			}
		}
		if loaded[i].SupersededBy > 0 && strings.TrimSpace(loaded[i].SupersededByCode) == "" {
			if c := codeByID[loaded[i].SupersededBy]; c != "" {
				loaded[i].SupersededByCode = c
			}
		}
	}
	if len(loaded) > s.maxMsgs {
		loaded = trimRetention(loaded, s.maxMsgs)
	}
	s.diskLines = rawLines
	s.msgs = loaded
	s.rebuildIndexesLocked()
	if maxID > s.nextID {
		s.nextID = maxID
	}
	s.recordDiskStatLocked()
	s.ver.Add(1)
	return nil
}

func (s *Store) recordDiskStatLocked() {
	if s.path == "" {
		return
	}
	if info, err := os.Stat(s.path); err == nil {
		s.lastSize = info.Size()
		s.lastModTime = info.ModTime()
		s.lastInfo = info
	}
	s.recordSeqStatLocked()
	s.recordStateStatLocked()
}

func (s *Store) recordSeqStatLocked() {
	p := s.seqPath()
	if p == "" {
		return
	}
	if info, err := os.Stat(p); err == nil {
		s.lastSeqSize = info.Size()
		s.lastSeqModTime = info.ModTime()
		s.lastSeqInfo = info
	} else {
		s.lastSeqSize = 0
		s.lastSeqModTime = time.Time{}
		s.lastSeqInfo = nil
	}
}

func (s *Store) seqPath() string {
	if s.path == "" {
		return ""
	}
	return s.path + ".seq"
}

func (s *Store) readSeqLocked() uint64 {
	p := s.seqPath()
	if p == "" {
		return 0
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (s *Store) writeSeqLocked(id uint64) error {
	p := s.seqPath()
	if p == "" || id == 0 {
		return nil
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-inbox-seq-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(strconv.FormatUint(id, 10) + "\n"); err != nil {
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

func (s *Store) appendFileLocked(msg Message) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(raw)
	return err
}

func (s *Store) rewriteMsgsLocked(msgs []Message) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-inbox-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	bw := bufio.NewWriter(tmp)
	for _, m := range msgs {
		raw, err := json.Marshal(m)
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if _, err := bw.Write(raw); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
	}
	if err := bw.Flush(); err != nil {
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
	if err := atomicfile.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if sp := s.statePath(); sp != "" {
		_ = os.Remove(sp)
	}
	s.diskLines = len(msgs)
	return nil
}

// trimRetention keeps at most max messages, evicting the oldest low-priority
// lifecycle notices first and only then the oldest remaining messages.
func trimRetention(msgs []Message, max int) []Message {
	excess := len(msgs) - max
	if excess <= 0 {
		return msgs
	}
	// Never evict the newest entry: it is the message being posted, and its
	// ID is returned to the caller.
	last := len(msgs) - 1
	drop := make(map[int]bool, excess)
	for i := 0; i < last && len(drop) < excess; i++ {
		if msgs[i].IsLowPriority() {
			drop[i] = true
		}
	}
	for i := 0; i < last && len(drop) < excess; i++ {
		drop[i] = true
	}
	out := make([]Message, 0, max)
	for i, m := range msgs {
		if !drop[i] {
			out = append(out, m)
		}
	}
	return out
}

// ExpireRecipient marks messages whose pane destination (To) is one of
// aliases as expired (their recipient pane is gone) so they stop counting as
// unread anywhere. Only To is compared: RecipientRef is a display ref that can
// be reused by another pane and must not expire mail to a live pane UID.
// It returns the number of newly expired messages.
func (s *Store) ExpireRecipient(aliases []string, reason string) (int, error) {
	if s == nil || len(aliases) == 0 {
		return 0, nil
	}
	dead := make(map[string]bool, len(aliases))
	for _, a := range aliases {
		if a = NormalizeRecipient(a); a != "" {
			dead[a] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	err := s.withFileLockLocked(func() error {
		if s.path != "" {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		candidate := make([]Message, len(s.msgs))
		for i, orig := range s.msgs {
			m := cloneMessage(orig)
			if !m.Expired && IsPaneAddress(m.To) && dead[NormalizeRecipient(m.To)] {
				m.Expired = true
				m.ExpiredReason = strings.TrimSpace(reason)
				n++
			}
			candidate[i] = m
		}
		if n == 0 {
			return nil
		}
		if s.path != "" {
			if err := s.rewriteMsgsLocked(candidate); err != nil {
				n = 0
				return err
			}
		}
		s.msgs = candidate
		if s.path != "" {
			s.recordDiskStatLocked()
		}
		return nil
	})
	return n, err
}

func cloneMessage(m Message) Message {
	m.InjectCount = maps.Clone(m.InjectCount)
	m.InjectedBy = maps.Clone(m.InjectedBy)
	m.RepliedBy = maps.Clone(m.RepliedBy)
	if len(m.ReadBy) > 0 {
		cp := make(map[string]int64, len(m.ReadBy))
		for k, v := range m.ReadBy {
			cp[k] = v
		}
		m.ReadBy = cp
	}
	return m
}

func truncateUTF8(s string, maxBytes int) string {
	return textutil.TruncateBytesEllipsis(s, maxBytes, "…")
}
