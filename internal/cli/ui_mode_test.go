package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestResolveUIVersionPrecedenceAndValidation(t *testing.T) {
	t.Parallel()

	envWith := func(val string) func(string) string {
		return func(k string) string {
			if k == "DODO_UI" {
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
		{name: "unset_defaults_v2", want: UIVersionV2},
		{name: "env_v2", envVal: "v2", want: UIVersionV2},
		{name: "env_v1_rejected_retired", envVal: "  V1 ", wantErr: "retired"},
		{name: "flag_v2", flagVal: "v2", flagSet: true, want: UIVersionV2},
		{name: "flag_v1_rejected_retired", flagVal: "v1", flagSet: true, envVal: "v2", wantErr: "retired"},
		{name: "flag_empty_overrides_env_to_default_v2", flagVal: "", flagSet: true, envVal: "v1", want: UIVersionV2},
		{name: "invalid_flag", flagVal: "v3", flagSet: true, wantErr: "--ui"},
		{name: "invalid_env", envVal: "next", wantErr: "DODO_UI"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveUIVersion(tc.flagVal, tc.flagSet, envWith(tc.envVal))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ResolveUIVersion(%q, %v, %q) = (%q, %v), want error containing %q",
						tc.flagVal, tc.flagSet, tc.envVal, got, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ResolveUIVersion(%q, %v, %q) = (%q, %v), want (%q, nil)",
					tc.flagVal, tc.flagSet, tc.envVal, got, err, tc.want)
			}
		})
	}
}

func TestUIVersionRoutingLocalRemoteStandaloneAndMuxAttach(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon attach not supported on this platform")
	}

	runCLI := func(envMap map[string]string, args ...string) (int, error, AttachLocalRequest, AttachRemoteRequest, AttachMuxRequest, bool, bool) {
		var (
			gotLocal              AttachLocalRequest
			gotRemote             AttachRemoteRequest
			gotMux                AttachMuxRequest
			ranStandaloneV2       bool
			standaloneV2NoSession bool
			stdout                bytes.Buffer
			stderr                bytes.Buffer
		)
		isolatedCfg := filepath.Join(t.TempDir(), "nonexistent-config.json")
		fc := &fakeDaemonClient{
			daemons: []daemon.Info{{
				ID:         "d-ui",
				Root:       "/repo/project",
				SocketPath: "/tmp/d-ui.sock",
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
				RunStandaloneV2: func(_ config.Config, _ string, _ string, noSession bool) error {
					ranStandaloneV2 = true
					standaloneV2NoSession = noSession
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
		code, err := app.Run(args)
		return code, err, gotLocal, gotRemote, gotMux, ranStandaloneV2, standaloneV2NoSession
	}

	t.Run("default_routes_ui_v2_everywhere", func(t *testing.T) {
		code, err, local, _, _, _, _ := runCLI(nil, "/repo/project")
		if code != 0 || err != nil || local.UIVersion != UIVersionV2 {
			t.Fatalf("local default = (%d, %v, %+v)", code, err, local)
		}
		code, err, _, remote, _, _, _ := runCLI(nil, "--remote", "dev@example.com", "/srv/repo")
		if code != 0 || err != nil || remote.UIVersion != UIVersionV2 || remote.Host != "example.com" {
			t.Fatalf("remote default = (%d, %v, %+v)", code, err, remote)
		}
		code, err, _, _, muxReq, _, _ := runCLI(nil, "mux", "attach", "--socket", "/tmp/d-ui.sock")
		if code != 0 || err != nil || muxReq.UIVersion != UIVersionV2 {
			t.Fatalf("mux attach default = (%d, %v, %+v)", code, err, muxReq)
		}
		code, err, _, _, _, s2, noSess := runCLI(nil, "--standalone", "--no-session", "/repo/project")
		if code != 0 || err != nil || !s2 || !noSess {
			t.Fatalf("--standalone default = (%d, %v, s2=%v noSess=%v)", code, err, s2, noSess)
		}
	})

	t.Run("flag_and_env_ui_v1_rejected_as_retired", func(t *testing.T) {
		code, err, _, _, _, _, _ := runCLI(nil, "--ui=v1", "/repo/project")
		if code != 2 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("local --ui=v1 = (%d, %v), want exit 2 retired", code, err)
		}
		code, err, _, _, _, _, _ = runCLI(map[string]string{"DODO_UI": "v1"}, "/repo/project")
		if code != 2 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("local DODO_UI=v1 = (%d, %v), want exit 2 retired", code, err)
		}
		code, err, _, _, _, _, _ = runCLI(map[string]string{"DODO_UI": "v1"}, "--remote", "dev@example.com", "/srv/repo")
		if code != 2 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("remote DODO_UI=v1 = (%d, %v), want exit 2 retired", code, err)
		}
		code, err, _, _, _, _, _ = runCLI(nil, "mux", "attach", "--ui=v1", "--socket", "/tmp/d-ui.sock")
		if code != 2 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("mux attach --ui=v1 = (%d, %v), want exit 2 retired", code, err)
		}
	})

	t.Run("flag_and_env_ui_v2", func(t *testing.T) {
		code, err, local, _, _, _, _ := runCLI(nil, "--ui=v2", "/repo/project")
		if code != 0 || err != nil || local.UIVersion != UIVersionV2 {
			t.Fatalf("local --ui=v2 = (%d, %v, %+v)", code, err, local)
		}
		code, err, local, _, _, _, _ = runCLI(map[string]string{"DODO_UI": "v2"}, "/repo/project")
		if code != 0 || err != nil || local.UIVersion != UIVersionV2 {
			t.Fatalf("local DODO_UI=v2 = (%d, %v, %+v)", code, err, local)
		}
		code, err, _, remote, _, _, _ := runCLI(nil, "--ui=v2", "--remote", "dev@example.com", "/srv/repo")
		if code != 0 || err != nil || remote.UIVersion != UIVersionV2 || remote.Host != "example.com" {
			t.Fatalf("remote --ui=v2 = (%d, %v, %+v)", code, err, remote)
		}
		code, err, _, _, _, s2, noSess := runCLI(nil, "--standalone", "--ui=v2", "--no-session", "/repo/project")
		if code != 0 || err != nil || !s2 || !noSess {
			t.Fatalf("--standalone --ui=v2 --no-session = (%d, %v, s2=%v noSess=%v)", code, err, s2, noSess)
		}
		code, err, _, _, muxReq, _, _ := runCLI(nil, "mux", "attach", "--ui=v2", "--socket", "/tmp/d-ui.sock")
		if code != 0 || err != nil || muxReq.UIVersion != UIVersionV2 {
			t.Fatalf("mux attach --ui=v2 = (%d, %v, %+v)", code, err, muxReq)
		}
	})

	t.Run("invalid_ui_returns_exit_2", func(t *testing.T) {
		code, err, _, _, _, _, _ := runCLI(nil, "--ui=v99", "/repo/project")
		if code != 2 || err == nil || !strings.Contains(err.Error(), "--ui") {
			t.Fatalf("invalid --ui = (%d, %v), want exit 2", code, err)
		}
		code, err, _, _, _, _, _ = runCLI(map[string]string{"DODO_UI": "bad"}, "/repo/project")
		if code != 2 || err == nil || !strings.Contains(err.Error(), "DODO_UI") {
			t.Fatalf("invalid DODO_UI = (%d, %v), want exit 2", code, err)
		}
	})
}

func TestMuxStartAndBridgeAutoStartSpawnDaemonNoTUI(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	root := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")

	containsArg := func(args []string, want string) bool {
		for _, a := range args {
			if a == want {
				return true
			}
		}
		return false
	}

	lastSpawnArgs := func(rec *recordingDaemonClient) []string {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		for i := len(rec.calls) - 1; i >= 0; i-- {
			if rec.calls[i].Op == "spawn" {
				return rec.calls[i].SpawnArgs
			}
		}
		return nil
	}

	t.Run("mux_start_always_includes_daemon_no_tui", func(t *testing.T) {
		rec := &recordingDaemonClient{}
		var stdout, stderr bytes.Buffer
		app := New(Options{
			Client: rec,
			Env: MuxCLIEnv{
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(string) string { return "" },
				Getwd:  func() (string, error) { return root, nil },
			},
		})
		code, err := app.Run([]string{"mux", "start", "--config", cfgPath, root})
		if code != 0 || err != nil {
			t.Fatalf("mux start = (%d, %v), stderr=%q", code, err, stderr.String())
		}
		args := lastSpawnArgs(rec)
		if !containsArg(args, "--daemon-no-tui") {
			t.Fatalf("mux start must spawn with --daemon-no-tui, got %v", args)
		}
	})

	t.Run("mux_start_ui_v1_rejected", func(t *testing.T) {
		rec := &recordingDaemonClient{}
		var stdout, stderr bytes.Buffer
		app := New(Options{
			Client: rec,
			Env: MuxCLIEnv{
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(string) string { return "" },
				Getwd:  func() (string, error) { return root, nil },
			},
		})
		code, err := app.Run([]string{"mux", "start", "--ui=v1", "--config", cfgPath, root})
		if code != 2 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("mux start --ui=v1 = (%d, %v), want exit 2 retired", code, err)
		}
	})

	t.Run("bridge_auto_start_includes_daemon_no_tui", func(t *testing.T) {
		rec := &recordingDaemonClient{}
		var stdout, stderr bytes.Buffer
		app := New(Options{
			Client: rec,
			Env: MuxCLIEnv{
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(string) string { return "" },
				Getwd:  func() (string, error) { return root, nil },
			},
		})
		_, _ = app.Run([]string{"daemon", "bridge", "--auto-start", "--config", cfgPath, "--dir", root})
		args := lastSpawnArgs(rec)
		if !containsArg(args, "--daemon-no-tui") {
			t.Fatalf("bridge --auto-start must spawn with --daemon-no-tui, got %v", args)
		}
	})
}
