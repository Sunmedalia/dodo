package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/tools"
	"dodo/internal/workspace"
)

func TestNativeReviewRejectLegacyText(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []string
	}{
		{"edit", []string{`{"file_path":"legacy.txt","old_string":"原始","new_string":"修改"}`}},
		{"encoding only", []string{`{"file_path":"legacy.txt","content":"原始\n文本\n","encoding":"utf8","newline":"lf"}`}},
		{"conversion then edit", []string{`{"file_path":"legacy.txt","content":"修改\n文本\n","encoding":"utf8","newline":"lf"}`, `{"file_path":"legacy.txt","old_string":"修改","new_string":"再次修改"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "legacy.txt")
			f := workspace.TextFormat{Encoding: "gbk", Newline: "crlf"}
			before, err := f.Encode("", "原始\n文本\n")
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			local := agent.NewLocalHostEnv(root, false, true)
			rc := NewReviewController(root, local.Backend(), nil)
			host := &nativeHostBridge{LocalHostEnv: local, ctrl: &AgentController{review: rc}}
			ec := &tools.ExecContext{Host: host, Mode: "auto", Reads: tools.NewReadTracker(), BypassPermissions: true}
			if out := (tools.ReadTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"legacy.txt","encoding":"gbk"}`)); out.IsError {
				t.Fatal(out.Text)
			}
			for _, step := range tc.steps {
				var tool tools.Tool = tools.EditTool{}
				if strings.Contains(step, `"content"`) {
					tool = tools.WriteTool{}
				}
				if out := tool.Execute(t.Context(), ec, []byte(step)); out.IsError {
					t.Fatal(out.Text)
				}
			}
			if rc.Summary().PendingFiles != 1 {
				t.Fatal("missing pending change")
			}
			if err = rc.RejectFileByPath(path, 0); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, before) {
				t.Fatalf("reject: %x %v", got, err)
			}
			if rc.Summary().PendingFiles != 0 {
				t.Fatal("rejection left pending change")
			}
			if w := rc.readWorking(path); w.err != nil || w.text != "原始\n文本\n" {
				t.Fatalf("encoding after rejection: %+v", w)
			}
		})
	}
}
