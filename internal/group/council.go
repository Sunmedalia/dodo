package group

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	IntentCritique        = "critique"
	IntentCouncil         = "council"
	MinCritiqueResponses  = 2
	CouncilStageInitial   = "stage1_independent"
	CouncilStageCritique  = "stage2_critique"
	CouncilStageSummary   = "stage3_summary"
	CouncilStageDone      = "completed"
	CouncilStageAborted   = "aborted"
	CouncilStageCancelled = "cancelled"
)

// CouncilStatus summarizes a 3-stage council pipeline round.
type CouncilStatus struct {
	RoundSeq    int64    `json:"roundSeq"`
	RootCode    string   `json:"rootCode"`
	Stage       string   `json:"stage"`
	Anonymous   bool     `json:"anonymous"`
	Reviewers   []string `json:"reviewers,omitempty"`
	Chair       string   `json:"chair,omitempty"`
	Aborted     bool     `json:"aborted,omitempty"`
	AbortReason string   `json:"abortReason,omitempty"`
}

// RoundStages partitions a round's messages into original prompt, latest Stage 1
// initial review per reviewer, latest Stage 2 critique per reviewer, and any
// remaining non-system context messages.
type RoundStages struct {
	Root      *Message
	Initial   []Message
	Critiques []Message
	Other     []Message
}

// AnonymizedEntry represents one peer review ready for Stage 2 cross-critique.
// In anonymous mode Alias and AgentID are intentionally empty.
type AnonymizedEntry struct {
	Label   string
	Message Message
	Alias   string
	AgentID string
}

// ReviewerKey returns the stable identity key for a message author within a round.
func ReviewerKey(m Message) string {
	if strings.TrimSpace(m.SenderPaneUID) != "" {
		return m.SenderPaneUID
	}
	return NormalizeAlias(m.SenderAlias)
}

// SplitRoundStages separates a round into root, initial reviews, and critiques
// strictly prior to beforeSeq (or across the whole round when beforeSeq <= 0).
func SplitRoundStages(r Round, beforeSeq int64) RoundStages {
	var stages RoundStages
	if len(r.Messages) == 0 {
		return stages
	}
	intentByCode := make(map[string]string, len(r.Messages))
	for _, m := range r.Messages {
		intentByCode[m.Code] = m.Intent
	}
	initialByReviewer := make(map[string]Message)
	critiqueByReviewer := make(map[string]Message)
	var other []Message

	for i := range r.Messages {
		m := r.Messages[i]
		if beforeSeq > 0 && m.GroupSeq >= beforeSeq {
			continue
		}
		if m.GroupSeq == r.Root {
			cp := m
			stages.Root = &cp
			continue
		}
		if m.SenderType == SenderSystem || m.Intent == "summary" || m.Intent == IntentCritique || m.Intent == IntentCouncil || m.Intent == "decision" {
			continue
		}
		parentIntent := intentByCode[m.ReplyToCode]
		if parentIntent == "summary" {
			continue
		}
		if m.SenderType == SenderAgent {
			key := ReviewerKey(m)
			if parentIntent == IntentCritique {
				critiqueByReviewer[key] = m
			} else {
				initialByReviewer[key] = m
			}
			continue
		}
		other = append(other, m)
	}

	// Preserve chronological ordering for deterministic rendering and budgeting.
	initial := make([]Message, 0, len(initialByReviewer))
	for _, m := range initialByReviewer {
		initial = append(initial, m)
	}
	sort.Slice(initial, func(i, j int) bool { return initial[i].GroupSeq < initial[j].GroupSeq })

	critiques := make([]Message, 0, len(critiqueByReviewer))
	for _, m := range critiqueByReviewer {
		critiques = append(critiques, m)
	}
	sort.Slice(critiques, func(i, j int) bool { return critiques[i].GroupSeq < critiques[j].GroupSeq })

	stages.Initial = initial
	stages.Critiques = critiques
	stages.Other = other
	return stages
}

// CritiqueIsAnonymous reports whether a critique trigger message runs in blind
// anonymous mode. Anonymous mode is the default unless explicitly attributed.
func CritiqueIsAnonymous(msg Message) bool {
	return !strings.Contains(strings.ToLower(msg.Body), "(attributed)")
}

// CritiqueTriggerBody builds the human-visible body for a critique trigger.
func CritiqueTriggerBody(targets []string, roundSeq int64, anonymous bool) string {
	mode := "anonymous"
	if !anonymous {
		mode = "attributed"
	}
	var prefix strings.Builder
	for _, a := range targets {
		norm := NormalizeAlias(a)
		if norm == "" {
			continue
		}
		if prefix.Len() > 0 {
			prefix.WriteByte(' ')
		}
		prefix.WriteByte('@')
		prefix.WriteString(norm)
	}
	if prefix.Len() > 0 {
		prefix.WriteByte(' ')
	}
	return fmt.Sprintf("%sCross-critique round #%d (%s). Verify evidence, flag false positives, note missed risks and disagreements with P0-P3 severity, confidence, and evidence locations. Do not delegate or change files.",
		prefix.String(), roundSeq, mode)
}

func responseLabel(idx int) string {
	if idx < 0 {
		idx = 0
	}
	if idx < 26 {
		return "Response " + string(rune('A'+idx))
	}
	return fmt.Sprintf("Response %c%c", rune('A'+(idx/26)-1), rune('A'+(idx%26)))
}

// AnonymizePeerResponses prepares initial review messages for a target reviewer.
// Self's prior reply is always excluded to eliminate self-preference bias.
// When anonymous is true, peer replies are deterministically shuffled using a
// salted SHA-256 digest and labeled Response A / Response B / ... with no alias
// or agentId exposed.
func AnonymizePeerResponses(roundRootCode, triggerCode, selfKey string, initial []Message, anonymous bool) ([]AnonymizedEntry, map[string]string) {
	type candidate struct {
		msg  Message
		sort string
	}
	cands := make([]candidate, 0, len(initial))
	for _, m := range initial {
		key := ReviewerKey(m)
		if selfKey != "" && key == selfKey {
			continue
		}
		sortKey := fmt.Sprintf("%020d", m.GroupSeq)
		if anonymous {
			sum := sha256.Sum256([]byte(roundRootCode + ":" + triggerCode + ":" + selfKey + ":" + key))
			sortKey = hex.EncodeToString(sum[:])
		}
		cands = append(cands, candidate{msg: m, sort: sortKey})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].sort != cands[j].sort {
			return cands[i].sort < cands[j].sort
		}
		return cands[i].msg.GroupSeq < cands[j].msg.GroupSeq
	})
	entries := make([]AnonymizedEntry, 0, len(cands))
	aliasToLabel := make(map[string]string, len(cands))
	for i, c := range cands {
		label := responseLabel(i)
		entry := AnonymizedEntry{
			Label:   label,
			Message: c.msg,
		}
		if !anonymous {
			entry.Alias = c.msg.SenderAlias
			entry.AgentID = c.msg.SenderAgentID
		} else if norm := NormalizeAlias(c.msg.SenderAlias); norm != "" {
			aliasToLabel[norm] = label
		}
		entries = append(entries, entry)
	}
	return entries, aliasToLabel
}

var mentionTokenRe = regexp.MustCompile(`(^|[^a-zA-Z0-9_./-])@([a-zA-Z0-9][a-zA-Z0-9_-]{0,31})`)

// RedactPeerMentions replaces @alias references to non-self group members inside
// anonymized critique text with [Response X] (when mapped) or [peer].
func RedactPeerMentions(text string, aliasToLabel map[string]string, members []Member, selfAlias string) string {
	selfNorm := NormalizeAlias(selfAlias)
	peerAliases := make(map[string]string, len(members)+len(aliasToLabel))
	for _, m := range members {
		a := NormalizeAlias(m.Alias)
		if a == "" || a == selfNorm {
			continue
		}
		if lbl, ok := aliasToLabel[a]; ok {
			peerAliases[a] = "[" + lbl + "]"
		} else {
			peerAliases[a] = "[peer]"
		}
	}
	for a, lbl := range aliasToLabel {
		if a == selfNorm {
			continue
		}
		peerAliases[a] = "[" + lbl + "]"
	}
	if len(peerAliases) == 0 {
		return text
	}
	return mentionTokenRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := mentionTokenRe.FindStringSubmatch(match)
		if len(sub) < 3 {
			return match
		}
		alias := strings.ToLower(sub[2])
		if rep, ok := peerAliases[alias]; ok {
			return sub[1] + rep
		}
		return match
	})
}

func countInitialReviewersTx(tx *sql.Tx, groupID string, roundSeq, beforeSeq int64) (int, error) {
	rows, err := tx.Query(`SELECT code, group_seq, sender_type, sender_alias, sender_pane_uid, reply_to_code, intent FROM group_messages WHERE group_id=? AND round_seq=? ORDER BY group_seq`, groupID, roundSeq)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type rowItem struct {
		code, senderType, alias, paneUID, replyToCode, intent string
		seq                                                   int64
	}
	var items []rowItem
	intentByCode := make(map[string]string)
	for rows.Next() {
		var it rowItem
		if err := rows.Scan(&it.code, &it.seq, &it.senderType, &it.alias, &it.paneUID, &it.replyToCode, &it.intent); err != nil {
			return 0, err
		}
		items = append(items, it)
		intentByCode[it.code] = it.intent
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	seen := make(map[string]bool)
	for _, it := range items {
		if it.seq == roundSeq || (beforeSeq > 0 && it.seq >= beforeSeq) {
			continue
		}
		if it.senderType != SenderAgent || it.intent == "summary" || it.intent == IntentCritique || it.intent == IntentCouncil || it.intent == "decision" {
			continue
		}
		parentIntent := intentByCode[it.replyToCode]
		if parentIntent == "summary" || parentIntent == IntentCritique {
			continue
		}
		key := it.paneUID
		if strings.TrimSpace(key) == "" {
			key = NormalizeAlias(it.alias)
		}
		seen[key] = true
	}
	return len(seen), nil
}

// Critique initiates Stage 2 cross-critique on an existing round. It verifies
// that no dispatches are active in the round, at least two distinct reviewers
// have submitted initial replies, and dispatches the critique trigger to the
// requested targets (defaulting to participating initial reviewers). Anonymous
// blind mode is used when anonymous is true.
func (e *Engine) Critique(groupRef, roundRef string, targets []string, anonymous bool) (PostResult, error) {
	r, err := e.store.Round(groupRef, roundRef)
	if err != nil {
		return PostResult{}, err
	}
	if r.Active > 0 {
		return PostResult{}, errors.New("wait for pending replies or stop the round before requesting critique")
	}
	stages := SplitRoundStages(r, 0)
	if len(stages.Initial) < MinCritiqueResponses {
		return PostResult{}, fmt.Errorf("critique requires at least %d initial replies from distinct reviewers (got %d)", MinCritiqueResponses, len(stages.Initial))
	}
	g, err := e.store.GetGroup(groupRef)
	if err != nil {
		return PostResult{}, err
	}
	members, err := e.store.ListMembers(g.ID)
	if err != nil {
		return PostResult{}, err
	}

	var targetAliases []string
	if len(targets) > 0 {
		seen := make(map[string]bool, len(targets))
		byAlias := make(map[string]Member, len(members))
		for _, m := range members {
			byAlias[NormalizeAlias(m.Alias)] = m
		}
		for _, raw := range targets {
			norm := NormalizeAlias(raw)
			if norm == "" {
				continue
			}
			if _, ok := byAlias[norm]; !ok {
				return PostResult{}, fmt.Errorf("%w: @%s", ErrMemberNotFound, norm)
			}
			if !seen[norm] {
				seen[norm] = true
				targetAliases = append(targetAliases, norm)
			}
		}
		if len(targetAliases) == 0 {
			return PostResult{}, errors.New("critique requires at least one valid target member")
		}
	} else {
		reviewerSet := make(map[string]bool, len(stages.Initial))
		for _, m := range stages.Initial {
			reviewerSet[ReviewerKey(m)] = true
		}
		var online, fallback []string
		for _, mem := range members {
			key := mem.PaneUID
			if strings.TrimSpace(key) == "" {
				key = NormalizeAlias(mem.Alias)
			}
			if !reviewerSet[key] && !reviewerSet[NormalizeAlias(mem.Alias)] {
				continue
			}
			fallback = append(fallback, mem.Alias)
			if strings.TrimSpace(mem.PaneUID) != "" {
				online = append(online, mem.Alias)
			}
		}
		if len(online) > 0 {
			targetAliases = online
		} else {
			targetAliases = fallback
		}
		if len(targetAliases) == 0 {
			return PostResult{}, errors.New("no initial reviewers remain in the group for critique")
		}
	}

	body := CritiqueTriggerBody(targetAliases, r.Root, anonymous)
	return e.PostMessage(PostInput{
		GroupRef:   groupRef,
		SenderType: SenderHuman,
		ReplyToRef: r.Messages[0].Code,
		Intent:     IntentCritique,
		Targets:    targetAliases,
		Body:       body,
	})
}
