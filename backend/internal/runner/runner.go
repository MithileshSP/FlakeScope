// Package runner executes subprocesses safely without a shell, bounds captured
// output memory, streams stdout lines, and terminates whole process trees on
// timeout or cancellation.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

const (
	// DefaultMaxOutputBytes caps captured bytes per stream (split evenly between head and tail).
	DefaultMaxOutputBytes = 1 << 20 // 1 MiB
	// DefaultMaxLineBytes caps each line passed to Spec.OnStdoutLine.
	DefaultMaxLineBytes = 1 << 20 // 1 MiB
	// DefaultWaitDelay bounds how long Wait waits for pipes after process termination.
	DefaultWaitDelay = 5 * time.Second
)

// Outcome classifies how a subprocess execution ended.
type Outcome string

const (
	OutcomeOK          Outcome = "ok"
	OutcomeNonZero     Outcome = "exited_non_zero"
	OutcomeTimedOut    Outcome = "timed_out"
	OutcomeCancelled   Outcome = "cancelled"
	OutcomeStartFailed Outcome = "start_failed"
)

// Spec describes a single subprocess invocation.
// Name and Args are passed directly to exec.CommandContext without a shell.
type Spec struct {
	Dir            string
	Name           string
	Args           []string
	Env            []string
	Timeout        time.Duration
	WaitDelay      time.Duration
	MaxOutputBytes int
	MaxLineBytes   int
	OnStdoutLine   func(Line)
}

// Result contains the outcome, exit status, timing, and bounded output of a run.
type Result struct {
	Outcome  Outcome
	ExitCode int
	Duration time.Duration
	Stdout   Capture
	Stderr   Capture
}

// Run executes spec under ctx and kills the entire process tree if ctx is
// canceled or spec.Timeout elapses. Non-OK outcomes return both a populated
// Result and a descriptive wrapped error.
func Run(ctx context.Context, spec Spec) (Result, error) {
	if ctx == nil {
		return Result{Outcome: OutcomeStartFailed, ExitCode: -1}, errors.New("runner: nil context")
	}
	if spec.Name == "" {
		return Result{Outcome: OutcomeStartFailed, ExitCode: -1}, errors.New("runner: command name must not be empty")
	}

	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return Result{Outcome: OutcomeTimedOut, ExitCode: -1}, fmt.Errorf("command timed out before start: %w", err)
		}
		return Result{Outcome: OutcomeCancelled, ExitCode: -1}, fmt.Errorf("command cancelled before start: %w", err)
	}

	maxOutput := spec.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = DefaultMaxOutputBytes
	}
	maxLine := spec.MaxLineBytes
	if maxLine <= 0 {
		maxLine = DefaultMaxLineBytes
	}
	waitDelay := spec.WaitDelay
	if waitDelay <= 0 {
		waitDelay = DefaultWaitDelay
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if spec.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
		defer cancel()
	}

	stdoutBuf := NewBoundedBuffer(maxOutput)
	stderrBuf := NewBoundedBuffer(maxOutput)
	stdoutWriter := newLineWriter(stdoutBuf, maxLine, spec.OnStdoutLine)

	cmd := exec.CommandContext(runCtx, spec.Name, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrBuf
	cmd.WaitDelay = waitDelay
	configureProcessTree(cmd)

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{
			Outcome:  OutcomeStartFailed,
			ExitCode: -1,
			Duration: time.Since(started),
		}, fmt.Errorf("start %q: %w", spec.Name, err)
	}

	cleanup := attachProcessTree(cmd)
	waitErr := cmd.Wait()
	stdoutWriter.Flush()
	cleanup()
	duration := time.Since(started)

	res := Result{
		ExitCode: exitCode(cmd),
		Duration: duration,
		Stdout:   stdoutBuf.Snapshot(),
		Stderr:   stderrBuf.Snapshot(),
	}

	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		res.Outcome = OutcomeCancelled
		return res, fmt.Errorf("command %q cancelled: %w", spec.Name, ctx.Err())
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		res.Outcome = OutcomeTimedOut
		return res, fmt.Errorf("command %q timed out after %s: %w", spec.Name, duration, runCtx.Err())
	case waitErr == nil:
		res.Outcome = OutcomeOK
		return res, nil
	case errors.Is(waitErr, exec.ErrWaitDelay):
		if res.ExitCode == 0 {
			res.Outcome = OutcomeOK
			return res, nil
		}
		res.Outcome = OutcomeNonZero
		return res, fmt.Errorf("command %q exited with code %d: %w", spec.Name, res.ExitCode, waitErr)
	default:
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.Outcome = OutcomeNonZero
			res.ExitCode = exitErr.ExitCode()
			return res, fmt.Errorf("command %q exited with code %d: %w", spec.Name, res.ExitCode, waitErr)
		}
		res.Outcome = OutcomeNonZero
		return res, fmt.Errorf("wait %q: %w", spec.Name, waitErr)
	}
}

func exitCode(cmd *exec.Cmd) int {
	if cmd.ProcessState == nil {
		return -1
	}
	return cmd.ProcessState.ExitCode()
}
