// Package verify checks a result bundle against a trusted plan, as described
// in docs/design/records-v0.md. It reads only the files it is given, never
// uses the network, never decrypts a body and never echoes body bytes or
// record content beyond ids and finding kinds.
package verify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// Problem codes, in the order the report schema lists them; that order
// breaks ties within one check.
var codes = []string{
	"bundle_invalid", "member_unresolved", "member_digest_mismatch", "record_invalid",
	"body_digest_mismatch", "body_not_encrypted", "body_unreferenced",
	"campaign_missing", "campaign_duplicate", "plan_mismatch", "job_not_in_plan",
	"identity_mismatch", "disposition_missing", "disposition_duplicate",
	"disposition_attempt_mismatch", "attempt_conflict", "attempt_not_cited",
	"budget_mismatch", "cases_mismatch", "mode_mismatch", "limit_not_demonstrated", "public_custody_in_mutate",
	"encryption_missing",
}

// Ranks order problems within one check: campaign before other records,
// unreferenced bodies last.
const (
	rankCampaign = iota
	rankRecord
	rankBody
)

// PlanError reports a trusted plan that cannot be used. It is a command
// error, not a bundle problem.
type PlanError struct{ Err error }

func (e *PlanError) Error() string { return "plan: " + e.Err.Error() }
func (e *PlanError) Unwrap() error { return e.Err }

// plan is the trusted plan with its digest and per-job facts.
type plan struct {
	records.Plan
	digest string
	hex    string
	jobs   map[string]records.PlanJob
	budget map[string]int64 // job id -> planned budget in microseconds
}

// member is one pinned record and what the checks established about it.
type member struct {
	pin      records.Pin
	usable   bool // resolved, digest matches, valid record (checks 2 and 3)
	campaign *records.Campaign
	attempt  *records.Attempt

	planMismatch bool // names another plan (check 5 or 6)
	jobUnknown   bool // job_not_in_plan (check 6)
	identityBad  bool // identity_mismatch (check 6)
	conflict     bool // attempt_conflict (check 9)
	wrongMode    bool // shaped for the other profile mode (check 11)
	mutateKeys   bool // has findings, coverage, a corpus or artifacts
	citations    int  // citations by a disposition of its own job and task
}

type verifier struct {
	fsys     fs.FS
	val      *records.Validator
	plan     plan
	problems []Problem
	changed  bool // a file differed from its listing: the bundle is invalid
}

// Verify checks the bundle in fsys against the trusted plan bytes. The
// error is non-nil only when the plan cannot be used (a *PlanError) or the
// schemas cannot be loaded; every fault in the bundle is a problem in the
// report.
func Verify(fsys fs.FS, planRaw []byte) (*Report, error) {
	val, err := records.NewValidator()
	if err != nil {
		return nil, err
	}
	p, err := loadPlan(val, planRaw)
	if err != nil {
		return nil, err
	}
	v := &verifier{fsys: fsys, val: val, plan: p}
	return v.run(), nil
}

// LoadPlan admits a trusted plan by the rules verify applies to --plan, and
// returns it with its document digest. The error is a *PlanError when the
// plan cannot be used.
func LoadPlan(raw []byte) (*records.Plan, string, error) {
	val, err := records.NewValidator()
	if err != nil {
		return nil, "", err
	}
	p, err := loadPlan(val, raw)
	if err != nil {
		return nil, "", err
	}
	return &p.Plan, p.digest, nil
}

func loadPlan(val *records.Validator, raw []byte) (plan, error) {
	var p plan
	doc, err := canonjson.Parse(raw, MaxPlanBytes)
	if err != nil {
		return p, &PlanError{err}
	}
	if err := val.Validate(records.SchemaPlan, doc.Value); err != nil {
		return p, &PlanError{fmt.Errorf("does not match the plan schema: %v", err)}
	}
	if err := json.Unmarshal(doc.Canonical, &p.Plan); err != nil {
		return p, &PlanError{err}
	}
	p.digest, p.hex = doc.Digest, strings.TrimPrefix(doc.Digest, "sha256:")
	p.jobs, p.budget = map[string]records.PlanJob{}, map[string]int64{}
	for _, j := range p.Jobs {
		if _, dup := p.jobs[j.JobID]; dup {
			return p, &PlanError{fmt.Errorf("job %s is listed twice", j.JobID)}
		}
		p.jobs[j.JobID] = j
		if p.Profile.Mode == "replay" {
			continue // the schema gives replay jobs expected_cases, not a budget
		}
		us, err := records.Micros(j.Budget)
		if err != nil {
			return p, &PlanError{fmt.Errorf("job %s budget: %v", j.JobID, err)}
		}
		p.budget[j.JobID] = us
	}
	for _, c := range p.RequiredControls {
		if c.Duration != "" {
			if _, err := records.Micros(c.Duration); err != nil {
				return p, &PlanError{fmt.Errorf("control %s: %v", c.Control, err)}
			}
		}
	}
	return p, nil
}

func (v *verifier) add(check int, code string, rank int, job, record, body string, showJob bool) {
	pr := Problem{Code: code, RecordID: record, Body: body, check: check, rank: rank, job: job}
	if showJob {
		pr.JobID = job
	}
	v.problems = append(v.problems, pr)
}

func (v *verifier) run() *Report {
	r := &Report{V: 0, PlanDigest: v.plan.digest}

	// Check 1: the bundle record and its collection.
	inv, bundleID, members, ok := v.bundle()
	if !ok {
		return v.invalidBundle(r)
	}

	// Checks 2 and 3: every member resolves, matches its pin and is valid.
	anyUnusable := false
	for _, m := range members {
		v.admit(inv, m)
		if !m.usable {
			anyUnusable = true
		}
	}
	if v.changed {
		return v.invalidBundle(r)
	}
	var campaigns, attempts []*member
	for _, m := range members {
		switch {
		case m.usable && m.campaign != nil:
			campaigns = append(campaigns, m)
		case m.usable && m.attempt != nil:
			attempts = append(attempts, m)
		}
	}
	sort.Slice(attempts, func(i, j int) bool { return attemptLess(attempts[i], attempts[j]) })
	for _, m := range attempts {
		m.wrongMode = v.attemptWrongMode(m)
	}

	// The bundle record names the plan of the campaign it collects. A bundle
	// id that contradicts its own campaign is a bundle fault (check 1).
	if len(campaigns) == 1 && bundleID != "bundle-"+strings.TrimPrefix(campaigns[0].campaign.PlanDigest, "sha256:") {
		return v.invalidBundle(r)
	}

	// Check 4: bundled bodies.
	withheld := v.bodies(inv, attempts, anyUnusable)
	if v.changed {
		return v.invalidBundle(r)
	}

	// Check 5: exactly one campaign, naming the trusted plan.
	var camp *member
	switch {
	case len(campaigns) == 0:
		if !anyUnusable {
			v.add(5, "campaign_missing", rankCampaign, "", "", "", false)
		}
	case len(campaigns) > 1:
		for _, c := range campaigns {
			v.add(5, "campaign_duplicate", rankCampaign, "", c.pin.RecordID, "", false)
		}
	case campaigns[0].campaign.PlanDigest != v.plan.digest:
		campaigns[0].planMismatch = true
		v.add(5, "plan_mismatch", rankCampaign, "", campaigns[0].pin.RecordID, "", false)
	default:
		camp = campaigns[0]
	}

	// Check 6: attempt plan, job and identities; disposition task ids.
	for _, m := range attempts {
		a := m.attempt
		switch {
		case a.PlanDigest != v.plan.digest:
			m.planMismatch = true
			v.add(6, "plan_mismatch", rankRecord, a.JobID, m.pin.RecordID, "", false)
		case !v.knownJob(a.JobID):
			m.jobUnknown = true
			v.add(6, "job_not_in_plan", rankRecord, a.JobID, m.pin.RecordID, "", true)
		default:
			tid, aid, err := identities(v.plan.hex, a.JobID, a.TaskID, a.AttemptN)
			if err != nil || a.TaskID != tid || a.AttemptID != aid {
				m.identityBad = true
				v.add(6, "identity_mismatch", rankRecord, a.JobID, m.pin.RecordID, "", true)
			}
		}
	}
	var dispositions []*records.Disposition
	badTask := map[string]bool{}
	if camp != nil {
		for i := range camp.campaign.Jobs {
			d := &camp.campaign.Jobs[i]
			dispositions = append(dispositions, d)
			if !v.knownJob(d.JobID) {
				continue // check 7
			}
			if tid, _, err := identities(v.plan.hex, d.JobID, "", 1); err != nil || d.TaskID != tid {
				v.add(6, "identity_mismatch", rankCampaign, d.JobID, camp.pin.RecordID, "", true)
				badTask[d.JobID] = true
			}
		}
	}

	// Checks 7, 8 and 10 need the one campaign that names the trusted plan.
	byJob, reported := map[string]*records.Disposition{}, map[string]bool{}
	if camp != nil {
		byJob, reported = v.dispositions(dispositions)
		v.citations(byJob, badTask, members)
	}

	// Check 9: conflicting attempts.
	v.conflicts(attempts)

	// Check 10: every attempt is cited. A job whose dispositions were
	// reported in check 7 is not reported again here.
	if camp != nil {
		for _, m := range attempts {
			if m.planMismatch || m.jobUnknown || m.identityBad || m.conflict || reported[m.attempt.JobID] {
				continue
			}
			if m.citations == 0 {
				v.add(10, "attempt_not_cited", rankRecord, m.attempt.JobID, m.pin.RecordID, "", true)
			}
		}
	}

	// Checks 11 to 13, per attempt against the trusted plan. A disposition
	// shaped for the other mode is reported in check 11 too, before attempts.
	if camp != nil {
		for _, j := range v.plan.Jobs {
			if d, ok := byJob[j.JobID]; ok && v.dispositionWrongMode(d) {
				v.add(11, "mode_mismatch", rankCampaign, d.JobID, camp.pin.RecordID, "", true)
			}
		}
	}
	for _, m := range attempts {
		switch {
		case m.planMismatch || m.jobUnknown:
		case m.wrongMode:
			v.add(11, "mode_mismatch", rankRecord, m.attempt.JobID, m.pin.RecordID, "", true)
		case v.plan.Profile.Mode == "replay":
			v.cases(m)
		default:
			v.budget(m)
		}
	}
	for _, m := range attempts {
		if !m.planMismatch && !m.jobUnknown {
			v.limits(m)
		}
	}
	if v.plan.Profile.Mode == "mutate" {
		for _, m := range attempts {
			if !m.planMismatch && !m.jobUnknown {
				v.custody(m)
			}
		}
	}

	return v.finish(r, byJob, members, withheld)
}

// invalidBundle reports the bundle as invalid and nothing else: once its
// record or its files cannot be trusted, no other problem is meaningful.
func (v *verifier) invalidBundle(r *Report) *Report {
	v.problems = nil
	v.add(1, "bundle_invalid", rankCampaign, "", "", "", false)
	return v.finish(r, nil, nil, 0)
}

func (v *verifier) knownJob(job string) bool {
	_, ok := v.plan.jobs[job]
	return ok
}

// identities recomputes a job's task id and an attempt id under the plan.
func identities(planHex, job, taskID string, n int64) (string, string, error) {
	tid, err := canonjson.Digest(map[string]any{
		"authority":      "fuzzmuster-plan-" + planHex,
		"invocation_key": job,
		"v":              0,
	})
	if err != nil {
		return "", "", err
	}
	if taskID == "" {
		taskID = tid
	}
	aid, err := canonjson.Digest(map[string]any{"attempt_n": n, "task_id": taskID, "v": 0})
	return tid, aid, err
}

func attemptLess(a, b *member) bool {
	if a.attempt.JobID != b.attempt.JobID {
		return a.attempt.JobID < b.attempt.JobID
	}
	return a.pin.RecordID < b.pin.RecordID
}

// bundle runs check 1 and returns the inventory, the bundle record id and
// the members in pin order, or false when the bundle is invalid. Nothing past an invalid bundle
// is checked: its membership cannot be trusted.
func (v *verifier) bundle() (inventory, string, []*member, bool) {
	inv, err := scan(v.fsys)
	if err != nil {
		return inv, "", nil, false
	}
	raw, err := inv.readListed(v.fsys, "bundle.json", inv.bundle, MaxBundleJSONBytes)
	if err != nil {
		return inv, "", nil, false
	}
	doc, err := canonjson.Parse(raw, MaxBundleJSONBytes)
	if err != nil || v.val.Validate(records.SchemaRecord, doc.Value) != nil {
		return inv, "", nil, false
	}
	var rec records.Record
	if json.Unmarshal(doc.Canonical, &rec) != nil ||
		rec.Stream != records.StreamBundle ||
		rec.PayloadContract != records.ContractCollection ||
		!strings.HasPrefix(rec.RecordID, "bundle-") || !bodyName.MatchString(strings.TrimPrefix(rec.RecordID, "bundle-")) ||
		!supersedesOK(rec) {
		return inv, "", nil, false
	}
	payload := doc.Value.(map[string]any)["payload"]
	if v.val.Validate(records.SchemaCollection, payload) != nil {
		return inv, "", nil, false
	}
	var col records.Collection
	if json.Unmarshal(rec.Payload, &col) != nil ||
		col.Kind != "set" ||
		col.MemberCount != int64(len(col.Members)) ||
		col.ClosureClaim != "none" {
		return inv, "", nil, false
	}
	pinned := map[string]bool{}
	members := make([]*member, 0, len(col.Members))
	for i, mem := range col.Members {
		if i > 0 && !pinLess(col.Members[i-1].Pin, mem.Pin) {
			return inv, "", nil, false // not in canonical order, or a repeat
		}
		hex := strings.TrimPrefix(mem.Pin.Digest, "sha256:")
		if pinned[hex] {
			// Two pins with one digest name one record file, whose envelope
			// can match only one of them. Each file is read once.
			return inv, "", nil, false
		}
		pinned[hex] = true
		members = append(members, &member{pin: mem.Pin})
	}
	for hex := range inv.records {
		if !pinned[hex] {
			return inv, "", nil, false // a record file no member pins
		}
	}
	return inv, rec.RecordID, members, true
}

// pinLess is the record-collection/v0 set order: digest, stream, record id,
// then revision.
func pinLess(a, b records.Pin) bool {
	switch {
	case a.Digest != b.Digest:
		return a.Digest < b.Digest
	case a.Stream != b.Stream:
		return a.Stream < b.Stream
	case a.RecordID != b.RecordID:
		return a.RecordID < b.RecordID
	}
	return a.Revision < b.Revision
}

// supersedesOK applies the durable-record/v1 rule that a superseding
// revision names the revision exactly one before it. The schema already
// requires supersedes exactly when revision > 1.
func supersedesOK(r records.Record) bool {
	if r.Revision == 1 {
		return r.Supersedes == nil
	}
	return r.Supersedes != nil && r.Supersedes.Revision == r.Revision-1
}

// admit runs checks 2 and 3 for one member. A member that fails either is
// reported once and is not used by any later check.
func (v *verifier) admit(inv inventory, m *member) {
	rank := rankRecord
	if m.pin.Stream == records.StreamCampaign {
		rank = rankCampaign
	}
	invalid := func() { v.add(3, "record_invalid", rank, "", m.pin.RecordID, "", false) }
	hex := strings.TrimPrefix(m.pin.Digest, "sha256:")
	listed, ok := inv.records[hex]
	if !ok {
		v.add(2, "member_unresolved", rank, "", m.pin.RecordID, "", false)
		return
	}
	raw, err := inv.readListed(v.fsys, "records/"+hex+".json", listed, MaxRecordBytes)
	if errors.Is(err, errTooLarge) {
		invalid()
		return
	}
	if errors.Is(err, errChanged) {
		v.changed = true
		return
	}
	if err != nil {
		v.add(2, "member_unresolved", rank, "", m.pin.RecordID, "", false)
		return
	}
	// A file outside the admitted JSON subset has no digest to compare.
	doc, err := canonjson.Parse(raw, MaxRecordBytes)
	if err != nil {
		invalid()
		return
	}
	if doc.Digest != m.pin.Digest {
		v.add(2, "member_digest_mismatch", rank, "", m.pin.RecordID, "", false)
		return
	}
	if !v.validRecord(m, doc) {
		invalid()
		return
	}
	m.usable = true
}

func (v *verifier) validRecord(m *member, doc canonjson.Document) bool {
	if v.val.Validate(records.SchemaRecord, doc.Value) != nil {
		return false
	}
	var rec records.Record
	if json.Unmarshal(doc.Canonical, &rec) != nil || rec.Payload == nil {
		return false
	}
	if rec.Stream != m.pin.Stream || rec.RecordID != m.pin.RecordID || rec.Revision != m.pin.Revision || !supersedesOK(rec) {
		return false
	}
	payload := doc.Value.(map[string]any)["payload"]
	switch rec.PayloadContract {
	case records.ContractCampaign:
		var c records.Campaign
		if rec.Stream != records.StreamCampaign ||
			v.val.Validate(records.SchemaCampaign, payload) != nil ||
			json.Unmarshal(rec.Payload, &c) != nil ||
			rec.RecordID != "campaign-"+strings.TrimPrefix(c.PlanDigest, "sha256:") {
			return false
		}
		m.campaign = &c
	case records.ContractAttempt:
		var a records.Attempt
		if rec.Stream != records.StreamAttempt || rec.Revision != 1 ||
			v.val.Validate(records.SchemaAttempt, payload) != nil ||
			json.Unmarshal(rec.Payload, &a) != nil ||
			rec.RecordID != "attempt-"+strings.TrimPrefix(a.AttemptID, "sha256:") {
			return false
		}
		// finding_id is unique within its attempt.
		ids := map[string]bool{}
		for _, f := range a.Observations.Findings {
			if ids[f.FindingID] {
				return false
			}
			ids[f.FindingID] = true
		}
		// Durations are checked for range here so later checks can compare them.
		if a.Budget != nil {
			for _, d := range []string{a.Budget.Planned, a.Budget.Used} {
				if _, err := records.Micros(d); err != nil {
					return false
				}
			}
		}
		// A published case label is unique within its attempt.
		if a.Cases != nil {
			labels := map[string]bool{}
			for _, f := range a.Cases.Failures {
				if f.Label == "" {
					continue
				}
				if labels[f.Label] {
					return false
				}
				labels[f.Label] = true
			}
		}
		// A replay attempt leaves these keys out; present, even empty, they
		// are the mutate shape.
		pm := payload.(map[string]any)
		obs, _ := pm["observations"].(map[string]any)
		_, hasArtifacts := pm["artifacts"]
		_, hasFindings := obs["findings"]
		_, hasCoverage := obs["coverage"]
		_, hasCorpus := obs["corpus"]
		m.mutateKeys = hasArtifacts || hasFindings || hasCoverage || hasCorpus
		for _, l := range a.WorkerClaims.Limits {
			if l.Duration != "" {
				if _, err := records.Micros(l.Duration); err != nil {
					return false
				}
			}
		}
		m.attempt = &a
	default:
		return false
	}
	return true
}

// ref is one member artifact that references a body.
type ref struct {
	m *member
	a records.Artifact
}

// bodies runs check 4 and returns the count of referenced bodies whose bytes
// are not bundled.
func (v *verifier) bodies(inv inventory, attempts []*member, anyUnusable bool) int64 {
	refs := map[string][]ref{} // byte digest -> references, in attempt order
	for _, m := range attempts {
		for _, a := range m.attempt.Artifacts {
			refs[a.Body.Digest] = append(refs[a.Body.Digest], ref{m, a})
		}
	}
	names := make([]string, 0, len(inv.bodies))
	for hex := range inv.bodies {
		names = append(names, hex)
	}
	sort.Strings(names)
	for _, hex := range names {
		digest := "sha256:" + hex
		rs := refs[digest]
		if len(rs) == 0 {
			// The referencing artifact may be in a member that could not be read.
			if !anyUnusable {
				v.add(4, "body_unreferenced", rankBody, "", "", digest, false)
			}
			continue
		}
		listed := inv.bodies[hex]
		got, err := inv.hashListed(v.fsys, "bodies/"+hex, listed)
		if errors.Is(err, errChanged) {
			v.changed = true
			return 0
		}
		mismatch := err != nil || got != digest
		for _, r := range rs {
			if !mismatch && r.a.Body.Length != listed.Size() {
				mismatch = true
			}
		}
		if mismatch {
			first := rs[0].m
			v.add(4, "body_digest_mismatch", rankRecord, first.attempt.JobID, first.pin.RecordID, "", false)
		}
		for _, r := range rs {
			if r.a.Custody != "public" && r.a.Body.Encryption == nil {
				v.add(4, "body_not_encrypted", rankRecord, r.m.attempt.JobID, r.m.pin.RecordID, "", true)
				break
			}
		}
	}
	var withheld int64
	for digest := range refs {
		if _, ok := inv.bodies[strings.TrimPrefix(digest, "sha256:")]; !ok {
			withheld++
		}
	}
	return withheld
}

// dispositions runs check 7. It returns the one disposition of each planned
// job that has exactly one, and the jobs it reported.
func (v *verifier) dispositions(ds []*records.Disposition) (map[string]*records.Disposition, map[string]bool) {
	count := map[string]int{}
	for _, d := range ds {
		count[d.JobID]++
	}
	unknown := map[string]bool{}
	for _, d := range ds {
		if !v.knownJob(d.JobID) && !unknown[d.JobID] {
			unknown[d.JobID] = true
			v.add(7, "job_not_in_plan", rankCampaign, d.JobID, "", "", true)
		}
	}
	byJob, reported := map[string]*records.Disposition{}, map[string]bool{}
	for _, j := range v.plan.Jobs {
		switch n := count[j.JobID]; {
		case n > 1:
			reported[j.JobID] = true
			v.add(7, "disposition_duplicate", rankCampaign, j.JobID, "", "", true)
		case n == 0 && j.Required:
			reported[j.JobID] = true
			v.add(7, "disposition_missing", rankCampaign, j.JobID, "", "", true)
		}
	}
	for _, d := range ds {
		if v.knownJob(d.JobID) && count[d.JobID] == 1 {
			byJob[d.JobID] = d
		}
	}
	return byJob, reported
}

// citations runs check 8 for each disposition and counts, per attempt, the
// citations by a disposition of its own job and task (for check 10).
//
// Each citation is judged on its own. A citation of a member already
// reported (unreadable, invalid or naming another plan) is not judged again,
// and neither is the task of a disposition whose task id was reported in
// check 6; everything else about the disposition still is.
func (v *verifier) citations(byJob map[string]*records.Disposition, badTask map[string]bool, members []*member) {
	byPin := map[records.Pin]*member{}
	for _, m := range members {
		byPin[m.pin] = m
	}
	for _, j := range v.plan.Jobs {
		d, ok := byJob[j.JobID]
		if !ok || d.State == "not_started" {
			continue
		}
		cited := append([]records.Pin{*d.Attempt}, d.EarlierAttempts...)
		mismatch := false
		seen := map[records.Pin]bool{}
		for _, p := range cited {
			m, isMember := byPin[p]
			switch {
			case seen[p] || !isMember:
				mismatch = true
			case !m.usable || m.planMismatch || m.jobUnknown || m.identityBad:
				// already reported for that member
			case m.attempt == nil || m.attempt.JobID != d.JobID || (m.attempt.TaskID != d.TaskID && !badTask[d.JobID]):
				mismatch = true
			default:
				m.citations++
			}
			seen[p] = true
		}
		if s, ok := byPin[*d.Attempt]; ok && s.usable && !s.planMismatch && s.attempt != nil && s.attempt.JobID == d.JobID {
			a := s.attempt
			if d.State != a.Result || d.Reason != a.OutcomeCode {
				mismatch = true
			}
			// The flags are compared only when both records have the plan's
			// shape; a record of the other shape is reported in check 11.
			if !s.wrongMode && !v.dispositionWrongMode(d) {
				if a.Budget != nil && *d.BudgetReached != a.Budget.Reached ||
					a.Cases != nil && *d.CasesComplete != a.Cases.Complete {
					mismatch = true
				}
			}
		}
		if mismatch {
			v.add(8, "disposition_attempt_mismatch", rankCampaign, d.JobID, "", "", true)
		}
	}
}

// conflicts runs check 9: two attempt records with the same attempt id
// (equivalently, after check 6, the same attempt number for one task).
func (v *verifier) conflicts(attempts []*member) {
	groups := map[string][]*member{}
	var order []string
	for _, m := range attempts {
		if m.planMismatch || m.jobUnknown || m.identityBad {
			continue
		}
		id := m.attempt.AttemptID
		if _, ok := groups[id]; !ok {
			order = append(order, id)
		}
		groups[id] = append(groups[id], m)
	}
	for _, id := range order {
		g := groups[id]
		if len(g) < 2 {
			continue
		}
		for _, m := range g {
			m.conflict = true
		}
		v.add(9, "attempt_conflict", rankRecord, g[0].attempt.JobID, "", "", true)
	}
}

// budget runs check 11: the planned budget equals the trusted plan's, and
// reached is true exactly when used is at least the planned budget.
func (v *verifier) budget(m *member) {
	a := m.attempt
	planned, _ := records.Micros(a.Budget.Planned)
	used, _ := records.Micros(a.Budget.Used)
	want := v.plan.budget[a.JobID]
	if planned != want || a.Budget.Reached != (used >= want) {
		v.add(11, "budget_mismatch", rankRecord, a.JobID, m.pin.RecordID, "", true)
	}
}

// attemptWrongMode reports an attempt shaped for the other profile mode:
// cases under a mutate plan; under a replay plan, a budget, or any of
// findings, coverage, a corpus or artifacts.
func (v *verifier) attemptWrongMode(m *member) bool {
	if v.plan.Profile.Mode != "replay" {
		return m.attempt.Cases != nil
	}
	return m.attempt.Budget != nil || m.mutateKeys
}

// dispositionWrongMode reports a disposition with the other mode's flag.
func (v *verifier) dispositionWrongMode(d *records.Disposition) bool {
	if v.plan.Profile.Mode == "replay" {
		return d.BudgetReached != nil
	}
	return d.CasesComplete != nil
}

// cases runs check 11 for a replay plan.
func (v *verifier) cases(m *member) {
	a := m.attempt
	j := v.plan.jobs[a.JobID]
	if !CasesConsistent(CaseFacts{
		Result: a.Result, Outcome: a.OutcomeCode, Executions: a.Observations.Executions,
		Cases: *a.Cases, PlanCases: j.ExpectedCases, PlanSeeds: j.Seeds.ManifestDigest,
	}) {
		v.add(11, "cases_mismatch", rankRecord, a.JobID, m.pin.RecordID, "", true)
	}
}

// limits runs check 12: each required control appears among the attempt's
// limits, and every limit naming it is at least as strict.
func (v *verifier) limits(m *member) {
	for _, req := range v.plan.RequiredControls {
		found := false
		for _, l := range m.attempt.WorkerClaims.Limits {
			if l.Control != req.Control {
				continue
			}
			if !atLeastAsStrict(l, req) {
				found = false
				break
			}
			found = true
		}
		if !found {
			v.add(12, "limit_not_demonstrated", rankRecord, m.attempt.JobID, m.pin.RecordID, "", true)
			return
		}
	}
}

func atLeastAsStrict(have, want records.Control) bool {
	switch {
	case want.Duration != "":
		h, err1 := records.Micros(have.Duration)
		w, err2 := records.Micros(want.Duration)
		return err1 == nil && err2 == nil && h <= w
	case want.Mebibytes != nil:
		return have.Mebibytes != nil && *have.Mebibytes <= *want.Mebibytes
	}
	return true
}

// custody runs check 13 for a mutate profile: no public artifact, and the
// final corpus manifest is encrypted.
func (v *verifier) custody(m *member) {
	a := m.attempt
	public, plain := false, a.Observations.Corpus != nil && a.Observations.Corpus.Encryption == nil
	for _, art := range a.Artifacts {
		if art.Custody == "public" {
			public = true
		}
		if art.Role == "corpus_manifest" && art.Body.Encryption == nil {
			plain = true
		}
	}
	if public {
		v.add(13, "public_custody_in_mutate", rankRecord, a.JobID, m.pin.RecordID, "", true)
	}
	if plain {
		v.add(13, "encryption_missing", rankRecord, a.JobID, m.pin.RecordID, "", true)
	}
}

// finish sorts the problems and fills in the three facts and the exit code.
func (v *verifier) finish(r *Report, byJob map[string]*records.Disposition, members []*member, withheld int64) *Report {
	codeIndex := map[string]int{}
	for i, c := range codes {
		codeIndex[c] = i
	}
	sort.SliceStable(v.problems, func(i, j int) bool {
		a, b := v.problems[i], v.problems[j]
		switch {
		case a.check != b.check:
			return a.check < b.check
		case a.rank != b.rank:
			return a.rank < b.rank
		case a.job != b.job:
			return a.job < b.job
		case a.RecordID != b.RecordID:
			return a.RecordID < b.RecordID
		case a.Body != b.Body:
			return a.Body < b.Body
		}
		return codeIndex[a.Code] < codeIndex[b.Code]
	})
	r.Validity.Problems = v.problems
	if r.Validity.Problems == nil {
		r.Validity.Problems = []Problem{}
	}
	if len(v.problems) > 0 {
		r.Validity.Status = "invalid"
		r.Completeness = Completeness{Status: "not_assessed"}
		r.Observations = Observations{Status: "not_assessed"}
		r.ExitCode = foundry.ExitDataCorrupt
		return r
	}
	r.Validity.Status = "valid"
	r.Validity.BodiesWithheld = &withheld

	byPin := map[records.Pin]*member{}
	for _, m := range members {
		byPin[m.pin] = m
	}
	states := []JobState{}
	findings := []Finding{}
	failures := []Failure{}
	fails := 0
	metrics := []JobMetrics{}
	complete := true
	jobIDs := make([]string, 0, len(byJob))
	for id := range byJob {
		jobIDs = append(jobIDs, id)
	}
	sort.Strings(jobIDs)
	for _, id := range jobIDs {
		d := byJob[id]
		required := v.plan.jobs[id].Required
		st := JobState{JobID: id, Required: required, State: d.State, Reason: d.Reason, BudgetReached: d.BudgetReached, CasesComplete: d.CasesComplete}
		if d.State == "not_started" {
			if required {
				complete = false
			}
			states = append(states, st)
			continue
		}
		supplying := byPin[*d.Attempt]
		cited := []*member{supplying}
		for _, p := range d.EarlierAttempts {
			cited = append(cited, byPin[p])
		}
		st.Attempts = len(cited)
		a := supplying.attempt
		if c := a.Cases; c != nil {
			st.Cases = &JobCases{Expected: v.plan.jobs[id].ExpectedCases, Evidence: c.Evidence, Run: c.Run, Failed: c.Failed}
		}
		states = append(states, st)
		// Check 11 has held the flags to the plan; a replay attempt's cases
		// are complete only if it succeeded.
		if required && (a.Cases != nil && !a.Cases.Complete || a.Budget != nil && (a.Result != "succeeded" || !a.Budget.Reached)) {
			complete = false
		}
		sort.Slice(cited, func(i, j int) bool { return cited[i].attempt.AttemptN < cited[j].attempt.AttemptN })
		for _, c := range cited {
			fs := c.attempt.Observations.Findings
			sorted := make([]Finding, 0, len(fs))
			for _, f := range fs {
				sorted = append(sorted, Finding{JobID: id, AttemptID: c.attempt.AttemptID, FindingID: f.FindingID, Kind: f.Kind})
			}
			sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].FindingID < sorted[j].FindingID })
			findings = append(findings, sorted...)
			if c.attempt.Cases != nil {
				for _, f := range c.attempt.Cases.Failures {
					failures = append(failures, Failure{JobID: id, AttemptID: c.attempt.AttemptID, Kind: f.Kind, Label: f.Label})
					if f.Kind == "fail" {
						fails++
					}
				}
			}
		}
		jm := JobMetrics{JobID: id, AttemptID: a.AttemptID, SubjectBinary: a.WorkerClaims.SubjectBinary, Executions: a.Observations.Executions}
		if cov := a.Observations.Coverage; len(cov) > 0 {
			last := cov[len(cov)-1]
			jm.Coverage = &Coverage{Engine: last.Engine, Unit: last.Unit, Value: last.Value}
		}
		metrics = append(metrics, jm)
	}
	r.Completeness = Completeness{Status: "complete", Jobs: &states}
	if !complete {
		r.Completeness.Status = "incomplete"
	}
	n := len(findings)
	r.Observations = Observations{Status: "reported", Basis: "worker_claim", FindingCount: &n, Findings: &findings, Jobs: &metrics}
	if v.plan.Profile.Mode == "replay" {
		r.Observations.FailEntryCount, r.Observations.Failures = &fails, &failures
	}
	switch {
	case n > 0 || fails > 0:
		r.ExitCode = foundry.ExitTestFailure
	case !complete:
		r.ExitCode = foundry.ExitTestInterrupted
	default:
		r.ExitCode = foundry.ExitSuccess
	}
	return r
}
