package cli

import (
	"dodo/internal/config"
	"dodo/internal/daemon"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// extractMuxGlobals strips global flags (--config, --daemon, --socket, --dir,
// --json) that appear before the subcommand name, returning the remaining args.
func extractMuxGlobals(args []string) (muxGlobalOpts, []string, error) {
	opts := muxGlobalOpts{
		ConfigPath: config.ResolveGlobalConfigPath(""),
	}
	var rest []string
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case a == "--json":
			opts.JSON = true
			i++
		case a == "-h" || a == "--help":
			return opts, []string{"help"}, nil
		case a == "--config" || a == "-config":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--config requires a value")
			}
			opts.ConfigPath = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--config="):
			opts.ConfigPath = strings.TrimPrefix(a, "--config=")
			i++
		case a == "--daemon":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--daemon requires an ID")
			}
			opts.DaemonID = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--daemon="):
			opts.DaemonID = strings.TrimPrefix(a, "--daemon=")
			i++
		case a == "--socket":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--socket requires a path")
			}
			opts.SocketPath = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--socket="):
			opts.SocketPath = strings.TrimPrefix(a, "--socket=")
			i++
		case a == "--dir":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--dir requires a directory path")
			}
			opts.Dir = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--dir="):
			opts.Dir = strings.TrimPrefix(a, "--dir=")
			i++
		case a == "--remote":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--remote requires a host spec (e.g. user@host or user@host:2222)")
			}
			opts.Remote = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--remote="):
			opts.Remote = strings.TrimPrefix(a, "--remote=")
			i++
		case a == "--remote-bin":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--remote-bin requires a path")
			}
			opts.RemoteBin = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--remote-bin="):
			opts.RemoteBin = strings.TrimPrefix(a, "--remote-bin=")
			i++
		case a == "-t" || a == "--target":
			if i+1 >= len(args) {
				return opts, nil, errors.New("-t/--target requires a target spec")
			}
			opts.Target = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--target="):
			opts.Target = strings.TrimPrefix(a, "--target=")
			i++
		case strings.HasPrefix(a, "-t") && len(a) > 2:
			opts.Target = a[2:]
			i++
		default:
			return opts, nil, fmt.Errorf("unknown flag %q (run 'dodo mux help')", a)
		}
	}
	if abs, err := filepath.Abs(opts.ConfigPath); err == nil {
		opts.ConfigPath = abs
	}
	return opts, rest, nil
}

func bindCommonMuxFlags(fs *flag.FlagSet, g *muxGlobalOpts) {
	bindOnce := func(name string, fn func()) {
		if fs.Lookup(name) == nil {
			fn()
		}
	}
	bindOnce("config", func() { fs.StringVar(&g.ConfigPath, "config", g.ConfigPath, "configuration file") })
	bindOnce("daemon", func() { fs.StringVar(&g.DaemonID, "daemon", g.DaemonID, "target daemon ID") })
	bindOnce("socket", func() { fs.StringVar(&g.SocketPath, "socket", g.SocketPath, "target daemon socket path") })
	bindOnce("dir", func() { fs.StringVar(&g.Dir, "dir", g.Dir, "target project directory") })
	bindOnce("remote", func() {
		fs.StringVar(&g.Remote, "remote", g.Remote, "remote SSH host (e.g. user@host or user@host:2222)")
	})
	bindOnce("remote-bin", func() {
		fs.StringVar(&g.RemoteBin, "remote-bin", g.RemoteBin, "remote dodo executable (default \"dodo\")")
	})
	bindOnce("json", func() { fs.BoolVar(&g.JSON, "json", g.JSON, "emit structured JSON output") })
}

func bindTargetMuxFlag(fs *flag.FlagSet, g *muxGlobalOpts) {
	fs.StringVar(&g.Target, "t", g.Target, "target pane or workspace (e.g. w1:t1:p2, pn_..., term, agent, w1:term)")
	fs.StringVar(&g.Target, "target", g.Target, "target pane or workspace")
}

// parseInterspersedFlags allows flags to appear before or after positional
// arguments (stopping flag scanning at "--"), so ergonomic invocations like
// `dodo mux send -t term "go test ./..." Enter --wait-idle --capture` work
// naturally without Go's default flag.FlagSet stopping at the first positional.
func parseInterspersedFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	type boolFlagger interface {
		IsBoolFlag() bool
	}
	var flagArgs []string
	var posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			raw := a[1:]
			if strings.HasPrefix(raw, "-") {
				raw = raw[1:]
			}
			name := raw
			hasEq := false
			if eq := strings.IndexByte(raw, '='); eq >= 0 {
				name = raw[:eq]
				hasEq = true
			}
			if f := fs.Lookup(name); f != nil {
				flagArgs = append(flagArgs, a)
				isBool := false
				if bf, ok := f.Value.(boolFlagger); ok && bf.IsBoolFlag() {
					isBool = true
				}
				if !isBool && !hasEq {
					if i+1 >= len(args) {
						return nil, fmt.Errorf("flag needs an argument: %s", a)
					}
					i++
					flagArgs = append(flagArgs, args[i])
				}
				continue
			}
			// Unknown flags before any positional arg should still error via fs.Parse;
			// after a positional arg, keep as positional (e.g. `mux send ls -la`).
			if len(posArgs) == 0 {
				flagArgs = append(flagArgs, a)
				continue
			}
		}
		posArgs = append(posArgs, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	posArgs = append(posArgs, fs.Args()...)
	return posArgs, nil
}

type resolvedDaemon struct {
	SocketPath string
	DaemonID   string
	Root       string
	SameEnv    bool
}

func resolveMuxDaemon(g muxGlobalOpts) (resolvedDaemon, error) {
	return resolveMuxDaemonWithEnv(g, defaultMuxCLIEnv())
}

func resolveMuxDaemonWithEnv(g muxGlobalOpts, env muxCLIEnv) (resolvedDaemon, error) {
	if strings.TrimSpace(g.Remote) != "" {
		spec, err := daemon.ParseSSHRemote(g.Remote)
		if err != nil {
			return resolvedDaemon{}, err
		}
		if strings.TrimSpace(g.Dir) != "" {
			spec.Dir = strings.TrimSpace(g.Dir)
		}
		if strings.TrimSpace(g.DaemonID) != "" {
			spec.DaemonID = strings.TrimSpace(g.DaemonID)
		}
		if strings.TrimSpace(g.SocketPath) != "" {
			spec.Socket = strings.TrimSpace(g.SocketPath)
		}
		if strings.TrimSpace(g.RemoteBin) != "" {
			spec.RemoteBin = strings.TrimSpace(g.RemoteBin)
		}
		return resolvedDaemon{
			SocketPath: daemon.FormatSSHRemoteEndpoint(spec),
			DaemonID:   spec.DaemonID,
			Root:       spec.Dir,
			SameEnv:    false,
		}, nil
	}
	if !daemon.Supported() {
		return resolvedDaemon{}, daemon.ErrUnsupported
	}
	if strings.TrimSpace(g.SocketPath) != "" {
		return resolvedDaemon{
			SocketPath: g.SocketPath,
			SameEnv:    g.SocketPath == env.getenv("DODO_DAEMON_SOCK"),
		}, nil
	}

	// If no explicit daemon/dir overrides were passed and we are inside a Dodo
	// terminal pane, use its injected socket directly for zero-latency RPC.
	envSock := strings.TrimSpace(env.getenv("DODO_DAEMON_SOCK"))
	envID := strings.TrimSpace(env.getenv("DODO_DAEMON_ID"))
	if g.DaemonID == "" && g.Dir == "" && envSock != "" {
		if env.Client != nil {
			return resolvedDaemon{
				SocketPath: envSock,
				DaemonID:   envID,
				SameEnv:    true,
			}, nil
		}
		if _, err := os.Stat(envSock); err == nil {
			return resolvedDaemon{
				SocketPath: envSock,
				DaemonID:   envID,
				SameEnv:    true,
			}, nil
		}
	}

	list, err := env.client().List(g.ConfigPath)
	if err != nil {
		return resolvedDaemon{}, err
	}

	if g.DaemonID != "" {
		want := strings.TrimSpace(g.DaemonID)
		var prefixMatches []daemon.Info
		for _, info := range list {
			if info.ID == want {
				return resolvedDaemon{
					SocketPath: info.SocketPath,
					DaemonID:   info.ID,
					Root:       info.Root,
					SameEnv:    info.ID == envID,
				}, nil
			}
			if strings.HasPrefix(info.ID, want) {
				prefixMatches = append(prefixMatches, info)
			}
		}
		if len(prefixMatches) == 1 {
			m := prefixMatches[0]
			return resolvedDaemon{
				SocketPath: m.SocketPath,
				DaemonID:   m.ID,
				Root:       m.Root,
				SameEnv:    m.ID == envID,
			}, nil
		}
		if len(prefixMatches) > 1 {
			return resolvedDaemon{}, fmt.Errorf("ambiguous daemon ID prefix %q (%d matches)", want, len(prefixMatches))
		}
		return resolvedDaemon{}, fmt.Errorf("no running Dodo daemon with ID %q", want)
	}

	if g.Dir != "" {
		targetDir, _, err := daemon.ResolveTarget(g.Dir)
		if err != nil {
			return resolvedDaemon{}, err
		}
		if match, ok := daemon.FindBestMatch(list, targetDir); ok {
			return resolvedDaemon{
				SocketPath: match.SocketPath,
				DaemonID:   match.ID,
				Root:       match.Root,
				SameEnv:    match.ID == envID,
			}, nil
		}
		return resolvedDaemon{}, fmt.Errorf("no running Dodo daemon for %s (start one with 'dodo mux start %s')", targetDir, g.Dir)
	}

	if envID != "" {
		for _, info := range list {
			if info.ID == envID {
				return resolvedDaemon{
					SocketPath: info.SocketPath,
					DaemonID:   info.ID,
					Root:       info.Root,
					SameEnv:    true,
				}, nil
			}
		}
	}

	if cwd, err := env.getwd(); err == nil {
		if match, ok := daemon.FindBestMatch(list, cwd); ok {
			return resolvedDaemon{
				SocketPath: match.SocketPath,
				DaemonID:   match.ID,
				Root:       match.Root,
				SameEnv:    match.ID == envID,
			}, nil
		}
	}

	if len(list) == 1 {
		m := list[0]
		return resolvedDaemon{
			SocketPath: m.SocketPath,
			DaemonID:   m.ID,
			Root:       m.Root,
			SameEnv:    m.ID == envID,
		}, nil
	}
	if len(list) == 0 {
		return resolvedDaemon{}, errors.New("no running Dodo daemons found (start one with 'dodo mux start')")
	}
	var ids []string
	for _, info := range list {
		ids = append(ids, fmt.Sprintf("%s (%s)", info.ID, info.Root))
	}
	return resolvedDaemon{}, fmt.Errorf("multiple Dodo daemons running; specify --daemon or --dir: %s", strings.Join(ids, ", "))
}

func effectivePaneTarget(explicit string, rd resolvedDaemon) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	if rd.SameEnv {
		if envRef := strings.TrimSpace(os.Getenv("DODO_PANE_REF")); envRef != "" {
			return envRef
		}
		if envUID := strings.TrimSpace(os.Getenv("DODO_PANE_UID")); envUID != "" {
			return envUID
		}
	}
	return ""
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func parseFlexibleDuration(s string, defaultVal time.Duration) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return defaultVal, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	// Accept plain numeric seconds (e.g. "10" -> 10s) for CLI ergonomics.
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return time.Duration(f * float64(time.Second)), nil
	}
	return 0, fmt.Errorf("invalid duration %q (use e.g. 500ms, 5s, 2m)", s)
}
