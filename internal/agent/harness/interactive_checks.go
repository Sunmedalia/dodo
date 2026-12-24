package harness

import (
	"encoding/json"
	"path"
	"path/filepath"
	"strings"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

type parsedCheckInfo struct {
	matched  bool
	dir      string
	piped    bool
	pipefail bool
}

func parseExecutedCheck(cmd, baseCWD string, remote bool) parsedCheckInfo {
	raw := strings.TrimSpace(cmd)
	if raw == "" || strings.ContainsAny(raw, "\n\r`") {
		return parsedCheckInfo{}
	}
	pipefail := false
	if loc := leadingPipefailSemi.FindStringIndex(raw); loc != nil {
		pipefail = true
		raw = strings.TrimSpace(raw[loc[1]:])
	}
	// Reject unquoted failure-masking operators (`;`, `||`, `$()`), background `&`, etc.
	segments, ok := splitShellAndChain(raw)
	if !ok || len(segments) == 0 {
		return parsedCheckInfo{}
	}

	curDir := baseCWD
	res := parsedCheckInfo{dir: baseCWD, pipefail: pipefail}
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			return parsedCheckInfo{}
		}
		if dir, isCD := parseSingleCD(seg); isCD {
			curDir = joinCheckDir(curDir, dir, remote)
			continue
		}
		if isPipefailSet(seg) {
			pipefail = true
			res.pipefail = true
			continue
		}
		pipeStages, ok := splitShellPipeChain(seg)
		if !ok || len(pipeStages) == 0 {
			return parsedCheckInfo{}
		}
		first := stripTrailingRedirs(strings.TrimSpace(pipeStages[0]))
		first = leadingEnvPrefix.ReplaceAllString(first, "")
		first = strings.TrimSpace(first)
		if !checkCommand.MatchString(first) {
			// Every non-setup segment in a compound `&&` chain must itself be a
			// recognized check command so trailing arbitrary commands (e.g.
			// `go test ./... && rm -rf tmp`) cannot masquerade as pure checks.
			return parsedCheckInfo{}
		}
		if len(pipeStages) > 1 {
			for _, stage := range pipeStages[1:] {
				if !isBenignPipeFilter(stage) {
					return parsedCheckInfo{}
				}
			}
			res.piped = true
		}
		res.matched = true
		res.dir = curDir
	}
	return res
}

// splitShellAndChain splits cmd on unquoted `&&` while rejecting unquoted `;`,
// `||`, lone `&`, `$(`, or unclosed quotes.
func splitShellAndChain(cmd string) ([]string, bool) {
	var (
		parts    []string
		start    int
		inS, inD bool
		esc      bool
	)
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if esc {
			esc = false
			continue
		}
		if inS {
			if c == '\'' {
				inS = false
			}
			continue
		}
		if c == '\\' {
			esc = true
			continue
		}
		if inD {
			if c == '"' {
				inD = false
			} else if c == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
				return nil, false
			}
			continue
		}
		switch c {
		case '\'':
			inS = true
		case '"':
			inD = true
		case ';':
			return nil, false
		case '$':
			return nil, false
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				return nil, false
			}
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				parts = append(parts, cmd[start:i])
				i++
				start = i + 1
				continue
			}
			// Allow fd redirection like `2>&1` or `&>` without rejecting `&`.
			if i > 0 && cmd[i-1] == '>' {
				continue
			}
			if i+1 < len(cmd) && cmd[i+1] == '>' {
				continue
			}
			return nil, false
		}
	}
	if inS || inD || esc {
		return nil, false
	}
	parts = append(parts, cmd[start:])
	return parts, true
}

// splitShellPipeChain splits a single `&&`-segment on unquoted single `|`.
func splitShellPipeChain(seg string) ([]string, bool) {
	var (
		parts    []string
		start    int
		inS, inD bool
		esc      bool
	)
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if esc {
			esc = false
			continue
		}
		if inS {
			if c == '\'' {
				inS = false
			}
			continue
		}
		if c == '\\' {
			esc = true
			continue
		}
		if inD {
			if c == '"' {
				inD = false
			}
			continue
		}
		switch c {
		case '\'':
			inS = true
		case '"':
			inD = true
		case '|':
			if i+1 < len(seg) && seg[i+1] == '|' {
				return nil, false
			}
			parts = append(parts, seg[start:i])
			start = i + 1
		}
	}
	if inS || inD || esc {
		return nil, false
	}
	parts = append(parts, seg[start:])
	return parts, true
}

func parseSingleCD(seg string) (string, bool) {
	if !strings.HasPrefix(seg, "cd ") && !strings.HasPrefix(seg, "cd\t") {
		return "", false
	}
	rest := strings.TrimSpace(seg[2:])
	if rest == "" || strings.ContainsAny(rest, "|&;") {
		return "", false
	}
	if (strings.HasPrefix(rest, `"`) && strings.HasSuffix(rest, `"`)) || (strings.HasPrefix(rest, `'`) && strings.HasSuffix(rest, `'`)) {
		if len(rest) >= 2 {
			return rest[1 : len(rest)-1], true
		}
	}
	if strings.ContainsAny(rest, " \t") {
		return "", false
	}
	return rest, true
}

func joinCheckDir(base, dir string, remote bool) string {
	if remote {
		if path.IsAbs(dir) {
			return path.Clean(dir)
		}
		return path.Join(base, dir)
	}
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(base, dir)
}

func isPipefailSet(seg string) bool {
	fields := strings.Fields(seg)
	if len(fields) < 2 || fields[0] != "set" {
		return false
	}
	for i := 1; i < len(fields); i++ {
		if fields[i] == "pipefail" && i > 1 && strings.HasPrefix(fields[i-1], "-") && strings.HasSuffix(fields[i-1], "o") {
			return true
		}
	}
	return false
}

func stripTrailingRedirs(s string) string {
	for {
		next := shellRedirSuffix.ReplaceAllString(strings.TrimSpace(s), "")
		if next == s {
			return s
		}
		s = next
	}
}

func isBenignPipeFilter(stage string) bool {
	s := leadingEnvPrefix.ReplaceAllString(strings.TrimSpace(stage), "")
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	bin := path.Base(fields[0])
	return benignPipeFilterCmds[bin]
}

func outputIndicatesCheckFailure(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, re := range checkFailureLinePatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

func (v *verification) observe(out tools.ToolOutput) {
	if rejected, _ := out.Metadata["rejectedCommand"].(string); parseExecutedCheck(rejected, "", v.remote).matched {
		v.reason = "user declined the check"
		return
	}
	cmd, _ := out.Metadata["executedCommand"].(string)
	cmd = strings.TrimSpace(cmd)
	cwd, _ := out.Metadata["cwd"].(string)
	parsed := parseExecutedCheck(cmd, cwd, v.remote)
	if !parsed.matched {
		return
	}
	code, _ := out.Metadata["exitCode"].(int)
	timeout, _ := out.Metadata["timedOut"].(bool)
	failed := out.IsError || timeout || code != 0
	if !failed && parsed.piped && !parsed.pipefail && outputIndicatesCheckFailure(out.Text) {
		failed = true
	}
	v.checks = append(v.checks, CheckEvidence{Version: v.version, Command: cmd, Directory: parsed.dir, ExitCode: code, TimedOut: timeout})
	if code == 127 {
		v.reason = "check command unavailable"
		v.result = ""
		v.command = cmd
		return
	}
	if failed {
		if v.failures == nil {
			v.failures = map[string]string{}
		}
		v.failures[cmd] = safeUTF8Suffix(out.Text, 900)
	} else {
		delete(v.failures, cmd)
		v.reason = ""
	}
	if f := v.firstFailure(); f != "" {
		v.result = "failed"
		v.command = f
		return
	}
	v.result = "passed"
	v.command = cmd
}

func (v *verification) observeVerifySubagent(out tools.ToolOutput) {
	if out.IsError {
		return
	}
	var res SubagentResult
	if json.Unmarshal([]byte(out.Text), &res) != nil {
		return
	}
	for _, c := range res.Checks {
		c.Version = v.version
		v.checks = append(v.checks, c)
	}
	switch res.VerifyResult {
	case "failed":
		cmd := strings.TrimSpace(res.VerifyCmd)
		if cmd == "" {
			cmd = "subagent:verify"
		}
		detail := res.VerifyFail
		if detail == "" {
			detail = res.Diagnostic
		}
		if detail == "" {
			detail = safeUTF8Suffix(res.Report, 900)
		}
		if v.failures == nil {
			v.failures = map[string]string{}
		}
		v.failures[cmd] = detail
		v.result = "failed"
		v.command = v.firstFailure()
	case "passed":
		if res.Status != "completed" || len(res.Checks) == 0 {
			return
		}
		for _, c := range res.Checks {
			if c.ExitCode != 0 || c.TimedOut {
				return
			}
		}
		for _, c := range res.Checks {
			delete(v.failures, c.Command)
		}
		if f := v.firstFailure(); f != "" {
			v.result = "failed"
			v.command = f
			return
		}
		v.reason = ""
		v.result = "passed"
		cmd := strings.TrimSpace(res.VerifyCmd)
		if cmd == "" {
			cmd = "subagent:verify"
		}
		v.command = cmd
	default:
		if res.VerifyReason != "" && len(v.failures) == 0 {
			v.reason = res.VerifyReason
			if res.VerifyCmd != "" {
				v.command = res.VerifyCmd
				v.result = ""
			}
		}
	}
}

func (v verification) finish(s *Session, turn string, policy string) {
	if !v.edited {
		return
	}
	normPolicy, ok := config.NormalizeAutoVerify(policy)
	if !ok || normPolicy == "" {
		normPolicy = "on_failure"
	}
	if cmd := v.firstFailure(); cmd != "" {
		v.result = "failed"
		v.command = cmd
	}
	if v.result == "" && len(v.failures) == 0 && (isDocsOnlyFiles(v.files) || normPolicy != "always") {
		return
	}
	msg := "Check " + v.result + " · " + v.command
	if v.result == "" {
		v.result = "unverified"
		msg = "Unverified · no recognized check ran after the last edit"
		if v.reason != "" {
			msg = "Unverified · " + v.reason
		}
	}
	s.emit(Event{Kind: EventVerification, TurnID: turn, Status: v.result, Text: msg, Checks: v.checks, EditVersion: v.version, EditedFiles: v.files})
}
