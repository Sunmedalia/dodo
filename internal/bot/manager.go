package bot

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/config"
)

// ProfilesProvider returns the full effective Bot profile slice, per-bot
// stored secret keys, and the default Bot ID.
type ProfilesProvider func() (profiles []config.BotProfile, storedKeys map[string]string, defaultID string)

// Manager owns one persistent Bot Session per configured BotProfile and routes
// multi-bot operations cleanly.
type Manager struct {
	ops              WorkbenchOps
	profilesProvider ProfilesProvider
	providerFactory  ProviderFactory
	onEvent          func(Event)

	mu       sync.Mutex
	sessions map[string]*Session
	closed   bool
}

// ManagerOptions configures a multi-bot Manager.
type ManagerOptions struct {
	Ops              WorkbenchOps
	ProfilesProvider ProfilesProvider
	ConfigProvider   func() (config.BotConfig, string) // legacy single-bot fallback
	ProviderFactory  ProviderFactory
	OnEvent          func(Event)
}

// NewManager creates a multi-bot Manager.
func NewManager(opts ManagerOptions) *Manager {
	pp := opts.ProfilesProvider
	if pp == nil {
		cp := opts.ConfigProvider
		if cp == nil {
			cp = func() (config.BotConfig, string) {
				return config.DefaultBotConfig(), ""
			}
		}
		pp = func() ([]config.BotProfile, map[string]string, string) {
			cfg, key := cp()
			prof := profileFromLegacyBotConfig(config.DefaultBotID, cfg)
			keys := map[string]string{}
			if key != "" {
				keys[prof.ID] = key
			}
			return []config.BotProfile{prof}, keys, prof.ID
		}
	}
	return &Manager{
		ops:              opts.Ops,
		profilesProvider: pp,
		providerFactory:  opts.ProviderFactory,
		onEvent:          opts.OnEvent,
		sessions:         make(map[string]*Session),
	}
}

func (m *Manager) loadCatalog() ([]config.BotProfile, map[string]string, string) {
	profs, keys, defID := m.profilesProvider()
	if len(profs) == 0 {
		profs = []config.BotProfile{profileFromLegacyBotConfig(config.DefaultBotID, config.DefaultBotConfig())}
	}
	if defID == "" {
		defID = profs[0].ID
	}
	return profs, keys, defID
}

func matchBotProfile(profs []config.BotProfile, defID, botSpec string) (config.BotProfile, bool) {
	spec := strings.TrimSpace(botSpec)
	if spec == "" {
		for _, p := range profs {
			if p.ID == defID {
				return p, true
			}
		}
		if len(profs) > 0 {
			return profs[0], true
		}
		return config.BotProfile{}, false
	}
	for _, p := range profs {
		if strings.EqualFold(p.ID, spec) {
			return p, true
		}
	}
	for _, p := range profs {
		if strings.EqualFold(strings.TrimSpace(p.Name), spec) {
			return p, true
		}
	}
	return config.BotProfile{}, false
}

func (m *Manager) ensureSessionLocked(id string) *Session {
	if s, ok := m.sessions[id]; ok && s != nil {
		return s
	}
	targetID := id
	s := NewSession(Options{
		BotID: targetID,
		Ops:   m.ops,
		ProfileProvider: func() (config.BotProfile, string) {
			profs, keys, defID := m.loadCatalog()
			p, ok := matchBotProfile(profs, defID, targetID)
			if !ok {
				return profileFromLegacyBotConfig(targetID, config.DefaultBotConfig()), ""
			}
			return p, keys[p.ID]
		},
		ProviderFactory: m.providerFactory,
		OnEvent:         m.onEvent,
	})
	m.sessions[targetID] = s
	return s
}

func (m *Manager) resolveSession(botSpec string) (*Session, string, error) {
	profs, _, defID := m.loadCatalog()
	prof, ok := matchBotProfile(profs, defID, botSpec)
	if !ok {
		return nil, "", appport.NewError(appport.CodeNotFound, fmt.Sprintf("bot %q not found", botSpec))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, "", appport.NewError(appport.CodeUnavailable, "Dodo Bot manager is closed")
	}
	return m.ensureSessionLocked(prof.ID), defID, nil
}

// List returns summaries for every configured Bot profile along with default ID.
func (m *Manager) List() appport.BotListResult {
	profs, _, defID := m.loadCatalog()
	m.mu.Lock()
	sessions := make([]*Session, len(profs))
	if !m.closed {
		for i, p := range profs {
			sessions[i] = m.ensureSessionLocked(p.ID)
		}
	}
	m.mu.Unlock()

	summaries := make([]appport.BotSummary, 0, len(profs))
	for i, p := range profs {
		if sessions[i] != nil {
			summaries = append(summaries, sessions[i].Summary(p.ID == defID))
		}
	}
	return appport.BotListResult{
		DefaultBotID: defID,
		Bots:         summaries,
	}
}

// SyncProfiles closes orphaned sessions after profile removal and emits bot.updated.
func (m *Manager) SyncProfiles(detail string) {
	profs, _, _ := m.loadCatalog()
	keep := make(map[string]bool, len(profs))
	for _, p := range profs {
		keep[p.ID] = true
	}
	var removed []*Session
	m.mu.Lock()
	for id, s := range m.sessions {
		if !keep[id] {
			delete(m.sessions, id)
			removed = append(removed, s)
		}
	}
	m.mu.Unlock()
	for _, s := range removed {
		if s != nil {
			s.Close()
		}
	}
	if m.onEvent != nil {
		m.onEvent(Event{Type: "bot.updated", Detail: detail})
	}
}

// Snapshot returns the snapshot for botID (or the default Bot when empty).
func (m *Manager) Snapshot(botID string) (appport.BotSnapshot, error) {
	sess, _, err := m.resolveSession(botID)
	if err != nil {
		return appport.BotSnapshot{}, err
	}
	return sess.Snapshot(), nil
}

// Send dispatches a turn to req.BotID (or the default Bot when empty).
func (m *Manager) Send(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	sess, _, err := m.resolveSession(req.BotID)
	if err != nil {
		return appport.BotActionResult{}, err
	}
	return sess.Send(ctx, req)
}

// Cancel cancels an in-flight turn on botID.
func (m *Manager) Cancel(botID string) (appport.BotActionResult, error) {
	sess, _, err := m.resolveSession(botID)
	if err != nil {
		return appport.BotActionResult{}, err
	}
	return sess.Cancel(), nil
}

// Clear resets the conversation history (and backing harness PTY if any) for botID.
func (m *Manager) Clear(ctx context.Context, botID string) (appport.BotActionResult, error) {
	sess, _, err := m.resolveSession(botID)
	if err != nil {
		return appport.BotActionResult{}, err
	}
	return sess.Clear(ctx)
}

// Restart restarts botID's backing PTY/session while preserving transcript history.
func (m *Manager) Restart(ctx context.Context, botID string) (appport.BotActionResult, error) {
	sess, _, err := m.resolveSession(botID)
	if err != nil {
		return appport.BotActionResult{}, err
	}
	return sess.Restart(ctx)
}

// Confirm approves or denies a pending confirmation on req.BotID (or finds the active pending confirm).
func (m *Manager) Confirm(req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	cid := strings.TrimSpace(req.ConfirmID)
	if cid == "" {
		return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, "confirmation ID is required")
	}
	if strings.TrimSpace(req.BotID) != "" {
		sess, _, err := m.resolveSession(req.BotID)
		if err != nil {
			return appport.BotActionResult{}, err
		}
		return sess.Confirm(req)
	}
	m.mu.Lock()
	candidates := make([]*Session, 0, len(m.sessions))
	for _, sess := range m.sessions {
		candidates = append(candidates, sess)
	}
	m.mu.Unlock()
	var match *Session
	for _, sess := range candidates {
		sess.mu.Lock()
		matches := sess.pendingConfirm != nil && sess.pendingConfirm.ID == cid
		sess.mu.Unlock()
		if !matches {
			continue
		}
		if match != nil {
			return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, "ambiguous confirmation ID; specify bot ID")
		}
		match = sess
	}
	if match == nil {
		return appport.BotActionResult{}, appport.NewError(appport.CodeNotFound, "no matching confirmation")
	}
	// Confirm rechecks the ID under the session lock in case the turn ended.
	return match.Confirm(req)
}

// SetMode changes the live permission mode for req.BotID.
func (m *Manager) SetMode(req appport.BotSetModeRequest) (appport.BotActionResult, error) {
	sess, _, err := m.resolveSession(req.BotID)
	if err != nil {
		return appport.BotActionResult{}, err
	}
	if !config.ValidBotPermissionMode(req.PermissionMode) {
		return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, "invalid bot permission mode")
	}
	return sess.setPermissionMode(req.PermissionMode, req.Persist), nil
}

// BindPane binds a PaneBot UID/Ref to req.BotID.
func (m *Manager) BindPane(req appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	sess, _, err := m.resolveSession(req.BotID)
	if err != nil {
		return appport.BotActionResult{}, err
	}
	return sess.BindPane(req.SelfPaneUID, req.SelfPaneRef), nil
}

// NotifyBackingPaneExited notifies the matching Bot session that its backing PTY exited.
func (m *Manager) NotifyBackingPaneExited(botID, paneUID string, exitCode int) {
	m.mu.Lock()
	var targets []*Session
	if botID != "" {
		if s := m.sessions[botID]; s != nil {
			targets = []*Session{s}
		}
	} else {
		for _, s := range m.sessions {
			targets = append(targets, s)
		}
	}
	m.mu.Unlock()
	for _, s := range targets {
		if s != nil {
			s.NotifyBackingPaneExited(paneUID, exitCode)
		}
	}
}

// WaitIdle blocks until the target Bot session finishes its active turn (empty botID waits for all).
func (m *Manager) WaitIdle(ctx context.Context, botID string) error {
	if strings.TrimSpace(botID) != "" {
		sess, _, err := m.resolveSession(botID)
		if err != nil {
			return err
		}
		return sess.WaitIdle(ctx)
	}
	m.mu.Lock()
	all := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.mu.Unlock()
	for _, s := range all {
		if err := s.WaitIdle(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Close closes every managed Bot session.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	all := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.sessions = nil
	m.mu.Unlock()
	for _, s := range all {
		if s != nil {
			s.Close()
		}
	}
}
