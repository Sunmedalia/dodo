package core

import (
	"strings"

	"dodo/internal/core/groupctx"
	"dodo/internal/group"
)

const (
	groupMaxRefBytes     = groupctx.MaxRefBytes
	groupMaxRefFileBytes = groupctx.MaxRefFileBytes
)

func (d *groupDispatcher) workspaceRootForMember(paneUID string) string {
	if d == nil || d.mgr == nil {
		return ""
	}
	d.mgr.mu.RLock()
	defer d.mgr.mu.RUnlock()
	if uid := strings.TrimSpace(paneUID); uid != "" {
		if ws, _, err := d.mgr.mux().resolveTargetLocked(uid); err == nil && ws != nil {
			return ws.Root
		}
		return ""
	}
	if ws := d.mgr.activeWorkspaceLocked(); ws != nil {
		return ws.Root
	}
	return ""
}

func resolveGroupAttachmentPath(wsRoot, raw string) (absPath, relSlash string, ok bool) {
	return groupctx.ResolveAttachmentPath(wsRoot, raw)
}

func groupFocusPaths(wsRoot string, refs []group.FileRef) []string {
	return groupctx.FocusPaths(wsRoot, refs)
}

func groupFocusPathsWithRanges(wsRoot string, refs []group.FileRef) []string {
	return groupctx.FocusPathsWithRanges(wsRoot, refs)
}

func (d *groupDispatcher) renderReferencedFiles(self group.Member, trigger group.Message, remaining int, metadataOnly bool) string {
	if len(trigger.Attachments) == 0 || remaining <= 0 {
		return ""
	}
	wsRoot := d.workspaceRootForMember(self.PaneUID)
	return groupctx.RenderReferencedFilesWithMode(wsRoot, trigger.Attachments, remaining, metadataOnly)
}

func renderGroupReferencedFiles(wsRoot string, refs []group.FileRef, remaining int) string {
	return groupctx.RenderReferencedFiles(wsRoot, refs, remaining)
}

func renderGroupReferencedFilesWithMode(wsRoot string, refs []group.FileRef, remaining int, metadataOnly bool) string {
	return groupctx.RenderReferencedFilesWithMode(wsRoot, refs, remaining, metadataOnly)
}
