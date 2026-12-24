package runtime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

// RewindPoint describes one rewindable turn or checkpoint on the active lineage.
type RewindPoint struct {
	ID           string    `json:"id"`
	CheckpointID string    `json:"checkpointId,omitempty"`
	BeforeNodeID string    `json:"beforeNodeId,omitempty"`
	Prompt       string    `json:"prompt"`
	CreatedAt    time.Time `json:"createdAt,omitempty"`
	FilesCount   int       `json:"filesCount,omitempty"`
	Files        []string  `json:"files,omitempty"`
}

// PromptTelemetry summarizes the latest prompt token usage and context window.
type PromptTelemetry struct {
	LastPromptTokens    int
	LastCacheReadTokens int
	ContextWindow       int
	ContextExplicit     bool
	PromptEstimated     bool
	TotalUsage          llm.Usage
}

// Compact summarizes conversation history to free context window space.
func (s *Session) Compact(ctx context.Context, focus string) (string, error) {
	if s == nil || s.sess == nil {
		return "", errors.New("session is closed")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("session is closed")
	}
	if s.activeTurn {
		s.mu.Unlock()
		return "", errors.New("cannot compact while a turn is active")
	}
	s.mu.Unlock()
	if strings.TrimSpace(focus) != "" {
		return s.sess.CompactWithFocus(ctx, focus)
	}
	return s.sess.Compact(ctx)
}

// SetCompactionFocus updates the persistent compaction focus instructions.
func (s *Session) SetCompactionFocus(focus string) {
	if s == nil || s.sess == nil {
		return
	}
	s.sess.SetCompactionFocus(focus)
}

// ListRewindPoints enumerates user turns and checkpoints along the active session lineage.
func (s *Session) ListRewindPoints() []RewindPoint {
	if s == nil || s.sess == nil || s.sess.Store() == nil {
		return nil
	}
	lineage := s.sess.Store().ActiveLineageNodes()
	cps := s.sess.Checkpoints() // newest-first

	lineageCPPos := make(map[string]int)
	for i, n := range lineage {
		if n.Kind == harness.NodeCheckpoint && n.CheckpointID != "" {
			lineageCPPos[n.CheckpointID] = i
		}
	}
	unionFilesFrom := func(cpIdx int) []string {
		if cpIdx < 0 || cpIdx >= len(cps) {
			return nil
		}
		fileSet := make(map[string]bool)
		var files []string
		for j := 0; j <= cpIdx; j++ {
			for fp := range cps[j].Files {
				if !fileSet[fp] {
					fileSet[fp] = true
					files = append(files, fp)
				}
			}
		}
		sort.Strings(files)
		return files
	}

	var pts []RewindPoint
	usedCPs := make(map[string]bool)
	for i := len(lineage) - 1; i >= 0; i-- {
		node := lineage[i]
		if node.Kind != harness.NodeMessage || node.Message == nil || node.Message.Role != llm.RoleUser {
			continue
		}
		prompt := strings.TrimSpace(harness.ExtractUserPromptText(node.Message.Parts))
		if prompt == "" {
			continue
		}
		var earliestCPID string
		earliestCPIdx := -1
		for ci := len(cps) - 1; ci >= 0; ci-- {
			cp := cps[ci]
			cpPos, onActiveBranch := lineageCPPos[cp.ID]
			if !onActiveBranch || cpPos <= i {
				continue
			}
			if earliestCPID == "" {
				earliestCPID = cp.ID
				earliestCPIdx = ci
			}
			usedCPs[cp.ID] = true
		}
		files := unionFilesFrom(earliestCPIdx)
		id := "node:" + node.ParentID
		if earliestCPID != "" {
			id = earliestCPID
		}
		pts = append(pts, RewindPoint{
			ID:           id,
			CheckpointID: earliestCPID,
			BeforeNodeID: node.ParentID,
			Prompt:       prompt,
			CreatedAt:    node.Timestamp,
			FilesCount:   len(files),
			Files:        files,
		})
	}
	for ci, cp := range cps {
		if usedCPs[cp.ID] {
			continue
		}
		if _, onActiveBranch := lineageCPPos[cp.ID]; !onActiveBranch {
			continue
		}
		files := unionFilesFrom(ci)
		label := strings.TrimSpace(cp.Label)
		if label == "" {
			label = cp.ID
		}
		pts = append(pts, RewindPoint{
			ID:           cp.ID,
			CheckpointID: cp.ID,
			BeforeNodeID: cp.BeforeNodeID,
			Prompt:       label,
			CreatedAt:    cp.CreatedAt,
			FilesCount:   len(files),
			Files:        files,
		})
	}
	return pts
}

// Rewind rolls back workspace files and conversation history to checkpointID (or latest when empty).
func (s *Session) Rewind(ctx context.Context, checkpointID string) (string, error) {
	if s == nil || s.sess == nil {
		return "", errors.New("session is closed")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("session is closed")
	}
	if s.activeTurn {
		s.mu.Unlock()
		return "", errors.New("cannot rewind while a turn is active")
	}
	s.mu.Unlock()
	restored, err := s.sess.Rewind(ctx, checkpointID)
	if err != nil {
		return "", err
	}
	if len(restored) == 0 {
		return "Rewound checkpoint (no file changes to restore).", nil
	}
	return fmt.Sprintf("Rewound %d file(s): %s", len(restored), strings.Join(restored, ", ")), nil
}

// RewindConversation rolls back conversation history before beforeNodeID without modifying files.
func (s *Session) RewindConversation(beforeNodeID string) error {
	if s == nil || s.sess == nil {
		return errors.New("session is closed")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session is closed")
	}
	if s.activeTurn {
		s.mu.Unlock()
		return errors.New("cannot rewind while a turn is active")
	}
	s.mu.Unlock()
	return s.sess.RewindConversation(beforeNodeID)
}

// RewindToPoint rolls back to pt, optionally restoring modified workspace files.
func (s *Session) RewindToPoint(ctx context.Context, pt RewindPoint, restoreFiles bool) (msg string, filesRestored bool, err error) {
	if s == nil || s.sess == nil {
		return "", false, errors.New("session is closed")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", false, errors.New("session is closed")
	}
	if s.activeTurn {
		s.mu.Unlock()
		return "", false, errors.New("cannot rewind while a turn is active")
	}
	s.mu.Unlock()

	if restoreFiles && pt.CheckpointID != "" {
		restored, rErr := s.sess.Rewind(ctx, pt.CheckpointID)
		if rErr != nil {
			return "", false, rErr
		}
		filesRestored = true
		if len(restored) == 0 {
			msg = fmt.Sprintf("Rewound conversation and files to %s.", pt.ID)
		} else {
			msg = fmt.Sprintf("Rewound %d file(s): %s", len(restored), strings.Join(restored, ", "))
		}
		return msg, filesRestored, nil
	}
	if err := s.sess.RewindConversation(pt.BeforeNodeID); err != nil {
		return "", false, err
	}
	return "Rewound conversation (workspace files preserved).", false, nil
}

// Steer queues an urgent mid-turn steering input.
func (s *Session) Steer(text string, extraContext, labels []string) bool {
	if s == nil || s.sess == nil {
		return false
	}
	return s.sess.Steer(text, extraContext, labels)
}

// SteerInput queues a structured mid-turn steering input (preserving Meta).
func (s *Session) SteerInput(in harness.QueuedInput) bool {
	if s == nil || s.sess == nil {
		return false
	}
	return s.sess.SteerInput(in)
}

// FollowUp queues an input to run immediately after the current turn settles.
func (s *Session) FollowUp(text string, extraContext, labels []string) bool {
	if s == nil || s.sess == nil {
		return false
	}
	return s.sess.FollowUp(text, extraContext, labels)
}

// FollowUpInput queues a structured follow-up input (including images).
func (s *Session) FollowUpInput(in harness.QueuedInput) bool {
	if s == nil || s.sess == nil {
		return false
	}
	return s.sess.FollowUpInput(in)
}

// PendingQueueCounts returns the pending (steer, followUp) counts.
func (s *Session) PendingQueueCounts() (int, int) {
	if s == nil || s.sess == nil {
		return 0, 0
	}
	return s.sess.PendingQueueCounts()
}

// ClearQueues drains and returns all queued steering and follow-up inputs.
func (s *Session) ClearQueues() (steer []harness.QueuedInput, followUp []harness.QueuedInput) {
	if s == nil || s.sess == nil {
		return nil, nil
	}
	return s.sess.ClearQueues()
}

// SetProviderModel switches the active LLM provider/model and refreshes
// compaction & fallback providers on the live session.
func (s *Session) SetProviderModel(providerID, model string, na config.NativeAgentConfig, secrets map[string]string, factory ProviderFactory) (string, string, error) {
	if s == nil || s.sess == nil {
		return "", "", errors.New("session is closed")
	}
	if factory == nil {
		factory = s.providerFactory
	}
	resolved, err := ResolveProviders(ProviderResolveOptions{
		NativeConfig:     na,
		Secrets:          secrets,
		OverrideProvider: providerID,
		OverrideModel:    model,
		StrictOverride:   false,
		Factory:          factory,
	})
	if err != nil {
		return "", "", err
	}
	s.sess.SetProviderModel(resolved.PrimaryID, resolved.PrimaryCfg, resolved.Primary, resolved.Model)
	s.sess.SetCompactionProviderModel(resolved.CompactionProv, resolved.CompactionProvCfg, resolved.CompactionModel)
	s.sess.SetFallbacks(resolved.Fallbacks)
	s.mu.Lock()
	s.providerID = resolved.PrimaryID
	s.model = resolved.Model
	s.mu.Unlock()
	return resolved.PrimaryID, resolved.Model, nil
}

// UpdateRuntimeConfig hot-reloads NativeAgentConfig, secrets, providers, and
// workspace MCP trust onto the live session.
func (s *Session) UpdateRuntimeConfig(
	ctx context.Context,
	na config.NativeAgentConfig,
	secrets map[string]string,
	mcpSecrets map[string]config.BoundMCPSecret,
	trustedFolders []string,
	overrideProvider, overrideModel string,
	factory ProviderFactory,
) (string, string, error) {
	if s == nil || s.sess == nil {
		return "", "", errors.New("session is closed")
	}
	if factory == nil {
		factory = s.providerFactory
	}
	if s.localHost != nil {
		s.localHost.SetSecretEnv(agent.ProviderSecretEnvNames(na))
	}
	wsMCPTrusted := config.IsLocalFolderTrusted(trustedFolders, s.workspaceRoot)
	resolved, err := ResolveProviders(ProviderResolveOptions{
		NativeConfig:     na,
		Secrets:          secrets,
		OverrideProvider: overrideProvider,
		OverrideModel:    overrideModel,
		Factory:          factory,
	})
	if err == nil {
		s.sess.UpdateRuntimeConfig(na, resolved.PrimaryCfg)
		s.sess.SetProviderModel(resolved.PrimaryID, resolved.PrimaryCfg, resolved.Primary, resolved.Model)
		s.sess.SetSubagentProviderModel(resolved.SubagentProvider, resolved.SubagentModel)
		s.sess.SetCompactionProviderModel(resolved.CompactionProv, resolved.CompactionProvCfg, resolved.CompactionModel)
		s.sess.SetFallbacks(resolved.Fallbacks)
		s.mu.Lock()
		s.providerID = resolved.PrimaryID
		s.model = resolved.Model
		s.mu.Unlock()
	} else {
		_, provCfg, _ := config.ResolveActiveNativeProvider(na, secrets)
		s.sess.UpdateRuntimeConfig(na, provCfg)
	}
	rev := s.sess.AllocateMCPRevision()
	if ctx == nil {
		ctx = context.Background()
	}
	_, _ = s.sess.ReconcileMCPServersWithTrustRevision(ctx, rev, na, mcpSecrets, wsMCPTrusted)
	s.mu.Lock()
	provID, mod := s.providerID, s.model
	s.mu.Unlock()
	return provID, mod, err
}

// SetAutoVerify sets the automatic post-edit verification policy ("off"|"on"|"auto").
func (s *Session) SetAutoVerify(policy string) bool {
	if s == nil || s.sess == nil {
		return false
	}
	return s.sess.SetAutoVerify(policy)
}

// SetReasoningEffort sets the reasoning effort level (off/low/medium/high/max).
func (s *Session) SetReasoningEffort(level string) error {
	if s == nil || s.sess == nil {
		return errors.New("session is closed")
	}
	if _, ok := config.NormalizeReasoningEffort(level); !ok {
		return fmt.Errorf("invalid reasoning effort %q", level)
	}
	s.sess.SetReasoningEffort(level)
	return nil
}

// ReasoningEffort returns the current reasoning effort level.
func (s *Session) ReasoningEffort() string {
	if s == nil || s.sess == nil {
		return ""
	}
	return s.sess.ReasoningEffort()
}

// SetStaticSystemExtension appends host-owned static system instructions.
func (s *Session) SetStaticSystemExtension(ext string) {
	if s != nil && s.sess != nil {
		s.sess.SetStaticSystemExtension(ext)
	}
}

// SetMessageCacheTTL overrides Anthropic/provider prompt cache TTL.
func (s *Session) SetMessageCacheTTL(ttl string) {
	if s != nil && s.sess != nil {
		s.sess.SetMessageCacheTTL(ttl)
	}
}

// ActivateDeferredTools promotes deferred tools in this session's registry.
func (s *Session) ActivateDeferredTools(names ...string) {
	if s == nil || s.registry == nil {
		return
	}
	for _, name := range names {
		if strings.TrimSpace(name) != "" {
			s.registry.ActivateDeferred(name)
		}
	}
}

// SetExtraEnv updates the extra host environment variables passed to shell commands.
func (s *Session) SetExtraEnv(env []string) {
	if s == nil || s.localHost == nil {
		return
	}
	s.localHost.ExtraEnv = append([]string(nil), env...)
}

// PromptTelemetry returns cumulative usage plus latest prompt context telemetry.
func (s *Session) PromptTelemetry() PromptTelemetry {
	if s == nil || s.sess == nil {
		return PromptTelemetry{}
	}
	tot, _, fallbackWin := s.sess.Telemetry()
	lastPrompt, lastCacheRead, knownWin, est := s.sess.PromptTelemetry()
	win := knownWin
	if win == 0 {
		win = fallbackWin
	}
	return PromptTelemetry{
		LastPromptTokens:    lastPrompt,
		LastCacheReadTokens: lastCacheRead,
		ContextWindow:       win,
		ContextExplicit:     knownWin > 0,
		PromptEstimated:     est,
		TotalUsage:          tot,
	}
}
