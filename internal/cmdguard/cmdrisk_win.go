package cmdguard

import "strings"

func hasWindowsSlashFlag(arg string, flag byte) bool {
	if len(arg) < 2 || arg[0] != '/' {
		return false
	}
	for _, seg := range strings.Split(arg[1:], "/") {
		if len(seg) == 1 && seg[0] == flag {
			return true
		}
	}
	return false
}

func hasWindowsRecursiveDeleteSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "rmdir", "rd", "del", "erase":
			for _, arg := range args {
				if hasWindowsSlashFlag(arg, 's') {
					return true
				}
			}
		case "remove-item", "ri":
			recursive, force, broad := false, false, false
			for _, arg := range args {
				switch {
				case arg == "-recurse" || arg == "-r":
					recursive = true
				case arg == "-force" || arg == "-f":
					force = true
				case arg == "/" || arg == `\` || arg == "~" || arg == "*" || arg == "." || arg == ".." ||
					strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, `\`) || strings.HasPrefix(arg, "~") ||
					(len(arg) >= 3 && arg[1] == ':' && (arg[2] == '\\' || arg[2] == '/')):
					broad = true
				}
			}
			if recursive && (force || broad) {
				return true
			}
		}
	}
	return false
}

func windowsHighRiskReasonSegments(segs []shellSegment) string {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "format":
			return "filesystem format"
		case "diskpart", "bcdedit":
			return "disk or boot configuration mutation"
		case "takeown", "icacls":
			return "windows acl/ownership mutation"
		case "runas":
			return "privilege escalation"
		case "reg":
			if len(args) >= 1 && args[0] == "delete" {
				return "windows registry deletion"
			}
		case "start-process":
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-verb" && args[i+1] == "runas" {
					return "privilege escalation"
				}
			}
		case "powershell", "pwsh":
			for _, arg := range args {
				if isPowerShellEncodedFlag(arg) {
					return "encoded powershell execution"
				}
			}
		}
	}
	return ""
}

func parsePowerShellSwitchBody(arg string) (string, bool) {
	if len(arg) < 2 || strings.HasPrefix(arg, "--") {
		return "", false
	}
	if arg[0] != '-' && arg[0] != '/' {
		return "", false
	}
	return strings.ToLower(arg[1:]), true
}

func isPowerShellEncodedFlag(arg string) bool {
	body, ok := parsePowerShellSwitchBody(arg)
	if !ok {
		return false
	}
	return body == "e" || body == "ec" || (len(body) >= 2 && strings.HasPrefix("encodedcommand", body))
}

func isPowerShellCommandFlag(arg string) bool {
	body, ok := parsePowerShellSwitchBody(arg)
	if !ok {
		return false
	}
	return body != "" && (strings.HasPrefix("command", body) || strings.HasPrefix("commandwithargs", body) || body == "cwa")
}

func isPowerShellValueFlag(body string) bool {
	for _, full := range []string{
		"executionpolicy", "ep", "ex",
		"windowstyle",
		"workingdirectory", "wd",
		"configurationname",
		"outputformat", "of",
		"inputformat", "if",
		"settingsfile",
		"version",
	} {
		if body == full || (len(body) >= 2 && strings.HasPrefix(full, body)) {
			return true
		}
	}
	return body == "w" || body == "v" || body == "o"
}

func pwshHasInlineProgram(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || a == "-" {
			return false
		}
		body, ok := parsePowerShellSwitchBody(a)
		if !ok {
			return false
		}
		if isPowerShellEncodedFlag(a) || isPowerShellCommandFlag(a) {
			return true
		}
		if body == "f" || (len(body) >= 2 && strings.HasPrefix("file", body)) {
			return false
		}
		if i+1 < len(args) && !strings.ContainsAny(a, "=:") {
			if _, nextIsSwitch := parsePowerShellSwitchBody(args[i+1]); !nextIsSwitch && isPowerShellValueFlag(body) {
				i++
			}
		}
	}
	return false
}
