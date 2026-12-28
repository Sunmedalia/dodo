package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/config"
	"golang.org/x/term"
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
	case "bot-key":
		return configCmdBotKey(rest, env)
	default:
		return 1, fmt.Errorf("unknown config subcommand %q (expected path|schema|validate|effective|reload|bot-key)", sub)
	}
}

func printConfigCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: dodo config <command> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  path       Show resolved global, project, and Bot secret file paths")
	fmt.Fprintln(w, "  schema     Print or write JSON Schema (Draft 2020-12) for editor autocomplete")
	fmt.Fprintln(w, "  validate   Parse and validate layered global + project config")
	fmt.Fprintln(w, "  effective  Show merged effective config (redacted secrets) and layer sources")
	fmt.Fprintln(w, "  reload     Notify running daemons to reload config from disk")
	fmt.Fprintln(w, "  bot-key    Manage the Dodo Operator Bot API key (set|status|delete)")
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
	secPath := config.BotSecretPath(cfgPath)
	schemaPath := config.DefaultSchemaPath(cfgPath)
	if *asJSON {
		out := map[string]string{
			"global":    cfgPath,
			"project":   projPath,
			"botSecret": secPath,
			"schema":    schemaPath,
		}
		b, _ := config.MarshalJSONClean(out)
		fmt.Fprintln(env.Stdout, string(b))
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "Global:     %s\n", cfgPath)
	if projPath != "" {
		fmt.Fprintf(env.Stdout, "Project:    %s\n", projPath)
	} else {
		fmt.Fprintf(env.Stdout, "Project:    (none in %s)\n", filepath.Join(wsRoot, ".dodo"))
	}
	fmt.Fprintf(env.Stdout, "Bot Secret: %s\n", secPath)
	fmt.Fprintf(env.Stdout, "Schema:     %s\n", schemaPath)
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
			"config":      cfg.RedactedForDisplay(),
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
	storedKey, _ := config.LoadBotAPIKey(cfg.FilePath)
	_, keySrc := config.ResolveBotAPIKey(cfg.Bot, storedKey)
	botDisplay := "(not configured)"
	if strings.TrimSpace(cfg.Bot.Model) != "" {
		botDisplay = fmt.Sprintf("%s / %s (key=%s)", cfg.Bot.EffectiveKind(), cfg.Bot.Model, fallbackStr(keySrc, "missing"))
	}
	fmt.Fprintf(env.Stdout, "Bot:     %s [%s]\n", botDisplay, sourceLabel(cfg.Sources, "bot.model"))
	if len(cfg.LoadWarnings) > 0 {
		fmt.Fprintln(env.Stdout, "\nWarnings:")
		for _, w := range cfg.LoadWarnings {
			fmt.Fprintf(env.Stdout, "  ! %s\n", w)
		}
	}
	return 0, nil
}

func configCmdBotKey(args []string, env configCLIEnv) (int, error) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(env.Stdout, "Usage: dodo config bot-key <set|status|delete> [--config <path>] [--json]")
		return 0, nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]

	fs := flag.NewFlagSet("config bot-key "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "global config file")
	asJSON := fs.Bool("json", false, "output JSON")
	posArgs, err := parseInterspersedFlags(fs, rest)
	if err != nil {
		return 1, err
	}
	cfgPath, wsRoot := resolveConfigCLIFiles(*cfgFlag, "", env.CWD)

	switch sub {
	case "status":
		cfg, _ := config.LoadWithOptions(config.LoadOptions{GlobalPath: cfgPath, WorkspaceRoot: wsRoot})
		stored, loadErr := config.LoadBotAPIKey(cfgPath)
		resolved, src := config.ResolveBotAPIKey(cfg.Bot, stored)
		secPath, permOK := config.CheckBotSecretPermissions(cfgPath)
		if *asJSON {
			payload := map[string]any{
				"configured":     strings.TrimSpace(resolved) != "" || src == "local" || src == "headers",
				"hasKey":         strings.TrimSpace(resolved) != "" || src == "headers",
				"source":         src,
				"secretPath":     secPath,
				"permissionsOk":  permOK,
				"kind":           cfg.Bot.EffectiveKind(),
				"model":          cfg.Bot.Model,
				"apiKeyEnv":      cfg.Bot.APIKeyEnv,
				"defaultEnvHint": config.DefaultBotAPIKeyEnv(cfg.Bot.EffectiveKind()),
			}
			if loadErr != nil {
				payload["error"] = loadErr.Error()
			}
			b, _ := config.MarshalJSONClean(payload)
			fmt.Fprintln(env.Stdout, string(b))
			return 0, nil
		}
		fmt.Fprintf(env.Stdout, "Secret File: %s (modeOk=%v)\n", secPath, permOK)
		fmt.Fprintf(env.Stdout, "Key Source:  %s\n", fallbackStr(src, "missing"))
		fmt.Fprintf(env.Stdout, "Bot Model:   %s (%s)\n", fallbackStr(cfg.Bot.Model, "(unset)"), cfg.Bot.EffectiveKind())
		if loadErr != nil {
			fmt.Fprintf(env.Stdout, "Warning:     %v\n", loadErr)
		}
		return 0, nil

	case "set":
		var key string
		if len(posArgs) > 0 {
			key = strings.TrimSpace(posArgs[0])
		} else if f, ok := env.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			fmt.Fprint(env.Stderr, "Enter Dodo Bot API key: ")
			rawKey, rErr := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(env.Stderr)
			if rErr != nil {
				return 1, rErr
			}
			key = strings.TrimSpace(string(rawKey))
		} else {
			reader := bufio.NewReader(env.Stdin)
			line, rErr := reader.ReadString('\n')
			if rErr != nil && rErr != io.EOF {
				return 1, rErr
			}
			key = strings.TrimSpace(line)
		}
		if key == "" {
			return 1, fmt.Errorf("API key is required (pass as argument or pipe via stdin)")
		}
		if err := config.SaveBotAPIKey(cfgPath, key); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		if *asJSON {
			b, _ := config.MarshalJSONClean(map[string]any{
				"ok":         true,
				"secretPath": config.BotSecretPath(cfgPath),
			})
			fmt.Fprintln(env.Stdout, string(b))
			return 0, nil
		}
		fmt.Fprintf(env.Stdout, "Saved Dodo Bot API key to %s (0600)\n", config.BotSecretPath(cfgPath))
		return 0, nil

	case "delete", "rm", "clear":
		if err := config.DeleteBotAPIKey(cfgPath); err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		env.client().NotifyConfigChanged(ctx, cfgPath, "")
		if *asJSON {
			b, _ := config.MarshalJSONClean(map[string]any{"ok": true})
			fmt.Fprintln(env.Stdout, string(b))
			return 0, nil
		}
		fmt.Fprintf(env.Stdout, "Deleted Dodo Bot API key from %s\n", config.BotSecretPath(cfgPath))
		return 0, nil

	default:
		return 1, fmt.Errorf("unknown bot-key action %q (expected set|status|delete)", sub)
	}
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
