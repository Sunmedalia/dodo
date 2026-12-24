package core

import (
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/group"
)

func TestGroupServiceUseCases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox", "ws.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	svc := mgr.Groups()
	g, err := svc.CreateGroup("arch", "initial topic", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	updated, err := svc.UpdateGroupTopic(g.ID, "new topic")
	if err != nil || updated.Topic != "new topic" {
		t.Fatalf("UpdateGroupTopic = (%+v, %v)", updated, err)
	}
	got, err := svc.GetGroup(g.ID)
	if err != nil || got.Topic != "new topic" {
		t.Fatalf("GetGroup = (%+v, %v)", got, err)
	}
	if ver, err := svc.StoreVersion(); err != nil || ver == 0 {
		t.Fatalf("StoreVersion = (%d, %v)", ver, err)
	}
	if count, err := svc.CountDecisions(g.ID); err != nil || count != 0 {
		t.Fatalf("CountDecisions = (%d, %v)", count, err)
	}
	if md, err := svc.ExportMarkdown(g.ID); err != nil || len(md) == 0 {
		t.Fatalf("ExportMarkdown = (%q, %v)", md, err)
	}
}
