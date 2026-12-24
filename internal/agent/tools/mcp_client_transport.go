package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/config"
)

func (c *MCPClient) callWithTimeout(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(c.cfg.EffectiveTimeoutSec())*time.Second)
		defer cancel()
	}
	return c.call(ctx, method, params)
}

// SetOnDisconnect registers a callback invoked once when an unexpected stdio
// disconnect (server crash / EOF / line overflow) terminates readLoop.
func (c *MCPClient) SetOnDisconnect(fn func(error)) {
	if c == nil {
		return
	}
	c.onDisconnectMu.Lock()
	c.onDisconnect = fn
	c.onDisconnectMu.Unlock()

	c.pendingMu.Lock()
	alreadyErr := c.readErr
	c.pendingMu.Unlock()
	if alreadyErr != nil && !c.closed.Load() {
		c.fireDisconnect(alreadyErr)
	}
}

func (c *MCPClient) fireDisconnect(err error) {
	if c.closed.Load() || !c.disconnectFired.CompareAndSwap(false, true) {
		return
	}
	c.onDisconnectMu.Lock()
	fn := c.onDisconnect
	c.onDisconnectMu.Unlock()
	if fn != nil {
		go fn(err)
	}
}

func readBoundedMCPLine(br *bufio.Reader, limit int) ([]byte, error) {
	var buf bytes.Buffer
	for {
		frag, isPrefix, err := br.ReadLine()
		if len(frag) > 0 {
			if buf.Len()+len(frag) > limit {
				return nil, fmt.Errorf("mcp stdio line exceeds %d byte limit", limit)
			}
			buf.Write(frag)
		}
		if err != nil {
			return buf.Bytes(), err
		}
		if !isPrefix {
			return buf.Bytes(), nil
		}
	}
}

// readLoop is the only reader of the stdio pipe; it delivers each response to
// the waiter registered for its id, answers server-initiated JSON-RPC requests
// (such as ping), and notifies onDisconnect if the server exits unexpectedly.
func (c *MCPClient) readLoop() {
	for {
		line, err := readBoundedMCPLine(c.stdout, maxMCPLineBytes)
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var env struct {
				ID     *json.RawMessage `json:"id"`
				Method string           `json:"method"`
			}
			if json.Unmarshal(trimmed, &env) == nil && env.ID != nil {
				if env.Method == "" {
					var id int64
					if json.Unmarshal(*env.ID, &id) == nil {
						c.pendingMu.Lock()
						ch := c.pending[id]
						delete(c.pending, id)
						c.pendingMu.Unlock()
						if ch != nil {
							ch <- append(json.RawMessage(nil), trimmed...)
						}
					}
				} else {
					// Answer server-initiated JSON-RPC requests so compliant MCP servers do not block.
					var reply map[string]any
					if env.Method == "ping" {
						reply = map[string]any{"jsonrpc": "2.0", "id": *env.ID, "result": map[string]any{}}
					} else {
						reply = map[string]any{
							"jsonrpc": "2.0",
							"id":      *env.ID,
							"error":   map[string]any{"code": -32601, "message": fmt.Sprintf("method %q not supported by client", env.Method)},
						}
					}
					if rawReply, merr := json.Marshal(reply); merr == nil {
						_ = c.writeLine(rawReply)
					}
				}
			}
		}
		if err != nil {
			c.pendingMu.Lock()
			c.readErr = err
			for id, ch := range c.pending {
				close(ch)
				delete(c.pending, id)
			}
			c.pendingMu.Unlock()
			c.fireDisconnect(err)
			return
		}
	}
}

func (c *MCPClient) notify(ctx context.Context, method string, params any) error {
	encoded, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	if c.transport == "http" {
		resp, err := c.postHTTP(ctx, encoded)
		if err != nil {
			return errors.New(c.redact(err.Error()))
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			if msg := c.redact(strings.TrimSpace(string(body))); msg != "" {
				return fmt.Errorf("mcp http status %d: %s", resp.StatusCode, msg)
			}
			return fmt.Errorf("mcp http status %d", resp.StatusCode)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		return nil
	}
	return c.writeLine(encoded)
}

func (c *MCPClient) writeLine(encoded []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() || c.stdin == nil {
		return errors.New("mcp stdio connection closed")
	}
	_, err := c.stdin.Write(append(encoded, '\n'))
	return err
}

func (c *MCPClient) applyHTTPHeaders(req *http.Request) {
	// Apply stored 0600 MCP secrets that are NOT explicitly referenced via
	// ${secret:KEY} templates in cfg.Headers (preventing accidental Token: header
	// leaks while preserving backward-compatible implicit Authorization headers).
	refSecrets := config.ReferencedSecretKeys(c.cfg.Headers, c.secrets, true)
	for k, v := range c.secrets {
		if refSecrets[k] {
			continue
		}
		if k != "" && v != "" && !strings.ContainsAny(k, "\r\n\x00:") && !strings.ContainsAny(v, "\r\n\x00") {
			req.Header.Set(k, v)
		}
	}
	for k, v := range c.cfg.Headers {
		exp := config.ExpandTemplate(v, config.ExpandOptions{
			Secrets:         c.secrets,
			BlockedEnvNames: c.blockedEnvNames,
			AllowBareToken:  true,
		})
		c.addRedactedSecrets(exp.ResolvedSecrets)
		req.Header.Set(k, exp.Value)
	}
	c.sessionMu.Lock()
	if c.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	c.sessionMu.Unlock()
	req.Header.Set("MCP-Protocol-Version", mcpProtocolVersion)
}

func (c *MCPClient) postHTTP(ctx context.Context, body []byte) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	c.applyHTTPHeaders(httpReq)
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		c.sessionMu.Lock()
		c.sessionID = sid
		c.sessionMu.Unlock()
	}
	return resp, nil
}

func (c *MCPClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.reqSeq.Add(1)
	encoded, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return nil, err
	}

	if c.transport == "http" {
		resp, err := c.postHTTP(ctx, encoded)
		if err != nil {
			return nil, errors.New(c.redact(err.Error()))
		}
		defer resp.Body.Close()
		limited := io.LimitReader(resp.Body, 8*1024*1024)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(limited, 4096))
			return nil, fmt.Errorf("mcp http status %d: %s", resp.StatusCode, c.redact(strings.TrimSpace(string(body))))
		}
		if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
			msg, err := readSSEResponse(limited, id)
			if err != nil {
				return nil, errors.New(c.redact(err.Error()))
			}
			return c.unwrapResult(msg)
		}
		body, err := io.ReadAll(limited)
		if err != nil {
			return nil, errors.New(c.redact(err.Error()))
		}
		return c.unwrapResult(body)
	}

	ch := make(chan json.RawMessage, 1)
	c.pendingMu.Lock()
	if c.readErr != nil {
		rerr := c.readErr
		c.pendingMu.Unlock()
		return nil, fmt.Errorf("mcp stdio connection closed: %w", rerr)
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()
	cleanup := func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}
	if err := c.writeLine(encoded); err != nil {
		cleanup()
		return nil, err
	}
	select {
	case <-ctx.Done():
		cleanup()
		// Best-effort cancellation so the server can stop work for this request.
		if b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id, "reason": ctx.Err().Error()}}); err == nil {
			_ = c.writeLine(b)
		}
		return nil, ctx.Err()
	case line, ok := <-ch:
		if !ok {
			return nil, errors.New("mcp stdio connection closed")
		}
		return c.unwrapResult(line)
	}
}

func (c *MCPClient) unwrapResult(raw []byte) (json.RawMessage, error) {
	res, err := unwrapJSONRPCResult(raw)
	if err != nil {
		return nil, errors.New(c.redact(err.Error()))
	}
	return res, nil
}

// readSSEResponse scans a Streamable HTTP SSE body for the JSON-RPC response
// matching id, ignoring interleaved server notifications/requests.
func readSSEResponse(r io.Reader, id int64) ([]byte, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var data bytes.Buffer
	flush := func() []byte {
		defer data.Reset()
		payload := bytes.TrimSpace(data.Bytes())
		if len(payload) == 0 {
			return nil
		}
		var env struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(payload, &env) == nil && env.ID != nil && *env.ID == id && env.Method == "" {
			return append([]byte(nil), payload...)
		}
		return nil
	}
	for {
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(trimmed) == 0 && len(line) > 0 {
			if msg := flush(); msg != nil {
				return msg, nil
			}
		} else if rest, ok := bytes.CutPrefix(trimmed, []byte("data:")); ok {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(bytes.TrimPrefix(rest, []byte(" ")))
		}
		if err != nil {
			if msg := flush(); msg != nil {
				return msg, nil
			}
			if errors.Is(err, io.EOF) {
				return nil, errors.New("mcp http stream ended without a response")
			}
			return nil, err
		}
	}
}

func unwrapJSONRPCResult(raw []byte) (json.RawMessage, error) {
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if env.Error != nil {
		return nil, fmt.Errorf("mcp error %d: %s", env.Error.Code, env.Error.Message)
	}
	return env.Result, nil
}

// MCPToolAdapter wraps one remote MCP tool as a standard Dodo Harness Tool.
type MCPToolAdapter struct {
	Client    *MCPClient
	Desc      MCPToolDescriptor
	Reconnect func(ctx context.Context, serverID string) (*MCPClient, error)
}

func (a MCPToolAdapter) Name() string {
	return MCPToolName(a.Desc.ServerID, a.Desc.Name)
}

// MCPToolName builds a provider-safe tool name (^[a-zA-Z0-9_-]{1,64}$, as
// required by Anthropic/OpenAI/Gemini) from an MCP server id and tool name.
// Over-long or rewritten names get a short hash suffix to stay unique.
func MCPToolName(serverID, tool string) string {
	clean := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
		}
		return b.String()
	}
	name := "mcp__" + clean(serverID) + "__" + clean(tool)
	if len(name) <= 64 && name == "mcp__"+serverID+"__"+tool {
		return name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(serverID + "\x00" + tool))
	suffix := fmt.Sprintf("_%08x", h.Sum32())
	if len(name)+len(suffix) > 64 {
		name = name[:64-len(suffix)]
	}
	return name + suffix
}

func (a MCPToolAdapter) Kind() string {
	if a.Desc.ReadOnlyHint {
		return "read"
	}
	if a.Desc.DestructiveHint {
		return "delete"
	}
	return "other"
}

func (a MCPToolAdapter) ReadOnly() bool { return a.Desc.ReadOnlyHint }

func (a MCPToolAdapter) Description() string {
	return fmt.Sprintf("[MCP:%s] %s", a.Desc.ServerID, a.Desc.Description)
}

func (a MCPToolAdapter) Schema() json.RawMessage {
	if len(bytes.TrimSpace(a.Desc.InputSchema)) == 0 {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return a.Desc.InputSchema
}

func (a MCPToolAdapter) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	if ec == nil || ec.Host == nil {
		return ToolOutput{IsError: true, Title: a.Name(), Text: "MCP tool execution requires a valid host context."}
	}
	if !ec.BypassPermissions {
		perm, perr := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				ToolCallID: "mcp-" + sanitizeTag(a.Name()),
				Title:      fmt.Sprintf("MCP %s/%s", a.Desc.ServerID, a.Desc.Name),
				Kind:       a.Kind(),
				RawInput:   raw,
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
				{OptionID: "allow_always", Name: "Allow always (this MCP tool)", Kind: acp.PermissionAllowAlways},
				{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
			},
		})
		if perr != nil || perm.Outcome.Outcome != acp.OutcomeSelected || strings.HasPrefix(perm.Outcome.OptionID, "reject") {
			return ToolOutput{
				Metadata: map[string]any{"permissionDenied": true},
				IsError:  true,
				Title:    a.Name() + " (permission denied)",
				Text:     "MCP tool call rejected by user.",
			}
		}
	}
	text, isErr, err := a.Client.CallTool(ctx, a.Desc.Name, raw)
	if err != nil && a.Reconnect != nil && strings.Contains(strings.ToLower(err.Error()), "connection closed") {
		if fresh, rerr := a.Reconnect(ctx, a.Desc.ServerID); rerr == nil && fresh != nil {
			if a.Desc.ReadOnlyHint {
				text, isErr, err = fresh.CallTool(ctx, a.Desc.Name, raw)
			} else {
				return ToolOutput{
					IsError: true,
					Title:   a.Name() + " (reconnected)",
					Text:    fmt.Sprintf("MCP server %q disconnected and has been reconnected. Retry the call if it is safe to re-run.", a.Desc.ServerID),
				}
			}
		}
	}
	if err != nil {
		return ToolOutput{IsError: true, Title: a.Name(), Text: fmt.Sprintf("MCP call failed: %v", err)}
	}
	shaped, spill := ShapeOutput(text, ec.ScratchDir, a.Name(), 16*1024)
	return ToolOutput{
		IsError:   isErr,
		Title:     fmt.Sprintf("MCP %s/%s", a.Desc.ServerID, a.Desc.Name),
		Text:      shaped,
		SpillPath: spill,
		Metadata: map[string]any{
			"mcpServer": a.Desc.ServerID,
			"mcpTool":   a.Desc.Name,
		},
	}
}
