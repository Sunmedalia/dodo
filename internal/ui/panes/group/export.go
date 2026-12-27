package group

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/atomicfile"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

// Invalidate pending exports even when the user switches away and back.
func (m *Model) setActiveGroupID(id string) {
	if id == m.activeGroupID {
		return
	}
	m.activeGroupID = id
	m.exportGeneration++
	if m.activeModal == modalConfirmExportOverwrite {
		m.activeModal = modalNone
		m.confirmModal = nil
	}
}

func (m *Model) exportMarkdownCmd(groupID, rawPath string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	dest := strings.TrimSpace(rawPath)
	if dest == "" {
		dest = "group-export.md"
	}
	paneUID, generation := m.paneUID, m.exportGeneration
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		md, err := adv.ExportGroupMarkdown(ctx, groupID)
		return groupExportLoadedMsg{paneUID: paneUID, groupID: groupID, generation: generation, path: dest, markdown: md, err: err}
	}
}

func (m *Model) currentExport(ev groupExportLoadedMsg) bool {
	return ev.groupID != "" && ev.groupID == m.activeGroupID && ev.generation == m.exportGeneration
}

func (m *Model) handleExportLoaded(ev groupExportLoadedMsg, ctx pane.Context) {
	if !m.currentExport(ev) {
		return
	}
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Export failed: "+ev.err.Error(), ctx)
		return
	}
	// Workspace discovery may finish while the transcript is loading.
	if !filepath.IsAbs(ev.path) {
		root := strings.TrimSpace(m.workspaceRoot)
		if root == "" {
			root = strings.TrimSpace(m.fileEntriesRoot)
		}
		if root != "" {
			ev.path = filepath.Join(root, ev.path)
		}
	}
	err := createExport(ev.path, ev.markdown)
	if !os.IsExist(err) {
		m.reportExport(ev, err, ctx)
		return
	}
	if info, statErr := os.Lstat(ev.path); statErr != nil || !info.Mode().IsRegular() {
		m.setNotice(kit.ToneError, "Export requires a regular file: "+ev.path, ctx)
		return
	}
	if m.activeModal != modalNone {
		m.setNotice(kit.ToneWarning, "Export needs overwrite confirmation. Close the dialog and retry.", ctx)
		return
	}
	name := ev.groupID
	if m.activeGroup.ID == ev.groupID && m.activeGroup.Name != "" {
		name = m.activeGroup.Name
	}
	m.activeModal = modalConfirmExportOverwrite
	m.confirmModal = kit.NewConfirmModal(m.paneUID+":export_overwrite", "Overwrite Export File?",
		fmt.Sprintf("%s already exists. Overwrite it with #%s transcript?", ev.path, name),
		kit.ConfirmOption{ID: "overwrite", Key: "y", Label: "Overwrite", Tone: kit.ToneWarning, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral})
	m.confirmModal.Data = ev
}

// Create exclusively so a file appearing during export never bypasses confirmation.
func createExport(dest, markdown string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(markdown)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(dest)
	}
	return err
}

func (m *Model) finishExportConfirm(option string, ctx pane.Context) {
	modal := m.confirmModal
	m.activeModal = modalNone
	m.confirmModal = nil
	if option != "overwrite" || modal == nil {
		return
	}
	ev, ok := modal.Data.(groupExportLoadedMsg)
	if !ok || !m.currentExport(ev) {
		return
	}
	// Replace the old inode so a previously shared file cannot retain its permissions.
	m.reportExport(ev, atomicfile.WriteFile(ev.path, []byte(ev.markdown), 0o600), ctx)
}

func (m *Model) reportExport(ev groupExportLoadedMsg, err error, ctx pane.Context) {
	if err != nil {
		if ctx.CopyText != nil {
			ctx.CopyText(ev.markdown)
			m.setNotice(kit.ToneWarning, "Write failed ("+err.Error()+"); copied Markdown to clipboard", ctx)
			return
		}
		m.setNotice(kit.ToneError, "Export write failed: "+err.Error(), ctx)
		return
	}
	m.setNotice(kit.ToneSuccess, "Exported transcript to "+ev.path, ctx)
}
