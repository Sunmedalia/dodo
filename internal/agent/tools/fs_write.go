package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/cmdguard"
	"dodo/internal/workspace"
)

// --- Edit ---

type EditTool struct{}

func (EditTool) Name() string   { return "Edit" }
func (EditTool) Kind() string   { return "edit" }
func (EditTool) ReadOnly() bool { return false }
func (EditTool) Description() string {
	return "Replace an exact string in a file. The file must have been Read first. old_string must match exactly (including indentation) and be unique unless replace_all is true."
}
func (EditTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"expected_hash":{"type":"string"},"old_string":{"type":"string","description":"Exact text to replace"},"new_string":{"type":"string","description":"Replacement text"},"replace_all":{"type":"boolean","description":"Replace every occurrence (default false)"}},"required":["file_path","old_string","new_string"]}`)
}

type replacement struct {
	OldString  string  `json:"old_string"`
	NewString  *string `json:"new_string"`
	ReplaceAll bool    `json:"replace_all"`
}

func (EditTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath     string `json:"file_path"`
		ExpectedHash string `json:"expected_hash"`
		replacement
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || in.OldString == "" || in.NewString == nil {
		return ToolOutput{IsError: true, Text: `Edit requires "file_path", non-empty "old_string" and "new_string".`}
	}
	return applyEdits(ctx, ec, "Edit", in.FilePath, in.ExpectedHash, []replacement{in.replacement})
}

type MultiEditTool struct{}

func (MultiEditTool) Name() string   { return "MultiEdit" }
func (MultiEditTool) Kind() string   { return "edit" }
func (MultiEditTool) ReadOnly() bool { return false }
func (MultiEditTool) Description() string {
	return "Apply up to 32 exact Edits to one previously Read file in order. Each sees earlier changes. A failed match cancels the whole batch. Saves once."
}
func (MultiEditTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"expected_hash":{"type":"string"},"edits":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"object","properties":{"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}},"required":["old_string","new_string"]}}},"required":["file_path","edits"]}`)
}
func (MultiEditTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath     string        `json:"file_path"`
		ExpectedHash string        `json:"expected_hash"`
		Edits        []replacement `json:"edits"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || len(in.Edits) < 1 || len(in.Edits) > 32 {
		return ToolOutput{IsError: true, Text: "MultiEdit requires file_path and 1-32 edits."}
	}
	return applyEdits(ctx, ec, "MultiEdit", in.FilePath, in.ExpectedHash, in.Edits)
}

func applyEdits(ctx context.Context, ec *ExecContext, verb, path, expectedHash string, edits []replacement) ToolOutput {
	resolved, rel, dt, outside, errOut := openForWrite(ctx, ec, path, verb)
	if errOut != nil {
		return *errOut
	}
	fail := func(msg string) ToolOutput { return ToolOutput{IsError: true, Title: verb + " " + rel, Text: msg} }
	if !dt.Exists {
		return fail(fmt.Sprintf("FILE_NOT_FOUND: %s does not exist; use Write to create it.", rel))
	}
	if msg := ec.Reads.check(resolved, rel, dt.Hash); msg != "" {
		return fail(msg)
	}
	if expectedHash != "" && !strings.EqualFold(expectedHash, fmt.Sprintf("%x", dt.Hash)) {
		return fail("FILE_CHANGED: expected_hash mismatch; Read again.")
	}
	format := dt.Format
	updated := dt.Text
	var (
		total  int
		ranges []editLineRange
		notes  []string
	)
	for i, e := range edits {
		if err := ctx.Err(); err != nil {
			return fail(err.Error())
		}
		if e.OldString == "" || e.NewString == nil {
			return fail(fmt.Sprintf("Edit %d requires non-empty old_string and explicit new_string.", i+1))
		}
		oldS := strings.ReplaceAll(e.OldString, "\r\n", "\n")
		newS := strings.ReplaceAll(*e.NewString, "\r\n", "\n")
		if oldS == newS {
			return fail(fmt.Sprintf("Edit %d: old_string and new_string are identical.", i+1))
		}
		m := resolveEditMatch(updated, oldS, newS, e.ReplaceAll)
		if !m.matched {
			if m.ambiguousCount > 1 {
				return fail(fmt.Sprintf("EDIT_AMBIGUOUS: Edit %d: old_string matches %d times in %s (lines %s). Add surrounding context to make it unique, or set replace_all=true.", i+1, m.ambiguousCount, rel, m.ambiguousLines) + candidateContext(updated, m.ambiguousLines))
			}
			msg := fmt.Sprintf("EDIT_NOT_FOUND: Edit %d: old_string not found in %s. Read the file and copy the exact text.", i+1, rel)
			if diag := findClosestMatchDiagnostic(updated, oldS); diag != "" {
				msg += "\n\n" + diag
			}
			return fail(msg)
		}
		if m.exact {
			// Check expansion before allocating a potentially huge replace_all result.
			if growth := len(m.newActual) - len(m.oldActual); growth > 0 && m.count > (cmdguard.MaxWriteFileBytes-len(updated))/growth {
				return fail(fmt.Sprintf("Edit %d would exceed the file size limit.", i+1))
			}
			pos := strings.Index(updated, m.oldActual)
			format = format.AfterReplacement(updated, pos, m.oldActual, m.newActual, m.count)
			if m.count == 1 {
				ranges = recordEditRange(ranges, updated, pos, m.oldActual, m.newActual)
				updated = updated[:pos] + m.newActual + updated[pos+len(m.oldActual):]
			} else {
				var sb strings.Builder
				sb.Grow(max(0, len(updated)+m.count*(len(m.newActual)-len(m.oldActual))))
				oldNL := strings.Count(m.oldActual, "\n")
				newNL := strings.Count(m.newActual, "\n")
				searchFrom := 0
				curLine := 1
				for k := 0; k < m.count; k++ {
					relIdx := strings.Index(updated[searchFrom:], m.oldActual)
					if relIdx < 0 {
						break
					}
					absIdx := searchFrom + relIdx
					seg := updated[searchFrom:absIdx]
					curLine += strings.Count(seg, "\n")
					sb.WriteString(seg)
					ranges = recordEditRangeAt(ranges, curLine, oldNL, newNL, k < 8)
					sb.WriteString(m.newActual)
					curLine += newNL
					searchFrom = absIdx + len(m.oldActual)
				}
				sb.WriteString(updated[searchFrom:])
				updated = sb.String()
			}
		} else {
			oldSpan := updated[m.startByte:m.endByte]
			if growth := len(m.newActual) - len(oldSpan); growth > 0 && len(updated)+growth > cmdguard.MaxWriteFileBytes {
				return fail(fmt.Sprintf("Edit %d would exceed the file size limit.", i+1))
			}
			format = format.AfterReplacement(updated, m.startByte, oldSpan, m.newActual, 1)
			ranges = recordEditRange(ranges, updated, m.startByte, oldSpan, m.newActual)
			updated = updated[:m.startByte] + m.newActual + updated[m.endByte:]
		}
		if m.note != "" {
			notes = append(notes, fmt.Sprintf("Edit %d: %s", i+1, m.note))
		}
		total += m.count
	}
	if updated == dt.Text {
		return ToolOutput{Title: verb + " " + rel + " (no change)", Text: "Edits cancel out. No changes written."}
	}
	if err := cmdguard.ValidateTextPayload(updated, cmdguard.MaxWriteFileBytes); err != nil {
		return fail(err.Error())
	}
	if err := ctx.Err(); err != nil {
		return fail(err.Error())
	}
	out, ok := commitWrite(ctx, ec, resolved, rel, updated, dt, verb, outside, format)
	if !ok {
		return out
	}
	out.Text = fmt.Sprintf("Edited %s (%d replacement(s), +%d -%d).%s", rel, total, out.Diffs[0].Added, out.Diffs[0].Removed, out.Text)
	if len(notes) > 0 {
		out.Text += "\nNote: " + strings.Join(notes, "; ") + "."
	}
	if sn := formatEditedSnippets(updated, ranges); sn != "" {
		out.Text += "\n\n" + sn
	}
	return out
}

// Show bounded local context for the first three candidate locations.
func candidateContext(text, locations string) string {
	var b strings.Builder
	for i, part := range strings.SplitN(locations, ", ", 4) {
		if i == 3 {
			break
		}
		line, e := strconv.Atoi(part)
		if e != nil || line < 1 {
			continue
		}
		b.WriteString("\n")
		b.WriteString(validUTF8Prefix(renderLines(text, max(1, line-1), 3, false), 480))
	}
	return b.String()
}

// --- Write ---

type WriteTool struct{}

func (WriteTool) Name() string   { return "Write" }
func (WriteTool) Kind() string   { return "edit" }
func (WriteTool) ReadOnly() bool { return false }
func (WriteTool) Description() string {
	return "Create a file or fully overwrite one. Overwriting an existing file requires reading it first. Prefer Edit for changes to existing files."
}
func (WriteTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"content":{"type":"string"},"mode":{"type":"string","enum":["create","overwrite","upsert"]},"encoding":{"type":"string","enum":["preserve","utf8","utf8-bom","utf16le","utf16be","gbk","gb18030"]},"newline":{"type":"string","enum":["preserve","lf","crlf"]}},"required":["file_path","content"]}`)
}

func (WriteTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath                string `json:"file_path"`
		Mode, Encoding, Newline string
		Content                 *string `json:"content"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || in.Content == nil {
		return ToolOutput{IsError: true, Text: `Write requires "file_path" and "content".`}
	}
	content := strings.ReplaceAll(*in.Content, "\r\n", "\n")
	resolved, rel, dt, outside, errOut := openForWrite(ctx, ec, in.FilePath, "Write")
	if errOut != nil {
		return *errOut
	}
	switch in.Mode {
	case "create":
		if dt.Exists {
			return ToolOutput{IsError: true, Text: "FILE_EXISTS: create requires a new path"}
		}
	case "overwrite":
		if !dt.Exists {
			return fileFailure("Write "+rel, os.ErrNotExist)
		}
	case "", "upsert":
	default:
		return ToolOutput{IsError: true, Text: "Invalid Write mode"}
	}
	format := dt.Format
	if !dt.Exists {
		format.Encoding = "utf8"
		format.Newline = "lf"
	}
	if in.Encoding != "" && in.Encoding != "preserve" {
		format.Encoding = in.Encoding
		format.BOM = in.Encoding == "utf8-bom" || strings.HasPrefix(in.Encoding, "utf16")
	}
	if in.Newline != "" && in.Newline != "preserve" {
		if in.Newline != "lf" && in.Newline != "crlf" {
			return ToolOutput{IsError: true, Text: "Invalid newline: use preserve, lf or crlf"}
		}
		format.Newline = in.Newline
	}
	if format.Newline == "mixed" {
		return ToolOutput{IsError: true, Text: "Mixed line endings: specify newline lf or crlf, or use Edit."}
	}
	if dt.Exists {
		if msg := ec.Reads.check(resolved, rel, dt.Hash); msg != "" {
			return ToolOutput{IsError: true, Title: "Write " + rel, Text: msg}
		}
		if dt.Text == content && format.Encoding == dt.Format.Encoding && format.Newline == dt.Format.Newline && format.BOM == dt.Format.BOM {
			return ToolOutput{Title: "Write " + rel + " (no change)", Text: fmt.Sprintf("%s already has this content.", rel)}
		}
	}
	out, ok := commitWrite(ctx, ec, resolved, rel, content, dt, "Write", outside, format)
	if !ok {
		return out
	}
	action := "Created"
	if dt.Exists {
		action = "Overwrote"
	}
	lines := 0
	if content != "" {
		lines = strings.Count(strings.TrimSuffix(content, "\n"), "\n") + 1
	}
	out.Text = fmt.Sprintf("%s %s (%d lines).%s", action, rel, lines, out.Text)
	return out
}

// --- shared write path ---

// openForWrite resolves a write target and loads its current disk state.
// A binary/oversized existing file is reported as an error.
func openForWrite(ctx context.Context, ec *ExecContext, path, verb string) (string, string, agent.DiskText, bool, *ToolOutput) {
	if ec != nil {
		mode := strings.ToLower(strings.TrimSpace(ec.Mode))
		if mode == "plan" || mode == "ask" || mode == "review" {
			if mode == "review" {
				mode = "ask"
			}
			return "", "", agent.DiskText{}, false, &ToolOutput{
				Metadata: map[string]any{"permissionDenied": true},
				IsError:  true,
				Title:    verb + " denied",
				Text:     fmt.Sprintf("%s is disabled in %s mode (read-only). Switch to auto mode via /auto to modify files.", verb, mode),
			}
		}
	}
	outside := false
	resolved, err := ec.Host.PathGuard().ResolveWrite(ctx, ec.Host.WorkspaceRoot(), path)
	if err != nil && errors.Is(err, cmdguard.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
		extResolved, isOut, extErr := ec.Host.PathGuard().ResolveWriteExternal(ctx, ec.Host.WorkspaceRoot(), path)
		if extErr == nil {
			resolved = extResolved
			outside = isOut
			err = nil
		} else {
			err = extErr
		}
	}
	if err != nil {
		return "", "", agent.DiskText{}, false, &ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Text: fmt.Sprintf("%s denied: %v", verb, err)}
	}
	rel := resolved
	if !outside {
		rel = relDisplay(displayRoot(ctx, ec), resolved, ec.Host.IsRemote())
	}
	dt, err := agent.ReadDiskTextAs(ec.Host, resolved, ec.Reads.encoding(resolved))
	if err != nil {
		out := fileFailure(verb+" "+rel, err)
		return "", "", agent.DiskText{}, outside, &out
	}
	return resolved, rel, dt, outside, nil
}

// commitWrite checkpoints and CAS-writes content (expecting the disk state in
// prev), updates the read tracker, and returns a ToolOutput carrying the diff.
// out.Text holds only an optional checkpoint warning for the caller to embed.
func commitWrite(ctx context.Context, ec *ExecContext, resolved, rel, content string, prev agent.DiskText, verb string, outside bool, format workspace.TextFormat) (ToolOutput, bool) {
	var warn string
	if !outside {
		warn = recordCheckpoint(ec, resolved, rel, prev)
	}
	outcome, err := ec.Host.WriteWorkspaceText(ctx, resolved, content, ec.AgentName, agent.WriteCondition{
		Format:                &format,
		SourceEncoding:        prev.Format.Encoding,
		RequireOldState:       true,
		ExpectedOldExist:      prev.Exists,
		ExpectedOldHash:       prev.Hash,
		HasExpectedHash:       prev.Exists,
		AllowOutsideWorkspace: outside,
	})
	if err != nil {
		if errors.Is(err, agent.ErrWriteConflict) {
			return ToolOutput{IsError: true, Title: verb + " " + rel + " (conflict)", Text: fmt.Sprintf("FILE_CHANGED: %s changed on disk while writing. Read it again, then retry.", rel)}, false
		}
		if errors.Is(err, cmdguard.ErrFileTooLarge) {
			return ToolOutput{IsError: true, Title: verb + " " + rel, Text: fmt.Sprintf("FILE_TOO_LARGE: %s failed: %v", verb+" "+rel, err)}, false
		}
		return fileFailure(verb+" "+rel, err), false
	}
	prev.AfterEncoding = format.Encoding
	if !outside && ec.RecordWritten != nil {
		if err := ec.RecordWritten(resolved, prev, outcome.NewHash); err != nil {
			warn += fmt.Sprintf(" Checkpoint unavailable for %s: %v", rel, err)
		}
	}
	ec.Reads.set(resolved, outcome.NewHash, format.Encoding)
	return ToolOutput{
		Title:     fmt.Sprintf("%s %s (+%d -%d)", verb, rel, outcome.Added, outcome.Removed),
		Text:      warn,
		Locations: []acp.ToolCallLocation{{Path: resolved}},
		Diffs: []FileDiff{{
			Path:      resolved,
			OldText:   outcome.OldText,
			OldExists: outcome.OldExists,
			NewText:   outcome.NewText,
			Added:     outcome.Added,
			Removed:   outcome.Removed,
		}},
	}, true
}

// recordCheckpoint snapshots a file before an agent write. A failure does not
// block the edit, but the model is told /rewind can't restore this file.
func recordCheckpoint(ec *ExecContext, resolved, rel string, prev agent.DiskText) string {
	if ec.RecordBeforeWrite == nil {
		return ""
	}
	if err := ec.RecordBeforeWrite(resolved, prev); err != nil {
		return fmt.Sprintf("\nWarning: checkpoint for %s failed (%v); /rewind will not be able to restore this file.", rel, err)
	}
	return ""
}
