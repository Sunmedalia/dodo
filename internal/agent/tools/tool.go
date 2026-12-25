package tools

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/contract"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

// FileDiff records a single file change produced by a tool call for UI & Review.
type FileDiff = contract.FileDiff

// ToolOutput is the structured result returned by Tool.Execute.
type ToolOutput struct {
	Text      string
	IsError   bool
	Title     string
	Locations []acp.ToolCallLocation
	Diffs     []FileDiff
	Images    []llm.ContentPart
	TermTail  string
	SpillPath string
	Metadata  map[string]any
}

// SubagentRequest is passed by spawn_subagent to the harness orchestrator.
type SubagentRequest struct {
	Role     string
	Prompt   string
	MaxSteps int
}

// ExecContext provides host services and harness callbacks to a tool execution.
type ExecContext struct {
	Host                     agent.HostEnv
	Mode                     string // "auto" | "plan" | "bypass" | "ask" (legacy "code" -> "auto")
	AgentName                string
	ScratchDir               string
	AllowedReadRoots         []string                        // read-only roots outside workspace (e.g. bundled skill scripts/references)
	Reads                    *ReadTracker                    // nil disables read-before-write checks
	BgProcs                  *agent.BackgroundProcessManager // session-scoped background process manager (optional)
	SensitiveFilePolicy      string
	Web                      config.NativeWebConfig
	RequireCommandPermission bool
	BypassPermissions        bool
	SandboxCommands          bool
	AllowSubagent            bool

	OnStreamTail              func(tail string)
	OnPlanUpdate              func(entries []acp.PlanEntry)
	OnGoalUpdate              func(ctx context.Context, req GoalUpdateRequest) (GoalUpdateResult, error)
	RecordWritten             func(string, agent.DiskText, [32]byte) error
	RecordBeforeWrite         func(absPath string, prev agent.DiskText) error
	SpawnSubagent             func(ctx context.Context, req SubagentRequest) (string, error)
	LoadSkill                 func(ctx context.Context, name string) (string, error)
	ReadMCPResource           func(ctx context.Context, serverID, uri string) (string, string, error)
	SearchMCPTools            func(ctx context.Context, query, server string, limit int) (string, error)
	SearchMCPToolsWithOptions func(ctx context.Context, query, server string, limit int, activate *bool) (string, error)
	InboxHandler              func(ctx context.Context, req InboxRequest) (string, error)
}

// Tool defines one callable ACI primitive in the Native Agent harness.
type Tool interface {
	Name() string
	Description() string
	Kind() string // "read" | "edit" | "execute" | "search" | "think" | "other"
	ReadOnly() bool
	Schema() json.RawMessage
	Execute(ctx context.Context, ec *ExecContext, rawInput json.RawMessage) ToolOutput
}

// Registry holds built-in and dynamically attached (e.g. MCP) tools.
// All operations are safe for concurrent use while MCP servers attach/detach.
// Tools registered via RegisterDeferred stay callable via Get(name) and
// discoverable via mcp_tool_search without inflating req.Tools or busting the
// prompt cache prefix until explicitly activated via ActivateDeferred.
type Registry struct {
	standard           bool
	mu                 sync.RWMutex
	order              []string
	byID               map[string]Tool
	deferred           map[string]bool
	activated          map[string]bool
	activeOrder        []string
	version            atomic.Uint64
	stableCacheTrue    []llm.ToolSpec
	stableCacheFalse   []llm.ToolSpec
	stableCacheTrueOK  bool
	stableCacheFalseOK bool
}

func (r *Registry) invalidateSpecCacheLocked() {
	r.stableCacheTrue = nil
	r.stableCacheFalse = nil
	r.stableCacheTrueOK = false
	r.stableCacheFalseOK = false
	r.version.Add(1)
}

// Version returns a monotonically increasing revision bumped whenever the
// registry membership or deferred/active visibility changes.
func (r *Registry) Version() uint64 {
	if r == nil {
		return 0
	}
	return r.version.Load()
}

func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{
		byID:      make(map[string]Tool, len(tools)),
		deferred:  make(map[string]bool),
		activated: make(map[string]bool),
	}
	for _, t := range tools {
		r.Register(t)
	}
	return r
}

func (r *Registry) Register(t Tool) {
	if t == nil || t.Name() == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[string]Tool)
	}
	name := t.Name()
	if _, exists := r.byID[name]; !exists {
		r.order = append(r.order, name)
	}
	r.byID[name] = t
	delete(r.deferred, name)
	r.invalidateSpecCacheLocked()
}

// RegisterDeferred registers t so it can be searched, inspected, and executed,
// while omitting its full schema from StableSpecs until ActivateDeferred(name)
// is called. If name was already activated earlier in the session, it remains active.
func (r *Registry) RegisterDeferred(t Tool) {
	if t == nil || t.Name() == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[string]Tool)
	}
	if r.deferred == nil {
		r.deferred = make(map[string]bool)
	}
	if r.activated == nil {
		r.activated = make(map[string]bool)
	}
	name := t.Name()
	if _, exists := r.byID[name]; !exists {
		r.order = append(r.order, name)
	}
	r.byID[name] = t
	if !r.activated[name] {
		r.deferred[name] = true
	}
	r.invalidateSpecCacheLocked()
}

// ActivateDeferred promotes a deferred tool into the append-only active list so
// subsequent StableSpecs calls include its schema at the tail without mutating
// any earlier tool prefix.
func (r *Registry) ActivateDeferred(name string) bool {
	if name == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[name]; !ok {
		return false
	}
	// If already visible (eagerly registered or previously activated), leave its
	// existing StableSpecs slot untouched so prompt-cache prefix order never shifts.
	if !r.deferred[name] {
		return true
	}
	if r.activated == nil {
		r.activated = make(map[string]bool)
	}
	delete(r.deferred, name)
	if !r.activated[name] {
		r.activated[name] = true
		r.activeOrder = append(r.activeOrder, name)
	}
	r.invalidateSpecCacheLocked()
	return true
}

// DeferIfPresent hides an already-registered built-in tool from StableSpecs
// until ActivateDeferred(name) is called (no-op if already explicitly activated).
func (r *Registry) DeferIfPresent(name string) {
	if name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[name]; !ok {
		return
	}
	if r.activated[name] {
		return
	}
	if r.deferred == nil {
		r.deferred = make(map[string]bool)
	}
	if r.deferred[name] {
		return
	}
	r.deferred[name] = true
	r.invalidateSpecCacheLocked()
}

// IsDeferred reports whether name is registered but currently hidden from StableSpecs.
func (r *Registry) IsDeferred(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.deferred[name]
}

func (r *Registry) Unregister(name string) {
	if r == nil || name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byID[name]; !exists {
		return
	}
	delete(r.byID, name)
	delete(r.deferred, name)
	delete(r.activated, name)
	for i, n := range r.order {
		if n == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	for i, n := range r.activeOrder {
		if n == name {
			r.activeOrder = append(r.activeOrder[:i], r.activeOrder[i+1:]...)
			break
		}
	}
	r.invalidateSpecCacheLocked()
}

// UnregisterWhere removes every tool matching pred.
func (r *Registry) UnregisterWhere(pred func(Tool) bool) int {
	if pred == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	removed := 0
	removedNames := map[string]bool{}
	kept := r.order[:0]
	for _, name := range r.order {
		t := r.byID[name]
		if t != nil && pred(t) {
			delete(r.byID, name)
			delete(r.deferred, name)
			delete(r.activated, name)
			removedNames[name] = true
			removed++
			continue
		}
		kept = append(kept, name)
	}
	r.order = kept
	if len(removedNames) > 0 && len(r.activeOrder) > 0 {
		keptActive := r.activeOrder[:0]
		for _, name := range r.activeOrder {
			if !removedNames[name] {
				keptActive = append(keptActive, name)
			}
		}
		r.activeOrder = keptActive
	}
	if removed > 0 {
		r.invalidateSpecCacheLocked()
	}
	return removed
}

func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.byID[name]
	return t, ok
}

// StableSpecs returns the mode-invariant tool schema list for the primary
// harness loop so switching between auto/plan/ask/bypass never mutates
// the leading req.Tools array and never invalidates the provider KV prompt cache.
// Deferred tools (e.g. asynchronously connected MCP tools) are omitted until
// explicitly promoted via ActivateDeferred, at which point they are appended in
// monotonic activation order at the tail of the slice.
//
// The returned slice and each ToolSpec's InputSchema bytes are deep-copied so
// callers may reorder, filter, or mutate them safely without affecting the
// registry's internal cache.
func (r *Registry) StableSpecs(allowSubagent bool) []llm.ToolSpec {
	shared := r.StableSpecsShared(allowSubagent)
	if len(shared) == 0 {
		return nil
	}
	out := make([]llm.ToolSpec, len(shared))
	for i, spec := range shared {
		if len(spec.InputSchema) > 0 {
			spec.InputSchema = append(json.RawMessage(nil), spec.InputSchema...)
		}
		out[i] = spec
	}
	return out
}

// StableSpecsShared returns an immutable, capacity-capped cached slice of the
// mode-invariant tool schemas. Callers MUST treat both the returned slice and
// every ToolSpec's InputSchema bytes as read-only.
func (r *Registry) StableSpecsShared(allowSubagent bool) []llm.ToolSpec {
	r.mu.RLock()
	if allowSubagent && r.stableCacheTrueOK {
		out := r.stableCacheTrue
		r.mu.RUnlock()
		return out
	}
	if !allowSubagent && r.stableCacheFalseOK {
		out := r.stableCacheFalse
		r.mu.RUnlock()
		return out
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if allowSubagent && r.stableCacheTrueOK {
		return r.stableCacheTrue
	}
	if !allowSubagent && r.stableCacheFalseOK {
		return r.stableCacheFalse
	}
	builtins := make([]llm.ToolSpec, 0, len(r.order))
	var eagerMCP []llm.ToolSpec
	for _, name := range r.order {
		if r.deferred[name] || r.activated[name] {
			continue
		}
		t := r.byID[name]
		if !AllowedInMode(t, "auto", allowSubagent) {
			continue
		}
		spec := llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		}
		if strings.HasPrefix(name, "mcp__") {
			eagerMCP = append(eagerMCP, spec)
		} else {
			builtins = append(builtins, spec)
		}
	}
	if len(eagerMCP) > 1 {
		sort.Slice(eagerMCP, func(i, j int) bool { return eagerMCP[i].Name < eagerMCP[j].Name })
	}
	out := append(builtins, eagerMCP...)
	for _, name := range r.activeOrder {
		if r.deferred[name] {
			continue
		}
		t, ok := r.byID[name]
		if !ok || !AllowedInMode(t, "auto", allowSubagent) {
			continue
		}
		out = append(out, llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		})
	}
	out = out[:len(out):len(out)]
	if allowSubagent {
		r.stableCacheTrue = out
		r.stableCacheTrueOK = true
	} else {
		r.stableCacheFalse = out
		r.stableCacheFalseOK = true
	}
	return out
}

// SpecsForMode returns tool schemas allowed in mode ("auto", "plan", "bypass",
// "ask"; legacy "code" maps to "auto"). Built-in tools retain their
// canonical order while dynamically registered MCP tools are sorted alphabetically
// so concurrent MCP connects/reconnects never churn the prompt cache prefix.
func (r *Registry) SpecsForMode(mode string, allowSubagent bool) []llm.ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	builtins := make([]llm.ToolSpec, 0, len(r.order))
	var mcpSpecs []llm.ToolSpec
	for _, name := range r.order {
		if r.deferred[name] {
			continue
		}
		t := r.byID[name]
		if !AllowedInMode(t, mode, allowSubagent) {
			continue
		}
		spec := llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		}
		if strings.HasPrefix(name, "mcp__") {
			mcpSpecs = append(mcpSpecs, spec)
		} else {
			builtins = append(builtins, spec)
		}
	}
	if len(mcpSpecs) > 1 {
		sort.Slice(mcpSpecs, func(i, j int) bool { return mcpSpecs[i].Name < mcpSpecs[j].Name })
	}
	return append(builtins, mcpSpecs...)
}

// AllowedInMode enforces mode-level capability boundaries deterministically.
func AllowedInMode(t Tool, mode string, allowSubagent bool) bool {
	if t == nil {
		return false
	}
	if t.Name() == "spawn_subagent" && !allowSubagent {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "plan":
		return t.ReadOnly() || t.Name() == "update_plan" || t.Name() == "goal_update" || t.Name() == "mcp_call"
	case "ask", "review": // legacy "review" aliases to strictly read-only "ask"
		return t.ReadOnly() || t.Name() == "mcp_call"
	default: // "auto", "bypass", legacy "code"
		return true
	}
}

// DefaultRegistry builds the standard toolset.
func DefaultRegistry() *Registry {
	r := NewRegistry(
		ReadTool{},
		OutlineTool{},
		ListDirTool{},
		EditTool{},
		MultiEditTool{},
		WriteTool{},
		GlobTool{},
		GrepTool{},
		GitTool{},
		BashTool{},
		BashProcessTool{},
		UpdatePlanTool{},
		GoalUpdateTool{},
		SpawnSubagentTool{},
		LoadSkillTool{},
		WebSearchTool{},
		WebFetchTool{},
		InboxTool{},
		MCPToolSearchTool{},
	)
	r.standard = true
	return r
}
