package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecentProjects(t *testing.T) {
	root := CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	alias := filepath.Join(root, "linked")
	if err := os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	other := filepath.Join(root, "other")
	for _, p := range []string{root, other, alias} {
		if err := UpdateRecentProject(cfg, p, false); err != nil {
			t.Fatal(err)
		}
	}
	roots, err := readProjects(cfg)
	if err != nil || !slices.Equal(roots, []string{root, other}) {
		t.Fatalf("recent %v %v", roots, err)
	}
	if err := UpdateRecentProject(cfg, alias, true); err != nil {
		t.Fatal(err)
	}
	roots, err = readProjects(cfg)
	if err != nil || !slices.Equal(roots, []string{other}) {
		t.Fatalf("remove %v %v", roots, err)
	}
	if err := os.WriteFile(projectFile(cfg), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := UpdateRecentProject(cfg, root, false); err == nil {
		t.Fatal("malformed history overwritten")
	}
}

func TestProjectsLiveAndUnavailable(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported")
	}
	root := CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	t.Setenv("DODO_DAEMON_DIR", "")
	dir, err := RuntimeDir(cfg)
	if err != nil {
		t.Fatal(err)
	}

	id := "abc12345"
	sock := DaemonEndpoint(dir, cfg, id)
	meta := filepath.Join(dir, id+".json")
	defer os.Remove(meta)
	if err := UpdateRecentProject(cfg, root, false); err != nil {
		t.Fatal(err)
	}
	if err := WriteMetadata(meta, Metadata{ConfigPath: cfg, Root: root, ID: id, SocketPath: sock, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	rows, err := Projects(cfg)
	if err != nil || len(rows) != 1 || !rows[0].Unavailable || rows[0].Switchable() {
		t.Fatalf("unreachable: %+v %v", rows, err)
	}
	s, err := NewServer(id, sock, meta, cfg, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	s.Start(0)
	defer s.Close()
	s.UpdateState(StateSnapshot{Root: root, PendingPermissions: 2, RunningLanes: 3, AgentErrors: 4, UnreadDone: 5})
	rows, err = Projects(cfg)
	if err != nil || len(rows) != 1 || !rows[0].Running() || !rows[0].Recent || !rows[0].Switchable() {
		t.Fatalf("live: %+v %v", rows, err)
	}
	st := rows[0].Status
	if st.PendingPermissions != 2 || st.RunningLanes != 3 || st.AgentErrors != 4 || st.UnreadDone != 5 {
		t.Fatalf("status %+v", st)
	}
	if err := UpdateRecentProject(cfg, root, true); err != nil {
		t.Fatal(err)
	}
	rows, err = Projects(cfg)
	if err != nil || len(rows) != 1 || !rows[0].Running() || rows[0].Recent {
		t.Fatalf("removed live: %+v %v", rows, err)
	}
}
