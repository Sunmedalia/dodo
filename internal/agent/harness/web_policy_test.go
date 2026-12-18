package harness

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

type waitingWebTool struct {
	fakeTool
	started chan context.Context
}

func (w waitingWebTool) Execute(ctx context.Context, _ *tools.ExecContext, _ json.RawMessage) tools.ToolOutput {
	w.started <- ctx
	<-ctx.Done()
	return tools.ToolOutput{}
}

func TestWebPolicyRevokesParallelCalls(t *testing.T) {
	cfg := config.DefaultNativeAgentConfig()
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &captureProvider{id: "mock"}, cfg, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan context.Context, 2)
	done := make(chan tools.ToolOutput, 2)
	ec := &tools.ExecContext{BypassPermissions: true}
	for _, name := range []string{"web_search", "web_fetch"} {
		go func() {
			tool := waitingWebTool{fakeTool{name: name, ro: true}, started}
			done <- s.runToolGated(ctx, tool, llm.ContentPart{ToolName: name}, ec, nil)
		}()
	}
	var runs []context.Context
	for range 2 {
		select {
		case run := <-started:
			runs = append(runs, run)
		case <-ctx.Done():
			t.Fatal("web calls did not start")
		}
	}
	for _, enabled := range []bool{false, true} {
		cfg.Web.Enabled = &enabled
		s.UpdateRuntimeConfig(cfg, config.LLMProviderConfig{})
	}
	for _, run := range runs {
		if run.Err() != context.Canceled || ctx.Err() != nil {
			t.Fatalf("run=%v parent=%v", run.Err(), ctx.Err())
		}
		select {
		case out := <-done:
			if !out.IsError {
				t.Fatal("revoked call reported success")
			}
		case <-ctx.Done():
			t.Fatal("revoked call did not return")
		}
	}
}
