package client_test

import (
	"context"
	"encoding/json"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
)

func TestRPCClientWorkbenchDomainActionsAndErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var actions []string
	wb := client.NewRPCClient("inmem", client.Options{
		ClientID: "unit-rpc",
		Control: func(_ context.Context, _ string, action string, req, resp any) error {
			actions = append(actions, action)
			var payload []byte
			switch action {
			case daemon.ActionMuxFilesTree:
				payload, _ = json.Marshal(daemon.MuxFilesTreeResponse{
					WorkspaceID: 1,
					Root:        "/repo",
					Entries:     []daemon.MuxFilesTreeEntry{{Path: "/repo/a.go", RelPath: "a.go", Name: "a.go"}},
				})
			case daemon.ActionMuxFilesPreview:
				payload, _ = json.Marshal(daemon.MuxFilePreviewResponse{
					WorkspaceID: 1, RelPath: "a.go", Lines: []string{"package main"}, TotalLines: 1, StartLine: 1,
				})
			case daemon.ActionMuxFilesSearch:
				payload, _ = json.Marshal(daemon.MuxFileSearchResponse{
					WorkspaceID: 1, Query: "main", Hits: []daemon.MuxFileSearchHit{{RelPath: "a.go", Line: 1, Text: "package main"}},
				})
			case daemon.ActionMuxGitStatus:
				payload, _ = json.Marshal(daemon.MuxGitStatusResponse{
					WorkspaceID: 1, Branch: "main", Files: []daemon.MuxGitFileStatus{{Path: "a.go", Changed: true}},
				})
			case daemon.ActionMuxGitDiff:
				payload, _ = json.Marshal(daemon.MuxGitDiffResponse{WorkspaceID: 1, Path: "a.go", Diff: "+hi"})
			case daemon.ActionMuxGitStage, daemon.ActionMuxGitCommit, daemon.ActionMuxGitBranch, daemon.ActionMuxWorktreeRemove:
				payload, _ = json.Marshal(daemon.MuxGitActionResponse{OK: true, WorkspaceID: 1, Message: "done"})
			case daemon.ActionMuxGitBranches:
				payload, _ = json.Marshal(daemon.MuxGitBranchesResponse{
					WorkspaceID: 1, Branches: []daemon.MuxGitBranchInfo{{Name: "main", Current: true}},
				})
			case daemon.ActionMuxGitLog:
				payload, _ = json.Marshal(daemon.MuxGitLogResponse{
					WorkspaceID: 1, Commits: []daemon.MuxGitCommitSummary{{Hash: "abc1234", Subject: "init"}},
				})
			case daemon.ActionMuxWorktreeList:
				payload, _ = json.Marshal(daemon.MuxWorktreeListResponse{
					Root: "/repo", Worktrees: []daemon.MuxWorktreeInfo{{Path: "/repo", Branch: "main", IsMain: true}},
				})
			case daemon.ActionMuxWorktreeCreate:
				payload, _ = json.Marshal(daemon.MuxWorktreeCreateResponse{
					OK:            true,
					ActivePaneUID: "pn_wt1",
					Workspace:     daemon.MuxWorkspaceInfo{ID: 2, Ref: "w2", Title: "feat", Worktree: true, Branch: "dodo/feat"},
				})
			case daemon.ActionMuxConfigGet, daemon.ActionMuxConfigUpdate, daemon.ActionMuxConfigReload:
				payload, _ = json.Marshal(daemon.MuxConfigSnapshot{
					UserName:        "alice",
					DefaultProvider: "openai",
					DefaultModel:    "gpt-5",
					AvailableThemes: []string{"dodo"},
					Providers:       []daemon.MuxProviderSummary{{ID: "openai", HasAPIKey: true, ModelCount: 1}},
					Models:          []daemon.MuxModelSummary{{ProviderID: "openai", ModelID: "gpt-5", IsDefault: true}},
				})
			case daemon.ActionMuxGroup:
				rawReq, _ := json.Marshal(req)
				var m map[string]any
				_ = json.Unmarshal(rawReq, &m)
				switch m["op"] {
				case "group.candidates":
					payload, _ = json.Marshal(map[string]any{
						"ok":         true,
						"candidates": []appport.GroupCandidate{{AgentID: "dodo", SuggestedAlias: "dodo"}},
					})
				case "group.add_member", "group.remove_member":
					payload, _ = json.Marshal(map[string]any{
						"ok":     true,
						"member": appport.GroupMemberSummary{Alias: "dodo", AgentID: "dodo"},
					})
				case "group.topic", "group.archive", "group.unarchive", "group.delete":
					payload, _ = json.Marshal(map[string]any{
						"ok":    true,
						"group": appport.GroupSummary{ID: "grp_1", Name: "team"},
					})
				case "group.wake":
					payload, _ = json.Marshal(map[string]any{
						"ok":         true,
						"wakeResult": appport.GroupWakeResult{GroupID: "grp_1", AlreadyOnline: 1},
					})
				case "group.hide":
					payload, _ = json.Marshal(map[string]any{
						"ok":         true,
						"hideResult": appport.GroupHideResult{GroupID: "grp_1", Hidden: []string{"dodo"}},
					})
				}
			default:
				return &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unexpected " + action}
			}
			if resp != nil && len(payload) > 0 {
				return json.Unmarshal(payload, resp)
			}
			return nil
		},
	})

	if wb.Files == nil || wb.Git == nil || wb.Config == nil || wb.GroupMembers == nil {
		t.Fatal("expected Files, Git, Config, and GroupMembers ports wired on RPCClient")
	}

	if res, err := wb.Files.ListFilesTree(ctx, appport.FilesTreeRequest{WorkspaceID: 1}); err != nil || len(res.Entries) != 1 {
		t.Fatalf("ListFilesTree: %+v err=%v", res, err)
	}
	if res, err := wb.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{Path: "a.go"}); err != nil || len(res.Lines) != 1 {
		t.Fatalf("ReadFilePreview: %+v err=%v", res, err)
	}
	if res, err := wb.Files.SearchFiles(ctx, appport.FileSearchRequest{Query: "main"}); err != nil || len(res.Hits) != 1 {
		t.Fatalf("SearchFiles: %+v err=%v", res, err)
	}
	if res, err := wb.Git.GitStatus(ctx, appport.GitTargetRequest{}); err != nil || res.Branch != "main" {
		t.Fatalf("GitStatus: %+v err=%v", res, err)
	}
	if res, err := wb.Git.GitDiff(ctx, appport.GitDiffRequest{Path: "a.go"}); err != nil || res.Diff != "+hi" {
		t.Fatalf("GitDiff: %+v err=%v", res, err)
	}
	if _, err := wb.Git.GitStage(ctx, appport.GitStageRequest{Op: "stage", Path: "a.go"}); err != nil {
		t.Fatalf("GitStage: %v", err)
	}
	if _, err := wb.Git.GitCommit(ctx, appport.GitCommitRequest{Message: "ok"}); err != nil {
		t.Fatalf("GitCommit: %v", err)
	}
	if res, err := wb.Git.GitBranches(ctx, appport.GitTargetRequest{}); err != nil || len(res.Branches) != 1 {
		t.Fatalf("GitBranches: %+v err=%v", res, err)
	}
	if _, err := wb.Git.GitBranchAction(ctx, appport.GitBranchActionRequest{Op: "switch", Name: "main"}); err != nil {
		t.Fatalf("GitBranchAction: %v", err)
	}
	if res, err := wb.Git.GitLog(ctx, appport.GitLogRequest{Limit: 10}); err != nil || len(res.Commits) != 1 {
		t.Fatalf("GitLog: %+v err=%v", res, err)
	}
	if res, err := wb.Git.ListWorktrees(ctx, appport.GitTargetRequest{}); err != nil || len(res.Worktrees) != 1 {
		t.Fatalf("ListWorktrees: %+v err=%v", res, err)
	}
	if ws, err := wb.Git.CreateWorktree(ctx, appport.WorktreeCreateRequest{Name: "feat"}); err != nil || ws.ActivePaneUID != "pn_wt1" {
		t.Fatalf("CreateWorktree: %+v err=%v", ws, err)
	}
	if _, err := wb.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{Target: "w2"}); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
	if cfg, err := wb.Config.GetConfig(ctx); err != nil || cfg.DefaultModel != "gpt-5" {
		t.Fatalf("GetConfig: %+v err=%v", cfg, err)
	}
	if _, err := wb.Config.UpdateConfig(ctx, appport.ConfigUpdateRequest{}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if _, err := wb.Config.ReloadConfig(ctx); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if cands, err := wb.GroupMembers.ListGroupCandidates(ctx, "grp_1"); err != nil || len(cands) != 1 {
		t.Fatalf("ListGroupCandidates: %+v err=%v", cands, err)
	}
	if mem, err := wb.GroupMembers.AddGroupMember(ctx, appport.GroupAddMemberRequest{Group: "grp_1", AgentID: "dodo"}); err != nil || mem.Alias != "dodo" {
		t.Fatalf("AddGroupMember: %+v err=%v", mem, err)
	}
	if _, err := wb.GroupMembers.RemoveGroupMember(ctx, appport.GroupRemoveMemberRequest{Group: "grp_1", Alias: "dodo"}); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}
	if _, err := wb.GroupMembers.UpdateGroupTopic(ctx, "grp_1", "new"); err != nil {
		t.Fatalf("UpdateGroupTopic: %v", err)
	}
	if _, err := wb.GroupMembers.ArchiveGroup(ctx, "grp_1", true); err != nil {
		t.Fatalf("ArchiveGroup(true): %v", err)
	}
	if _, err := wb.GroupMembers.ArchiveGroup(ctx, "grp_1", false); err != nil {
		t.Fatalf("ArchiveGroup(false): %v", err)
	}
	if _, err := wb.GroupMembers.DeleteGroup(ctx, "grp_1"); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	if wake, err := wb.GroupMembers.WakeGroupMembers(ctx, "grp_1", nil); err != nil || wake.AlreadyOnline != 1 {
		t.Fatalf("WakeGroupMembers: %+v err=%v", wake, err)
	}
	if hide, err := wb.GroupMembers.HideGroupMembers(ctx, "grp_1", []string{"dodo"}); err != nil || len(hide.Hidden) != 1 {
		t.Fatalf("HideGroupMembers: %+v err=%v", hide, err)
	}
	if len(actions) < 25 {
		t.Fatalf("expected >= 25 dispatched RPC actions, got %d", len(actions))
	}
}

func TestRPCClientWorkbenchEmptySliceNormalization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	wb := client.NewRPCClient("inmem", client.Options{
		Control: func(_ context.Context, _ string, _ string, _, resp any) error {
			if resp != nil {
				return json.Unmarshal([]byte(`{}`), resp)
			}
			return nil
		},
	})

	if res, err := wb.Files.ListFilesTree(ctx, appport.FilesTreeRequest{}); err != nil || res.Entries == nil {
		t.Fatalf("ListFilesTree empty slice: %#v err=%v", res.Entries, err)
	}
	if res, err := wb.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{}); err != nil || res.Lines == nil {
		t.Fatalf("ReadFilePreview empty slice: %#v err=%v", res.Lines, err)
	}
	if res, err := wb.Files.SearchFiles(ctx, appport.FileSearchRequest{}); err != nil || res.Hits == nil {
		t.Fatalf("SearchFiles empty slice: %#v err=%v", res.Hits, err)
	}
	if res, err := wb.Git.GitStatus(ctx, appport.GitTargetRequest{}); err != nil || res.Files == nil {
		t.Fatalf("GitStatus empty slice: %#v err=%v", res.Files, err)
	}
	if res, err := wb.Git.GitBranches(ctx, appport.GitTargetRequest{}); err != nil || res.Branches == nil {
		t.Fatalf("GitBranches empty slice: %#v err=%v", res.Branches, err)
	}
	if res, err := wb.Git.GitLog(ctx, appport.GitLogRequest{}); err != nil || res.Commits == nil {
		t.Fatalf("GitLog empty slice: %#v err=%v", res.Commits, err)
	}
	if res, err := wb.Git.ListWorktrees(ctx, appport.GitTargetRequest{}); err != nil || res.Worktrees == nil {
		t.Fatalf("ListWorktrees empty slice: %#v err=%v", res.Worktrees, err)
	}
	if res, err := wb.Config.GetConfig(ctx); err != nil || res.AvailableThemes == nil || res.Providers == nil || res.Models == nil {
		t.Fatalf("GetConfig empty slices: themes=%#v providers=%#v models=%#v err=%v", res.AvailableThemes, res.Providers, res.Models, err)
	}
	if cands, err := wb.GroupMembers.ListGroupCandidates(ctx, "grp_1"); err != nil || cands == nil {
		t.Fatalf("ListGroupCandidates empty slice: %#v err=%v", cands, err)
	}
	if res, err := wb.Agent.ListRewindPoints(ctx, "p1"); err != nil || res == nil {
		t.Fatalf("ListRewindPoints empty slice: %#v err=%v", res, err)
	}
	if res, err := wb.Agent.ListAgentSessions(ctx, "p1"); err != nil || res == nil {
		t.Fatalf("ListAgentSessions empty slice: %#v err=%v", res, err)
	}
	if res, err := wb.Approvals.ListPermissions(ctx, "p1"); err != nil || res == nil {
		t.Fatalf("ListPermissions empty slice: %#v err=%v", res, err)
	}
	if res, err := wb.Inbox.PendingInboxRetries(ctx); err != nil || res.Deliveries == nil {
		t.Fatalf("PendingInboxRetries empty slice: %#v err=%v", res.Deliveries, err)
	}
	if res, err := wb.Scripts.ListScripts(ctx, ""); err != nil || res.Scripts == nil {
		t.Fatalf("ListScripts empty slice: %#v err=%v", res.Scripts, err)
	}
	if res, err := wb.Scripts.ListPorts(ctx, ""); err != nil || res.Ports == nil {
		t.Fatalf("ListPorts empty slice: %#v err=%v", res.Ports, err)
	}
}

func TestRPCClientFetchModelsExtAndLookupMetadata(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var seenActions []string
	wb := client.NewRPCClient("inmem", client.Options{
		ClientID: "unit-rpc-ext",
		Control: func(_ context.Context, _ string, action string, req, resp any) error {
			seenActions = append(seenActions, action)
			var payload []byte
			switch action {
			case daemon.ActionMuxConfigFetchModelsExt:
				payload, _ = json.Marshal(daemon.MuxFetchModelsResult{
					ProviderID:   "openai",
					LatencyMs:    28,
					EnrichedFrom: "provider+models.dev",
					Models: []appport.RemoteModelInfo{
						{ID: "gpt-5.4", Name: "GPT-5.4", ContextWindow: 1050000, MaxInputTokens: 922000, MaxOutputTokens: 128000},
					},
				})
			case daemon.ActionMuxConfigLookupModelMeta:
				payload, _ = json.Marshal(daemon.MuxRemoteModelInfo{
					ID:              "gpt-5.2",
					ContextWindow:   400000,
					MaxInputTokens:  272000,
					MaxOutputTokens: 128000,
					MetadataSource:  "catalog",
				})
			}
			if resp != nil && len(payload) > 0 {
				return json.Unmarshal(payload, resp)
			}
			return nil
		},
	})
	adv, ok := wb.Config.(appport.ConfigAdvancedPort)
	if !ok {
		t.Fatal("expected RPCClient.Config to implement appport.ConfigAdvancedPort")
	}
	res, err := adv.FetchProviderModelsWithOptions(ctx, appport.FetchModelsRequest{
		Draft:                &appport.ProviderUpsertRequest{ID: "openai", Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"},
		ForceRefreshMetadata: true,
	})
	if err != nil || len(res.Models) != 1 || res.Models[0].MaxInputTokens != 922000 || res.Models[0].MaxOutputTokens != 128000 || res.LatencyMs != 28 {
		t.Fatalf("FetchProviderModelsWithOptions = (%+v, %v)", res, err)
	}
	meta, err := adv.LookupModelMetadata(ctx, appport.ModelMetadataLookupRequest{ProviderID: "openai", ModelID: "gpt-5.2"})
	if err != nil || meta.ContextWindow != 400000 || meta.MaxInputTokens != 272000 || meta.MaxOutputTokens != 128000 {
		t.Fatalf("LookupModelMetadata = (%+v, %v)", meta, err)
	}
	if len(seenActions) != 2 || seenActions[0] != daemon.ActionMuxConfigFetchModelsExt || seenActions[1] != daemon.ActionMuxConfigLookupModelMeta {
		t.Fatalf("unexpected RPC actions: %v", seenActions)
	}
}
