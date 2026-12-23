package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/config"
)

func TestMCPToolSearchBrowseModeResourcesAndSchemaNoise(t *testing.T) {
	var hits atomic.Int32
	handler := newFullMockMCPHandler(t, "Bearer ok", &hits)
	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("always")
	mgr.httpTransport = handlerRoundTripper{handler: handler}
	defer mgr.CloseAll()

	entry := config.DiscoveredMCPServer{
		ID:     "docs",
		Source: "global",
		Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-docs.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}},
	}
	secrets := config.SetBoundMCPSecret(nil, entry, "tok", "Bearer ok")
	beforeLen := len(reg.StableSpecs(true))
	mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{entry}, secrets)
	afterReconcileLen := len(reg.StableSpecs(true))
	if afterReconcileLen != beforeLen+1 || reg.IsDeferred("mcp_call") {
		t.Fatalf("expected only mcp_call activated after reconcile in deferred mode: before=%d after=%d deferred=%v", beforeLen, afterReconcileLen, reg.IsDeferred("mcp_call"))
	}
	if !reg.IsDeferred(MCPToolName("docs", "query_docs")) {
		t.Fatal("expected server MCP tool to remain deferred after reconcile")
	}

	// 1. Empty query browses tools AND exposes Resource URIs without activating into StableSpecs.
	browse := mgr.SearchTools("", "", 8, nil)
	if !strings.Contains(browse, MCPToolName("docs", "query_docs")) {
		t.Fatalf("browse output missing tool listing:\n%s", browse)
	}
	if !strings.Contains(browse, "docs://arch") {
		t.Fatalf("browse output missing MCP resource URI:\n%s", browse)
	}
	if len(reg.StableSpecs(true)) != afterReconcileLen {
		t.Fatalf("browse-mode mcp_tool_search must NOT activate tools: before=%d after=%d", afterReconcileLen, len(reg.StableSpecs(true)))
	}

	// 2. JSON Schema keywords ("string", "object", "properties", "required") must NOT match unrelated tools.
	for _, noise := range []string{"string", "object", "properties", "required"} {
		out := mgr.SearchTools(noise, "", 8, nil)
		if strings.Contains(out, "Activated") {
			t.Fatalf("JSON schema keyword %q falsely matched & activated tools:\n%s", noise, out)
		}
	}
	if len(reg.StableSpecs(true)) != afterReconcileLen {
		t.Fatalf("noise search mutated StableSpecs")
	}

	// 3. Searching "resource" activates mcp_read_resource AND displays resource URIs.
	resOut := mgr.SearchTools("resource", "", 8, nil)
	if !strings.Contains(resOut, "mcp_read_resource") || !strings.Contains(resOut, "docs://arch") {
		t.Fatalf("expected resource search to activate mcp_read_resource and list URIs:\n%s", resOut)
	}
}

func TestMCPStdioDisconnectDetectionAndServerPing(t *testing.T) {
	// Pipe pair: serverWrites -> client.stdout; client.stdin -> serverReads.
	cOutR, sOutW := io.Pipe()
	sInR, cInW := io.Pipe()

	client := &MCPClient{
		id:          "stdio-srv",
		transport:   "stdio",
		stdin:       cInW,
		stdout:      bufio.NewReaderSize(cOutR, 64*1024),
		pending:     make(map[int64]chan json.RawMessage),
		redactedSet: map[string]struct{}{},
	}
	go client.readLoop()

	// Verify server-initiated "ping" JSON-RPC request receives a valid response.
	gotReply := make(chan string, 1)
	go func() {
		br := bufio.NewReader(sInR)
		line, _ := br.ReadString('\n')
		gotReply <- line
	}()
	_, _ = sOutW.Write([]byte(`{"jsonrpc":"2.0","id":77,"method":"ping"}` + "\n"))
	select {
	case line := <-gotReply:
		if !strings.Contains(line, `"id":77`) || !strings.Contains(line, `"result":{}`) {
			t.Fatalf("unexpected ping reply: %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for client ping reply")
	}

	// Wire client into MCPManager and close server stdout to simulate crash.
	reg := DefaultRegistry()
	var mu sync.Mutex
	disconnectedCh := make(chan MCPServerStatus, 1)
	mgr := NewMCPManager(reg, nil, func(snaps []MCPServerStatus) {
		mu.Lock()
		defer mu.Unlock()
		for _, st := range snaps {
			if st.ID == "stdio-srv" && st.State == MCPStateError {
				select {
				case disconnectedCh <- st:
				default:
				}
			}
		}
	})
	defer mgr.CloseAll()

	desc := MCPToolDescriptor{ServerID: "stdio-srv", Name: "echo", Description: "echo"}
	mgr.mu.Lock()
	mgr.servers["stdio-srv"] = &managedMCPServer{
		attemptGen: 1,
		client:     client,
		status:     MCPServerStatus{ID: "stdio-srv", State: MCPStateConnected, Tools: []MCPToolDescriptor{desc}},
	}
	reg.Register(MCPToolAdapter{Client: client, Desc: desc})
	mgr.mu.Unlock()
	client.SetOnDisconnect(func(err error) {
		mgr.handleClientDisconnect("stdio-srv", 1, client, err)
	})

	_ = sOutW.Close()
	select {
	case st := <-disconnectedCh:
		if !strings.Contains(st.LastError, "disconnected") {
			t.Fatalf("expected disconnect LastError, got %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MCPManager did not detect stdio server crash")
	}
	if _, ok := reg.Get(MCPToolName("stdio-srv", "echo")); ok {
		t.Fatal("dead stdio server tool remained registered after crash")
	}
}

func TestMCPDeferredLoadingAutoThresholdAndLockPrefix(t *testing.T) {
	var hits atomic.Int32
	handler := newFullMockMCPHandler(t, "Bearer ok", &hits)

	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("auto")
	mgr.httpTransport = handlerRoundTripper{handler: handler}
	defer mgr.CloseAll()

	// 1 tool (<= 6) before LockToolPrefix() loads eagerly in "auto" mode.
	e1 := config.DiscoveredMCPServer{
		ID:     "small",
		Source: "global",
		Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-small.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}},
	}
	s1 := config.SetBoundMCPSecret(nil, e1, "tok", "Bearer ok")
	mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{e1}, s1)
	if reg.IsDeferred(MCPToolName("small", "query_docs")) {
		t.Fatal("expected small MCP server (<=6 tools) before LockToolPrefix to load eagerly in auto mode")
	}

	// After LockToolPrefix(), late-arriving servers must stay deferred to preserve KV cache.
	mgr.LockToolPrefix()
	e2 := config.DiscoveredMCPServer{
		ID:     "late",
		Source: "global",
		Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-late.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}},
	}
	s2 := config.SetBoundMCPSecret(s1, e2, "tok", "Bearer ok")
	mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{e1, e2}, s2)
	if !reg.IsDeferred(MCPToolName("late", "query_docs")) {
		t.Fatal("expected late-arriving MCP server after LockToolPrefix to stay deferred in auto mode")
	}
}

func TestMCPCallToolStructuredContentAndInvalidArgs(t *testing.T) {
	rt := handlerRoundTripper{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      env.ID,
			"result": map[string]any{
				"content": []map[string]any{
					{"type": "resource", "resource": map[string]any{"uri": "mem://item/1", "text": "embedded text"}},
				},
				"structuredContent": map[string]any{"count": 42},
			},
		})
	})}
	c := &MCPClient{
		id:          "http-srv",
		transport:   "http",
		cfg:         config.MCPServerConfig{Transport: "http", URL: "https://mock.local/rpc"},
		httpClient:  &http.Client{Transport: rt},
		redactedSet: map[string]struct{}{},
	}

	// Invalid JSON arguments must fail cleanly instead of sending {}.
	if _, isErr, err := c.CallTool(context.Background(), "t", json.RawMessage(`{bad`)); err == nil || !isErr {
		t.Fatalf("expected invalid JSON args to fail, got isErr=%v err=%v", isErr, err)
	}

	text, isErr, err := c.CallTool(context.Background(), "t", json.RawMessage(`{"a":1}`))
	if err != nil || isErr {
		t.Fatalf("CallTool failed: isErr=%v err=%v", isErr, err)
	}
	if !strings.Contains(text, "embedded text") || !strings.Contains(text, `"count":42`) {
		t.Fatalf("expected embedded resource text and structuredContent, got:\n%s", text)
	}
}

func TestInboxSchemaSlimmedAndOutputShaped(t *testing.T) {
	schema := InboxTool{}.Schema()
	if !json.Valid(schema) {
		t.Fatal("slimmed Inbox schema is invalid JSON")
	}
	if len(schema) > 1600 {
		t.Fatalf("Inbox schema too large: %d bytes (expected <= 1600)", len(schema))
	}
	big := strings.Repeat("message line content\n", 2000)
	out := (InboxTool{}).Execute(context.Background(), &ExecContext{
		ScratchDir: t.TempDir(),
		InboxHandler: func(context.Context, InboxRequest) (string, error) {
			return big, nil
		},
	}, json.RawMessage(`{"action":"list"}`))
	if out.IsError || len(out.Text) >= len(big) || out.SpillPath == "" {
		t.Fatalf("expected oversized Inbox output to be shaped and spilled, len=%d spill=%q", len(out.Text), out.SpillPath)
	}
	// Verify Registry.Unregister cleans up activated/activeOrder and SpecsForMode skips deferred tools.
	reg := NewRegistry(ReadTool{})
	reg.RegisterDeferred(MCPToolSearchTool{})
	for _, sp := range reg.SpecsForMode("auto", true) {
		if sp.Name == "mcp_tool_search" {
			t.Fatal("SpecsForMode leaked deferred tool")
		}
	}
	reg.ActivateDeferred("mcp_tool_search")
	reg.Unregister("mcp_tool_search")
	if len(reg.activeOrder) != 0 || reg.activated["mcp_tool_search"] {
		t.Fatalf("Unregister leaked activated/activeOrder state: %+v %+v", reg.activated, reg.activeOrder)
	}
	_ = bytes.TrimSpace(schema)
}

func TestMCPAutoReconcilePreservesEagerResourceTool(t *testing.T) {
	var hits atomic.Int32
	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("auto")
	mgr.httpTransport = handlerRoundTripper{handler: newFullMockMCPHandler(t, "Bearer ok", &hits)}
	defer mgr.CloseAll()
	entry := config.DiscoveredMCPServer{ID: "docs", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-docs.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}}}
	secrets := config.SetBoundMCPSecret(nil, entry, "tok", "Bearer ok")
	reconcile := func() { mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{entry}, secrets) }
	reconcile()
	if _, ok := reg.Get("mcp_read_resource"); !ok || reg.IsDeferred("mcp_read_resource") {
		t.Fatal("expected eager resource tool")
	}
	before := reg.StableSpecs(true)
	mgr.LockToolPrefix()
	reconcile()
	if reg.IsDeferred("mcp_read_resource") || len(reg.StableSpecs(true)) != len(before) {
		t.Fatal("unchanged reconcile hid an existing resource tool")
	}
}

func TestMCPCallProxySearchPreservesCacheAndEnforcesModeGating(t *testing.T) {
	base := newFullMockMCPHandler(t, "Bearer ok", nil)
	var called []string
	var callMu sync.Mutex
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		var env struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if len(raw) > 0 && json.Unmarshal(raw, &env) == nil && env.Method == "tools/call" {
			callMu.Lock()
			called = append(called, env.Params.Name)
			callMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      env.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "ok:" + env.Params.Name}},
				},
			})
			return
		}
		if r.Body != nil {
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		base.ServeHTTP(w, r)
	})

	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("always")
	mgr.httpTransport = handlerRoundTripper{handler: handler}
	defer mgr.CloseAll()

	entry := config.DiscoveredMCPServer{
		ID:     "docs",
		Source: "global",
		Config: config.MCPServerConfig{
			Transport: "http",
			URL:       "https://mock-docs.local/rpc",
			Headers:   map[string]string{"Authorization": "${secret:tok}"},
		},
	}
	secrets := config.SetBoundMCPSecret(nil, entry, "tok", "Bearer ok")
	mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{entry}, secrets)

	if reg.IsDeferred("mcp_call") {
		t.Fatal("expected mcp_call activated before LockToolPrefix in deferred mode")
	}
	if !reg.IsDeferred(MCPToolName("docs", "query_docs")) || !reg.IsDeferred(MCPToolName("docs", "deploy_release")) {
		t.Fatal("expected server MCP tools to stay deferred")
	}

	// Lock prefix before Turn 1.
	mgr.LockToolPrefix()
	verBefore := reg.Version()
	specsBefore := reg.StableSpecs(true)

	// Default SearchTools after LockToolPrefix must NOT mutate StableSpecs or Version().
	out := mgr.SearchTools("query_docs", "", 8, nil)
	if reg.Version() != verBefore || len(reg.StableSpecs(true)) != len(specsBefore) {
		t.Fatalf("SearchTools mutated StableSpecs after LockToolPrefix: ver %d->%d specs %d->%d", verBefore, reg.Version(), len(specsBefore), len(reg.StableSpecs(true)))
	}
	if !reg.IsDeferred(MCPToolName("docs", "query_docs")) {
		t.Fatal("expected query_docs to remain deferred when served via mcp_call proxy")
	}
	if !strings.Contains(out, `"properties":{"q":{"type":"string"}}`) {
		t.Fatalf("expected compact JSON schema in proxy search output:\n%s", out)
	}
	if !strings.Contains(out, `Invoke via mcp_call(server="docs", tool="query_docs", arguments={...}).`) {
		t.Fatalf("expected mcp_call invocation hint in proxy search output:\n%s", out)
	}

	// mcp_call must have ReadOnly() == false and be allowed to enter Execute in ask/plan/review/auto/bypass.
	proxyTool, ok := reg.Get("mcp_call")
	if !ok {
		t.Fatal("missing mcp_call in registry")
	}
	if proxyTool.ReadOnly() {
		t.Fatal("mcp_call.ReadOnly() MUST be false so mutating MCP calls never batch in parallel")
	}
	for _, m := range []string{"ask", "plan", "review", "auto", "bypass"} {
		if !AllowedInMode(proxyTool, m, true) {
			t.Fatalf("mcp_call must be allowed in %s mode", m)
		}
	}

	host := agent.NewLocalHostEnv(t.TempDir(), false, false)
	host.PermissionFn = func(context.Context, acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		return acp.SelectedPermissionResult("allow_once"), nil
	}

	// Read-only MCP tool executes via mcp_call in ask, plan, and review modes.
	for _, mode := range []string{"ask", "plan", "review"} {
		roOut := proxyTool.Execute(context.Background(), &ExecContext{Host: host, Mode: mode}, json.RawMessage(`{"server":"docs","tool":"query_docs","arguments":{"q":"arch"}}`))
		if roOut.IsError || !strings.Contains(roOut.Text, "ok:query_docs") || roOut.Metadata["mcpServer"] != "docs" {
			t.Fatalf("expected read-only mcp_call in %s mode to succeed, got %+v", mode, roOut)
		}
	}

	// Mutating MCP tool is blocked via mcp_call in ask, plan, and review modes with permissionDenied.
	for _, mode := range []string{"ask", "plan", "review"} {
		mutDenied := proxyTool.Execute(context.Background(), &ExecContext{Host: host, Mode: mode}, json.RawMessage(`{"server":"docs","tool":"deploy_release"}`))
		if !mutDenied.IsError || mutDenied.Metadata["permissionDenied"] != true || mutDenied.Metadata["mcpServer"] != "docs" {
			t.Fatalf("expected mutating mcp_call denied in %s mode, got %+v", mode, mutDenied)
		}
	}

	// Mutating MCP tool succeeds in auto mode (with empty/null arguments defaulting to {}).
	mutOK := proxyTool.Execute(context.Background(), &ExecContext{Host: host, Mode: "auto"}, json.RawMessage(`{"server":"docs","tool":"deploy_release","arguments":null}`))
	if mutOK.IsError || !strings.Contains(mutOK.Text, "ok:deploy_release") || mutOK.Metadata["mcpServer"] != "docs" {
		t.Fatalf("expected mutating mcp_call in auto mode to succeed, got %+v", mutOK)
	}

	// Validation errors: missing server/tool, unknown tool, invalid JSON, non-object arguments, non-MCP target.
	for _, bad := range []string{
		`{}`,
		`{"server":"docs"}`,
		`{"server":"docs","tool":"missing_tool"}`,
		`{bad-json`,
		`{"server":"docs","tool":"query_docs","arguments":["bad"]}`,
		`{"server":"docs","tool":"query_docs","arguments":"bad"}`,
		`{"server":"docs","tool":"Read"}`,
	} {
		outBad := proxyTool.Execute(context.Background(), &ExecContext{Host: host, Mode: "auto"}, json.RawMessage(bad))
		if !outBad.IsError {
			t.Fatalf("expected invalid mcp_call input %s to fail, got %+v", bad, outBad)
		}
	}

	// Read-only host blocks mutating MCP tools even when ec.Mode == "", while allowing read-only MCP tools.
	roHost := agent.NewLocalHostEnv(t.TempDir(), true, false)
	roHost.PermissionFn = host.PermissionFn
	roHostDenied := proxyTool.Execute(context.Background(), &ExecContext{Host: roHost, Mode: ""}, json.RawMessage(`{"server":"docs","tool":"deploy_release"}`))
	if !roHostDenied.IsError || roHostDenied.Metadata["permissionDenied"] != true || roHostDenied.Metadata["mcpServer"] != "docs" {
		t.Fatalf("expected mutating mcp_call denied on read-only host with empty mode, got %+v", roHostDenied)
	}
	roHostAllowed := proxyTool.Execute(context.Background(), &ExecContext{Host: roHost, Mode: ""}, json.RawMessage(`{"server":"docs","tool":"query_docs","arguments":{"q":"arch"}}`))
	if roHostAllowed.IsError || !strings.Contains(roHostAllowed.Text, "ok:query_docs") || roHostAllowed.Metadata["mcpServer"] != "docs" {
		t.Fatalf("expected read-only mcp_call allowed on read-only host, got %+v", roHostAllowed)
	}

	// Explicit activate=true still promotes into StableSpecs even after LockToolPrefix().
	actTrue := true
	explicitOut := mgr.SearchTools("query_docs", "", 8, &actTrue)
	if !strings.Contains(explicitOut, "Activated") {
		t.Fatalf("expected explicit activate=true output to report Activated:\n%s", explicitOut)
	}
	if reg.Version() <= verBefore || reg.IsDeferred(MCPToolName("docs", "query_docs")) {
		t.Fatalf("expected explicit activate=true to promote query_docs into StableSpecs")
	}
	foundPromoted := false
	for _, sp := range reg.StableSpecs(true) {
		if sp.Name == MCPToolName("docs", "query_docs") {
			foundPromoted = true
			break
		}
	}
	if !foundPromoted {
		t.Fatal("promoted MCP tool missing from StableSpecs")
	}
	_ = called
}

func TestMCPCallActivatesWhenSearchDeferredAndProxyDistinguishesEagerVsDeferred(t *testing.T) {
	var hits atomic.Int32
	handler := newFullMockMCPHandler(t, "Bearer ok", &hits)

	reg := DefaultRegistry()
	// Simulate harness startup when no MCP servers were initially configured: mcp_tool_search starts deferred.
	reg.DeferIfPresent("mcp_tool_search")
	if !reg.IsDeferred("mcp_tool_search") {
		t.Fatal("expected mcp_tool_search initially deferred")
	}

	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("auto")
	mgr.httpTransport = handlerRoundTripper{handler: handler}
	defer mgr.CloseAll()

	smallEntry := config.DiscoveredMCPServer{
		ID:     "small",
		Source: "global",
		Config: config.MCPServerConfig{
			Transport: "http",
			URL:       "https://mock-small.local/rpc",
			Headers:   map[string]string{"Authorization": "${secret:tok}"},
		},
	}
	secrets := config.SetBoundMCPSecret(nil, smallEntry, "tok", "Bearer ok")
	if _, applied := mgr.ReconcileWithRevision(context.Background(), 1, []config.DiscoveredMCPServer{smallEntry}, secrets); !applied {
		t.Fatal("expected ReconcileWithRevision rev 1 applied")
	}

	// Regression 1: mcp_call must activate before LockToolPrefix even if mcp_tool_search started deferred.
	if reg.IsDeferred("mcp_call") {
		t.Fatal("expected mcp_call activated during ReconcileWithRevision even when mcp_tool_search was initially deferred")
	}
	if reg.IsDeferred(MCPToolName("small", "query_docs")) {
		t.Fatal("expected small server tool (<=6) loaded eagerly in auto mode before LockToolPrefix")
	}

	// Lock prefix, then reconcile a late server so its tools remain deferred.
	mgr.LockToolPrefix()
	lateEntry := config.DiscoveredMCPServer{
		ID:     "late",
		Source: "global",
		Config: config.MCPServerConfig{
			Transport: "http",
			URL:       "https://mock-late.local/rpc",
			Headers:   map[string]string{"Authorization": "${secret:tok}"},
		},
	}
	secrets = config.SetBoundMCPSecret(secrets, lateEntry, "tok", "Bearer ok")
	if _, applied := mgr.ReconcileWithRevision(context.Background(), 2, []config.DiscoveredMCPServer{smallEntry, lateEntry}, secrets); !applied {
		t.Fatal("expected ReconcileWithRevision rev 2 applied")
	}
	if !reg.IsDeferred(MCPToolName("late", "query_docs")) {
		t.Fatal("expected late server tool to stay deferred after LockToolPrefix")
	}

	// Regression 3: proxy SearchTools distinguishes already-eager vs deferred tools without mutating StableSpecs.
	verBefore := reg.Version()
	out := mgr.SearchTools("query_docs", "", 8, nil)
	if reg.Version() != verBefore {
		t.Fatalf("proxy SearchTools mutated Registry.Version: %d -> %d", verBefore, reg.Version())
	}
	wantEagerHint := `Invoke directly via mcp__small__query_docs(...) or via mcp_call(server="small", tool="query_docs", arguments={...}).`
	if !strings.Contains(out, wantEagerHint) {
		t.Fatalf("expected eager tool hint %q in SearchTools output:\n%s", wantEagerHint, out)
	}
	wantDeferredHint := `Invoke via mcp_call(server="late", tool="query_docs", arguments={...}).`
	if !strings.Contains(out, wantDeferredHint) {
		t.Fatalf("expected deferred tool hint %q in SearchTools output:\n%s", wantDeferredHint, out)
	}
}
