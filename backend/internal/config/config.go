// Package config loads, merges, and validates FlakeScope CLI configuration.
// Precedence order is: flags > environment variables > .flakescope.json > defaults.
package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// ConfigFileName is the optional JSON config filename looked up in the target directory.
	ConfigFileName = ".flakescope.json"

	DefaultDir            = "."
	DefaultFramework      = "go"
	DefaultRuns           = 10
	MinRuns               = 2
	MaxRuns               = 1000
	DefaultTimeout        = 10 * time.Minute
	DefaultExperimentRuns = 20
	MinExperimentRuns     = 1
	DefaultFormat         = "text"
	DefaultPattern        = "./..."
)

// Env variable names matching CLI flags.
const (
	EnvDir            = "FLAKESCOPE_DIR"
	EnvFramework      = "FLAKESCOPE_FRAMEWORK"
	EnvRuns           = "FLAKESCOPE_RUNS"
	EnvTimeout        = "FLAKESCOPE_TIMEOUT"
	EnvTotalTimeout   = "FLAKESCOPE_TOTAL_TIMEOUT"
	EnvFormat         = "FLAKESCOPE_FORMAT"
	EnvOut            = "FLAKESCOPE_OUT"
	EnvRun            = "FLAKESCOPE_RUN"
	EnvNoRace         = "FLAKESCOPE_NO_RACE"
	EnvNoIsolate      = "FLAKESCOPE_NO_ISOLATE"
	EnvNoShuffle      = "FLAKESCOPE_NO_SHUFFLE"
	EnvExperimentRuns = "FLAKESCOPE_EXPERIMENT_RUNS"
	EnvVerbose        = "FLAKESCOPE_VERBOSE"
)

// Config holds the fully resolved and validated configuration for an investigation run.
type Config struct {
	Dir             string
	Framework       string
	Runs            int
	Timeout         time.Duration
	TotalTimeout    time.Duration
	TotalTimeoutSet bool
	Formats         []string
	Out             string
	Run             string
	NoRace          bool
	NoIsolate       bool
	NoShuffle       bool
	ExperimentRuns  int
	Verbose         bool
	Patterns        []string
}

// Overrides carries explicitly provided flag values.
// Pointer fields stay nil when the corresponding flag was not passed on the command line,
// preventing defaults from overwriting environment variables or config file settings.
type Overrides struct {
	Dir            *string
	Framework      *string
	Runs           *int
	Timeout        *time.Duration
	TotalTimeout   *time.Duration
	Formats        []string
	Out            *string
	Run            *string
	NoRace         *bool
	NoIsolate      *bool
	NoShuffle      *bool
	ExperimentRuns *int
	Verbose        *bool
	Patterns       []string
}

// fileConfig mirrors the JSON schema of .flakescope.json and parsed environment values.
type fileConfig struct {
	Dir            *string   `json:"dir"`
	Framework      *string   `json:"framework"`
	Runs           *int      `json:"runs"`
	Timeout        *string   `json:"timeout"`
	TotalTimeout   *string   `json:"total_timeout"`
	Format         *[]string `json:"format"`
	Out            *string   `json:"out"`
	Run            *string   `json:"run"`
	NoRace         *bool     `json:"no_race"`
	NoIsolate      *bool     `json:"no_isolate"`
	NoShuffle      *bool     `json:"no_shuffle"`
	ExperimentRuns *int      `json:"experiment_runs"`
	Verbose        *bool     `json:"verbose"`
	Patterns       *[]string `json:"patterns"`
}

// resolvedLayer holds typed overrides ready to merge into Config.
type resolvedLayer struct {
	dir             *string
	framework       *string
	runs            *int
	timeout         *time.Duration
	totalTimeout    *time.Duration
	formats         []string
	formatsSet      bool
	out             *string
	run             *string
	noRace          *bool
	noIsolate       *bool
	noShuffle       *bool
	experimentRuns  *int
	verbose         *bool
	patterns        []string
	patternsSet     bool
	totalTimeoutSet bool
}

// Default returns a Config populated with built-in defaults.
func Default() Config {
	return Config{
		Dir:            DefaultDir,
		Framework:      DefaultFramework,
		Runs:           DefaultRuns,
		Timeout:        DefaultTimeout,
		Formats:        []string{DefaultFormat},
		ExperimentRuns: DefaultExperimentRuns,
		Patterns:       []string{DefaultPattern},
	}
}

// Load merges defaults, optional <dir>/.flakescope.json, environment variables, and flags,
// then validates the resulting Config and returns all errors joined together.
func Load(ctx context.Context, getenv func(string) string, flags Overrides) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, fmt.Errorf("load config: %w", err)
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	var errs []error

	// Determine the directory used to look up .flakescope.json using flag > env > default.
	lookupDir := DefaultDir
	if envDir := strings.TrimSpace(getenv(EnvDir)); envDir != "" {
		lookupDir = envDir
	}
	if flags.Dir != nil {
		lookupDir = *flags.Dir
	}

	var fileLayer resolvedLayer
	if info, err := os.Stat(lookupDir); err == nil && info.IsDir() {
		layer, fileErrs := loadFile(ctx, filepath.Join(lookupDir, ConfigFileName))
		fileLayer = layer
		errs = append(errs, fileErrs...)
	}

	envLayer, envErrs := parseEnv(getenv)
	errs = append(errs, envErrs...)

	cfg := Default()
	applyLayer(&cfg, fileLayer)
	applyLayer(&cfg, envLayer)
	applyOverrides(&cfg, flags)

	valErrs := validate(ctx, &cfg)
	errs = append(errs, valErrs...)

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}

	cfg.Formats = dedupeStrings(cfg.Formats)
	return cfg, nil
}

func loadFile(ctx context.Context, path string) (resolvedLayer, []error) {
	if err := ctx.Err(); err != nil {
		return resolvedLayer{}, []error{fmt.Errorf("read config file %s: %w", path, err)}
	}

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return resolvedLayer{}, nil
		}
		return resolvedLayer{}, []error{fmt.Errorf("open config file %s: %w", path, err)}
	}
	defer func() { _ = f.Close() }()

	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()

	var raw fileConfig
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			return resolvedLayer{}, []error{fmt.Errorf("parse config file %s: file is empty", path)}
		}
		return resolvedLayer{}, []error{fmt.Errorf("parse config file %s: %w", path, err)}
	}

	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return resolvedLayer{}, []error{fmt.Errorf("parse config file %s: unexpected trailing content", path)}
	}

	var errs []error
	layer := resolvedLayer{
		dir:            raw.Dir,
		framework:      raw.Framework,
		runs:           raw.Runs,
		out:            raw.Out,
		run:            raw.Run,
		noRace:         raw.NoRace,
		noIsolate:      raw.NoIsolate,
		noShuffle:      raw.NoShuffle,
		experimentRuns: raw.ExperimentRuns,
		verbose:        raw.Verbose,
	}

	if raw.Timeout != nil {
		d, err := time.ParseDuration(*raw.Timeout)
		if err != nil {
			errs = append(errs, fmt.Errorf("config file %s: invalid timeout %q: %w", path, *raw.Timeout, err))
		} else {
			layer.timeout = &d
		}
	}
	if raw.TotalTimeout != nil {
		d, err := time.ParseDuration(*raw.TotalTimeout)
		if err != nil {
			errs = append(errs, fmt.Errorf("config file %s: invalid total_timeout %q: %w", path, *raw.TotalTimeout, err))
		} else {
			layer.totalTimeout = &d
			layer.totalTimeoutSet = true
		}
	}
	if raw.Format != nil {
		layer.formats = slices.Clone(*raw.Format)
		layer.formatsSet = true
	}
	if raw.Patterns != nil {
		layer.patterns = slices.Clone(*raw.Patterns)
		layer.patternsSet = true
	}

	return layer, errs
}

func parseEnv(getenv func(string) string) (resolvedLayer, []error) {
	var layer resolvedLayer
	var errs []error

	if v := strings.TrimSpace(getenv(EnvDir)); v != "" {
		layer.dir = &v
	}
	if v := strings.TrimSpace(getenv(EnvFramework)); v != "" {
		layer.framework = &v
	}
	if v := strings.TrimSpace(getenv(EnvRuns)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid integer %q: %w", EnvRuns, v, err))
		} else {
			layer.runs = &n
		}
	}
	if v := strings.TrimSpace(getenv(EnvTimeout)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid duration %q: %w", EnvTimeout, v, err))
		} else {
			layer.timeout = &d
		}
	}
	if v := strings.TrimSpace(getenv(EnvTotalTimeout)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid duration %q: %w", EnvTotalTimeout, v, err))
		} else {
			layer.totalTimeout = &d
			layer.totalTimeoutSet = true
		}
	}
	if v := getenv(EnvFormat); strings.TrimSpace(v) != "" {
		parts := strings.Split(v, ",")
		formats := make([]string, 0, len(parts))
		for _, p := range parts {
			formats = append(formats, strings.TrimSpace(p))
		}
		layer.formats = formats
		layer.formatsSet = true
	}
	if v := getenv(EnvOut); v != "" {
		layer.out = &v
	}
	if v := getenv(EnvRun); v != "" {
		layer.run = &v
	}
	if v := strings.TrimSpace(getenv(EnvNoRace)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid boolean %q: %w", EnvNoRace, v, err))
		} else {
			layer.noRace = &b
		}
	}
	if v := strings.TrimSpace(getenv(EnvNoIsolate)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid boolean %q: %w", EnvNoIsolate, v, err))
		} else {
			layer.noIsolate = &b
		}
	}
	if v := strings.TrimSpace(getenv(EnvNoShuffle)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid boolean %q: %w", EnvNoShuffle, v, err))
		} else {
			layer.noShuffle = &b
		}
	}
	if v := strings.TrimSpace(getenv(EnvExperimentRuns)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid integer %q: %w", EnvExperimentRuns, v, err))
		} else {
			layer.experimentRuns = &n
		}
	}
	if v := strings.TrimSpace(getenv(EnvVerbose)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: invalid boolean %q: %w", EnvVerbose, v, err))
		} else {
			layer.verbose = &b
		}
	}

	return layer, errs
}

func applyLayer(cfg *Config, l resolvedLayer) {
	if l.dir != nil {
		cfg.Dir = *l.dir
	}
	if l.framework != nil {
		cfg.Framework = *l.framework
	}
	if l.runs != nil {
		cfg.Runs = *l.runs
	}
	if l.timeout != nil {
		cfg.Timeout = *l.timeout
	}
	if l.totalTimeout != nil {
		cfg.TotalTimeout = *l.totalTimeout
		cfg.TotalTimeoutSet = l.totalTimeoutSet
	}
	if l.formatsSet {
		cfg.Formats = slices.Clone(l.formats)
	}
	if l.out != nil {
		cfg.Out = *l.out
	}
	if l.run != nil {
		cfg.Run = *l.run
	}
	if l.noRace != nil {
		cfg.NoRace = *l.noRace
	}
	if l.noIsolate != nil {
		cfg.NoIsolate = *l.noIsolate
	}
	if l.noShuffle != nil {
		cfg.NoShuffle = *l.noShuffle
	}
	if l.experimentRuns != nil {
		cfg.ExperimentRuns = *l.experimentRuns
	}
	if l.verbose != nil {
		cfg.Verbose = *l.verbose
	}
	if l.patternsSet {
		cfg.Patterns = slices.Clone(l.patterns)
	}
}

func applyOverrides(cfg *Config, o Overrides) {
	applyLayer(cfg, resolvedLayer{
		dir:             o.Dir,
		framework:       o.Framework,
		runs:            o.Runs,
		timeout:         o.Timeout,
		totalTimeout:    o.TotalTimeout,
		totalTimeoutSet: o.TotalTimeout != nil,
		formats:         o.Formats,
		formatsSet:      len(o.Formats) > 0,
		out:             o.Out,
		run:             o.Run,
		noRace:          o.NoRace,
		noIsolate:       o.NoIsolate,
		noShuffle:       o.NoShuffle,
		experimentRuns:  o.ExperimentRuns,
		verbose:         o.Verbose,
		patterns:        o.Patterns,
		patternsSet:     len(o.Patterns) > 0,
	})
}

func validate(ctx context.Context, cfg *Config) []error {
	if err := ctx.Err(); err != nil {
		return []error{fmt.Errorf("validate config: %w", err)}
	}

	var errs []error

	if strings.TrimSpace(cfg.Dir) == "" {
		errs = append(errs, errors.New("dir must not be empty"))
	} else {
		info, err := os.Stat(cfg.Dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("dir %q is not accessible: %w", cfg.Dir, err))
		} else if !info.IsDir() {
			errs = append(errs, fmt.Errorf("dir %q must be a directory", cfg.Dir))
		}
	}

	if cfg.Framework != "go" {
		errs = append(errs, fmt.Errorf("unsupported framework %q (allowed: go)", cfg.Framework))
	}

	if cfg.Runs < MinRuns || cfg.Runs > MaxRuns {
		errs = append(errs, fmt.Errorf("runs must be between %d and %d, got %d", MinRuns, MaxRuns, cfg.Runs))
	}

	if cfg.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("timeout must be greater than 0, got %s", cfg.Timeout))
	}

	if cfg.TotalTimeoutSet && cfg.TotalTimeout <= 0 {
		errs = append(errs, fmt.Errorf("total-timeout must be greater than 0, got %s", cfg.TotalTimeout))
	}

	if len(cfg.Formats) == 0 {
		errs = append(errs, errors.New("at least one format must be specified (allowed: text, json, md)"))
	} else {
		for _, f := range cfg.Formats {
			if !isValidFormat(f) {
				errs = append(errs, fmt.Errorf("unsupported format %q (allowed: text, json, md)", f))
			}
		}
	}

	if cfg.Run != "" {
		if _, err := regexp.Compile(cfg.Run); err != nil {
			errs = append(errs, fmt.Errorf("invalid run regex %q: %w", cfg.Run, err))
		}
	}

	if cfg.ExperimentRuns < MinExperimentRuns {
		errs = append(errs, fmt.Errorf("experiment-runs must be at least %d, got %d", MinExperimentRuns, cfg.ExperimentRuns))
	}

	if len(cfg.Patterns) == 0 {
		errs = append(errs, errors.New("at least one package pattern must be specified"))
	} else {
		for _, p := range cfg.Patterns {
			if strings.TrimSpace(p) == "" {
				errs = append(errs, errors.New("package pattern must not be empty"))
			}
		}
	}

	return errs
}

func isValidFormat(f string) bool {
	switch f {
	case "text", "json", "md":
		return true
	default:
		return false
	}
}

func dedupeStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
