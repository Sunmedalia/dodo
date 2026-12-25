package server

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
	gitservice "dodo/internal/git"
	"dodo/internal/server/muxrpc"
)

const muxPSCacheTTL = 2 * time.Second

type psCacheState struct {
	mu           sync.Mutex
	at           time.Time
	wsFilter     string
	includePorts bool
	resp         muxrpc.PSResult
}

func (c *psCacheState) get(wsFilter string, includePorts bool) (muxrpc.PSResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < muxPSCacheTTL &&
		c.wsFilter == wsFilter && c.includePorts == includePorts {
		return clonePSResult(c.resp), true
	}
	return muxrpc.PSResult{}, false
}

func (c *psCacheState) set(wsFilter string, includePorts bool, resp muxrpc.PSResult) {
	c.mu.Lock()
	c.at = time.Now()
	c.wsFilter = wsFilter
	c.includePorts = includePorts
	c.resp = clonePSResult(resp)
	c.mu.Unlock()
}

// WorkspacePSDomain aggregates cross-worktree status (Git dirty/ahead/behind,
// Diff review counts, aggregated Agent & blocked state, setup state, and
// listening ports) using bounded concurrency and a short TTL cache.
func (d *ControlDispatcher) WorkspacePSDomain(ctx context.Context, req muxrpc.PSRequest) (muxrpc.PSResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.PSResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	includePorts := true
	if req.IncludePorts != nil {
		includePorts = *req.IncludePorts
	}
	wsFilter := strings.TrimSpace(req.Workspace)

	if !req.NoCache {
		if cached, ok := d.psCache.get(wsFilter, includePorts); ok {
			return cached, nil
		}
	}

	psSnap, err := d.k.SnapshotWorkspacePS(wsFilter)
	if err != nil {
		return muxrpc.PSResult{}, err
	}

	portsByWS := map[int][]appport.PortInfo{}
	if includePorts {
		if pres, pErr := d.ListListeningPorts(wsFilter); pErr == nil {
			for _, pt := range pres.Ports {
				portsByWS[pt.WorkspaceID] = append(portsByWS[pt.WorkspaceID], pt)
			}
		}
	}

	type gitProbeResult struct {
		dirty      bool
		dirtyFiles int
		ahead      int
		behind     int
		baseBranch string
		conflicts  bool
	}
	gitResults := make([]gitProbeResult, len(psSnap.Workspaces))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range psSnap.Workspaces {
		i := i
		sn := psSnap.Workspaces[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if sn.Worktree && sn.Branch != "" {
				st, err := gitservice.InspectWorktreeMerge(probeCtx, psSnap.RepoRoot, sn.Root, sn.Branch, sn.BaseRef)
				if err == nil || errors.Is(err, gitservice.ErrMergeTreeUnsupported) {
					gitResults[i] = gitProbeResult{
						dirty:      st.Dirty,
						dirtyFiles: st.ChangedFiles,
						ahead:      st.Ahead,
						behind:     st.Behind,
						baseBranch: st.BaseBranch,
						conflicts:  st.MergeConflicts,
					}
					return
				}
			}
			if dirty, changed, err := gitservice.WorktreeDirty(probeCtx, filepath.Clean(sn.Root)); err == nil {
				gitResults[i] = gitProbeResult{
					dirty:      dirty,
					dirtyFiles: changed,
				}
			}
		}()
	}
	wg.Wait()

	out := make([]muxrpc.WorkspacePSInfo, len(psSnap.Workspaces))
	for i, sn := range psSnap.Workspaces {
		gr := gitResults[i]
		item := muxrpc.WorkspacePSInfo{
			DaemonID:           sn.DaemonID,
			Ref:                sn.Ref,
			UID:                sn.UID,
			ID:                 sn.ID,
			Title:              sn.Title,
			Active:             sn.Active,
			Worktree:           sn.Worktree,
			Root:               sn.Root,
			Branch:             sn.Branch,
			BaseBranch:         gr.baseBranch,
			Dirty:              gr.dirty,
			DirtyFiles:         gr.dirtyFiles,
			Ahead:              gr.ahead,
			Behind:             gr.behind,
			MergeConflicts:     gr.conflicts,
			PendingReviews:     sn.PendingReviews,
			AgentState:         sn.AgentState,
			ActiveAgents:       sn.ActiveAgents,
			RunningAgents:      sn.RunningAgents,
			PendingPermissions: sn.PendingPermissions,
			BlockedPaneRef:     sn.BlockedPaneRef,
			BlockSource:        sn.BlockSource,
			BlockSummary:       sn.BlockSummary,
			SetupState:         sn.SetupState,
			TabCount:           sn.TabCount,
			PaneCount:          sn.PaneCount,
			LastActivityMs:     sn.LastActivityMs,
		}
		if ports := portsByWS[item.ID]; len(ports) > 0 {
			item.Ports = ports
		}
		out[i] = item
	}

	resp := muxrpc.PSResult{
		DaemonID:   psSnap.DaemonID,
		Root:       psSnap.RepoRoot,
		Workspaces: out,
	}
	d.psCache.set(wsFilter, includePorts, resp)
	return resp, nil
}

func clonePSResult(in muxrpc.PSResult) muxrpc.PSResult {
	out := in
	if len(in.Workspaces) > 0 {
		out.Workspaces = make([]muxrpc.WorkspacePSInfo, len(in.Workspaces))
		for i, ws := range in.Workspaces {
			cp := ws
			if len(ws.Ports) > 0 {
				cp.Ports = append([]appport.PortInfo(nil), ws.Ports...)
			}
			out.Workspaces[i] = cp
		}
	}
	return out
}
