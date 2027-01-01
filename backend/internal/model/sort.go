package model

import (
	"cmp"
	"encoding/json"
	"slices"
)

// CompareTestID defines the canonical ordering of TestID values:
// Framework, then Package, then Name.
func CompareTestID(a, b TestID) int {
	return cmp.Or(
		cmp.Compare(a.Framework, b.Framework),
		cmp.Compare(a.Package, b.Package),
		cmp.Compare(a.Name, b.Name),
	)
}

// Normalized returns a copy of inv with UTC timestamps, non-nil empty slices,
// and deterministically sorted slices. The receiver is not modified.
func (inv Invocation) Normalized() Invocation {
	out := inv
	out.RunResults = normalizeTestResults(inv.RunResults)
	out.PackageErrors = sortedStringSlice(inv.PackageErrors)
	out.BuildErrors = sortedStringSlice(inv.BuildErrors)
	out.RaceReports = sortedStringSlice(inv.RaceReports)
	out.Command = nonNilStrings(inv.Command)
	return out
}

// MarshalJSON guarantees deterministic byte output for Invocation without mutating it.
func (inv Invocation) MarshalJSON() ([]byte, error) {
	type invocationAlias Invocation
	return json.Marshal(invocationAlias(inv.Normalized()))
}

// Normalized returns a copy of r with UTC timestamps, non-nil empty slices,
// and deterministically sorted slices. The receiver is not modified.
func (r Report) Normalized() Report {
	out := r
	out.StartedAt = r.StartedAt.UTC()
	out.FinishedAt = r.FinishedAt.UTC()
	out.Config = normalizeConfig(r.Config)
	out.Summaries = normalizeSummaries(r.Summaries)
	out.Findings = normalizeFindings(r.Findings)
	out.Warnings = sortedStringSlice(r.Warnings)
	return out
}

// MarshalJSON guarantees deterministic byte output for Report without mutating it.
func (r Report) MarshalJSON() ([]byte, error) {
	type reportAlias Report
	return json.Marshal(reportAlias(r.Normalized()))
}

// MarshalCanonical serializes r as compact deterministic JSON.
func MarshalCanonical(r Report) ([]byte, error) {
	type reportAlias Report
	return json.Marshal(reportAlias(r.Normalized()))
}

// MarshalCanonicalIndent serializes r as pretty-printed deterministic JSON (two-space indent).
func MarshalCanonicalIndent(r Report) ([]byte, error) {
	type reportAlias Report
	return json.MarshalIndent(reportAlias(r.Normalized()), "", "  ")
}

func normalizeConfig(c ReportConfig) ReportConfig {
	out := c
	out.Formats = sortedStringSlice(c.Formats)
	out.Patterns = sortedStringSlice(c.Patterns)
	return out
}

func normalizeTestResults(in []TestResult) []TestResult {
	out := make([]TestResult, len(in))
	for i, res := range in {
		cp := res
		cp.StartedAt = res.StartedAt.UTC()
		if res.ShuffleSeed != nil {
			seed := *res.ShuffleSeed
			cp.ShuffleSeed = &seed
		}
		out[i] = cp
	}
	slices.SortFunc(out, func(a, b TestResult) int {
		return cmp.Or(
			CompareTestID(a.ID, b.ID),
			cmp.Compare(a.Experiment, b.Experiment),
			cmp.Compare(a.RunIndex, b.RunIndex),
			cmp.Compare(a.RunID, b.RunID),
			cmp.Compare(a.StartedAt.UnixNano(), b.StartedAt.UnixNano()),
			cmp.Compare(a.Status, b.Status),
		)
	})
	return out
}

func normalizeSummaries(in []TestSummary) []TestSummary {
	out := slices.Clone(in)
	if out == nil {
		return []TestSummary{}
	}
	slices.SortFunc(out, func(a, b TestSummary) int {
		return cmp.Or(
			CompareTestID(a.ID, b.ID),
			cmp.Compare(a.Verdict, b.Verdict),
			cmp.Compare(a.Fails, b.Fails),
			cmp.Compare(a.Passes, b.Passes),
			cmp.Compare(a.Skips, b.Skips),
			cmp.Compare(a.NotRun, b.NotRun),
		)
	})
	return out
}

func normalizeFindings(in []Finding) []Finding {
	out := make([]Finding, len(in))
	for i, f := range in {
		out[i] = Finding{
			ID:              f.ID,
			Verdict:         f.Verdict,
			Evidence:        normalizeEvidence(f.Evidence),
			Hypotheses:      normalizeHypotheses(f.Hypotheses),
			Recommendations: normalizeRecommendations(f.Recommendations),
		}
	}
	slices.SortFunc(out, func(a, b Finding) int {
		return cmp.Or(
			CompareTestID(a.ID, b.ID),
			cmp.Compare(a.Verdict, b.Verdict),
		)
	})
	return out
}

func normalizeEvidence(in []Evidence) []Evidence {
	out := slices.Clone(in)
	if out == nil {
		return []Evidence{}
	}
	slices.SortFunc(out, func(a, b Evidence) int {
		return cmp.Or(
			cmp.Compare(a.Type, b.Type),
			cmp.Compare(a.Experiment, b.Experiment),
			cmp.Compare(a.Detail, b.Detail),
			cmp.Compare(a.Observed, b.Observed),
			cmp.Compare(a.Total, b.Total),
		)
	})
	return out
}

func normalizeHypotheses(in []Hypothesis) []Hypothesis {
	out := make([]Hypothesis, len(in))
	for i, h := range in {
		out[i] = Hypothesis{
			Category:      h.Category,
			Text:          h.Text,
			Confidence:    h.Confidence,
			EvidenceTypes: sortedStringSlice(h.EvidenceTypes),
		}
	}
	slices.SortFunc(out, func(a, b Hypothesis) int {
		return cmp.Or(
			cmp.Compare(a.Category, b.Category),
			cmp.Compare(confidenceRank(a.Confidence), confidenceRank(b.Confidence)),
			cmp.Compare(a.Text, b.Text),
		)
	})
	return out
}

func confidenceRank(c Confidence) int {
	switch c {
	case ConfidenceHigh:
		return 0
	case ConfidenceMedium:
		return 1
	case ConfidenceLow:
		return 2
	default:
		return 3
	}
}

func normalizeRecommendations(in []Recommendation) []Recommendation {
	out := slices.Clone(in)
	if out == nil {
		return []Recommendation{}
	}
	slices.SortFunc(out, func(a, b Recommendation) int {
		return cmp.Or(
			cmp.Compare(a.Category, b.Category),
			cmp.Compare(a.Text, b.Text),
		)
	})
	return out
}

func sortedStringSlice(in []string) []string {
	out := nonNilStrings(in)
	slices.Sort(out)
	return out
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}
