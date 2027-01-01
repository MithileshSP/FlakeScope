// Package model defines the canonical, deterministic data structures used
// across FlakeScope test execution, analysis, and reporting.
package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SchemaVersion identifies the serialized Report JSON schema version.
const SchemaVersion = "1.0.0"

// Duration wraps time.Duration so it serializes as a lossless Go duration string
// (for example "12.5ms" or "10m0s") instead of an opaque nanosecond integer.
type Duration time.Duration

// Std converts Duration back to time.Duration.
func (d Duration) Std() time.Duration {
	return time.Duration(d)
}

// String formats Duration using time.Duration.String.
func (d Duration) String() string {
	return time.Duration(d).String()
}

// MarshalJSON encodes Duration as a JSON string.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalJSON decodes Duration from a JSON duration string.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("decode duration: %w", err)
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("parse duration %q: %w", raw, err)
	}
	*d = Duration(parsed)
	return nil
}

// TestID uniquely identifies a test or subtest.
// Subtests keep their full slash-separated name (for example "TestA/case_1").
type TestID struct {
	Framework string `json:"framework"`
	Package   string `json:"package"`
	Name      string `json:"name"`
}

// String returns a human-readable identifier for the test.
func (id TestID) String() string {
	return fmt.Sprintf("%s:%s::%s", id.Framework, id.Package, id.Name)
}

// Status represents the outcome of a single test execution.
type Status string

const (
	StatusPass    Status = "pass"
	StatusFail    Status = "fail"
	StatusSkip    Status = "skip"
	StatusTimeout Status = "timeout"
	StatusPanic   Status = "panic"
	StatusNotRun  Status = "not_run"
)

// Valid reports whether s is a defined Status value.
func (s Status) Valid() bool {
	switch s {
	case StatusPass, StatusFail, StatusSkip, StatusTimeout, StatusPanic, StatusNotRun:
		return true
	default:
		return false
	}
}

// Experiment identifies the execution mode used for a test run.
type Experiment string

const (
	ExperimentBaseline Experiment = "baseline"
	ExperimentIsolated Experiment = "isolated"
	ExperimentRace     Experiment = "race"
	ExperimentShuffle  Experiment = "shuffle"
)

// Valid reports whether e is a defined Experiment value.
func (e Experiment) Valid() bool {
	switch e {
	case ExperimentBaseline, ExperimentIsolated, ExperimentRace, ExperimentShuffle:
		return true
	default:
		return false
	}
}

// TestResult records the outcome of one test in a single run.
type TestResult struct {
	ID           TestID     `json:"id"`
	RunID        string     `json:"run_id"`
	Experiment   Experiment `json:"experiment"`
	RunIndex     int        `json:"run_index"`
	Status       Status     `json:"status"`
	Duration     Duration   `json:"duration"`
	Output       string     `json:"output,omitempty"`
	ErrorMessage string     `json:"error_message,omitempty"`
	ShuffleSeed  *int64     `json:"shuffle_seed,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
}

// Invocation captures the results and metadata from executing a single test command.
type Invocation struct {
	RunResults    []TestResult `json:"run_results"`
	PackageErrors []string     `json:"package_errors"`
	BuildErrors   []string     `json:"build_errors"`
	RaceReports   []string     `json:"race_reports"`
	Command       []string     `json:"command"`
	ExitCode      int          `json:"exit_code"`
	Duration      Duration     `json:"duration"`
}

// EnvFingerprint captures non-identifying runtime and repository characteristics.
// It intentionally excludes usernames, hostnames, and raw environment variables.
type EnvFingerprint struct {
	OS               string `json:"os"`
	Arch             string `json:"arch"`
	ToolchainVersion string `json:"toolchain_version"`
	CPUs             int    `json:"cpus"`
	GitCommit        string `json:"git_commit"`
	GitDirty         bool   `json:"git_dirty"`
	GoModHash        string `json:"go_mod_hash"`
	GoSumHash        string `json:"go_sum_hash"`
}

// Verdict summarizes the classification of a test across all observed runs.
type Verdict string

const (
	VerdictStable       Verdict = "stable"
	VerdictFlaky        Verdict = "flaky"
	VerdictBroken       Verdict = "broken"
	VerdictSkipped      Verdict = "skipped"
	VerdictInconclusive Verdict = "inconclusive"
)

// Valid reports whether v is a defined Verdict value.
func (v Verdict) Valid() bool {
	switch v {
	case VerdictStable, VerdictFlaky, VerdictBroken, VerdictSkipped, VerdictInconclusive:
		return true
	default:
		return false
	}
}

// TestSummary aggregates execution counts and the final verdict for one test.
type TestSummary struct {
	ID      TestID  `json:"id"`
	Passes  int     `json:"passes"`
	Fails   int     `json:"fails"`
	Skips   int     `json:"skips"`
	NotRun  int     `json:"not_run"`
	Verdict Verdict `json:"verdict"`
}

// Evidence records an observed fact derived directly from test executions.
type Evidence struct {
	Type       string     `json:"type"`
	Detail     string     `json:"detail"`
	Experiment Experiment `json:"experiment,omitempty"`
	Observed   int        `json:"observed"`
	Total      int        `json:"total"`
}

// Confidence expresses how strongly the supporting evidence backs a hypothesis.
type Confidence string

const (
	ConfidenceLow    Confidence = "low"
	ConfidenceMedium Confidence = "medium"
	ConfidenceHigh   Confidence = "high"
)

// Valid reports whether c is a defined Confidence value.
func (c Confidence) Valid() bool {
	switch c {
	case ConfidenceLow, ConfidenceMedium, ConfidenceHigh:
		return true
	default:
		return false
	}
}

// Hypothesis states a possible explanation linked to supporting evidence types.
type Hypothesis struct {
	Category      string     `json:"category"`
	Text          string     `json:"text"`
	Confidence    Confidence `json:"confidence"`
	EvidenceTypes []string   `json:"evidence_types"`
}

// Recommendation suggests a concrete follow-up action for investigating or fixing a test.
type Recommendation struct {
	Category string `json:"category"`
	Text     string `json:"text"`
}

// Finding separates observed facts (Evidence) from interpretations (Hypotheses)
// and suggested next steps (Recommendations) for a single test.
type Finding struct {
	ID              TestID           `json:"id"`
	Verdict         Verdict          `json:"verdict"`
	Evidence        []Evidence       `json:"evidence"`
	Hypotheses      []Hypothesis     `json:"hypotheses"`
	Recommendations []Recommendation `json:"recommendations"`
}

// ReportConfig captures the effective investigation settings recorded in a Report.
// Local filesystem paths (such as working dir and output path) are omitted to avoid
// leaking machine-specific details or usernames.
type ReportConfig struct {
	Framework      string   `json:"framework"`
	Runs           int      `json:"runs"`
	Timeout        Duration `json:"timeout"`
	TotalTimeout   Duration `json:"total_timeout,omitempty"`
	Formats        []string `json:"formats"`
	Run            string   `json:"run,omitempty"`
	NoRace         bool     `json:"no_race"`
	NoIsolate      bool     `json:"no_isolate"`
	NoShuffle      bool     `json:"no_shuffle"`
	ExperimentRuns int      `json:"experiment_runs"`
	Verbose        bool     `json:"verbose"`
	Patterns       []string `json:"patterns"`
}

// Report is the top-level deterministic JSON output produced by FlakeScope.
type Report struct {
	SchemaVersion string         `json:"schema_version"`
	ClientRunID   string         `json:"client_run_id"`
	StartedAt     time.Time      `json:"started_at"`
	FinishedAt    time.Time      `json:"finished_at"`
	Env           EnvFingerprint `json:"env"`
	Config        ReportConfig   `json:"config"`
	Summaries     []TestSummary  `json:"summaries"`
	Findings      []Finding      `json:"findings"`
	Warnings      []string       `json:"warnings"`
	Partial       bool           `json:"partial"`
}

// HasValidUUIDFormat reports whether s has the canonical 8-4-4-4-12 lowercase hex UUID layout.
func HasValidUUIDFormat(s string) bool {
	if len(s) != 36 {
		return false
	}
	parts := strings.Split(s, "-")
	if len(parts) != 5 {
		return false
	}
	lengths := [5]int{8, 4, 4, 4, 12}
	for i, part := range parts {
		if len(part) != lengths[i] {
			return false
		}
		for _, ch := range part {
			isDigit := ch >= '0' && ch <= '9'
			isLowerHex := ch >= 'a' && ch <= 'f'
			if !isDigit && !isLowerHex {
				return false
			}
		}
	}
	return true
}
