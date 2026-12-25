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
		{name: "unset_defaults_empty", want: ""},
		{name: "env_v2", envVal: "v2", want: UIVersionV2},
		{name: "env_v1_case_trimmed", envVal: "  V1 ", want: UIVersionV1},
		{name: "flag_v2", flagVal: "v2", flagSet: true, want: UIVersionV2},
		{name: "flag_overrides_env", flagVal: "v1", flagSet: true, envVal: "v2", want: UIVersionV1},
		{name: "flag_empty_overrides_env", flagVal: "", flagSet: true, envVal: "v2", want: ""},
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
			gotLocal        AttachLocalRequest
			gotRemote       AttachRemoteRequest
			gotMux          AttachMuxRequest
			ranStandalone   bool
			ranStandaloneV2 bool
			stdout          bytes.Buffer
			stderr          bytes.Buffer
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
				RunStandalone: func(config.Config, string, string) error {
					ranStandalone = true
					return nil
				},
				RunStandaloneV2: func(config.Config, string, string) error {
					ranStandaloneV2 = true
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
		return code, err, gotLocal, gotRemote, gotMux, ranStandalone, ranStandaloneV2
	}

	t.Run("flag_ui_v2_local", func(t *testing.T) {
		code, err, local, _, _, _, _ := runCLI(nil, "--ui=v2", "/repo/project")
		if code != 0 || err != nil || local.UIVersion != UIVersionV2 {
			t.Fatalf("local --ui=v2 = (%d, %v, %+v)", code, err, local)
		}
	})

	t.Run("env_dodo_ui_v2_local", func(t *testing.T) {
		code, err, local, _, _, _, _ := runCLI(map[string]string{"DODO_UI": "v2"}, "/repo/project")
		if code != 0 || err != nil || local.UIVersion != UIVersionV2 {
			t.Fatalf("local DODO_UI=v2 = (%d, %v, %+v)", code, err, local)
		}
	})

	t.Run("flag_ui_v2_remote", func(t *testing.T) {
		code, err, _, remote, _, _, _ := runCLI(nil, "--ui=v2", "--remote", "dev@example.com", "/srv/repo")
		if code != 0 || err != nil || remote.UIVersion != UIVersionV2 || remote.Host != "example.com" {
			t.Fatalf("remote --ui=v2 = (%d, %v, %+v)", code, err, remote)
		}
	})

	t.Run("standalone_ui_v2_calls_RunStandaloneV2", func(t *testing.T) {
		code, err, _, _, _, s1, s2 := runCLI(nil, "--standalone", "--ui=v2", "/repo/project")
		if code != 0 || err != nil || s1 || !s2 {
			t.Fatalf("--standalone --ui=v2 = (%d, %v, s1=%v s2=%v)", code, err, s1, s2)
		}
	})

	t.Run("standalone_legacy_calls_RunStandalone", func(t *testing.T) {
		code, err, _, _, _, s1, s2 := runCLI(nil, "--standalone", "/repo/project")
		if code != 0 || err != nil || !s1 || s2 {
			t.Fatalf("--standalone legacy = (%d, %v, s1=%v s2=%v)", code, err, s1, s2)
		}
	})

	t.Run("mux_attach_ui_v2", func(t *testing.T) {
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
