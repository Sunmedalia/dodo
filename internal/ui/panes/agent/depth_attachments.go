package agent

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/clipboard"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
)

func (m *Model) addImageAttachment(att appport.PromptAttachment, ctx pane.Context) bool {
	m.syncRemovedImageAttachments()
	if len(m.depth.pendingImages) >= maxComposerImages {
		m.setNotice(fmt.Sprintf("Max %d images per message", maxComposerImages), kit.ToneWarning, ctx)
		return false
	}
	m.depth.nextImgID++
	base := strings.TrimSpace(att.Label)
	if base == "" {
		base = fmt.Sprintf("image-%d.png", m.depth.nextImgID)
	}
	// Prefix with monotonic ID so duplicate basenames (e.g. two screen.png files)
	// never collide in composer chips or leak after deleting one chip.
	att.Label = fmt.Sprintf("#%d:%s", m.depth.nextImgID, base)
	chip := "img" + att.Label
	m.depth.pendingImages = append(m.depth.pendingImages, att)
	m.composer.AddAttachment(chip)
	m.setNotice("Attached "+base, kit.ToneSuccess, ctx)
	return true
}

func (m *Model) syncRemovedImageAttachments() {
	if len(m.depth.pendingImages) == 0 {
		return
	}
	kept := m.depth.pendingImages[:0]
	for _, img := range m.depth.pendingImages {
		if slices.Contains(m.composer.Attachments, "img"+img.Label) || slices.Contains(m.composer.Attachments, "img:"+img.Label) {
			kept = append(kept, img)
		}
	}
	m.depth.pendingImages = kept
}

func parseDroppedPathToken(tok string) (string, bool) {
	clean := strings.TrimSpace(tok)
	if clean == "" {
		return "", false
	}
	if len(clean) >= 2 && ((clean[0] == '\'' && clean[len(clean)-1] == '\'') || (clean[0] == '"' && clean[len(clean)-1] == '"')) {
		clean = clean[1 : len(clean)-1]
	}
	if strings.HasPrefix(strings.ToLower(clean), "file://") {
		if u, err := url.Parse(clean); err == nil {
			decoded, err := url.PathUnescape(u.Path)
			if err != nil {
				decoded = u.Path
			}
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				clean = `\\` + u.Host + strings.ReplaceAll(decoded, "/", `\`)
			} else if len(decoded) >= 3 && decoded[0] == '/' && ((decoded[1] >= 'A' && decoded[1] <= 'Z') || (decoded[1] >= 'a' && decoded[1] <= 'z')) && decoded[2] == ':' {
				clean = strings.ReplaceAll(decoded[1:], "/", `\`)
			} else {
				clean = decoded
			}
		}
	} else {
		clean = strings.ReplaceAll(clean, `\ `, " ")
	}
	if strings.HasPrefix(clean, "~/") || clean == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if clean == "~" {
				clean = home
			} else {
				clean = filepath.Join(home, clean[2:])
			}
		}
	}
	isWinAbs := len(clean) >= 3 && ((clean[0] >= 'A' && clean[0] <= 'Z') || (clean[0] >= 'a' && clean[0] <= 'z')) && clean[1] == ':' && (clean[2] == '\\' || clean[2] == '/')
	isUNC := strings.HasPrefix(clean, `\\`)
	if !filepath.IsAbs(clean) && !isWinAbs && !isUNC {
		return "", false
	}
	return clean, true
}

func resolveExistingRegularFile(raw string) (string, os.FileInfo, bool) {
	clean, ok := parseDroppedPathToken(raw)
	if !ok {
		return "", nil, false
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return "", nil, false
	}
	return filepath.Clean(clean), info, true
}

func (m *Model) tryAttachDroppedPaths(raw string, ctx pane.Context) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	type resolvedDrop struct {
		path  string
		size  int64
		isImg bool
	}
	var drops []resolvedDrop

	// Fast-path: single unquoted or outer-quoted file path (supports paths with spaces).
	if !strings.ContainsRune(trimmed, '\n') {
		if clean, info, ok := resolveExistingRegularFile(trimmed); ok {
			ext := strings.ToLower(filepath.Ext(clean))
			_, isImg := imageExts[ext]
			drops = []resolvedDrop{{path: clean, size: info.Size(), isImg: isImg}}
		}
	}

	if len(drops) == 0 {
		var candidates []string
		if strings.ContainsRune(trimmed, '\n') {
			for _, ln := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
				if strings.TrimSpace(ln) != "" {
					candidates = append(candidates, ln)
				}
			}
		} else {
			candidates = textutil.ParseShellArgs(trimmed)
		}
		if len(candidates) == 0 || len(candidates) > 8 {
			return false
		}
		for _, cand := range candidates {
			clean, info, ok := resolveExistingRegularFile(cand)
			if !ok {
				return false
			}
			ext := strings.ToLower(filepath.Ext(clean))
			_, isImg := imageExts[ext]
			drops = append(drops, resolvedDrop{path: clean, size: info.Size(), isImg: isImg})
		}
	}
	if len(drops) == 0 {
		return false
	}

	wsRoot := strings.TrimSpace(m.depth.workspaceRoot)
	if wsRoot != "" {
		wsRoot = filepath.Clean(wsRoot)
	}
	attachedImages := 0
	attachedFiles := 0

	for _, d := range drops {
		if d.isImg {
			if d.size <= 0 {
				m.setNotice("Empty image file: "+filepath.Base(d.path), kit.ToneWarning, ctx)
				continue
			}
			if d.size > maxAttachmentImgBytes {
				m.setNotice("Image exceeds 10 MiB limit: "+filepath.Base(d.path), kit.ToneWarning, ctx)
				continue
			}
			f, err := os.Open(d.path)
			if err != nil {
				continue
			}
			data, rerr := io.ReadAll(io.LimitReader(f, maxAttachmentImgBytes+1))
			_ = f.Close()
			if rerr != nil || len(data) == 0 || len(data) > maxAttachmentImgBytes {
				continue
			}
			detected := clipboard.DetectImageMIME(data)
			if detected == "" {
				m.setNotice("Unsupported or invalid image: "+filepath.Base(d.path), kit.ToneWarning, ctx)
				continue
			}
			if m.addImageAttachment(appport.PromptAttachment{
				MimeType: detected,
				Data:     base64.StdEncoding.EncodeToString(data),
				Path:     d.path,
				Label:    filepath.Base(d.path),
			}, ctx) {
				attachedImages++
			}
			continue
		}
		// Workspace-local non-image file -> insert clean inline @relpath mention.
		if wsRoot != "" {
			if rel, err := filepath.Rel(wsRoot, d.path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
				rel = filepath.ToSlash(rel)
				mention := "@" + rel + " "
				if strings.ContainsAny(rel, " \t") {
					mention = `@"` + rel + `" `
				}
				cur := m.composer.FullText()
				if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
					mention = " " + mention
				}
				m.composer.Insert(mention)
				m.recordLocalMRUFile(rel)
				if ctx.HostAction != nil {
					ctx.HostAction(pane.HostAction{Kind: "mru_file", Target: rel})
				}
				attachedFiles++
				continue
			}
		}
		m.composer.AddAttachment(d.path)
		attachedFiles++
	}
	if attachedImages > 0 && attachedFiles > 0 {
		m.setNotice(fmt.Sprintf("Attached %d image(s) and %d file(s)", attachedImages, attachedFiles), kit.ToneInfo, ctx)
	} else if attachedFiles == 1 && attachedImages == 0 {
		m.setNotice("Attached "+filepath.Base(drops[0].path), kit.ToneInfo, ctx)
	} else if attachedFiles > 1 && attachedImages == 0 {
		m.setNotice(fmt.Sprintf("Attached %d dropped files", attachedFiles), kit.ToneInfo, ctx)
	}
	return true
}

func (m *Model) readClipboardImageCmd() uirt.Cmd {
	reader := m.depth.clipboardImageFn
	return func(ctx context.Context) uirt.Msg {
		var (
			data []byte
			mime string
			err  error
		)
		if reader != nil {
			data, mime, err = reader()
		} else {
			if strings.TrimSpace(os.Getenv("SSH_TTY")) != "" || strings.TrimSpace(os.Getenv("SSH_CONNECTION")) != "" {
				return clipboardImageMsg{err: fmt.Errorf("local clipboard unavailable over SSH — paste text or drop a file")}
			}
			if ctx == nil {
				ctx = context.Background()
			}
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			data, mime, err = readSystemClipboardImage(callCtx)
			if err != nil || len(data) == 0 {
				if txt, terr := readSystemClipboardText(callCtx); terr == nil && strings.TrimSpace(txt) != "" {
					return clipboardTextMsg{text: txt}
				}
			}
		}
		if err != nil {
			return clipboardImageMsg{err: err}
		}
		if len(data) == 0 {
			return clipboardImageMsg{err: fmt.Errorf("clipboard does not contain an image")}
		}
		if len(data) > maxAttachmentImgBytes {
			return clipboardImageMsg{err: fmt.Errorf("clipboard image exceeds 10 MiB limit")}
		}
		if detected := clipboard.DetectImageMIME(data); detected != "" {
			mime = detected
		} else if mime == "" {
			return clipboardImageMsg{err: fmt.Errorf("clipboard image format unsupported")}
		}
		return clipboardImageMsg{
			att: appport.PromptAttachment{
				MimeType: mime,
				Data:     base64.StdEncoding.EncodeToString(data),
			},
		}
	}
}

func readSystemClipboardText(ctx context.Context) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.CommandContext(ctx, "pbpaste").Output()
		return string(out), err
	case "windows":
		out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command", "Get-Clipboard -Raw").Output()
		return string(out), err
	default:
		if wl, err := exec.LookPath("wl-paste"); err == nil {
			if out, err := exec.CommandContext(ctx, wl, "--no-newline").Output(); err == nil {
				return string(out), nil
			}
		}
		if xclip, err := exec.LookPath("xclip"); err == nil {
			if out, err := exec.CommandContext(ctx, xclip, "-selection", "clipboard", "-o").Output(); err == nil {
				return string(out), nil
			}
		}
		return "", fmt.Errorf("no clipboard text utility found")
	}
}

func readSystemClipboardImage(ctx context.Context) ([]byte, string, error) {
	switch runtime.GOOS {
	case "darwin":
		if pngpaste, err := exec.LookPath("pngpaste"); err == nil {
			out, err := exec.CommandContext(ctx, pngpaste, "-").Output()
			if err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		tmp, err := os.CreateTemp("", "dodo-clip-*.png")
		if err != nil {
			return nil, "", err
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(tmpPath)
		script := fmt.Sprintf(`try
set f to open for access POSIX file %q with write permission
write (the clipboard as «class PNGf») to f
close access f
on error errMsg
error errMsg
end try`, tmpPath)
		if err := exec.CommandContext(ctx, "osascript", "-e", script).Run(); err != nil {
			return nil, "", fmt.Errorf("no PNG image in clipboard")
		}
		data, err := os.ReadFile(tmpPath)
		return data, "image/png", err
	case "windows":
		tmp, err := os.CreateTemp("", "dodo-clip-*.png")
		if err != nil {
			return nil, "", err
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(tmpPath)
		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; $img = [Windows.Forms.Clipboard]::GetImage(); if ($img -eq $null) { exit 1 }; $img.Save('%s', [System.Drawing.Imaging.ImageFormat]::Png)`, strings.ReplaceAll(tmpPath, "'", "''"))
		if err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", ps).Run(); err != nil {
			return nil, "", fmt.Errorf("no PNG image in clipboard")
		}
		data, err := os.ReadFile(tmpPath)
		return data, "image/png", err
	default:
		if wl, err := exec.LookPath("wl-paste"); err == nil {
			if out, err := exec.CommandContext(ctx, wl, "--type", "image/png").Output(); err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		if xclip, err := exec.LookPath("xclip"); err == nil {
			if out, err := exec.CommandContext(ctx, xclip, "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(out) > 0 {
				return out, "image/png", nil
			}
		}
		return nil, "", fmt.Errorf("no clipboard image utility found")
	}
}
