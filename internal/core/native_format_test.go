package core

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/tools"
	"dodo/internal/workspace"
)

func TestNativeReviewRejectLegacyText(t *testing.T) {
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
	if out := (tools.EditTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"legacy.txt","old_string":"原始","new_string":"修改"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	if err = rc.RejectFileByPath(path, 0); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, before) {
		t.Fatalf("reject: %x %v", got, err)
	}
}
