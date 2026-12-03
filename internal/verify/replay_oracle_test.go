package verify

import (
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// independentOracle is an independent model of check 11 for replay attempts, written
// by a reviewer from records-v0 "## Replay", not from replay.go. Each clause
// below is one sentence of that section. It is a cross-check, not a fixture:
// the test enumerates attempt shapes and asserts that CasesConsistent and the
// oracle agree on every one.
func independentOracle(f CaseFacts) bool {
	c := f.Cases
	perCase := c.Evidence == "per_case"
	table := map[string][2]string{ // outcome -> result, in-flight kind
		"cases_ran": {"succeeded", ""}, "case_count_differs": {"succeeded", ""},
		"evidence_unavailable": {"succeeded", ""}, "harness_aborted": {"failed", ""},
		"seeds_changed": {"failed", ""}, "host_lost": {"abandoned", ""},
		"deadline": {"failed", "deadline"}, "interrupted": {"cancelled", "interrupt"},
	}
	var nfail, ndead, nint, nlabelledFail int
	for _, e := range c.Failures {
		switch e.Kind {
		case "fail":
			nfail++
			if e.Label != "" {
				nlabelledFail++
			}
		case "deadline":
			ndead++
		case "interrupt":
			nint++
		}
	}
	seedsOK := c.SeedManifestDigest == f.PlanSeeds
	switch {
	case c.Expected != f.PlanCases:
		return false
	case perCase && (c.Run == nil || c.Failed == nil):
		return false
	case !perCase && (c.Run != nil || c.Failed != nil):
		return false
	case perCase && *c.Failed > *c.Run:
		return false
	case perCase && f.Executions != *c.Run:
		return false
	case !perCase && f.Executions != 0:
		return false
	case ndead+nint > 1:
		return false
	case perCase && int64(nfail) != min(*c.Failed, 1000):
		return false
	case !perCase && nfail > 1:
		return false
	case !perCase && nlabelledFail > 0:
		return false
	}
	row, ok := table[f.Outcome]
	if !ok || row[0] != f.Result {
		return false
	}
	wantKind := row[1]
	if (wantKind == "deadline") != (ndead == 1) || (wantKind == "interrupt") != (nint == 1) {
		return false
	}
	// seeds_changed exactly when the reported digest differs
	if seedsOK == (f.Outcome == "seeds_changed") {
		return false
	}
	switch f.Outcome {
	case "cases_ran":
		if !perCase || *c.Run != c.Expected {
			return false
		}
	case "case_count_differs":
		if !perCase || *c.Run == c.Expected {
			return false
		}
	case "evidence_unavailable":
		if perCase {
			return false
		}
	case "harness_aborted":
		if nfail < 1 {
			return false
		}
	}
	complete := f.Result == "succeeded" && perCase && seedsOK && *c.Run == c.Expected
	return c.Complete == complete
}

func TestDRCasesConsistentAgainstOracle(t *testing.T) {
	if testing.Short() {
		t.Skip("enumerates about 9.4 million attempt shapes")
	}
	const exp, seedsP = int64(12), planSeeds
	outcomes := []string{"cases_ran", "case_count_differs", "evidence_unavailable", "harness_aborted",
		"seeds_changed", "host_lost", "deadline", "interrupted", "bogus", ""}
	results := []string{"succeeded", "failed", "cancelled", "abandoned", "not_started"}
	inflight := [][]string{nil, {"deadline"}, {"interrupt"}, {"deadline", "deadline"}, {"deadline", "interrupt"}, {"interrupt", "interrupt"}}
	runs := []int64{0, 1, 11, 12, 13}
	var total, agree, trueCount int
	for _, planCases := range []int64{12, 13} {
		for _, ev := range []string{"per_case", "unavailable", "weird"} {
			for presence := 0; presence < 4; presence++ { // run, failed present?
				for _, run := range runs {
					for _, failedOff := range []int64{-100, 0, 1, 1000, 2000} { // -100: failed=run
						for _, execOff := range []int64{0, 1} {
							for _, extra := range []int{-1, 0, 1, 2} { // fail entries relative to expected count
								for _, ifl := range inflight {
									for _, outcome := range outcomes {
										for _, result := range results {
											for _, same := range []bool{true, false} {
												for _, complete := range []bool{true, false} {
													for _, label := range []bool{false, true} {
														failed := failedOff
														if failedOff == -100 {
															failed = run
														}
														cs := records.Cases{Expected: exp, Evidence: ev, Complete: complete,
															SeedManifestDigest: seedsP, Failures: []records.ReplayFailure{}}
														if !same {
															cs.SeedManifestDigest = otherSeeds
														}
														if presence&1 != 0 {
															r := run
															cs.Run = &r
														}
														if presence&2 != 0 {
															fv := failed
															cs.Failed = &fv
														}
														k := failed
														if ev != "per_case" {
															k = 0
														}
														if k > 1000 {
															k = 1000
														}
														k += int64(extra)
														if k < 0 {
															continue
														}
														lbl := ""
														if label {
															lbl = "seed#3"
														}
														for i := int64(0); i < k; i++ {
															cs.Failures = append(cs.Failures, records.ReplayFailure{Kind: "fail", Label: lbl})
														}
														for _, kd := range ifl {
															cs.Failures = append(cs.Failures, records.ReplayFailure{Kind: kd})
														}
														facts := CaseFacts{Result: result, Outcome: outcome, Executions: run + execOff,
															Cases: cs, PlanCases: planCases, PlanSeeds: seedsP}
														if ev != "per_case" {
															facts.Executions = execOff
														}
														total++
														got, want := CasesConsistent(facts), independentOracle(facts)
														if want {
															trueCount++
														}
														if got == want {
															agree++
														} else if total-agree < 6 {
															t.Errorf("DISAGREE got=%v oracle=%v facts=%+v cases=%+v run=%v failed=%v nfail=%d ifl=%v",
																got, want, facts, cs, cs.Run, cs.Failed, len(cs.Failures), ifl)
														}
													}
												}
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
	t.Logf("cases=%d agree=%d oracle-true=%d", total, agree, trueCount)
	if agree != total {
		t.Fatalf("%d disagreements", total-agree)
	}
}
