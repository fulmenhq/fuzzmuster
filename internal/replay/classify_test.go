package replay

import (
	"strconv"
	"strings"
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/verify"
)

const (
	planDigest  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	otherDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

// wantRow is the design's outcome table (§ Counting cases), transcribed row
// by row and kept separate from Classify: the first row that applies.
func wantRow(f Facts) string {
	ranToEnd := !f.Signaled && f.Stop == StopNone &&
		((f.Final == FinalPass && f.ExitCode == 0) || (f.Final == FinalFail && f.ExitCode == 1))
	inFlight := len(f.Running) > 0
	explainedFail := f.Failed > 0
	entryFailUnexplained := ranToEnd && !explainedFail && (f.EntryVerdict == "FAIL" || f.Final == FinalFail)
	switch {
	case f.SeedsBefore != f.PlanSeeds || f.SeedsAfter != f.PlanSeeds: // 1
		return "seeds_changed"
	case f.Stop == StopInterrupt: // 2
		return "interrupted"
	case f.Stop == StopDeadline: // 3
		return "deadline"
	case !ranToEnd && (inFlight || f.LastCaseFail): // 4
		return "harness_aborted"
	case !ranToEnd, entryFailUnexplained, f.Unavailable, len(f.Running) > 1: // 5
		return "evidence_unavailable"
	case f.Run == f.Expected: // 6
		return "cases_ran"
	default: // 7
		return "case_count_differs"
	}
}

// Every combination of the facts gives an attempt that verify's check 11
// accepts, on the row the design's table names.
func TestClassifyAllFacts(t *testing.T) {
	const expected = 3
	type counts struct{ run, failed int64 }
	var n int
	for _, before := range []string{planDigest, otherDigest} {
		for _, after := range []string{planDigest, otherDigest} {
			for _, stop := range []Stop{StopNone, StopDeadline, StopInterrupt} {
				for _, exit := range []int{0, 1, 2, -1} {
					for _, signaled := range []bool{false, true} {
						for _, final := range []Final{FinalNone, FinalPass, FinalFail} {
							for _, entry := range []string{"", "PASS", "FAIL", "SKIP"} {
								for _, c := range []counts{{0, 0}, {3, 0}, {3, 1}, {2, 2}, {4, 0}, {1500, 1200}} {
									for _, lastFail := range []bool{false, true} {
										for _, running := range [][]string{nil, {"seed#1"}, {"corpus-file"}, {"seed#1", "seed#2"}} {
											for _, unavailable := range []bool{false, true} {
												if lastFail && c.failed == 0 {
													continue // a FAIL verdict is always counted in failed
												}
												f := Facts{
													Expected: expected, PlanSeeds: planDigest, SeedsBefore: before, SeedsAfter: after,
													Stop: stop, ExitCode: exit, Signaled: signaled, Final: final, EntryVerdict: entry,
													Run: c.run, Failed: c.failed, LastCaseFail: lastFail,
													Running: running, Unavailable: unavailable,
												}
												for i := range min(c.failed, MaxFailEntries) {
													f.FailNames = append(f.FailNames, "seed#"+strconv.FormatInt(i, 10))
												}
												o := Classify(f)
												n++
												facts := verify.CaseFacts{
													Result: o.Result, Outcome: o.Code, Executions: o.Executions,
													Cases: o.Cases, PlanCases: expected, PlanSeeds: planDigest,
												}
												if !verify.CasesConsistent(facts) {
													t.Fatalf("verify rejects %+v\nfrom %+v", o, f)
												}
												if want := wantRow(f); o.Code != want {
													t.Fatalf("outcome %s, the table says %s, for %+v", o.Code, want, f)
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
	t.Logf("%d combinations", n)
}

// Specific shapes, each with the entries the design gives it.
func TestClassifyShapes(t *testing.T) {
	ok := Facts{Expected: 2, PlanSeeds: planDigest, SeedsBefore: planDigest, SeedsAfter: planDigest}
	for _, tc := range []struct {
		name   string
		f      func(Facts) Facts
		code   string
		labels []string // failure entries as kind[:label]
	}{
		{"complete", func(f Facts) Facts {
			f.Final, f.Run = FinalPass, 2
			return f
		}, "cases_ran", nil},
		{"failing seed", func(f Facts) Facts {
			f.Final, f.ExitCode, f.Run, f.Failed, f.FailNames = FinalFail, 1, 2, 1, []string{"seed#1"}
			return f
		}, "cases_ran", []string{"fail:seed#1"}},
		{"panic in a case", func(f Facts) Facts {
			f.ExitCode, f.Run, f.Failed, f.FailNames, f.LastCaseFail = 2, 2, 1, []string{"seed#1"}, true
			return f
		}, "harness_aborted", []string{"fail:seed#1"}},
		{"exit in a case", func(f Facts) Facts {
			f.ExitCode, f.Run, f.Running = 1, 1, []string{"seed#1"}
			return f
		}, "harness_aborted", []string{"fail:seed#1"}},
		{"repeated name then a panic", func(f Facts) Facts {
			f.ExitCode, f.Run, f.Failed, f.FailNames, f.LastCaseFail, f.Unavailable = 2, 2, 1, []string{"seed#0"}, true, true
			return f
		}, "harness_aborted", []string{"fail"}},
		{"TestMain exits 0 before running", func(f Facts) Facts {
			return f
		}, "evidence_unavailable", []string{"fail"}},
		{"f.Fatal while adding seeds", func(f Facts) Facts {
			f.Final, f.ExitCode, f.EntryVerdict = FinalFail, 1, "FAIL"
			return f
		}, "evidence_unavailable", []string{"fail"}},
		{"f.Skip", func(f Facts) Facts {
			f.Final, f.EntryVerdict = FinalPass, "SKIP"
			return f
		}, "case_count_differs", nil},
		{"deadline in a case", func(f Facts) Facts {
			f.Stop, f.ExitCode, f.Run, f.Running = StopDeadline, -1, 1, []string{"seed#1"}
			return f
		}, "deadline", []string{"deadline:seed#1"}},
		{"deadline while adding seeds", func(f Facts) Facts {
			f.Stop, f.ExitCode = StopDeadline, -1
			return f
		}, "deadline", []string{"deadline"}},
		{"interrupt after a failed case", func(f Facts) Facts {
			f.Stop, f.ExitCode, f.Run, f.Failed, f.FailNames, f.Running = StopInterrupt, -1, 1, 1, []string{"seed#0"}, []string{"seed#1"}
			return f
		}, "interrupted", []string{"fail:seed#0", "interrupt:seed#1"}},
		{"seeds changed during a run with a failed case and a deadline", func(f Facts) Facts {
			f.SeedsAfter, f.Stop, f.Run, f.Failed, f.FailNames, f.Running = otherDigest, StopDeadline, 1, 1, []string{"seed#0"}, []string{"seed#1"}
			return f
		}, "seeds_changed", []string{"fail:seed#0"}},
		{"seeds changed before the run", func(f Facts) Facts {
			f.SeedsBefore = otherDigest
			return f
		}, "seeds_changed", nil},
		{"withheld labels", func(f Facts) Facts {
			f.Final, f.ExitCode, f.Run, f.Failed = FinalFail, 1, 2, 2
			f.FailNames = []string{"seed#12345678", "seed#00"}
			return f
		}, "cases_ran", []string{"fail", "fail"}},
		{"withheld unanchored labels", func(f Facts) Facts {
			f.Final, f.ExitCode, f.Expected, f.Run, f.Failed = FinalFail, 1, 3, 3, 3
			f.FailNames = []string{"xseed#1", "seed#1x", "a/seed#1"}
			return f
		}, "cases_ran", []string{"fail", "fail", "fail"}},
	} {
		o := Classify(tc.f(ok))
		var got []string
		for _, e := range o.Cases.Failures {
			s := e.Kind
			if e.Label != "" {
				s += ":" + e.Label
			}
			got = append(got, s)
		}
		if o.Code != tc.code || strings.Join(got, ",") != strings.Join(tc.labels, ",") {
			t.Errorf("%s: %s %v, want %s %v", tc.name, o.Code, got, tc.code, tc.labels)
		}
	}
}
