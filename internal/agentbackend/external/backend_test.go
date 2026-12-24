package external_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	externalbackend "dodo/internal/agentbackend/external"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

type stubToolResolver struct {
	bins map[string]string
}

func (r stubToolResolver) ResolveCommand(command string) (string, error) {
	if p, ok := r.bins[command]; ok {
		return p, nil
	}
	return "", errors.New("not found: " + command)
}

func TestExternalBackendsCapabilitiesLaunchAndSessionContract(t *testing.T) {
	binDir := t.TempDir()
	backends := externalbackend.DefaultBackends()
	for _, id := range externalbackend.KnownExternalCLIs {
		b, ok := backends[id]
		if !ok || b == nil {
			t.Fatalf("missing default external backend for %q", id)
		}
		caps := b.Capabilities()
		want := agentport.ExternalCLICapabilities(id)
		if !reflect.DeepEqual(caps, want) {
			t.Fatalf("%s capabilities mismatch: got %+v want %+v", id, caps, want)
		}
		if caps.Kind != "external_cli" || caps.SupportsRewind || caps.SupportsCompact || caps.SupportsGoal || caps.SupportsLoop {
			t.Fatalf("%s must honestly report unsupported native-only capabilities: %+v", id, caps)
		}
		if !caps.SupportsStreamingEvents {
			t.Fatalf("%s missing SupportsStreamingEvents: %+v", id, caps)
		}

		// Verify ResolveLaunch uses ToolResolverPort and builds CLI-specific flags.
		lb, ok := b.(agentport.ExternalLaunchBackend)
		if !ok {
			t.Fatalf("%s must implement ExternalLaunchBackend", id)
		}
		resolver := stubToolResolver{bins: map[string]string{}}
		cands := config.HarnessBinaries(id)
		if len(cands) == 0 {
			cands = []string{id}
		}
		for _, cand := range cands {
			resolver.bins[cand] = filepath.Join(binDir, cand)
		}
		spec, err := lb.ResolveLaunch(context.Background(), resolver, "fix bug", "m-fast", "high", []string{"--extra"})
		if err != nil {
			t.Fatalf("%s ResolveLaunch: %v", id, err)
		}
		if !filepath.IsAbs(spec.Binary) {
			t.Fatalf("%s expected absolute binary path, got %q", id, spec.Binary)
		}
		joined := strings.Join(spec.Args, " ")
		if !strings.Contains(joined, "--extra") || !strings.Contains(joined, "fix bug") {
			t.Fatalf("%s unexpected launch args: %v", id, spec.Args)
		}
		if id == "gemini" && !strings.Contains(joined, "-i fix bug") {
			t.Fatalf("gemini expected -i prompt flag, got %v", spec.Args)
		}
		if id == "codex" && !strings.Contains(joined, `model_reasoning_effort="high"`) {
			t.Fatalf("codex expected TOML-quoted reasoning effort override, got %v", spec.Args)
		}
		if id == "pi" && !strings.Contains(joined, "--thinking high") {
			t.Fatalf("pi expected --thinking flag, got %v", spec.Args)
		}
		if id == "claude" && !strings.Contains(joined, "--effort high") {
			t.Fatalf("claude expected --effort flag, got %v", spec.Args)
		}
		if id == "agy" && (!strings.Contains(joined, "--model m-fast") || !strings.Contains(joined, "--effort high")) {
			t.Fatalf("agy expected --model and --effort flags, got %v", spec.Args)
		}
		if id == "kimi" && strings.Contains(joined, "--no-thinking") {
			t.Fatalf("kimi must not emit --no-thinking for effort=high, got %v", spec.Args)
		}

		// Verify OpenSession + hook status translation + honest errors on unsupported rewind/compact.
		var events []agentport.Event
		sess, err := b.OpenSession(context.Background(), agentport.SessionRequest{
			SessionID: "ext-sess-1",
			Callbacks: agentport.Callbacks{
				OnEvent: func(ev agentport.Event) { events = append(events, ev) },
			},
		})
		if err != nil {
			t.Fatalf("%s OpenSession: %v", id, err)
		}
		if sess.SessionID() != "ext-sess-1" {
			t.Fatalf("%s session ID mismatch: %q", id, sess.SessionID())
		}
		if _, err := sess.Rewind(context.Background(), ""); err == nil {
			t.Fatalf("%s expected Rewind to fail honestly", id)
		}
		if _, err := sess.Compact(context.Background(), ""); err == nil {
			t.Fatalf("%s expected Compact to fail honestly", id)
		}
		if err := sess.Send(context.Background(), "hello", nil); err == nil {
			t.Fatalf("%s expected Send without attached PTY to return error", id)
		}
		es := sess.(*externalbackend.ExternalSession)
		es.HandleHookStatus("working", "Bash", "running tests")
		es.HandleHookStatus("done", "", "finished")
		if len(events) != 2 || events[0].Kind != "turn_start" || events[1].Kind != "turn_done" {
			t.Fatalf("%s unexpected translated hook events: %+v", id, events)
		}
		sess.Close()
	}
}
