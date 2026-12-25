package core

import "dodo/internal/core/termctrl"

// Re-export terminal Copy Mode and Quick-Hint DTOs from internal/core/termctrl.
type (
	TermCopyState        = termctrl.CopyState
	TermCopyWordMotion   = termctrl.CopyWordMotion
	TermSearchMatch      = termctrl.SearchMatch
	TermCopySearchResult = termctrl.CopySearchResult
	TermHintsSnapshot    = termctrl.HintsSnapshot
)

const (
	TermCopyLineFirstNonBlank = termctrl.CopyLineFirstNonBlank
	TermCopyLineEnd           = termctrl.CopyLineEnd
	TermCopyWordForward       = termctrl.CopyWordForward
	TermCopyWordBackward      = termctrl.CopyWordBackward
	TermCopyWordEnd           = termctrl.CopyWordEnd
)
