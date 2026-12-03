package records

import "encoding/json"

// Streams and payload contracts of the v0 records.
const (
	StreamBundle   = "fuzzmuster.bundle"
	StreamCampaign = "fuzzmuster.campaign"
	StreamAttempt  = "fuzzmuster.attempt"

	ContractCollection = "contract: record-collection/v0"
	ContractCampaign   = "contract: fuzzmuster-campaign/v0"
	ContractAttempt    = "contract: fuzzmuster-attempt/v0"
)

// Pin is a durable-record/v1 exact revision pin.
type Pin struct {
	Stream   string `json:"stream"`
	RecordID string `json:"record_id"`
	Revision int64  `json:"revision"`
	Digest   string `json:"digest"`
}

// RevisionPin names the preceding revision within the same stream and record.
type RevisionPin struct {
	Revision int64  `json:"revision"`
	Digest   string `json:"digest"`
}

// Record is a durable-record/v1 envelope with an inline payload.
type Record struct {
	V               int             `json:"v"`
	Stream          string          `json:"stream"`
	RecordID        string          `json:"record_id"`
	Revision        int64           `json:"revision"`
	Supersedes      *RevisionPin    `json:"supersedes"`
	PayloadContract string          `json:"payload_contract"`
	Payload         json.RawMessage `json:"payload"`
}

// Collection is a record-collection/v0 payload.
type Collection struct {
	Kind         string   `json:"kind"`
	Members      []Member `json:"members"`
	MemberCount  int64    `json:"member_count"`
	ClosureClaim string   `json:"closure_claim"`
}

// Member is one collection member.
type Member struct {
	Pin Pin `json:"pin"`
}

// Encryption names the scheme and key-custody record of an encrypted body.
type Encryption struct {
	Scheme string `json:"scheme"`
	KeyRef string `json:"key_ref"`
}

// BodyRef binds bytes held outside a record by digest and length.
type BodyRef struct {
	Digest     string      `json:"digest"`
	Length     int64       `json:"length"`
	MediaType  string      `json:"media_type"`
	Encryption *Encryption `json:"encryption"`
}

// Control is a required control or a reported limit.
type Control struct {
	Control    string `json:"control"`
	Duration   string `json:"duration"`
	Mebibytes  *int64 `json:"mebibytes"`
	EnforcedBy string `json:"enforced_by"`
}

// Plan is a resolved fuzzmuster plan.
type Plan struct {
	V       int    `json:"v"`
	Kind    string `json:"kind"`
	Project struct {
		Name       string `json:"name"`
		FileDigest string `json:"file_digest"`
	} `json:"project"`
	Profile struct {
		Name string `json:"name"`
		Mode string `json:"mode"`
	} `json:"profile"`
	Platform *struct {
		OS          string `json:"os"`
		Arch        string `json:"arch"`
		ImageDigest string `json:"image_digest,omitempty"`
	} `json:"platform"`
	Toolchain        PlanToolchain `json:"toolchain"`
	RequiredControls []Control     `json:"required_controls"`
	Jobs             []PlanJob     `json:"jobs"`
}

// PlanToolchain is a plan's toolchain: the adapter, its engine and the
// pinned toolchain.
type PlanToolchain struct {
	Adapter        string `json:"adapter"`
	AdapterVersion string `json:"adapter_version,omitempty"`
	Engine         string `json:"engine"`
	Toolchain      string `json:"toolchain,omitempty"`
	Sanitizer      string `json:"sanitizer,omitempty"`
}

// PlanJob is one planned job.
type PlanJob struct {
	JobID         string `json:"job_id"`
	Target        string `json:"target"`
	Entry         string `json:"entry"`
	Required      bool   `json:"required"`
	Budget        string `json:"budget"`         // mutate
	ExpectedCases int64  `json:"expected_cases"` // replay
	Seeds         struct {
		ManifestDigest string `json:"manifest_digest"`
	} `json:"seeds"`
}

// Campaign is a fuzzmuster-campaign/v0 payload.
type Campaign struct {
	PlanDigest string        `json:"plan_digest"`
	Jobs       []Disposition `json:"jobs"`
}

// Disposition is the campaign's account of one job.
type Disposition struct {
	JobID           string `json:"job_id"`
	TaskID          string `json:"task_id"`
	State           string `json:"state"`
	Reason          string `json:"reason"`
	BudgetReached   *bool  `json:"budget_reached"` // mutate
	CasesComplete   *bool  `json:"cases_complete"` // replay
	Attempt         *Pin   `json:"attempt"`
	EarlierAttempts []Pin  `json:"earlier_attempts"`
}

// Attempt is a fuzzmuster-attempt/v0 payload.
type Attempt struct {
	PlanDigest  string `json:"plan_digest"`
	JobID       string `json:"job_id"`
	TaskID      string `json:"task_id"`
	AttemptN    int64  `json:"attempt_n"`
	AttemptID   string `json:"attempt_id"`
	Result      string `json:"result"`
	OutcomeCode string `json:"outcome_code"`
	Budget      *struct {
		Planned string `json:"planned"`
		Used    string `json:"used"`
		Reached bool   `json:"reached"`
	} `json:"budget"` // mutate
	Cases        *Cases `json:"cases"` // replay
	WorkerClaims struct {
		SubjectBinary string    `json:"subject_binary"`
		Limits        []Control `json:"limits"`
	} `json:"worker_claims"`
	Observations struct {
		Executions int64 `json:"executions"`
		Coverage   []struct {
			Engine string `json:"engine"`
			Unit   string `json:"unit"`
			Value  int64  `json:"value"`
		} `json:"coverage"`
		Corpus   *BodyRef `json:"corpus"`
		Findings []struct {
			FindingID string `json:"finding_id"`
			Kind      string `json:"kind"`
		} `json:"findings"`
	} `json:"observations"`
	Artifacts []Artifact `json:"artifacts"`
}

// Cases is a replay attempt's account of the reviewed cases it ran.
type Cases struct {
	Expected           int64           `json:"expected"`
	SeedManifestDigest string          `json:"seed_manifest_digest"`
	Evidence           string          `json:"evidence"`
	Run                *int64          `json:"run"`
	Failed             *int64          `json:"failed"`
	Complete           bool            `json:"complete"`
	Failures           []ReplayFailure `json:"failures"`
}

// ReplayFailure is one failure entry: its kind, and the case label only when
// it was published.
type ReplayFailure struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// Artifact is a body an attempt produced, with its role and custody.
type Artifact struct {
	Role    string  `json:"role"`
	Custody string  `json:"custody"`
	Body    BodyRef `json:"body"`
}
