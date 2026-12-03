package verify

// Report is the verify report, described by
// schemas/fuzzmuster/v0/verify-report.schema.json.
type Report struct {
	V            int          `json:"v"`
	PlanDigest   string       `json:"plan_digest"`
	Validity     Validity     `json:"validity"`
	Completeness Completeness `json:"completeness"`
	Observations Observations `json:"observations"`
	ExitCode     int          `json:"exit_code"`
}

// Validity lists every problem found. bodies_withheld is reported only for a
// valid bundle.
type Validity struct {
	Status         string    `json:"status"`
	Problems       []Problem `json:"problems"`
	BodiesWithheld *int64    `json:"bodies_withheld,omitempty"`
}

// Problem is one validity problem. It names a job, a record or a body only
// where the reporting rules say so, and never carries record content.
type Problem struct {
	Code     string `json:"code"`
	JobID    string `json:"job_id,omitempty"`
	RecordID string `json:"record_id,omitempty"`
	Body     string `json:"body,omitempty"`

	// Sort keys: check number, rank (campaign, then other records, then
	// unreferenced bodies), job id (also when not printed), record id.
	check int
	rank  int
	job   string
}

// Completeness is not_assessed for an invalid bundle.
type Completeness struct {
	Status string      `json:"status"`
	Jobs   *[]JobState `json:"jobs,omitempty"`
}

// JobState is a job's disposition, as checked against the trusted plan.
type JobState struct {
	JobID         string    `json:"job_id"`
	Required      bool      `json:"required"`
	State         string    `json:"state"`
	Reason        string    `json:"reason"`
	BudgetReached *bool     `json:"budget_reached,omitempty"` // mutate
	CasesComplete *bool     `json:"cases_complete,omitempty"` // replay
	Attempts      int       `json:"attempts"`
	Cases         *JobCases `json:"cases,omitempty"` // replay, from the supplying attempt
}

// JobCases is a replay job's case counts: expected from the trusted plan,
// the rest as the supplying attempt reported them.
type JobCases struct {
	Expected int64  `json:"expected"`
	Evidence string `json:"evidence"`
	Run      *int64 `json:"run,omitempty"`
	Failed   *int64 `json:"failed,omitempty"`
}

// Observations are worker claims, not_assessed for an invalid bundle.
type Observations struct {
	Status         string        `json:"status"`
	Basis          string        `json:"basis,omitempty"`
	FindingCount   *int          `json:"finding_count,omitempty"`
	Findings       *[]Finding    `json:"findings,omitempty"`
	Jobs           *[]JobMetrics `json:"jobs,omitempty"`
	FailEntryCount *int          `json:"fail_entry_count,omitempty"` // replay
	Failures       *[]Failure    `json:"failures,omitempty"`         // replay
}

// Failure is a replay failure entry: its kind, and its label only when the
// attempt published one.
type Failure struct {
	JobID     string `json:"job_id"`
	AttemptID string `json:"attempt_id"`
	Kind      string `json:"kind"`
	Label     string `json:"label,omitempty"`
}

// Finding names a reported finding by id and kind only.
type Finding struct {
	JobID     string `json:"job_id"`
	AttemptID string `json:"attempt_id"`
	FindingID string `json:"finding_id"`
	Kind      string `json:"kind"`
}

// JobMetrics are the metrics of the attempt that supplied a job's
// disposition, with the build that produced them.
type JobMetrics struct {
	JobID         string    `json:"job_id"`
	AttemptID     string    `json:"attempt_id"`
	SubjectBinary string    `json:"subject_binary"`
	Executions    int64     `json:"executions"`
	Coverage      *Coverage `json:"coverage,omitempty"`
}

// Coverage is the last coverage sample an attempt reported.
type Coverage struct {
	Engine string `json:"engine"`
	Unit   string `json:"unit"`
	Value  int64  `json:"value"`
}
