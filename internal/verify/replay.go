package verify

import "github.com/fulmenhq/fuzzmuster/internal/records"

// MaxFailEntries is how many fail entries a replay attempt lists at most.
const MaxFailEntries = 1000

// replayOutcomes maps each replay outcome to the one result it has, and says
// which in-flight entry it requires: "" for none.
var replayOutcomes = map[string]struct{ result, inFlight string }{
	"cases_ran":            {"succeeded", ""},
	"case_count_differs":   {"succeeded", ""},
	"evidence_unavailable": {"succeeded", ""},
	"harness_aborted":      {"failed", ""},
	"seeds_changed":        {"failed", ""},
	"host_lost":            {"abandoned", ""},
	"deadline":             {"failed", "deadline"},
	"interrupted":          {"cancelled", "interrupt"},
}

// CaseFacts is what check 11 compares for a replay attempt: the attempt's
// claims and the trusted plan's values for its job.
type CaseFacts struct {
	Result     string
	Outcome    string
	Executions int64
	Cases      records.Cases
	PlanCases  int64  // expected_cases in the trusted plan
	PlanSeeds  string // the job's seed manifest digest in the trusted plan
}

// CasesConsistent reports whether a replay attempt's cases agree with the
// trusted plan and with themselves (check 11, cases_mismatch). It is a pure
// function of its input.
func CasesConsistent(f CaseFacts) bool {
	c := f.Cases
	if c.Expected != f.PlanCases {
		return false
	}
	perCase := c.Evidence == "per_case"
	if perCase != (c.Run != nil && c.Failed != nil) || (!perCase && (c.Run != nil || c.Failed != nil)) {
		return false
	}
	if perCase {
		if *c.Failed > *c.Run || f.Executions != *c.Run {
			return false
		}
	} else if f.Executions != 0 {
		return false
	}

	var fails, inFlight int
	inFlightKind := ""
	for _, e := range c.Failures {
		switch e.Kind {
		case "fail":
			fails++
		default:
			inFlight++
			inFlightKind = e.Kind
		}
	}
	if inFlight > 1 {
		return false
	}
	if perCase {
		if int64(fails) != min(*c.Failed, MaxFailEntries) {
			return false
		}
	} else {
		if fails > 1 {
			return false
		}
		for _, e := range c.Failures {
			if e.Kind == "fail" && e.Label != "" {
				return false
			}
		}
	}

	o, known := replayOutcomes[f.Outcome]
	if !known || o.result != f.Result || o.inFlight != inFlightKind {
		return false
	}
	// A seed digest that differs from the plan's is reported as
	// seeds_changed, whatever else happened to the attempt.
	seedsMatch := c.SeedManifestDigest == f.PlanSeeds
	if seedsMatch == (f.Outcome == "seeds_changed") {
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
		if fails == 0 {
			return false
		}
	}
	want := f.Result == "succeeded" && perCase && seedsMatch && *c.Run == c.Expected
	return c.Complete == want
}
