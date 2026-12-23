package tools

import (
	"context"
	"encoding/json"
	"testing"
)

type cacheTestTool struct {
	name string
}

func (t cacheTestTool) Name() string            { return t.name }
func (t cacheTestTool) Description() string     { return "test tool " + t.name }
func (t cacheTestTool) Kind() string            { return "read" }
func (t cacheTestTool) ReadOnly() bool          { return true }
func (t cacheTestTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t cacheTestTool) Execute(context.Context, *ExecContext, json.RawMessage) ToolOutput {
	return ToolOutput{Text: "ok"}
}

func TestRegistryVersionAndStableSpecsCache(t *testing.T) {
	r := NewRegistry()
	if got := r.Version(); got != 0 {
		t.Fatalf("initial Version() = %d, want 0", got)
	}
	if specs := r.StableSpecsShared(true); len(specs) != 0 {
		t.Fatalf("initial StableSpecsShared length = %d, want 0", len(specs))
	}

	v0 := r.Version()
	r.Register(cacheTestTool{name: "alpha"})
	v1 := r.Version()
	if v1 <= v0 {
		t.Fatalf("Register did not bump Version: %d -> %d", v0, v1)
	}

	s1 := r.StableSpecsShared(true)
	s2 := r.StableSpecsShared(true)
	if len(s1) != 1 || s1[0].Name != "alpha" {
		t.Fatalf("unexpected specs after Register: %+v", s1)
	}
	if &s1[0] != &s2[0] {
		t.Fatal("StableSpecsShared did not return cached slice on repeat call")
	}

	// Mutating the slice or InputSchema bytes returned by StableSpecs must NOT corrupt StableSpecsShared.
	copied := r.StableSpecs(true)
	copied[0].Name = "mutated"
	copied[0].InputSchema[0] = 'X'
	cached := r.StableSpecsShared(true)[0]
	if cached.Name != "alpha" {
		t.Fatalf("mutating StableSpecs corrupted cached Name: got %q, want alpha", cached.Name)
	}
	if string(cached.InputSchema) != `{"type":"object"}` {
		t.Fatalf("mutating StableSpecs corrupted cached InputSchema: got %q, want %q", string(cached.InputSchema), `{"type":"object"}`)
	}

	// RegisterDeferred bumps version and hides tool until activated.
	r.RegisterDeferred(cacheTestTool{name: "beta"})
	v2 := r.Version()
	if v2 <= v1 {
		t.Fatalf("RegisterDeferred did not bump Version: %d -> %d", v1, v2)
	}
	if len(r.StableSpecsShared(true)) != 1 {
		t.Fatalf("deferred tool leaked into StableSpecsShared: %+v", r.StableSpecsShared(true))
	}

	// ActivateDeferred bumps version and appends tool.
	if !r.ActivateDeferred("beta") {
		t.Fatal("ActivateDeferred(beta) returned false")
	}
	v3 := r.Version()
	if v3 <= v2 {
		t.Fatalf("ActivateDeferred did not bump Version: %d -> %d", v2, v3)
	}
	if got := r.StableSpecsShared(true); len(got) != 2 || got[1].Name != "beta" {
		t.Fatalf("unexpected specs after ActivateDeferred: %+v", got)
	}

	// DeferIfPresent on an already-deferred tool must be a no-op (no version bump),
	// while deferring an active non-activated tool bumps version.
	r.DeferIfPresent("alpha")
	v4 := r.Version()
	if v4 <= v3 {
		t.Fatalf("DeferIfPresent(alpha) did not bump Version: %d -> %d", v3, v4)
	}
	r.DeferIfPresent("alpha")
	if got := r.Version(); got != v4 {
		t.Fatalf("duplicate DeferIfPresent(alpha) bumped Version: %d -> %d", v4, got)
	}
	if got := r.StableSpecsShared(true); len(got) != 1 || got[0].Name != "beta" {
		t.Fatalf("unexpected specs after DeferIfPresent: %+v", got)
	}

	// Unregister bumps version.
	r.Unregister("beta")
	v5 := r.Version()
	if v5 <= v4 {
		t.Fatalf("Unregister did not bump Version: %d -> %d", v4, v5)
	}
	if got := r.StableSpecsShared(true); len(got) != 0 {
		t.Fatalf("expected empty specs after Unregister, got %+v", got)
	}

	// UnregisterWhere bumps version only when removing at least one tool.
	if removed := r.UnregisterWhere(func(Tool) bool { return false }); removed != 0 {
		t.Fatalf("UnregisterWhere removed = %d, want 0", removed)
	}
	if got := r.Version(); got != v5 {
		t.Fatalf("no-op UnregisterWhere bumped Version: %d -> %d", v5, got)
	}
	if removed := r.UnregisterWhere(func(t Tool) bool { return t.Name() == "alpha" }); removed != 1 {
		t.Fatalf("UnregisterWhere removed = %d, want 1", removed)
	}
	if got := r.Version(); got <= v5 {
		t.Fatalf("UnregisterWhere did not bump Version: %d -> %d", v5, got)
	}
}
