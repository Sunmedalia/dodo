package tui

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"dodo/internal/clipboard"
	"dodo/internal/core"
)

const (
	maxComposerImages     = 4
	maxAttachmentImgBytes = 10 * 1024 * 1024 // 10 MiB
)

// --- Dragged File / Image Path Attachments ---

type composerAttachment struct {
	Path     string
	Label    string
	MimeType string
	Data     string // base64 for image attachments
	Size     int
	IsImage  bool
	TempFile bool
}

func imageMIMEForPath(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}

func isWindowsDrivePrefix(s string) bool {
	return len(s) >= 3 &&
		((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) &&
		s[1] == ':' &&
		(s[2] == '\\' || s[2] == '/')
}

func looksLikeWindowsPath(s string) bool {
	return isWindowsDrivePrefix(s) || strings.HasPrefix(s, `\\`)
}

func parseFileURIToPathForOS(raw string, goos string) (string, bool) {
	if !strings.HasPrefix(strings.ToLower(raw), "file://") {
		return raw, true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	p := u.Path
	if goos == "windows" {
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			// UNC file://server/share/path -> \\server\share\path
			return `\\` + u.Host + strings.ReplaceAll(p, "/", `\`), true
		}
		// file:///C:/Users/... -> C:\Users\...
		if len(p) >= 3 && p[0] == '/' && isWindowsDrivePrefix(p[1:]) {
			p = p[1:]
		}
		return strings.ReplaceAll(p, "/", `\`), true
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	if p == "" {
		return "", false
	}
	return p, true
}

func stripMatchingOuterQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func resolveExistingDraggedFile(tok string) (string, bool) {
	p, ok := parseFileURIToPathForOS(tok, runtime.GOOS)
	if !ok || p == "" {
		return "", false
	}
	if strings.HasPrefix(p, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || !st.Mode().IsRegular() {
		return "", false
	}
	return filepath.Clean(p), true
}

// parseDraggedPaths parses shell-escaped, quoted, unquoted Windows, or file://
// paths dropped onto the terminal via bracketed paste. Returns nil unless EVERY
// token maps to an existing regular file on disk.
func parseDraggedPaths(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, '\n') {
		return nil
	}
	// Fast path: handle a single unquoted or outer-quoted path directly (natively
	// supports unquoted Windows paths with spaces like C:\Users\Alice\screen shot.png).
	if p, ok := resolveExistingDraggedFile(stripMatchingOuterQuotes(s)); ok {
		return []string{p}
	}

	tokens := splitShellPathTokensForOS(s, runtime.GOOS)
	if len(tokens) == 0 || len(tokens) > 8 {
		return nil
	}
	paths := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		p, ok := resolveExistingDraggedFile(tok)
		if !ok {
			return nil
		}
		paths = append(paths, p)
	}
	return paths
}

func splitShellPathTokensForOS(s string, goos string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	windowsBackslash := goos == "windows"
	tokenIsWin := func(rest string) bool {
		if windowsBackslash {
			return true
		}
		if cur.Len() > 0 && looksLikeWindowsPath(cur.String()) {
			return true
		}
		return looksLikeWindowsPath(rest)
	}

	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if inDouble {
			if r == '"' {
				inDouble = false
			} else if r == '\\' && !tokenIsWin(s[i:]) {
				escaped = true
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\\':
			if tokenIsWin(s[i:]) {
				cur.WriteRune(r)
			} else {
				escaped = true
			}
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case ' ', '\t':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	if inSingle || inDouble || escaped {
		return nil
	}
	flush()
	return out
}

func (c *composerController) tryAttachDraggedPaths(ws *core.Workspace, v *agentPaneView, raw string) bool {
	a := c.a
	paths := parseDraggedPaths(raw)
	if len(paths) == 0 {
		return false
	}
	wsRoot := ""
	if r := workspaceRootOf(a, ws); r != "" {
		wsRoot = filepath.Clean(r)
	}
	v.recordUndo(editKindOther)
	attachedImages := 0
	attachedFiles := 0

	for _, abs := range paths {
		if mime := imageMIMEForPath(abs); mime != "" {
			if err := v.attachImageFile(abs, mime, false); err != nil {
				a.Toast(err.Error())
			} else {
				attachedImages++
			}
			continue
		}
		// Text/code file inside workspace -> insert clean @relpath reference.
		if wsRoot != "" {
			if rel, err := filepath.Rel(wsRoot, abs); err == nil && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
				rel = filepath.ToSlash(rel)
				if v.cursor > 0 && v.input[v.cursor-1] != ' ' && v.input[v.cursor-1] != '\n' {
					v.insertText(" ")
				}
				v.insertText(mentionPath(rel) + " ")
				a.recordMRUFile(wsRoot, rel)
				attachedFiles++
				continue
			}
		}
		// External non-image file -> attach as a removable file chip.
		v.attachments = append(v.attachments, composerAttachment{
			Path:  abs,
			Label: filepath.Base(abs),
		})
		attachedFiles++
	}

	if attachedImages > 0 && attachedFiles > 0 {
		a.Toast(fmt.Sprintf("Attached %d image(s) and %d file(s)", attachedImages, attachedFiles))
	} else if attachedImages > 0 {
		a.Toast(fmt.Sprintf("Attached %d image(s)", attachedImages))
	} else if attachedFiles > 0 {
		a.Toast(fmt.Sprintf("Attached %d file path(s)", attachedFiles))
	}
	return true
}

func (v *agentPaneView) attachImageFile(path, mime string, tempFile bool) error {
	imgCount := 0
	for _, att := range v.attachments {
		if att.IsImage {
			imgCount++
		}
	}
	if imgCount >= maxComposerImages {
		return fmt.Errorf("max %d images per message", maxComposerImages)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("read image failed: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat image failed: %w", err)
	}
	if st.Size() <= 0 {
		return fmt.Errorf("empty image file")
	}
	if st.Size() > maxAttachmentImgBytes {
		return fmt.Errorf("image exceeds 10 MiB limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAttachmentImgBytes+1))
	if err != nil {
		return fmt.Errorf("read image failed: %w", err)
	}
	if len(data) == 0 {
		return fmt.Errorf("empty image file")
	}
	if len(data) > maxAttachmentImgBytes {
		return fmt.Errorf("image exceeds 10 MiB limit")
	}
	detected := clipboard.DetectImageMIME(data)
	if detected == "" {
		return fmt.Errorf("unsupported or invalid image file")
	}
	v.attachments = append(v.attachments, composerAttachment{
		Path:     path,
		Label:    filepath.Base(path),
		MimeType: detected,
		Data:     base64.StdEncoding.EncodeToString(data),
		Size:     len(data),
		IsImage:  true,
		TempFile: tempFile,
	})
	return nil
}

func (v *agentPaneView) attachImageBytes(data []byte, mime string) error {
	imgCount := 0
	for _, att := range v.attachments {
		if att.IsImage {
			imgCount++
		}
	}
	if imgCount >= maxComposerImages {
		return fmt.Errorf("max %d images per message", maxComposerImages)
	}
	if len(data) == 0 || len(data) > maxAttachmentImgBytes {
		return fmt.Errorf("clipboard image empty or exceeds 10 MiB")
	}
	detected := clipboard.DetectImageMIME(data)
	if detected == "" {
		return fmt.Errorf("unsupported or invalid clipboard image")
	}
	ext := ".png"
	switch detected {
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	}
	label := fmt.Sprintf("image-%d%s", imgCount+1, ext)
	v.attachments = append(v.attachments, composerAttachment{
		Label:    label,
		MimeType: detected,
		Data:     base64.StdEncoding.EncodeToString(data),
		Size:     len(data),
		IsImage:  true,
	})
	return nil
}

func (v *agentPaneView) clearAttachments() {
	for _, att := range v.attachments {
		if att.TempFile && att.Path != "" {
			_ = os.Remove(att.Path)
		}
	}
	v.attachments = nil
}

func (v *agentPaneView) removeAttachment(idx int) {
	if idx < 0 || idx >= len(v.attachments) {
		return
	}
	att := v.attachments[idx]
	if att.TempFile && att.Path != "" {
		_ = os.Remove(att.Path)
	}
	v.attachments = append(v.attachments[:idx], v.attachments[idx+1:]...)
}

func (v *agentPaneView) takeCoreImageAttachments() ([]core.ImageAttachment, []string) {
	var images []core.ImageAttachment
	var extraFiles []string
	for _, att := range v.attachments {
		if att.IsImage {
			images = append(images, core.ImageAttachment{
				Path:     att.Path,
				Label:    att.Label,
				MimeType: att.MimeType,
				Data:     att.Data,
			})
		} else if att.Path != "" {
			extraFiles = append(extraFiles, att.Path)
		}
	}
	v.attachments = nil
	return images, extraFiles
}

func (c *composerController) liveAgentView(paneID int) (*core.Workspace, *agentPaneView) {
	a := c.a
	if a.workspaceQueryPort() == nil {
		return nil, nil
	}
	curWS := a.workspaceQueryPort().ActiveWorkspace()
	if curWS == nil {
		return nil, nil
	}
	curPane := a.workspaceQueryPort().WorkspacePane(curWS, paneID)
	if curPane == nil || a.paneDesc(curPane).Kind != core.PaneAgent {
		return nil, nil
	}
	return curWS, a.agentView(paneID)
}

func (c *composerController) applyClipboardPasteText(paneID int, text string) {
	a := c.a
	curWS, av := c.liveAgentView(paneID)
	if curWS == nil || av == nil {
		return
	}
	if !c.tryAttachDraggedPaths(curWS, av, text) {
		av.recordUndo(editKindOther)
		av.insertPastedText(text)
		av.histIdx = -1
		av.desiredCol = -1
		a.agentCtrl.refreshAgentAutocomplete(curWS, av)
	}
}

func (c *composerController) applyClipboardPasteImage(paneID int, data []byte, mime string) {
	a := c.a
	curWS, av := c.liveAgentView(paneID)
	if curWS == nil || av == nil {
		return
	}
	if err := av.attachImageBytes(data, mime); err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Attached clipboard image (%d KB)", max(1, len(data)/1024)))
}

func (c *composerController) pasteClipboardToComposer(ws *core.Workspace, p *core.Pane, v *agentPaneView) {
	a := c.a
	paneID := a.paneDesc(p).ID
	if a.activeClientIsSSH() {
		if text := a.clip.Internal(); text != "" {
			c.applyClipboardPasteText(paneID, text)
		} else {
			a.Toast("Clipboard is empty")
		}
		return
	}
	go func() {
		if data, mime, ok := clipboard.ReadImage(); ok {
			a.Post(func() {
				c.applyClipboardPasteImage(paneID, data, mime)
			})
			return
		}
		if text, _ := a.clip.Read(); text != "" {
			a.Post(func() {
				c.applyClipboardPasteText(paneID, text)
			})
			return
		}
		a.Post(func() {
			a.Toast("Clipboard is empty")
		})
	}()
}

func (c *composerController) applyGroupClipboardPasteText(paneID int, text string) {
	a := c.a
	if a.workspaceQueryPort() == nil {
		return
	}
	curWS := a.workspaceQueryPort().ActiveWorkspace()
	if curWS == nil {
		return
	}
	curPane := a.workspaceQueryPort().WorkspacePane(curWS, paneID)
	if curPane == nil || a.paneDesc(curPane).Kind != core.PaneGroup {
		return
	}
	gv := a.groupCtrl.groupView(paneID)
	if gv.histSearchActive {
		if gv.histSearchInput.Insert(text) {
			gv.histSearchIdx = 0
			c.refreshHistorySearchFor(curWS, &gv.composerBuffer)
		}
		return
	}
	gv.recordUndo(editKindOther)
	gv.insertPastedText(text)
	gv.histIdx = -1
	gv.desiredCol = -1
	a.groupCtrl.updateGroupAutocomplete(curWS, curPane, gv)
}

func (c *composerController) pasteClipboardToGroupComposer(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	a := c.a
	paneID := a.paneDesc(p).ID
	if a.activeClientIsSSH() {
		if text := a.clip.Internal(); text != "" {
			c.applyGroupClipboardPasteText(paneID, text)
		} else {
			a.Toast("Clipboard is empty")
		}
		return
	}
	go func() {
		if text, _ := a.clip.Read(); text != "" {
			a.Post(func() {
				c.applyGroupClipboardPasteText(paneID, text)
			})
			return
		}
		a.Post(func() {
			a.Toast("Clipboard is empty")
		})
	}()
}
