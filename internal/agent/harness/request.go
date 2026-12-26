package harness

import (
	"bytes"
	"fmt"
	"slices"

	"dodo/internal/agent/llm"
)

// effectiveBudgets derives the effective usable input budget and the matching
// per-request MaxOutputTokens from the same clamped output cap so AutoCompact
// headroom and actual provider requests never diverge (even when MaxOutputTokens
// exceeds a quarter of the context window).
func effectiveBudgets(mi llm.ModelInfo) (inputBudget int, maxOutput int) {
	win := mi.ContextWindow
	if win <= 0 {
		win = 200000
	}
	if mi.MaxOutputTokens > 0 {
		maxOutput = mi.MaxOutputTokens
		var capOut int
		if win < 65536 {
			capOut = max(256, win/2)
		} else {
			// Reasoning models often advertise very high MaxOutputTokens (64k–128k)
			// relative to a 128k–200k context window. Reserving the full ceiling on
			// every turn would halve usable input headroom and trigger premature
			// compaction, so cap the default reservation to a balanced share
			// (32k for 128k–256k windows, scaling up to 64k on 512k–1M+ windows).
			capOut = min(max(32768, win/8), min(win/4, 65536))
		}
		if maxOutput > capOut {
			maxOutput = capOut
		}
	} else {
		maxOutput = 16384
		if capOut := max(256, win/4); maxOutput > capOut {
			maxOutput = capOut
		}
	}
	if maxOutput >= win {
		maxOutput = max(1, win/2)
	}
	inputBudget = max(1, win-maxOutput)
	if mi.MaxInputTokens > 0 && mi.MaxInputTokens < inputBudget {
		inputBudget = mi.MaxInputTokens
	}
	return inputBudget, maxOutput
}

func effectiveInputBudget(mi llm.ModelInfo) int {
	inBudget, _ := effectiveBudgets(mi)
	return inBudget
}

// promptCalibration preserves a measured underestimation while the model and
// cacheable request prefix are stable. Rebuilding history resets calibration.
type promptCalibration struct {
	model, effort string
	system        []llm.SystemSection
	tools         []llm.ToolSpec
	underestimate int
}

func staticSystemPrefix(sections []llm.SystemSection) []llm.SystemSection {
	lastCached := -1
	for i, s := range sections {
		if s.CachePoint {
			lastCached = i
		}
	}
	if lastCached >= 0 {
		return sections[:lastCached+1]
	}
	return sections
}

func newPromptCalibration(req llm.StreamRequest, estimated, reported int) promptCalibration {
	if reported <= estimated {
		return promptCalibration{}
	}
	return promptCalibration{
		model: req.Model, effort: req.ReasoningEffort, system: staticSystemPrefix(req.SystemSections),
		tools: req.Tools, underestimate: reported - estimated,
	}
}

func (c promptCalibration) estimate(req llm.StreamRequest, estimated int) int {
	if c.underestimate == 0 || req.Model != c.model || req.ReasoningEffort != c.effort ||
		!sameSystemSections(staticSystemPrefix(req.SystemSections), c.system) || !sameToolSpecs(req.Tools, c.tools) {
		return estimated
	}
	return estimated + c.underestimate
}

func sameSystemSections(a, b []llm.SystemSection) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 || &a[0] == &b[0] {
		return true
	}
	return slices.Equal(a, b)
}

func sameToolSpecs(a, b []llm.ToolSpec) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 || &a[0] == &b[0] {
		return true
	}
	return slices.EqualFunc(a, b, sameToolSpec)
}

func sameToolSpec(a, b llm.ToolSpec) bool {
	return a.Name == b.Name && a.Description == b.Description && bytes.Equal(a.InputSchema, b.InputSchema)
}

type modelRetry uint8

const (
	modelInitial modelRetry = iota
	modelStreamRetry
	modelOverflowRetry
	modelEmptyRetry
)

// RequestMetrics summarizes model requests made by the current session
// process. Estimates describe requests before provider-specific encoding.
type RequestMetrics struct {
	ModelRequests            int `json:"modelRequests"`
	StreamRetries            int `json:"streamRetries"`
	OverflowRetries          int `json:"overflowRetries"`
	EmptyRetries             int `json:"emptyRetries"`
	EstimatedInputTokens     int `json:"estimatedInputTokens"`
	LastEstimatedInputTokens int `json:"lastEstimatedInputTokens"`
	SummaryRequests          int `json:"summaryRequests"`
	CompactionTokensBefore   int `json:"compactionTokensBefore"`
	CompactionTokensAfter    int `json:"compactionTokensAfter"`
}

func (s *Session) RequestMetrics() RequestMetrics {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requestMetrics
}

func (s *Session) recordModelRequest(estimated int, retry modelRetry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &s.requestMetrics
	m.ModelRequests++
	m.EstimatedInputTokens += estimated
	m.LastEstimatedInputTokens = estimated
	switch retry {
	case modelStreamRetry:
		m.StreamRetries++
	case modelOverflowRetry:
		m.OverflowRetries++
	case modelEmptyRetry:
		m.EmptyRetries++
	}
}

// pruneRequest only installs a new cutoff if it saves enough space to
// avoid a summary. Messages before the previous cutoff are already pruned.
func (s *Session) pruneRequest(turnID string, req *llm.StreamRequest, cutoff, before, threshold int) (int, bool) {
	prefix := llm.EstimatePrefixTokens(req.SystemSections, req.Tools)
	msgTokens := make([]int, len(req.Messages))
	msgTotal := 0
	for i, m := range req.Messages {
		t := llm.EstimateMessageTokens(m)
		msgTokens[i] = t
		msgTotal += t
	}
	_, _, after, ok := s.pruneRequestWithTokens(turnID, req, msgTokens, msgTotal, prefix, cutoff, before, threshold)
	return after, ok
}

func (s *Session) pruneRequestWithTokens(turnID string, req *llm.StreamRequest, msgTokens []int, msgTotal, prefixTokens, cutoff, before, threshold int) ([]int, int, int, bool) {
	nextMsgs, nextTokens, nextTotal, count := MicroCompactUpToWithTokens(req.Messages, msgTokens, msgTotal, cutoff)
	if count == 0 {
		return msgTokens, msgTotal, before, false
	}
	after := prefixTokens + nextTotal
	if after > int(float64(threshold)*0.85) {
		return msgTokens, msgTotal, before, false
	}
	req.Messages = nextMsgs
	s.mu.Lock()
	s.microCompactCutoff = cutoff
	s.calibration = promptCalibration{}
	s.requestMetrics.CompactionTokensBefore += before - prefixTokens
	s.requestMetrics.CompactionTokensAfter += after - prefixTokens
	s.mu.Unlock()
	if store := s.Store(); store != nil {
		if cutoffNodeID, cutoffOffset := store.CutoffAnchorAtMessageIndex(cutoff); cutoffNodeID != "" {
			_ = store.SetMicroCompactCutoff(cutoffNodeID, cutoffOffset)
		}
	}
	s.emit(Event{
		Kind: EventCompacted, TurnID: turnID, SystemKind: "compaction",
		Text: fmt.Sprintf("Pruned %d tool outputs (%s → %s tokens, ~%s saved)", count,
			formatTokenCount(before), formatTokenCount(after), formatTokenCount(before-after)),
	})
	return nextTokens, nextTotal, after, true
}
