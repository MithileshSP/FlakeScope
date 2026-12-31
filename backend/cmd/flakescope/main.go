package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"backend/internal/config"
)

//nolint:gochecknoglobals // injected via -ldflags "-X main.version=..." at build time
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		writeError(stderr, err)
		return ExitCode(err)
	}

	if len(args) == 0 {
		printRootUsage(stderr)
		writeError(stderr, errors.New("missing command"))
		return ExitUsage
	}

	cmd, rest := args[0], args[1:]
	switch cmd {
	case "investigate", "scan":
		err := runInvestigate(ctx, cmd, rest, getenv, stdout, stderr)
		if err != nil {
			writeError(stderr, err)
		}
		return ExitCode(err)
	case "version":
		err := runVersion(rest, stdout, stderr)
		if err != nil {
			writeError(stderr, err)
		}
		return ExitCode(err)
	case "help":
		err := runHelp(rest, stdout, stderr)
		if err != nil {
			writeError(stderr, err)
		}
		return ExitCode(err)
	case "-h", "--help":
		printRootUsage(stdout)
		return ExitOK
	default:
		printRootUsage(stderr)
		writeError(stderr, fmt.Errorf("unknown command %q", cmd))
		return ExitUsage
	}
}

// stringListFlag implements flag.Value for repeatable string flags like --format.
type stringListFlag struct {
	values []string
}

func (f *stringListFlag) String() string {
	return strings.Join(f.values, ",")
}

func (f *stringListFlag) Set(v string) error {
	f.values = append(f.values, v)
	return nil
}

type investigateFlags struct {
	fs             *flag.FlagSet
	dir            string
	framework      string
	runs           int
	timeout        time.Duration
	totalTimeout   time.Duration
	formats        stringListFlag
	out            string
	runFilter      string
	noRace         bool
	noIsolate      bool
	noShuffle      bool
	experimentRuns int
	verbose        bool
}

func newInvestigateFlags(name string) *investigateFlags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	f := &investigateFlags{fs: fs}
	fs.StringVar(&f.dir, "dir", config.DefaultDir, "directory containing the project to investigate")
	fs.StringVar(&f.framework, "framework", config.DefaultFramework, "test framework to use (go)")
	fs.IntVar(&f.runs, "runs", config.DefaultRuns, fmt.Sprintf("number of repeated runs per package (%d-%d)", config.MinRuns, config.MaxRuns))
	fs.DurationVar(&f.timeout, "timeout", config.DefaultTimeout, "timeout per package invocation (e.g. 10m, 30s)")
	fs.DurationVar(&f.totalTimeout, "total-timeout", 0, "optional overall timeout for the entire investigation (e.g. 30m)")
	fs.Var(&f.formats, "format", "output format: text, json, or md (repeatable; default text)")
	fs.StringVar(&f.out, "out", "", "optional output file or directory path")
	fs.StringVar(&f.runFilter, "run", "", "regular expression to filter tests to run")
	fs.BoolVar(&f.noRace, "no-race", false, "disable race detector during runs")
	fs.BoolVar(&f.noIsolate, "no-isolate", false, "disable test isolation experiments")
	fs.BoolVar(&f.noShuffle, "no-shuffle", false, "disable test order shuffling")
	fs.IntVar(&f.experimentRuns, "experiment-runs", config.DefaultExperimentRuns, "number of runs for follow-up experiments")
	fs.BoolVar(&f.verbose, "verbose", false, "enable debug logging to stderr")
	return f
}

func (f *investigateFlags) overrides() config.Overrides {
	var o config.Overrides
	f.fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "dir":
			v := f.dir
			o.Dir = &v
		case "framework":
			v := f.framework
			o.Framework = &v
		case "runs":
			v := f.runs
			o.Runs = &v
		case "timeout":
			v := f.timeout
			o.Timeout = &v
		case "total-timeout":
			v := f.totalTimeout
			o.TotalTimeout = &v
		case "format":
			o.Formats = slices.Clone(f.formats.values)
		case "out":
			v := f.out
			o.Out = &v
		case "run":
			v := f.runFilter
			o.Run = &v
		case "no-race":
			v := f.noRace
			o.NoRace = &v
		case "no-isolate":
			v := f.noIsolate
			o.NoIsolate = &v
		case "no-shuffle":
			v := f.noShuffle
			o.NoShuffle = &v
		case "experiment-runs":
			v := f.experimentRuns
			o.ExperimentRuns = &v
		case "verbose":
			v := f.verbose
			o.Verbose = &v
		}
	})
	if args := f.fs.Args(); len(args) > 0 {
		o.Patterns = slices.Clone(args)
	}
	return o
}

func runInvestigate(ctx context.Context, name string, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	inv := newInvestigateFlags(name)
	if err := inv.fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printInvestigateUsage(stdout, inv.fs)
			return nil
		}
		printInvestigateUsage(stderr, inv.fs)
		return fmt.Errorf("parse %s flags: %w", name, err)
	}

	cfg, err := config.Load(ctx, getenv, inv.overrides())
	if err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}

	level := slog.LevelInfo
	if cfg.Verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	logger.Debug("configuration resolved",
		"command", name,
		"dir", cfg.Dir,
		"framework", cfg.Framework,
		"runs", cfg.Runs,
		"timeout", cfg.Timeout,
		"total_timeout", cfg.TotalTimeout,
		"formats", cfg.Formats,
		"out", cfg.Out,
		"run", cfg.Run,
		"no_race", cfg.NoRace,
		"no_isolate", cfg.NoIsolate,
		"no_shuffle", cfg.NoShuffle,
		"experiment_runs", cfg.ExperimentRuns,
		"patterns", cfg.Patterns,
	)

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("investigation interrupted: %w", err)
	}

	return nil
}

func runVersion(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printVersionUsage(stdout)
			return nil
		}
		printVersionUsage(stderr)
		return fmt.Errorf("parse version flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("version accepts no arguments, got %v", fs.Args())
	}
	_, _ = fmt.Fprintf(stdout, "flakescope %s\n", version)
	return nil
}

func runHelp(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("help", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printRootUsage(stdout)
			return nil
		}
		printRootUsage(stderr)
		return fmt.Errorf("parse help flags: %w", err)
	}

	rest := fs.Args()
	if len(rest) == 0 {
		printRootUsage(stdout)
		return nil
	}
	if len(rest) > 1 {
		return fmt.Errorf("help accepts at most one command name, got %v", rest)
	}

	switch rest[0] {
	case "investigate", "scan":
		inv := newInvestigateFlags(rest[0])
		printInvestigateUsage(stdout, inv.fs)
		return nil
	case "version":
		printVersionUsage(stdout)
		return nil
	case "help":
		printRootUsage(stdout)
		return nil
	default:
		return fmt.Errorf("unknown help topic %q", rest[0])
	}
}

func printRootUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "FlakeScope detects and investigates flaky tests.")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  flakescope <command> [flags] [packages...]")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  investigate  Run tests repeatedly and investigate flakiness (alias: scan)")
	_, _ = fmt.Fprintln(w, "  version      Print the FlakeScope version")
	_, _ = fmt.Fprintln(w, "  help         Show help for a command")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Exit codes:")
	_, _ = fmt.Fprintln(w, "  0    No problems found")
	_, _ = fmt.Fprintln(w, "  1    Flaky tests found")
	_, _ = fmt.Fprintln(w, "  2    Consistently failing tests found (no flaky tests)")
	_, _ = fmt.Fprintln(w, "  3    Usage or tool error")
	_, _ = fmt.Fprintln(w, "  4    Build failure")
	_, _ = fmt.Fprintln(w, "  130  Interrupted (SIGINT/SIGTERM)")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, `Run "flakescope help <command>" for more information about a command.`)
}

func printInvestigateUsage(w io.Writer, fs *flag.FlagSet) {
	_, _ = fmt.Fprintf(w, "Usage:\n  flakescope %s [flags] [packages...]\n\n", fs.Name())
	_, _ = fmt.Fprintln(w, "Flags must appear before positional package patterns (default: ./...).")
	_, _ = fmt.Fprintln(w, "Optional config file: <dir>/.flakescope.json.")
	_, _ = fmt.Fprintln(w, "Precedence: flags > environment (FLAKESCOPE_*) > config file > defaults.")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Flags:")
	prev := fs.Output()
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(prev)
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Environment variables:")
	_, _ = fmt.Fprintf(w, "  %s, %s, %s, %s, %s,\n",
		config.EnvDir, config.EnvFramework, config.EnvRuns, config.EnvTimeout, config.EnvTotalTimeout)
	_, _ = fmt.Fprintf(w, "  %s, %s, %s, %s, %s,\n",
		config.EnvFormat, config.EnvOut, config.EnvRun, config.EnvNoRace, config.EnvNoIsolate)
	_, _ = fmt.Fprintf(w, "  %s, %s, %s\n",
		config.EnvNoShuffle, config.EnvExperimentRuns, config.EnvVerbose)
}

func printVersionUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  flakescope version")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Prints the FlakeScope version to stdout.")
}

func writeError(stderr io.Writer, err error) {
	_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
}
