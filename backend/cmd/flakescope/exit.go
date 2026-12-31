package main

import (
	"context"
	"errors"
)

// Exit codes returned by the flakescope CLI.
const (
	ExitOK          = 0
	ExitFlaky       = 1
	ExitFailingOnly = 2
	ExitUsage       = 3
	ExitBuildFailed = 4
	ExitInterrupted = 130
)

type exitError string

func (e exitError) Error() string { return string(e) }

// Sentinel errors mapped to specific CLI exit codes.
// Using a string-backed error type allows immutable constants instead of package-level vars.
const (
	ErrFlakyFound   exitError = "flaky tests found"
	ErrFailingOnly  exitError = "consistently failing tests found"
	ErrBuildFailure exitError = "build failure"
)

// ExitCode maps an error returned by a command to the documented CLI exit code.
func ExitCode(err error) int {
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, context.Canceled):
		return ExitInterrupted
	case errors.Is(err, ErrFlakyFound):
		return ExitFlaky
	case errors.Is(err, ErrFailingOnly):
		return ExitFailingOnly
	case errors.Is(err, ErrBuildFailure):
		return ExitBuildFailed
	default:
		return ExitUsage
	}
}
