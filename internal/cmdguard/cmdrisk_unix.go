package cmdguard

import "strings"

// unixHighRiskReasonSegments flags POSIX/macOS commands whose blast radius extends
// beyond the workspace or that publish/destroy remote state: privilege escalation,
// raw disk/filesystem ops, power control, mass process kills, service mutation,
// permission changes outside the workspace, deletes/moves of system or home paths,
// git history rewrite/discard, package publishing, container/cluster/infrastructure
// teardown, and destructive SQL. collapsed must already be lowercased.
func unixHighRiskReasonSegments(collapsed string, segs []shellSegment, roots []string, cwd string, depth int) string {
	dbClient := false
	for _, seg := range segs {
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "psql", "mysql", "mariadb", "sqlite3", "sqlcmd", "clickhouse-client", "cockroach", "mongo", "mongosh", "redis-cli":
			dbClient = true
		}
	}
	if dbClient {
		for _, needle := range []string{"drop database", "drop table", "drop schema", "truncate table", "dropdatabase(", ".drop(", "flushall", "flushdb"} {
			if strings.Contains(collapsed, needle) {
				return "destructive database statement"
			}
		}
	}
	for idx, seg := range segs {
		// Unwrap before folding case: env -C consumes a directory, and git
		// restore distinguishes -S from -s.
		bin, _, origArgs, _ := segmentCommandTokens(seg.tokens, false)
		args := make([]string, len(origArgs))
		for i, arg := range origArgs {
			args[i] = strings.ToLower(arg)
		}
		if bin == "" {
			continue
		}
		if bin == "sudo" || bin == "doas" {
			return "privilege escalation"
		}
		pos := positionalArgs(args)
		sub := firstPositional(args)
		if reason := nestedShellHighRiskReason(bin, origArgs, roots, depth); reason != "" {
			return reason
		}
		switch {
		case bin == "mkfs" || strings.HasPrefix(bin, "mkfs."):
			return "filesystem format"
		case bin == "dd":
			for _, a := range args {
				if strings.HasPrefix(a, "if=") || strings.HasPrefix(a, "of=") {
					return "raw disk write"
				}
			}
		case bin == "shred":
			return "secure file deletion"
		case bin == "truncate":
			if hasShortOrLongFlag(args, 's', "--size") {
				return "file truncation"
			}
		}
		switch bin {
		case "shutdown", "reboot", "halt", "poweroff":
			return "system power control"
		case "init", "telinit":
			if sub == "0" || sub == "6" {
				return "system power control"
			}
		case "killall", "pkill":
			return "mass process kill"
		case "kill":
			// `kill -9 -1` / `kill -- -1` target every process the user owns.
			if len(args) > 1 && args[len(args)-1] == "-1" {
				return "kill all processes"
			}
		case "systemctl", "service":
			for _, a := range pos {
				switch a {
				case "stop", "disable", "mask", "kill", "poweroff", "reboot", "halt", "isolate":
					return "system service mutation"
				}
			}
		case "launchctl":
			switch sub {
			case "unload", "bootout", "disable", "remove", "kill", "stop":
				return "system service mutation"
			}
		case "crontab":
			if hasAnyArg(args, "-r") {
				return "crontab removal"
			}
		case "su", "pkexec":
			return "privilege escalation"
		case "chmod", "chown", "chgrp", "chflags", "xattr":
			if bin == "chmod" && hasShortOrLongFlag(args, 'r', "--recursive") {
				for _, p := range pos {
					if p == "777" || p == "0777" || p == "a+rwx" {
						return "broad permission change"
					}
				}
			}
			if bin == "chown" && hasShortOrLongFlag(args, 'r', "--recursive") {
				return "recursive ownership change"
			}
			for _, p := range pos {
				if isSensitiveMutationTarget(p) {
					return "permission change outside workspace"
				}
			}
		case "rm", "rmdir", "unlink", "srm":
			for _, p := range pos {
				if isSensitiveMutationTarget(p) {
					return "delete outside workspace"
				}
			}
		case "mv", "cp", "ln", "rsync", "install":
			if bin == "rsync" && hasAnyArg(args, "--delete", "--delete-after", "--delete-before", "--delete-during", "--remove-source-files") {
				return "rsync with delete"
			}
			// cp/rsync/ln/install only overwrite their destination; mv also removes its source.
			check := pos
			if bin != "mv" && len(pos) > 0 {
				check = pos[len(pos)-1:]
			}
			for _, p := range check {
				if isSensitiveMutationTarget(p) {
					return "move or overwrite outside workspace"
				}
			}
		case "tee":
			for _, p := range positionalArgs(origArgs) {
				if isOutsideWorkspacePath(strings.ToLower(p)) && !isHarmlessSink(strings.ToLower(p)) && (len(roots) == 0 || !isWithinAnyWorkspaceRoot(p, roots)) {
					return "write outside workspace"
				}
			}
		case "git":
			gsub, gargs := gitSubcommand(args)
			_, originalGitArgs := gitSubcommand(origArgs)
			switch gsub {
			case "push":
				if gitPushMayDeleteRefs(gargs) {
					return "force push or remote ref deletion"
				}
			case "reset":
				if hasAnyArg(gargs, "--hard") {
					return "hard git reset"
				}
			case "clean":
				if hasShortOrLongFlag(gargs, 'f', "--force") || hasShortOrLongFlag(gargs, 'd') {
					return "force clean untracked files"
				}
			case "branch":
				if hasShortOrLongFlag(gargs, 'd', "--delete") {
					return "branch deletion"
				}
			case "rebase":
				return "git history rewrite"
			case "commit":
				if hasAnyArg(gargs, "--amend") {
					return "git history rewrite"
				}
			case "stash":
				if s := firstPositional(gargs); s == "drop" || s == "clear" {
					return "discard stashed changes"
				}
			case "update-ref":
				if hasAnyArg(gargs, "-d", "--delete") {
					return "git ref deletion"
				}
			case "reflog":
				if s := firstPositional(gargs); s == "expire" || s == "delete" {
					return "git reflog rewrite"
				}
			case "gc", "prune":
				if gsub == "prune" || hasAnyArg(gargs, "--prune=now", "--prune=all") {
					return "git object pruning"
				}
			case "checkout":
				// A preceding shell segment or git -C/--work-tree can change
				// where a bare filename resolves. Review ambiguous cases.
				dir := cwd
				if idx != 0 || len(seg.tokens) != len(args)+1 {
					dir = ""
				}
				for _, opt := range origArgs {
					if !strings.HasPrefix(opt, "-") {
						break
					}
					if opt != "--no-pager" && opt != "-P" && opt != "--no-optional-locks" {
						dir = ""
					}
				}
				if gitCheckoutMayDiscard(originalGitArgs, dir) {
					return "discard working tree changes"
				}
			case "switch":
				if hasAnyArg(gargs, "-f", "--force", "--discard-changes") {
					return "discard working tree changes"
				}
			case "restore":
				if !gitRestoreOnlyUnstages(originalGitArgs) {
					return "restore working tree or replace staged changes"
				}
			case "filter-branch", "filter-repo", "replace":
				return "git history rewrite"
			case "worktree":
				if s := firstPositional(gargs); s == "remove" && hasAnyArg(gargs, "-f", "--force") {
					return "force remove worktree"
				}
			}
		case "npm", "pnpm", "yarn", "bun":
			if bin == "yarn" && sub == "npm" && len(pos) >= 2 {
				sub = pos[1] // yarn berry: `yarn npm publish`
			}
			switch sub {
			case "publish", "unpublish", "deprecate", "dist-tag", "owner":
				return "package publishing"
			}
		case "cargo":
			if sub == "publish" || sub == "yank" || sub == "owner" {
				return "package publishing"
			}
		case "twine", "gem", "poetry", "flit", "hatch", "uv":
			if sub == "upload" || sub == "push" || sub == "publish" || sub == "yank" {
				return "package publishing"
			}
		case "gh":
			if len(pos) >= 2 {
				switch pos[0] + " " + pos[1] {
				case "release create", "release delete", "release upload", "release edit",
					"repo delete", "repo archive", "repo rename", "repo edit",
					"pr merge", "secret set", "secret delete", "variable set", "variable delete", "workflow run":
					return "github remote mutation"
				}
			}
			if sub == "api" && hasAnyArg(args, "-x", "--method") {
				isGet := false
				for i := 0; i < len(args); i++ {
					if (args[i] == "-x" || args[i] == "--method") && i+1 < len(args) && args[i+1] == "get" {
						isGet = true
					}
					if args[i] == "--method=get" {
						isGet = true
					}
				}
				if !isGet {
					return "github api mutation"
				}
			}
		case "docker", "podman", "nerdctl":
			if len(pos) >= 1 {
				switch pos[0] {
				case "push", "rmi":
					return "container registry/image mutation"
				case "rm":
					if hasAnyArg(args, "-f", "--force", "-v", "--volumes") {
						return "force remove containers"
					}
				}
			}
			if len(pos) >= 2 {
				switch pos[0] + " " + pos[1] {
				case "system prune", "image prune", "volume prune", "volume rm", "container prune", "network prune", "builder prune", "image rm":
					return "container resource deletion"
				}
			}
		case "kubectl", "oc":
			pos = positionalArgsSkipping(args, clusterCLIValueFlags...)
			sub = ""
			if len(pos) > 0 {
				sub = pos[0]
			}
			switch sub {
			case "delete", "apply", "replace", "patch", "drain", "scale", "cordon", "taint", "edit", "set", "create":
				return "cluster mutation"
			case "rollout":
				// status / history are read-only queries; restart, undo, pause,
				// resume (and anything unrecognised) change the deployment.
				if len(pos) < 2 || (pos[1] != "status" && pos[1] != "history") {
					return "cluster mutation"
				}
			}
		case "helm":
			if p := positionalArgsSkipping(args, clusterCLIValueFlags...); len(p) > 0 {
				sub = p[0]
			}
			switch sub {
			case "install", "upgrade", "uninstall", "delete", "rollback":
				return "cluster mutation"
			}
		case "terraform", "tofu", "pulumi", "cdk":
			switch sub {
			case "apply", "destroy", "import", "taint", "up", "deploy", "state":
				return "infrastructure mutation"
			}
		case "aws", "gcloud", "az":
			for _, p := range pos {
				if strings.HasPrefix(p, "delete") || strings.HasPrefix(p, "remove") || strings.HasPrefix(p, "terminate") || p == "rb" || p == "rm" || p == "deploy" {
					return "cloud resource mutation"
				}
			}
		case "dropdb", "dropuser":
			return "destructive database statement"
		case "diskutil":
			switch sub {
			case "erasedisk", "erasevolume", "partitiondisk", "zerodisk", "randomdisk", "unmountdisk", "secureerase":
				return "disk mutation"
			}
		case "fdisk", "sfdisk", "parted", "wipefs":
			return "disk mutation"
		case "csrutil", "spctl", "nvram", "defaults":
			if bin != "defaults" || sub == "delete" || sub == "write" {
				return "system configuration mutation"
			}
		}
	}
	return ""
}

// remoteSubstitutionExecReason flags remote scripts executed through process or
// command substitution, e.g. `bash <(curl ...)`, `sh -c "$(curl ...)"`,
// `eval "$(wget -qO- ...)"` or `source <(curl ...)`.
func remoteSubstitutionExecReason(collapsed string) string {
	return remoteSubstitutionExecReasonSegments(collapsed, collectParsedSegments(collapsed))
}

func remoteSubstitutionExecReasonSegments(collapsed string, segs []shellSegment) string {
	if !hasRemoteScriptFetchSegments(segs) {
		return ""
	}
	substituted := false
	for _, fetch := range []string{"curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod"} {
		for _, open := range []string{"<(", "$(", "`", "\"$(", "<( ", "$( "} {
			if strings.Contains(collapsed, open+fetch) {
				substituted = true
			}
		}
	}
	if !substituted {
		return ""
	}
	for _, seg := range segs {
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		if fam := canonicalInterpreter(bin); fam == "eval" || fam == "source" || fam == "." || shellInterpreters[fam] || scriptInterpreters[fam] {
			return "remote script execution via substitution"
		}
	}
	return ""
}

var shellInterpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true,
	"ash": true, "yash": true, "nu": true, "xonsh": true, "elvish": true,
}

// scriptInterpreters holds canonical (see canonicalInterpreter) interpreter families.
var scriptInterpreters = map[string]bool{
	"python": true, "perl": true, "ruby": true, "node": true, "deno": true, "bun": true, "php": true, "lua": true,
	"osascript": true, "pwsh": true, "cmd": true, "iex": true, "invoke-expression": true, "rscript": true, "julia": true, "tclsh": true,
}

// nestedShellHighRiskReason re-classifies the command string handed to a nested
// shell (`bash -c "..."`, `sh -lc '...'`, `eval "..."`) so quoting cannot hide a
// high-risk command from the segment rules.
func nestedShellHighRiskReason(bin string, args []string, roots []string, depth int) string {
	var text string
	switch {
	case bin == "eval":
		text = strings.Join(args, " ")
	case shellInterpreters[canonicalInterpreter(bin)]:
		for i, a := range args {
			if a == "--" {
				break
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c") {
				if i+1 < len(args) {
					text = args[i+1]
				}
				break
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		return ""
	}
	if r, why := classifyCommandRiskDepth(text, roots, "", depth+1); r == RiskHigh {
		return "nested shell: " + why
	}
	return ""
}

// isBareInterpreterTokens reports whether tokens invoke a shell or script
// interpreter without a script file, i.e. the program text comes from stdin,
// a heredoc, or a here-string (`sh`, `FOO=1 sh`, `env -i sh`, `time sh`,
// `bash -s -- x`, `python3 - <<eof`, `node < /dev/stdin`).
func isBareInterpreterTokens(tokens []shellToken) bool {
	bin, _, args, _ := segmentCommandTokens(tokens, true)
	if bin == "" {
		return false
	}
	fam := canonicalInterpreter(bin)
	if !shellInterpreters[fam] && !scriptInterpreters[fam] {
		return false
	}
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch {
		case a == "--" || a == "-" || a == "-s":
			return true
		case strings.HasPrefix(a, "-"):
		default:
			return false // a script path, or the code operand of -c / -e
		}
	}
	return true
}
