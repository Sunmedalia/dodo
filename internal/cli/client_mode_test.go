package cli

import (
	"bytes"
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
				Getenv: func(k string) string { return envMap[k] },
				Getwd:  func() (string, error) { return "/repo/project", nil },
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
