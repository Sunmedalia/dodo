package external_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	externalbackend "dodo/internal/agentbackend/external"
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
		want := externalbackend.ExternalCLICapabilities(id)
		if !reflect.DeepEqual(caps, want) {
			t.Fatalf("%s capabilities mismatch: got %+v want %+v", id, caps, want)
		}
		if caps.Kind != "external_cli" || !caps.SupportsStreamingEvents {
			t.Fatalf("%s unexpected capabilities: %+v", id, caps)
		}

		resolver := stubToolResolver{bins: map[string]string{}}
		cands := config.HarnessBinaries(id)
		if len(cands) == 0 {
			cands = []string{id}
		}
		for _, cand := range cands {
			resolver.bins[cand] = filepath.Join(binDir, cand)
		}
		spec, err := b.ResolveLaunch(context.Background(), resolver, "fix bug", "m-fast", "high", []string{"--extra"})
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

		sess := b.NewSession("ext-sess-1", nil)
		if sess.SessionID() != "ext-sess-1" {
			t.Fatalf("%s session ID mismatch: %q", id, sess.SessionID())
		}
		if err := sess.Send("hello"); err == nil {
			t.Fatalf("%s expected Send without attached PTY to return error", id)
		}
		sess.Close()
	}
}
