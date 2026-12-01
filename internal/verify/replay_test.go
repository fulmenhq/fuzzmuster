package verify

import (
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/records"
)

const (
	planSeeds  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	otherSeeds = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

func n(v int64) *int64 { return &v }

// clean is a complete replay of 12 cases with no failure.
func clean() CaseFacts {
	return CaseFacts{
		Result: "succeeded", Outcome: "cases_ran", Executions: 12,
		Cases: records.Cases{
			Expected: 12, SeedManifestDigest: planSeeds, Evidence: "per_case",
			Run: n(12), Failed: n(0), Complete: true, Failures: []records.ReplayFailure{},
		},
		PlanCases: 12, PlanSeeds: planSeeds,
	}
}

func fails(k int, label string) []records.ReplayFailure {
	out := make([]records.ReplayFailure, k)
	for i := range out {
		out[i] = records.ReplayFailure{Kind: "fail", Label: label}
	}
	return out
}

// Each case changes one thing from clean; want says whether the attempt is
// consistent with the plan and with itself.
func TestCasesConsistent(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(f *CaseFacts)
		want bool
	}{
		"clean": {func(f *CaseFacts) {}, true},

		// expected is held to the plan.
		"expected differs from plan": {func(f *CaseFacts) { f.Cases.Expected = 11 }, false},
		"expected differs from plan, counts agree with it": {func(f *CaseFacts) {
			f.Cases.Expected, f.Cases.Run, f.Executions = 11, n(11), 11
		}, false},

		// run and failed exist exactly with per-case evidence.
		"per_case without run":       {func(f *CaseFacts) { f.Cases.Run = nil }, false},
		"per_case without failed":    {func(f *CaseFacts) { f.Cases.Failed = nil }, false},
		"unavailable with run":       {func(f *CaseFacts) { unavailable(f); f.Cases.Run = n(12) }, false},
		"unavailable with failed":    {func(f *CaseFacts) { unavailable(f); f.Cases.Failed = n(0) }, false},
		"unavailable, consistent":    {func(f *CaseFacts) { unavailable(f) }, true},
		"failed above run":           {func(f *CaseFacts) { f.Cases.Failed = n(13); f.Cases.Failures = fails(13, "") }, false},
		"failed equal to run":        {func(f *CaseFacts) { f.Cases.Failed = n(12); f.Cases.Failures = fails(12, "") }, true},
		"executions differ from run": {func(f *CaseFacts) { f.Executions = 11 }, false},
		"unavailable, executions not 0": {func(f *CaseFacts) {
			unavailable(f)
			f.Executions = 1
		}, false},

		// fail entries number min(failed, 1000).
		"one failure listed":          {func(f *CaseFacts) { f.Cases.Failed = n(1); f.Cases.Failures = fails(1, "seed#3") }, true},
		"failure not listed":          {func(f *CaseFacts) { f.Cases.Failed = n(1) }, false},
		"failure listed, none failed": {func(f *CaseFacts) { f.Cases.Failures = fails(1, "") }, false},
		"too few entries":             {func(f *CaseFacts) { f.Cases.Failed = n(3); f.Cases.Failures = fails(2, "") }, false},
		"capped at 1000": {func(f *CaseFacts) {
			big(f, 5000)
			f.Cases.Failures = fails(1000, "")
		}, true},
		"cap needs 1000 entries": {func(f *CaseFacts) {
			big(f, 5000)
			f.Cases.Failures = fails(999, "")
		}, false},
		"above the cap": {func(f *CaseFacts) {
			big(f, 5000)
			f.Cases.Failures = fails(1001, "")
		}, false},

		// Unavailable evidence: at most one fail entry, unlabelled.
		"unavailable, one fail entry": {func(f *CaseFacts) {
			unavailable(f)
			f.Cases.Failures = fails(1, "")
		}, true},
		"unavailable, two fail entries": {func(f *CaseFacts) {
			unavailable(f)
			f.Cases.Failures = fails(2, "")
		}, false},
		"unavailable, labelled fail entry": {func(f *CaseFacts) {
			unavailable(f)
			f.Cases.Failures = fails(1, "seed#0")
		}, false},

		// Outcomes: each has one result, and deadline/interrupt entries match.
		"unknown outcome":      {func(f *CaseFacts) { f.Outcome = "budget_reached" }, false},
		"cases_ran but failed": {func(f *CaseFacts) { f.Result = "failed"; f.Cases.Complete = false }, false},
		"deadline":             {func(f *CaseFacts) { stopped(f, "failed", "deadline", "deadline") }, true},
		"deadline without entry": {func(f *CaseFacts) {
			stopped(f, "failed", "deadline", "deadline")
			f.Cases.Failures = nil
		}, false},
		"deadline entry, other outcome": {func(f *CaseFacts) {
			stopped(f, "failed", "harness_aborted", "deadline")
			f.Cases.Failed = n(1)
			f.Cases.Failures = append(f.Cases.Failures, fails(1, "")...)
		}, false},
		"interrupted":                 {func(f *CaseFacts) { stopped(f, "cancelled", "interrupted", "interrupt") }, true},
		"interrupted, wrong result":   {func(f *CaseFacts) { stopped(f, "failed", "interrupted", "interrupt") }, false},
		"interrupt entry on deadline": {func(f *CaseFacts) { stopped(f, "failed", "deadline", "interrupt") }, false},
		"two in-flight entries": {func(f *CaseFacts) {
			stopped(f, "failed", "deadline", "deadline")
			f.Cases.Failures = append(f.Cases.Failures, records.ReplayFailure{Kind: "deadline"})
		}, false},
		"host lost": {func(f *CaseFacts) {
			f.Result, f.Outcome, f.Cases.Complete = "abandoned", "host_lost", false
			f.Cases.Run, f.Executions = n(4), 4
		}, true},

		// Outcomes that constrain the counts.
		"case_count_differs, short": {func(f *CaseFacts) { short(f, 10) }, true},
		"case_count_differs, over":  {func(f *CaseFacts) { short(f, 14) }, true},
		"case_count_differs, equal": {func(f *CaseFacts) { short(f, 12) }, false},
		"cases_ran, short":          {func(f *CaseFacts) { f.Cases.Run, f.Executions = n(10), 10 }, false},
		"evidence_unavailable with per-case evidence": {func(f *CaseFacts) {
			f.Outcome, f.Cases.Complete = "evidence_unavailable", false
		}, false},
		"harness_aborted": {func(f *CaseFacts) {
			f.Result, f.Outcome, f.Cases.Complete = "failed", "harness_aborted", false
			f.Cases.Run, f.Cases.Failed, f.Executions, f.Cases.Failures = n(2), n(1), 2, fails(1, "")
		}, true},
		"harness_aborted without a fail entry": {func(f *CaseFacts) {
			f.Result, f.Outcome, f.Cases.Complete = "failed", "harness_aborted", false
			f.Cases.Run, f.Executions = n(2), 2
		}, false},

		// Seeds: a differing digest is seeds_changed, and only then.
		"seeds_changed": {func(f *CaseFacts) {
			f.Result, f.Outcome, f.Cases.Complete, f.Cases.SeedManifestDigest = "failed", "seeds_changed", false, otherSeeds
		}, true},
		"seeds_changed with matching seeds": {func(f *CaseFacts) {
			f.Result, f.Outcome, f.Cases.Complete = "failed", "seeds_changed", false
		}, false},
		"seeds differ, other outcome": {func(f *CaseFacts) {
			f.Cases.SeedManifestDigest, f.Cases.Complete = otherSeeds, false
		}, false},
		"seeds differ, complete claimed": {func(f *CaseFacts) { f.Cases.SeedManifestDigest = otherSeeds }, false},

		// complete is derived, never trusted.
		"complete claimed false": {func(f *CaseFacts) { f.Cases.Complete = false }, false},
		"complete claimed on short count": {func(f *CaseFacts) {
			short(f, 10)
			f.Cases.Complete = true
		}, false},
		"complete claimed without evidence": {func(f *CaseFacts) {
			unavailable(f)
			f.Cases.Complete = true
		}, false},
		"complete claimed on deadline": {func(f *CaseFacts) {
			stopped(f, "failed", "deadline", "deadline")
			f.Cases.Complete = true
		}, false},
		// Each outcome rule on its own: complete agrees with the counts, and
		// only the outcome is wrong.
		"cases_ran, short, not complete": {func(f *CaseFacts) {
			f.Cases.Run, f.Executions, f.Cases.Complete = n(10), 10, false
		}, false},
		"case_count_differs, equal, complete": {func(f *CaseFacts) { f.Outcome = "case_count_differs" }, false},
		"evidence_unavailable with per-case evidence, complete": {func(f *CaseFacts) {
			f.Outcome = "evidence_unavailable"
		}, false},
		"harness_aborted on the last case": {func(f *CaseFacts) {
			f.Result, f.Outcome, f.Cases.Complete = "failed", "harness_aborted", false
			f.Cases.Failed, f.Cases.Failures = n(1), fails(1, "seed#11")
		}, true},
		"harness_aborted on the last case, complete claimed": {func(f *CaseFacts) {
			f.Result, f.Outcome = "failed", "harness_aborted"
			f.Cases.Failed, f.Cases.Failures = n(1), fails(1, "seed#11")
		}, false},
		"host lost after every case, complete claimed": {func(f *CaseFacts) {
			f.Result, f.Outcome = "abandoned", "host_lost"
		}, false},
		"complete with failures": {func(f *CaseFacts) {
			f.Cases.Failed, f.Cases.Failures = n(2), fails(2, "")
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := clean()
			tc.edit(&f)
			if got := CasesConsistent(f); got != tc.want {
				t.Fatalf("CasesConsistent = %t, want %t (%+v)", got, tc.want, f.Cases)
			}
		})
	}
}

func unavailable(f *CaseFacts) {
	f.Outcome, f.Executions = "evidence_unavailable", 0
	f.Cases.Evidence, f.Cases.Run, f.Cases.Failed, f.Cases.Complete = "unavailable", nil, nil, false
}

func stopped(f *CaseFacts, result, outcome, kind string) {
	f.Result, f.Outcome, f.Cases.Complete = result, outcome, false
	f.Cases.Run, f.Executions = n(7), 7
	f.Cases.Failures = []records.ReplayFailure{{Kind: kind, Label: "seed#7"}}
}

func short(f *CaseFacts, run int64) {
	f.Outcome, f.Cases.Complete = "case_count_differs", false
	f.Cases.Run, f.Executions = n(run), run
}

func big(f *CaseFacts, k int64) {
	f.PlanCases, f.Cases.Expected = 6000, 6000
	f.Cases.Run, f.Executions, f.Cases.Failed = n(6000), 6000, n(k)
}
