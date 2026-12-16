package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestVerificationCompoundAndPipedCommands(t *testing.T) {
	t.Run("compound_and_piped_pass", func(t *testing.T) {
		for _, tc := range []struct {
			cmd     string
			cwd     string
			remote  bool
			wantDir string
		}{
			{cmd: "go build ./... && go test ./...", cwd: "/repo", wantDir: "/repo"},
			{cmd: "go test ./... 2>&1 | tail -n 50", cwd: "/repo", wantDir: "/repo"},
			{cmd: "set -o pipefail; go test ./... 2>&1 | tail -n 20", cwd: "/repo", wantDir: "/repo"},
			{cmd: "cd web && npm run build && npm test 2>&1 | head -n 40", cwd: "/repo", remote: true, wantDir: "/repo/web"},
		} {
			v := verification{remote: tc.remote}
			v.changed([]tools.FileDiff{{Path: "/repo/main.go"}})
			v.observe(tools.ToolOutput{
				Text:     "ok\tmodule/pkg\t0.1s\n",
				Metadata: map[string]any{"executedCommand": tc.cmd, "cwd": tc.cwd, "exitCode": 0},
			})
			if v.result != "passed" {
				t.Fatalf("%q: expected passed, got %q", tc.cmd, v.result)
			}
			if len(v.checks) != 1 || v.checks[0].Directory != tc.wantDir {
				t.Fatalf("%q: expected dir %q, got %+v", tc.cmd, tc.wantDir, v.checks)
			}
		}
	})

	t.Run("piped_failure_markers_caught_without_pipefail", func(t *testing.T) {
		v := verification{}
		v.changed([]tools.FileDiff{{Path: "/repo/main.go"}})
		v.observe(tools.ToolOutput{
			Text:     "--- FAIL: TestBroken (0.01s)\nFAIL\tmodule/pkg\t0.02s\n",
			Metadata: map[string]any{"executedCommand": "go test ./... 2>&1 | tail -n 20", "cwd": "/repo", "exitCode": 0},
		})
		if v.result != "failed" {
			t.Fatalf("expected piped FAIL output without pipefail to record failure, got %q", v.result)
		}
	})

	t.Run("failure_masking_and_arbitrary_chains_rejected", func(t *testing.T) {
		for _, cmd := range []string{
			"go test ./... || true",
			"go test ./...; true",
			"go test ./... && rm -rf tmp",
			"go test ./... | sh",
			"go test $(echo ./...) ",
		} {
			v := verification{}
			v.changed([]tools.FileDiff{{Path: "/repo/main.go"}})
			v.observe(tools.ToolOutput{
				Metadata: map[string]any{"executedCommand": cmd, "cwd": "/repo", "exitCode": 0},
			})
			if v.result != "" {
				t.Fatalf("%q should not be counted as passed, got %q", cmd, v.result)
			}
		}
	})
}

func TestVerificationSkipsDocsOnlyEdits(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var verEvents []Event
	p := &funcProvider{fn: func(i int, _ llm.StreamRequest) (string, []llm.ContentPart) {
		switch i {
		case 0:
			return "", []llm.ContentPart{toolCall("r1", "Read", `{"file_path":"README.md"}`)}
		case 1:
			return "", []llm.ContentPart{toolCall("e1", "Edit", `{"file_path":"README.md","old_string":"# Old","new_string":"# New"}`)}
		case 2:
			return "updated readme", nil
		default:
			t.Fatalf("unexpected extra verification reminder LLM turn %d for docs-only edit", i)
			return "", nil
		}
	}}
	s, err := NewSession(Options{
		Interactive:   true,
		Provider:      p,
		ProviderID:    "mock",
		Model:         "demo",
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		Host:          agent.NewLocalHostEnv(root, false, true),
		Config:        config.DefaultNativeAgentConfig(),
		OnEvent: func(e Event) {
			if e.Kind == EventVerification {
				verEvents = append(verEvents, e)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Prompt(context.Background(), "update docs", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(p.reqs()) != 3 {
		t.Fatalf("expected exactly 3 LLM turns without verification nudge, got %d", len(p.reqs()))
	}
	if len(verEvents) != 0 {
		t.Fatalf("expected no unverified warning event for docs-only edit, got %+v", verEvents)
	}
}

func TestMicroCompactPrunesToolResultImages(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "inspect"}}},
		{Role: llm.RoleTool, Parts: []llm.ContentPart{{
			Type:       "tool_result",
			ToolCallID: "c1",
			ToolName:   "Read",
			Text:       "Image shot.png (image/png, 10x10, 120 bytes)",
			Images:     []llm.ContentPart{{Type: "image", MimeType: "image/png", Data: "AAAA"}},
		}}},
	}
	pruned, count := MicroCompactUpTo(msgs, 2)
	if count != 1 {
		t.Fatalf("expected 1 compacted part, got %d", count)
	}
	got := pruned[1].Parts[0]
	if len(got.Images) != 0 || !strings.Contains(got.Text, "pruned 1 attached image") {
		t.Fatalf("expected image pruned with notice, got images=%d text=%q", len(got.Images), got.Text)
	}
	if len(msgs[1].Parts[0].Images) != 1 {
		t.Fatal("MicroCompactUpTo mutated original message slice")
	}
}

func TestToolImagesOmittedFromSessionAndCompactionTail(t *testing.T) {
	store, err := OpenSessionStore(t.TempDir(), "ws", "test")
	if err != nil {
		t.Fatal(err)
	}
	const payload = "QUJDREVGRw=="
	msg := llm.Message{Role: llm.RoleTool, Parts: []llm.ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "Image sample.png", Images: []llm.ContentPart{{Type: "image", Data: payload}}}}}
	for _, node := range []SessionNode{{Kind: NodeMessage, Message: &msg}, {Kind: NodeCompaction, PreservedTail: []llm.Message{msg}}} {
		if _, err := store.Append(node); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), payload) || strings.Count(string(data), "Image sample.png") != 2 {
		t.Errorf("unexpected session contents: %s", data)
	}
	if len(msg.Parts[0].Images) != 1 || msg.Parts[0].Images[0].Data != payload {
		t.Error("live tool image was modified")
	}
}
