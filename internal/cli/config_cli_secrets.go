package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dodo/internal/config"
)

func configCmdSecret(args []string, env configCLIEnv) (int, error) {
	if len(args) == 0 {
		return 1, fmt.Errorf("usage: dodo config secret <list|set <provider>|delete <provider>> [--config path]")
	}
	action := args[0]
	fs := flag.NewFlagSet("config secret", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	valFlag := fs.String("value", "", "secret value (or pass via stdin)")
	pos, err := parseInterspersedFlags(fs, args[1:])
	if err != nil {
		return 1, err
	}
	cfgPath, _ := resolveConfigCLIFiles(*cfgFlag, "", env.CWD)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return 1, err
	}
	store, openWarns := config.OpenSecretStore(cfgPath, cfg.SecretBackend)
	for _, w := range openWarns {
		fmt.Fprintf(env.Stderr, "warning: %s\n", w)
	}
	bundle, loadWarns, err := store.Load()
	for _, w := range loadWarns {
		fmt.Fprintf(env.Stderr, "warning: %s\n", w)
	}
	if err != nil {
		return 1, err
	}

	switch action {
	case "list":
		providers := cfg.NativeAgent.Providers
		if len(providers) == 0 {
			fmt.Fprintln(env.Stdout, "  (no providers configured)")
			return 0, nil
		}
		for _, pid := range config.SortedProviderIDs(providers) {
			_, src := config.ResolveProviderAPIKey(pid, providers[pid], bundle.Providers)
			stored := bundle.Providers[pid] != ""
			if src == "" {
				src = "unset"
			}
			extra := ""
			if stored && strings.HasPrefix(src, "env:") {
				extra = " (overrides stored secret)"
			}
			fmt.Fprintf(env.Stdout, "  %-16s %s%s\n", pid, src, extra)
		}
		return 0, nil

	case "set":
		if len(pos) < 1 {
			return 1, fmt.Errorf("usage: dodo config secret set <provider> [--value <key> | stdin]")
		}
		pid := strings.TrimSpace(pos[0])
		val := strings.TrimSpace(*valFlag)
		if val == "" {
			raw, rerr := io.ReadAll(env.Stdin)
			if rerr != nil {
				return 1, rerr
			}
			val = strings.TrimSpace(string(raw))
		}
		if val == "" {
			return 1, fmt.Errorf("secret value is required via --value or stdin")
		}
		if bundle.Providers == nil {
			bundle.Providers = map[string]string{}
		}
		bundle.Providers[pid] = val
		if err := store.SaveProviders(bundle.Providers); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		fmt.Fprintf(env.Stdout, "Saved secret for provider %q (%s backend)\n", pid, store.BackendName())
		return 0, nil

	case "delete", "rm":
		if len(pos) < 1 {
			return 1, fmt.Errorf("usage: dodo config secret delete <provider>")
		}
		pid := strings.TrimSpace(pos[0])
		delete(bundle.Providers, pid)
		if err := store.SaveProviders(bundle.Providers); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		fmt.Fprintf(env.Stdout, "Deleted secret for provider %q\n", pid)
		return 0, nil

	default:
		return 1, fmt.Errorf("unknown secret action %q (expected list|set|delete)", action)
	}
}

func configCmdMCPSecret(args []string, env configCLIEnv) (int, error) {
	if len(args) == 0 {
		return 1, fmt.Errorf("usage: dodo config mcp-secret <list|set <server> <key>|rebind <server>|delete <server> [key]>")
	}
	action := args[0]
	fs := flag.NewFlagSet("config mcp-secret", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	wsFlag := fs.String("workspace", "", "workspace directory (for workspace-scoped MCP servers)")
	valFlag := fs.String("value", "", "secret value (or pass via stdin)")
	asJSON := fs.Bool("json", false, "output JSON")
	pos, err := parseInterspersedFlags(fs, args[1:])
	if err != nil {
		return 1, err
	}
	cfgPath, wsRoot := resolveConfigCLIFiles(*cfgFlag, *wsFlag, env.CWD)
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsRoot,
	})
	if err != nil {
		return 1, err
	}
	store, openWarns := config.OpenSecretStore(cfgPath, cfg.SecretBackend)
	for _, w := range openWarns {
		fmt.Fprintf(env.Stderr, "warning: %s\n", w)
	}
	bundle, loadWarns, err := store.Load()
	for _, w := range loadWarns {
		fmt.Fprintf(env.Stderr, "warning: %s\n", w)
	}
	if err != nil {
		return 1, err
	}
	if bundle.MCPSecrets == nil {
		bundle.MCPSecrets = map[string]config.BoundMCPSecret{}
	}

	wsExplicit := strings.TrimSpace(*wsFlag) != ""
	var wsEntries []config.DiscoveredMCPServer
	if wsRoot != "" {
		wsEntries = config.DiscoverLocalWorkspaceMCP(wsRoot)
	}
	allEntries := config.MergeMCPServers(cfg.NativeAgent.MCPServers, wsEntries)

	resolveEntry := func(serverID string) (config.DiscoveredMCPServer, error) {
		if wsExplicit {
			for _, e := range wsEntries {
				if e.ID == serverID {
					return e, nil
				}
			}
			return config.DiscoveredMCPServer{}, fmt.Errorf("MCP server %q not found in workspace %s", serverID, wsRoot)
		}
		if srv, ok := cfg.NativeAgent.MCPServers[serverID]; ok {
			return config.DiscoveredMCPServer{
				ID:     serverID,
				Source: "global",
				Config: srv,
			}, nil
		}
		for _, e := range wsEntries {
			if e.ID == serverID {
				return e, nil
			}
		}
		return config.DiscoveredMCPServer{}, fmt.Errorf("MCP server %q not found in config", serverID)
	}

	switch action {
	case "list":
		type item struct {
			BindKey  string   `json:"bindKey"`
			ServerID string   `json:"serverId"`
			Source   string   `json:"source"`
			Scope    string   `json:"scope,omitempty"`
			Target   string   `json:"target"`
			Keys     []string `json:"keys"`
			Rebind   bool     `json:"rebindRequired,omitempty"`
		}
		var out []item
		keys := make([]string, 0, len(bundle.MCPSecrets))
		for bk := range bundle.MCPSecrets {
			keys = append(keys, bk)
		}
		sort.Strings(keys)
		for _, bk := range keys {
			rec := bundle.MCPSecrets[bk]
			var skeys []string
			for sk := range rec.Secrets {
				skeys = append(skeys, sk)
			}
			sort.Strings(skeys)
			rebind := false
			for _, e := range allEntries {
				if config.BoundMCPSecretMatchesEntryIdentity(rec, e) {
					_, rebind = config.ResolveBoundMCPSecrets(e, bundle.MCPSecrets)
					break
				}
			}
			out = append(out, item{
				BindKey:  bk,
				ServerID: rec.ServerID,
				Source:   rec.Source,
				Scope:    rec.Scope,
				Target:   rec.Target,
				Keys:     skeys,
				Rebind:   rebind,
			})
		}
		if *asJSON {
			b, _ := json.MarshalIndent(out, "", "  ")
			fmt.Fprintln(env.Stdout, string(b))
			return 0, nil
		}
		if len(out) == 0 {
			fmt.Fprintln(env.Stdout, "(no bound MCP secrets)")
			return 0, nil
		}
		for _, it := range out {
			flagStr := ""
			if it.Rebind {
				flagStr = " [REBIND REQUIRED]"
			}
			fmt.Fprintf(env.Stdout, "  %-16s source=%-24s keys=[%s] target=%s%s\n", it.ServerID, it.Source, strings.Join(it.Keys, ","), it.Target, flagStr)
		}
		return 0, nil

	case "set":
		if len(pos) < 2 {
			return 1, fmt.Errorf("usage: dodo config mcp-secret set <server> <key> [--value <secret> | stdin]")
		}
		serverID := strings.TrimSpace(pos[0])
		secretKey := strings.TrimSpace(pos[1])
		entry, err := resolveEntry(serverID)
		if err != nil {
			return 1, err
		}
		val := strings.TrimSpace(*valFlag)
		if val == "" {
			raw, rerr := io.ReadAll(env.Stdin)
			if rerr != nil {
				return 1, rerr
			}
			val = strings.TrimSpace(string(raw))
		}
		if val == "" {
			return 1, fmt.Errorf("secret value is required via --value or stdin")
		}
		bundle.MCPSecrets = config.SetBoundMCPSecret(bundle.MCPSecrets, entry, secretKey, val)
		if err := store.SaveMCPSecrets(bundle.MCPSecrets); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		fmt.Fprintf(env.Stdout, "Bound secret %q for MCP server %q (%s, target: %s)\n", secretKey, serverID, entry.EffectiveSource(), config.MCPTargetIdentity(entry.Config))
		return 0, nil

	case "rebind":
		if len(pos) < 1 {
			return 1, fmt.Errorf("usage: dodo config mcp-secret rebind <server>")
		}
		serverID := strings.TrimSpace(pos[0])
		entry, err := resolveEntry(serverID)
		if err != nil {
			return 1, err
		}
		var collected map[string]string
		var oldKeys []string
		for bk, rec := range bundle.MCPSecrets {
			if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) && len(rec.Secrets) > 0 {
				oldKeys = append(oldKeys, bk)
				if collected == nil {
					collected = map[string]string{}
				}
				for sk, sv := range rec.Secrets {
					collected[sk] = sv
				}
			}
		}
		if len(collected) == 0 {
			return 1, fmt.Errorf("no existing bound secrets found for MCP server %q (%s)", serverID, entry.EffectiveSource())
		}
		for _, bk := range oldKeys {
			delete(bundle.MCPSecrets, bk)
		}
		for sk, sv := range collected {
			bundle.MCPSecrets = config.SetBoundMCPSecret(bundle.MCPSecrets, entry, sk, sv)
		}
		if err := store.SaveMCPSecrets(bundle.MCPSecrets); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		fmt.Fprintf(env.Stdout, "Rebound %d secret(s) for MCP server %q (%s) to %s\n", len(collected), serverID, entry.EffectiveSource(), config.MCPTargetIdentity(entry.Config))
		return 0, nil

	case "delete", "rm":
		if len(pos) < 1 {
			return 1, fmt.Errorf("usage: dodo config mcp-secret delete <server> [key]")
		}
		serverID := strings.TrimSpace(pos[0])
		secretKey := ""
		if len(pos) >= 2 {
			secretKey = strings.TrimSpace(pos[1])
		}
		resolved, resolvedErr := resolveEntry(serverID)
		rawWS := ""
		canonWS := ""
		if wsExplicit && wsRoot != "" {
			rawWS = filepath.Clean(wsRoot)
			if abs, aerr := filepath.Abs(rawWS); aerr == nil {
				rawWS = filepath.Clean(abs)
			}
			canonWS = rawWS
			if real, rerr := filepath.EvalSymlinks(rawWS); rerr == nil {
				canonWS = filepath.Clean(real)
			}
		}
		for bk, rec := range bundle.MCPSecrets {
			if resolvedErr == nil {
				if !config.BoundMCPSecretMatchesEntryIdentity(rec, resolved) {
					continue
				}
			} else {
				// Server already removed from config: still isolate by global vs explicit workspace scope.
				if strings.TrimSpace(rec.ServerID) != serverID {
					continue
				}
				if wsExplicit {
					recScope := filepath.Clean(strings.TrimSpace(rec.Scope))
					if recScope != canonWS && recScope != rawWS {
						continue
					}
				} else if strings.TrimSpace(rec.Source) != "global" {
					continue
				}
			}
			if secretKey == "" {
				delete(bundle.MCPSecrets, bk)
			} else {
				delete(rec.Secrets, secretKey)
				if len(rec.Secrets) == 0 {
					delete(bundle.MCPSecrets, bk)
				} else {
					bundle.MCPSecrets[bk] = rec
				}
			}
		}
		if err := store.SaveMCPSecrets(bundle.MCPSecrets); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		fmt.Fprintf(env.Stdout, "Deleted MCP secret(s) for %q\n", serverID)
		return 0, nil

	default:
		return 1, fmt.Errorf("unknown mcp-secret action %q (expected list|set|rebind|delete)", action)
	}
}

func configCmdSecretBackend(args []string, env configCLIEnv) (int, error) {
	action := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("config secret-backend", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	pos, err := parseInterspersedFlags(fs, rest)
	if err != nil {
		return 1, err
	}
	cfgPath, _ := resolveConfigCLIFiles(*cfgFlag, "", env.CWD)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return 1, err
	}
	switch action {
	case "status":
		avail, detail := config.KeychainAvailable()
		fmt.Fprintf(env.Stdout, "Configured backend: %s\n", fallbackStr(cfg.SecretBackend, "file"))
		fmt.Fprintf(env.Stdout, "Keychain available: %v (%s)\n", avail, detail)
		if warn, insecure := config.CheckAgentSecretsPermissions(cfgPath); insecure {
			fmt.Fprintf(env.Stdout, "Warning: %s\n", warn)
		}
		return 0, nil

	case "set":
		if len(pos) < 1 {
			return 1, fmt.Errorf("usage: dodo config secret-backend set <file|keychain>")
		}
		target := strings.ToLower(strings.TrimSpace(pos[0]))
		if err := config.SaveSecretBackend(cfgPath, target); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		fmt.Fprintf(env.Stdout, "Set secretBackend=%s in %s\n", target, cfgPath)
		return 0, nil

	case "migrate":
		if len(pos) < 1 {
			return 1, fmt.Errorf("usage: dodo config secret-backend migrate <file|keychain>")
		}
		dstName := strings.ToLower(strings.TrimSpace(pos[0]))
		srcName := fallbackStr(cfg.SecretBackend, "file")
		if dstName == srcName {
			fmt.Fprintf(env.Stdout, "Already using %s backend\n", dstName)
			return 0, nil
		}
		src, srcWarns := config.OpenSecretStore(cfgPath, srcName)
		if src.BackendName() != srcName {
			return 1, fmt.Errorf("source backend %q unavailable: %s", srcName, strings.Join(srcWarns, "; "))
		}
		dst, warns := config.OpenSecretStore(cfgPath, dstName)
		if dst.BackendName() != dstName {
			return 1, fmt.Errorf("target backend %q unavailable: %s", dstName, strings.Join(warns, "; "))
		}
		nProv, nMCP, err := config.MigrateSecretStore(src, dst)
		if err != nil {
			return 1, err
		}
		if err := config.SaveSecretBackend(cfgPath, dstName); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		fmt.Fprintf(env.Stdout, "Migrated %d provider key(s) and %d MCP secret record(s) from %s to %s\n", nProv, nMCP, srcName, dstName)
		return 0, nil

	default:
		return 1, fmt.Errorf("unknown secret-backend action %q (expected status|set|migrate)", action)
	}
}
