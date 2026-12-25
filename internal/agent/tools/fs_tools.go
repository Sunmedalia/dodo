package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/cmdguard"
)

const (
	defaultReadLimit  = 2000
	maxLineChars      = 2000
	readMaxBytes      = 64 * 1024
	maxReadImageBytes = 5 * 1024 * 1024
	editContextLines  = 3
	editSnippetMax    = 30
)

// ReadTracker remembers the on-disk hash of every file the model has Read (or
// written) in a session, so Edit/Write can refuse blind or stale overwrites.
// A nil tracker disables the read-before-write check.
type ReadTracker struct {
	mu    sync.Mutex
	files map[string]readVersion
}
type readVersion struct {
	hash     [32]byte
	encoding string
}

func NewReadTracker() *ReadTracker { return &ReadTracker{files: make(map[string]readVersion)} }
func (r *ReadTracker) set(path string, h [32]byte, encoding string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.files[path] = readVersion{hash: h, encoding: encoding}
	r.mu.Unlock()
}
func (r *ReadTracker) encoding(path string) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.files[path].encoding
}

// check returns a model-facing error when path was never read or changed since.
func (r *ReadTracker) check(path, rel string, disk [32]byte) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	v, ok := r.files[path]
	r.mu.Unlock()
	if !ok {
		return fmt.Sprintf("%s has not been read yet. Read it first, then retry.", rel)
	}
	if v.hash != disk {
		return fmt.Sprintf("FILE_CHANGED: %s changed on disk since you last read it. Read it again, then retry.", rel)
	}
	return ""
}

// --- Read ---

type ReadTool struct{}

func (ReadTool) Name() string   { return "Read" }
func (ReadTool) Kind() string   { return "read" }
func (ReadTool) ReadOnly() bool { return true }
func (ReadTool) Description() string {
	return "Read a text file or workspace image (PNG, JPEG, WebP, GIF). Text output lines are prefixed with their 1-based line number and a tab. Use offset/limit or around/context to read targeted ranges of large files."
}
func (ReadTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string","description":"Absolute or workspace-relative path"},"encoding":{"type":"string","description":"auto, utf8, utf16le, utf16be, gbk or gb18030"},"around":{"type":"string","description":"Locate a literal string"},"context":{"type":"integer","minimum":0,"maximum":100},"offset":{"type":"integer","description":"1-based line to start from"},"limit":{"type":"integer","description":"Max lines (default 2000)"}},"required":["file_path"]}`)
}

func (ReadTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in readArgs
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" {
		return ToolOutput{IsError: true, Text: `Read requires "file_path".`}
	}
	if spill, ok := scratchSpillPath(ec.ScratchDir, in.FilePath); ok {
		return readSpillFile(ctx, in, spill)
	}
	resolved, rel, errOut := resolveForRead(ctx, ec, in.FilePath, "Read")
	if errOut != nil {
		return *errOut
	}
	if isSupportedImageExt(resolved) {
		return readImageFile(ec, resolved, rel)
	}
	return readPage(ctx, ec, in, resolved, rel)
}

func readSpillFile(ctx context.Context, in readArgs, spill string) ToolOutput {
	base := filepath.Base(spill)
	st, err := os.Stat(spill)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Read %s failed: %v", spill, err)}
	}
	if st.Size() > cmdguard.MaxReadFileBytes {
		if in.Around != "" {
			return ToolOutput{IsError: true, Text: "FILE_TOO_LARGE: use Grep(path=<spill>) then Read with offset/limit."}
		}
		return largePage(ctx, in, spill, base, true)
	}
	data, err := os.ReadFile(spill)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Read %s failed: %v", spill, err)}
	}
	text := strings.ReplaceAll(strings.ToValidUTF8(string(data), "\uFFFD"), "\r\n", "\n")
	if in.Around != "" {
		around := strings.ReplaceAll(in.Around, "\r\n", "\n")
		count := strings.Count(text, around)
		if count != 1 {
			return ToolOutput{IsError: true, Text: fmt.Sprintf("around matched %d times (lines %s); narrow it or use Grep/offset", count, matchLines(text, around, 10))}
		}
		n := 10
		if in.Context != nil {
			n = max(0, min(100, *in.Context))
		}
		line := 1 + strings.Count(text[:strings.Index(text, around)], "\n")
		in.Offset = max(1, line-n)
		in.Limit = line + n - in.Offset + 1 + strings.Count(around, "\n")
	}
	body, _ := formatLines(text, in.Offset, in.Limit)
	return ToolOutput{Title: "Read " + base, Text: body}
}

func readPage(ctx context.Context, ec *ExecContext, in readArgs, resolved, rel string) ToolOutput {
	dt, err := agent.ReadDiskTextAs(ec.Host, resolved, in.Encoding)
	if errors.Is(err, cmdguard.ErrFileTooLarge) && !ec.Host.IsRemote() && (in.Offset > 0 || in.Limit > 0) {
		return largePage(ctx, in, resolved, rel, false)
	}
	if err == nil && !dt.Exists {
		err = os.ErrNotExist
	}
	if err != nil {
		return fileFailure("Read "+rel, err)
	}
	if in.Around != "" {
		in.Around = strings.ReplaceAll(in.Around, "\r\n", "\n")
		count := strings.Count(dt.Text, in.Around)
		if count != 1 {
			if count == 0 {
				return ToolOutput{IsError: true, Text: "around matched 0 times; narrow it or use offset"}
			}
			return ToolOutput{IsError: true, Text: fmt.Sprintf("around matched %d times (lines %s); narrow it or use offset", count, matchLines(dt.Text, in.Around, 10))}
		}
		n := 10
		if in.Context != nil {
			n = max(0, min(100, *in.Context))
		}
		line := 1 + strings.Count(dt.Text[:strings.Index(dt.Text, in.Around)], "\n")
		in.Offset = max(1, line-n)
		in.Limit = line + n - in.Offset + 1 + strings.Count(strings.TrimSuffix(in.Around, "\n"), "\n")
	}
	ec.Reads.set(resolved, dt.Hash, dt.Format.Encoding)
	body, start := formatLines(dt.Text, in.Offset, in.Limit)
	if dt.Format.Encoding != "utf8" || dt.Format.Newline != "lf" {
		body = fmt.Sprintf("[%s | %s]\n%s", dt.Format.Encoding, dt.Format.Newline, body)
	}
	return ToolOutput{
		Title:     "Read " + rel,
		Text:      body,
		Locations: []acp.ToolCallLocation{{Path: resolved, Line: &start}},
	}
}

func isSupportedImageExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func readImageFile(ec *ExecContext, resolved, rel string) ToolOutput {
	raw, err := agent.ReadDiskBytes(ec.Host, resolved, maxReadImageBytes)
	if err == nil && !raw.Exists {
		err = os.ErrNotExist
	}
	if err != nil {
		if errors.Is(err, cmdguard.ErrFileTooLarge) {
			return ToolOutput{
				IsError: true,
				Title:   "Read " + rel,
				Text:    fmt.Sprintf("Read %s failed: image exceeds %d MiB limit.", rel, maxReadImageBytes/(1024*1024)),
			}
		}
		return ToolOutput{IsError: true, Title: "Read " + rel, Text: fmt.Sprintf("Read %s failed: %v", rel, err)}
	}
	mime, ok := detectSupportedImageMIME(raw.Data)
	if !ok {
		return ToolOutput{
			IsError: true,
			Title:   "Read " + rel,
			Text:    fmt.Sprintf("Read %s failed: file does not match a valid PNG, JPEG, WebP, or GIF image signature.", rel),
		}
	}
	w, h, hasDims := decodeImageDimensions(raw.Data, mime)
	summary := fmt.Sprintf("Image %s (%s, %d bytes)", rel, mime, len(raw.Data))
	if hasDims {
		summary = fmt.Sprintf("Image %s (%s, %dx%d, %d bytes)", rel, mime, w, h, len(raw.Data))
	}
	return ToolOutput{
		Title: "Read " + rel,
		Text:  summary,
		Images: []llm.ContentPart{{
			Type:     "image",
			MimeType: mime,
			Data:     base64.StdEncoding.EncodeToString(raw.Data),
		}},
		Locations: []acp.ToolCallLocation{{Path: resolved}},
	}
}

func detectSupportedImageMIME(data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mime, true
	default:
		return "", false
	}
}

func decodeImageDimensions(data []byte, mime string) (int, int, bool) {
	if mime == "image/webp" {
		return parseWebPDimensions(data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

func parseWebPDimensions(data []byte) (int, int, bool) {
	// RIFF....WEBP<chunk-4><size-4><payload...>
	if len(data) < 30 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	chunk := string(data[12:16])
	switch chunk {
	case "VP8X":
		w := 1 + (int(data[24]) | int(data[25])<<8 | int(data[26])<<16)
		h := 1 + (int(data[27]) | int(data[28])<<8 | int(data[29])<<16)
		return w, h, w > 0 && h > 0
	case "VP8 ":
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
		return w, h, w > 0 && h > 0
	case "VP8L":
		if data[20] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h, w > 0 && h > 0
	}
	return 0, 0, false
}

// canAccessOutsideWorkspace reports whether the current execution context is in
// bypass mode on a writable workspace, where external paths can be resolved.
func canAccessOutsideWorkspace(ec *ExecContext) bool {
	return ec != nil && ec.BypassPermissions && ec.Host != nil && !ec.Host.ReadOnly()
}

// Only policy errors halt the turn. Invalid input and ordinary filesystem
// failures remain recoverable by the model.
func pathPolicyMetadata(err error) map[string]any {
	if errors.Is(err, cmdguard.ErrPathOutsideWorkspace) || errors.Is(err, cmdguard.ErrProtectedPath) {
		return map[string]any{"permissionDenied": true}
	}
	return nil
}

// resolveForRead resolves path access and applies sensitive-file checks without
// reading file contents yet.
func resolveForRead(ctx context.Context, ec *ExecContext, path, verb string) (string, string, *ToolOutput) {
	resolved, err := ec.Host.PathGuard().ResolveRead(ctx, ec.Host.WorkspaceRoot(), path)
	rel := ""
	outside := false
	if err != nil && errors.Is(err, cmdguard.ErrPathOutsideWorkspace) {
		if ec != nil && !ec.Host.IsRemote() && len(ec.AllowedReadRoots) > 0 {
			if altResolved, altRel, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, path, false); ok {
				resolved = altResolved
				rel = altRel
				err = nil
			}
		}
	}
	if err != nil && errors.Is(err, cmdguard.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
		extResolved, isOut, extErr := ec.Host.PathGuard().ResolveReadExternal(ctx, ec.Host.WorkspaceRoot(), path)
		if extErr == nil {
			resolved = extResolved
			outside = isOut
			err = nil
		}
	}
	if err != nil {
		return "", "", &ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Text: fmt.Sprintf("%s denied: %v", verb, err)}
	}
	if outside {
		rel = resolved
	}
	if rel == "" {
		rel = relDisplay(displayRoot(ctx, ec), resolved, ec.Host.IsRemote())
	}
	if denied := checkSensitiveRead(ctx, ec, resolved, rel); denied != nil {
		return "", "", denied
	}
	return resolved, rel, nil
}

// openForRead checks workspace access without granting read-before-write
// credit. Only Read should mark the returned disk hash as seen.
func openForRead(ctx context.Context, ec *ExecContext, path, verb string) (string, string, agent.DiskText, *ToolOutput) {
	resolved, rel, errOut := resolveForRead(ctx, ec, path, verb)
	if errOut != nil {
		return "", "", agent.DiskText{}, errOut
	}
	dt, err := agent.ReadDiskTextAs(ec.Host, resolved, ec.Reads.encoding(resolved))
	if err == nil && !dt.Exists {
		err = os.ErrNotExist
	}
	if err != nil {
		return "", "", agent.DiskText{}, &ToolOutput{IsError: true, Title: verb + " " + rel, Text: fmt.Sprintf("%s %s failed: %v", verb, rel, err)}
	}
	return resolved, rel, dt, nil
}

// formatLines renders `%6d\t<line>` for a window of text, bounded by line count
// and readMaxBytes, and appends a paging hint when the window is cut short.
func formatLines(text string, offset, limit int) (string, int) {
	if offset <= 0 {
		offset = 1
	}
	if limit <= 0 || limit > defaultReadLimit {
		limit = defaultReadLimit
	}
	if text == "" {
		return "(empty file)", offset
	}
	return renderLines(text, offset, limit, true), offset
}

// renderLines walks only as far as the requested window. Count remaining
// newlines for Read's paging hint, but skip that scan for Edit snippets.
func renderLines(text string, offset, limit int, paging bool) string {
	var sb strings.Builder
	var digits [20]byte
	end := 0
	for text != "" && end < offset-1 {
		_, text, _ = strings.Cut(text, "\n")
		end++
	}
	if text == "" {
		return fmt.Sprintf("(offset %d is past end of file; file has %d lines)", offset, end)
	}
	for text != "" && limit > 0 {
		line, rest, _ := strings.Cut(text, "\n")
		suffix := ""
		if len(line) > maxLineChars {
			line = validUTF8Prefix(line, maxLineChars)
			suffix = "…"
		}
		num := strconv.AppendInt(digits[:0], int64(end+1), 10)
		pad := max(0, 6-len(num))
		if sb.Len()+pad+len(num)+2+len(line)+len(suffix) > readMaxBytes {
			break
		}
		sb.WriteString("      "[:pad])
		sb.Write(num)
		sb.WriteByte('\t')
		sb.WriteString(line)
		sb.WriteString(suffix)
		sb.WriteByte('\n')
		text = rest
		end++
		limit--
	}
	if paging && text != "" {
		total := end + strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
		fmt.Fprintf(&sb, "\n(showing lines %d-%d of %d; continue with offset=%d)", offset, end, total, end+1)
	}
	return sb.String()
}

func matchLines(text, needle string, max int) string {
	var locs []string
	for off := 0; len(locs) < max; {
		i := strings.Index(text[off:], needle)
		if i < 0 {
			break
		}
		locs = append(locs, fmt.Sprint(strings.Count(text[:off+i], "\n")+1))
		off += i + len(needle)
	}
	return strings.Join(locs, ", ")
}

// displayRoot returns the workspace root with symlinks resolved, so paths that
// PathGuard / ListFiles / Search return (already resolved) render relative.
func displayRoot(ctx context.Context, ec *ExecContext) string {
	root := ec.Host.WorkspaceRoot()
	if real, err := ec.Host.Backend().EvalSymlinks(ctx, root); err == nil && real != "" {
		return real
	}
	return root
}

// checkSensitiveRead applies SensitiveFilePolicy (block / confirm / allow).
func checkSensitiveRead(ctx context.Context, ec *ExecContext, resolved, rel string) *ToolOutput {
	if !cmdguard.IsSensitiveReadPath(rel) || ec.BypassPermissions {
		return nil
	}
	switch ec.SensitiveFilePolicy {
	case "allow":
		return nil
	case "block":
		return &ToolOutput{IsError: true, Metadata: map[string]any{"permissionDenied": true}, Title: "Read blocked: " + rel, Text: fmt.Sprintf("reading sensitive file %s is blocked by policy", rel)}
	}
	rawIn, _ := json.Marshal(map[string]any{"file_path": rel})
	perm, err := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: "native-read-" + sanitizeTag(rel),
			Title:      "Read sensitive file: " + rel,
			Kind:       "read",
			Locations:  []acp.ToolCallLocation{{Path: resolved}},
			RawInput:   rawIn,
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "allow_always", Name: "Allow always (this file)", Kind: acp.PermissionAllowAlways},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	})
	if err != nil || perm.Outcome.Outcome != acp.OutcomeSelected || strings.HasPrefix(perm.Outcome.OptionID, "reject") {
		return &ToolOutput{IsError: true, Metadata: map[string]any{"permissionDenied": true}, Title: "Read rejected: " + rel, Text: fmt.Sprintf("user rejected reading sensitive file %s", rel)}
	}
	return nil
}

// scratchSpillPath reports whether requested names a file inside the local
// scratch directory where truncated tool output is spilled, so the model can
// page through "full output saved to ..." files that live outside the workspace.
func scratchSpillPath(scratchDir, requested string) (string, bool) {
	if strings.TrimSpace(scratchDir) == "" || !filepath.IsAbs(requested) || strings.HasPrefix(filepath.FromSlash(requested), `\\`) {
		return "", false
	}
	base, err := filepath.EvalSymlinks(scratchDir)
	if err != nil {
		return "", false
	}
	target, err := filepath.EvalSymlinks(filepath.Clean(requested))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if info, err := os.Lstat(target); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return target, true
}

// resolveAllowedReadRoot checks whether requested resolves inside any read-only
// allowed root (such as user-level, compat, extra, or symlinked skill directories)
// after canonicalizing symlinks on both the root and target.
func resolveAllowedReadRoot(roots []string, requested string, wantDir bool) (string, string, bool) {
	req := strings.TrimSpace(requested)
	if req == "" || !filepath.IsAbs(req) {
		return "", "", false
	}
	target, err := filepath.EvalSymlinks(filepath.Clean(req))
	if err != nil {
		return "", "", false
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", "", false
	}
	if wantDir && !info.IsDir() {
		return "", "", false
	}
	if !wantDir && !info.Mode().IsRegular() {
		return "", "", false
	}
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		base, err := filepath.EvalSymlinks(filepath.Clean(root))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(base, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		if !wantDir && rel == "." {
			continue
		}
		display := filepath.Base(base)
		if rel != "." {
			display = filepath.ToSlash(filepath.Join(display, rel))
		}
		return target, display, true
	}
	return "", "", false
}
