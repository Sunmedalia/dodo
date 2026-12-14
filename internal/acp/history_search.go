package acp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// SessionSearchOptions configures full-text search across local ACP history records.
type SessionSearchOptions struct {
	BaseDir       string
	WorkspaceKey  string
	AllWorkspaces bool
	Query         string
	Regex         bool
	Role          string
	Since         time.Time
	Limit         int
}

// SessionSearchHit represents one matching ACP session history record.
type SessionSearchHit struct {
	SessionID   string    `json:"sessionId"`
	AgentID     string    `json:"agentId"`
	AgentName   string    `json:"agentName,omitempty"`
	Title       string    `json:"title"`
	CWD         string    `json:"cwd,omitempty"`
	Model       string    `json:"model,omitempty"`
	Mode        string    `json:"mode,omitempty"`
	MatchedRole string    `json:"matchedRole,omitempty"`
	Snippet     string    `json:"snippet"`
	MatchCount  int       `json:"matchCount"`
	Timestamp   time.Time `json:"timestamp,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
	Score       int       `json:"score"`
	Source      string    `json:"source"` // "acp"
}

// SearchSessionRecords searches persisted ACP history records on disk.
func SearchSessionRecords(opts SessionSearchOptions) ([]SessionSearchHit, error) {
	q := strings.TrimSpace(opts.Query)
	if q == "" {
		return nil, fmt.Errorf("search query is required")
	}
	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		if ucd, err := os.UserConfigDir(); err == nil && ucd != "" {
			baseDir = filepath.Join(ucd, "Dodo", "acp-sessions")
		}
	}
	if baseDir == "" {
		return nil, nil
	}

	var re *regexp.Regexp
	var err error
	if opts.Regex {
		re, err = regexp.Compile(q)
		if err != nil {
			return nil, fmt.Errorf("invalid search regex: %w", err)
		}
	}
	qLow := strings.ToLower(q)
	terms := strings.Fields(qLow)
	wantRole := strings.ToLower(strings.TrimSpace(opts.Role))
	limit := opts.Limit
	if limit <= 0 {
		limit = 30
	}

	matchFn := func(text string) (bool, int, int) {
		if text == "" {
			return false, 0, -1
		}
		if re != nil {
			locs := re.FindAllStringIndex(text, 20)
			if len(locs) == 0 {
				return false, 0, -1
			}
			return true, len(locs), locs[0][0]
		}
		low := strings.ToLower(text)
		if idx := strings.Index(low, qLow); idx >= 0 {
			return true, strings.Count(low, qLow), idx
		}
		if len(terms) <= 1 {
			return false, 0, -1
		}
		earliest := -1
		total := 0
		for _, tok := range terms {
			idx := strings.Index(low, tok)
			if idx < 0 {
				return false, 0, -1
			}
			total += strings.Count(low, tok)
			if earliest < 0 || idx < earliest {
				earliest = idx
			}
		}
		return true, total, earliest
	}

	searchRoot := baseDir
	if !opts.AllWorkspaces && strings.TrimSpace(opts.WorkspaceKey) != "" {
		searchRoot = filepath.Join(baseDir, workspaceHistorySlug(opts.WorkspaceKey))
	}
	if _, err := os.Stat(searchRoot); os.IsNotExist(err) {
		return nil, nil
	}

	var hits []SessionSearchHit
	_ = filepath.WalkDir(searchRoot, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var rec SessionRecord
		if err := json.Unmarshal(data, &rec); err != nil || rec.SessionID == "" {
			return nil
		}
		if !opts.Since.IsZero() && !rec.UpdatedAt.IsZero() && rec.UpdatedAt.Before(opts.Since) {
			return nil
		}

		total := 0
		score := 0
		bestSnippet := ""
		bestRole := ""
		var bestTS time.Time

		if wantRole == "" && rec.Title != "" {
			if ok, cnt, idx := matchFn(rec.Title); ok {
				total += cnt
				score += 60 + cnt*10
				bestSnippet = acpCenteredSnippet(rec.Title, idx, 140)
				bestRole = "title"
				bestTS = rec.UpdatedAt
			}
		}
		for _, msg := range rec.Messages {
			if wantRole != "" && !strings.EqualFold(msg.Role, wantRole) {
				continue
			}
			combined := msg.Text
			if msg.Title != "" && !strings.Contains(combined, msg.Title) {
				combined = msg.Title + ": " + combined
			}
			if ok, cnt, idx := matchFn(combined); ok {
				total += cnt
				score += 20 + min(cnt, 10)*5
				if bestSnippet == "" || bestRole == "title" {
					bestSnippet = acpCenteredSnippet(combined, idx, 160)
					bestRole = msg.Role
					bestTS = msg.Timestamp
				}
			}
		}
		if total == 0 {
			return nil
		}
		title := rec.Title
		if title == "" {
			title = rec.SessionID
		}
		hits = append(hits, SessionSearchHit{
			SessionID:   rec.SessionID,
			AgentID:     rec.AgentID,
			AgentName:   rec.AgentName,
			Title:       title,
			CWD:         rec.CWD,
			Model:       rec.Model,
			Mode:        rec.Mode,
			MatchedRole: bestRole,
			Snippet:     bestSnippet,
			MatchCount:  total,
			Timestamp:   bestTS,
			UpdatedAt:   rec.UpdatedAt,
			Score:       score,
			Source:      "acp",
		})
		return nil
	})

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].UpdatedAt.After(hits[j].UpdatedAt)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func acpFlattenAndMapOffset(text string, rawIdx int) (string, int) {
	if rawIdx < 0 {
		rawIdx = 0
	}
	var b strings.Builder
	b.Grow(len(text))
	flatIdx := -1
	inSpace := true
	for i, r := range text {
		if flatIdx < 0 && i >= rawIdx {
			flatIdx = b.Len()
		}
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	flat := strings.TrimRight(b.String(), " ")
	if flatIdx < 0 || flatIdx > len(flat) {
		flatIdx = len(flat)
	}
	return flat, flatIdx
}

func acpCenteredSnippet(text string, idx, maxLen int) string {
	flat, flatIdx := acpFlattenAndMapOffset(text, idx)
	if len(flat) <= maxLen {
		return flat
	}
	start := flatIdx - maxLen/2
	if start < 0 {
		start = 0
	}
	end := start + maxLen
	if end > len(flat) {
		end = len(flat)
		start = max(0, end-maxLen)
	}
	out := strings.ToValidUTF8(flat[start:end], "")
	if start > 0 {
		out = "…" + strings.TrimSpace(out)
	}
	if end < len(flat) {
		out = strings.TrimSpace(out) + "…"
	}
	return out
}
