package orchsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"dodo/internal/appport"
	gitservice "dodo/internal/git"
	o "dodo/internal/orchestration"
)

// WorkerGit executes git in root with an optional isolated GIT_INDEX_FILE.
func WorkerGit(ctx context.Context, root, index string, input []byte, args ...string) ([]byte, error) {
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
		detail := stderr.String()
		if len(out) > 0 && args[0] == "diff" {
			detail += string(out)
		}
		return nil, fmt.Errorf("git %s: %w %s", args[0], err, strings.TrimSpace(detail))
	}
	return out, nil
}

// SnapshotIndex snapshots the live tree including non-ignored new files without
// changing the user's staging area. The caller owns the temporary index directory.
func SnapshotIndex(ctx context.Context, root, base, dir string) (string, error) {
	idx := filepath.Join(dir, "index")
	if _, err := WorkerGit(ctx, root, idx, nil, "read-tree", base); err != nil {
		return "", err
	}
	_, err := WorkerGit(ctx, root, idx, nil, "add", "-A", "--", ".")
	return idx, err
}

func workerPatch(ctx context.Context, d *o.Dispatch) ([]byte, []string, error) {
	tmp, err := os.MkdirTemp("", "dodo-index-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	idx, err := SnapshotIndex(ctx, d.Root, d.Base, tmp)
	if err != nil {
		return nil, nil, err
	}
	git := func(args ...string) ([]byte, error) { return WorkerGit(ctx, d.Root, idx, nil, args...) }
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

// WorktreeTreeFingerprint computes a deterministic digest of HEAD plus all
// live uncommitted/untracked file contents in root without mutating the index.
func WorktreeTreeFingerprint(ctx context.Context, root string) (string, error) {
	headOut, err := WorkerGit(ctx, root, "", nil, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	snap, err := gitservice.SnapshotWorktreeChanges(ctx, root)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write(bytes.TrimSpace(headOut))
	h.Write([]byte{'\n'})
	for _, c := range snap.Changes {
		fmt.Fprintf(h, "%s|%s|%s|%s|%s\n", c.Status, c.Path, c.Orig, c.Digest, c.Index)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CheckConfirmedWorktree re-snapshots root right before a destructive or
// integration action and reports whether the live uncommitted state still
// matches confirmed.
func CheckConfirmedWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) (gitservice.WorktreeSnapshot, bool, error) {
	if confirmed == nil {
		return gitservice.WorktreeSnapshot{}, true, nil
	}
	cur, err := gitservice.SnapshotWorktreeChanges(ctx, root)
	if err != nil {
		return gitservice.WorktreeSnapshot{}, false, err
	}
	return cur, cur.Equal(*confirmed), nil
}

// RefreshRunsVerificationStaleness compares persisted verification tree hashes
// against live integration/worker worktree fingerprints, marking and persisting
// any drifted or missing VerificationRecord as stale.
func (s *Service) RefreshRunsVerificationStaleness(ctx context.Context, e *o.Engine, runs []*o.Run, activeOnly bool) {
	if s == nil || e == nil || len(runs) == 0 {
		return
	}
	for _, r := range runs {
		if r == nil {
			continue
		}
		if activeOnly && o.Terminal(r.Status) && r.Integration == "" {
			continue
		}
		refresh := func(rec *o.VerificationRecord, root, taskID, dispatchID, label string) {
			if rec == nil || rec.Stale || rec.VerifiedTreeHash == "" || root == "" || ctx.Err() != nil {
				return
			}
			hash, err := WorktreeTreeFingerprint(ctx, root)
			if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			reason := label + " worktree changed after verification"
			if err != nil {
				hash = "unavailable"
				reason = label + " worktree unavailable after verification"
			}
			observed := *rec
			if o.MarkVerificationStale(rec, hash, reason) {
				_ = e.MarkVerificationStaleIfCurrent(r.ID, taskID, dispatchID, observed, reason)
			}
		}
		refresh(r.Verification, r.Integration, "", "", "integration")
		for _, t := range r.Tasks {
			if t == nil {
				continue
			}
			if d := t.Current(); d != nil && d.Result != nil {
				refresh(d.Result.SystemVerified, d.Root, t.ID, d.ID, "worker")
			}
		}
	}
}

func workerChangedPaths(ctx context.Context, d *o.Dispatch) ([]string, error) {
	if d == nil || d.Root == "" || d.Base == "" {
		return nil, nil
	}
	tmp, err := os.MkdirTemp("", "dodo-paths-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	idx, err := SnapshotIndex(ctx, d.Root, d.Base, tmp)
	if err != nil {
		return nil, err
	}
	raw, err := WorkerGit(ctx, d.Root, idx, nil, "diff", "--cached", "--name-only", "-z", d.Base)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, b := range bytes.Split(raw, []byte{0}) {
		if len(b) > 0 {
			paths = append(paths, string(b))
		}
	}
	return paths, nil
}

// collectWorkerDoneEvidence populates non-hashed AutoBaseCommit / AutoChangedPaths
// on a worker.done request directly from the dispatch's live worktree without
// mutating caller fields hashed for RequestID idempotency or buffering binary diffs.
func (s *Service) collectWorkerDoneEvidence(ctx context.Context, e *o.Engine, q *o.Request) {
	if s == nil || e == nil || q == nil || q.Op != "worker.done" || strings.TrimSpace(q.Dispatch) == "" {
		return
	}
	if strings.TrimSpace(q.BaseCommit) != "" && len(q.ChangedPaths) > 0 {
		return
	}
	res, err := e.Do(ctx, o.Request{Op: "run.list"})
	if err != nil {
		return
	}
	var match *o.Dispatch
findMatch:
	for _, r := range res.Runs {
		for _, t := range r.Tasks {
			for _, d := range t.Attempts {
				if d.ID == q.Dispatch {
					match = d
					break findMatch
				}
			}
		}
	}
	if match == nil || o.Terminal(match.Status) {
		return
	}
	if q.Caller != "" && match.Pane != "" && match.Pane != q.Caller {
		return
	}
	if strings.TrimSpace(q.BaseCommit) == "" {
		if strings.TrimSpace(match.Base) != "" {
			q.AutoBaseCommit = strings.TrimSpace(match.Base)
		} else if match.Root != "" {
			if headOut, hErr := WorkerGit(ctx, match.Root, "", nil, "rev-parse", "HEAD"); hErr == nil {
				q.AutoBaseCommit = strings.TrimSpace(string(headOut))
			}
		}
	}
	if len(q.ChangedPaths) == 0 && match.Root != "" && match.Base != "" {
		if paths, pErr := workerChangedPaths(ctx, match); pErr == nil && len(paths) > 0 {
			q.AutoChangedPaths = paths
		}
	}
}

const maxVerifyOutputBytes = 64 * 1024

func truncateVerifyOutput(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) <= maxVerifyOutputBytes {
		return s
	}
	tail := s[len(s)-maxVerifyOutputBytes:]
	return "...[truncated]...\n" + tail
}

func runConfirmedProjectTest(ctx context.Context, root, command string) (exitCode int, output string, err error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", command)
	}
	cmd.Dir = root
	raw, runErr := cmd.CombinedOutput()
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return ee.ExitCode(), truncateVerifyOutput(raw), nil
		}
		return 1, truncateVerifyOutput(raw), runErr
	}
	return 0, truncateVerifyOutput(raw), nil
}

// RunGit handles run.artifacts, run.diff, run.integrate, and run.verify operations.
func (s *Service) RunGit(ctx context.Context, e *o.Engine, q o.Request) (o.Response, error) {
	s.integration.Lock()
	defer s.integration.Unlock()
	runID := strings.TrimSpace(q.ID)
	if runID == "" {
		runID = strings.TrimSpace(q.Run)
	}
	out, err := e.Do(ctx, o.Request{Op: "run.show", ID: runID})
	if err != nil {
		return out, err
	}
	r := out.Runs[0]
	out = o.Response{RunID: r.ID}
	if q.Op == "run.verify" {
		return s.verifyIntegration(ctx, e, r, q, out)
	}
	return s.integrateOrDiff(ctx, e, r, q, out)
}

func (s *Service) verifyIntegration(ctx context.Context, e *o.Engine, r *o.Run, q o.Request, out o.Response) (o.Response, error) {
	if r.Integration == "" {
		return out, errors.New("no integration workspace")
	}
	if r.Conflict != "" {
		return out, errors.New(r.Conflict)
	}
	if expected := strings.TrimSpace(q.ConfirmedTreeHash); expected != "" {
		curHash, hashErr := WorktreeTreeFingerprint(ctx, r.Integration)
		if hashErr != nil {
			return out, hashErr
		}
		if curHash != expected {
			return out, appport.NewError(appport.CodeStalePrecondition, "integration worktree changed since user confirmation")
		}
	}
	tmp, err := os.MkdirTemp("", "dodo-verify-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(tmp)
	idx, err := SnapshotIndex(ctx, r.Integration, "HEAD", tmp)
	if err != nil {
		return out, err
	}
	var wsErr error
	if _, err := WorkerGit(ctx, r.Integration, idx, nil, "diff", "--cached", "--check", "HEAD"); err != nil {
		wsErr = err
	}
	treeHash, hashErr := WorktreeTreeFingerprint(ctx, r.Integration)
	if hashErr != nil {
		return out, fmt.Errorf("compute verification worktree fingerprint: %w", hashErr)
	}
	if expected := strings.TrimSpace(q.ConfirmedTreeHash); expected != "" && treeHash != expected {
		return out, appport.NewError(appport.CodeStalePrecondition, "integration worktree changed during verification; confirm again")
	}
	rec := o.VerificationRecord{
		WhitespaceOK:     wsErr == nil,
		Passed:           wsErr == nil,
		VerifiedTreeHash: treeHash,
		VerifiedAt:       time.Now().UTC(),
	}
	var parts []string
	if wsErr != nil {
		rec.ExitCode = 1
		rec.Output = wsErr.Error()
		if saveErr := e.RecordVerification(r.ID, "", rec); saveErr != nil {
			return out, fmt.Errorf("%w (record verification: %v)", wsErr, saveErr)
		}
		out.Verification = &rec
		return out, wsErr
	}
	parts = append(parts, "git diff --cached --check HEAD passed in "+r.Integration)
	if cmdStr := strings.TrimSpace(q.TestCommand); cmdStr != "" {
		if !q.Confirmed {
			return out, errors.New("project test command requires explicit user confirmation (confirmed=true)")
		}
		exitCode, testOut, execErr := runConfirmedProjectTest(ctx, r.Integration, cmdStr)
		postHash, postErr := WorktreeTreeFingerprint(ctx, r.Integration)
		rec.Command = cmdStr
		rec.ExitCode = exitCode
		rec.Passed = execErr == nil && exitCode == 0
		rec.Output = testOut
		if execErr != nil {
			rec.Output = execErr.Error()
		}
		if postErr != nil {
			rec.Stale = true
			rec.StaleReason = "integration worktree unavailable after test execution"
		} else if postHash != "" && postHash != treeHash {
			rec.Stale = true
			rec.StaleReason = "integration worktree modified during test execution"
		}
		if saveErr := e.RecordVerification(r.ID, "", rec); saveErr != nil {
			return out, fmt.Errorf("record verification: %w", saveErr)
		}
		out.Verification = &rec
		if execErr != nil {
			return out, execErr
		}
		if exitCode != 0 {
			return out, fmt.Errorf("project test %q failed (exit %d): %s", cmdStr, exitCode, testOut)
		}
		parts = append(parts, fmt.Sprintf("test %q passed (exit 0)", cmdStr))
	} else {
		if saveErr := e.RecordVerification(r.ID, "", rec); saveErr != nil {
			return out, fmt.Errorf("record verification: %w", saveErr)
		}
		out.Verification = &rec
	}
	out.Output = strings.Join(parts, " · ")
	return out, nil
}

func (s *Service) integrateOrDiff(ctx context.Context, e *o.Engine, r *o.Run, q o.Request, out o.Response) (o.Response, error) {
	// Bind confirmation to the exact bytes we will apply. Re-reading the
	// worktree after checking a separate fingerprint would race worker edits.
	expected := strings.TrimSpace(q.ConfirmedTreeHash)
	if q.Op == "run.integrate" && expected == "" {
		return out, appport.NewError(appport.CodeInvalidArgument, "review run diff first and provide its treeHash via --confirmed-tree-hash")
	}
	reviewed := sha256.New()
	fmt.Fprintf(reviewed, "%q\n", r.ID)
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
		fmt.Fprintf(reviewed, "%q %q %q %d\n", t.ID, d.ID, d.Base, len(patch))
		reviewed.Write(patch)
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
		out.TreeHash = hex.EncodeToString(reviewed.Sum(nil))
		out.Output = summary.String()
		return out, nil
	}
	if expected != hex.EncodeToString(reviewed.Sum(nil)) {
		return out, appport.NewError(appport.CodeStalePrecondition, "worker changes differ from the reviewed diff; review run diff again")
	}
	if r.Integration != "" {
		return out, fmt.Errorf("integration already exists: %s", r.Integration)
	}
	if len(conflicts) > 0 {
		reason := "overlapping changes: " + strings.Join(conflicts, ", ")
		if err := e.RecordIntegration(r.ID, "", reason); err != nil {
			return out, err
		}
		return out, errors.New(reason)
	}
	if len(patches) == 0 {
		return out, errors.New("no worker changes")
	}
	if s.workers == nil {
		return out, errors.New("worker launcher unavailable")
	}
	wsRoot, err := s.workers.CreateIntegrationWorktree(ctx, "integration-"+r.ID, base)
	if err != nil {
		return out, err
	}
	patch := bytes.Join(patches, nil)
	_, err = WorkerGit(ctx, wsRoot, "", patch, "apply", "--binary", "--whitespace=nowarn")
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if saveErr := e.RecordIntegration(r.ID, wsRoot, reason); saveErr != nil {
		return out, saveErr
	}
	if err != nil {
		return out, err
	}
	out.Output = wsRoot
	if s.host != nil {
		s.host.EmitChange()
	}
	return out, nil
}
