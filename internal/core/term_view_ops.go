package core

import "dodo/internal/core/termctrl"

// Re-export terminal view snapshot/render DTOs from internal/core/termctrl.
type (
	TermHeaderSnapshot = termctrl.HeaderSnapshot
	TermRenderRequest  = termctrl.RenderRequest
	TermRenderResult   = termctrl.RenderResult
)
