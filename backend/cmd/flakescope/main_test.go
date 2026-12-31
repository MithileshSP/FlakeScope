package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExitCode(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "nil error", err: nil, want: ExitOK},
		{name: "flaky found", err: ErrFlakyFound, want: ExitFlaky},
		{name: "wrapped flaky found", err: fmt.Errorf("summary: %w", ErrFlakyFound), want: ExitFlaky},
		{name: "failing only", err: ErrFailingOnly, want: ExitFailingOnly},
		{name: "wrapped failing only", err: fmt.Errorf("summary: %w", ErrFailingOnly), want: ExitFailingOnly},
		{name: "build failure", err: ErrBuildFailure, want: ExitBuildFailed},
		{name: "wrapped build failure", err: fmt.Errorf("compile: %w", ErrBuildFailure), want: ExitBuildFailed},
		{name: "context canceled", err: context.Canceled, want: ExitInterrupted},
		{name: "wrapped context canceled", err: fmt.Errorf("run: %w", context.Canceled), want: ExitInterrupted},
		{name: "generic usage error", err: fmt.Errorf("bad flag"), want: ExitUsage},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExitCode(tc.err); got != tc.want {
				t.Errorf("ExitCode(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}

func TestRunCommands(t *testing.T) {
	validDir := t.TempDir()

	tests := []struct {
		name       string
		args       []string
		env        map[string]string
		wantCode   int
		wantStdout []string
		wantStderr []string
	}{
		{
			name:       "no arguments",
			args:       nil,
			wantCode:   ExitUsage,
			wantStderr: []string{"missing command", "Usage:"},
		},
		{
			name:       "unknown command",
			args:       []string{"bogus"},
			wantCode:   ExitUsage,
			wantStderr: []string{`unknown command "bogus"`, "Usage:"},
		},
		{
			name:       "root help flag",
			args:       []string{"--help"},
			wantCode:   ExitOK,
			wantStdout: []string{"FlakeScope detects and investigates flaky tests.", "investigate", "version", "help"},
		},
		{
			name:       "help command",
			args:       []string{"help"},
			wantCode:   ExitOK,
			wantStdout: []string{"Commands:", "Exit codes:"},
		},
		{
			name:       "help investigate",
			args:       []string{"help", "investigate"},
			wantCode:   ExitOK,
			wantStdout: []string{"flakescope investigate [flags] [packages...]", "-runs", "-timeout", "-format", "-experiment-runs"},
		},
		{
			name:       "help scan alias",
			args:       []string{"help", "scan"},
			wantCode:   ExitOK,
			wantStdout: []string{"flakescope scan [flags] [packages...]"},
		},
		{
			name:       "help version",
			args:       []string{"help", "version"},
			wantCode:   ExitOK,
			wantStdout: []string{"flakescope version"},
		},
		{
			name:       "help unknown topic",
			args:       []string{"help", "nope"},
			wantCode:   ExitUsage,
			wantStderr: []string{`unknown help topic "nope"`},
		},
		{
			name:       "version command",
			args:       []string{"version"},
			wantCode:   ExitOK,
			wantStdout: []string{"flakescope "},
		},
		{
			name:       "version rejects args",
			args:       []string{"version", "extra"},
			wantCode:   ExitUsage,
			wantStderr: []string{"version accepts no arguments"},
		},
		{
			name:       "investigate help",
			args:       []string{"investigate", "--help"},
			wantCode:   ExitOK,
			wantStdout: []string{"flakescope investigate [flags] [packages...]", "-dir", "-framework", "-runs", "-total-timeout", "-no-race", "-no-isolate", "-no-shuffle", "-verbose"},
		},
		{
			name: "investigate valid flags and verbose logs",
			args: []string{
				"investigate",
				"--dir", validDir,
				"--runs", "12",
				"--timeout", "2m",
				"--total-timeout", "10m",
				"--format", "json",
				"--format", "md",
				"--out", "out-dir",
				"--run", "^TestFoo",
				"--no-race",
				"--no-isolate",
				"--no-shuffle",
				"--experiment-runs", "15",
				"--verbose",
				"./pkg/...",
			},
			wantCode:   ExitOK,
			wantStderr: []string{"configuration resolved", "runs=12", "formats=\"[json md]\""},
		},
		{
			name:     "scan alias valid",
			args:     []string{"scan", "--dir", validDir, "--verbose"},
			wantCode: ExitOK,
			wantStderr: []string{
				"configuration resolved",
				"command=scan",
			},
		},
		{
			name:       "investigate unknown flag",
			args:       []string{"investigate", "--unknown"},
			wantCode:   ExitUsage,
			wantStderr: []string{"flag provided but not defined: -unknown"},
		},
		{
			name:       "investigate multiple validation errors",
			args:       []string{"investigate", "--dir", validDir, "--runs", "1", "--format", "xml", "--framework", "rspec"},
			wantCode:   ExitUsage,
			wantStderr: []string{"runs must be between 2 and 1000", `unsupported format "xml"`, `unsupported framework "rspec"`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			getenv := func(k string) string { return tc.env[k] }

			code := run(context.Background(), tc.args, getenv, &stdout, &stderr)
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, stdout.String(), stderr.String())
			}
			for _, sub := range tc.wantStdout {
				if !strings.Contains(stdout.String(), sub) {
					t.Errorf("stdout %q does not contain %q", stdout.String(), sub)
				}
			}
			for _, sub := range tc.wantStderr {
				if !strings.Contains(stderr.String(), sub) {
					t.Errorf("stderr %q does not contain %q", stderr.String(), sub)
				}
			}
		})
	}
}

func TestRunPrecedenceWithConfigFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".flakescope.json")
	if err := os.WriteFile(cfgPath, []byte(`{"runs": 33, "format": ["md"]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	var stdout, stderr bytes.Buffer
	env := map[string]string{
		"FLAKESCOPE_DIR":    dir,
		"FLAKESCOPE_FORMAT": "json",
	}
	code := run(context.Background(), []string{"investigate", "--verbose"}, func(k string) string { return env[k] }, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	out := stderr.String()
	if !strings.Contains(out, "runs=33") {
		t.Errorf("expected runs=33 from config file, stderr:\n%s", out)
	}
	if !strings.Contains(out, "formats=[json]") && !strings.Contains(out, `formats="[json]"`) {
		t.Errorf("expected formats=[json] from env overriding file, stderr:\n%s", out)
	}
}

func TestRunCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"investigate"}, func(string) string { return "" }, &stdout, &stderr)
	if code != ExitInterrupted {
		t.Errorf("exit code = %d, want %d; stderr: %s", code, ExitInterrupted, stderr.String())
	}
}
