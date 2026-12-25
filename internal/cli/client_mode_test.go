package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestResolveClientModeParsingAndPrecedence(t *testing.T) {
	t.Parallel()

	envWith := func(val string) func(string) string {
		return func(k string) string {
			if k == "DODO_CLIENT_MODE" {
				return val
			}
			return ""
		}
	}

	cases := []struct {
		name    string
		flagVal string
		flagSet bool
		envVal  string
		want    string
		wantErr string
	}{
		{name: "default_legacy", flagSet: false, envVal: "", want: ClientModeLegacy},
		{name: "env_structured", flagSet: false, envVal: "structured", want: ClientModeStructured},
		{name: "env_legacy", flagSet: false, envVal: "legacy", want: ClientModeLegacy},
		{name: "env_case_and_space", flagSet: false, envVal: "  STRUCTURED  ", want: ClientModeStructured},
		{name: "flag_structured", flagVal: "structured", flagSet: true, envVal: "", want: ClientModeStructured},
		{name: "flag_overrides_env_to_legacy", flagVal: "legacy", flagSet: true, envVal: "structured", want: ClientModeLegacy},
		{name: "flag_overrides_env_to_structured", flagVal: "structured", flagSet: true, envVal: "legacy", want: ClientModeStructured},
		{name: "invalid_flag", flagVal: "bogus", flagSet: true, envVal: "", wantErr: "--client-mode"},
		{name: "explicit_empty_flag", flagVal: "", flagSet: true, envVal: "structured", wantErr: "--client-mode"},
		{name: "invalid_env", flagSet: false, envVal: "experimental", wantErr: "DODO_CLIENT_MODE"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveClientMode(tc.flagVal, tc.flagSet, envWith(tc.envVal))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ResolveClientMode(%q, %v, %q) = (%q, %v), want error containing %q",
						tc.flagVal, tc.flagSet, tc.envVal, got, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ResolveClientMode(%q, %v, %q) = (%q, %v), want (%q, nil)",
					tc.flagVal, tc.flagSet, tc.envVal, got, err, tc.want)
			}
		})
	}
}

func TestResolveClientModeWithConfigPrecedence(t *testing.T) {
	t.Parallel()

	envWith := func(val string) func(string) string {
		return func(k string) string {
			if k == "DODO_CLIENT_MODE" {
				return val
			}
			return ""
		}
	}

	cases := []struct {
		name      string
		flagVal   string
		flagSet   bool
		envVal    string
		configVal string
		want      string
		wantErr   string
	}{
		{name: "all_unset_defaults_legacy", want: ClientModeLegacy},
		{name: "config_structured", configVal: "structured", want: ClientModeStructured},
		{name: "config_legacy", configVal: "legacy", want: ClientModeLegacy},
		{name: "config_case_and_space", configVal: "  STRUCTURED  ", want: ClientModeStructured},
		{name: "env_overrides_config_to_legacy", envVal: "legacy", configVal: "structured", want: ClientModeLegacy},
		{name: "env_overrides_config_to_structured", envVal: "structured", configVal: "legacy", want: ClientModeStructured},
		{name: "flag_overrides_env_and_config", flagVal: "legacy", flagSet: true, envVal: "structured", configVal: "structured", want: ClientModeLegacy},
		{name: "flag_overrides_invalid_config_and_env", flagVal: "structured", flagSet: true, envVal: "bad", configVal: "worse", want: ClientModeStructured},
		{name: "env_overrides_invalid_config", envVal: "legacy", configVal: "worse", want: ClientModeLegacy},
		{name: "invalid_config_error", configVal: "hybrid", wantErr: "config clientMode"},
		{name: "invalid_env_beats_valid_config", envVal: "badenv", configVal: "structured", wantErr: "DODO_CLIENT_MODE"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveClientModeWithConfig(tc.flagVal, tc.flagSet, envWith(tc.envVal), tc.configVal)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ResolveClientModeWithConfig(%q, %v, %q, %q) = (%q, %v), want error containing %q",
						tc.flagVal, tc.flagSet, tc.envVal, tc.configVal, got, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ResolveClientModeWithConfig(%q, %v, %q, %q) = (%q, %v), want (%q, nil)",
					tc.flagVal, tc.flagSet, tc.envVal, tc.configVal, got, err, tc.want)
			}
		})
	}
}

func TestRootClientModeFlagAndEnvRouting(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon attach not supported on this platform")
	}

	newApp := func(envMap map[string]string) (*App, *AttachLocalRequest, *AttachRemoteRequest, *bool, *bytes.Buffer, *bytes.Buffer) {
		var (
			gotLocal      AttachLocalRequest
			gotRemote     AttachRemoteRequest
			ranStandalone bool
			stdout        bytes.Buffer
			stderr        bytes.Buffer
		)
		isolatedCfg := filepath.Join(t.TempDir(), "nonexistent-config.json")
		app := New(Options{
			Build: BuildInfo{Version: "0.2.0", BuildID: "test"},
			Hooks: RuntimeHooks{
				AttachLocal: func(req AttachLocalRequest) (int, error) {
					gotLocal = req
					return 0, nil
				},
				AttachRemote: func(req AttachRemoteRequest) (int, error) {
					gotRemote = req
					return 0, nil
				},
				RunStandalone: func(config.Config, string, string) error {
					ranStandalone = true
					return nil
				},
				RunDaemonServer: func(DaemonServeOptions) error {
					return nil
				},
			},
			Env: MuxCLIEnv{
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(k string) string {
					if v, ok := envMap[k]; ok {
						return v
					}
					if k == "DODO_CONFIG" {
						return isolatedCfg
					}
					return ""
				},
				Getwd: func() (string, error) { return "/repo/project", nil },
			},
		})
		return app, &gotLocal, &gotRemote, &ranStandalone, &stdout, &stderr
	}

	t.Run("default_routes_legacy", func(t *testing.T) {
		t.Parallel()
		app, gotLocal, _, _, _, _ := newApp(nil)
		code, err := app.Run([]string{"/repo/project"})
		if code != 0 || err != nil {
			t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
		}
		if gotLocal.ClientMode != ClientModeLegacy || gotLocal.TargetArg != "/repo/project" {
			t.Fatalf("unexpected AttachLocal request: %+v", *gotLocal)
		}
	})

	t.Run("flag_structured_routes_and_forwards_args", func(t *testing.T) {
		t.Parallel()
		app, gotLocal, _, _, _, _ := newApp(nil)
		code, err := app.Run([]string{"--client-mode=structured", "--no-session", "--resume", "sess-42", "/repo/app"})
		if code != 0 || err != nil {
			t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
		}
		if gotLocal.ClientMode != ClientModeStructured || !gotLocal.NoSession || gotLocal.ResumeID != "sess-42" || gotLocal.TargetArg != "/repo/app" {
			t.Fatalf("unexpected AttachLocal request: %+v", *gotLocal)
		}
	})

	t.Run("env_fallback_structured", func(t *testing.T) {
		t.Parallel()
		app, gotLocal, _, _, _, _ := newApp(map[string]string{"DODO_CLIENT_MODE": "structured"})
		code, err := app.Run([]string{"/repo/envdir"})
		if code != 0 || err != nil {
			t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
		}
		if gotLocal.ClientMode != ClientModeStructured || gotLocal.TargetArg != "/repo/envdir" {
			t.Fatalf("unexpected AttachLocal request: %+v", *gotLocal)
		}
	})

	t.Run("flag_overrides_env", func(t *testing.T) {
		t.Parallel()
		app, gotLocal, _, _, _, _ := newApp(map[string]string{"DODO_CLIENT_MODE": "structured"})
		code, err := app.Run([]string{"--client-mode=legacy", "/repo/override"})
		if code != 0 || err != nil {
			t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
		}
		if gotLocal.ClientMode != ClientModeLegacy || gotLocal.TargetArg != "/repo/override" {
			t.Fatalf("unexpected AttachLocal request: %+v", *gotLocal)
		}
	})

	t.Run("remote_forwards_client_mode", func(t *testing.T) {
		t.Parallel()
		app, _, gotRemote, _, _, _ := newApp(nil)
		code, err := app.Run([]string{"--client-mode=structured", "--remote", "dev@example.com", "/srv/repo"})
		if code != 0 || err != nil {
			t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
		}
		if gotRemote.ClientMode != ClientModeStructured || gotRemote.Host != "example.com" || gotRemote.RemoteDir != "/srv/repo" || !strings.Contains(gotRemote.Endpoint, "dev@example.com") {
			t.Fatalf("unexpected AttachRemote request: %+v", *gotRemote)
		}
	})

	t.Run("invalid_flag_returns_exit_2", func(t *testing.T) {
		t.Parallel()
		app, gotLocal, _, _, _, _ := newApp(nil)
		code, err := app.Run([]string{"--client-mode=invalid", "/repo/x"})
		if code != 2 || err == nil || !strings.Contains(err.Error(), "invalid --client-mode") {
			t.Fatalf("Run invalid flag = (%d, %v), want exit 2 with clear error", code, err)
		}
		if gotLocal.ClientMode != "" {
			t.Fatalf("AttachLocal must not be called on invalid client-mode: %+v", *gotLocal)
		}
	})

	t.Run("invalid_env_returns_exit_2", func(t *testing.T) {
		t.Parallel()
		app, gotLocal, _, _, _, _ := newApp(map[string]string{"DODO_CLIENT_MODE": "badmode"})
		code, err := app.Run([]string{"/repo/x"})
		if code != 2 || err == nil || !strings.Contains(err.Error(), "DODO_CLIENT_MODE") {
			t.Fatalf("Run invalid env = (%d, %v), want exit 2 with clear error", code, err)
		}
		if gotLocal.ClientMode != "" {
			t.Fatalf("AttachLocal must not be called on invalid DODO_CLIENT_MODE: %+v", *gotLocal)
		}
	})

	t.Run("structured_with_no_daemon_returns_exit_2", func(t *testing.T) {
		t.Parallel()
		app, gotLocal, _, ranStandalone, _, _ := newApp(nil)
		code, err := app.Run([]string{"--client-mode=structured", "--no-daemon", "/repo/x"})
		if code != 2 || err == nil || !strings.Contains(err.Error(), "--no-daemon") {
			t.Fatalf("Run structured+no-daemon = (%d, %v), want exit 2", code, err)
		}
		if *ranStandalone || gotLocal.ClientMode != "" {
			t.Fatalf("neither standalone nor attach should run on conflicting flags")
		}
	})

	t.Run("version_and_help_and_daemon_serve", func(t *testing.T) {
		t.Parallel()
		app, _, _, _, stdout, stderr := newApp(map[string]string{"DODO_CLIENT_MODE": "badmode"})
		if code, err := app.Run([]string{"--version"}); code != 0 || err != nil || !strings.Contains(stdout.String(), "dodo 0.2.0") {
			t.Fatalf("--version with bad env = (%d, %v, %q)", code, err, stdout.String())
		}
		if code, err := app.Run([]string{"--daemon-serve"}); code != 0 || err != nil {
			t.Fatalf("--daemon-serve with bad env = (%d, %v)", code, err)
		}
		stderr.Reset()
		if code, err := app.Run([]string{"--help"}); code != 0 || err != nil || !strings.Contains(stderr.String(), "-client-mode") {
			t.Fatalf("--help missing -client-mode flag: code=%d err=%v stderr=%q", code, err, stderr.String())
		}
	})

	t.Run("non_interactive_commands_ignore_bad_env_but_validate_explicit_flag", func(t *testing.T) {
		t.Parallel()
		fc := &fakeDaemonClient{daemons: nil}
		var stdout, stderr bytes.Buffer
		app := New(Options{
			Client: fc,
			Env: MuxCLIEnv{
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(k string) string {
					if k == "DODO_CLIENT_MODE" {
						return "totally_invalid"
					}
					return ""
				},
				Getwd: func() (string, error) { return t.TempDir(), nil },
			},
		})
		// --list-daemons and --kill-all-daemons keep working despite invalid DODO_CLIENT_MODE env.
		if code, err := app.Run([]string{"--list-daemons"}); code != 0 || err != nil {
			t.Fatalf("--list-daemons with invalid DODO_CLIENT_MODE = (%d, %v)", code, err)
		}
		if code, err := app.Run([]string{"--kill-all-daemons"}); code != 0 || err != nil {
			t.Fatalf("--kill-all-daemons with invalid DODO_CLIENT_MODE = (%d, %v)", code, err)
		}
		// --doctor keeps working even with invalid DODO_CLIENT_MODE env and --no-daemon.
		if code, err := app.Run([]string{"--doctor", "--no-daemon"}); code != 0 || err != nil {
			t.Fatalf("--doctor --no-daemon with invalid DODO_CLIENT_MODE = (%d, %v)", code, err)
		}
		// Explicit --client-mode=invalid MUST still fail with exit code 2 even on non-interactive commands.
		if code, err := app.Run([]string{"--client-mode=invalid", "--list-daemons"}); code != 2 || err == nil || !strings.Contains(err.Error(), "--client-mode") {
			t.Fatalf("explicit invalid --client-mode on --list-daemons = (%d, %v), want exit 2", code, err)
		}
	})
}

func TestRootAndMuxAttachClientModeConfigPrecedence(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon attach not supported on this platform")
	}

	dir := t.TempDir()
	globalCfg := filepath.Join(dir, "config.jsonc")
	wsRoot := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalCfg, []byte(`{"clientMode": "structured"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	runCLI := func(envMap map[string]string, args ...string) (int, error, AttachLocalRequest, AttachRemoteRequest, AttachMuxRequest, bool) {
		var (
			gotLocal      AttachLocalRequest
			gotRemote     AttachRemoteRequest
			gotMux        AttachMuxRequest
			ranStandalone bool
			stdout        bytes.Buffer
			stderr        bytes.Buffer
		)
		fc := &fakeDaemonClient{
			daemons: []daemon.Info{{
				ID:         "d-cfg",
				Root:       daemon.CanonicalPath(wsRoot),
				SocketPath: "/tmp/d-cfg.sock",
			}},
		}
		app := New(Options{
			Client: fc,
			Hooks: RuntimeHooks{
				AttachLocal: func(req AttachLocalRequest) (int, error) {
					gotLocal = req
					return 0, nil
				},
				AttachRemote: func(req AttachRemoteRequest) (int, error) {
					gotRemote = req
					return 0, nil
				},
				AttachMux: func(req AttachMuxRequest) (int, error) {
					gotMux = req
					return 0, nil
				},
				RunStandalone: func(config.Config, string, string) error {
					ranStandalone = true
					return nil
				},
			},
			Env: MuxCLIEnv{
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(k string) string { return envMap[k] },
				Getwd:  func() (string, error) { return wsRoot, nil },
			},
		})
		code, err := app.Run(args)
		return code, err, gotLocal, gotRemote, gotMux, ranStandalone
	}

	t.Run("global_config_structured_routes_local_and_remote", func(t *testing.T) {
		code, err, local, _, _, _ := runCLI(nil, "--config", globalCfg, wsRoot)
		if code != 0 || err != nil || local.ClientMode != ClientModeStructured {
			t.Fatalf("local config structured = (%d, %v, %+v)", code, err, local)
		}
		code, err, _, remote, _, _ := runCLI(nil, "--config", globalCfg, "--remote", "dev@example.com", "/srv/app")
		if code != 0 || err != nil || remote.ClientMode != ClientModeStructured {
			t.Fatalf("remote config structured = (%d, %v, %+v)", code, err, remote)
		}
	})

	t.Run("env_overrides_config_and_flag_overrides_env", func(t *testing.T) {
		code, err, local, _, _, _ := runCLI(map[string]string{"DODO_CLIENT_MODE": "legacy"}, "--config", globalCfg, wsRoot)
		if code != 0 || err != nil || local.ClientMode != ClientModeLegacy {
			t.Fatalf("env legacy override = (%d, %v, %+v)", code, err, local)
		}
		code, err, local, _, _, _ = runCLI(map[string]string{"DODO_CLIENT_MODE": "legacy"}, "--config", globalCfg, "--client-mode=structured", wsRoot)
		if code != 0 || err != nil || local.ClientMode != ClientModeStructured {
			t.Fatalf("flag structured override = (%d, %v, %+v)", code, err, local)
		}
	})

	t.Run("project_config_overrides_global_config", func(t *testing.T) {
		projDir := filepath.Join(t.TempDir(), "proj")
		if err := os.MkdirAll(filepath.Join(projDir, ".dodo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projDir, ".dodo", "config.jsonc"), []byte(`{"clientMode": "legacy"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		code, err, local, _, _, _ := runCLI(nil, "--config", globalCfg, projDir)
		if code != 0 || err != nil || local.ClientMode != ClientModeLegacy {
			t.Fatalf("project legacy override = (%d, %v, %+v)", code, err, local)
		}
	})

	t.Run("no_daemon_conflicts_with_config_structured_unless_overridden_legacy", func(t *testing.T) {
		code, err, _, _, _, standalone := runCLI(nil, "--config", globalCfg, "--no-daemon", wsRoot)
		if code != 2 || err == nil || !strings.Contains(err.Error(), "--no-daemon") || standalone {
			t.Fatalf("config structured + --no-daemon = (%d, %v, standalone=%v), want exit 2", code, err, standalone)
		}
		code, err, _, _, _, standalone = runCLI(nil, "--config", globalCfg, "--no-daemon", "--client-mode=legacy", wsRoot)
		if code != 0 || err != nil || !standalone {
			t.Fatalf("config structured + --no-daemon + --client-mode=legacy = (%d, %v, standalone=%v), want standalone", code, err, standalone)
		}
	})

	t.Run("invalid_config_clientMode_returns_exit_2_while_unrelated_syntax_error_allows_attach", func(t *testing.T) {
		badModeCfg := filepath.Join(t.TempDir(), "badmode.json")
		if err := os.WriteFile(badModeCfg, []byte(`{"clientMode": "quantum"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		code, err, local, _, _, _ := runCLI(nil, "--config", badModeCfg, wsRoot)
		if code != 2 || err == nil || !strings.Contains(err.Error(), "clientMode") || local.ClientMode != "" {
			t.Fatalf("invalid config clientMode = (%d, %v, %+v), want exit 2", code, err, local)
		}

		brokenJSONCfg := filepath.Join(t.TempDir(), "broken.json")
		if err := os.WriteFile(brokenJSONCfg, []byte(`{"theme": {`), 0o600); err != nil {
			t.Fatal(err)
		}
		code, err, local, _, _, _ = runCLI(nil, "--config", brokenJSONCfg, wsRoot)
		if code != 0 || err != nil || local.ClientMode != ClientModeLegacy {
			t.Fatalf("transient syntax error should not block attach: (%d, %v, %+v)", code, err, local)
		}
	})

	t.Run("mux_attach_honors_config_env_and_flags", func(t *testing.T) {
		code, err, _, _, muxReq, _ := runCLI(nil, "mux", "attach", "--config", globalCfg, "--socket", "/tmp/d-cfg.sock", wsRoot)
		if code != 0 || err != nil || !muxReq.Structured {
			t.Fatalf("mux attach config structured = (%d, %v, %+v)", code, err, muxReq)
		}
		code, err, _, _, muxReq, _ = runCLI(map[string]string{"DODO_CLIENT_MODE": "legacy"}, "mux", "attach", "--config", globalCfg, "--socket", "/tmp/d-cfg.sock", wsRoot)
		if code != 0 || err != nil || muxReq.Structured {
			t.Fatalf("mux attach env legacy = (%d, %v, %+v)", code, err, muxReq)
		}
		code, err, _, _, muxReq, _ = runCLI(map[string]string{"DODO_CLIENT_MODE": "legacy"}, "mux", "attach", "--config", globalCfg, "--socket", "/tmp/d-cfg.sock", "--structured", wsRoot)
		if code != 0 || err != nil || !muxReq.Structured {
			t.Fatalf("mux attach --structured override = (%d, %v, %+v)", code, err, muxReq)
		}
		code, err, _, _, _, _ = runCLI(nil, "mux", "attach", "--structured", "--client-mode=legacy", "--socket", "/tmp/d-cfg.sock", wsRoot)
		if code != 2 || err == nil || !strings.Contains(err.Error(), "--structured") {
			t.Fatalf("mux attach conflicting flags = (%d, %v), want exit 2", code, err)
		}
	})
}

type recordingRegistry struct {
	fakeDaemonClient
	project      daemon.Project
	projectFound bool
	spawnCalls   int
	lastExe      string
	lastArgs     []string
}

func (r *recordingRegistry) ProjectForRoot(string, string) (daemon.Project, bool, error) {
	return r.project, r.projectFound, nil
}

func (r *recordingRegistry) SpawnAndWait(exe string, args []string, _ time.Duration) error {
	r.spawnCalls++
	r.lastExe = exe
	r.lastArgs = append([]string(nil), args...)
	return nil
}

func TestProjectSocketWithOptionsNoTUIAndReuse(t *testing.T) {
	t.Parallel()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	targetDir := t.TempDir()

	t.Run("no_tui_spawns_headless_daemon_no_tui_flag", func(t *testing.T) {
		t.Parallel()
		reg := &recordingRegistry{}
		sock, existing, _, err := projectSocketWithRegistry(reg, cfgPath, targetDir, ProjectSocketOptions{
			NoSession: true,
			ResumeID:  "sess-7",
			NoTUI:     true,
			Build:     BuildInfo{Version: "0.2.0", BuildID: "b1"},
		})
		if err != nil {
			t.Fatalf("projectSocketWithRegistry: %v", err)
		}
		if existing {
			t.Fatal("expected existing=false when spawning fresh daemon")
		}
		if sock == "" || reg.spawnCalls != 1 {
			t.Fatalf("expected 1 spawn and non-empty sock, got calls=%d sock=%q", reg.spawnCalls, sock)
		}
		if !slices.Contains(reg.lastArgs, "--daemon-serve") || !slices.Contains(reg.lastArgs, "--daemon-no-tui") {
			t.Fatalf("expected --daemon-serve and --daemon-no-tui in spawn args, got %v", reg.lastArgs)
		}
		if !slices.Contains(reg.lastArgs, "--no-session") || !slices.Contains(reg.lastArgs, "--resume") || !slices.Contains(reg.lastArgs, "sess-7") {
			t.Fatalf("expected --no-session and --resume sess-7 in spawn args, got %v", reg.lastArgs)
		}
	})

	t.Run("legacy_default_omits_daemon_no_tui_flag", func(t *testing.T) {
		t.Parallel()
		reg := &recordingRegistry{}
		_, existing, _, err := projectSocketWithRegistry(reg, cfgPath, targetDir, ProjectSocketOptions{
			NoTUI: false,
			Build: BuildInfo{Version: "0.2.0", BuildID: "b1"},
		})
		if err != nil {
			t.Fatalf("projectSocketWithRegistry: %v", err)
		}
		if existing || reg.spawnCalls != 1 {
			t.Fatalf("expected fresh spawn, got existing=%v calls=%d", existing, reg.spawnCalls)
		}
		if slices.Contains(reg.lastArgs, "--daemon-no-tui") {
			t.Fatalf("did not expect --daemon-no-tui when NoTUI=false, got %v", reg.lastArgs)
		}
	})

	t.Run("reuses_existing_matching_daemon_even_when_no_tui_set", func(t *testing.T) {
		t.Parallel()
		canonTarget := daemon.CanonicalPath(targetDir)
		reg := &recordingRegistry{
			fakeDaemonClient: fakeDaemonClient{
				daemons: []daemon.Info{{
					ID:         "existing-1",
					Root:       canonTarget,
					SocketPath: "/tmp/existing-1.sock",
					Version:    "0.2.0",
					BuildID:    "b1",
				}},
			},
		}
		sock, existing, _, err := projectSocketWithRegistry(reg, cfgPath, targetDir, ProjectSocketOptions{
			NoTUI: true,
			Build: BuildInfo{Version: "0.2.0", BuildID: "b1"},
		})
		if err != nil {
			t.Fatalf("projectSocketWithRegistry reuse: %v", err)
		}
		if !existing || sock != "/tmp/existing-1.sock" || reg.spawnCalls != 0 {
			t.Fatalf("expected reuse of existing daemon without spawn, got sock=%q existing=%v spawnCalls=%d", sock, existing, reg.spawnCalls)
		}
	})

	t.Run("exact_mode_reuses_running_project_or_spawns_no_tui", func(t *testing.T) {
		t.Parallel()
		canonTarget := daemon.CanonicalPath(targetDir)
		regReuse := &recordingRegistry{
			projectFound: true,
			project: daemon.Project{
				Root:   canonTarget,
				Socket: "/tmp/exact-running.sock",
				ID:     "p1",
				Status: daemon.WelcomeResponse{
					ID:              "p1",
					ProjectSwitch:   true,
					ProtocolVersion: daemon.ProtocolVersion,
				},
			},
		}
		sock, existing, _, err := projectSocketWithRegistry(regReuse, cfgPath, targetDir, ProjectSocketOptions{
			Exact: true,
			NoTUI: true,
		})
		if err != nil || !existing || sock != "/tmp/exact-running.sock" || regReuse.spawnCalls != 0 {
			t.Fatalf("exact reuse got sock=%q existing=%v calls=%d err=%v", sock, existing, regReuse.spawnCalls, err)
		}

		regSpawn := &recordingRegistry{}
		_, existing, _, err = projectSocketWithRegistry(regSpawn, cfgPath, targetDir, ProjectSocketOptions{
			Exact: true,
			NoTUI: true,
		})
		if err != nil || existing || regSpawn.spawnCalls != 1 || !slices.Contains(regSpawn.lastArgs, "--daemon-no-tui") {
			t.Fatalf("exact spawn got existing=%v calls=%d args=%v err=%v", existing, regSpawn.spawnCalls, regSpawn.lastArgs, err)
		}
	})
}
