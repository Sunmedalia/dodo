package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// StripJSONC converts JSONC (UTF-8 BOM, // line comments, /* block comments */,
// and trailing commas) into strict RFC 8259 JSON while preserving line breaks
// and byte/column offsets for accurate diagnostics.
func StripJSONC(src []byte) []byte {
	out := make([]byte, len(src))
	i := 0
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		out[0], out[1], out[2] = ' ', ' ', ' '
		i = 3
	}
	inString := false
	for i < len(src) {
		c := src[i]
		if inString {
			out[i] = c
			if c == '\\' && i+1 < len(src) {
				out[i+1] = src[i+1]
				i += 2
				continue
			}
			if c == '"' {
				inString = false
			}
			i++
			continue
		}
		if c == '"' {
			inString = true
			out[i] = c
			i++
			continue
		}
		// Single-line comment //
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			out[i] = ' '
			out[i+1] = ' '
			i += 2
			for i < len(src) && src[i] != '\n' && src[i] != '\r' {
				out[i] = ' '
				i++
			}
			continue
		}
		// Block comment /* ... */
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			out[i] = ' '
			out[i+1] = ' '
			i += 2
			for i < len(src) {
				if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
					out[i] = ' '
					out[i+1] = ' '
					i += 2
					break
				}
				if src[i] == '\n' || src[i] == '\r' {
					out[i] = src[i]
				} else {
					out[i] = ' '
				}
				i++
			}
			continue
		}
		// Trailing comma before } or ]
		if c == ',' {
			next := skipJSONCTrivia(src, i+1)
			if next < len(src) && (src[next] == '}' || src[next] == ']') {
				out[i] = ' '
				i++
				continue
			}
		}
		out[i] = c
		i++
	}
	return out
}

// HasJSONCFeatures reports whether src contains JSONC comments or trailing commas.
func HasJSONCFeatures(src []byte) bool {
	inString := false
	for i := 0; i < len(src); {
		c := src[i]
		if inString {
			if c == '\\' && i+1 < len(src) {
				i += 2
				continue
			}
			if c == '"' {
				inString = false
			}
			i++
			continue
		}
		if c == '"' {
			inString = true
			i++
			continue
		}
		if c == '/' && i+1 < len(src) && (src[i+1] == '/' || src[i+1] == '*') {
			return true
		}
		if c == ',' {
			next := skipJSONCTrivia(src, i+1)
			if next < len(src) && (src[next] == '}' || src[next] == ']') {
				return true
			}
		}
		i++
	}
	return false
}

// UnmarshalJSONC parses JSON or JSONC bytes into dst and enriches syntax/type
// errors with 1-based file:line:col locations.
func UnmarshalJSONC(filePath string, src []byte, dst any) error {
	clean := StripJSONC(src)
	if err := json.Unmarshal(clean, dst); err != nil {
		return FormatJSONError(filePath, src, err)
	}
	return nil
}

// FormatJSONError formats json.SyntaxError or json.UnmarshalTypeError with
// 1-based line and column offsets into src.
func FormatJSONError(filePath string, src []byte, err error) error {
	if err == nil {
		return nil
	}
	label := filepath.Base(strings.TrimSpace(filePath))
	if label == "" || label == "." {
		label = "config"
	}
	var offset int64 = -1
	var synErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &synErr) {
		offset = synErr.Offset
	} else if errors.As(err, &typeErr) {
		offset = typeErr.Offset
	}
	if offset < 0 {
		return fmt.Errorf("%s: %w", label, err)
	}
	line, col := byteOffsetToLineCol(src, int(offset))
	return fmt.Errorf("%s:%d:%d: %w", label, line, col, err)
}

func byteOffsetToLineCol(src []byte, offset int) (line, col int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	line = 1
	col = 1
	start := 0
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		start = 3
	}
	for i := start; i < offset; i++ {
		if src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}

// MarshalJSONClean encodes v with 2-space indentation and HTML escaping disabled
// (preserving &&, <, > literally in shell commands and URLs).
func MarshalJSONClean(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

type jsoncMember struct {
	key           string
	keyStart      int
	keyEnd        int
	colonPos      int
	valStart      int
	valEnd        int
	valKind       byte
	leadingComma  int
	trailingComma int
}

// --- Recursive-descent JSONC span scanner ---

func skipJSONCTrivia(src []byte, i int) int {
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			for i < len(src) {
				if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}
		break
	}
	return i
}

func scanJSONCString(src []byte, i int) (int, error) {
	if i >= len(src) || src[i] != '"' {
		return i, fmt.Errorf("expected '\"' at byte %d", i)
	}
	i++
	for i < len(src) {
		c := src[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == '"' {
			return i + 1, nil
		}
		i++
	}
	return i, fmt.Errorf("unterminated string")
}

func scanJSONCValue(src []byte, i int) (end int, kind byte, err error) {
	i = skipJSONCTrivia(src, i)
	if i >= len(src) {
		return i, 0, fmt.Errorf("unexpected EOF while scanning value")
	}
	switch src[i] {
	case '{':
		e, _, err := parseJSONCObject(src, i)
		return e, '{', err
	case '[':
		e, err := scanJSONCArray(src, i)
		return e, '[', err
	case '"':
		e, err := scanJSONCString(src, i)
		return e, '"', err
	default:
		start := i
		for i < len(src) {
			c := src[i]
			if c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' {
				break
			}
			i++
		}
		if i == start {
			return i, 0, fmt.Errorf("unexpected token %q at byte %d", src[i], i)
		}
		return i, 's', nil
	}
}

func scanJSONCArray(src []byte, i int) (int, error) {
	if i >= len(src) || src[i] != '[' {
		return i, fmt.Errorf("expected '[' at byte %d", i)
	}
	i = skipJSONCTrivia(src, i+1)
	if i < len(src) && src[i] == ']' {
		return i + 1, nil
	}
	for i < len(src) {
		end, _, err := scanJSONCValue(src, i)
		if err != nil {
			return end, err
		}
		i = skipJSONCTrivia(src, end)
		if i < len(src) && src[i] == ',' {
			i = skipJSONCTrivia(src, i+1)
			if i < len(src) && src[i] == ']' {
				return i + 1, nil
			}
			continue
		}
		if i < len(src) && src[i] == ']' {
			return i + 1, nil
		}
		return i, fmt.Errorf("expected ',' or ']' at byte %d", i)
	}
	return i, fmt.Errorf("unterminated array")
}

func parseJSONCObject(src []byte, start int) (end int, members []jsoncMember, err error) {
	if start >= len(src) || src[start] != '{' {
		return start, nil, fmt.Errorf("expected '{' at byte %d", start)
	}
	i := skipJSONCTrivia(src, start+1)
	if i < len(src) && src[i] == '}' {
		return i + 1, nil, nil
	}
	prevComma := -1
	for i < len(src) {
		if src[i] == '}' {
			return i + 1, members, nil
		}
		keyStart := i
		keyEnd, err := scanJSONCString(src, i)
		if err != nil {
			return keyEnd, nil, err
		}
		var keyStr string
		if err := json.Unmarshal(src[keyStart:keyEnd], &keyStr); err != nil {
			return keyEnd, nil, err
		}
		colonPos := skipJSONCTrivia(src, keyEnd)
		if colonPos >= len(src) || src[colonPos] != ':' {
			return colonPos, nil, fmt.Errorf("expected ':' after key %q at byte %d", keyStr, colonPos)
		}
		valStart := skipJSONCTrivia(src, colonPos+1)
		valEnd, valKind, err := scanJSONCValue(src, valStart)
		if err != nil {
			return valEnd, nil, err
		}
		next := skipJSONCTrivia(src, valEnd)
		trailingComma := -1
		if next < len(src) && src[next] == ',' {
			trailingComma = next
			next = skipJSONCTrivia(src, next+1)
		}
		members = append(members, jsoncMember{
			key:           keyStr,
			keyStart:      keyStart,
			keyEnd:        keyEnd,
			colonPos:      colonPos,
			valStart:      valStart,
			valEnd:        valEnd,
			valKind:       valKind,
			leadingComma:  prevComma,
			trailingComma: trailingComma,
		})
		prevComma = trailingComma
		if next < len(src) && src[next] == '}' {
			return next + 1, members, nil
		}
		if trailingComma < 0 {
			return next, nil, fmt.Errorf("expected ',' or '}' at byte %d", next)
		}
		i = next
	}
	return i, nil, fmt.Errorf("unterminated object")
}
