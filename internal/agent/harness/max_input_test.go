package harness

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

func TestEffectiveBudgetsRespectsMaxInputTokens(t *testing.T) {
	// GPT-5.4: 1.05M context window, 922k max input, 128k max output.
	// Output cap is 65536, leaving 984464, which must be clamped down to 922000.
	in, out := effectiveBudgets(llm.ModelInfo{
		ContextWindow:   1050000,
		MaxInputTokens:  922000,
		MaxOutputTokens: 128000,
	})
	if out != 65536 {
		t.Fatalf("out = %d, want 65536", out)
	}
	if in != 922000 {
		t.Fatalf("in = %d, want 922000", in)
	}

	// Explicit smaller MaxInputTokens clamps usable input budget.
	in2, out2 := effectiveBudgets(llm.ModelInfo{
		ContextWindow:   200000,
		MaxInputTokens:  120000,
		MaxOutputTokens: 32768,
	})
	if out2 != 32768 || in2 != 120000 {
		t.Fatalf("got (in=%d, out=%d), want (120000, 32768)", in2, out2)
	}

	// When MaxInputTokens == ContextWindow, win - maxOutput remains tighter.
	in3, out3 := effectiveBudgets(llm.ModelInfo{
		ContextWindow:   200000,
		MaxInputTokens:  200000,
		MaxOutputTokens: 64000,
	})
	if out3 != 32768 || in3 != 167232 {
		t.Fatalf("got (in=%d, out=%d), want (167232, 32768)", in3, out3)
	}
}

func TestParseContextTokenArgSupports10M(t *testing.T) {
	got, err := parseContextTokenArg("2.097m")
	if err != nil || got != 2097000 {
		t.Fatalf("parseContextTokenArg(2.097m) = (%d, %v), want (2097000, nil)", got, err)
	}
	got10m, err := parseContextTokenArg("10m")
	if err != nil || got10m != config.MaxContextWindowTokens {
		t.Fatalf("parseContextTokenArg(10m) = (%d, %v), want (%d, nil)", got10m, err, config.MaxContextWindowTokens)
	}
	if _, err := parseContextTokenArg("11m"); err == nil {
		t.Fatal("expected error for 11m > MaxContextWindowTokens")
	}
}

func TestSlashContextInputAndUpdateRuntimeConfigMaxInput(t *testing.T) {
	dir := t.TempDir()
	var events []Event
	sess, err := NewSession(Options{
		Host:          agent.NewLocalHostEnv(dir, false, true),
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ScratchDir:    t.TempDir(),
		ProviderID:    "openai",
		Model:         "gpt-5.4",
		Config: config.NativeAgentConfig{
			ContextWindow:  500000,
			MaxInputTokens: 300000,
		},
		OnEvent: func(ev Event) { events = append(events, ev) },
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	if sess.modelInfo.ContextWindow != 500000 || sess.modelInfo.MaxInputTokens != 300000 {
		t.Fatalf("initial modelInfo = %+v, want ctx=500000 maxIn=300000", sess.modelInfo)
	}

	// /context input 200k updates session max input cap.
	handled, _, _, err := sess.handleSlashCommand(context.Background(), "/context input 200k")
	if err != nil || !handled {
		t.Fatalf("/context input 200k = (%v, %v)", handled, err)
	}
	if sess.modelInfo.MaxInputTokens != 200000 {
		t.Fatalf("after /context input 200k: MaxInputTokens = %d, want 200000", sess.modelInfo.MaxInputTokens)
	}

	if err := sess.SetMaxInputTokens(600000); err == nil || sess.modelInfo.ContextWindow != 500000 || sess.modelInfo.MaxInputTokens != 200000 {
		t.Fatalf("oversized input altered window: %+v, err=%v", sess.modelInfo, err)
	}
	// /context displays max input line.
	events = nil
	handled, _, _, err = sess.handleSlashCommand(context.Background(), "/context")
	if err != nil || !handled {
		t.Fatalf("/context = (%v, %v)", handled, err)
	}
	var out strings.Builder
	for _, ev := range events {
		out.WriteString(ev.Text)
	}
	if !strings.Contains(out.String(), "max input: 200.0k") {
		t.Fatalf("/context output missing max input: %q", out.String())
	}

	// UpdateRuntimeConfig hot-reloads MaxInputTokens.
	sess.UpdateRuntimeConfig(config.NativeAgentConfig{
		ContextWindow:  400000,
		MaxInputTokens: 250000,
	}, config.LLMProviderConfig{})
	if sess.modelInfo.ContextWindow != 400000 || sess.modelInfo.MaxInputTokens != 250000 {
		t.Fatalf("after UpdateRuntimeConfig: modelInfo = %+v", sess.modelInfo)
	}
}
