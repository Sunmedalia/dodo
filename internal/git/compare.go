package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type Comparison struct {
	Root, Path, Old, New, OldLabel, NewLabel, Patch string
	Binary                                          bool
}

func Compare(ctx context.Context, root string, f File, staged bool) (Comparison, error) {
	c := Comparison{Root: root, Path: f.Path, OldLabel: "INDEX", NewLabel: "WORKTREE"}
	read := func(spec string) (string, error) { return Run(ctx, root, "show", spec) }
	var err error
	if staged {
		c.OldLabel, c.NewLabel = "HEAD", "INDEX"
		oldPath := f.Path
		if f.OldPath != "" {
			oldPath = f.OldPath
		}
		if f.Index != "A" && !f.Untracked() {
			c.Old, err = read("HEAD:" + oldPath)
			if err != nil {
				return c, err
			}
		}
		if f.Index != "D" && !f.Untracked() {
			c.New, err = read(":0:" + f.Path)
		}
	} else {
		if f.Conflicted() {
			c.OldLabel = "OURS"
			stages, e := Run(ctx, root, "ls-files", "--stage", "-z", "--", f.Path)
			if e != nil {
				return c, e
			}
			for _, entry := range strings.Split(stages, "\x00") {
				meta, _, _ := strings.Cut(entry, "\t")
				fields := strings.Fields(meta)
				if len(fields) == 3 && fields[2] == "2" {
					c.Old, err = read(":2:" + f.Path)
					break
				}
			}
		} else if !f.Untracked() && f.Index != "D" {
			c.Old, err = read(":0:" + f.Path)
		}
		if err != nil {
			return c, err
		}
		path := filepath.Join(root, f.Path)
		info, e := os.Lstat(path)
		if e == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				c.New, err = os.Readlink(path)
			} else {
				var data []byte
				data, err = os.ReadFile(path)
				c.New = string(data)
			}
		} else if !os.IsNotExist(e) {
			err = e
		}
	}
	if err != nil {
		return c, err
	}
	return finishComparison(ctx, c)
}

func finishComparison(ctx context.Context, c Comparison) (Comparison, error) {
	c.Binary = !utf8.ValidString(c.Old) || !utf8.ValidString(c.New) || strings.ContainsRune(c.Old, 0) || strings.ContainsRune(c.New, 0)
	if c.Binary {
		return c, nil
	}
	c.Old = normalizeText(c.Old)
	c.New = normalizeText(c.New)
	if patch, ok := buildUnifiedPatch(c.Old, c.New, c.Path, 3); ok {
		c.Patch = patch
		return c, nil
	}
	dir, e := os.MkdirTemp("", "dodo-compare-*")
	if e != nil {
		return c, e
	}
	defer os.RemoveAll(dir)
	left, right := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	if e = os.WriteFile(left, []byte(c.Old), 0600); e != nil {
		return c, e
	}
	if e = os.WriteFile(right, []byte(c.New), 0600); e != nil {
		return c, e
	}
	cmd := gitCommand(ctx, "diff", "--no-index", "--no-ext-diff", "--no-color", "--no-textconv", "--unified=3", "--", left, right)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	e = cmd.Run()
	var exit *exec.ExitError
	if e != nil && !(errors.As(e, &exit) && exit.ExitCode() == 1) {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return c, fmt.Errorf("git compare: %s (%w)", msg, e)
	}
	c.Patch = stdout.String()
	return c, nil
}

func splitPatchLines(s string) (lines []string, hasTrailingNewline bool) {
	if s == "" {
		return nil, true
	}
	hasTrailingNewline = strings.HasSuffix(s, "\n")
	trimmed := strings.TrimSuffix(s, "\n")
	return strings.Split(trimmed, "\n"), hasTrailingNewline
}

// buildUnifiedPatch computes a unified diff in-process using myersLineOps so
// normal comparisons avoid temp files and spawning a git diff subprocess.
// Returns (patch, false) if the diff exceeds maxMyersD.
func buildUnifiedPatch(oldText, newText, path string, contextLines int) (string, bool) {
	if oldText == newText {
		return "", true
	}
	if contextLines < 0 {
		contextLines = 3
	}
	oldLines, oldTrailingNL := splitPatchLines(oldText)
	newLines, newTrailingNL := splitPatchLines(newText)

	pre := 0
	for pre < len(oldLines) && pre < len(newLines) && oldLines[pre] == newLines[pre] {
		pre++
	}
	suf := 0
	for suf < len(oldLines)-pre && suf < len(newLines)-pre &&
		oldLines[len(oldLines)-1-suf] == newLines[len(newLines)-1-suf] {
		suf++
	}

	midOld := oldLines[pre : len(oldLines)-suf]
	midNew := newLines[pre : len(newLines)-suf]
	var midOps []diffOp
	if len(midOld) > 0 || len(midNew) > 0 {
		var ok bool
		midOps, ok = myersLineOps(midOld, midNew)
		if !ok {
			return "", false
		}
	} else if oldTrailingNL != newTrailingNL && len(oldLines) > 0 && len(newLines) > 0 {
		// Trailing newline changed on an otherwise identical last line: turn the
		// last common line into a delete+insert pair like `git diff`.
		if suf > 0 {
			suf--
		} else if pre > 0 {
			pre--
		}
		midOps = []diffOp{opDelete, opInsert}
	}

	type patchLine struct {
		op     diffOp
		text   string
		oldIdx int // 1-based; 0 if insert
		newIdx int // 1-based; 0 if delete
	}
	all := make([]patchLine, 0, len(oldLines)+len(newLines))
	oi, ni := 0, 0
	for i := 0; i < pre; i++ {
		oi++
		ni++
		all = append(all, patchLine{op: opEqual, text: oldLines[i], oldIdx: oi, newIdx: ni})
	}
	for _, op := range midOps {
		switch op {
		case opEqual:
			oi++
			ni++
			all = append(all, patchLine{op: opEqual, text: oldLines[oi-1], oldIdx: oi, newIdx: ni})
		case opDelete:
			oi++
			all = append(all, patchLine{op: opDelete, text: oldLines[oi-1], oldIdx: oi})
		case opInsert:
			ni++
			all = append(all, patchLine{op: opInsert, text: newLines[ni-1], newIdx: ni})
		}
	}
	for i := len(oldLines) - suf; i < len(oldLines); i++ {
		oi++
		ni++
		all = append(all, patchLine{op: opEqual, text: oldLines[i], oldIdx: oi, newIdx: ni})
	}

	type hunkRange struct{ start, end int }
	var hunks []hunkRange
	for i, pl := range all {
		if pl.op == opEqual {
			continue
		}
		hs := max(0, i-contextLines)
		he := min(len(all), i+contextLines+1)
		if len(hunks) > 0 && hs <= hunks[len(hunks)-1].end {
			if he > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = he
			}
		} else {
			hunks = append(hunks, hunkRange{start: hs, end: he})
		}
	}
	if len(hunks) == 0 {
		return "", true
	}

	var sb strings.Builder
	oldHeader := "--- a/" + path
	if len(oldLines) == 0 {
		oldHeader = "--- /dev/null"
	}
	newHeader := "+++ b/" + path
	if len(newLines) == 0 {
		newHeader = "+++ /dev/null"
	}
	sb.WriteString(oldHeader)
	sb.WriteByte('\n')
	sb.WriteString(newHeader)
	sb.WriteByte('\n')

	for _, h := range hunks {
		var oldStart, oldCount, newStart, newCount int
		for _, pl := range all[h.start:h.end] {
			if pl.op != opInsert {
				if oldCount == 0 {
					oldStart = pl.oldIdx
				}
				oldCount++
			}
			if pl.op != opDelete {
				if newCount == 0 {
					newStart = pl.newIdx
				}
				newCount++
			}
		}
		if oldCount == 0 && h.start > 0 {
			oldStart = all[h.start-1].oldIdx
		}
		if newCount == 0 && h.start > 0 {
			newStart = all[h.start-1].newIdx
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, pl := range all[h.start:h.end] {
			switch pl.op {
			case opEqual:
				sb.WriteByte(' ')
				sb.WriteString(pl.text)
				sb.WriteByte('\n')
				if (!oldTrailingNL && pl.oldIdx == len(oldLines)) || (!newTrailingNL && pl.newIdx == len(newLines)) {
					sb.WriteString("\\ No newline at end of file\n")
				}
			case opDelete:
				sb.WriteByte('-')
				sb.WriteString(pl.text)
				sb.WriteByte('\n')
				if !oldTrailingNL && pl.oldIdx == len(oldLines) {
					sb.WriteString("\\ No newline at end of file\n")
				}
			case opInsert:
				sb.WriteByte('+')
				sb.WriteString(pl.text)
				sb.WriteByte('\n')
				if !newTrailingNL && pl.newIdx == len(newLines) {
					sb.WriteString("\\ No newline at end of file\n")
				}
			}
		}
	}
	return sb.String(), true
}
func normalizeText(s string) string {
	return strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n")
}
