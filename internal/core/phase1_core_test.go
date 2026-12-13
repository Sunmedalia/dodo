package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

func TestMCPAllowAlwaysMatchesDifferentRawInputWhileBashRemainsExact(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	ctrl := NewAgentController(root, cfg, workspace.NewLocalBackend(), nil, nil)
	defer ctrl.Close()

	// 1. Grant "Allow always" for MCP tool docs/query_docs with arg {"q":"first"}.
	mcpReq1 := acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: "mcp-mcp__docs__query_docs",
			Title:      "MCP docs/query_docs",
			Kind:       "read",
			RawInput:   json.RawMessage(`{"q":"first"}`),
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "allow_always", Name: "Allow always (this MCP tool)", Kind: acp.PermissionAllowAlways},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	}
	done1 := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := ctrl.requestPermission(context.Background(), mcpReq1)
		done1 <- res
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ctrl.mu.RLock()
		var permID string
		if len(ctrl.permissions) == 1 {
			permID = ctrl.permissions[0].ID
		}
		ctrl.mu.RUnlock()
		if permID != "" {
			ctrl.ResolvePermission(permID, "allow_always")
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	res1 := <-done1
	if res1.Outcome.OptionID != "allow_always" {
		t.Fatalf("first MCP approval failed: %+v", res1)
	}

	// 2. Call the SAME MCP tool with DIFFERENT arguments: must auto-approve!
	mcpReq2 := mcpReq1
	mcpReq2.ToolCall.RawInput = json.RawMessage(`{"q":"second-different-query"}`)
	res2, err := ctrl.requestPermission(context.Background(), mcpReq2)
	if err != nil || res2.Outcome.OptionID != "allow_always" {
		t.Fatalf("expected MCP Allow always to auto-approve different args, got res=%+v err=%v", res2, err)
	}

	// 3. Verify rule key for Bash still includes exact RawInput.
	k1 := permissionRuleKeyForCall("native-bash-1", "execute", "Run [MEDIUM]: go test", `{"command":"go test"}`)
	k2 := permissionRuleKeyForCall("native-bash-2", "execute", "Run [MEDIUM]: go test", `{"command":"rm -rf ."}`)
	if k1 == k2 {
		t.Fatalf("Bash rule keys must remain bound to exact RawInput: %q == %q", k1, k2)
	}
}

type noopCoreProvider struct{}

func (noopCoreProvider) ID() string   { return "anthropic" }
func (noopCoreProvider) Kind() string { return "anthropic" }
func (noopCoreProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (noopCoreProvider) Stream(_ context.Context, _ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
	return llm.Usage{}, "end_turn", nil
}

func TestResumeSessionReplaysFullTranscriptAndRejectsMissingID(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "anthropic"
	cfg.NativeAgent.DefaultModel = "claude-sonnet-4-5"
	ctrl := NewAgentController(root, cfg, workspace.NewLocalBackend(), nil, nil)
	ctrl.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return noopCoreProvider{}, nil
	})
	defer ctrl.Close()

	// Missing session ID must return an error without creating an empty session file.
	if err := ctrl.ResumeSession("does-not-exist-999"); err == nil {
		t.Fatal("expected error resuming non-existent session ID")
	}

	// Create a real persisted session with long (>400B) messages, thinking, and tool calls.
	store, err := harness.OpenSessionStore("", root, "full-replay-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = harness.DeleteSession("", "", root, "full-replay-test") }()

	longUser := "USER_START " + strings.Repeat("u", 500) + " USER_END"
	longThink := "THINK_START " + strings.Repeat("t", 400) + " THINK_END"
	longAssist := "ASSIST_START " + strings.Repeat("a", 600) + " ASSIST_END"
	uMsg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: longUser}}}
	aMsg := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{
		{Type: "thinking", Text: longThink, Signature: "sig"},
		{Type: "tool_use", ToolCallID: "tc1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"main.go"}`)},
		{Type: "text", Text: longAssist},
	}}
	tMsg := llm.Message{Role: llm.RoleTool, Parts: []llm.ContentPart{
		{Type: "tool_result", ToolCallID: "tc1", ToolName: "Read", Text: "1\tpackage main", IsError: false},
	}}
	_, _ = store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &uMsg})
	_, _ = store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &aMsg})
	_, _ = store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &tMsg})

	if err := ctrl.ResumeSession("full-replay-test"); err != nil {
		t.Fatalf("ResumeSession failed: %v", err)
	}

	ctrl.mu.RLock()
	items := append([]TranscriptItem(nil), ctrl.items...)
	ctrl.mu.RUnlock()
	foundUser, foundThink, foundAssist, foundTool := false, false, false, false
	for _, it := range items {
		switch it.Kind {
		case ItemUser:
			if strings.Contains(it.Text, "USER_END") {
				foundUser = true
			}
		case ItemThinking:
			if strings.Contains(it.Text, "THINK_END") {
				foundThink = true
			}
		case ItemAssistant:
			if strings.Contains(it.Text, "ASSIST_END") {
				foundAssist = true
			}
		case ItemToolCall:
			if it.ToolName == "Read" && strings.Contains(it.Detail, "package main") {
				foundTool = true
			}
		}
	}
	if !foundUser || !foundThink || !foundAssist || !foundTool {
		t.Fatalf("lossy resume replay: user=%v think=%v assist=%v tool=%v", foundUser, foundThink, foundAssist, foundTool)
	}
}
