package harness

import (
	"dodo/internal/agent/hooks"
	"dodo/internal/textutil"
)

// HookDecision aliases hooks.HookDecision so standalone callers can run lifecycle
// hooks via internal/agent/hooks without importing harness.Session.
type HookDecision = hooks.HookDecision

// HookRunner aliases hooks.HookRunner.
type HookRunner = hooks.HookRunner

// NewHookRunner constructs a deterministic lifecycle hook runner.
var NewHookRunner = hooks.NewHookRunner

func firstNonEmpty(vals ...string) string {
	return textutil.FirstNonEmpty(vals...)
}
