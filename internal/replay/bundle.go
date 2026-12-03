package replay

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// jobRun is what one job produced. A job that never started has a nil
// outcome.
type jobRun struct {
	job     records.PlanJob
	outcome *Outcome
	binary  string // the subject binary's byte digest
	started time.Time
	ended   time.Time
}

// bundleInput is everything the bundle records are built from.
type bundleInput struct {
	plan         *records.Plan
	planDigest   string
	goos, goarch string
	tool         string // provenance tool, e.g. "fuzzmuster 0.1.0"
	runs         []jobRun
	closedAt     time.Time
}

// instant formats a time as a durable-record instant.
func instant(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func hexOf(digest string) string { return strings.TrimPrefix(digest, "sha256:") }

// record is a durable-record/v1 envelope.
type record struct {
	V               int            `json:"v"`
	Stream          string         `json:"stream"`
	RecordID        string         `json:"record_id"`
	Revision        int64          `json:"revision"`
	PayloadContract string         `json:"payload_contract"`
	Payload         any            `json:"payload"`
	Provenance      map[string]any `json:"provenance"`
	ProducedAt      map[string]any `json:"produced_at"`
	Classification  map[string]any `json:"classification"`
}

// envelope wraps a payload. Replay records are classified confidential, as
// every v0 record is: reviewing seeds does not make a campaign's metadata
// public, and replay has no authority to declassify. Publishing a bundle is
// the operator's decision.
func envelope(stream, id, contract string, payload any, actor, tool string, at time.Time) record {
	return record{
		V: 1, Stream: stream, RecordID: id, Revision: 1, PayloadContract: contract, Payload: payload,
		Provenance:     map[string]any{"actor_kind": "process", "actor": actor, "tool": tool},
		ProducedAt:     map[string]any{"instant": instant(at), "source": "producer_clock"},
		Classification: map[string]any{"retention": "standard", "sensitivity": "1-confidential"},
	}
}

type pin struct {
	Stream   string `json:"stream"`
	RecordID string `json:"record_id"`
	Revision int64  `json:"revision"`
	Digest   string `json:"digest"`
}

func pinOf(r record, digest string) pin {
	return pin{r.Stream, r.RecordID, r.Revision, digest}
}

// ids are a job's task id and its attempt 1 id under the plan.
func ids(planDigest, jobID string) (string, string, error) {
	tid, err := canonjson.Digest(map[string]any{
		"authority": "fuzzmuster-plan-" + hexOf(planDigest), "invocation_key": jobID, "v": 0,
	})
	if err != nil {
		return "", "", err
	}
	aid, err := canonjson.Digest(map[string]any{"attempt_n": 1, "task_id": tid, "v": 0})
	return tid, aid, err
}

// casesDoc is a replay attempt's cases, with run and failed present only
// for per-case evidence and labels only when published.
func casesDoc(c records.Cases) map[string]any {
	failures := make([]map[string]any, 0, len(c.Failures))
	for _, f := range c.Failures {
		e := map[string]any{"kind": f.Kind}
		if f.Label != "" {
			e["label"] = f.Label
		}
		failures = append(failures, e)
	}
	d := map[string]any{
		"expected": c.Expected, "seed_manifest_digest": c.SeedManifestDigest,
		"evidence": c.Evidence, "complete": c.Complete, "failures": failures,
	}
	if c.Run != nil {
		d["run"], d["failed"] = *c.Run, *c.Failed
	}
	return d
}

// limits are the plan's required controls as the supervisor enforced them.
func limits(p *records.Plan) []map[string]any {
	out := []map[string]any{}
	for _, c := range p.RequiredControls {
		l := map[string]any{"control": c.Control, "enforced_by": "supervisor"}
		if c.Duration != "" {
			l["duration"] = c.Duration
		}
		out = append(out, l)
	}
	return out
}

// writeBundle writes the bundle into a new directory beside out and renames
// it to out. A crash leaves no out, or a complete bundle.
func writeBundle(out string, in bundleInput) error {
	parent := filepath.Dir(out)
	tmp, err := os.MkdirTemp(parent, ".fuzzmuster-replay-*")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	if err := os.Mkdir(filepath.Join(tmp, "records"), 0o755); err != nil {
		return err
	}
	write := func(r record) (pin, error) {
		d, err := canonjson.Digest(r)
		if err != nil {
			return pin{}, err
		}
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return pin{}, err
		}
		name := filepath.Join(tmp, "records", hexOf(d)+".json")
		return pinOf(r, d), os.WriteFile(name, append(b, '\n'), 0o644)
	}

	var members []pin
	var jobs []map[string]any
	for _, r := range in.runs {
		tid, aid, err := ids(in.planDigest, r.job.JobID)
		if err != nil {
			return err
		}
		disp := map[string]any{"job_id": r.job.JobID, "task_id": tid}
		if r.outcome == nil {
			disp["state"], disp["reason"], disp["cases_complete"] = "not_started", "interrupted", false
			jobs = append(jobs, disp)
			continue
		}
		o := r.outcome
		payload := map[string]any{
			"v": 0, "plan_digest": in.planDigest, "job_id": r.job.JobID, "task_id": tid,
			"attempt_n": 1, "attempt_id": aid, "result": o.Result, "outcome_code": o.Code,
			"cases": casesDoc(o.Cases),
			"worker_claims": map[string]any{
				"platform":       map[string]any{"os": in.goos, "arch": in.goarch},
				"subject_binary": r.binary,
				"toolchain":      in.plan.Toolchain,
				"limits":         limits(in.plan),
				"started_at":     instant(r.started),
				"ended_at":       instant(r.ended),
			},
			"observations": map[string]any{"executions": o.Executions},
		}
		rec := envelope(records.StreamAttempt, "attempt-"+hexOf(aid), records.ContractAttempt,
			payload, "fuzzmuster-worker", in.tool, r.ended)
		p, err := write(rec)
		if err != nil {
			return err
		}
		members = append(members, p)
		disp["state"], disp["reason"], disp["cases_complete"], disp["attempt"] = o.Result, o.Code, o.Cases.Complete, p
		jobs = append(jobs, disp)
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i]["job_id"].(string) < jobs[j]["job_id"].(string) })

	campaign := envelope(records.StreamCampaign, "campaign-"+hexOf(in.planDigest), records.ContractCampaign,
		map[string]any{"v": 0, "plan_digest": in.planDigest, "host_check": map[string]any{"status": "supported"}, "jobs": jobs},
		"fuzzmuster-collector", in.tool, in.closedAt)
	p, err := write(campaign)
	if err != nil {
		return err
	}
	members = append(members, p)
	sort.Slice(members, func(i, j int) bool {
		a, b := members[i], members[j]
		if a.Digest != b.Digest {
			return a.Digest < b.Digest
		}
		if a.Stream != b.Stream {
			return a.Stream < b.Stream
		}
		return a.RecordID < b.RecordID
	})
	set := make([]map[string]any, 0, len(members))
	for _, m := range members {
		set = append(set, map[string]any{"pin": m})
	}
	bundle := envelope(records.StreamBundle, "bundle-"+hexOf(in.planDigest), records.ContractCollection,
		map[string]any{"kind": "set", "members": set, "member_count": len(set), "closure_claim": "none"},
		"fuzzmuster-collector", in.tool, in.closedAt)
	b, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "bundle.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, out); err != nil {
		var le *os.LinkError
		if errors.As(err, &le) {
			return refuse(OutUnwritable, "--out could not be created from the written bundle (it may have appeared meanwhile); nothing was replaced")
		}
		return err
	}
	ok = true
	return nil
}
