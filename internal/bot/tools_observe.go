package bot

import (
	"context"
	"encoding/json"

	"dodo/internal/appport"
)

func registerObserveTools(ops WorkbenchOps) []botTool {
	return []botTool{
		{
			Name:        "dodo_git_status",
			Description: "Read-only git branch and working-tree file status for a workspace.",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{"workspace":{"type":"string","description":"Workspace ref/UID (default active)"}}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Workspace string `json:"workspace"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.GitStatus(ctx, in.Workspace)
			},
		},
		{
			Name:        "dodo_git_diff",
			Description: "Read-only git unified diff for one path in a workspace.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["path"],
				"properties":{
					"workspace":{"type":"string","description":"Workspace ref/UID (default active)"},
					"path":{"type":"string","description":"Relative file path"},
					"staged":{"type":"boolean"}
				}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Workspace string `json:"workspace"`
					Path      string `json:"path"`
					Staged    bool   `json:"staged"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.GitDiff(ctx, in.Workspace, in.Path, in.Staged)
			},
		},
		{
			Name:        "dodo_ps",
			Description: "Cross-worktree status overview (git dirty/ahead/behind, pending reviews, running external agents, blocked permissions, and listening ports).",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{"includePorts":{"type":"boolean","description":"Include listening TCP ports (default true)"}}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					IncludePorts *bool `json:"includePorts"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				inc := true
				if in.IncludePorts != nil {
					inc = *in.IncludePorts
				}
				return ops.WorkspacePS(ctx, inc)
			},
		},
		{
			Name:        "dodo_ports",
			Description: "List listening TCP ports across workspace terminal panes.",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{"workspace":{"type":"string","description":"Optional workspace filter"}}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Workspace string `json:"workspace"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.ListPorts(ctx, in.Workspace)
			},
		},
		{
			Name:        "dodo_diagnostics",
			Description: "Inspect redacted Dodo daemon, session restore, event bus, inbox, and orchestration diagnostics.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			ReadOnly:    true,
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				return ops.Diagnostics(ctx)
			},
		},
		{
			Name:        "dodo_agents_list",
			Description: "List detected external CLI coding agents (claude, codex, gemini, opencode, pi, agy, etc.) and their Dodo hook bridge status.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			ReadOnly:    true,
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				agents, err := ops.ListExternalAgents(ctx)
				if err != nil {
					return nil, err
				}
				if agents == nil {
					agents = []appport.EcosystemExternalHarnessInfo{}
				}
				return agents, nil
			},
		},
	}
}
