package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/search"
	"dodo/internal/workspace"
)

const (
	globMaxResults   = 200
	grepDefaultLimit = 100
	grepMaxBytes     = 24 * 1024
)

// --- Glob ---

type GlobTool struct{}

func (GlobTool) Name() string   { return "Glob" }
func (GlobTool) Kind() string   { return "search" }
func (GlobTool) ReadOnly() bool { return true }
func (GlobTool) Description() string {
	return "Find files by glob pattern (e.g. **/*.go, src/**/*.{ts,tsx}). Supports {a,b} brace expansion. A pattern without \"/\" matches file names at any depth. Respects ignore rules."
}
func (GlobTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string","description":"Directory to search (default workspace root)"}},"required":["pattern"]}`)
}

func (GlobTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Pattern) == "" {
		return ToolOutput{IsError: true, Text: `Glob requires "pattern".`}
	}
	root := displayRoot(ctx, ec)
	dir, err := ec.Host.PathGuard().ResolveDir(ctx, in.Path)
	outside := false
	if err != nil && !ec.Host.IsRemote() && len(ec.AllowedReadRoots) > 0 && strings.TrimSpace(in.Path) != "" {
		if altDir, _, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, in.Path, true); ok {
			dir = altDir
			err = nil
		}
	}
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
		extDir, isOut, extErr := ec.Host.PathGuard().ResolveDirExternal(ctx, in.Path)
		if extErr == nil {
			dir = extDir
			outside = isOut
			err = nil
		}
	}
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Glob denied: %v", err)}
	}
	if outside {
		if denied := confirmCrossWorkspaceAccess(ctx, ec, "Glob", "search", dir); denied != nil {
			return *denied
		}
	}
	files, err := ec.Host.Backend().ListFiles(ctx, dir)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Glob failed: %v", err)}
	}
	patterns := expandBracesList(strings.TrimPrefix(strings.TrimSpace(in.Pattern), "./"))
	var matched []string
	for _, f := range files {
		rel := relDisplay(dir, f, ec.Host.IsRemote())
		for _, pat := range patterns {
			if globMatch(pat, rel) {
				matched = append(matched, relDisplay(root, f, ec.Host.IsRemote()))
				break
			}
		}
	}
	sort.Strings(matched)
	total := len(matched)
	if total == 0 {
		return ToolOutput{Title: "Glob " + in.Pattern, Text: "No files found."}
	}
	matched = matched[:min(total, globMaxResults)]
	text := strings.Join(matched, "\n")
	if total > globMaxResults {
		text += fmt.Sprintf("\n(%d more; narrow the pattern or path)", total-globMaxResults)
	}
	return ToolOutput{Title: fmt.Sprintf("Glob %s (%d)", in.Pattern, total), Text: text}
}

// globMatch matches a slash-separated relative path against pattern, where
// "**" spans zero or more path segments. Patterns without "/" match the base name.
func globMatch(pattern, name string) bool {
	if !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(name))
		return ok
	}
	return matchSegs(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegs(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if matchSegs(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], segs[0]); !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// --- Grep ---

type GrepTool struct{}

func (GrepTool) Name() string   { return "Grep" }
func (GrepTool) Kind() string   { return "search" }
func (GrepTool) ReadOnly() bool { return true }
func (GrepTool) Description() string {
	return "Search file contents with a regular expression (ripgrep / RE2 syntax). output_mode: files_with_matches (default), content (path:line:text), or count."
}
func (GrepTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Regular expression"},"path":{"type":"string","description":"File or directory to search (default workspace root)"},"glob":{"type":"string","description":"Filter files, e.g. *.go or *.{ts,tsx}"},"ignore_case":{"type":"boolean"},"output_mode":{"type":"string","enum":["files_with_matches","content","count"]},"head_limit":{"type":"integer","description":"Max output entries (default 100)"}},"required":["pattern"]}`)
}

func (GrepTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		Glob       string `json:"glob"`
		IgnoreCase bool   `json:"ignore_case"`
		OutputMode string `json:"output_mode"`
		HeadLimit  int    `json:"head_limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Pattern == "" {
		return ToolOutput{IsError: true, Text: `Grep requires "pattern".`}
	}
	limit := in.HeadLimit
	if limit <= 0 {
		limit = grepDefaultLimit
	}
	root := ec.Host.WorkspaceRoot()
	disp := displayRoot(ctx, ec)
	isRemote := ec.Host.IsRemote()

	// path may name a directory (search root) or a single file (searched directly
	// without scanning sibling files in its parent directory).
	searchRoot, onlyFile := root, ""
	if strings.TrimSpace(in.Path) != "" {
		target, err := ec.Host.PathGuard().ResolveRead(ctx, root, in.Path)
		outside := false
		if err != nil && !isRemote && len(ec.AllowedReadRoots) > 0 {
			if altTarget, _, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, in.Path, false); ok {
				target = altTarget
				err = nil
			} else if altDir, _, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, in.Path, true); ok {
				target = altDir
				err = nil
			}
		}
		if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
			extTarget, isOut, extErr := ec.Host.PathGuard().ResolveReadExternal(ctx, root, in.Path)
			if extErr == nil {
				target = extTarget
				outside = isOut
				err = nil
			}
		}
		if err != nil {
			return ToolOutput{IsError: true, Text: fmt.Sprintf("Grep denied: %v", err)}
		}
		if outside {
			if denied := confirmCrossWorkspaceAccess(ctx, ec, "Grep", "search", target); denied != nil {
				return *denied
			}
		}
		if info, serr := ec.Host.Backend().Stat(ctx, target); serr == nil && !info.IsDir {
			onlyFile = target
		} else {
			searchRoot = target
		}
	}
	opts := search.Options{Regex: true, Case: !in.IgnoreCase, IgnoreCase: in.IgnoreCase, Include: expandBraces(in.Glob)}
	var (
		hits      []search.Hit
		truncated bool
		err       error
	)
	if onlyFile != "" {
		rel := relDisplay(root, onlyFile, isRemote)
		if rel == onlyFile {
			rel = relDisplay(disp, onlyFile, isRemote)
		}
		if ec.SensitiveFilePolicy != "allow" && acp.IsSensitiveReadPath(rel) {
			return ToolOutput{Title: "Grep " + in.Pattern, Text: "No matches found." + withheldNote(1)}
		}
		if !matchesAnyGlob(opts.Include, rel, onlyFile) {
			return ToolOutput{Title: "Grep " + in.Pattern, Text: "No matches found."}
		}
		maxHits := 1
		switch in.OutputMode {
		case "content":
			maxHits = limit
		case "count":
			maxHits = search.Limit
		}
		hits, truncated, err = grepSingleFile(ctx, ec.Host, onlyFile, in.Pattern, opts, maxHits)
		// In single-file files_with_matches mode, maxHits=1 stops as soon as the
		// file is confirmed to match — the file list is complete, not truncated.
		if in.OutputMode != "count" {
			truncated = false
		}
	} else {
		hits, truncated, err = ec.Host.Backend().Search(ctx, searchRoot, in.Pattern, opts, nil)
	}
	if err != nil {
		return ToolOutput{IsError: true, Title: "Grep " + in.Pattern, Text: fmt.Sprintf("Grep failed: %v", err)}
	}

	// Group hits per file, dropping files Read would block or gate.
	var order []string
	byFile := map[string][]search.Hit{}
	withheld := 0
	for _, h := range hits {
		if onlyFile != "" && h.Path != onlyFile {
			continue
		}
		rel := relDisplay(root, h.Path, isRemote)
		if rel == h.Path {
			rel = relDisplay(disp, h.Path, isRemote)
		}
		if ec.SensitiveFilePolicy != "allow" && acp.IsSensitiveReadPath(rel) {
			if _, seen := byFile[rel]; !seen {
				withheld++
				byFile[rel] = nil
			}
			continue
		}
		if _, seen := byFile[rel]; !seen {
			order = append(order, rel)
		}
		byFile[rel] = append(byFile[rel], h)
	}
	if len(order) == 0 {
		return ToolOutput{Title: "Grep " + in.Pattern, Text: "No matches found." + withheldNote(withheld)}
	}

	var sb strings.Builder
	n := 0
	switch in.OutputMode {
	case "content":
		for _, rel := range order {
			seenLines := make(map[int]bool, len(byFile[rel]))
			for _, h := range byFile[rel] {
				if n >= limit {
					break
				}
				if seenLines[h.Line] {
					continue
				}
				seenLines[h.Line] = true
				line := strings.TrimRight(h.Text, "\r\n")
				if len(line) > maxLineChars {
					line = validUTF8Prefix(line, maxLineChars) + "…"
				}
				fmt.Fprintf(&sb, "%s:%d:%s\n", rel, h.Line+1, line)
				n++
			}
		}
	case "count":
		for _, rel := range order[:min(len(order), limit)] {
			fmt.Fprintf(&sb, "%s:%d\n", rel, len(byFile[rel]))
			n++
		}
	default:
		for _, rel := range order[:min(len(order), limit)] {
			sb.WriteString(rel)
			sb.WriteByte('\n')
			n++
		}
	}
	if n >= limit {
		fmt.Fprintf(&sb, "(results capped at head_limit=%d)\n", limit)
	} else if truncated {
		fmt.Fprintf(&sb, "(search truncated at %d total matches; narrow pattern, path, or glob to see all results)\n", search.Limit)
	}
	sb.WriteString(withheldNote(withheld))
	body, spill := ShapeOutput(strings.TrimRight(sb.String(), "\n"), ec.ScratchDir, "grep", grepMaxBytes)
	return ToolOutput{
		Title:     fmt.Sprintf("Grep %s (%d files)", in.Pattern, len(order)),
		Text:      body,
		SpillPath: spill,
	}
}

func grepSingleFile(ctx context.Context, host agent.HostEnv, target, pattern string, opts search.Options, maxHits int) ([]search.Hit, bool, error) {
	re, err := search.CompilePattern(pattern, opts)
	if err != nil {
		return nil, false, err
	}
	if maxHits <= 0 {
		maxHits = search.Limit
	}
	if !host.IsRemote() {
		f, err := os.Open(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, false, nil
			}
			return nil, false, err
		}
		defer f.Close()
		var sniff [8192]byte
		n, rerr := f.Read(sniff[:])
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return nil, false, rerr
		}
		if bytes.IndexByte(sniff[:n], 0) >= 0 {
			return nil, false, nil
		}
		var r io.Reader = bytes.NewReader(sniff[:n])
		if !errors.Is(rerr, io.EOF) {
			r = io.MultiReader(r, f)
		}
		return grepReader(ctx, r, target, re, maxHits)
	}
	_, data, exists, _, err := workspace.OpenDataBounded(host.Backend().FileStore(), target, acp.MaxReadFileBytes)
	if errors.Is(err, workspace.ErrFileTooLarge) {
		err = acp.ErrFileTooLarge
	}
	if err != nil || !exists {
		return nil, false, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, false, nil
	}
	return grepReader(ctx, bytes.NewReader(data), target, re, maxHits)
}

func grepReader(ctx context.Context, r io.Reader, target string, re *regexp.Regexp, maxHits int) ([]search.Hit, bool, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var hits []search.Hit
	truncated := false
	for lineIdx := 0; ; lineIdx++ {
		if lineIdx&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		rawLine, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		if rawLine == "" && errors.Is(err, io.EOF) {
			break
		}
		line := strings.TrimSuffix(rawLine, "\n")
		line = strings.TrimSuffix(line, "\r")
		if lineIdx == 0 {
			line = strings.TrimPrefix(line, "\xef\xbb\xbf")
		}
		if re.MatchString(line) {
			if len(hits) >= maxHits {
				truncated = true
				break
			}
			stored := line
			if len(stored) > maxLineChars {
				stored = validUTF8Prefix(stored, maxLineChars) + "…"
			}
			hits = append(hits, search.Hit{
				Path: target,
				Line: lineIdx,
				Text: stored,
			})
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	return hits, truncated, nil
}

func matchesAnyGlob(include, rel, abs string) bool {
	include = strings.TrimSpace(include)
	if include == "" {
		return true
	}
	slashRel := filepath.ToSlash(rel)
	base := path.Base(filepath.ToSlash(abs))
	for _, raw := range strings.Split(include, ",") {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if globMatch(pat, slashRel) || globMatch(pat, base) {
			return true
		}
	}
	return false
}

func withheldNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("\n(matches in %d sensitive file(s) withheld by policy)", n)
}

const maxBraceExpansions = 64

// expandBraces turns patterns like "{src,pkg}/*.{ts,tsx}" into the
// comma-separated include list understood by search.Options.Include.
func expandBraces(glob string) string {
	glob = strings.TrimSpace(glob)
	if glob == "" {
		return ""
	}
	return strings.Join(expandBracesList(glob), ",")
}

// expandBracesList recursively expands one or more {a,b} brace groups (including
// nested groups), bounded by maxBraceExpansions to avoid combinatorial blowup.
func expandBracesList(pattern string) []string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil
	}
	open, closeIdx, alts, ok := findExpandableBrace(pattern)
	if !ok {
		return []string{pattern}
	}
	prefix := pattern[:open]
	suffix := pattern[closeIdx+1:]
	out := make([]string, 0, len(alts))
	seen := make(map[string]struct{}, len(alts))
	for _, alt := range alts {
		if len(out) >= maxBraceExpansions {
			break
		}
		expanded := expandBracesList(prefix + alt + suffix)
		for _, item := range expanded {
			if _, dup := seen[item]; dup {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
			if len(out) >= maxBraceExpansions {
				break
			}
		}
	}
	return out
}

// findExpandableBrace finds the first balanced `{a,b,...}` containing at least
// one top-level comma (handling nested braces cleanly).
func findExpandableBrace(s string) (open, closeIdx int, alts []string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] != '{' {
			continue
		}
		depth := 0
		var parts []string
		segStart := i + 1
		foundClose := -1
		for j := i; j < len(s); j++ {
			if s[j] == '\\' && j+1 < len(s) {
				j++
				continue
			}
			switch s[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					parts = append(parts, s[segStart:j])
					foundClose = j
				}
			case ',':
				if depth == 1 {
					parts = append(parts, s[segStart:j])
					segStart = j + 1
				}
			}
			if foundClose >= 0 {
				break
			}
		}
		if foundClose < 0 {
			return -1, -1, nil, false
		}
		if len(parts) >= 2 {
			return i, foundClose, parts, true
		}
		i = foundClose
	}
	return -1, -1, nil, false
}
