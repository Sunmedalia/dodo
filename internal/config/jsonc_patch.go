package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// JSONCPatch describes a single surgical mutation at a JSON object key path.
type JSONCPatch struct {
	Path   []string        // e.g. []string{"theme", "name"} or []string{"nativeAgent"}
	Value  any             // marshaled if Raw is empty and !Delete
	Raw    json.RawMessage // pre-encoded JSON value (takes precedence over Value)
	Delete bool            // remove the key if present
}

// PatchJSONC applies surgical edits to a JSON/JSONC document while preserving
// existing comments, blank lines, unknown keys, and formatting outside modified spans.
func PatchJSONC(src []byte, ops []JSONCPatch) ([]byte, error) {
	cur := src
	if len(bytes.TrimSpace(StripJSONC(cur))) == 0 {
		cur = []byte("{}\n")
	}
	// Strip BOM during patching and restore if original had one.
	hasBOM := len(cur) >= 3 && cur[0] == 0xEF && cur[1] == 0xBB && cur[2] == 0xBF
	if hasBOM {
		cur = cur[3:]
	}
	if !json.Valid(StripJSONC(cur)) {
		var tmp any
		return nil, UnmarshalJSONC("config", cur, &tmp)
	}
	// Ensure root is a JSON object.
	rootStart := skipJSONCTrivia(cur, 0)
	if rootStart >= len(cur) || cur[rootStart] != '{' {
		return nil, fmt.Errorf("config root must be a JSON object")
	}
	for _, op := range ops {
		if len(op.Path) == 0 {
			continue
		}
		var err error
		cur, err = applySingleJSONCPatch(cur, op)
		if err != nil {
			return nil, err
		}
	}
	if !json.Valid(StripJSONC(cur)) {
		return nil, fmt.Errorf("internal jsonc patch produced invalid JSON")
	}
	if len(cur) == 0 || cur[len(cur)-1] != '\n' {
		cur = append(cur, '\n')
	}
	if hasBOM {
		withBOM := make([]byte, 3+len(cur))
		withBOM[0], withBOM[1], withBOM[2] = 0xEF, 0xBB, 0xBF
		copy(withBOM[3:], cur)
		cur = withBOM
	}
	return cur, nil
}

func applySingleJSONCPatch(src []byte, op JSONCPatch) ([]byte, error) {
	objStart := skipJSONCTrivia(src, 0)
	objEnd, members, err := parseJSONCObject(src, objStart)
	if err != nil {
		return nil, err
	}
	// Walk intermediate path segments into nested objects.
	for depth := 0; depth < len(op.Path)-1; depth++ {
		seg := op.Path[depth]
		idx := findJSONCMember(members, seg)
		if idx < 0 {
			if op.Delete {
				return src, nil
			}
			// Build nested object for remaining segments and insert at current level.
			nested := buildNestedValue(op.Path[depth+1:], op.Value, op.Raw)
			return insertJSONCMember(src, objStart, objEnd, members, seg, nested, nil)
		}
		m := members[idx]
		if m.valKind != '{' {
			if op.Delete {
				return src, nil
			}
			nested := buildNestedValue(op.Path[depth+1:], op.Value, op.Raw)
			return replaceJSONCValue(src, m, nested, nil)
		}
		objStart = m.valStart
		objEnd, members, err = parseJSONCObject(src, objStart)
		if err != nil {
			return nil, err
		}
	}

	leafKey := op.Path[len(op.Path)-1]
	// Remove any case-insensitive duplicate keys that don't match canonical casing.
	for {
		dupIdx := findCaseFoldDuplicate(members, leafKey)
		if dupIdx < 0 {
			break
		}
		src = deleteJSONCMember(src, members, dupIdx)
		// Re-locate current object after splice.
		objStart, objEnd, members, err = locateJSONCObject(src, op.Path[:len(op.Path)-1])
		if err != nil {
			return nil, err
		}
	}

	idx := findJSONCMember(members, leafKey)
	if op.Delete {
		if idx < 0 {
			return src, nil
		}
		return deleteJSONCMember(src, members, idx), nil
	}
	if idx >= 0 {
		return replaceJSONCValue(src, members[idx], op.Value, op.Raw)
	}
	return insertJSONCMember(src, objStart, objEnd, members, leafKey, op.Value, op.Raw)
}

func locateJSONCObject(src []byte, path []string) (int, int, []jsoncMember, error) {
	objStart := skipJSONCTrivia(src, 0)
	objEnd, members, err := parseJSONCObject(src, objStart)
	if err != nil {
		return 0, 0, nil, err
	}
	for _, seg := range path {
		idx := findJSONCMember(members, seg)
		if idx < 0 || members[idx].valKind != '{' {
			return 0, 0, nil, fmt.Errorf("jsonc object path %q not found", strings.Join(path, "."))
		}
		objStart = members[idx].valStart
		objEnd, members, err = parseJSONCObject(src, objStart)
		if err != nil {
			return 0, 0, nil, err
		}
	}
	return objStart, objEnd, members, nil
}

func buildNestedValue(path []string, val any, raw json.RawMessage) any {
	var leaf any = val
	if len(raw) > 0 {
		leaf = raw
	}
	for i := len(path) - 1; i >= 0; i-- {
		leaf = map[string]any{path[i]: leaf}
	}
	return leaf
}

func findJSONCMember(members []jsoncMember, key string) int {
	for i, m := range members {
		if m.key == key {
			return i
		}
	}
	for i, m := range members {
		if strings.EqualFold(m.key, key) {
			return i
		}
	}
	return -1
}

func findCaseFoldDuplicate(members []jsoncMember, canonical string) int {
	exactCount := 0
	for _, m := range members {
		if m.key == canonical {
			exactCount++
		}
	}
	for i, m := range members {
		if m.key != canonical && strings.EqualFold(m.key, canonical) {
			if exactCount > 0 {
				return i
			}
			// Even if no exact match exists, we will rewrite with canonical key; delete case-variant.
			return i
		}
	}
	return -1
}

func replaceJSONCValue(src []byte, m jsoncMember, val any, raw json.RawMessage) ([]byte, error) {
	indent := lineIndentAt(src, m.keyStart)
	encoded, err := encodeIndentedJSONValue(val, raw, indent)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(src)-(m.valEnd-m.valStart)+len(encoded))
	out = append(out, src[:m.valStart]...)
	out = append(out, encoded...)
	out = append(out, src[m.valEnd:]...)
	return out, nil
}

func insertJSONCMember(src []byte, objStart, objEnd int, members []jsoncMember, key string, val any, raw json.RawMessage) ([]byte, error) {
	keyEncoded, err := MarshalJSONClean(key)
	if err != nil {
		return nil, err
	}
	objIndent := lineIndentAt(src, objStart)
	childIndent := objIndent + "  "
	if len(members) > 0 {
		if inferred := lineIndentAt(src, members[0].keyStart); len(inferred) > len(objIndent) {
			childIndent = inferred
		}
	}
	valEncoded, err := encodeIndentedJSONValue(val, raw, childIndent)
	if err != nil {
		return nil, err
	}
	closeBrace := objEnd - 1 // index of '}'

	// Case 1: Empty object {} (single-line or multi-line).
	if len(members) == 0 {
		inside := src[objStart+1 : closeBrace]
		if !bytes.ContainsRune(inside, '\n') && len(bytes.TrimSpace(inside)) == 0 {
			entry := fmt.Sprintf("\n%s%s: %s\n%s", childIndent, string(keyEncoded), string(valEncoded), objIndent)
			out := make([]byte, 0, len(src)+len(entry))
			out = append(out, src[:objStart+1]...)
			out = append(out, entry...)
			out = append(out, src[closeBrace:]...)
			return out, nil
		}
		insertPos := lineStartBeforeClose(src, closeBrace)
		prefix := ""
		if insertPos > objStart+1 && src[insertPos-1] != '\n' {
			prefix = "\n"
		}
		entry := fmt.Sprintf("%s%s%s: %s\n", prefix, childIndent, string(keyEncoded), string(valEncoded))
		out := make([]byte, 0, len(src)+len(entry))
		out = append(out, src[:insertPos]...)
		out = append(out, entry...)
		out = append(out, src[insertPos:]...)
		return out, nil
	}

	// Case 2: Non-empty object.
	last := members[len(members)-1]
	singleLine := !bytes.ContainsRune(src[objStart:objEnd], '\n')
	if singleLine {
		var buf bytes.Buffer
		if last.trailingComma >= 0 {
			insertAfter := last.trailingComma + 1
			buf.Write(src[:insertAfter])
			buf.WriteString(" ")
			buf.Write(keyEncoded)
			buf.WriteString(": ")
			buf.Write(valEncoded)
			buf.Write(src[insertAfter:])
		} else {
			buf.Write(src[:last.valEnd])
			buf.WriteByte(',')
			buf.WriteString(" ")
			buf.Write(keyEncoded)
			buf.WriteString(": ")
			buf.Write(valEncoded)
			buf.Write(src[last.valEnd:])
		}
		return buf.Bytes(), nil
	}

	// Multi-line object: ensure last member has a comma at last.valEnd (before any
	// inline comment!), then insert new line before closing brace's line.
	insertPos := lineStartBeforeClose(src, closeBrace)
	var buf bytes.Buffer
	if last.trailingComma < 0 {
		buf.Write(src[:last.valEnd])
		buf.WriteByte(',')
		buf.Write(src[last.valEnd:insertPos])
	} else {
		buf.Write(src[:insertPos])
	}
	if insertPos > 0 && src[insertPos-1] != '\n' {
		buf.WriteByte('\n')
	}
	buf.WriteString(childIndent)
	buf.Write(keyEncoded)
	buf.WriteString(": ")
	buf.Write(valEncoded)
	buf.WriteByte('\n')
	buf.Write(src[insertPos:])
	return buf.Bytes(), nil
}

func deleteJSONCMember(src []byte, members []jsoncMember, idx int) []byte {
	m := members[idx]
	delStart := m.keyStart
	delEnd := m.valEnd

	// Include trailing comma if present.
	hasTrailingComma := m.trailingComma >= 0
	if hasTrailingComma {
		delEnd = m.trailingComma + 1
	}

	// Check if member occupies its own line(s) cleanly.
	lineStart := findLineStart(src, delStart)
	onlyLeadingWS := len(bytes.TrimSpace(src[lineStart:delStart])) == 0
	if onlyLeadingWS {
		delStart = lineStart
		// Consume optional horizontal whitespace, optional inline comment on the
		// deleted key's own line, and the terminating newline.
		end := delEnd
		for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
			end++
		}
		if end+1 < len(src) && src[end] == '/' && src[end+1] == '/' {
			for end < len(src) && src[end] != '\n' {
				end++
			}
		}
		if end < len(src) && src[end] == '\r' {
			end++
		}
		if end < len(src) && src[end] == '\n' {
			end++
			delEnd = end
		}
	}

	// If this was the last member (no trailing comma) and there's a preceding comma,
	// remove the preceding comma too so the resulting file stays valid strict JSON.
	if !hasTrailingComma && m.leadingComma >= 0 {
		var buf bytes.Buffer
		buf.Write(src[:m.leadingComma])
		buf.Write(src[m.leadingComma+1 : delStart])
		buf.Write(src[delEnd:])
		return buf.Bytes()
	}

	var buf bytes.Buffer
	buf.Write(src[:delStart])
	buf.Write(src[delEnd:])
	return buf.Bytes()
}

func encodeIndentedJSONValue(val any, raw json.RawMessage, indent string) ([]byte, error) {
	var pretty []byte
	var err error
	if len(raw) > 0 {
		var decoded any
		dec := json.NewDecoder(bytes.NewReader(StripJSONC(raw)))
		dec.UseNumber()
		if err := dec.Decode(&decoded); err != nil {
			return nil, err
		}
		pretty, err = MarshalJSONClean(decoded)
	} else {
		pretty, err = MarshalJSONClean(val)
	}
	if err != nil {
		return nil, err
	}
	if indent == "" || !bytes.ContainsRune(pretty, '\n') {
		return pretty, nil
	}
	lines := strings.Split(string(pretty), "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = indent + lines[i]
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func lineIndentAt(src []byte, pos int) string {
	start := findLineStart(src, pos)
	end := start
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	return string(src[start:end])
}

func findLineStart(src []byte, pos int) int {
	if pos > len(src) {
		pos = len(src)
	}
	for pos > 0 && src[pos-1] != '\n' {
		pos--
	}
	return pos
}

func lineStartBeforeClose(src []byte, closeBrace int) int {
	ls := findLineStart(src, closeBrace)
	if len(bytes.TrimSpace(src[ls:closeBrace])) == 0 {
		return ls
	}
	return closeBrace
}
