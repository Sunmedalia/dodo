package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/appport"
)

func isSelfPaneTarget(target string, selfFn func() (string, string)) bool {
	if selfFn == nil {
		return false
	}
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	uid, ref := selfFn()
	if uid != "" && strings.EqualFold(t, uid) {
		return true
	}
	if ref != "" && strings.EqualFold(t, ref) {
		return true
	}
	return false
}

func registerMuxTools(ops WorkbenchOps, selfFn func() (string, string)) []botTool {
	return []botTool{
		{
			Name:        "dodo_list",
			Description: "List all workspaces, tabs, panes, their refs/UIDs, states, and running external CLI agents.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			ReadOnly:    true,
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				return ops.ListWorkspaces(ctx)
			},
		},
		{
			Name:        "dodo_new_workspace",
			Description: "Create a new shared workspace or isolated git worktree workspace in Dodo (opens default terminal pane).",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"title":{"type":"string","description":"Optional workspace title"},
					"worktree":{"type":"string","description":"Optional branch/worktree name to create an isolated git worktree"},
					"baseRef":{"type":"string","description":"Optional base git ref when creating a worktree"},
					"noSetup":{"type":"boolean","description":"Skip worktree setup scripts"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Title    string `json:"title"`
					Worktree string `json:"worktree"`
					BaseRef  string `json:"baseRef"`
					NoSetup  bool   `json:"noSetup"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.NewWorkspace(ctx, in.Title, in.Worktree, in.BaseRef, in.NoSetup)
			},
		},
		{
			Name:        "dodo_kill_workspace",
			Description: "Close a Dodo workspace and optionally remove its git worktree directory.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["target"],
				"properties":{
					"target":{"type":"string","description":"Workspace ref (w2), UID (ws_...), or title"},
					"removeWorktree":{"type":"boolean","description":"Also delete the isolated git worktree on disk"},
					"force":{"type":"boolean","description":"Force close even if busy"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in struct {
					Target         string `json:"target"`
					RemoveWorktree bool   `json:"removeWorktree"`
					Force          bool   `json:"force"`
				}
				_ = json.Unmarshal(raw, &in)
				summary := fmt.Sprintf("Kill workspace %q", in.Target)
				if in.RemoveWorktree {
					summary += " and delete git worktree"
				}
				return true, summary, fmt.Sprintf("target=%s removeWorktree=%v force=%v", in.Target, in.RemoveWorktree, in.Force)
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target         string `json:"target"`
					RemoveWorktree bool   `json:"removeWorktree"`
					Force          bool   `json:"force"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Target) == "" {
					return nil, fmt.Errorf("target workspace is required")
				}
				if err := ops.KillWorkspace(ctx, in.Target, in.RemoveWorktree, in.Force); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "target": in.Target, "removeWorktree": in.RemoveWorktree}, nil
			},
		},
		{
			Name:        "dodo_new_tab",
			Description: "Create a new workspace tab (defaults to terminal; optionally launch an external CLI agent like claude, codex, gemini, opencode, pi, agy).",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"workspace":{"type":"string","description":"Target workspace ref/UID/title (default active)"},
					"kind":{"type":"string","enum":["terminal","files","diff","group","inbox","config","bot"],"description":"Initial pane kind (default terminal)"},
					"title":{"type":"string","description":"Optional tab title"},
					"agent":{"type":"string","description":"Optional external CLI agent ID to launch in the terminal (e.g. claude, codex, gemini)"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.NewTabRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Kind) == "" {
					in.Kind = "terminal"
				}
				return ops.NewTab(ctx, in)
			},
		},
		{
			Name:        "dodo_split_pane",
			Description: "Split a pane horizontally (right) or vertically (down). Defaults to terminal; can launch an external CLI agent (claude/codex/gemini/etc.).",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"target":{"type":"string","description":"Target pane ref/UID (default active pane)"},
					"direction":{"type":"string","enum":["right","down"],"description":"Split direction (default right)"},
					"kind":{"type":"string","enum":["terminal","files","diff","group","inbox","config","bot"],"description":"New pane kind (default terminal)"},
					"agent":{"type":"string","description":"Optional external CLI agent ID (claude, codex, gemini, opencode, pi, agy)"},
					"dir":{"type":"string","description":"Optional working directory for terminal pane"},
					"title":{"type":"string","description":"Optional pane title"},
					"ratio":{"type":"number","description":"Split ratio 0.15..0.85"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target    string  `json:"target"`
					Direction string  `json:"direction"`
					Kind      string  `json:"kind"`
					Agent     string  `json:"agent"`
					Dir       string  `json:"dir"`
					Title     string  `json:"title"`
					Ratio     float64 `json:"ratio"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Kind) == "" {
					in.Kind = "terminal"
				}
				if strings.TrimSpace(in.Direction) == "" {
					in.Direction = "right"
				}
				return ops.SplitPane(ctx, appport.SplitRequest{
					Target:    in.Target,
					Direction: in.Direction,
					Kind:      in.Kind,
					Agent:     in.Agent,
					Dir:       in.Dir,
					Title:     in.Title,
					Ratio:     in.Ratio,
				})
			},
		},
		{
			Name:        "dodo_kill_pane",
			Description: "Close a target pane. Set force=true to kill a busy pane (requires confirmation).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["target"],
				"properties":{
					"target":{"type":"string","description":"Pane ref (w1:t1:p2) or UID (pn_...)"},
					"force":{"type":"boolean","description":"Force close even when running a foreground process or agent"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in struct {
					Target string `json:"target"`
					Force  bool   `json:"force"`
				}
				_ = json.Unmarshal(raw, &in)
				if !in.Force {
					return false, "", ""
				}
				return true, fmt.Sprintf("Force-kill pane %q", in.Target), fmt.Sprintf("target=%s force=true", in.Target)
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target string `json:"target"`
					Force  bool   `json:"force"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Target) == "" {
					return nil, fmt.Errorf("target pane is required")
				}
				if isSelfPaneTarget(in.Target, selfFn) {
					return nil, fmt.Errorf("cannot kill the bot's own pane %q", in.Target)
				}
				if err := ops.ClosePane(ctx, in.Target, in.Force); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "target": in.Target}, nil
			},
		},
		{
			Name:        "dodo_focus_pane",
			Description: "Focus a workspace, tab, or pane.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["target"],
				"properties":{"target":{"type":"string","description":"Workspace, tab, or pane ref/UID"}}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target string `json:"target"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if err := ops.FocusPane(ctx, in.Target); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "target": in.Target}, nil
			},
		},
		{
			Name:        "dodo_hide_pane",
			Description: "Hide a visible pane while keeping its terminal/agent process alive in the background.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["target"],
				"properties":{"target":{"type":"string","description":"Pane ref or UID"}}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target string `json:"target"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if err := ops.HidePane(ctx, in.Target); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "target": in.Target}, nil
			},
		},
		{
			Name:        "dodo_show_pane",
			Description: "Restore a previously hidden pane back into the visible layout.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["target"],
				"properties":{"target":{"type":"string","description":"Hidden pane ref or UID"}}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target string `json:"target"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if err := ops.ShowPane(ctx, in.Target); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "target": in.Target}, nil
			},
		},
		{
			Name:        "dodo_prompt_pane",
			Description: "Atomically send a prompt to an external CLI agent pane (paste + delay + Enter), optionally wait for completion/block/error, and return extracted output delta.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["target","prompt"],
				"properties":{
					"target":{"type":"string","description":"Target terminal/agent pane ref or UID"},
					"prompt":{"type":"string","description":"Prompt text to send"},
					"wait":{"type":"boolean","description":"Wait for turn completion, block, or timeout (default true)"},
					"timeoutMs":{"type":"integer","description":"Wait timeout in milliseconds (default 30000, max 120000)"},
					"lastLines":{"type":"integer","description":"Trailing screen lines to inspect (default 120, max 400)"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in struct {
					Target string `json:"target"`
					Prompt string `json:"prompt"`
				}
				_ = json.Unmarshal(raw, &in)
				return true, fmt.Sprintf("Prompt agent pane %q", in.Target), fmt.Sprintf("target=%q prompt=%q", in.Target, truncateText(in.Prompt, 120))
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in PromptPaneRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Target) == "" || strings.TrimSpace(in.Prompt) == "" {
					return nil, fmt.Errorf("target and prompt are required")
				}
				if isSelfPaneTarget(in.Target, selfFn) {
					return nil, fmt.Errorf("cannot prompt the bot's own pane %q", in.Target)
				}
				wait := true
				if in.Wait != nil {
					wait = *in.Wait
				}
				in.Wait = &wait
				if in.TimeoutMs <= 0 {
					in.TimeoutMs = 30000
				}
				if in.TimeoutMs > 120000 {
					in.TimeoutMs = 120000
				}
				if in.LastLines <= 0 {
					in.LastLines = 120
				}
				if in.LastLines > 400 {
					in.LastLines = 400
				}
				return ops.PromptPane(ctx, in)
			},
		},
		{
			Name:        "dodo_exec_pane",
			Description: "Execute a shell command cleanly inside an interactive terminal pane and return captured stdout and exitCode.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["command"],
				"properties":{
					"target":{"type":"string","description":"Target terminal pane ref/UID (optional; uses/creates non-bot terminal)"},
					"command":{"type":"string","description":"Shell command to run inside the terminal pane"},
					"create":{"type":"boolean","description":"Create a terminal pane if none exists"},
					"timeoutMs":{"type":"integer","description":"Command timeout in milliseconds (default 30000, max 120000)"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in ExecPaneRequest
				_ = json.Unmarshal(raw, &in)
				return true, fmt.Sprintf("Execute command in pane %q", in.Target), fmt.Sprintf("target=%q command=%q", in.Target, truncateText(in.Command, 120))
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in ExecPaneRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Command) == "" {
					return nil, fmt.Errorf("command is required")
				}
				if isSelfPaneTarget(in.Target, selfFn) {
					return nil, fmt.Errorf("cannot execute commands in the bot's own pane %q", in.Target)
				}
				if in.TimeoutMs <= 0 {
					in.TimeoutMs = 30000
				}
				if in.TimeoutMs > 120000 {
					in.TimeoutMs = 120000
				}
				return ops.ExecPane(ctx, in)
			},
		},
		{
			Name:        "dodo_send_keys",
			Description: "Send text, bracketed paste, or key tokens (e.g. Enter, C-c, Esc) to a terminal pane; set wait=true to atomically wait for output and return deltaText.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["target","text"],
				"properties":{
					"target":{"type":"string","description":"Target terminal pane ref or UID"},
					"text":{"type":"string","description":"Text or key token (e.g. Enter, C-c, Esc when literal is false)"},
					"paste":{"type":"boolean","description":"Send as bracketed paste (recommended for multi-line prompts to external CLIs)"},
					"literal":{"type":"boolean","description":"Send text literally without interpreting key token names (default false)"},
					"enter":{"type":"boolean","description":"Press Enter after sending text"},
					"wait":{"type":"boolean","description":"Wait after sending and return deltaText/tailText"},
					"waitTimeoutMs":{"type":"integer","description":"Wait timeout when wait=true (default 15000, max 60000)"},
					"waitMatch":{"type":"string","description":"Optional regex to wait for when wait=true"},
					"waitIdle":{"type":"boolean","description":"Wait for idle/completion when wait=true (default true if waitMatch empty)"},
					"captureLines":{"type":"integer","description":"Trailing lines to capture after wait (default 80)"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in struct {
					Target string `json:"target"`
					Text   string `json:"text"`
					Enter  bool   `json:"enter"`
				}
				_ = json.Unmarshal(raw, &in)
				return true, fmt.Sprintf("Send input to pane %q", in.Target), fmt.Sprintf("target=%q enter=%v text=%q", in.Target, in.Enter, truncateText(in.Text, 120))
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target        string `json:"target"`
					Text          string `json:"text"`
					Paste         bool   `json:"paste"`
					Literal       bool   `json:"literal"`
					Enter         bool   `json:"enter"`
					Wait          bool   `json:"wait"`
					WaitTimeoutMs int    `json:"waitTimeoutMs"`
					WaitMatch     string `json:"waitMatch"`
					WaitIdle      bool   `json:"waitIdle"`
					CaptureLines  int    `json:"captureLines"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Target) == "" {
					return nil, fmt.Errorf("target pane is required")
				}
				if isSelfPaneTarget(in.Target, selfFn) {
					return nil, fmt.Errorf("cannot send input to the bot's own pane %q", in.Target)
				}
				lines := in.CaptureLines
				if lines <= 0 {
					lines = 80
				}
				var beforeCap appport.TerminalCapture
				var haveBefore bool
				if in.Wait {
					if c, cerr := ops.CapturePane(ctx, in.Target, lines); cerr == nil {
						beforeCap = c
						haveBefore = true
					}
				}
				req := appport.TerminalSendRequest{
					Target:  in.Target,
					Args:    []string{in.Text},
					Paste:   in.Paste,
					Literal: in.Literal,
					Enter:   in.Enter,
				}
				if err := ops.SendKeys(ctx, req); err != nil {
					return nil, err
				}
				if !in.Wait {
					return map[string]any{"ok": true, "target": in.Target}, nil
				}
				timeoutMs := in.WaitTimeoutMs
				if timeoutMs <= 0 {
					timeoutMs = 15000
				}
				if timeoutMs > 60000 {
					timeoutMs = 60000
				}
				waitIdle := in.WaitIdle || strings.TrimSpace(in.WaitMatch) == ""
				wres, werr := ops.WaitPane(ctx, WaitPaneRequest{
					Target:     in.Target,
					Idle:       waitIdle,
					Blocked:    true,
					Error:      true,
					Exit:       true,
					Match:      in.WaitMatch,
					AfterSend:  true,
					PreFeedSeq: beforeCap.FeedSeq,
					TimeoutMs:  timeoutMs,
					LastLines:  lines,
				})
				if werr != nil {
					return nil, werr
				}
				delta := wres.DeltaText
				if delta == "" && haveBefore {
					delta = ComputeDeltaText(beforeCap.Text, wres.TailText)
				}
				return map[string]any{
					"ok":           wres.Matched,
					"target":       in.Target,
					"paneRef":      wres.PaneRef,
					"timedOut":     wres.TimedOut,
					"waitState":    wres.State,
					"reason":       wres.Reason,
					"deltaText":    delta,
					"tailText":     wres.TailText,
					"blockSummary": wres.BlockSummary,
					"errorMessage": wres.ErrorMessage,
				}, nil
			},
		},
		{
			Name:        "dodo_capture_pane",
			Description: "Capture recent screen and scrollback text from a pane (read-only).",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"target":{"type":"string","description":"Pane ref/UID (default active pane)"},
					"lines":{"type":"integer","description":"Number of trailing lines to return (default 80, max 400)"}
				}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target string `json:"target"`
					Lines  int    `json:"lines"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if in.Lines <= 0 {
					in.Lines = 80
				}
				if in.Lines > 400 {
					in.Lines = 400
				}
				capRes, err := ops.CapturePane(ctx, in.Target, in.Lines)
				if err != nil {
					return nil, err
				}
				return capRes, nil
			},
		},
		{
			Name:        "dodo_wait_pane",
			Description: "Wait for a pane condition (idle, match, exit, externalState, blocked, stableMs) and return state plus tailText/deltaText even on timeout.",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"target":{"type":"string","description":"Pane ref/UID (default active pane)"},
					"idle":{"type":"boolean","description":"Wait until shell or agent becomes idle"},
					"blocked":{"type":"boolean","description":"Wake immediately if pane blocks for permission/confirmation (default true)"},
					"error":{"type":"boolean","description":"Wake immediately if agent errors (default true)"},
					"match":{"type":"string","description":"Wait until screen output matches regex"},
					"exit":{"type":"boolean","description":"Wait until process exits"},
					"externalState":{"type":"string","description":"Wait for external agent state (e.g. idle, completed, blocked)"},
					"stableMs":{"type":"integer","description":"Wait until screen stabilizes for this many milliseconds"},
					"lastLines":{"type":"integer","description":"Number of trailing lines to return (default 80)"},
					"timeoutMs":{"type":"integer","description":"Timeout in milliseconds (default 15000, max 60000)"}
				}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Target        string `json:"target"`
					Idle          bool   `json:"idle"`
					Blocked       *bool  `json:"blocked"`
					Error         *bool  `json:"error"`
					Match         string `json:"match"`
					Exit          bool   `json:"exit"`
					ExternalState string `json:"externalState"`
					StableMs      int    `json:"stableMs"`
					StallMs       int    `json:"stallMs"`
					LastLines     int    `json:"lastLines"`
					TimeoutMs     int    `json:"timeoutMs"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				blocked := true
				if in.Blocked != nil {
					blocked = *in.Blocked
				}
				onErr := true
				if in.Error != nil {
					onErr = *in.Error
				}
				idle := in.Idle
				if !idle && strings.TrimSpace(in.Match) == "" && !in.Exit && strings.TrimSpace(in.ExternalState) == "" && in.StableMs <= 0 && in.StallMs <= 0 {
					idle = true
				}
				timeoutMs := in.TimeoutMs
				if timeoutMs <= 0 {
					timeoutMs = 15000
				}
				if timeoutMs > 60000 {
					timeoutMs = 60000
				}
				lastLines := in.LastLines
				if lastLines <= 0 {
					lastLines = 80
				}
				beforeCap, capErr := ops.CapturePane(ctx, in.Target, lastLines)
				res, err := ops.WaitPane(ctx, WaitPaneRequest{
					Target:        in.Target,
					Idle:          idle,
					Blocked:       blocked,
					Error:         onErr,
					Match:         in.Match,
					Exit:          in.Exit,
					ExternalState: in.ExternalState,
					StableMs:      in.StableMs,
					StallMs:       in.StallMs,
					TimeoutMs:     timeoutMs,
					LastLines:     lastLines,
				})
				if err != nil {
					return nil, err
				}
				if res.DeltaText == "" && capErr == nil {
					res.DeltaText = ComputeDeltaText(beforeCap.Text, res.TailText)
				}
				return res, nil
			},
		},
		{
			Name:        "dodo_list_scripts",
			Description: "List configured and discovered project scripts for a workspace.",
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
				return ops.ListScripts(ctx, in.Workspace)
			},
		},
		{
			Name:        "dodo_run_script",
			Description: "Run a named project script configured in Dodo (requires confirmation).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["name"],
				"properties":{
					"workspace":{"type":"string","description":"Workspace ref/UID (default active)"},
					"name":{"type":"string","description":"Script name from dodo_list_scripts"},
					"restart":{"type":"boolean","description":"Restart existing service script pane"},
					"popup":{"type":"boolean","description":"Run in floating popup"},
					"wait":{"type":"boolean","description":"Wait for one-shot script completion"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in struct {
					Workspace string `json:"workspace"`
					Name      string `json:"name"`
					Restart   bool   `json:"restart"`
				}
				_ = json.Unmarshal(raw, &in)
				return true, fmt.Sprintf("Run project script %q", in.Name), fmt.Sprintf("workspace=%q name=%q restart=%v", in.Workspace, in.Name, in.Restart)
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Workspace string `json:"workspace"`
					Name      string `json:"name"`
					Restart   bool   `json:"restart"`
					Popup     bool   `json:"popup"`
					Wait      bool   `json:"wait"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Name) == "" {
					return nil, fmt.Errorf("script name is required")
				}
				return ops.RunScript(ctx, appport.RunScriptRequest{
					Workspace:         in.Workspace,
					Name:              in.Name,
					Restart:           in.Restart,
					Popup:             in.Popup,
					Wait:              in.Wait,
					AllowUntrustedRun: false,
				})
			},
		},
	}
}
