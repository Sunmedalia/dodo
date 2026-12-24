package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/agent"
	"dodo/internal/config"
	"dodo/internal/toolpath"
)

const (
	maxMCPStderrBytes = 32 * 1024
	maxMCPLineBytes   = 8 * 1024 * 1024 // 8 MiB max stdio JSON-RPC line (matches HTTP limit)
)

// MCPServerInfo identifies a connected MCP server from its initialize result.
type MCPServerInfo struct {
	Name    string
	Version string
}

// MCPServerCapabilities captures feature groups advertised during initialize.
type MCPServerCapabilities struct {
	Tools     bool
	Resources bool
	Prompts   bool
}

// MCPToolDescriptor represents one tool discovered from an MCP server.
type MCPToolDescriptor struct {
	ServerID        string
	Name            string
	Title           string
	Description     string
	InputSchema     json.RawMessage
	ReadOnlyHint    bool
	DestructiveHint bool
}

// MCPResourceDescriptor represents one readable resource advertised by an MCP server.
type MCPResourceDescriptor struct {
	ServerID    string
	URI         string
	Name        string
	Description string
	MimeType    string
}

// MCPPromptArgument describes one parameter of an MCP prompt template.
type MCPPromptArgument struct {
	Name        string
	Description string
	Required    bool
}

// MCPPromptDescriptor represents one prompt template advertised by an MCP server.
type MCPPromptDescriptor struct {
	ServerID    string
	Name        string
	Description string
	Arguments   []MCPPromptArgument
}

// ConnectMCPOptions supplies security and secret overrides when connecting an MCP server.
type ConnectMCPOptions struct {
	Secrets        map[string]string  // from 0600 .agent-secrets.json mcpSecrets[serverID]
	SecretEnvNames []string           // LLM provider API key env names to scrub from stdio children
	WorkspaceScope bool               // true when discovered from workspace .mcp.json / .dodo/mcp.json
	ToolResolver   *toolpath.Resolver // optional resolver for ExtraPaths / tool overrides
	HTTPTransport  http.RoundTripper  // optional transport override (used in tests)
}

// MCPClient connects to one external MCP server over stdio or HTTP JSON-RPC 2.0.
type MCPClient struct {
	id              string
	cfg             config.MCPServerConfig
	secrets         map[string]string
	blockedEnvNames []string
	redactMu        sync.Mutex
	redactedSecrets []string
	redactedSet     map[string]struct{}
	transport       string
	httpClient      *http.Client
	cmd             *exec.Cmd
	procJob         io.Closer
	stdin           io.WriteCloser
	stdout          *bufio.Reader
	writeMu         sync.Mutex
	reqSeq          atomic.Int64
	closed          atomic.Bool
	serverInfo      MCPServerInfo
	capabilities    MCPServerCapabilities

	// stdio: one long-lived reader goroutine routes responses by JSON-RPC id.
	pendingMu       sync.Mutex
	pending         map[int64]chan json.RawMessage
	readErr         error
	onDisconnectMu  sync.Mutex
	onDisconnect    func(error)
	disconnectFired atomic.Bool

	// stdio bounded stderr ring buffer for UI diagnostics.
	stderrMu  sync.Mutex
	stderrBuf bytes.Buffer

	// Streamable HTTP session affinity (Mcp-Session-Id).
	sessionMu sync.Mutex
	sessionID string
}

const mcpProtocolVersion = "2025-06-18"

// ConnectMCP initializes a lightweight MCP client for serverID (stdio or HTTP).
func ConnectMCP(ctx context.Context, serverID string, cfg config.MCPServerConfig) (*MCPClient, error) {
	return ConnectMCPWithOptions(ctx, serverID, cfg, ConnectMCPOptions{})
}

// ConnectMCPWithOptions initializes an MCP client with secret interpolation and env scrubbing.
func ConnectMCPWithOptions(ctx context.Context, serverID string, cfg config.MCPServerConfig, opts ConnectMCPOptions) (*MCPClient, error) {
	if cfg.Disabled {
		return nil, errors.New("mcp server is disabled")
	}
	tr := cfg.EffectiveTransport()
	var blockedEnvs []string
	if opts.WorkspaceScope {
		blockedEnvs = append([]string(nil), opts.SecretEnvNames...)
	}
	c := &MCPClient{
		id:              serverID,
		cfg:             cfg,
		secrets:         opts.Secrets,
		blockedEnvNames: blockedEnvs,
		redactedSet:     map[string]struct{}{},
		transport:       tr,
		httpClient: &http.Client{
			Timeout:   time.Duration(cfg.EffectiveTimeoutSec()) * time.Second,
			Transport: opts.HTTPTransport,
		},
		pending: make(map[int64]chan json.RawMessage),
	}
	for _, sv := range opts.Secrets {
		c.addRedactedSecrets([]string{sv})
	}
	if tr == "stdio" {
		if strings.TrimSpace(cfg.Command) == "" {
			return nil, fmt.Errorf("mcp server %s: command is required", serverID)
		}
		cmdBin := cfg.Command
		extraPATH := ""
		if opts.ToolResolver != nil {
			if res, rerr := opts.ToolResolver.Resolve(toolpath.ResolveRequest{
				ToolID:  "mcp:" + serverID,
				Primary: toolpath.Candidate{Command: cfg.Command},
			}); rerr == nil && res.Path != "" {
				cmdBin = res.Path
				extraPATH = res.EnvPATH
			} else {
				extraPATH = opts.ToolResolver.ChildEnvPATH()
			}
		}
		cmd := exec.Command(cmdBin, cfg.Args...)
		agent.ConfigureBackgroundCmd(cmd)
		// Scrub LLM provider API key variables from stdio MCP subprocesses,
		// then merge explicit cfg.Env (with ${env:VAR}/${secret:KEY} expansion) and secrets.
		baseEnv := agent.SanitizedCommandEnv(opts.SecretEnvNames...)
		if extraPATH != "" {
			baseEnv = toolpath.ApplyEnv(baseEnv, extraPATH, nil, nil)
		}
		envMap := make(map[string]string, len(baseEnv)+len(cfg.Env)+len(opts.Secrets))
		envOrder := make([]string, 0, len(baseEnv)+len(cfg.Env)+len(opts.Secrets))
		setEnv := func(k, v string) {
			if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
				return
			}
			if _, exists := envMap[k]; !exists {
				envOrder = append(envOrder, k)
			}
			envMap[k] = v
		}
		for _, kv := range baseEnv {
			if k, v, ok := strings.Cut(kv, "="); ok {
				setEnv(k, v)
			}
		}
		refSecrets := config.ReferencedSecretKeys(cfg.Env, opts.Secrets, true)
		for k, v := range opts.Secrets {
			// Skip HTTP-style header names or keys explicitly referenced via ${secret:KEY}.
			if refSecrets[k] || strings.ContainsRune(k, '-') || strings.EqualFold(k, "authorization") {
				continue
			}
			setEnv(k, v)
		}
		for k, v := range cfg.Env {
			exp := config.ExpandTemplate(v, config.ExpandOptions{
				Secrets:         opts.Secrets,
				BlockedEnvNames: blockedEnvs,
				AllowBareToken:  true,
			})
			c.addRedactedSecrets(exp.ResolvedSecrets)
			setEnv(k, exp.Value)
		}
		envList := make([]string, 0, len(envOrder))
		for _, k := range envOrder {
			envList = append(envList, k+"="+envMap[k])
		}
		cmd.Env = envList

		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			_ = in.Close()
			return nil, err
		}
		errPipe, err := cmd.StderrPipe()
		if err != nil {
			_ = in.Close()
			_ = out.Close()
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			_ = in.Close()
			_ = out.Close()
			_ = errPipe.Close()
			return nil, fmt.Errorf("start mcp server %s: %w", serverID, err)
		}
		c.cmd = cmd
		c.procJob = agent.AttachProcessJob(cmd)
		c.stdin = in
		c.stdout = bufio.NewReaderSize(out, 64*1024)
		go c.readLoop()
		go c.readStderrLoop(errPipe)
	}

	initCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.EffectiveTimeoutSec())*time.Second)
	defer cancel()
	initRaw, err := c.call(initCtx, "initialize", map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "dodo",
			"version": "1.0.0",
		},
	})
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("mcp %s initialize: %w", serverID, err)
	}
	c.parseInitializeResult(initRaw)
	// The spec requires the client to confirm initialization before any other
	// request; several SDKs reject tools/list otherwise.
	if err := c.notify(initCtx, "notifications/initialized", map[string]any{}); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("mcp %s initialized notification: %w", serverID, err)
	}
	return c, nil
}

func (c *MCPClient) parseInitializeResult(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var res struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities struct {
			Tools     json.RawMessage `json:"tools"`
			Resources json.RawMessage `json:"resources"`
			Prompts   json.RawMessage `json:"prompts"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return
	}
	c.serverInfo = MCPServerInfo{
		Name:    strings.TrimSpace(res.ServerInfo.Name),
		Version: strings.TrimSpace(res.ServerInfo.Version),
	}
	hasCap := func(r json.RawMessage) bool {
		t := bytes.TrimSpace(r)
		return len(t) > 0 && !bytes.Equal(t, []byte("null")) && !bytes.Equal(t, []byte("false"))
	}
	c.capabilities = MCPServerCapabilities{
		Tools:     hasCap(res.Capabilities.Tools),
		Resources: hasCap(res.Capabilities.Resources),
		Prompts:   hasCap(res.Capabilities.Prompts),
	}
}

func (c *MCPClient) ServerInfo() MCPServerInfo { return c.serverInfo }

func (c *MCPClient) Capabilities() MCPServerCapabilities {
	return c.capabilities
}

func (c *MCPClient) RecentStderr() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return strings.TrimSpace(c.stderrBuf.String())
}

func (c *MCPClient) addRedactedSecrets(vals []string) {
	if len(vals) == 0 {
		return
	}
	c.redactMu.Lock()
	if c.redactedSet == nil {
		c.redactedSet = map[string]struct{}{}
	}
	for _, v := range vals {
		if s := strings.TrimSpace(v); len(s) >= 6 {
			if _, exists := c.redactedSet[s]; !exists {
				c.redactedSet[s] = struct{}{}
				c.redactedSecrets = append(c.redactedSecrets, s)
			}
		}
	}
	c.redactMu.Unlock()
}

func (c *MCPClient) redact(s string) string {
	if s == "" {
		return s
	}
	c.redactMu.Lock()
	secs := append([]string(nil), c.redactedSecrets...)
	c.redactMu.Unlock()
	out := s
	for _, sec := range secs {
		if len(sec) < 6 {
			continue
		}
		out = strings.ReplaceAll(out, sec, "[REDACTED]")
		if _, after, ok := strings.Cut(sec, " "); ok && len(strings.TrimSpace(after)) >= 6 {
			out = strings.ReplaceAll(out, strings.TrimSpace(after), "[REDACTED]")
		}
	}
	return out
}

func (c *MCPClient) readStderrLoop(r io.ReadCloser) {
	defer r.Close()
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			c.stderrMu.Lock()
			if c.stderrBuf.Len()+n > maxMCPStderrBytes {
				combined := append(c.stderrBuf.Bytes(), buf[:n]...)
				if len(combined) > maxMCPStderrBytes {
					combined = combined[len(combined)-maxMCPStderrBytes:]
				}
				c.stderrBuf.Reset()
				c.stderrBuf.Write(combined)
			} else {
				c.stderrBuf.Write(buf[:n])
			}
			c.stderrMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (c *MCPClient) ListTools(ctx context.Context) ([]MCPToolDescriptor, error) {
	var out []MCPToolDescriptor
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.callWithTimeout(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
				Annotations *struct {
					Title           string `json:"title"`
					ReadOnlyHint    bool   `json:"readOnlyHint"`
					DestructiveHint *bool  `json:"destructiveHint"`
				} `json:"annotations"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		for _, t := range res.Tools {
			desc := MCPToolDescriptor{
				ServerID:    c.id,
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.InputSchema,
			}
			if t.Annotations != nil {
				desc.Title = t.Annotations.Title
				desc.ReadOnlyHint = t.Annotations.ReadOnlyHint
				if t.Annotations.DestructiveHint != nil {
					desc.DestructiveHint = *t.Annotations.DestructiveHint
				}
			}
			out = append(out, desc)
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

// ListResources queries resources/list across pages.
func (c *MCPClient) ListResources(ctx context.Context) ([]MCPResourceDescriptor, error) {
	var out []MCPResourceDescriptor
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.callWithTimeout(ctx, "resources/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Resources []struct {
				URI         string `json:"uri"`
				Name        string `json:"name"`
				Description string `json:"description"`
				MimeType    string `json:"mimeType"`
			} `json:"resources"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		for _, r := range res.Resources {
			if strings.TrimSpace(r.URI) == "" {
				continue
			}
			out = append(out, MCPResourceDescriptor{
				ServerID:    c.id,
				URI:         r.URI,
				Name:        r.Name,
				Description: r.Description,
				MimeType:    r.MimeType,
			})
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

// ReadResource invokes resources/read and returns concatenated text content and MIME type.
func (c *MCPClient) ReadResource(ctx context.Context, uri string) (string, string, error) {
	raw, err := c.callWithTimeout(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return "", "", err
	}
	var res struct {
		Contents []struct {
			URI      string `json:"uri"`
			MimeType string `json:"mimeType"`
			Text     string `json:"text"`
			Blob     string `json:"blob"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), "application/json", nil
	}
	var parts []string
	mime := ""
	for _, item := range res.Contents {
		if mime == "" && item.MimeType != "" {
			mime = item.MimeType
		}
		if item.Text != "" {
			parts = append(parts, item.Text)
		} else if item.Blob != "" {
			parts = append(parts, fmt.Sprintf("[binary resource %s (%s, %d base64 chars)]", item.URI, item.MimeType, len(item.Blob)))
		}
	}
	return strings.Join(parts, "\n"), mime, nil
}

// ListPrompts queries prompts/list across pages.
func (c *MCPClient) ListPrompts(ctx context.Context) ([]MCPPromptDescriptor, error) {
	var out []MCPPromptDescriptor
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.callWithTimeout(ctx, "prompts/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Prompts []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Arguments   []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Required    bool   `json:"required"`
				} `json:"arguments"`
			} `json:"prompts"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		for _, p := range res.Prompts {
			if strings.TrimSpace(p.Name) == "" {
				continue
			}
			args := make([]MCPPromptArgument, 0, len(p.Arguments))
			for _, a := range p.Arguments {
				args = append(args, MCPPromptArgument{
					Name:        a.Name,
					Description: a.Description,
					Required:    a.Required,
				})
			}
			out = append(out, MCPPromptDescriptor{
				ServerID:    c.id,
				Name:        p.Name,
				Description: p.Description,
				Arguments:   args,
			})
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

// GetPrompt invokes prompts/get and flattens returned messages into a prompt string.
func (c *MCPClient) GetPrompt(ctx context.Context, name string, args map[string]string) (string, error) {
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	raw, err := c.callWithTimeout(ctx, "prompts/get", params)
	if err != nil {
		return "", err
	}
	var res struct {
		Description string `json:"description"`
		Messages    []struct {
			Role    string `json:"role"`
			Content struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Resource *struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"resource"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), nil
	}
	var parts []string
	for _, m := range res.Messages {
		if m.Content.Text != "" {
			parts = append(parts, m.Content.Text)
		} else if m.Content.Resource != nil && m.Content.Resource.Text != "" {
			parts = append(parts, fmt.Sprintf("[Resource %s]\n%s", m.Content.Resource.URI, m.Content.Resource.Text))
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func (c *MCPClient) CallTool(ctx context.Context, name string, args json.RawMessage) (string, bool, error) {
	var parsedArgs any = map[string]any{}
	if len(bytes.TrimSpace(args)) > 0 {
		if err := json.Unmarshal(args, &parsedArgs); err != nil {
			return "", true, fmt.Errorf("invalid tool arguments JSON: %w", err)
		}
		if parsedArgs == nil {
			parsedArgs = map[string]any{}
		}
	}
	raw, err := c.callWithTimeout(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": parsedArgs,
	})
	if err != nil {
		return "", true, err
	}
	var res struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Resource *struct {
				URI      string `json:"uri"`
				MimeType string `json:"mimeType"`
				Text     string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), false, nil
	}
	var parts []string
	for _, item := range res.Content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		} else if item.Type == "resource" && item.Resource != nil && item.Resource.Text != "" {
			if item.Resource.URI != "" {
				parts = append(parts, fmt.Sprintf("[Resource %s]\n%s", item.Resource.URI, item.Resource.Text))
			} else {
				parts = append(parts, item.Resource.Text)
			}
		} else if item.Type != "" && item.Type != "text" {
			parts = append(parts, fmt.Sprintf("[%s content omitted]", item.Type))
		}
	}
	if sc := bytes.TrimSpace(res.StructuredContent); len(sc) > 0 && !bytes.Equal(sc, []byte("null")) {
		scStr := string(sc)
		if len(parts) == 0 {
			parts = append(parts, scStr)
		} else {
			joined := strings.Join(parts, "\n")
			if !strings.Contains(joined, scStr) {
				parts = append(parts, "[structuredContent]\n"+scStr)
			}
		}
	}
	return strings.Join(parts, "\n"), res.IsError, nil
}

func (c *MCPClient) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.writeMu.Lock()
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	c.writeMu.Unlock()
	if c.procJob != nil {
		_ = c.procJob.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
	if c.transport == "http" {
		c.sessionMu.Lock()
		sid := c.sessionID
		c.sessionMu.Unlock()
		if sid != "" && strings.TrimSpace(c.cfg.URL) != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.cfg.URL, nil); err == nil {
				c.applyHTTPHeaders(req)
				if resp, err := c.httpClient.Do(req); err == nil {
					_ = resp.Body.Close()
				}
			}
			cancel()
		}
	}
	return nil
}
