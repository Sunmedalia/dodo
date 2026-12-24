// Package proto defines the wire protocol, workflow parser, and domain DTOs
// for Dodo orchestration without importing SQLite storage.
package proto

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const Action = "mux.orchestration"

func ID(prefix string) string {
	var b [12]byte
	rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// SupportsWorkerAgent reports whether a worker can be launched with this agent.
func SupportsWorkerAgent(s string) bool {
	return s == "codex" || s == "claude" || s == "dodo" || s == "gemini"
}

type Request struct {
	Op                                    string
	ID, Run, RequestID                    string
	Caller, Dispatch, Coordinator         string
	Title, Spec, Agent, Worktree, Name    string
	Status, Summary, Question, Choice     string
	Depends, Options, Evidence, Artifacts []string
	BaseCommit                            string   `json:"baseCommit,omitempty"`
	ChangedPaths                          []string `json:"changedPaths,omitempty"`
	AutoBaseCommit                        string   `json:"-"`
	AutoChangedPaths                      []string `json:"-"`
	TestCommand                           string   `json:"testCommand,omitempty"`
	ExitCode                              *int     `json:"exitCode,omitempty"`
	Unresolved                            []string `json:"unresolved,omitempty"`
	Confirmed                             bool     `json:"confirmed,omitempty"`
	ConfirmedTreeHash                     string   `json:"confirmedTreeHash,omitempty"`
	Limit, Retries                        int
	Since                                 int64
	Workflow                              *Workflow
	Every                                 time.Duration
	SourceGroupID                         string `json:"sourceGroupId,omitempty"`
	SourceGroupRootCode                   string `json:"sourceGroupRootCode,omitempty"`
	SourceGroupRoundSeq                   int64  `json:"sourceGroupRoundSeq,omitempty"`
	SourceGroupCoordinatorID              string `json:"sourceGroupCoordinatorId,omitempty"`
	SourceGroupCoordinatorAlias           string `json:"sourceGroupCoordinatorAlias,omitempty"`
	SourceGroupBatchID                    string `json:"sourceGroupBatchId,omitempty"`
}

type Run struct {
	Integration  string              `json:"integration,omitempty"`
	Conflict     string              `json:"integrationBlocked,omitempty"`
	Verification *VerificationRecord `json:"verification,omitempty"`
	ID           string              `json:"runId"`
	Title        string              `json:"title"`
	Coordinator  string              `json:"coordinator,omitempty"`
	Limit        int                 `json:"maxParallel"`
	Status       string              `json:"status"`
	Tasks        []*Task             `json:"tasks"`
}

type Task struct {
	ID                          string      `json:"taskId"`
	Title                       string      `json:"title"`
	Spec                        string      `json:"spec"`
	Agent                       string      `json:"agent"`
	Worktree                    string      `json:"worktree"`
	Name                        string      `json:"name,omitempty"`
	Depends                     []string    `json:"dependsOn,omitempty"`
	Retries                     int         `json:"retries,omitempty"`
	Status                      string      `json:"status"`
	Reason                      string      `json:"reason,omitempty"`
	Attempts                    []*Dispatch `json:"attempts,omitempty"`
	Gates                       []*Gate     `json:"gates,omitempty"`
	SourceGroupID               string      `json:"sourceGroupId,omitempty"`
	SourceGroupRootCode         string      `json:"sourceGroupRootCode,omitempty"`
	SourceGroupRoundSeq         int64       `json:"sourceGroupRoundSeq,omitempty"`
	SourceGroupCoordinatorID    string      `json:"sourceGroupCoordinatorId,omitempty"`
	SourceGroupCoordinatorAlias string      `json:"sourceGroupCoordinatorAlias,omitempty"`
	SourceGroupBatchID          string      `json:"sourceGroupBatchId,omitempty"`
	GroupFeedbackPosted         bool        `json:"groupFeedbackPosted,omitempty"`
	GroupFeedbackStatus         string      `json:"groupFeedbackStatus,omitempty"`
}

type Dispatch struct {
	ID        string `json:"dispatchId"`
	Worker    string `json:"workerId"`
	Agent     string `json:"agent"`
	Attempt   int    `json:"attempt"`
	RequestID string `json:"requestId,omitempty"`
	Location
	Started  time.Time  `json:"started"`
	Finished *time.Time `json:"finished,omitempty"`
	Status   string     `json:"status"`
	Result   *Result    `json:"result,omitempty"`
}

type Location struct {
	Pane      string `json:"paneUid,omitempty"`
	Workspace string `json:"workspaceUid,omitempty"`
	Root      string `json:"root,omitempty"`
	Base      string `json:"base,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Delivery  string `json:"delivery,omitempty"`
	Session   string `json:"sessionId,omitempty"`
}

type VerificationRecord struct {
	Command          string    `json:"command,omitempty"`
	ExitCode         int       `json:"exitCode"`
	Passed           bool      `json:"passed"`
	WhitespaceOK     bool      `json:"whitespaceOk,omitempty"`
	Output           string    `json:"output,omitempty"`
	VerifiedTreeHash string    `json:"verifiedTreeHash,omitempty"`
	VerifiedAt       time.Time `json:"verifiedAt"`
	Stale            bool      `json:"stale,omitempty"`
	StaleReason      string    `json:"staleReason,omitempty"`
}

type Result struct {
	Status         string              `json:"status"`
	Summary        string              `json:"summary"`
	BaseCommit     string              `json:"baseCommit,omitempty"`
	ChangedPaths   []string            `json:"changedPaths,omitempty"`
	TestCommand    string              `json:"testCommand,omitempty"`
	ExitCode       *int                `json:"exitCode,omitempty"`
	Evidence       []string            `json:"evidence,omitempty"`
	Artifacts      []string            `json:"artifacts,omitempty"`
	Unresolved     []string            `json:"unresolved,omitempty"`
	SelfReported   bool                `json:"selfReported,omitempty"`
	SystemVerified *VerificationRecord `json:"systemVerified,omitempty"`
}

type Gate struct {
	ID         string   `json:"gateId"`
	Question   string   `json:"question"`
	Options    []string `json:"options,omitempty"`
	Resolution string   `json:"resolution,omitempty"`
}

type Event struct {
	Seq    int64     `json:"seq"`
	Run    string    `json:"runId"`
	Type   string    `json:"type"`
	Detail string    `json:"detail"`
	Time   time.Time `json:"time"`
}

type Schedule struct {
	ID       string        `json:"id"`
	Every    time.Duration `json:"everyNs"`
	Next     time.Time     `json:"next"`
	Workflow *Workflow     `json:"workflow"`
}

type Response struct {
	TreeHash     string              `json:"treeHash,omitempty"`
	Schedules    []Schedule          `json:"schedules,omitempty"`
	RunID        string              `json:"runId,omitempty"`
	TaskID       string              `json:"taskId,omitempty"`
	DispatchID   string              `json:"dispatchId,omitempty"`
	WorkerID     string              `json:"workerId,omitempty"`
	Runs         []*Run              `json:"runs,omitempty"`
	Tasks        []*Task             `json:"tasks,omitempty"`
	Workers      []*Dispatch         `json:"workers,omitempty"`
	Gates        []*Gate             `json:"gates,omitempty"`
	Events       []Event             `json:"events,omitempty"`
	Output       string              `json:"output,omitempty"`
	Verification *VerificationRecord `json:"verification,omitempty"`
}

// OpenGate returns the first unresolved gate for this task, if any.
func (t *Task) OpenGate() *Gate {
	for _, g := range t.Gates {
		if g.Resolution == "" {
			return g
		}
	}
	return nil
}

func (t *Task) Current() *Dispatch {
	if len(t.Attempts) == 0 {
		return nil
	}
	return t.Attempts[len(t.Attempts)-1]
}

func Terminal(s string) bool { return s == "succeeded" || s == "failed" || s == "cancelled" }

func (r *Run) Task(id string) *Task {
	for _, t := range r.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (r *Run) AddTask(q Request) (*Task, error) {
	if q.ID == "" {
		q.ID = ID("task")
	}
	if q.Agent == "" {
		q.Agent = "dodo"
	}
	if q.Spec == "" {
		q.Spec = q.Title
	}
	if q.Title == "" {
		q.Title = fmt.Sprintf("%.80s", q.Spec)
	}
	if q.Worktree == "" {
		q.Worktree = "new"
	}
	if q.Worktree == "existing:" {
		return nil, errors.New("existing worktree requires a workspace")
	}
	if q.Spec == "" || !SupportsWorkerAgent(q.Agent) || r.Task(q.ID) != nil || q.Retries < 0 || q.Retries > 10 {
		return nil, errors.New("missing task, invalid agent/retries or duplicate task ID")
	}
	if q.Worktree != "new" && q.Worktree != "new-child" && q.Worktree != "current" && !strings.HasPrefix(q.Worktree, "existing:") {
		return nil, errors.New("invalid worktree mode")
	}
	t := &Task{
		ID:                          q.ID,
		Title:                       q.Title,
		Spec:                        q.Spec,
		Agent:                       q.Agent,
		Depends:                     q.Depends,
		Name:                        q.Name,
		Worktree:                    q.Worktree,
		Retries:                     q.Retries,
		Status:                      "pending",
		SourceGroupID:               q.SourceGroupID,
		SourceGroupRootCode:         q.SourceGroupRootCode,
		SourceGroupRoundSeq:         q.SourceGroupRoundSeq,
		SourceGroupCoordinatorID:    q.SourceGroupCoordinatorID,
		SourceGroupCoordinatorAlias: q.SourceGroupCoordinatorAlias,
		SourceGroupBatchID:          q.SourceGroupBatchID,
	}
	r.Tasks = append(r.Tasks, t)
	return t, nil
}

func (r *Run) Validate() error {
	seen := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		if seen[id] == 1 {
			return fmt.Errorf("dependency cycle at %s", id)
		}
		if seen[id] == 2 {
			return nil
		}
		t := r.Task(id)
		if t == nil {
			return fmt.Errorf("unknown dependency %s", id)
		}
		seen[id] = 1
		for _, dep := range t.Depends {
			if err := visit(dep); err != nil {
				return err
			}
		}
		seen[id] = 2
		return nil
	}
	for _, t := range r.Tasks {
		if err := visit(t.ID); err != nil {
			return err
		}
	}
	return nil
}

func (r *Run) Schedule(req string) {
	busy := 0
	for _, t := range r.Tasks {
		switch t.Status {
		case "running", "dispatching", "unknown", "blocked":
			if d := t.Current(); d != nil && !Terminal(d.Status) {
				busy++
			}
		}
	}
	for _, t := range r.Tasks {
		if t.Status != "pending" && t.Status != "ready" && !(t.Status == "blocked" && strings.HasPrefix(t.Reason, "dependency:")) {
			continue
		}
		t.Status, t.Reason = "ready", ""
		for _, id := range t.Depends {
			dep := r.Task(id)
			if dep.Status == "succeeded" {
				continue
			}
			if Terminal(dep.Status) || dep.Status == "unknown" || dep.Status == "blocked" {
				t.Status, t.Reason = "blocked", "dependency:"+id
				break
			}
			t.Status = "pending"
		}
		if t.Status != "ready" || busy >= r.Limit {
			continue
		}
		t.Status = "dispatching"
		t.Attempts = append(t.Attempts, &Dispatch{ID: ID("dispatch"), Worker: ID("worker"), Agent: t.Agent, Attempt: len(t.Attempts) + 1, RequestID: req, Started: time.Now().UTC(), Status: t.Status})
		busy++
	}
	r.Status = "pending"
	if len(r.Tasks) > 0 {
		r.Status = "succeeded"
	}
	for _, t := range r.Tasks {
		switch t.Status {
		case "running", "dispatching", "ready":
			r.Status = "running"
			return
		case "unknown", "blocked":
			r.Status = "blocked"
		case "failed", "cancelled":
			if r.Status != "blocked" {
				r.Status = t.Status
			}
		case "pending":
			if r.Status == "succeeded" {
				r.Status = "pending"
			}
		}
	}
}

func (r *Run) Prompt(t *Task) string {
	d := t.Current()
	var b strings.Builder
	fmt.Fprintf(&b, "Dodo supervised worker %s, task %s, dispatch %s. Do not delegate. Use the DODO_CLI environment variable as the executable path for dodo commands. Before ending, call WorkerReport if available, otherwise execute dodo worker done --status succeeded --summary \"what changed\" (use --status failed on failure). For a decision execute dodo task ask --question \"your question\" then stop.\n", d.Worker, t.ID, d.ID)
	for _, g := range t.Gates {
		if g.Resolution != "" && g.Resolution != "closed" && g.Resolution != "superseded" {
			fmt.Fprintf(&b, "Decision %q: %q\n", g.Question, g.Resolution)
		}
	}
	for _, id := range t.Depends {
		dep := r.Task(id).Current()
		fmt.Fprintf(&b, "Upstream %s (%s): %s; artifacts: %q\n", id, dep.Root, dep.Result.Summary, dep.Result.Artifacts)
	}
	b.WriteString(t.Spec)
	return b.String()
}

type Workflow struct {
	Name        string
	MaxParallel int `yaml:"max_parallel"`
	Roles       map[string]Role
	Tasks       map[string]Step
}

type Role struct {
	Agent        string
	Instructions string
}

type Step struct {
	Role     string
	Agent    string
	Prompt   string
	Depends  []string `yaml:"depends_on"`
	Worktree string
	Retries  int
}

func ParseWorkflow(b []byte) (*Workflow, error) {
	var w Workflow
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&w); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected a single YAML document")
	}
	return &w, w.Apply(&Run{Limit: 3})
}

func (w *Workflow) Apply(r *Run) error {
	if len(w.Tasks) == 0 || w.Name == "" || w.MaxParallel < 0 || w.MaxParallel > 64 {
		return errors.New("workflow needs a name, tasks and a valid parallel limit")
	}
	if w.MaxParallel > 0 {
		r.Limit = w.MaxParallel
	}
	r.Title = w.Name
	var ids []string
	for id := range w.Tasks {
		if id == "" {
			return errors.New("empty task ID")
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v := w.Tasks[id]
		if v.Prompt == "" {
			return errors.New("empty prompt")
		}
		if v.Role != "" {
			role, ok := w.Roles[v.Role]
			if !ok {
				return errors.New("unknown role: " + v.Role)
			}
			if v.Agent == "" {
				v.Agent = role.Agent
			}
			v.Prompt = role.Instructions + "\n" + v.Prompt
		}
		if _, err := r.AddTask(Request{ID: id, Title: id, Spec: v.Prompt, Agent: v.Agent, Depends: v.Depends, Worktree: v.Worktree, Retries: v.Retries}); err != nil {
			return err
		}
	}
	return r.Validate()
}
