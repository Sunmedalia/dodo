package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

func createExecutableTool(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".cmd"
	}
	p := filepath.Join(dir, name)
	body := "#!/bin/sh\necho ok\n"
	if runtime.GOOS == "windows" {
		body = "@echo off\r\necho ok\r\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("write tool %s: %v", p, err)
	}
	return p
}

func TestWorkspaceManagerWiresToolsExtraPathsClientEnvAndScrollback(t *testing.T) {
	extraDir := t.TempDir()
	overrideDir := t.TempDir()
	clientDir := t.TempDir()

	extraBin := createExecutableTool(t, extraDir, "dodo-extra-tool")
	overrideBin := createExecutableTool(t, overrideDir, "dodo-custom-git")
	clientBin := createExecutableTool(t, clientDir, "dodo-client-tool")

	cfg := config.Default()
	cfg.ExtraPaths = []string{extraDir}
	cfg.Tools = map[string]string{"git": overrideBin}
	cfg.TerminalScrollback = 2000

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	resolver := mgr.Backend().ToolResolver()
	if resolver == nil {
		t.Fatal("expected WorkspaceManager backend to provide a configured toolpath.Resolver")
	}

	// 1. ExtraPaths resolves tools placed in config.ExtraPaths.
	resExtra, err := resolver.Resolve(toolpath.ResolveRequest{
		Primary: toolpath.Candidate{Command: "dodo-extra-tool"},
	})
	if err != nil || filepath.Clean(resExtra.Path) != filepath.Clean(extraBin) {
		t.Fatalf("ExtraPaths resolve failed: res=%+v err=%v", resExtra, err)
	}

	// 2. Config.Tools overrides named tool IDs.
	resGit, err := resolver.Resolve(toolpath.ResolveRequest{
		ToolID:  "git",
		Primary: toolpath.Candidate{Command: "git"},
	})
	if err != nil || filepath.Clean(resGit.Path) != filepath.Clean(overrideBin) {
		t.Fatalf("Tools override resolve failed: res=%+v err=%v", resGit, err)
	}

	// 3. UpdateClientToolEnv forwards daemon client PATH into the resolver.
	if !mgr.UpdateClientToolEnv(map[string]string{"PATH": clientDir}) {
		t.Fatal("expected UpdateClientToolEnv to report change")
	}
	resClient, err := resolver.Resolve(toolpath.ResolveRequest{
		Primary: toolpath.Candidate{Command: "dodo-client-tool"},
	})
	if err != nil || filepath.Clean(resClient.Path) != filepath.Clean(clientBin) {
		t.Fatalf("ClientToolEnv resolve failed: res=%+v err=%v", resClient, err)
	}

	// 4. UpdateConfig applies live TerminalScrollback via Session.SetScrollbackSize
	// and updates resolver ExtraPaths/Tools.
	tp := mgr.FocusKind(PaneTerminal)
	tab := tp.ActiveTerminal()
	be := newStubTermBackend()
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{
		Width:           80,
		Height:          4,
		ScrollbackLines: 2000,
	})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	var lines strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&lines, "line-%04d\r\n", i)
	}
	sess.Feed([]byte(lines.String()))
	beforeSB := sess.VT.ScrollbackLen()
	tab.Scroll = beforeSB
	tab.VTMu.Unlock()
	if beforeSB < 900 {
		t.Fatalf("expected >900 scrollback lines before shrink, got %d", beforeSB)
	}

	updatedDir := t.TempDir()
	updatedBin := createExecutableTool(t, updatedDir, "dodo-hot-tool")
	cfg.ExtraPaths = []string{updatedDir}
	cfg.TerminalScrollback = 500
	mgr.UpdateConfig(cfg)

	tab.VTMu.Lock()
	afterSB := sess.VT.ScrollbackLen()
	scrollClamped := tab.Scroll
	tab.VTMu.Unlock()
	if afterSB > 500 {
		t.Fatalf("expected SetScrollbackSize(500) to cap scrollback <= 500, got %d", afterSB)
	}
	if scrollClamped > afterSB {
		t.Fatalf("expected tab.Scroll (%d) clamped to new scrollback length (%d)", scrollClamped, afterSB)
	}

	resHot, err := resolver.Resolve(toolpath.ResolveRequest{
		Primary: toolpath.Candidate{Command: "dodo-hot-tool"},
	})
	if err != nil || filepath.Clean(resHot.Path) != filepath.Clean(updatedBin) {
		t.Fatalf("hot-updated ExtraPaths resolve failed: res=%+v err=%v", resHot, err)
	}
}

func TestWorkspaceManagerTerminalOnDataReadyDrainAndOnClipboard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell OSC 52 test")
	}

	var clipMu sync.Mutex
	var copied []string
	clipDone := make(chan string, 4)

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:   t.TempDir(),
		Config: config.Default(),
		OnClipboard: func(text string) {
			clipMu.Lock()
			copied = append(copied, text)
			clipMu.Unlock()
			select {
			case clipDone <- text:
			default:
			}
		},
	})
	defer mgr.Close()

	// Exercise external UI-loop drain handoff (OnDataReady -> signal -> DrainAllTerminals).
	readyCh := make(chan struct{}, 8)
	mgr.SetTerminalDataReadyHandler(func() {
		select {
		case readyCh <- struct{}{}:
		default:
		}
	})

	tp := mgr.FocusKind(PaneTerminal)
	tab := tp.ActiveTerminal()
	if tab == nil || tab.Session == nil {
		t.Fatal("expected live PTY session")
	}

	payload := "copied from child PTY via OSC 52"
	b64 := base64.StdEncoding.EncodeToString([]byte(payload))
	cmd := fmt.Sprintf("printf 'DRAIN_MARKER_OK\\n'; printf '\\033]52;c;%s\\007'\n", b64)
	tab.Session.Paste(cmd)

	deadline := time.After(5 * time.Second)
	gotClip := ""
	gotOutput := false
	for !gotOutput || gotClip == "" {
		select {
		case <-readyCh:
			for mgr.DrainAllTerminals(DefaultTerminalDrainBytes) {
			}
		case text := <-clipDone:
			gotClip = text
		case <-deadline:
			t.Fatalf("timed out waiting for coalesced drain & OSC 52 clipboard: gotOutput=%v gotClip=%q", gotOutput, gotClip)
		case <-time.After(25 * time.Millisecond):
			mgr.DrainAllTerminals(DefaultTerminalDrainBytes)
		}
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 200})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "DRAIN_MARKER_OK") {
			gotOutput = true
		}
	}
	if gotClip != payload {
		t.Fatalf("expected OnClipboard %q, got %q", payload, gotClip)
	}
}

type noopMCPProvider struct{}

func (noopMCPProvider) ID() string   { return "ollama" }
func (noopMCPProvider) Kind() string { return "openai-chat" }
func (noopMCPProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (noopMCPProvider) Stream(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
	return llm.Usage{InputTokens: 5, OutputTokens: 2}, "end_turn", nil
}

type mcpRoundTripFunc func(*http.Request) (*http.Response, error)

func (f mcpRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAgentControllerHotReconcilesMCPServersAndBoundSecrets(t *testing.T) {
	var authHeader atomic.Value
	var reqCount atomic.Int32
	rt := mcpRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		reqCount.Add(1)
		if h := r.Header.Get("Authorization"); h != "" {
			authHeader.Store(h)
		}
		body, _ := io.ReadAll(r.Body)
		var rpc struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &rpc)
		var respBody []byte
		status := http.StatusOK
		switch rpc.Method {
		case "initialize":
			respBody, _ = json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpc.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"serverInfo":      map[string]any{"name": "mock-mcp", "version": "1.0.0"},
					"capabilities":    map[string]any{"tools": map[string]any{}},
				},
			})
		case "notifications/initialized":
			status = http.StatusAccepted
		case "tools/list":
			respBody, _ = json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpc.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "ping", "description": "ping test tool", "inputSchema": map[string]any{"type": "object"}},
					},
				},
			})
		default:
			respBody, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": map[string]any{}})
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(respBody))),
			Request:    r,
		}, nil
	})

	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "ollama"
	cfg.NativeAgent.DefaultModel = "qwen2.5-coder:14b"
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ag := mgr.ActiveWorkspace().PrimaryAgent()
	ag.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return noopMCPProvider{}, nil
	})
	ag.SetMCPHTTPTransport(rt)

	// Run one quick turn to initialize the live native harness.Session.
	if err := ag.Send("hello", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	deadline := time.After(5 * time.Second)
	for ag.Snapshot().TurnActive {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for initial agent turn")
		case <-time.After(10 * time.Millisecond):
		}
	}

	// Hot-add an HTTP MCP server with a BoundMCPSecret via UpdateConfig (no restart).
	mcpCfg := config.MCPServerConfig{
		Transport: "http",
		URL:       "https://mcp.example.test/rpc",
		Headers:   map[string]string{"Authorization": "${secret:Authorization}"},
	}
	entry := config.DiscoveredMCPServer{
		ID:     "demo",
		Source: "global",
		Config: mcpCfg,
	}
	nextCfg := mgr.Config()
	nextCfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{"demo": mcpCfg}
	nextCfg.AgentMCPSecrets = config.SetBoundMCPSecret(nil, entry, "Authorization", "Bearer hot-secret-token")
	mgr.UpdateConfig(nextCfg)

	// Wait for ReconcileMCPServersWithRevision to connect the server with the bound secret.
	deadline = time.After(5 * time.Second)
	connected := false
	for !connected {
		for _, st := range ag.MCPStatus() {
			if st.ID == "demo" && st.State == "connected" && len(st.Tools) == 1 {
				connected = true
			}
		}
		if connected {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for hot MCP reconcile; statuses=%+v reqs=%d", ag.MCPStatus(), reqCount.Load())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if got, _ := authHeader.Load().(string); got != "Bearer hot-secret-token" {
		t.Fatalf("expected bound MCP secret header 'Bearer hot-secret-token', got %q", got)
	}

	// Hot-remove the MCP server and verify ReconcileMCPServers disconnects it.
	removedCfg := mgr.Config()
	removedCfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{}
	mgr.UpdateConfig(removedCfg)

	deadline = time.After(5 * time.Second)
	for len(ag.MCPStatus()) != 0 {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for hot MCP removal; statuses=%+v", ag.MCPStatus())
		case <-time.After(20 * time.Millisecond):
		}
	}
}
