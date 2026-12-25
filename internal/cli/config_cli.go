package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/config"
)

type configCLIEnv struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	CWD    string
	Client DaemonClient
}

func (e configCLIEnv) client() DaemonClient {
	if e.Client != nil {
		return e.Client
	}
	return defaultDaemonClient{}
}

func runConfigCLI(args []string) (int, error) {
	cwd, _ := os.Getwd()
	return runConfigCLIWithEnv(args, configCLIEnv{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		CWD:    cwd,
	})
}

func runConfigCLIWithEnv(args []string, env configCLIEnv) (int, error) {
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if env.CWD == "" {
		env.CWD, _ = os.Getwd()
	}

	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printConfigCLIUsage(env.Stdout)
		return 0, nil
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "path":
		return configCmdPath(rest, env)
	case "schema":
		return configCmdSchema(rest, env)
	case "validate":
		return configCmdValidate(rest, env)
	case "effective":
		return configCmdEffective(rest, env)
	case "reload":
		return configCmdReload(rest, env)
	case "secret":
		return configCmdSecret(rest, env)
	case "mcp-secret":
		return configCmdMCPSecret(rest, env)
	case "secret-backend":
		return configCmdSecretBackend(rest, env)
	default:
		return 1, fmt.Errorf("unknown config subcommand %q (expected path|schema|validate|effective|reload|secret|mcp-secret|secret-backend)", sub)
	}
}

func printConfigCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: dodo config <command> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  path            Show resolved global, project, and secrets file paths")
	fmt.Fprintln(w, "  schema          Print or write JSON Schema (Draft 2020-12) for editor autocomplete")
	fmt.Fprintln(w, "  validate        Parse and validate layered global + project config")
	fmt.Fprintln(w, "  effective       Show merged effective config (redacted secrets) and layer sources")
	fmt.Fprintln(w, "  reload          Notify running daemons to reload config from disk")
	fmt.Fprintln(w, "  secret          Manage provider API keys (list|set|delete)")
	fmt.Fprintln(w, "  mcp-secret      Manage SHA-256 target-bound MCP secrets (list|set|rebind|delete)")
	fmt.Fprintln(w, "  secret-backend  Inspect, switch, or migrate secret backend (status|set|migrate)")
}

func resolveConfigCLIFiles(cfgFlag, wsFlag, cwd string) (cfgPath, wsRoot string) {
	cfgPath = config.ResolveGlobalConfigPath(cfgFlag)
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}
	wsRoot = strings.TrimSpace(wsFlag)
	if wsRoot == "" {
		wsRoot = cwd
	}
	if abs, err := filepath.Abs(wsRoot); err == nil {
		wsRoot = abs
	}
	return cfgPath, wsRoot
}

func configCmdPath(args []string, env configCLIEnv) (int, error) {
	fs := flag.NewFlagSet("config path", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	wsFlag := fs.String("workspace", "", "workspace directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	cfgPath, wsRoot := resolveConfigCLIFiles(*cfgFlag, *wsFlag, env.CWD)
	projPath := config.ProjectConfigPath(wsRoot)
	secPath := config.ResolveReadableAgentSecretsPath(cfgPath)
	schemaPath := config.DefaultSchemaPath(cfgPath)
	if *asJSON {
		out := map[string]string{
			"global":  cfgPath,
			"project": projPath,
			"secrets": secPath,
			"schema":  schemaPath,
		}
		b, _ := config.MarshalJSONClean(out)
		fmt.Fprintln(env.Stdout, string(b))
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "Global:  %s\n", cfgPath)
	if projPath != "" {
		fmt.Fprintf(env.Stdout, "Project: %s\n", projPath)
	} else {
		fmt.Fprintf(env.Stdout, "Project: (none in %s)\n", filepath.Join(wsRoot, ".dodo"))
	}
	fmt.Fprintf(env.Stdout, "Secrets: %s\n", secPath)
	fmt.Fprintf(env.Stdout, "Schema:  %s\n", schemaPath)
	return 0, nil
}

func configCmdSchema(args []string, env configCLIEnv) (int, error) {
	fs := flag.NewFlagSet("config schema", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	write := fs.Bool("write", false, "write schema to disk (default <configDir>/config.schema.json)")
	outPath := fs.String("out", "", "explicit output path when --write is set")
	link := fs.Bool("link", false, "also write \"$schema\" into the config file")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	cfgPath, _ := resolveConfigCLIFiles(*cfgFlag, "", env.CWD)
	if !*write && *outPath == "" && !*link {
		data, err := config.MarshalJSONSchema()
		if err != nil {
			return 1, err
		}
		_, _ = env.Stdout.Write(data)
		return 0, nil
	}
	dest := strings.TrimSpace(*outPath)
	if dest == "" {
		dest = config.DefaultSchemaPath(cfgPath)
	}
	written, err := config.WriteJSONSchema(dest)
	if err != nil {
		return 1, err
	}
	fmt.Fprintf(env.Stdout, "Wrote JSON Schema: %s\n", written)
	if *link {
		if err := config.LinkJSONSchema(cfgPath, written); err != nil {
			return 1, err
		}
		fmt.Fprintf(env.Stdout, "Linked $schema in: %s\n", cfgPath)
	}
	return 0, nil
}

func configCmdValidate(args []string, env configCLIEnv) (int, error) {
	fs := flag.NewFlagSet("config validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	wsFlag := fs.String("workspace", "", "workspace directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	cfgPath, wsRoot := resolveConfigCLIFiles(*cfgFlag, *wsFlag, env.CWD)
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsRoot,
	})
	if err != nil {
		if *asJSON {
			b, _ := config.MarshalJSONClean(map[string]any{
				"valid":  false,
				"error":  err.Error(),
				"global": cfgPath,
			})
			fmt.Fprintln(env.Stdout, string(b))
			return 1, nil
		}
		return 1, err
	}
	if *asJSON {
		b, _ := config.MarshalJSONClean(map[string]any{
			"valid":    true,
			"global":   cfg.FilePath,
			"project":  cfg.ProjectFilePath,
			"warnings": cfg.LoadWarnings,
		})
		fmt.Fprintln(env.Stdout, string(b))
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "OK: %s\n", cfg.FilePath)
	if cfg.ProjectFilePath != "" {
		fmt.Fprintf(env.Stdout, "Project layer: %s (trusted=%v)\n", cfg.ProjectFilePath, config.IsLocalFolderTrusted(cfg.TrustedFolders, wsRoot))
	}
	for _, w := range cfg.LoadWarnings {
		fmt.Fprintf(env.Stdout, "warning: %s\n", w)
	}
	return 0, nil
}

func configCmdEffective(args []string, env configCLIEnv) (int, error) {
	fs := flag.NewFlagSet("config effective", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	wsFlag := fs.String("workspace", "", "workspace directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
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
	if *asJSON {
		payload := map[string]any{
			"globalPath":  cfg.FilePath,
			"projectPath": cfg.ProjectFilePath,
			"config":      cfg,
			"sources":     cfg.Sources,
			"warnings":    cfg.LoadWarnings,
		}
		b, err := config.MarshalJSONClean(payload)
		if err != nil {
			return 1, err
		}
		fmt.Fprintln(env.Stdout, string(b))
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "Global:  %s\n", cfg.FilePath)
	if cfg.ProjectFilePath != "" {
		fmt.Fprintf(env.Stdout, "Project: %s\n", cfg.ProjectFilePath)
	}
	fmt.Fprintf(env.Stdout, "Theme:   %s [%s]\n", cfg.Theme.Name, sourceLabel(cfg.Sources, "theme.name"))
	fmt.Fprintf(env.Stdout, "Client:  %s [%s]\n", cfg.EffectiveClientMode(), sourceLabel(cfg.Sources, "clientMode"))
	pid, _, model := config.ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets)
	modelDisplay := "(not configured)"
	if pid != "" && model != "" {
		modelDisplay = pid + " / " + model
	}
	fmt.Fprintf(env.Stdout, "Model:   %s [%s]\n", modelDisplay, sourceLabel(cfg.Sources, "nativeAgent.defaultModel"))
	fmt.Fprintf(env.Stdout, "Mode:    %s [%s]\n", cfg.NativeAgent.EffectiveMode(), sourceLabel(cfg.Sources, "nativeAgent.defaultMode"))
	fmt.Fprintf(env.Stdout, "Backend: %s\n", fallbackStr(cfg.SecretBackend, "file"))
	if len(cfg.LoadWarnings) > 0 {
		fmt.Fprintln(env.Stdout, "\nWarnings:")
		for _, w := range cfg.LoadWarnings {
			fmt.Fprintf(env.Stdout, "  ! %s\n", w)
		}
	}
	return 0, nil
}

func sourceLabel(sources map[string]config.ConfigSource, key string) string {
	if s, ok := sources[key]; ok && s != "" {
		return string(s)
	}
	return string(config.SourceDefault)
}

func fallbackStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return v
}

func configCmdReload(args []string, env configCLIEnv) (int, error) {
	fs := flag.NewFlagSet("config reload", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	cfgPath, _ := resolveConfigCLIFiles(*cfgFlag, "", env.CWD)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	env.client().NotifyConfigChanged(ctx, cfgPath, "")
	fmt.Fprintf(env.Stdout, "Sent reload notification for %s\n", cfgPath)
	return 0, nil
}
