//go:build !windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func runPlatformCommand(ctx context.Context, root, cwd string, req CommandRequest, env []string, onOutput func([]byte)) (CommandResult, error) {
	var (
		cmd         *exec.Cmd
		sandboxEnv  []string
		sandboxWarn string
	)
	if req.Program != "" {
		if strings.ContainsRune(req.Program, 0) {
			return CommandResult{ExitCode: -1}, errors.New("run command: program contains embedded NUL")
		}
		for _, a := range req.Args {
			if strings.ContainsRune(a, 0) {
				return CommandResult{ExitCode: -1}, errors.New("run command: argument contains embedded NUL")
			}
		}
		resolved, err := resolveDirectUnixProgram(req.Program, cwd, env)
		if err != nil {
			return CommandResult{ExitCode: -1}, fmt.Errorf("run command: %w", err)
		}
		argv := make([]string, 0, 1+len(req.Args))
		argv = append(argv, resolved)
		argv = append(argv, req.Args...)
		cmd, sandboxEnv, sandboxWarn = buildSandboxedExecCommand(ctx, root, cwd, argv, req.Sandbox, req.SandboxExtraWriteRoots)
	} else if prog, args, ok := ParseDirectUnixCommand(req.Command); ok {
		if resolved, err := resolveDirectUnixProgram(prog, cwd, env); err == nil {
			argv := make([]string, 0, 1+len(args))
			argv = append(argv, resolved)
			argv = append(argv, args...)
			cmd, sandboxEnv, sandboxWarn = buildSandboxedExecCommand(ctx, root, cwd, argv, req.Sandbox, req.SandboxExtraWriteRoots)
		}
	}
	if cmd == nil {
		cmd, sandboxEnv, sandboxWarn = buildSandboxedShellCommand(ctx, root, cwd, req.Command, req.Sandbox, req.SandboxExtraWriteRoots)
	}
	if len(sandboxEnv) > 0 {
		env = mergeEnvPairs(env, sandboxEnv)
	}
	cmd.Env = env
	cmd.Stdin = nil
	configureCommandProcGroup(cmd)
	// Don't let lingering grandchildren holding stdout/stderr block Wait forever.
	cmd.WaitDelay = time.Second

	capBytes := req.OutputCap
	if capBytes <= 0 {
		capBytes = 256 * 1024
	}
	capture := newHeadTailCapture(capBytes, req.SpillDir)
	pw := &callbackWriter{
		write: func(p []byte) {
			if len(p) == 0 {
				return
			}
			capture.Write(p)
			if onOutput != nil {
				onOutput(append([]byte(nil), p...))
			}
		},
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	start := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(start)
	killCommandProcGroup(cmd)

	// Treat ErrWaitDelay as normal shell completion only when the command
	// context did not time out / cancel. Preserve both non-zero exit codes
	// and negative signal exit codes (code != 0, not code > 0).
	shellExited := errors.Is(runErr, exec.ErrWaitDelay) && ctx.Err() == nil
	if shellExited {
		runErr = nil
		if cmd.ProcessState != nil {
			if code := cmd.ProcessState.ExitCode(); code != 0 {
				runErr = &exec.ExitError{ProcessState: cmd.ProcessState}
			}
		}
	}

	exitCode := 0
	ran := cmd.ProcessState != nil
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			ran = true
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	timedOut := !shellExited && errors.Is(ctx.Err(), context.DeadlineExceeded)
	if timedOut {
		exitCode = -1
	}
	sigName := ""
	if !timedOut && ctx.Err() == nil && cmd.ProcessState != nil {
		sigName = processSignalName(cmd.ProcessState)
	}
	out, trunc, totalBytes, omittedBytes, spillPath, spillTrunc := capture.Finish()
	// Return an error only when the command genuinely failed to start. If the
	// process ran and died via signal (e.g. SIGSEGV/SIGABRT/SIGKILL) or cancel,
	// return CommandResult so captured output and spill paths are preserved.
	if runErr != nil && !timedOut && !ran {
		return CommandResult{
			Output:         out,
			ExitCode:       exitCode,
			Truncated:      trunc,
			TotalBytes:     totalBytes,
			OmittedBytes:   omittedBytes,
			SpillPath:      spillPath,
			SpillTruncated: spillTrunc,
			SandboxWarning: sandboxWarn,
			Duration:       elapsed,
		}, fmt.Errorf("run command: %w", runErr)
	}
	return CommandResult{
		Output:         out,
		ExitCode:       exitCode,
		Signal:         sigName,
		TimedOut:       timedOut,
		Truncated:      trunc,
		TotalBytes:     totalBytes,
		OmittedBytes:   omittedBytes,
		SpillPath:      spillPath,
		SpillTruncated: spillTrunc,
		SandboxWarning: sandboxWarn,
		Duration:       elapsed,
	}, nil
}
