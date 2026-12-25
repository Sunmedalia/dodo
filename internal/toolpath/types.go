package toolpath

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrNotFound is the sentinel error matched by NotFoundError.
var ErrNotFound = errors.New("executable not found")

// Source identifies which resolution tier supplied an executable.
type Source string

const (
	SourceExplicit     Source = "explicit"
	SourceProjectLocal Source = "project"
	SourceExtraPath    Source = "extra-path"
	SourceEnvPATH      Source = "env-path"
	SourceManaged      Source = "managed"
	SourceProbed       Source = "probed"
)

const (
	ShellProbeLogin       = "login"
	ShellProbeInteractive = "interactive"
	ShellProbeOff         = "off"
)

// Candidate represents one executable command and its default arguments.
type Candidate struct {
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

// Attempt records one candidate/tier probe made during Resolve for diagnostics.
type Attempt struct {
	Command string `json:"command"`
	Tier    Source `json:"tier"`
	Dir     string `json:"dir,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Found   bool   `json:"found,omitempty"`
}

// Resolution describes a successfully resolved executable and the enriched
// PATH to pass to child processes.
type Resolution struct {
	Command      string    `json:"command"`
	Args         []string  `json:"args,omitempty"`
	Path         string    `json:"path"`
	Source       Source    `json:"source"`
	SourceDetail string    `json:"sourceDetail,omitempty"`
	EnvPATH      string    `json:"envPATH,omitempty"`
	UsedFallback bool      `json:"usedFallback,omitempty"`
	Attempts     []Attempt `json:"attempts,omitempty"`
}

// Tag returns a concise human-readable tier label such as "[project: .venv/bin]"
// or "[managed]".
func (r Resolution) Tag() string {
	if r.SourceDetail != "" && r.SourceDetail != string(r.Source) {
		return fmt.Sprintf("[%s: %s]", r.Source, r.SourceDetail)
	}
	return fmt.Sprintf("[%s]", r.Source)
}

// NotFoundError is returned when no candidate binary can be found across any
// eligible tier.
type NotFoundError struct {
	Primary    string    `json:"primary"`
	Candidates []string  `json:"candidates,omitempty"`
	Attempts   []Attempt `json:"attempts,omitempty"`
}

func (e *NotFoundError) Error() string {
	if e == nil {
		return ErrNotFound.Error()
	}
	if len(e.Candidates) > 1 {
		return fmt.Sprintf("executable %q not found (also tried %s)", e.Primary, strings.Join(e.Candidates[1:], ", "))
	}
	return fmt.Sprintf("executable %q not found in configured paths or $PATH", e.Primary)
}

func (e *NotFoundError) Unwrap() error { return ErrNotFound }

func (e *NotFoundError) Is(target error) bool {
	return target == ErrNotFound || target == exec.ErrNotFound
}

// ResolveRequest describes a binary lookup and its security/workspace context.
type ResolveRequest struct {
	ToolID            string            `json:"toolID,omitempty"`
	Primary           Candidate         `json:"primary"`
	Fallbacks         []Candidate       `json:"fallbacks,omitempty"`
	WorkspaceRoot     string            `json:"workspaceRoot,omitempty"`
	Trusted           bool              `json:"trusted,omitempty"`
	AllowProjectLocal bool              `json:"allowProjectLocal,omitempty"`
	DisallowBatch     bool              `json:"disallowBatch,omitempty"`
	PythonPath        string            `json:"pythonPath,omitempty"`
	ExtraPaths        []string          `json:"extraPaths,omitempty"`
	ToolOverrides     map[string]string `json:"toolOverrides,omitempty"`
}

// ResolverConfig configures a Resolver instance.
type ResolverConfig struct {
	ManagedBinDir      string
	ExtraPaths         []string
	ToolOverrides      map[string]string
	ShellProbeMode     string // "" (defaults to login), "login", "interactive", "off"
	DetectMason        bool
	DisableSystemProbe bool
	HomeDir            string // optional override for tests

	// Optional test hooks overriding Tier 6 discovery.
	ShellProbeFunc     func(ctx context.Context, mode string) []ProbedDir
	WellKnownProbeFunc func(home string, env map[string]string, detectMason bool) []ProbedDir
}

// SearchDir describes a single directory inspected during tool resolution.
type SearchDir struct {
	Dir    string `json:"dir"`
	Tier   Source `json:"tier"`
	Detail string `json:"detail,omitempty"`
}

// SearchSummary reports active search layers for --doctor and UI inspection.
type SearchSummary struct {
	ManagedBinDir string      `json:"managedBinDir,omitempty"`
	ExtraPaths    []string    `json:"extraPaths,omitempty"`
	ProjectDirs   []SearchDir `json:"projectDirs,omitempty"`
	ProbedDirs    []ProbedDir `json:"probedDirs,omitempty"`
	ShellMode     string      `json:"shellMode"`
	ProbeDisabled bool        `json:"probeDisabled,omitempty"`
}
