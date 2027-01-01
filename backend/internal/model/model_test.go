package model_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"backend/internal/model"
)

func sampleReport(tz *time.Location) model.Report {
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC).In(tz)
	finish := time.Date(2027, 1, 1, 10, 2, 15, 500000000, time.UTC).In(tz)

	return model.Report{
		SchemaVersion: model.SchemaVersion,
		ClientRunID:   "550e8400-e29b-41d4-a716-446655440000",
		StartedAt:     start,
		FinishedAt:    finish,
		Env: model.EnvFingerprint{
			OS:               "linux",
			Arch:             "amd64",
			ToolchainVersion: "go1.26.4",
			CPUs:             8,
			GitCommit:        "abc123def456",
			GitDirty:         false,
			GoModHash:        "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			GoSumHash:        "",
		},
		Config: model.ReportConfig{
			Framework:      "go",
			Runs:           10,
			Timeout:        model.Duration(10 * time.Minute),
			TotalTimeout:   model.Duration(30 * time.Minute),
			Formats:        []string{"md", "json"},
			Run:            "^TestA",
			NoRace:         false,
			NoIsolate:      false,
			NoShuffle:      false,
			ExperimentRuns: 20,
			Verbose:        false,
			Patterns:       []string{"./pkg/b/...", "./pkg/a/..."},
		},
		Summaries: []model.TestSummary{
			{
				ID:      model.TestID{Framework: "go", Package: "example.com/pkg/b", Name: "TestB"},
				Passes:  10,
				Fails:   0,
				Skips:   0,
				NotRun:  0,
				Verdict: model.VerdictStable,
			},
			{
				ID:      model.TestID{Framework: "go", Package: "example.com/pkg/a", Name: "TestA/case_1"},
				Passes:  7,
				Fails:   3,
				Skips:   0,
				NotRun:  0,
				Verdict: model.VerdictFlaky,
			},
		},
		Findings: []model.Finding{
			{
				ID:      model.TestID{Framework: "go", Package: "example.com/pkg/a", Name: "TestA/case_1"},
				Verdict: model.VerdictFlaky,
				Evidence: []model.Evidence{
					{
						Type:       "shuffle_failure_rate",
						Detail:     "failed when run in shuffled order",
						Experiment: model.ExperimentShuffle,
						Observed:   4,
						Total:      20,
					},
					{
						Type:       "baseline_mixed_results",
						Detail:     "passed 7/10 and failed 3/10 on identical code",
						Experiment: model.ExperimentBaseline,
						Observed:   3,
						Total:      10,
					},
				},
				Hypotheses: []model.Hypothesis{
					{
						Category:      "order_dependence",
						Text:          "Test may rely on state left behind by another test.",
						Confidence:    model.ConfidenceMedium,
						EvidenceTypes: []string{"shuffle_failure_rate", "baseline_mixed_results"},
					},
				},
				Recommendations: []model.Recommendation{
					{
						Category: "isolation",
						Text:     "Reset shared package state in t.Cleanup.",
					},
				},
			},
		},
		Warnings: []string{"warning b", "warning a"},
		Partial:  false,
	}
}

func TestEnumValidation(t *testing.T) {
	statusTests := []struct {
		v    model.Status
		want bool
	}{
		{model.StatusPass, true},
		{model.StatusFail, true},
		{model.StatusSkip, true},
		{model.StatusTimeout, true},
		{model.StatusPanic, true},
		{model.StatusNotRun, true},
		{model.Status("unknown"), false},
		{model.Status(""), false},
	}
	for _, tc := range statusTests {
		if got := tc.v.Valid(); got != tc.want {
			t.Errorf("Status(%q).Valid() = %v, want %v", tc.v, got, tc.want)
		}
	}

	expTests := []struct {
		v    model.Experiment
		want bool
	}{
		{model.ExperimentBaseline, true},
		{model.ExperimentIsolated, true},
		{model.ExperimentRace, true},
		{model.ExperimentShuffle, true},
		{model.Experiment("stress"), false},
	}
	for _, tc := range expTests {
		if got := tc.v.Valid(); got != tc.want {
			t.Errorf("Experiment(%q).Valid() = %v, want %v", tc.v, got, tc.want)
		}
	}

	verdictTests := []struct {
		v    model.Verdict
		want bool
	}{
		{model.VerdictStable, true},
		{model.VerdictFlaky, true},
		{model.VerdictBroken, true},
		{model.VerdictSkipped, true},
		{model.VerdictInconclusive, true},
		{model.Verdict("maybe"), false},
	}
	for _, tc := range verdictTests {
		if got := tc.v.Valid(); got != tc.want {
			t.Errorf("Verdict(%q).Valid() = %v, want %v", tc.v, got, tc.want)
		}
	}

	confTests := []struct {
		v    model.Confidence
		want bool
	}{
		{model.ConfidenceLow, true},
		{model.ConfidenceMedium, true},
		{model.ConfidenceHigh, true},
		{model.Confidence("certain"), false},
	}
	for _, tc := range confTests {
		if got := tc.v.Valid(); got != tc.want {
			t.Errorf("Confidence(%q).Valid() = %v, want %v", tc.v, got, tc.want)
		}
	}
}

func TestUUIDAndTestIDHelpers(t *testing.T) {
	uuidTests := []struct {
		s    string
		want bool
	}{
		{"550e8400-e29b-41d4-a716-446655440000", true},
		{"550E8400-E29B-41D4-A716-446655440000", false},
		{"not-a-uuid", false},
		{"550e8400e29b41d4a716446655440000", false},
		{"550e8400-e29b-41d4-a716-44665544000g", false},
	}
	for _, tc := range uuidTests {
		if got := model.HasValidUUIDFormat(tc.s); got != tc.want {
			t.Errorf("HasValidUUIDFormat(%q) = %v, want %v", tc.s, got, tc.want)
		}
	}

	id := model.TestID{Framework: "go", Package: "example.com/pkg", Name: "TestA/case_1"}
	if got, want := id.String(), "go:example.com/pkg::TestA/case_1"; got != want {
		t.Errorf("TestID.String() = %q, want %q", got, want)
	}
}

func TestDurationJSON(t *testing.T) {
	d := model.Duration(12500 * time.Microsecond)
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshal duration: %v", err)
	}
	if string(raw) != `"12.5ms"` {
		t.Fatalf("marshaled duration = %s, want \"12.5ms\"", raw)
	}

	var got model.Duration
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal duration: %v", err)
	}
	if got != d || got.Std() != 12500*time.Microsecond {
		t.Fatalf("got %s, want %s", got, d)
	}

	badInputs := []string{`123`, `"not-a-duration"`, `{}`}
	for _, in := range badInputs {
		var dst model.Duration
		if err := json.Unmarshal([]byte(in), &dst); err == nil {
			t.Errorf("expected error unmarshaling %s into Duration", in)
		}
	}
}

func TestReportJSONRoundTrip(t *testing.T) {
	orig := sampleReport(time.UTC)
	data, err := model.MarshalCanonical(orig)
	if err != nil {
		t.Fatalf("MarshalCanonical: %v", err)
	}

	var decoded model.Report
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	reencoded, err := model.MarshalCanonical(decoded)
	if err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	if !bytes.Equal(data, reencoded) {
		t.Fatalf("round-trip mismatch:\nbefore: %s\nafter:  %s", data, reencoded)
	}

	if decoded.Findings[0].ID.Name != "TestA/case_1" {
		t.Errorf("subtest name = %q, want %q", decoded.Findings[0].ID.Name, "TestA/case_1")
	}
}

func TestReportDeterministicSerializationAndImmutability(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+30*60)
	a := sampleReport(time.UTC)
	b := sampleReport(ist)

	// Reverse slice orders on b; output bytes must still match a identically.
	slices.Reverse(b.Config.Formats)
	slices.Reverse(b.Config.Patterns)
	slices.Reverse(b.Summaries)
	slices.Reverse(b.Warnings)
	slices.Reverse(b.Findings[0].Evidence)
	slices.Reverse(b.Findings[0].Hypotheses[0].EvidenceTypes)

	bytesA, err := model.MarshalCanonical(a)
	if err != nil {
		t.Fatalf("marshal a: %v", err)
	}
	bytesB, err := model.MarshalCanonical(b)
	if err != nil {
		t.Fatalf("marshal b: %v", err)
	}
	if !bytes.Equal(bytesA, bytesB) {
		t.Fatalf("expected identical bytes:\nA: %s\nB: %s", bytesA, bytesB)
	}

	// Plain json.Marshal must also produce the exact same bytes via MarshalJSON.
	plainB, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("json.Marshal b: %v", err)
	}
	if !bytes.Equal(bytesA, plainB) {
		t.Fatalf("expected json.Marshal to match MarshalCanonical:\ncanon: %s\nplain: %s", bytesA, plainB)
	}

	// Confirm caller's input slices were not mutated by normalization.
	if a.Summaries[0].ID.Name != "TestB" {
		t.Errorf("input Summaries was mutated: first element is %q, want TestB", a.Summaries[0].ID.Name)
	}
	if a.Warnings[0] != "warning b" {
		t.Errorf("input Warnings was mutated: first element is %q, want %q", a.Warnings[0], "warning b")
	}
}

func TestReportNilSlicesSerializeAsEmptyArrays(t *testing.T) {
	r := model.Report{
		SchemaVersion: model.SchemaVersion,
		ClientRunID:   "550e8400-e29b-41d4-a716-446655440000",
		StartedAt:     time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		FinishedAt:    time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC),
	}

	raw, err := model.MarshalCanonical(r)
	if err != nil {
		t.Fatalf("MarshalCanonical: %v", err)
	}

	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal to map: %v", err)
	}
	for _, key := range []string{"summaries", "findings", "warnings"} {
		arr, ok := m[key].([]any)
		if !ok {
			t.Errorf("field %q serialized as %T (%v), want empty JSON array", key, m[key], m[key])
			continue
		}
		if len(arr) != 0 {
			t.Errorf("field %q len = %d, want 0", key, len(arr))
		}
	}
}

func TestInvocationRoundTripAndShuffleSeed(t *testing.T) {
	zeroSeed := int64(0)
	t0 := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	inv := model.Invocation{
		RunResults: []model.TestResult{
			{
				ID:          model.TestID{Framework: "go", Package: "example.com/pkg", Name: "TestB"},
				RunID:       "r2",
				Experiment:  model.ExperimentShuffle,
				RunIndex:    1,
				Status:      model.StatusPass,
				Duration:    model.Duration(5 * time.Millisecond),
				ShuffleSeed: &zeroSeed,
				StartedAt:   t0,
			},
			{
				ID:           model.TestID{Framework: "go", Package: "example.com/pkg", Name: "TestA/sub"},
				RunID:        "r1",
				Experiment:   model.ExperimentBaseline,
				RunIndex:     0,
				Status:       model.StatusFail,
				Duration:     model.Duration(10 * time.Millisecond),
				ErrorMessage: "assertion failed",
				StartedAt:    t0,
			},
		},
		PackageErrors: []string{"pkg err b", "pkg err a"},
		BuildErrors:   nil,
		RaceReports:   []string{"race 2", "race 1"},
		Command:       []string{"go", "test", "-json", "./..."},
		ExitCode:      1,
		Duration:      model.Duration(20 * time.Millisecond),
	}

	raw, err := json.Marshal(inv)
	if err != nil {
		t.Fatalf("marshal invocation: %v", err)
	}

	var decoded model.Invocation
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal invocation: %v", err)
	}

	// Verify deterministic sorting put TestA/sub before TestB.
	if decoded.RunResults[0].ID.Name != "TestA/sub" {
		t.Errorf("first result = %q, want TestA/sub", decoded.RunResults[0].ID.Name)
	}
	if decoded.RunResults[0].ShuffleSeed != nil {
		t.Errorf("expected nil ShuffleSeed on baseline result, got %v", *decoded.RunResults[0].ShuffleSeed)
	}
	if decoded.RunResults[1].ShuffleSeed == nil || *decoded.RunResults[1].ShuffleSeed != 0 {
		t.Errorf("expected ShuffleSeed=0 to round-trip, got %v", decoded.RunResults[1].ShuffleSeed)
	}
	if !reflect.DeepEqual(decoded.PackageErrors, []string{"pkg err a", "pkg err b"}) {
		t.Errorf("PackageErrors = %v, want sorted", decoded.PackageErrors)
	}
	if decoded.BuildErrors == nil || len(decoded.BuildErrors) != 0 {
		t.Errorf("BuildErrors = %#v, want non-nil empty slice", decoded.BuildErrors)
	}
	if !reflect.DeepEqual(decoded.Command, []string{"go", "test", "-json", "./..."}) {
		t.Errorf("Command order changed: %v", decoded.Command)
	}
}

func TestReportGoldenFile(t *testing.T) {
	got, err := model.MarshalCanonicalIndent(sampleReport(time.UTC))
	if err != nil {
		t.Fatalf("MarshalCanonicalIndent: %v", err)
	}
	got = append(got, '\n')

	goldenPath := filepath.Join("testdata", "report.golden.json")
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden file %s: %v", goldenPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("golden file mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestReportSchemaMatchesSerializedKeys(t *testing.T) {
	schemaRaw, err := os.ReadFile("report.schema.json")
	if err != nil {
		t.Fatalf("read report.schema.json: %v", err)
	}

	var schema struct {
		Required   []string       `json:"required"`
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		t.Fatalf("parse report.schema.json: %v", err)
	}

	reportRaw, err := model.MarshalCanonical(sampleReport(time.UTC))
	if err != nil {
		t.Fatalf("MarshalCanonical: %v", err)
	}
	var reportObj map[string]any
	if err := json.Unmarshal(reportRaw, &reportObj); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}

	for _, req := range schema.Required {
		if _, ok := reportObj[req]; !ok {
			t.Errorf("required schema key %q missing from serialized Report", req)
		}
	}
	for key := range reportObj {
		if _, ok := schema.Properties[key]; !ok {
			t.Errorf("serialized Report key %q missing from schema properties", key)
		}
	}
}
