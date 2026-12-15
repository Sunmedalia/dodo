package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	o "dodo/internal/orchestration"
)

func workerGit(ctx context.Context, root, index string, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = root
	if index != "" {
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	}
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Build the patch from the live tree, including untracked non-ignored files.
// A private index leaves the worker's staged changes intact.
func workerPatch(ctx context.Context, d *o.Dispatch) ([]byte, []string, error) {
	tmp, err := os.MkdirTemp("", "dodo-index-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	idx := filepath.Join(tmp, "index")
	git := func(args ...string) ([]byte, error) { return workerGit(ctx, d.Root, idx, nil, args...) }
	if _, err = git("read-tree", d.Base); err != nil {
		return nil, nil, err
	}
	if _, err = git("add", "-A", "--", "."); err != nil {
		return nil, nil, err
	}
	names, err := git("diff", "--cached", "--name-only", "-z", d.Base, "--")
	if err != nil {
		return nil, nil, err
	}
	if len(names) == 0 {
		return nil, nil, nil
	}
	patch, err := git("diff", "--cached", "--binary", "--no-ext-diff", "--no-textconv", d.Base, "--")
	return patch, strings.Split(strings.TrimSuffix(string(names), "\x00"), "\x00"), err
}

func (m *WorkspaceManager) runGit(ctx context.Context, e *o.Engine, q o.Request) (o.Response, error) {
	m.orch.integration.Lock()
	defer m.orch.integration.Unlock()
	out, err := e.Do(ctx, o.Request{Op: "run.show", ID: q.ID})
	if err != nil {
		return out, err
	}
	r := out.Runs[0]
	out = o.Response{RunID: r.ID}
	if q.Op == "run.verify" {
		if r.Integration == "" {
			return out, errors.New("no integration workspace")
		}
		if _, err := workerGit(ctx, r.Integration, "", nil, "diff", "--check", "HEAD"); err != nil {
			return out, err
		}
		out.Output = "git diff --check HEAD passed in " + r.Integration
		return out, nil
	}
	var base string
	var patches [][]byte
	var summary strings.Builder
	owners := map[string]string{}
	var conflicts []string
	for _, t := range r.Tasks {
		d := t.Current()
		if d == nil || d.Status != "succeeded" {
			if q.Op == "run.integrate" {
				return out, fmt.Errorf("task %s is not successful", t.ID)
			}
			continue
		}
		if q.Op == "run.artifacts" {
			out.Workers = append(out.Workers, d)
			continue
		}
		if t.Worktree != "new" && t.Worktree != "new-child" || d.Base == "" {
			return out, fmt.Errorf("task %s has no isolated baseline", t.ID)
		}
		if base == "" {
			base = d.Base
		}
		if d.Base != base && q.Op == "run.integrate" {
			return out, errors.New("workers have different bases")
		}
		patch, names, err := workerPatch(ctx, d)
		if err != nil {
			return out, err
		}
		for _, name := range names {
			if prev, ok := owners[name]; ok {
				conflicts = append(conflicts, fmt.Sprintf("%s (%s, %s)", name, prev, t.ID))
			}
			owners[name] = t.ID
		}
		if len(patch) > 0 {
			patches = append(patches, patch)
		}
		if q.Op == "run.diff" {
			fmt.Fprintf(&summary, "# %s\n%s", t.ID, patch)
		}
	}
	if q.Op == "run.artifacts" {
		return out, nil
	}
	if q.Op == "run.diff" {
		out.Output = summary.String()
		return out, nil
	}
	if r.Integration != "" {
		return out, fmt.Errorf("integration already exists: %s", r.Integration)
	}
	if len(conflicts) > 0 {
		reason := "overlapping changes: " + strings.Join(conflicts, ", ")
		if err = e.RecordIntegration(r.ID, "", reason); err != nil {
			return out, err
		}
		return out, errors.New(reason)
	}
	if len(patches) == 0 {
		return out, errors.New("no worker changes")
	}
	ws, _, err := m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{Name: "integration-" + r.ID, BaseRef: base, InitialKind: PaneDiff, NoSetup: true})
	if err != nil {
		return out, err
	}
	patch := bytes.Join(patches, nil)
	_, err = workerGit(ctx, ws.Root, "", patch, "apply", "--binary", "--whitespace=nowarn")
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if saveErr := e.RecordIntegration(r.ID, ws.Root, reason); saveErr != nil {
		return out, saveErr
	}
	if err != nil {
		return out, err
	}
	out.Output = ws.Root
	m.emitChange()
	return out, nil
}
