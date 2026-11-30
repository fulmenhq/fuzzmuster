package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"sort"
	"testing"
)

// These cases have several problems in one check and are built so that the
// order problems are found in differs from the report order. Each guard
// fails the test if a fixture change ever makes the two orders agree, since
// the case would then no longer pin the sort.

// Check 3 is reported campaign first, then by record id, although members
// are read in pin (digest) order.
func TestReportOrderWithinCheckThree(t *testing.T) {
	b := loadCase(t, "complete-clean")
	for _, m := range b.members {
		m["unadmitted"] = true // outside the record envelope schema
	}
	camp := b.campaign()["record_id"].(string)
	stream := b.attempt("parse_stream")["record_id"].(string)  // attempt-208a…
	record := b.attempt("parse_record")["record_id"].(string)  // attempt-24f3…
	render := b.attempt("render_record")["record_id"].(string) // attempt-2e79…
	want := []string{camp, stream, record, render}

	byDigest := append([]map[string]any{}, b.members...)
	sort.Slice(byDigest, func(i, j int) bool { return b.digest(byDigest[i]) < b.digest(byDigest[j]) })
	var read []string
	for _, m := range byDigest {
		read = append(read, m["record_id"].(string))
	}
	if read[0] == camp {
		t.Fatalf("the campaign is read first %v; the case no longer pins campaign rank", read)
	}
	attemptsRead := []string{}
	for _, id := range read {
		if id != camp {
			attemptsRead = append(attemptsRead, id)
		}
	}
	if reflect.DeepEqual(attemptsRead, want[1:]) {
		t.Fatalf("attempts are read in record id order %v; the case no longer pins record order", attemptsRead)
	}

	var lines []string
	for _, id := range want {
		lines = append(lines, "record_invalid  "+id)
	}
	expect(t, problems(t, b.files(), cleanPlan(t)), lines...)
}

// Check 6 is reported campaign first, then by job, although attempts are
// checked before the campaign's dispositions, and the dispositions are
// listed here in reverse job order.
func TestReportOrderWithinCheckSix(t *testing.T) {
	b := loadCase(t, "complete-clean")
	camp := b.campaign()
	jobs := payload(camp)["jobs"].([]any)
	byJob := map[string]map[string]any{}
	for _, j := range jobs {
		d := j.(map[string]any)
		byJob[d["job_id"].(string)] = d
	}
	bad := "sha256:" + fmt.Sprintf("%064d", 0)
	byJob["parse_record"]["task_id"] = bad
	byJob["render_record"]["task_id"] = bad
	payload(camp)["jobs"] = []any{byJob["render_record"], byJob["parse_stream"], byJob["parse_record"]}
	a := b.attempt("parse_stream")
	payload(a)["task_id"] = bad
	campID, attemptID := camp["record_id"].(string), a["record_id"].(string)
	expect(t, problems(t, b.files(), cleanPlan(t)),
		"identity_mismatch parse_record "+campID,
		"identity_mismatch render_record "+campID,
		"identity_mismatch parse_stream "+attemptID,
	)
}

// Two check-4 problems on one record, with no body in either line, are
// reported in problem-code order although the bodies are read in digest
// order: body_digest_mismatch before body_not_encrypted.
func TestReportOrderWithinCheckFour(t *testing.T) {
	b := loadCase(t, "complete-clean")
	a := b.attempt("parse_record")
	var logBody string
	for _, art := range payload(a)["artifacts"].([]any) {
		art := art.(map[string]any)
		body := art["body"].(map[string]any)
		switch art["role"] {
		case "engine_log":
			delete(body, "encryption") // private and plain: body_not_encrypted
			logBody = body["digest"].(string)
		}
	}
	// A corpus manifest body that sorts after the log body, bundled with a
	// length one byte off its listed size: body_digest_mismatch.
	var data []byte
	var digest string
	for i := 0; ; i++ {
		data = []byte(fmt.Sprintf("corpus manifest %d", i))
		sum := sha256.Sum256(data)
		digest = "sha256:" + hex.EncodeToString(sum[:])
		if digest > logBody {
			break
		}
	}
	for _, art := range payload(a)["artifacts"].([]any) {
		art := art.(map[string]any)
		if art["role"] == "corpus_manifest" {
			body := art["body"].(map[string]any)
			body["digest"], body["length"] = digest, len(data)+1
		}
	}
	b.bodies[digest[len("sha256:"):]] = data
	id := a["record_id"].(string)
	expect(t, problems(t, b.files(), cleanPlan(t)),
		"body_digest_mismatch  "+id,
		"body_not_encrypted parse_record "+id,
	)
}
