package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentrt "dodo/internal/agent/runtime"
)

func writeMockScript(t *testing.T, dir, name string, steps []scriptStep) string {
	t.Helper()
	b, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDodoAgentStandaloneEmptyConfigCapabilitiesApprovalCancelAndResume(t *testing.T) {
	ws := t.TempDir()
	emptyCfgDir := filepath.Join(t.TempDir(), "empty-cfg")
	if err := os.MkdirAll(emptyCfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	scriptDir := t.TempDir()

	// 1. Capabilities check in empty config dir without workbench/daemon.
	capScript := writeMockScript(t, scriptDir, "cap.json", []scriptStep{{Text: "ok"}})
	var capOut, capErr bytes.Buffer
	code, err := run([]string{
		"--workspace", ws,
		"--config-dir", emptyCfgDir,
		"--mock-script", capScript,
		"--capabilities",
	}, nil, &capOut, &capErr)
	if err != nil || code != exitOK {
		t.Fatalf("capabilities failed: code=%d err=%v stderr=%s", code, err, capErr.String())
	}
	var caps agentrt.Capabilities
	if err := json.Unmarshal(capOut.Bytes(), &caps); err != nil {
		t.Fatalf("unmarshal capabilities: %v (raw=%s)", err, capOut.String())
	}
	if caps.Host.Inbox || caps.Host.Group || caps.Host.Orchestration {
		t.Fatalf("standalone dodo-agent must report workbench host flags false: %+v", caps.Host)
	}
	if len(caps.AvailableTools) == 0 {
		t.Fatal("expected built-in tools in capabilities")
	}

	// 2. Tool call + interactive approval via stdin (with empty config dir!).
	// Write a file using Write tool + run a read-only Read tool, AND run a shell command
	// requiring explicit approval when --approve-stdin is active.
	writeArgs, _ := json.Marshal(map[string]any{
		"file_path": "hello.txt",
		"content":   "hello from dodo-agent\n",
	})
	cmdArgs, _ := json.Marshal(map[string]any{
		"command": "echo ok > approved_marker.txt",
	})
	runScript := writeMockScript(t, scriptDir, "run.json", []scriptStep{
		{
			ToolCalls: []scriptToolCall{
				{ID: "tc-write", Name: "Write", Args: writeArgs},
				{ID: "tc-cmd", Name: "Bash", Args: cmdArgs},
			},
			StopReason: "tool_use",
		},
		{
			Text:       "All tools finished.",
			StopReason: "end_turn",
		},
	})

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	var runErrBuf bytes.Buffer

	doneCh := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		c, e := run([]string{
			"--workspace", ws,
			"--config-dir", emptyCfgDir,
			"--mock-script", runScript,
			"--mode", "auto",
			"--approve-stdin",
			"--json",
			"--prompt", "create file and run command",
		}, stdinR, stdoutW, &runErrBuf)
		_ = stdoutW.Close()
		doneCh <- struct {
			code int
			err  error
		}{c, e}
	}()

	var sessionID string
	sawPermission := false
	sc := bufio.NewScanner(stdoutR)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var ev agentrt.RuntimeEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.SessionID != "" {
			sessionID = ev.SessionID
		}
		if ev.Kind == agentrt.EventPermissionRequested && ev.Permission != nil {
			sawPermission = true
			// Approve with allow_always on run 1 (write asynchronously so unbuffered io.Pipe never deadlocks).
			go func(id string) {
				_, _ = io.WriteString(stdinW, "always "+id+"\n")
			}(ev.Permission.ID)
		}
	}
	_ = stdinW.Close()
	res := <-doneCh
	if res.err != nil || res.code != exitOK {
		t.Fatalf("dodo-agent run failed: code=%d err=%v stderr=%s", res.code, res.err, runErrBuf.String())
	}
	if sessionID == "" {
		t.Fatal("expected non-empty session ID")
	}
	if !sawPermission {
		t.Fatal("expected Bash command to request interactive permission")
	}
	data, err := os.ReadFile(filepath.Join(ws, "hello.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "hello from dodo-agent" {
		t.Fatalf("expected hello.txt written, got %q err=%v", string(data), err)
	}
	markerPath := filepath.Join(ws, "approved_marker.txt")
	if _, err := os.Stat(markerPath); err != nil {
		t.Fatalf("expected approved command marker file to exist: %v", err)
	}
	_ = os.Remove(markerPath)

	// 3. Resume the saved session -> command MUST re-verify permission (deny via stdin!).
	resumeScript := writeMockScript(t, scriptDir, "resume.json", []scriptStep{
		{
			ToolCalls: []scriptToolCall{
				{ID: "tc-cmd-2", Name: "Bash", Args: cmdArgs},
			},
			StopReason: "tool_use",
		},
		{
			Text:       "Handled denial on resume.",
			StopReason: "end_turn",
		},
	})
	stdinR2, stdinW2 := io.Pipe()
	stdoutR2, stdoutW2 := io.Pipe()
	var errBuf2 bytes.Buffer
	doneCh2 := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		c, e := run([]string{
			"--workspace", ws,
			"--config-dir", emptyCfgDir,
			"--resume", sessionID,
			"--mock-script", resumeScript,
			"--mode", "auto",
			"--approve-stdin",
			"--json",
			"--prompt", "try command again",
		}, stdinR2, stdoutW2, &errBuf2)
		_ = stdoutW2.Close()
		doneCh2 <- struct {
			code int
			err  error
		}{c, e}
	}()

	sawPermOnResume := false
	sc2 := bufio.NewScanner(stdoutR2)
	sc2.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc2.Scan() {
		var ev agentrt.RuntimeEvent
		if json.Unmarshal(sc2.Bytes(), &ev) != nil {
			continue
		}
		if ev.Kind == agentrt.EventPermissionRequested && ev.Permission != nil {
			sawPermOnResume = true
			go func(id string) {
				_, _ = io.WriteString(stdinW2, "deny "+id+"\n")
			}(ev.Permission.ID)
		}
	}
	_ = stdinW2.Close()
	res2 := <-doneCh2
	if res2.err != nil || (res2.code != exitOK && res2.code != exitIncomplete) {
		t.Fatalf("resume run failed unexpectedly: code=%d err=%v stderr=%s", res2.code, res2.err, errBuf2.String())
	}
	if !sawPermOnResume {
		t.Fatal("expected resumed session to re-verify permission instead of reusing prior allow_always")
	}
	if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
		t.Fatalf("denied command on resume must not create marker file (err=%v)", err)
	}

	// 4. Cancellation via stdin abort command yields exitIncomplete.
	cancelScript := writeMockScript(t, scriptDir, "cancel.json", []scriptStep{
		{WaitCancel: true},
	})
	stdinR3, stdinW3 := io.Pipe()
	var out3, err3 bytes.Buffer
	doneCh3 := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		c, e := run([]string{
			"--workspace", ws,
			"--config-dir", emptyCfgDir,
			"--mock-script", cancelScript,
			"--approve-stdin",
			"--json",
			"--prompt", "hang until cancelled",
		}, stdinR3, &out3, &err3)
		doneCh3 <- struct {
			code int
			err  error
		}{c, e}
	}()
	time.Sleep(40 * time.Millisecond)
	_, _ = io.WriteString(stdinW3, "cancel-turn\n")
	_ = stdinW3.Close()
	res3 := <-doneCh3
	if res3.code != exitIncomplete {
		t.Fatalf("expected exitIncomplete (%d) on cancel, got code=%d err=%v", exitIncomplete, res3.code, res3.err)
	}
}
