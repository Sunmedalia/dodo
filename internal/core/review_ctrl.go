package core

import (
	"dodo/internal/core/reviewctrl"
	"dodo/internal/workspace"
)

const maxPreviewFileBytes = reviewctrl.MaxPreviewFileBytes

// Re-export review and file controllers from internal/core/reviewctrl for 100% API compatibility.
type (
	ReviewBackend       = reviewctrl.ReviewBackend
	ReviewController    = reviewctrl.ReviewController
	ReviewIssue         = reviewctrl.ReviewIssue
	TreeRow             = reviewctrl.TreeRow
	FilesController     = reviewctrl.FilesController
	FilePreviewSnapshot = reviewctrl.FilePreviewSnapshot
)

var (
	ErrReviewReloading    = reviewctrl.ErrReviewReloading
	ErrCheckoutChanged    = reviewctrl.ErrCheckoutChanged
	ErrCheckoutUnverified = reviewctrl.ErrCheckoutUnverified
	ErrFileChanged        = reviewctrl.ErrFileChanged
)

func NewReviewController(root string, backend ReviewBackend, onChange func()) *ReviewController {
	return reviewctrl.NewReviewController(root, backend, onChange)
}

func NewFilesController(root string, backend workspace.Backend) *FilesController {
	return reviewctrl.NewFilesController(root, backend)
}
