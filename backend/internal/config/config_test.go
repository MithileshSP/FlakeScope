package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"backend/internal/config"
)

func ptr[T any](v T) *T { return &v }

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func writeConfigFile(t *testing.T, dir, content string) {
	t.Helper()
	path := filepath.Join(dir, config.ConfigFileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config file: %v", err)
	}
}

func TestLoadDefaults(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Load(context.Background(), nil, config.Overrides{Dir: ptr(dir)})
	if err != nil {
		t.Fatalf("Load returned unexpected error: %v", err)
	}

	if cfg.Dir != dir {
		t.Errorf("Dir = %q, want %q", cfg.Dir, dir)
	}
	if cfg.Framework != "go" {
		t.Errorf("Framework = %q, want %q", cfg.Framework, "go")
	}
	if cfg.Runs != 10 {
		t.Errorf("Runs = %d, want 10", cfg.Runs)
	}
	if cfg.Timeout != 10*time.Minute {
		t.Errorf("Timeout = %s, want 10m", cfg.Timeout)
	}
	if cfg.TotalTimeout != 0 || cfg.TotalTimeoutSet {
		t.Errorf("TotalTimeout = (%s, set=%v), want (0, false)", cfg.TotalTimeout, cfg.TotalTimeoutSet)
	}
	if !slices.Equal(cfg.Formats, []string{"text"}) {
		t.Errorf("Formats = %v, want [text]", cfg.Formats)
	}
	if cfg.ExperimentRuns != 20 {
		t.Errorf("ExperimentRuns = %d, want 20", cfg.ExperimentRuns)
	}
	if !slices.Equal(cfg.Patterns, []string{"./..."}) {
		t.Errorf("Patterns = %v, want [./...]", cfg.Patterns)
	}
	if cfg.NoRace || cfg.NoIsolate || cfg.NoShuffle || cfg.Verbose {
		t.Errorf("expected all boolean flags to default to false, got %+v", cfg)
	}
}

func TestLoadFileAllFields(t *testing.T) {
	dir := t.TempDir()
	writeConfigFile(t, dir, `{
		"framework": "go",
		"runs": 25,
		"timeout": "5m",
		"total_timeout": "20m",
		"format": ["json", "md", "json"],
		"out": "reports",
		"run": "^TestFlaky",
		"no_race": true,
		"no_isolate": true,
		"no_shuffle": true,
		"experiment_runs": 40,
		"verbose": true,
		"patterns": ["./internal/...", "./cmd/..."]
	}`)

	cfg, err := config.Load(context.Background(), mapEnv(map[string]string{
		config.EnvDir: dir,
	}), config.Overrides{})
	if err != nil {
		t.Fatalf("Load returned unexpected error: %v", err)
	}

	if cfg.Runs != 25 {
		t.Errorf("Runs = %d, want 25", cfg.Runs)
	}
	if cfg.Timeout != 5*time.Minute {
		t.Errorf("Timeout = %s, want 5m", cfg.Timeout)
	}
	if cfg.TotalTimeout != 20*time.Minute || !cfg.TotalTimeoutSet {
		t.Errorf("TotalTimeout = (%s, set=%v), want (20m, true)", cfg.TotalTimeout, cfg.TotalTimeoutSet)
	}
	if !slices.Equal(cfg.Formats, []string{"json", "md"}) {
		t.Errorf("Formats = %v, want [json md]", cfg.Formats)
	}
	if cfg.Out != "reports" {
		t.Errorf("Out = %q, want %q", cfg.Out, "reports")
	}
	if cfg.Run != "^TestFlaky" {
		t.Errorf("Run = %q, want %q", cfg.Run, "^TestFlaky")
	}
	if !cfg.NoRace || !cfg.NoIsolate || !cfg.NoShuffle || !cfg.Verbose {
		t.Errorf("expected booleans to be true, got %+v", cfg)
	}
	if cfg.ExperimentRuns != 40 {
		t.Errorf("ExperimentRuns = %d, want 40", cfg.ExperimentRuns)
	}
	if !slices.Equal(cfg.Patterns, []string{"./internal/...", "./cmd/..."}) {
		t.Errorf("Patterns = %v, want [./internal/... ./cmd/...]", cfg.Patterns)
	}
}

func TestLoadPrecedence(t *testing.T) {
	dir := t.TempDir()
	writeConfigFile(t, dir, `{
		"runs": 15,
		"timeout": "3m",
		"total_timeout": "15m",
		"format": ["md"],
		"out": "from-file",
		"run": "FileTest",
		"no_race": true,
		"no_isolate": true,
		"no_shuffle": true,
		"experiment_runs": 30,
		"verbose": true,
		"patterns": ["./from-file/..."]
	}`)

	env := map[string]string{
		config.EnvDir:            dir,
		config.EnvRuns:           "20",
		config.EnvTimeout:        "4m",
		config.EnvFormat:         "json, md",
		config.EnvOut:            "from-env",
		config.EnvNoRace:         "false",
		config.EnvExperimentRuns: "35",
		config.EnvVerbose:        "true",
	}

	flags := config.Overrides{
		Runs:     ptr(50),
		Formats:  []string{"text"},
		Out:      ptr(""),
		Verbose:  ptr(false),
		Patterns: []string{"./from-flag/..."},
	}

	cfg, err := config.Load(context.Background(), mapEnv(env), flags)
	if err != nil {
		t.Fatalf("Load returned unexpected error: %v", err)
	}

	// Flag beats env and file.
	if cfg.Runs != 50 {
		t.Errorf("Runs = %d, want 50 (flag)", cfg.Runs)
	}
	if !slices.Equal(cfg.Formats, []string{"text"}) {
		t.Errorf("Formats = %v, want [text] (flag)", cfg.Formats)
	}
	if cfg.Out != "" {
		t.Errorf("Out = %q, want empty string (explicit flag)", cfg.Out)
	}
	if cfg.Verbose {
		t.Errorf("Verbose = true, want false (explicit flag)")
	}
	if !slices.Equal(cfg.Patterns, []string{"./from-flag/..."}) {
		t.Errorf("Patterns = %v, want [./from-flag/...] (flag)", cfg.Patterns)
	}

	// Env beats file when flag is unset.
	if cfg.Timeout != 4*time.Minute {
		t.Errorf("Timeout = %s, want 4m (env)", cfg.Timeout)
	}
	if cfg.NoRace {
		t.Errorf("NoRace = true, want false (env)")
	}
	if cfg.ExperimentRuns != 35 {
		t.Errorf("ExperimentRuns = %d, want 35 (env)", cfg.ExperimentRuns)
	}

	// File beats default when flag and env are unset.
	if cfg.TotalTimeout != 15*time.Minute {
		t.Errorf("TotalTimeout = %s, want 15m (file)", cfg.TotalTimeout)
	}
	if cfg.Run != "FileTest" {
		t.Errorf("Run = %q, want FileTest (file)", cfg.Run)
	}
	if !cfg.NoIsolate || !cfg.NoShuffle {
		t.Errorf("NoIsolate=%v NoShuffle=%v, want true true (file)", cfg.NoIsolate, cfg.NoShuffle)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	validDir := t.TempDir()
	regularFile := filepath.Join(validDir, "not-a-dir.txt")
	if err := os.WriteFile(regularFile, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write regular file: %v", err)
	}

	tests := []struct {
		name    string
		env     map[string]string
		flags   config.Overrides
		file    string
		wantErr []string
	}{
		{
			name:    "valid min boundaries",
			flags:   config.Overrides{Dir: ptr(validDir), Runs: ptr(2), ExperimentRuns: ptr(1)},
			wantErr: nil,
		},
		{
			name:    "valid max runs",
			flags:   config.Overrides{Dir: ptr(validDir), Runs: ptr(1000)},
			wantErr: nil,
		},
		{
			name:    "runs below min",
			flags:   config.Overrides{Dir: ptr(validDir), Runs: ptr(1)},
			wantErr: []string{"runs must be between 2 and 1000, got 1"},
		},
		{
			name:    "runs above max",
			flags:   config.Overrides{Dir: ptr(validDir), Runs: ptr(1001)},
			wantErr: []string{"runs must be between 2 and 1000, got 1001"},
		},
		{
			name:    "unsupported framework",
			flags:   config.Overrides{Dir: ptr(validDir), Framework: ptr("pytest")},
			wantErr: []string{`unsupported framework "pytest"`},
		},
		{
			name:    "non-positive timeout",
			flags:   config.Overrides{Dir: ptr(validDir), Timeout: ptr(0 * time.Second)},
			wantErr: []string{"timeout must be greater than 0"},
		},
		{
			name:    "non-positive total-timeout",
			flags:   config.Overrides{Dir: ptr(validDir), TotalTimeout: ptr(-5 * time.Second)},
			wantErr: []string{"total-timeout must be greater than 0"},
		},
		{
			name:    "invalid explicit zero total-timeout",
			flags:   config.Overrides{Dir: ptr(validDir), TotalTimeout: ptr(0 * time.Second)},
			wantErr: []string{"total-timeout must be greater than 0"},
		},
		{
			name:    "unsupported formats reported together",
			flags:   config.Overrides{Dir: ptr(validDir), Formats: []string{"text", "xml", "yaml"}},
			wantErr: []string{`unsupported format "xml"`, `unsupported format "yaml"`},
		},
		{
			name:    "invalid regex",
			flags:   config.Overrides{Dir: ptr(validDir), Run: ptr("[unclosed")},
			wantErr: []string{"invalid run regex"},
		},
		{
			name:    "experiment-runs zero",
			flags:   config.Overrides{Dir: ptr(validDir), ExperimentRuns: ptr(0)},
			wantErr: []string{"experiment-runs must be at least 1, got 0"},
		},
		{
			name:    "dir does not exist",
			flags:   config.Overrides{Dir: ptr(filepath.Join(validDir, "missing"))},
			wantErr: []string{"is not accessible"},
		},
		{
			name:    "dir is a file",
			flags:   config.Overrides{Dir: ptr(regularFile)},
			wantErr: []string{"must be a directory"},
		},
		{
			name:    "blank package pattern",
			flags:   config.Overrides{Dir: ptr(validDir), Patterns: []string{"  "}},
			wantErr: []string{"package pattern must not be empty"},
		},
		{
			name:    "unknown json field",
			file:    `{"unknown_key": 123}`,
			wantErr: []string{"unknown field"},
		},
		{
			name:    "empty json file",
			file:    ``,
			wantErr: []string{"file is empty"},
		},
		{
			name:    "trailing json content",
			file:    `{"runs": 5} {"runs": 6}`,
			wantErr: []string{"unexpected trailing content"},
		},
		{
			name:    "invalid env format empty entry",
			env:     map[string]string{config.EnvFormat: "text,,json"},
			wantErr: []string{`unsupported format ""`},
		},
		{
			name: "multiple errors reported together across env, file, and flags",
			env: map[string]string{
				config.EnvRuns:           "nope",
				config.EnvTimeout:        "bad",
				config.EnvNoRace:         "maybe",
				config.EnvExperimentRuns: "abc",
			},
			file: `{"timeout": "not-a-duration"}`,
			flags: config.Overrides{
				Framework: ptr("jest"),
				Formats:   []string{"csv"},
			},
			wantErr: []string{
				"invalid timeout",
				"env FLAKESCOPE_RUNS",
				"env FLAKESCOPE_TIMEOUT",
				"env FLAKESCOPE_NO_RACE",
				"env FLAKESCOPE_EXPERIMENT_RUNS",
				`unsupported framework "jest"`,
				`unsupported format "csv"`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			flags := tc.flags
			if tc.file != "" || (tc.env == nil && tc.flags.Dir == nil) {
				d := t.TempDir()
				writeConfigFile(t, d, tc.file)
				flags.Dir = ptr(d)
			}
			env := tc.env
			if env == nil {
				env = map[string]string{}
			}
			if _, ok := env[config.EnvDir]; !ok && flags.Dir == nil {
				flags.Dir = ptr(validDir)
			}

			_, err := config.Load(context.Background(), mapEnv(env), flags)
			if len(tc.wantErr) == 0 {
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %v, got nil", tc.wantErr)
			}
			msg := err.Error()
			for _, sub := range tc.wantErr {
				if !strings.Contains(msg, sub) {
					t.Errorf("error %q does not contain %q", msg, sub)
				}
			}
		})
	}
}

func TestLoadCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := config.Load(ctx, nil, config.Overrides{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
