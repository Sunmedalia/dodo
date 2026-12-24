package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
)

type scriptStep struct {
	Text       string           `json:"text,omitempty"`
	ToolCalls  []scriptToolCall `json:"toolCalls,omitempty"`
	StopReason string           `json:"stopReason,omitempty"`
	DelayMs    int              `json:"delayMs,omitempty"`
	WaitCancel bool             `json:"waitCancel,omitempty"`
}

type scriptToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type scriptedFileProvider struct {
	mu      sync.Mutex
	steps   []scriptStep
	idx     int
	callSeq atomic.Uint64
}

func loadScriptedFileProvider(path string) (*scriptedFileProvider, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read mock script: %w", err)
	}
	var steps []scriptStep
	if err := json.Unmarshal(data, &steps); err != nil {
		return nil, fmt.Errorf("parse mock script: %w", err)
	}
	return &scriptedFileProvider{steps: steps}, nil
}

func (p *scriptedFileProvider) ID() string   { return "mock" }
func (p *scriptedFileProvider) Kind() string { return "mock" }
func (p *scriptedFileProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}

func (p *scriptedFileProvider) Stream(ctx context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	var step scriptStep
	if p.idx < len(p.steps) {
		step = p.steps[p.idx]
		p.idx++
	} else {
		step = scriptStep{Text: "completed", StopReason: acp.StopReasonEndTurn}
	}
	p.mu.Unlock()

	if step.DelayMs > 0 {
		select {
		case <-time.After(time.Duration(step.DelayMs) * time.Millisecond):
		case <-ctx.Done():
			return llm.Usage{}, acp.StopReasonCancelled, ctx.Err()
		}
	}
	if step.WaitCancel {
		<-ctx.Done()
		return llm.Usage{}, acp.StopReasonCancelled, ctx.Err()
	}
	if step.Text != "" {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: step.Text})
	}
	for _, tc := range step.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("mock-call-%d", p.callSeq.Add(1))
		}
		args := tc.Args
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		onEvent(llm.StreamEvent{
			Kind:       llm.EventToolCallDone,
			ToolCallID: id,
			ToolName:   tc.Name,
			Args:       args,
		})
	}
	stop := step.StopReason
	if stop == "" {
		if len(step.ToolCalls) > 0 {
			stop = "tool_use"
		} else {
			stop = acp.StopReasonEndTurn
		}
	}
	usage := llm.Usage{InputTokens: 10, OutputTokens: 5}
	onEvent(llm.StreamEvent{Kind: llm.EventDone, StopReason: stop, Usage: &usage})
	return usage, stop, nil
}
