package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
)

type mcpConnectTask struct {
	id  string
	gen uint64
}

// Reconcile synchronizes live MCP connections with targetEntries.
// Unchanged healthy connections are kept alive; removed/disabled/changed servers
// are cleanly disconnected and their tools unregistered before reconnecting.
// Credentials are resolved strictly by (server ID, config source, workspace scope,
// connection target) binding so overrides or target changes never inherit prior secrets.
func (m *MCPManager) Reconcile(ctx context.Context, targetEntries []config.DiscoveredMCPServer, mcpSecrets map[string]config.BoundMCPSecret) []string {
	notes, _ := m.ReconcileWithRevision(ctx, 0, targetEntries, mcpSecrets)
	return notes
}

// ReconcileWithRevision synchronizes live MCP connections with targetEntries only if
// the manager is still open, ctx is not cancelled, and rev is at least the highest
// revision already applied (when rev > 0). Returns (notes, applied).
func (m *MCPManager) ReconcileWithRevision(ctx context.Context, rev uint64, targetEntries []config.DiscoveredMCPServer, mcpSecrets map[string]config.BoundMCPSecret) ([]string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, false
	}
	targetByID := make(map[string]config.DiscoveredMCPServer, len(targetEntries))
	for _, e := range targetEntries {
		targetByID[e.ID] = e
	}

	var (
		toClose   []*MCPClient
		toCancel  []context.CancelFunc
		toConnect []mcpConnectTask
		notes     []string
	)

	m.mu.Lock()
	if m.closed || ctx.Err() != nil {
		m.mu.Unlock()
		return nil, false
	}
	if rev > 0 && rev < m.appliedRev {
		m.mu.Unlock()
		return nil, false
	}
	if rev > m.appliedRev {
		m.appliedRev = rev
	}
	if len(m.servers) == 0 && len(targetEntries) == 0 {
		m.mu.Unlock()
		return nil, true
	}
	// 1. Remove servers no longer in targetEntries.
	for id, srv := range m.servers {
		if _, ok := targetByID[id]; !ok {
			if srv.cancel != nil {
				toCancel = append(toCancel, srv.cancel)
				srv.cancel = nil
			}
			srv.attemptGen = m.nextGenLocked()
			if srv.client != nil {
				toClose = append(toClose, srv.client)
				srv.client = nil
			}
			m.unregisterServerToolsLocked(id)
			delete(m.servers, id)
		}
	}

	// 2. Reconcile existing & new entries.
	for _, rawEntry := range targetEntries {
		entry := rawEntry
		entry.Source = entry.EffectiveSource()
		entry.BindingScope = entry.EffectiveBindingScope()
		entry.Config = config.CloneMCPServerConfig(rawEntry.Config)

		secrets, rebindRequired := config.ResolveBoundMCPSecrets(entry, mcpSecrets)
		fp := mcpEntryFingerprint(entry, secrets)
		existing := m.servers[entry.ID]

		if entry.Error != "" {
			if existing != nil {
				if existing.cancel != nil {
					toCancel = append(toCancel, existing.cancel)
					existing.cancel = nil
				}
				if existing.client != nil {
					toClose = append(toClose, existing.client)
					m.unregisterServerToolsLocked(entry.ID)
				}
			}
			gen := m.nextGenLocked()
			m.servers[entry.ID] = &managedMCPServer{
				entry:                entry,
				secrets:              secrets,
				secretRebindRequired: rebindRequired,
				fingerprint:          fp,
				attemptGen:           gen,
				status: MCPServerStatus{
					ID:                   entry.ID,
					Source:               entry.Source,
					BindingScope:         entry.BindingScope,
					Config:               config.CloneMCPServerConfig(entry.Config),
					State:                MCPStateError,
					LastError:            entry.Error,
					SecretRebindRequired: rebindRequired,
				},
			}
			notes = append(notes, fmt.Sprintf("MCP %s config error: %s", entry.ID, entry.Error))
			continue
		}

		if entry.Config.Disabled {
			if existing != nil {
				if existing.cancel != nil {
					toCancel = append(toCancel, existing.cancel)
					existing.cancel = nil
				}
				if existing.client != nil {
					toClose = append(toClose, existing.client)
					m.unregisterServerToolsLocked(entry.ID)
				}
			}
			gen := m.nextGenLocked()
			m.servers[entry.ID] = &managedMCPServer{
				entry:                entry,
				secrets:              secrets,
				secretRebindRequired: rebindRequired,
				fingerprint:          fp,
				attemptGen:           gen,
				status: MCPServerStatus{
					ID:                   entry.ID,
					Source:               entry.Source,
					BindingScope:         entry.BindingScope,
					Config:               config.CloneMCPServerConfig(entry.Config),
					State:                MCPStateDisabled,
					SecretRebindRequired: rebindRequired,
				},
			}
			continue
		}

		if rebindRequired {
			notes = append(notes, fmt.Sprintf("MCP %s: saved credentials belong to a different source or target and were withheld; re-bind in Agent Config → MCP", entry.ID))
		}

		// Keep healthy or in-flight unchanged connections intact (avoid killing an
		// active handshake when a concurrent Reconcile arrives with identical config).
		if existing != nil && existing.fingerprint == fp &&
			((existing.client != nil && existing.status.State == MCPStateConnected) || existing.status.State == MCPStateConnecting) {
			existing.entry = entry
			existing.secretRebindRequired = rebindRequired
			existing.status.Source = entry.Source
			existing.status.BindingScope = entry.BindingScope
			existing.status.SecretRebindRequired = rebindRequired
			continue
		}

		if existing != nil {
			if existing.cancel != nil {
				toCancel = append(toCancel, existing.cancel)
				existing.cancel = nil
			}
			if existing.client != nil {
				toClose = append(toClose, existing.client)
				m.unregisterServerToolsLocked(entry.ID)
			}
		}
		gen := m.nextGenLocked()
		m.servers[entry.ID] = &managedMCPServer{
			entry:                entry,
			secrets:              secrets,
			secretRebindRequired: rebindRequired,
			fingerprint:          fp,
			attemptGen:           gen,
			status: MCPServerStatus{
				ID:                   entry.ID,
				Source:               entry.Source,
				BindingScope:         entry.BindingScope,
				Config:               config.CloneMCPServerConfig(entry.Config),
				State:                MCPStateConnecting,
				SecretRebindRequired: rebindRequired,
			},
		}
		toConnect = append(toConnect, mcpConnectTask{id: entry.ID, gen: gen})
	}
	m.syncResourceToolLocked()
	m.syncMCPCallToolLocked()
	m.mu.Unlock()

	for _, cancel := range toCancel {
		cancel()
	}
	for _, cl := range toClose {
		_ = cl.Close()
	}
	m.notifyChanged()

	if len(toConnect) == 0 {
		return notes, true
	}
	// Connect independent MCP servers concurrently with bounded parallelism so
	// one slow stdio/HTTP server never blocks others or exhausts a shared budget.
	const maxParallelMCPConnect = 8
	results := make([]string, len(toConnect))
	started := make([]bool, len(toConnect))
	sem := make(chan struct{}, min(len(toConnect), maxParallelMCPConnect))
	var wg sync.WaitGroup
	for i, task := range toConnect {
		if ctx.Err() != nil {
			break
		}
		started[i] = true
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, t mcpConnectTask) {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil {
				m.markConnectCancelled(t.id, t.gen)
				return
			}
			if note, err := m.connectServer(ctx, t.id, t.gen); err != nil {
				results[idx] = fmt.Sprintf("MCP %s unavailable: %v", t.id, err)
			} else if note != "" {
				results[idx] = note
			}
		}(i, task)
	}
	wg.Wait()
	cancelledAny := false
	for i, task := range toConnect {
		if !started[i] {
			if m.markConnectCancelled(task.id, task.gen) {
				cancelledAny = true
			}
		}
	}
	if cancelledAny {
		m.notifyChanged()
	}
	for _, r := range results {
		if r != "" {
			notes = append(notes, r)
		}
	}
	return notes, true
}

func (m *MCPManager) markConnectCancelled(id string, expectedGen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.servers[id]
	if m.closed || cur == nil || cur.attemptGen != expectedGen || cur.status.State != MCPStateConnecting {
		return false
	}
	cur.cancel = nil
	cur.status.State = MCPStateDisconnected
	cur.status.LastError = "connection cancelled"
	return true
}

// ReconnectOne disconnects (if connected) and reconnects server id.
func (m *MCPManager) ReconnectOne(ctx context.Context, id string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.DisconnectOne(id)
	m.mu.Lock()
	if m.closed || ctx.Err() != nil {
		m.mu.Unlock()
		return "", ErrMCPNotConnected
	}
	srv, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return "", fmt.Errorf("unknown MCP server %q", id)
	}
	if srv.entry.Config.Disabled {
		m.mu.Unlock()
		return "", fmt.Errorf("MCP server %q is disabled", id)
	}
	if srv.cancel != nil {
		prevCancel := srv.cancel
		srv.cancel = nil
		prevCancel()
	}
	gen := m.nextGenLocked()
	srv.attemptGen = gen
	srv.status.State = MCPStateConnecting
	srv.status.LastError = ""
	m.mu.Unlock()
	m.notifyChanged()
	return m.connectServer(ctx, id, gen)
}

// DisconnectOne closes server id, cancels any in-flight handshake, and unregisters its tools.
func (m *MCPManager) DisconnectOne(id string) {
	m.mu.Lock()
	srv := m.servers[id]
	var (
		cl     *MCPClient
		cancel context.CancelFunc
	)
	if srv != nil {
		cancel = srv.cancel
		srv.cancel = nil
		srv.attemptGen = m.nextGenLocked()
		cl = srv.client
		srv.client = nil
		m.unregisterServerToolsLocked(id)
		if srv.entry.Config.Disabled {
			srv.status.State = MCPStateDisabled
		} else {
			srv.status.State = MCPStateDisconnected
		}
		srv.status.LastError = ""
		srv.status.Tools = nil
		srv.status.Resources = nil
		srv.status.Prompts = nil
		if cl != nil {
			srv.status.StderrTail = cl.RecentStderr()
		}
		m.syncResourceToolLocked()
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cl != nil {
		_ = cl.Close()
	}
	m.notifyChanged()
}

func (m *MCPManager) connectServer(ctx context.Context, id string, expectedGen uint64) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	srv, ok := m.servers[id]
	if m.closed || !ok || srv.attemptGen != expectedGen || ctx.Err() != nil {
		m.mu.Unlock()
		return "", nil
	}
	perServerTimeout := time.Duration(srv.entry.Config.EffectiveTimeoutSec()) * time.Second
	attemptCtx, cancel := context.WithTimeout(ctx, perServerTimeout)
	if srv.cancel != nil {
		prev := srv.cancel
		prev()
	}
	srv.cancel = cancel
	entry := srv.entry
	entry.Config = config.CloneMCPServerConfig(srv.entry.Config)
	secrets := cloneStringMap(srv.secrets)
	rebindRequired := srv.secretRebindRequired
	secretEnvs := append([]string(nil), m.secretEnvNames...)
	resolver := m.toolResolver
	rt := m.httpTransport
	m.mu.Unlock()
	defer cancel()

	client, err := ConnectMCPWithOptions(attemptCtx, id, entry.Config, ConnectMCPOptions{
		Secrets:        secrets,
		SecretEnvNames: secretEnvs,
		WorkspaceScope: entry.EffectiveSource() != "global",
		ToolResolver:   resolver,
		HTTPTransport:  rt,
	})
	if err != nil {
		m.mu.Lock()
		cur := m.servers[id]
		if m.closed || cur == nil || cur.attemptGen != expectedGen {
			m.mu.Unlock()
			return "", nil
		}
		cur.cancel = nil
		cur.status.State = MCPStateError
		cur.status.LastError = err.Error()
		m.mu.Unlock()
		m.notifyChanged()
		return "", err
	}

	caps := client.Capabilities()
	info := client.ServerInfo()

	var (
		toolDescs []MCPToolDescriptor
		resDescs  []MCPResourceDescriptor
		prmDescs  []MCPPromptDescriptor
	)
	if list, lerr := client.ListTools(attemptCtx); lerr == nil {
		toolDescs = list
	} else if caps.Tools || (!caps.Resources && !caps.Prompts) {
		stderr := client.RecentStderr()
		_ = client.Close()
		m.mu.Lock()
		cur := m.servers[id]
		if m.closed || cur == nil || cur.attemptGen != expectedGen {
			m.mu.Unlock()
			return "", nil
		}
		cur.cancel = nil
		cur.status.State = MCPStateError
		cur.status.LastError = fmt.Sprintf("tools/list failed: %v", lerr)
		cur.status.StderrTail = stderr
		m.mu.Unlock()
		m.notifyChanged()
		return "", fmt.Errorf("tools/list failed: %w", lerr)
	}
	if caps.Resources {
		if list, rerr := client.ListResources(attemptCtx); rerr == nil {
			resDescs = list
		}
	}
	if caps.Prompts {
		if list, perr := client.ListPrompts(attemptCtx); perr == nil {
			prmDescs = list
		}
	}

	m.mu.Lock()
	cur := m.servers[id]
	if m.closed || cur == nil || cur.attemptGen != expectedGen {
		m.mu.Unlock()
		_ = client.Close()
		return "", nil
	}
	cur.cancel = nil
	if cur.client != nil {
		old := cur.client
		go old.Close()
	}
	cur.client = client
	client.SetOnDisconnect(func(derr error) {
		m.handleClientDisconnect(id, expectedGen, client, derr)
	})
	cur.status = MCPServerStatus{
		ID:                   id,
		Source:               entry.Source,
		BindingScope:         entry.BindingScope,
		Config:               config.CloneMCPServerConfig(entry.Config),
		State:                MCPStateConnected,
		ServerName:           info.Name,
		ServerVersion:        info.Version,
		Capabilities:         caps,
		Tools:                toolDescs,
		Resources:            resDescs,
		Prompts:              prmDescs,
		StderrTail:           client.RecentStderr(),
		SecretRebindRequired: rebindRequired,
		ConnectedAt:          time.Now(),
	}
	m.unregisterServerToolsLocked(id)
	deferTools := m.shouldDeferToolsLocked(id, len(toolDescs))
	if m.registry != nil {
		for _, d := range toolDescs {
			adapter := MCPToolAdapter{
				Client: client,
				Desc:   d,
				Reconnect: func(rctx context.Context, serverID string) (*MCPClient, error) {
					return m.reconnectClient(rctx, serverID)
				},
			}
			if deferTools {
				m.registry.RegisterDeferred(adapter)
			} else {
				m.registry.Register(adapter)
			}
		}
	}
	m.syncResourceToolLocked()
	m.syncMCPCallToolLocked()
	m.mu.Unlock()
	m.notifyChanged()

	var capsSummary []string
	capsSummary = append(capsSummary, fmt.Sprintf("%d tool(s)", len(toolDescs)))
	if len(resDescs) > 0 {
		capsSummary = append(capsSummary, fmt.Sprintf("%d resource(s)", len(resDescs)))
	}
	if len(prmDescs) > 0 {
		capsSummary = append(capsSummary, fmt.Sprintf("%d prompt(s)", len(prmDescs)))
	}
	return fmt.Sprintf("MCP %s connected (%s)", id, strings.Join(capsSummary, ", ")), nil
}

func (m *MCPManager) unregisterServerToolsLocked(serverID string) {
	if m.registry == nil {
		return
	}
	m.registry.UnregisterWhere(func(t Tool) bool {
		if adapter, ok := t.(MCPToolAdapter); ok {
			return adapter.Desc.ServerID == serverID
		}
		return false
	})
}

func (m *MCPManager) handleClientDisconnect(id string, expectedGen uint64, client *MCPClient, derr error) {
	m.mu.Lock()
	cur := m.servers[id]
	if m.closed || cur == nil || cur.attemptGen != expectedGen || cur.client != client {
		m.mu.Unlock()
		return
	}
	cur.client = nil
	cur.status.State = MCPStateError
	if derr != nil {
		cur.status.LastError = fmt.Sprintf("disconnected unexpectedly: %v", derr)
	} else {
		cur.status.LastError = "disconnected unexpectedly"
	}
	if tail := client.RecentStderr(); tail != "" {
		cur.status.StderrTail = tail
	}
	m.unregisterServerToolsLocked(id)
	m.syncResourceToolLocked()
	m.mu.Unlock()
	_ = client.Close()
	m.notifyChanged()
}

func (m *MCPManager) reconnectClient(ctx context.Context, serverID string) (*MCPClient, error) {
	if _, err := m.ReconnectOne(ctx, serverID); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if srv := m.servers[serverID]; srv != nil && srv.client != nil && srv.status.State == MCPStateConnected {
		return srv.client, nil
	}
	return nil, ErrMCPNotConnected
}
