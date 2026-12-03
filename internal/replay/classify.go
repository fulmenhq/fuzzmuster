package replay

import (
	"regexp"

	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// Stop is how the supervisor ended a run, if it did.
type Stop int

const (
	StopNone Stop = iota
	StopDeadline
	StopInterrupt
)

// Facts is everything the outcome of one job depends on (design § Counting
// cases). Classify is a pure function of it, so it can be tested over every
// combination.
type Facts struct {
	Expected int64 // the plan's expected_cases for the job

	// Seeds: the plan's manifest digest, and the digests observed before
	// and after the run. A pre-run difference means the binary never ran.
	PlanSeeds, SeedsBefore, SeedsAfter string

	Stop     Stop // the supervisor's kill, if any
	ExitCode int  // the leader's exit status; -1 when it ended by a signal
	Signaled bool // ended by a signal that was not the supervisor's kill

	Final        Final
	EntryVerdict string
	Run, Failed  int64
	FailNames    []string // failed case names in order, at most MaxFailEntries
	LastCaseFail bool
	Running      []string // cases in flight when the binary ended
	Unavailable  bool     // a repeated name, an over-long event or too many names
}

// Facts returns what the stream showed.
func (s *Stream) Facts() Facts {
	f := Facts{
		Final:        s.final,
		EntryVerdict: s.entryVerdict,
		Run:          s.run,
		Failed:       s.failed,
		FailNames:    append([]string(nil), s.failNames...),
		LastCaseFail: s.lastCaseFail,
		Unavailable:  s.unavailable,
	}
	for name := range s.running {
		f.Running = append(f.Running, name)
	}
	if s.runningLost {
		// Unknown cases in flight: more than one, with no name to report.
		f.Running = []string{"", ""}
	}
	return f
}

// Outcome is a classified job: the attempt's result and outcome code, its
// cases, and its executions observation.
type Outcome struct {
	Result     string
	Code       string
	Cases      records.Cases
	Executions int64
}

// publishable is records-v0's rule for a label that may be published.
var publishable = regexp.MustCompile(`^seed#(0|[1-9][0-9]{0,6})$`)

// label returns name when it may be published, else "".
func label(name string) string {
	if publishable.MatchString(name) {
		return name
	}
	return ""
}

// results maps each outcome to its one result (records-v0 § Replay).
var results = map[string]string{
	"cases_ran":            "succeeded",
	"case_count_differs":   "succeeded",
	"evidence_unavailable": "succeeded",
	"harness_aborted":      "failed",
	"seeds_changed":        "failed",
	"deadline":             "failed",
	"interrupted":          "cancelled",
}

// Classify applies the outcome table: the first row that applies wins.
func Classify(f Facts) Outcome {
	// Seeds that differed before the run: the binary never ran.
	if f.SeedsBefore != f.PlanSeeds {
		return finish("seeds_changed", f, f.SeedsBefore, true, 0, 0, nil, nil)
	}

	unavailable := f.Unavailable || len(f.Running) > 1
	inFlight := ""
	if len(f.Running) == 1 {
		inFlight = f.Running[0]
	}
	run, failed := f.Run, f.Failed
	fails := make([]records.ReplayFailure, 0, len(f.FailNames)+1)
	for _, n := range f.FailNames {
		fails = append(fails, records.ReplayFailure{Kind: "fail", Label: label(n)})
	}

	ranToEnd := !f.Signaled && f.Stop == StopNone &&
		((f.Final == FinalPass && f.ExitCode == 0) || (f.Final == FinalFail && f.ExitCode == 1))
	// An entry or final FAIL with no failed case: a failure no case explains.
	unexplained := ranToEnd && failed == 0 && (f.EntryVerdict == "FAIL" || f.Final == FinalFail)

	var code string
	var stop *records.ReplayFailure
	switch {
	case f.SeedsAfter != f.PlanSeeds:
		code = "seeds_changed"
	case f.Stop == StopInterrupt:
		code = "interrupted"
		stop = &records.ReplayFailure{Kind: "interrupt", Label: label(inFlight)}
	case f.Stop == StopDeadline:
		code = "deadline"
		stop = &records.ReplayFailure{Kind: "deadline", Label: label(inFlight)}
	case !ranToEnd && (len(f.Running) > 0 || f.LastCaseFail):
		// Row 4 holds for any number of cases in flight; only one can be
		// named and counted, and more than one makes evidence unavailable.
		code = "harness_aborted"
		if inFlight != "" {
			// The case the harness died on reached a verdict: failure.
			run++
			failed++
			if len(fails) < MaxFailEntries {
				fails = append(fails, records.ReplayFailure{Kind: "fail", Label: label(inFlight)})
			}
		}
	case !ranToEnd || unexplained || unavailable:
		code = "evidence_unavailable"
		unavailable = true
		if !ranToEnd || unexplained {
			// The single unlabelled entry stands for the reported failure.
			fails = append(fails, records.ReplayFailure{Kind: "fail"})
		}
	case run == f.Expected:
		code = "cases_ran"
	default:
		code = "case_count_differs"
	}
	digest := f.PlanSeeds
	if code == "seeds_changed" {
		digest = f.SeedsAfter
	}
	return finish(code, f, digest, unavailable, run, failed, fails, stop)
}

// finish applies the evidence rules and builds the outcome.
func finish(code string, f Facts, digest string, unavailable bool, run, failed int64,
	fails []records.ReplayFailure, stop *records.ReplayFailure) Outcome {
	c := records.Cases{
		Expected:           f.Expected,
		SeedManifestDigest: digest,
		Failures:           []records.ReplayFailure{},
	}
	o := Outcome{Result: results[code], Code: code}
	if unavailable {
		c.Evidence = "unavailable"
		// One unlabelled entry: always under harness_aborted, which needs a
		// fail entry; otherwise only when there was something to report.
		if code == "harness_aborted" || len(fails) > 0 || failed > 0 {
			c.Failures = append(c.Failures, records.ReplayFailure{Kind: "fail"})
		}
		if stop != nil {
			c.Failures = append(c.Failures, records.ReplayFailure{Kind: stop.Kind})
		}
	} else {
		c.Evidence = "per_case"
		c.Run, c.Failed = &run, &failed
		c.Failures = append(c.Failures, fails...)
		if stop != nil {
			c.Failures = append(c.Failures, *stop)
		}
		o.Executions = run
	}
	c.Complete = code == "cases_ran"
	o.Cases = c
	return o
}
