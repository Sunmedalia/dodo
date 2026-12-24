package cmdguard

import "strings"

// DetectSensitiveFileCommand returns the first sensitive file path (per
// IsSensitiveReadPath) referenced by a shell command's arguments, redirections,
// nested shells, or substitutions. Non-path pattern arguments (e.g. `rg '.env' src/`)
// are skipped to avoid false positives on code searches.
func DetectSensitiveFileCommand(command string) (string, bool) {
	return detectSensitiveCommandDepth(command, 0)
}

// DetectSensitiveFileExec evaluates an argv-based direct execution
// (program + literal args) without POSIX shell comment/quote tokenization.
func DetectSensitiveFileExec(program string, args []string) (string, bool) {
	segs := argvToSegments(program, args, false)
	if len(segs) == 0 {
		return "", false
	}
	return detectSensitiveSegmentsDepth(segs, 0)
}

func detectSensitiveCommandDepth(command string, depth int) (string, bool) {
	if depth > maxCrossWorkspaceDepth {
		return "", false
	}
	norm := normalizeShellPreserveCase(strings.TrimSpace(command))
	if norm == "" {
		return "", false
	}
	for _, sub := range extractShellSubstitutions(norm) {
		if p, ok := detectSensitiveCommandDepth(sub, depth+1); ok {
			return p, true
		}
	}
	return detectSensitiveSegmentsDepth(tokenizeShellSegments(norm), depth)
}

func detectSensitiveSegmentsDepth(segments []shellSegment, depth int) (string, bool) {
	if depth > maxCrossWorkspaceDepth {
		return "", false
	}
	hasXargs := false
	for _, s := range segments {
		for _, tok := range s.tokens {
			if normalizeRiskBinName(strings.ToLower(tok.text)) == "xargs" {
				hasXargs = true
				break
			}
		}
		if hasXargs {
			break
		}
	}
	checkCand := func(tok string, hasBrace bool) (string, bool) {
		for _, cand := range expandCrossTokenCandidates(tok, hasBrace) {
			c := strings.TrimSpace(cand)
			if c == "" {
				continue
			}
			if IsSensitiveReadPath(c) {
				return c, true
			}
			// Handle key=value args like `dd if=.env` or `-f=.env` or `@.env` (curl -d @.env).
			if strings.HasPrefix(c, "@") && IsSensitiveReadPath(c[1:]) {
				return c[1:], true
			}
			if eq := strings.IndexByte(c, '='); eq > 0 && eq+1 < len(c) {
				val := strings.TrimPrefix(c[eq+1:], "@")
				if IsSensitiveReadPath(val) {
					return val, true
				}
			}
		}
		return "", false
	}
	for _, seg := range segments {
		for _, redir := range seg.redirects {
			if p, ok := checkCand(redir.target, redir.hasUnquotedBrace); ok {
				return p, true
			}
		}
		if len(seg.tokens) == 0 {
			continue
		}
		idx := 0
		for idx < len(seg.tokens) && isShellEnvAssign(seg.tokens[idx].text) {
			idx++
		}
		for idx < len(seg.tokens) {
			binName := normalizeRiskBinName(strings.ToLower(seg.tokens[idx].text))
			if !isTransparentWrapper(binName) && binName != "sudo" && binName != "doas" {
				break
			}
			idx++
			for idx < len(seg.tokens) {
				tok := seg.tokens[idx]
				if tok.text == "--" {
					idx++
					break
				}
				if binName == "env" && isShellEnvAssign(tok.text) {
					idx++
					continue
				}
				if strings.HasPrefix(tok.text, "-") {
					idx++
					if wrapperFlagTakesValue(binName, tok.text) && idx < len(seg.tokens) {
						idx++
					}
					continue
				}
				if binName == "timeout" && isDurationLike(tok.text) {
					idx++
					continue
				}
				break
			}
		}
		if idx >= len(seg.tokens) {
			continue
		}
		cmdTok := seg.tokens[idx]
		args := seg.tokens[idx+1:]
		binLower := normalizeRiskBinName(strings.ToLower(cmdTok.text))
		canonBin := canonicalInterpreter(binLower)
		if innerCmd, ok := extractNestedShellCommand(binLower, canonBin, args); ok {
			if p, found := detectSensitiveCommandDepth(innerCmd, depth+1); found {
				return p, true
			}
		}
		skipArgIdx := nonPathPatternArgIndices(binLower, args, hasXargs)
		for i, tok := range args {
			if skipArgIdx[i] {
				if binLower == "sed" || binLower == "gsed" {
					for _, t := range extractSedFileIOTargets(tok.text) {
						if IsSensitiveReadPath(t) {
							return t, true
						}
					}
				} else if binLower == "awk" || binLower == "gawk" || binLower == "mawk" || binLower == "nawk" {
					for _, t := range extractAwkFileIOTargets(tok.text) {
						if IsSensitiveReadPath(t) {
							return t, true
						}
					}
				}
				continue
			}
			if p, ok := checkCand(tok.text, tok.hasUnquotedBrace); ok {
				return p, true
			}
		}
	}
	return "", false
}

func grepFlagTakesNonPathValue(flag string) bool {
	switch flag {
	case "-A", "-B", "-C", "-m", "-g", "--glob", "--iglob", "-t", "--type", "-T", "--type-not", "--max-count", "--color":
		return true
	}
	return false
}
