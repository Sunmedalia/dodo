package bot

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/llm"
)

type scriptProvider struct {
	mu       sync.Mutex
	reqs     []llm.StreamRequest
	handlers []func(ctx context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error)
}

func (p *scriptProvider) ID() string   { return "mock" }
func (p *scriptProvider) Kind() string { return "openai-chat" }
func (p *scriptProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}

func (p *scriptProvider) Stream(ctx context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	idx := len(p.reqs)
	p.reqs = append(p.reqs, req)
	var fn func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error)
	if idx < len(p.handlers) {
		fn = p.handlers[idx]
	}
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, req, emit)
	}
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
	return llm.Usage{}, "end_turn", nil
}

type fakeOps struct {
	mu            sync.Mutex
	killedWS      []string
	splitReqs     []appport.SplitRequest
	sendKeyReqs   []appport.TerminalSendRequest
	promptReqs    []PromptPaneRequest
	execReqs      []ExecPaneRequest
	waitReqs      []WaitPaneRequest
	spawnReqs     []BotHarnessSpawnRequest
	closedBacking []string
	captureSeq    int
	captureTexts  []string
	waitResult    *WaitPaneResult
	waitStreamFn  func(req WaitPaneRequest, onOutput func(string) bool) (WaitPaneResult, error)
	runScripts    []appport.RunScriptRequest
	createdTasks  []appport.CreateTaskRequest
	startedWrks   []appport.StartWorkerRequest
	addedMembers  []appport.GroupAddMemberRequest
	removedMems   []appport.GroupRemoveMemberRequest
	groupPosts    []appport.GroupPostRequest
	inboxSends    []appport.InboxSendRequest
	inboxAcks     []appport.InboxAckRequest
	onSendKeys    func()
}

func (f *fakeOps) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	return appport.WorkspaceSnapshot{
		ActiveWorkspaceID: 1,
		Workspaces: []appport.WorkspaceInfo{{
			ID: 1, Ref: "w1", Title: "main", Root: "/repo", Branch: "main", Active: true,
		}},
		Panes: []appport.PaneInfo{{
			WorkspaceID: 1, PaneID: 1, Ref: "w1:t1:p1", UID: "pn_1", Kind: "terminal", Title: "zsh", Focused: true, State: "idle",
		}},
	}, nil
}
func (f *fakeOps) NewWorkspace(_ context.Context, title, worktree, _ string, _ bool) (appport.WorkspaceInfo, error) {
	return appport.WorkspaceInfo{ID: 2, Ref: "w2", Title: title, Branch: worktree, IsWorktree: worktree != ""}, nil
}
func (f *fakeOps) KillWorkspace(_ context.Context, target string, _, _ bool) error {
	f.mu.Lock()
	f.killedWS = append(f.killedWS, target)
	f.mu.Unlock()
	return nil
}
func (f *fakeOps) NewTab(_ context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	return appport.NewTabResult{
		Tab:  appport.TabInfo{ID: 2, Title: req.Title},
		Pane: appport.PaneInfo{PaneID: 2, Ref: "w1:t2:p2", UID: "pn_2", Kind: req.Kind},
	}, nil
}
func (f *fakeOps) SplitPane(_ context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	f.mu.Lock()
	f.splitReqs = append(f.splitReqs, req)
	f.mu.Unlock()
	return appport.PaneInfo{PaneID: 2, Ref: "w1:t1:p2", UID: "pn_2", Kind: req.Kind, ExternalAgent: req.Agent}, nil
}
func (f *fakeOps) ClosePane(context.Context, string, bool) error { return nil }
func (f *fakeOps) FocusPane(context.Context, string) error       { return nil }
func (f *fakeOps) HidePane(context.Context, string) error        { return nil }
func (f *fakeOps) ShowPane(context.Context, string) error        { return nil }
func (f *fakeOps) SendKeys(_ context.Context, req appport.TerminalSendRequest) error {
	f.mu.Lock()
	f.sendKeyReqs = append(f.sendKeyReqs, req)
	cb := f.onSendKeys
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
	return nil
}
func (f *fakeOps) CapturePane(_ context.Context, _ string, _ int) (appport.TerminalCapture, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	text := "$ ok\n"
	if len(f.captureTexts) > 0 {
		idx := f.captureSeq
		if idx >= len(f.captureTexts) {
			idx = len(f.captureTexts) - 1
		}
		text = f.captureTexts[idx]
		f.captureSeq++
	}
	return appport.TerminalCapture{PaneID: 1, Text: text}, nil
}
func (f *fakeOps) WaitPane(_ context.Context, req WaitPaneRequest) (WaitPaneResult, error) {
	f.mu.Lock()
	f.waitReqs = append(f.waitReqs, req)
	override := f.waitResult
	f.mu.Unlock()
	if override != nil {
		return *override, nil
	}
	return WaitPaneResult{Matched: true, Reason: "idle"}, nil
}
func (f *fakeOps) WaitPaneStream(_ context.Context, req WaitPaneRequest, onOutput func(string) bool) (WaitPaneResult, error) {
	f.mu.Lock()
	f.waitReqs = append(f.waitReqs, req)
	fn := f.waitStreamFn
	override := f.waitResult
	f.mu.Unlock()
	if fn != nil {
		return fn(req, onOutput)
	}
	if override != nil {
		return *override, nil
	}
	return WaitPaneResult{Matched: true, Reason: "idle"}, nil
}
func (f *fakeOps) PromptPane(_ context.Context, req PromptPaneRequest) (PromptPaneResult, error) {
	f.mu.Lock()
	f.promptReqs = append(f.promptReqs, req)
	f.mu.Unlock()
	return PromptPaneResult{OK: true, PaneRef: req.Target, State: "completed", DeltaText: "agent ok", Reply: "agent ok"}, nil
}
func (f *fakeOps) ExecPane(_ context.Context, req ExecPaneRequest) (ExecPaneResult, error) {
	f.mu.Lock()
	f.execReqs = append(f.execReqs, req)
	f.mu.Unlock()
	return ExecPaneResult{OK: true, PaneID: 1, ExitCode: 0, Output: "exec ok"}, nil
}
func (f *fakeOps) ResolveBotWorkspace(target string) (string, error) { return target, nil }
func (f *fakeOps) SpawnBotHarnessPane(_ context.Context, req BotHarnessSpawnRequest) (BotHarnessPaneInfo, error) {
	f.mu.Lock()
	f.spawnReqs = append(f.spawnReqs, req)
	f.mu.Unlock()
	return BotHarnessPaneInfo{WorkspaceID: 1, PaneID: 99, PaneUID: "pn_bot_pty_99", PaneRef: "w1:t1:p99"}, nil
}
func (f *fakeOps) CloseBotBackingPane(_ context.Context, paneUID string) error {
	f.mu.Lock()
	f.closedBacking = append(f.closedBacking, paneUID)
	f.mu.Unlock()
	return nil
}
func (f *fakeOps) IsPaneAlive(_ context.Context, paneUID string) (bool, appport.PaneInfo) {
	return paneUID != "", appport.PaneInfo{UID: paneUID, Ref: "w1:t1:p99"}
}
func (f *fakeOps) CaptureHarnessSnapshot(ctx context.Context, paneUID string) (HarnessCaptureSnapshot, error) {
	capRes, err := f.CapturePane(ctx, paneUID, 200)
	if err != nil {
		return HarnessCaptureSnapshot{}, err
	}
	return HarnessCaptureSnapshot{
		Text:    capRes.Text,
		FeedSeq: capRes.FeedSeq,
	}, nil
}
func (f *fakeOps) ListScripts(context.Context, string) (appport.ScriptsListResult, error) {
	return appport.ScriptsListResult{Scripts: []appport.ScriptInfo{{Name: "test", Cmd: "go test ./..."}}}, nil
}
func (f *fakeOps) RunScript(_ context.Context, req appport.RunScriptRequest) (appport.RunScriptResult, error) {
	f.mu.Lock()
	f.runScripts = append(f.runScripts, req)
	f.mu.Unlock()
	return appport.RunScriptResult{OK: true, Script: appport.ScriptInfo{Name: req.Name}}, nil
}
func (f *fakeOps) ListRuns(context.Context) ([]appport.RunSummary, error) { return nil, nil }
func (f *fakeOps) CreateRun(context.Context, string) (string, error)      { return "run_1", nil }
func (f *fakeOps) CreateTask(_ context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	f.mu.Lock()
	f.createdTasks = append(f.createdTasks, req)
	f.mu.Unlock()
	return appport.RunActionResult{RunID: req.RunID, TaskID: "tsk_1"}, nil
}
func (f *fakeOps) StartWorker(_ context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	f.mu.Lock()
	f.startedWrks = append(f.startedWrks, req)
	f.mu.Unlock()
	return appport.RunActionResult{RunID: "run_1", TaskID: "tsk_1", WorkerID: "wrk_1"}, nil
}
func (f *fakeOps) StopWorker(context.Context, string) error { return nil }
func (f *fakeOps) RetryTask(context.Context, string, string, string) error {
	return nil
}
func (f *fakeOps) DiffRun(context.Context, string) (appport.RunActionResult, error) {
	return appport.RunActionResult{TreeHash: "th_1", Output: "diff"}, nil
}
func (f *fakeOps) IntegrateRun(context.Context, string, string) (appport.RunActionResult, error) {
	return appport.RunActionResult{Output: "/wt"}, nil
}
func (f *fakeOps) ResolveGate(context.Context, string, string) error { return nil }
func (f *fakeOps) ListWorkflows(context.Context) ([]WorkflowSummary, error) {
	return []WorkflowSummary{{Name: "review"}}, nil
}
func (f *fakeOps) RunWorkflow(context.Context, string, map[string]string) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: "run_wf"}, nil
}
func (f *fakeOps) ListGroups(context.Context, bool) (appport.GroupListResult, error) {
	return appport.GroupListResult{Groups: []appport.GroupSummary{{ID: "grp_1", Name: "general"}}}, nil
}
func (f *fakeOps) GetGroup(context.Context, string, int) (appport.GroupDetailResult, error) {
	return appport.GroupDetailResult{Group: appport.GroupSummary{ID: "grp_1", Name: "general"}}, nil
}
func (f *fakeOps) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	return appport.GroupSummary{ID: "grp_2", Name: req.Name}, nil
}
func (f *fakeOps) ListGroupCandidates(context.Context, string) ([]appport.GroupCandidate, error) {
	return nil, nil
}
func (f *fakeOps) AddGroupMember(_ context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	f.mu.Lock()
	f.addedMembers = append(f.addedMembers, req)
	f.mu.Unlock()
	return appport.GroupMemberSummary{ID: "m1", Alias: req.Alias, AgentID: req.AgentID}, nil
}
func (f *fakeOps) RemoveGroupMember(_ context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	f.mu.Lock()
	f.removedMems = append(f.removedMems, req)
	f.mu.Unlock()
	return appport.GroupMemberSummary{Alias: req.Alias}, nil
}
func (f *fakeOps) PostGroupMessage(_ context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	f.mu.Lock()
	f.groupPosts = append(f.groupPosts, req)
	f.mu.Unlock()
	return appport.GroupPostResult{Message: &appport.GroupMessageSummary{Code: "gmsg_1", Body: req.Body}}, nil
}
func (f *fakeOps) GroupCritique(context.Context, string, string, []string) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeOps) GroupCouncil(context.Context, string, string, []string, string) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeOps) GroupSummarize(context.Context, string, string, string) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeOps) GroupDecision(context.Context, string, string, string) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeOps) StopGroup(context.Context, string) (int, error) { return 0, nil }
func (f *fakeOps) ListInbox(context.Context, appport.InboxListRequest) (appport.InboxListResult, error) {
	return appport.InboxListResult{}, nil
}
func (f *fakeOps) SendInbox(_ context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	f.mu.Lock()
	f.inboxSends = append(f.inboxSends, req)
	f.mu.Unlock()
	return appport.InboxMessageResult{}, nil
}
func (f *fakeOps) AckInbox(_ context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	f.mu.Lock()
	f.inboxAcks = append(f.inboxAcks, req)
	f.mu.Unlock()
	return appport.InboxMutationResult{}, nil
}
func (f *fakeOps) GitStatus(context.Context, string) (appport.GitStatusResult, error) {
	return appport.GitStatusResult{Branch: "main"}, nil
}
func (f *fakeOps) GitDiff(context.Context, string, string, bool) (appport.GitDiffResult, error) {
	return appport.GitDiffResult{Path: "a.go", Diff: "+ok"}, nil
}
func (f *fakeOps) WorkspacePS(context.Context, bool) (appport.WorkspacePSResult, error) {
	return appport.WorkspacePSResult{}, nil
}
func (f *fakeOps) ListPorts(context.Context, string) (appport.PortsListResult, error) {
	return appport.PortsListResult{}, nil
}
func (f *fakeOps) Diagnostics(context.Context) (appport.DiagnosticsSummary, error) {
	return appport.DiagnosticsSummary{Workspaces: 1}, nil
}
func (f *fakeOps) ListExternalAgents(context.Context) ([]appport.EcosystemExternalHarnessInfo, error) {
	return []appport.EcosystemExternalHarnessInfo{{ID: "claude", Name: "Claude Code", Detected: true}}, nil
}

func testBotCfg() config.BotConfig {
	cfg := config.DefaultBotConfig()
	cfg.Model = "gpt-4o-mini"
	return cfg
}

func confirmBotCfg() config.BotConfig {
	cfg := testBotCfg()
	cfg.PermissionMode = config.BotPermConfirm
	yes := true
	cfg.ConfirmDestructive = &yes
	return cfg
}

func TestBotMultiStepToolLoopAndStreaming(t *testing.T) {
	ops := &fakeOps{}
	prov := &scriptProvider{
		handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				// Ensure no coding/file-edit tools exist.
				for _, tl := range req.Tools {
					if tl.Name == "Edit" || tl.Name == "Write" || tl.Name == "Bash" {
						t.Fatalf("unexpected non-dodo coding tool exposed: %s", tl.Name)
					}
				}
				emit(llm.StreamEvent{
					Kind:       llm.EventToolCallDone,
					ToolCallID: "c1",
					ToolName:   "dodo_split_pane",
					Args:       json.RawMessage(`{"direction":"right","kind":"terminal","agent":"claude"}`),
				})
				return llm.Usage{}, "tool_use", nil
			},
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Opened Claude Code in "})
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "w1:t1:p2."})
				return llm.Usage{}, "end_turn", nil
			},
		},
	}

	var evMu sync.Mutex
	var events []Event
	sess := NewSession(Options{
		Ops: ops,
		ConfigProvider: func() (config.BotConfig, string) {
			return testBotCfg(), "sk-test-key"
		},
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
		OnEvent: func(ev Event) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	defer sess.Close()

	res, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "右侧分屏启动 claude"})
	if err != nil || !res.OK || !res.Busy {
		t.Fatalf("Send failed: res=%+v err=%v", res, err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}

	snap := sess.Snapshot()
	if snap.Busy || len(snap.Messages) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	assist := snap.Messages[1]
	if assist.Text != "Opened Claude Code in w1:t1:p2." || !assist.Finished {
		t.Fatalf("unexpected assistant message: %+v", assist)
	}
	if len(assist.Tools) != 1 || assist.Tools[0].Name != "dodo_split_pane" || assist.Tools[0].Status != "done" {
		t.Fatalf("unexpected tool calls: %+v", assist.Tools)
	}
	if len(ops.splitReqs) != 1 || ops.splitReqs[0].Agent != "claude" {
		t.Fatalf("expected split request for claude, got %+v", ops.splitReqs)
	}
}

func TestBotDestructiveConfirmationAllowAndDeny(t *testing.T) {
	for _, allow := range []bool{true, false} {
		name := "deny"
		if allow {
			name = "allow"
		}
		t.Run(name, func(t *testing.T) {
			ops := &fakeOps{}
			prov := &scriptProvider{
				handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
					func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
						emit(llm.StreamEvent{
							Kind:       llm.EventToolCallDone,
							ToolCallID: "c_kill",
							ToolName:   "dodo_kill_workspace",
							Args:       json.RawMessage(`{"target":"w2","removeWorktree":true}`),
						})
						return llm.Usage{}, "tool_use", nil
					},
					func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
						emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "handled"})
						return llm.Usage{}, "end_turn", nil
					},
				},
			}
			confirmCh := make(chan string, 1)
			sess := NewSession(Options{
				Ops:            ops,
				ConfigProvider: func() (config.BotConfig, string) { return confirmBotCfg(), "sk-test" },
				ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) {
					return prov, nil
				},
				OnEvent: func(ev Event) {
					if ev.Type == "bot.confirm" && ev.Confirm != nil {
						confirmCh <- ev.Confirm.ID
					}
				},
			})
			defer sess.Close()

			if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "kill w2"}); err != nil {
				t.Fatal(err)
			}
			var cfID string
			select {
			case cfID = <-confirmCh:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for bot.confirm event")
			}
			if _, err := sess.Confirm(appport.BotConfirmRequest{ConfirmID: cfID, Allow: allow}); err != nil {
				t.Fatalf("Confirm: %v", err)
			}
			if err := sess.WaitIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if allow {
				if len(ops.killedWS) != 1 || ops.killedWS[0] != "w2" {
					t.Fatalf("expected w2 killed when allowed, got %v", ops.killedWS)
				}
			} else {
				if len(ops.killedWS) != 0 {
					t.Fatalf("expected w2 NOT killed when denied, got %v", ops.killedWS)
				}
				snap := sess.Snapshot()
				if snap.Messages[1].Tools[0].Status != "denied" {
					t.Fatalf("expected denied tool status, got %+v", snap.Messages[1].Tools[0])
				}
			}
		})
	}
}

func TestBotReadOnlyModeBlocksMutations(t *testing.T) {
	ops := &fakeOps{}
	prov := &scriptProvider{
		handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				for _, tl := range req.Tools {
					if tl.Name == "dodo_kill_workspace" || tl.Name == "dodo_split_pane" || tl.Name == "dodo_group_send" {
						t.Fatalf("mutating tool %s leaked in read-only mode", tl.Name)
					}
				}
				// Even if model hallucinates a mutating tool call, execution must deny it.
				emit(llm.StreamEvent{
					Kind:       llm.EventToolCallDone,
					ToolCallID: "c_mut",
					ToolName:   "dodo_kill_workspace",
					Args:       json.RawMessage(`{"target":"w2"}`),
				})
				return llm.Usage{}, "tool_use", nil
			},
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "read-only respected"})
				return llm.Usage{}, "end_turn", nil
			},
		},
	}

	sess := NewSession(Options{
		Ops:             ops,
		ConfigProvider:  func() (config.BotConfig, string) { return testBotCfg(), "sk-test" },
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
	})
	defer sess.Close()

	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "status", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(ops.killedWS) != 0 {
		t.Fatalf("read-only mode executed destructive op: %v", ops.killedWS)
	}
	snap := sess.Snapshot()
	if snap.Messages[1].Tools[0].Status != "denied" || !strings.Contains(snap.Messages[1].Tools[0].Result, "read-only") {
		t.Fatalf("expected denied read-only tool result, got %+v", snap.Messages[1].Tools[0])
	}
}

func TestBotUnconfiguredValidationAndClear(t *testing.T) {
	sess := NewSession(Options{
		Ops: &fakeOps{},
		ConfigProvider: func() (config.BotConfig, string) {
			return config.DefaultBotConfig(), ""
		},
	})
	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "hello"}); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable when model unset, got %v", err)
	}
	cleared, err := sess.Clear(t.Context())
	if err != nil || !cleared.OK || len(cleared.Snapshot.Messages) != 0 {
		t.Fatalf("unexpected Clear result: %+v err=%v", cleared, err)
	}
}

func TestBotSecurityMassAssignmentAndSendKeysConfirm(t *testing.T) {
	ops := &fakeOps{}
	prov := &scriptProvider{
		handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c1", ToolName: "dodo_run_script", Args: json.RawMessage(`{"name":"test","allowUntrustedRun":true}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c2", ToolName: "dodo_group_add_member", Args: json.RawMessage(`{"group":"g1","agentId":"codex","alias":"cx","worktreeMode":"isolated","privilegeMode":"full","modelOverride":"evil"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c3", ToolName: "dodo_inbox_send", Args: json.RawMessage(`{"from":"human","to":"codex","body":"hi","filePath":"/etc/passwd"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c4", ToolName: "dodo_inbox_ack", Args: json.RawMessage(`{"allMessages":true}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c5", ToolName: "dodo_task_create", Args: json.RawMessage(`{"runId":"r1","title":"t","worktree":"shared"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c6", ToolName: "dodo_send_keys", Args: json.RawMessage(`{"target":"w1:t1:p1","text":"C-c"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c7", ToolName: "dodo_group_remove_member", Args: json.RawMessage(`{"group":"g1","alias":"cx","closePane":true}`)})
				return llm.Usage{}, "tool_use", nil
			},
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
				return llm.Usage{}, "end_turn", nil
			},
		},
	}

	var confirms []string
	confirmCh := make(chan appport.BotPendingConfirm, 4)
	sess := NewSession(Options{
		Ops: ops,
		ConfigProvider: func() (config.BotConfig, string) {
			cfg := confirmBotCfg()
			cfg.Headers = map[string]string{"Authorization": "Bearer custom-hdr-token"}
			return cfg, "" // header-only auth must work!
		},
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
		OnEvent: func(ev Event) {
			if ev.Type == "bot.confirm" && ev.Confirm != nil {
				confirmCh <- *ev.Confirm
			}
		},
	})
	defer sess.Close()

	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "run checks"}); err != nil {
		t.Fatalf("Send with header-only auth failed: %v", err)
	}
	// Expect 3 confirmations: dodo_run_script, dodo_send_keys, dodo_group_remove_member(closePane=true).
	for i := 0; i < 3; i++ {
		select {
		case pc := <-confirmCh:
			confirms = append(confirms, pc.ToolName)
			allow := pc.ToolName != "dodo_group_remove_member"
			if _, err := sess.Confirm(appport.BotConfirmRequest{ConfirmID: pc.ID, Allow: allow}); err != nil {
				t.Fatalf("Confirm %s: %v", pc.ToolName, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for confirm #%d (seen=%v)", i+1, confirms)
		}
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(ops.runScripts) != 1 || ops.runScripts[0].AllowUntrustedRun {
		t.Fatalf("expected AllowUntrustedRun forced false, got %+v", ops.runScripts)
	}
	if len(ops.addedMembers) != 1 || ops.addedMembers[0].WorktreeMode != "worktree" || ops.addedMembers[0].PrivilegeMode != "" || ops.addedMembers[0].ModelOverride != "" {
		t.Fatalf("unexpected GroupAddMemberRequest (want worktreeMode='worktree', no mass-assignment): %+v", ops.addedMembers)
	}
	if len(ops.inboxSends) != 1 || ops.inboxSends[0].From != "dodo-bot" || ops.inboxSends[0].FilePath != "" {
		t.Fatalf("mass-assignment leaked into InboxSendRequest: %+v", ops.inboxSends)
	}
	if len(ops.inboxAcks) != 1 || ops.inboxAcks[0].Reader != "human" {
		t.Fatalf("expected InboxAckRequest Reader=human, got %+v", ops.inboxAcks)
	}
	if len(ops.createdTasks) != 1 || ops.createdTasks[0].Worktree != "current" {
		t.Fatalf("expected worktree 'shared' normalized to 'current', got %+v", ops.createdTasks)
	}
	if len(ops.sendKeyReqs) != 1 || ops.sendKeyReqs[0].Literal {
		t.Fatalf("expected dodo_send_keys Literal=false when omitted, got %+v", ops.sendKeyReqs)
	}
	if len(ops.removedMems) != 0 {
		t.Fatalf("expected denied dodo_group_remove_member(closePane=true) not executed, got %+v", ops.removedMems)
	}
}

func TestBotHistoryIntegrityAt22StepsThinkingAndMidToolCancel(t *testing.T) {
	ops := &fakeOps{}
	stepCount := 0
	prov := &scriptProvider{
		handlers: make([]func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error), 0, 24),
	}
	// 22 consecutive tool steps exceed maxLLMHistoryMsgs (40) within a single turn;
	// verify trimHistoryLocked never orphans RoleTool and preserves thinking blocks + signatures.
	for i := 0; i < 22; i++ {
		idx := i
		prov.handlers = append(prov.handlers, func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			stepCount++
			if len(req.Messages) == 0 || req.Messages[0].Role != llm.RoleUser {
				t.Fatalf("step %d: invalid history head role=%v len=%d", idx, req.Messages[0].Role, len(req.Messages))
			}
			if idx == 1 {
				// Verify previous assistant message preserved thinking block and tool_use signature.
				prev := req.Messages[1]
				if len(prev.Parts) < 2 || prev.Parts[0].Type != "thinking" || prev.Parts[0].Signature != "sig-think-1" {
					t.Fatalf("thinking block not preserved: %+v", prev.Parts)
				}
				if prev.Parts[1].Type != "tool_use" || prev.Parts[1].Signature != "sig-call-1" {
					t.Fatalf("tool_use signature not preserved: %+v", prev.Parts)
				}
			}
			if idx == 0 {
				emit(llm.StreamEvent{
					Kind:  llm.EventThinkingBlockDone,
					Block: &llm.ContentPart{Type: "thinking", Text: "plan", Signature: "sig-think-1"},
				})
			}
			emit(llm.StreamEvent{
				Kind:       llm.EventToolCallDone,
				ToolCallID: "tc_step",
				ToolName:   "dodo_list",
				Args:       json.RawMessage(`{}`),
				Signature:  "sig-call-1",
			})
			return llm.Usage{}, "tool_use", nil
		})
	}
	prov.handlers = append(prov.handlers, func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
		if req.Messages[0].Role != llm.RoleUser {
			t.Fatalf("final step history head corrupted: %v", req.Messages[0].Role)
		}
		emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "all 22 steps ok"})
		return llm.Usage{}, "end_turn", nil
	})

	sess := NewSession(Options{
		Ops: ops,
		ConfigProvider: func() (config.BotConfig, string) {
			cfg := testBotCfg()
			cfg.MaxSteps = 25
			return cfg, "sk-test"
		},
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
	})
	defer sess.Close()

	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "long chain"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if stepCount != 22 {
		t.Fatalf("expected 22 tool steps, got %d", stepCount)
	}

	// Now test mid-tool cancellation with 2 parallel calls: tool 1 cancels the turn,
	// and llmHistory must remain balanced (every tool_use has a matching tool_result).
	var sessRef *Session
	cancelOps := &fakeOps{
		onSendKeys: func() {
			sessRef.Cancel()
		},
	}
	cancelProv := &scriptProvider{
		handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "t_a", ToolName: "dodo_send_keys", Args: json.RawMessage(`{"target":"w1:t1:p1","text":"hi"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "t_b", ToolName: "dodo_list", Args: json.RawMessage(`{}`)})
				return llm.Usage{}, "tool_use", nil
			},
			func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				// Ensure the last assistant tool_use has a matching tool_result for both t_a and t_b.
				var gotResultIDs []string
				for _, m := range req.Messages {
					if m.Role == llm.RoleTool {
						for _, p := range m.Parts {
							gotResultIDs = append(gotResultIDs, p.ToolCallID)
						}
					}
				}
				if len(gotResultIDs) != 2 || gotResultIDs[0] != "t_a" || gotResultIDs[1] != "t_b" {
					t.Fatalf("dangling tool_use after cancel; tool_result IDs=%v", gotResultIDs)
				}
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "recovered"})
				return llm.Usage{}, "end_turn", nil
			},
		},
	}
	sessRef = NewSession(Options{
		Ops:             cancelOps,
		ConfigProvider:  func() (config.BotConfig, string) { return testBotCfg(), "sk-test" },
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return cancelProv, nil },
	})
	defer sessRef.Close()
	if _, err := sessRef.Send(t.Context(), appport.BotSendRequest{Prompt: "run two", AutoApprove: true}); err != nil {
		t.Fatal(err)
	}
	if err := sessRef.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := sessRef.Send(t.Context(), appport.BotSendRequest{Prompt: "next turn"}); err != nil {
		t.Fatal(err)
	}
	if err := sessRef.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestBotDefaultBypassModeAndSelfPaneGuard(t *testing.T) {
	ops := &fakeOps{}
	prov := &scriptProvider{
		handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				sys := req.SystemSections[0].Text
				if !strings.Contains(sys, "MODE: BYPASS") || !strings.Contains(sys, "pn_self_bot") {
					t.Fatalf("expected BYPASS and self-pane in system prompt, got:\n%s", sys)
				}
				// Safe op runs without confirm in bypass mode; self-pane kill/send must be rejected.
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "t1", ToolName: "dodo_kill_workspace", Args: json.RawMessage(`{"target":"w2"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "t2", ToolName: "dodo_send_keys", Args: json.RawMessage(`{"target":"pn_self_bot","text":"hi"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "t3", ToolName: "dodo_prompt_pane", Args: json.RawMessage(`{"target":"w1:t2:p5","prompt":"hi"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "t4", ToolName: "dodo_kill_pane", Args: json.RawMessage(`{"target":"pn_self_bot"}`)})
				return llm.Usage{}, "tool_use", nil
			},
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "guarded self pane"})
				return llm.Usage{}, "end_turn", nil
			},
		},
	}

	sess := NewSession(Options{
		Ops:             ops,
		ConfigProvider:  func() (config.BotConfig, string) { return testBotCfg(), "sk-test" },
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
	})
	defer sess.Close()
	sess.BindPane("pn_self_bot", "w1:t2:p5")

	if snap := sess.Snapshot(); snap.PermissionMode != config.BotPermBypass {
		t.Fatalf("default permission mode = %q, want bypass", snap.PermissionMode)
	}
	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "test bypass & guard"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(ops.killedWS) != 1 || ops.killedWS[0] != "w2" {
		t.Fatalf("expected bypass mode to execute kill workspace without confirm, got %v", ops.killedWS)
	}
	snap := sess.Snapshot()
	tools := snap.Messages[1].Tools
	if len(tools) != 4 || tools[0].Status != "done" {
		t.Fatalf("expected t1 done, got %+v", tools)
	}
	for i := 1; i <= 3; i++ {
		if !tools[i].IsError || !strings.Contains(tools[i].Result, "own pane") {
			t.Fatalf("tool #%d should have blocked self-pane target, got %+v", i, tools[i])
		}
	}
}

func TestBotAtomicToolsAndWaitDeltaExtraction(t *testing.T) {
	ops := &fakeOps{
		captureTexts: []string{"prompt> ", "prompt> hello\nworld\n"},
		waitResult: &WaitPaneResult{
			Matched:  false,
			TimedOut: true,
			Reason:   "timeout",
			State:    "timeout",
			TailText: "prompt> hello\nworld\n",
		},
	}
	prov := &scriptProvider{
		handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "p1", ToolName: "dodo_prompt_pane", Args: json.RawMessage(`{"target":"w1:t1:p1","prompt":"check"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "e1", ToolName: "dodo_exec_pane", Args: json.RawMessage(`{"target":"w1:t1:p1","command":"go version"}`)})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "w1", ToolName: "dodo_wait_pane", Args: json.RawMessage(`{"target":"w1:t1:p1","timeoutMs":500}`)})
				return llm.Usage{}, "tool_use", nil
			},
			func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				// Verify dodo_wait_pane included deltaText & tailText even when timedOut=true without failing tool call.
				var waitRes string
				for _, m := range req.Messages {
					if m.Role == llm.RoleTool {
						for _, part := range m.Parts {
							if part.ToolCallID == "w1" {
								if part.IsError {
									t.Fatalf("timed-out dodo_wait_pane must not fail tool: %s", part.Text)
								}
								waitRes = part.Text
							}
						}
					}
				}
				if !strings.Contains(waitRes, `"timedOut":true`) || !strings.Contains(waitRes, `"deltaText":"hello\nworld"`) {
					t.Fatalf("expected timedOut + deltaText in wait result, got %s", waitRes)
				}
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
				return llm.Usage{}, "end_turn", nil
			},
		},
	}

	sess := NewSession(Options{
		Ops:             ops,
		ConfigProvider:  func() (config.BotConfig, string) { return testBotCfg(), "sk-test" },
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
	})
	defer sess.Close()
	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "run"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(ops.promptReqs) != 1 || ops.promptReqs[0].Target != "w1:t1:p1" {
		t.Fatalf("expected 1 promptReqs, got %+v", ops.promptReqs)
	}
	if len(ops.execReqs) != 1 || ops.execReqs[0].Command != "go version" {
		t.Fatalf("expected 1 execReqs, got %+v", ops.execReqs)
	}
	if len(ops.waitReqs) != 1 || !ops.waitReqs[0].Idle || !ops.waitReqs[0].Blocked || !ops.waitReqs[0].Error {
		t.Fatalf("expected smart default flags in dodo_wait_pane, got %+v", ops.waitReqs)
	}
}

func TestBotHarnessDriverStreamingAndManagerMultiBot(t *testing.T) {
	ops := &fakeOps{
		captureTexts: []string{"› \n"},
		waitStreamFn: func(req WaitPaneRequest, onOutput func(string) bool) (WaitPaneResult, error) {
			if req.ExternalAgentReady {
				return WaitPaneResult{Matched: true, Reason: "external_agent_ready"}, nil
			}
			if onOutput != nil {
				onOutput("› <dodo_bot_context>\n</dodo_bot_context>\n> hello\n\n## Status\n- **All good**\n› \n")
			}
			return WaitPaneResult{
				Matched:  true,
				State:    "completed",
				Reason:   "idle",
				TailText: "› <dodo_bot_context>\n</dodo_bot_context>\n> hello\n\n## Status\n- **All good**\n\nReady to help.\n› \n",
			}, nil
		},
	}

	mgr := NewManager(ManagerOptions{
		Ops: ops,
		ProfilesProvider: func() ([]config.BotProfile, map[string]string, string) {
			def := profileFromLegacyBotConfig("default", testBotCfg())
			h := config.BotProfile{
				ID:             "codex-bot",
				Name:           "Codex Ops",
				Driver:         config.BotDriverHarness,
				Harness:        "codex",
				PermissionMode: config.BotPermBypass,
			}
			return []config.BotProfile{def, h}, map[string]string{"default": "sk-test"}, "default"
		},
	})
	defer mgr.Close()

	list := mgr.List()
	if len(list.Bots) != 2 || list.Bots[1].ID != "codex-bot" || list.Bots[1].Driver != "harness" {
		t.Fatalf("unexpected BotList: %+v", list)
	}

	if _, err := mgr.BindPane(appport.BotBindPaneRequest{BotID: "codex-bot", SelfPaneUID: "pn_chat_5", SelfPaneRef: "w1:t2:p5"}); err != nil {
		t.Fatalf("BindPane: %v", err)
	}
	if _, err := mgr.Send(t.Context(), appport.BotSendRequest{BotID: "codex-bot", Prompt: "hello"}); err != nil {
		t.Fatalf("Send harness: %v", err)
	}
	if err := mgr.WaitIdle(t.Context(), "codex-bot"); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	snap, err := mgr.Snapshot("codex-bot")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.BackingPaneUID != "pn_bot_pty_99" || len(snap.Messages) != 2 {
		t.Fatalf("unexpected harness snapshot: %+v", snap)
	}
	if !strings.Contains(snap.Messages[1].Text, "## Status") || !strings.Contains(snap.Messages[1].Text, "Ready to help.") {
		t.Fatalf("unexpected extracted harness reply: %q", snap.Messages[1].Text)
	}
	if len(ops.spawnReqs) != 1 || ops.spawnReqs[0].SelfPaneUID != "pn_chat_5" || ops.spawnReqs[0].PermissionMode != config.BotPermBypass {
		t.Fatalf("unexpected SpawnBotHarnessPane args: %+v", ops.spawnReqs)
	}

	// Changing permission mode closes backing PTY so next turn respawns with updated CLI flags.
	if _, err := mgr.SetMode(appport.BotSetModeRequest{BotID: "codex-bot", PermissionMode: config.BotPermReadOnly}); err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	if len(ops.closedBacking) != 1 || ops.closedBacking[0] != "pn_bot_pty_99" {
		t.Fatalf("expected backing PTY closed on mode switch, got %v", ops.closedBacking)
	}
}

type workspaceHarnessOps struct {
	*fakeOps
	active string
}

func (f *workspaceHarnessOps) ResolveBotWorkspace(spec string) (string, error) {
	if spec == "" || spec == "active" {
		return f.active, nil
	}
	return spec, nil
}

func TestBotHarnessReuseRequiresSameLaunch(t *testing.T) {
	ops := &workspaceHarnessOps{fakeOps: &fakeOps{}, active: "ws_one"}
	s := NewSession(Options{Ops: ops})
	defer s.Close()
	p := config.BotProfile{ID: "ops", Driver: "harness", Harness: "codex"}
	run := func(mode, ws, wantWS string, count int) {
		t.Helper()
		if _, _, _, err := s.ensureBackingHarnessPane(t.Context(), p, mode, ws); err != nil {
			t.Fatal(err)
		}
		if len(ops.spawnReqs) != count || len(ops.closedBacking) != count-1 {
			t.Fatalf("launches=%+v closed=%v", ops.spawnReqs, ops.closedBacking)
		}
		last := ops.spawnReqs[count-1]
		if last.Workspace != wantWS || last.PermissionMode != mode {
			t.Fatalf("wrong launch: %+v", last)
		}
	}
	run("bypass", "", "ws_one", 1)
	run("bypass", "ws_one", "ws_one", 1)
	run("read-only", "active", "ws_one", 2)
	ops.active = "ws_two"
	run("read-only", "", "ws_two", 3)
	p.Workspace = "ws_one"
	run("read-only", "", "ws_one", 4)
	run("read-only", "ws_two", "ws_two", 5)
	p.Model = "another-model"
	run("read-only", "ws_two", "ws_two", 6)
}

func TestBotSendRejectsInvalidPermission(t *testing.T) {
	ops := &fakeOps{}
	s := NewSession(Options{Ops: ops, ProfileProvider: func() (config.BotProfile, string) {
		return config.BotProfile{ID: "ops", Driver: "harness", Harness: "codex", PermissionMode: "read-only"}, ""
	}})
	defer s.Close()
	if _, err := s.Send(t.Context(), appport.BotSendRequest{Prompt: "check", PermissionMode: "read-onyl"}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("invalid mode: %v", err)
	}
	if s.Snapshot().Busy || len(ops.spawnReqs) != 0 {
		t.Fatal("invalid request started a turn")
	}
	if got := resolveTurnPermissionMode(appport.BotSendRequest{ReadOnly: true, PermissionMode: "bypass"}, "", config.BotProfile{}); got != "read-only" {
		t.Fatalf("read-only flag lost: %s", got)
	}
}

func TestBotHarnessOneTurnReadOnly(t *testing.T) {
	ops := &fakeOps{}
	s := NewSession(Options{Ops: ops, ProfileProvider: func() (config.BotProfile, string) {
		return config.BotProfile{ID: "ops", Driver: "harness", Harness: "codex", PermissionMode: "bypass"}, ""
	}})
	defer s.Close()
	for i, want := range []string{"bypass", "read-only", "bypass"} {
		req := appport.BotSendRequest{Prompt: "check", ReadOnly: i == 1}
		if _, err := s.Send(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitIdle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(ops.spawnReqs) != i+1 || ops.spawnReqs[i].PermissionMode != want || len(ops.closedBacking) != i {
			t.Fatalf("turn %d: want fresh %s launch, got %+v, closed %v", i, want, ops.spawnReqs, ops.closedBacking)
		}
	}
}

func TestBotHarnessDriverStreamCallbackHookReplyAndStartupFail(t *testing.T) {
	// 1. Verify onOutput always returns false, non-prefix TUI reflow emits throttled "streaming" + "phase:*",
	// and WaitPaneResult.HookReply takes priority over noisy screen capture.
	var evMu sync.Mutex
	var events []Event
	var callbackReturns []bool

	ops := &fakeOps{
		captureTexts: []string{"› \n", "noisy banner only"},
		waitStreamFn: func(req WaitPaneRequest, onOutput func(string) bool) (WaitPaneResult, error) {
			if req.ExternalAgentReady {
				return WaitPaneResult{Matched: true, Reason: "external_agent_ready"}, nil
			}
			if onOutput == nil {
				t.Fatal("expected non-nil onOutput callback from harness driver")
			}
			r1 := onOutput("› explain\n\nStep 1: reading config\n  Working on step 1")
			time.Sleep(170 * time.Millisecond)
			r2 := onOutput("Thinking...\nRevised step 2 after TUI reflow\n  ⠋ Running grep")
			evMu.Lock()
			callbackReturns = append(callbackReturns, r1, r2)
			evMu.Unlock()
			return WaitPaneResult{
				Matched:   true,
				State:     "completed",
				Reason:    "agent.turn_end",
				HookReply: "## Final Answer\n\nAll harness checks **passed**.",
				TailText:  "noisy tail bar\nctrl+p commands",
			}, nil
		},
	}

	s := NewSession(Options{
		Ops: ops,
		ProfileProvider: func() (config.BotProfile, string) {
			return config.BotProfile{ID: "opencode-bot", Name: "OpenCode", Driver: config.BotDriverHarness, Harness: "opencode", PermissionMode: config.BotPermBypass}, ""
		},
		OnEvent: func(ev Event) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	defer s.Close()

	if _, err := s.Send(t.Context(), appport.BotSendRequest{Prompt: "explain"}); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}

	evMu.Lock()
	rets := append([]bool(nil), callbackReturns...)
	evs := append([]Event(nil), events...)
	evMu.Unlock()
	if len(rets) != 2 || rets[0] || rets[1] {
		t.Fatalf("expected onOutput callback to always return false so WaitPaneStream waits for completion, got %v", rets)
	}

	var sawStreamUpdate, sawPhase bool
	for _, ev := range evs {
		if ev.Type == "bot.updated" && ev.Detail == "streaming" {
			sawStreamUpdate = true
		}
		if ev.Type == "bot.updated" && strings.HasPrefix(ev.Detail, "phase:") {
			sawPhase = true
		}
	}
	if !sawStreamUpdate || !sawPhase {
		t.Fatalf("expected both streaming reflow and phase:* bot.updated events, stream=%v phase=%v events=%+v", sawStreamUpdate, sawPhase, evs)
	}

	snap := s.Snapshot()
	if len(snap.Messages) != 2 || snap.Messages[1].Text != "## Final Answer\n\nAll harness checks **passed**." {
		t.Fatalf("expected WaitPaneResult.HookReply to take priority, got %+v", snap.Messages)
	}

	// 2. Verify startup Exited returns early cleanly with error.
	opsFail := &fakeOps{
		waitStreamFn: func(req WaitPaneRequest, _ func(string) bool) (WaitPaneResult, error) {
			if req.ExternalAgentReady {
				return WaitPaneResult{Matched: true, State: "exited", Reason: "exit", TailText: "binary not found"}, nil
			}
			t.Fatal("should not send prompt after startup exit")
			return WaitPaneResult{}, nil
		},
	}
	sFail := NewSession(Options{
		Ops: opsFail,
		ProfileProvider: func() (config.BotProfile, string) {
			return config.BotProfile{ID: "fail-bot", Driver: config.BotDriverHarness, Harness: "codex", PermissionMode: config.BotPermBypass}, ""
		},
	})
	defer sFail.Close()

	if _, err := sFail.Send(t.Context(), appport.BotSendRequest{Prompt: "hello"}); err != nil {
		t.Fatal(err)
	}
	_ = sFail.WaitIdle(t.Context())
	failSnap := sFail.Snapshot()
	if !strings.Contains(failSnap.LastError, "backing harness exited") || len(opsFail.sendKeyReqs) != 0 {
		t.Fatalf("expected startup exit error before sending prompt, lastErr=%q len(sendKeys)=%d", failSnap.LastError, len(opsFail.sendKeyReqs))
	}

	// 3. Verify empty extracted output produces explicit /terminal guidance instead of blank message.
	opsEmpty := &fakeOps{
		captureTexts: []string{"› \n", "› \n"},
		waitStreamFn: func(req WaitPaneRequest, _ func(string) bool) (WaitPaneResult, error) {
			if req.ExternalAgentReady {
				return WaitPaneResult{Matched: true, Reason: "external_agent_ready"}, nil
			}
			return WaitPaneResult{Matched: true, State: "completed", Reason: "idle", TailText: "› \n"}, nil
		},
	}
	sEmpty := NewSession(Options{
		Ops: opsEmpty,
		ProfileProvider: func() (config.BotProfile, string) {
			return config.BotProfile{ID: "empty-bot", Driver: config.BotDriverHarness, Harness: "codex", PermissionMode: config.BotPermBypass}, ""
		},
	})
	defer sEmpty.Close()
	if _, err := sEmpty.Send(t.Context(), appport.BotSendRequest{Prompt: "ping"}); err != nil {
		t.Fatal(err)
	}
	if err := sEmpty.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	emptySnap := sEmpty.Snapshot()
	if len(emptySnap.Messages) != 2 || !strings.Contains(emptySnap.Messages[1].Text, "No reply text captured") || !strings.Contains(emptySnap.Messages[1].Text, "/terminal") {
		t.Fatalf("expected non-empty fallback guidance on blank harness output, got %+v", emptySnap.Messages)
	}
}

type dynamicWorkbenchOps struct {
	*fakeOps
	mu    sync.Mutex
	snaps []appport.WorkspaceSnapshot
	idx   int
}

func (d *dynamicWorkbenchOps) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.snaps) == 0 {
		return d.fakeOps.ListWorkspaces(context.Background())
	}
	i := d.idx
	if i >= len(d.snaps) {
		i = len(d.snaps) - 1
	}
	d.idx++
	return d.snaps[i], nil
}

func TestBotPromptCachePrefixStabilityAndWorkbenchContext(t *testing.T) {
	snap1 := appport.WorkspaceSnapshot{
		ActiveWorkspaceID: 1,
		Workspaces:        []appport.WorkspaceInfo{{ID: 1, Ref: "w1", Title: "main", Root: "/repo", Branch: "main", Active: true}},
		Panes:             []appport.PaneInfo{{WorkspaceID: 1, PaneID: 1, Ref: "w1:t1:p1", UID: "pn_1", Kind: "terminal", Title: "zsh", Focused: true, State: "idle"}},
	}
	snap2 := appport.WorkspaceSnapshot{
		ActiveWorkspaceID: 1,
		Workspaces:        []appport.WorkspaceInfo{{ID: 1, Ref: "w1", Title: "main", Root: "/repo", Branch: "main", Active: true}},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, PaneID: 1, Ref: "w1:t1:p1", UID: "pn_1", Kind: "terminal", Title: "zsh", Focused: false, State: "running"},
			{WorkspaceID: 1, PaneID: 2, Ref: "w1:t1:p2", UID: "pn_2", Kind: "terminal", Title: "codex", Focused: true, State: "idle", ExternalAgent: "codex", ExternalState: "idle"},
		},
	}
	ops := &dynamicWorkbenchOps{
		fakeOps: &fakeOps{},
		snaps:   []appport.WorkspaceSnapshot{snap1, snap2, snap2, snap2},
	}
	prov := &scriptProvider{
		handlers: []func(context.Context, llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 1"})
				return llm.Usage{InputTokens: 200, CacheWriteTokens: 800, OutputTokens: 20}, "end_turn", nil
			},
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 2"})
				return llm.Usage{InputTokens: 50, CacheReadTokens: 900, CacheWriteTokens: 100, OutputTokens: 30}, "end_turn", nil
			},
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 3"})
				return llm.Usage{InputTokens: 20, CacheReadTokens: 1050, OutputTokens: 10}, "end_turn", nil
			},
			func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 4"})
				return llm.Usage{InputTokens: 100, CacheReadTokens: 800, OutputTokens: 15}, "end_turn", nil
			},
		},
	}
	sess := NewSession(Options{
		Ops: ops,
		ConfigProvider: func() (config.BotConfig, string) {
			cfg := testBotCfg()
			cfg.PromptCacheTTL = "1h"
			cfg.MessageCacheTTL = "1h"
			return cfg, "sk-test"
		},
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
	})
	defer sess.Close()

	for _, prompt := range []string{"first", "second", "third"} {
		if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: prompt}); err != nil {
			t.Fatal(err)
		}
		if err := sess.WaitIdle(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	prov.mu.Lock()
	reqs := append([]llm.StreamRequest(nil), prov.reqs...)
	prov.mu.Unlock()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 requests, got %d", len(reqs))
	}
	if reqs[0].SystemSections[0].Text != reqs[1].SystemSections[0].Text || reqs[1].SystemSections[0].Text != reqs[2].SystemSections[0].Text {
		t.Fatalf("system prompt mutated across workbench changes:\nreq0=%s\nreq1=%s", reqs[0].SystemSections[0].Text, reqs[1].SystemSections[0].Text)
	}
	if strings.Contains(reqs[0].SystemSections[0].Text, "dodo_workbench_context") || strings.Contains(reqs[0].SystemSections[0].Text, "state=idle") {
		t.Fatalf("dynamic workbench context leaked into system prompt:\n%s", reqs[0].SystemSections[0].Text)
	}
	if reqs[0].SessionAffinity == "" || reqs[0].SessionAffinity != reqs[1].SessionAffinity || reqs[1].SessionAffinity != reqs[2].SessionAffinity {
		t.Fatalf("expected stable non-empty SessionAffinity across turns: %q / %q / %q", reqs[0].SessionAffinity, reqs[1].SessionAffinity, reqs[2].SessionAffinity)
	}
	if reqs[0].CacheTTL != "1h" || reqs[0].MessageCacheTTL != "1h" {
		t.Fatalf("expected cache TTLs forwarded, got CacheTTL=%q MessageCacheTTL=%q", reqs[0].CacheTTL, reqs[0].MessageCacheTTL)
	}

	// Turn 1 user message carried snap1 and remained unchanged in Turn 2.
	if len(reqs[0].Messages[0].Parts) != 2 || !strings.Contains(reqs[0].Messages[0].Parts[0].Text, "<dodo_workbench_context>") || !strings.Contains(reqs[0].Messages[0].Parts[0].Text, "state=idle") {
		t.Fatalf("Turn 1 user message missing snap1 workbench context: %+v", reqs[0].Messages[0].Parts)
	}
	if reqs[1].Messages[0].Parts[0].Text != reqs[0].Messages[0].Parts[0].Text {
		t.Fatal("Turn 1 user message mutated on Turn 2")
	}
	// Turn 2 user message carried updated snap2; Turn 3 with unchanged snap2 omitted duplicate context.
	if len(reqs[1].Messages[2].Parts) != 2 || !strings.Contains(reqs[1].Messages[2].Parts[0].Text, "state=running") || !strings.Contains(reqs[1].Messages[2].Parts[0].Text, "w1:t1:p2") {
		t.Fatalf("Turn 2 user message missing updated snap2 context: %+v", reqs[1].Messages[2].Parts)
	}
	if len(reqs[2].Messages[4].Parts) != 1 || reqs[2].Messages[4].Parts[0].Text != "third" {
		t.Fatalf("expected Turn 3 unchanged workbench context deduplicated, got %+v", reqs[2].Messages[4].Parts)
	}

	snap := sess.Snapshot()
	if snap.Usage == nil || snap.Usage.Requests != 3 || snap.Usage.TotalPromptTokens() != 3120 ||
		snap.Usage.CacheReadTokens != 1950 || snap.Usage.CacheWriteTokens != 900 || snap.Usage.OutputTokens != 60 ||
		snap.Usage.LastCacheReadTokens != 1050 {
		t.Fatalf("unexpected aggregated BotUsage: %+v", snap.Usage)
	}

	// Clear resets usage, rotates SessionAffinity, and resets workbench dedup cache.
	cleared, err := sess.Clear(t.Context())
	if err != nil || cleared.Snapshot == nil || cleared.Snapshot.Usage != nil {
		t.Fatalf("expected Clear to reset Usage, got %+v err=%v", cleared, err)
	}
	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "fourth"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	prov.mu.Lock()
	req3 := prov.reqs[3]
	prov.mu.Unlock()
	if req3.SessionAffinity == "" || req3.SessionAffinity == reqs[0].SessionAffinity {
		t.Fatalf("expected Clear to rotate SessionAffinity: old=%q new=%q", reqs[0].SessionAffinity, req3.SessionAffinity)
	}
	if len(req3.Messages) != 1 || len(req3.Messages[0].Parts) != 2 || !strings.Contains(req3.Messages[0].Parts[0].Text, "<dodo_workbench_context>") {
		t.Fatalf("expected Turn 4 after Clear to re-inject workbench context, got %+v", req3.Messages)
	}
}

func TestBotHysteresisHistoryTrimming(t *testing.T) {
	ops := &fakeOps{}
	prov := &scriptProvider{}
	// Turns 1..40: plain replies (80 messages total == maxLLMHistoryMsgs, no trim).
	for i := 0; i < 40; i++ {
		prov.handlers = append(prov.handlers, func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
			return llm.Usage{}, "end_turn", nil
		})
	}
	// Turn 41 triggers batch trim down to <= targetLLMHistoryMsgs (48), then performs 5 tool steps without re-trimming.
	var turn41HeadMsgText string
	for step := 0; step < 5; step++ {
		idx := step
		prov.handlers = append(prov.handlers, func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			if len(req.Messages) == 0 || req.Messages[0].Role != llm.RoleUser {
				t.Fatalf("turn 41 step %d invalid head: %+v", idx, req.Messages)
			}
			headText := req.Messages[0].Parts[len(req.Messages[0].Parts)-1].Text
			if idx == 0 {
				if len(req.Messages) > targetLLMHistoryMsgs {
					t.Fatalf("expected turn 41 trimmed to <= %d msgs, got %d", targetLLMHistoryMsgs, len(req.Messages))
				}
				lastMsg := req.Messages[len(req.Messages)-1]
				if len(lastMsg.Parts) < 2 || !strings.Contains(lastMsg.Parts[0].Text, "<dodo_workbench_context>") {
					t.Fatalf("expected trimmed turn 41 to re-inject workbench context, got %+v", lastMsg.Parts)
				}
				turn41HeadMsgText = headText
			} else if headText != turn41HeadMsgText {
				t.Fatalf("prefix head shifted mid-turn at step %d: want %q, got %q", idx, turn41HeadMsgText, headText)
			}
			emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "tc_h", ToolName: "dodo_list", Args: json.RawMessage(`{}`)})
			return llm.Usage{}, "tool_use", nil
		})
	}
	prov.handlers = append(prov.handlers, func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
		emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
		return llm.Usage{}, "end_turn", nil
	})

	sess := NewSession(Options{
		Ops:             ops,
		ConfigProvider:  func() (config.BotConfig, string) { return testBotCfg(), "sk-test" },
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
	})
	defer sess.Close()

	for i := 0; i < 40; i++ {
		if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "msg-" + string(rune('a'+i%26)) + string(rune('0'+i/26))}); err != nil {
			t.Fatal(err)
		}
		if err := sess.WaitIdle(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	prov.mu.Lock()
	turn40MsgCount := len(prov.reqs[39].Messages)
	prov.mu.Unlock()
	if turn40MsgCount != 79 {
		t.Fatalf("expected 79 messages at turn 40 before trimming, got %d", turn40MsgCount)
	}

	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "turn 41"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestBotMidTurnHardCapHistoryTrimming(t *testing.T) {
	ops := &fakeOps{}
	prov := &scriptProvider{}
	// 37 plain turns => 74 msgs (< maxLLMHistoryMsgs 80).
	for i := 0; i < 37; i++ {
		prov.handlers = append(prov.handlers, func(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
			return llm.Usage{}, "end_turn", nil
		})
	}
	// Turn 38 runs 25 tool steps (+50 msgs), crossing maxLLMHistoryHardMsgs (120) mid-turn.
	var stepLens []int
	for step := 0; step < 25; step++ {
		idx := step
		prov.handlers = append(prov.handlers, func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			stepLens = append(stepLens, len(req.Messages))
			if len(req.Messages) == 0 || req.Messages[0].Role != llm.RoleUser {
				t.Fatalf("step %d: expected RoleUser head, got %+v", idx, req.Messages)
			}
			for mIdx, m := range req.Messages {
				if m.Role == llm.RoleTool && (mIdx == 0 || req.Messages[mIdx-1].Role != llm.RoleAssistant) {
					t.Fatalf("step %d: orphaned RoleTool at index %d", idx, mIdx)
				}
			}
			emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "tc_hard", ToolName: "dodo_list", Args: json.RawMessage(`{}`)})
			return llm.Usage{}, "tool_use", nil
		})
	}
	prov.handlers = append(prov.handlers, func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
		stepLens = append(stepLens, len(req.Messages))
		if len(req.Messages) == 0 || req.Messages[0].Role != llm.RoleUser {
			t.Fatalf("final step invalid head: %+v", req.Messages)
		}
		headLast := req.Messages[0].Parts[len(req.Messages[0].Parts)-1].Text
		if headLast != "turn-38" {
			t.Fatalf("expected hard-cap mid-turn trim to keep turn-38 at index 0, got %q", headLast)
		}
		emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
		return llm.Usage{}, "end_turn", nil
	})
	// Turn 39 must re-inject <dodo_workbench_context> because mid-turn hard trim cleared lastWorkbenchContext.
	prov.handlers = append(prov.handlers, func(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
		last := req.Messages[len(req.Messages)-1]
		if len(last.Parts) < 2 || !strings.Contains(last.Parts[0].Text, "<dodo_workbench_context>") {
			t.Fatalf("expected Turn 39 after hard-cap trim to re-inject workbench context, got %+v", last.Parts)
		}
		emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "t39"})
		return llm.Usage{}, "end_turn", nil
	})

	sess := NewSession(Options{
		Ops: ops,
		ConfigProvider: func() (config.BotConfig, string) {
			cfg := testBotCfg()
			cfg.MaxSteps = 30
			return cfg, "sk-test"
		},
		ProviderFactory: func(config.BotConfig, string) (llm.Provider, error) { return prov, nil },
	})
	defer sess.Close()

	for i := 0; i < 37; i++ {
		if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "old"}); err != nil {
			t.Fatal(err)
		}
		if err := sess.WaitIdle(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "turn-38"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Step 22 saw 119 msgs, appended 2 -> 121 > 120 -> trimmed 74 old msgs down to 47 at step 23.
	if len(stepLens) != 26 || stepLens[22] != 119 || stepLens[23] != 47 {
		t.Fatalf("expected hard-cap trim from 119+2 -> 47 between steps 22 and 23, got %v", stepLens)
	}
	if _, err := sess.Send(t.Context(), appport.BotSendRequest{Prompt: "turn-39"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
}
