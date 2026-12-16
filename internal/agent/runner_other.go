//go:build !windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

func runPlatformCommand(ctx context.Context, root, cwd string, req CommandRequest, env []string, onOutput func([]byte)) (CommandResult, error) {
	cmd, sandboxEnv, sandboxWarn := buildSandboxedShellCommand(ctx, root, cwd, req.Command, req.Sandbox, req.SandboxExtraWriteRoots)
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
	shellExited := errors.Is(runErr, exec.ErrWaitDelay)
	if shellExited {
		// The shell exited but background children kept the output pipes open;
		// they were killed above. Report the shell's own exit status.
		runErr = nil
		if cmd.ProcessState != nil {
			if code := cmd.ProcessState.ExitCode(); code > 0 {
				runErr = &exec.ExitError{ProcessState: cmd.ProcessState}
			}
		}
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	// When the shell itself exited and only lingering children were reaped,
	// that's a normal completion even if the deadline passed meanwhile.
	timedOut := !shellExited && errors.Is(ctx.Err(), context.DeadlineExceeded)
	if timedOut {
		exitCode = -1
	}
	out, trunc, totalBytes, omittedBytes, spillPath, spillTrunc := capture.Finish()
	if runErr != nil && !timedOut && exitCode == -1 {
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
