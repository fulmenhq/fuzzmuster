package verify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
)

// bundle is an editable copy of a fixture bundle. Records are decoded JSON;
// files() re-pins every citation and rebuilds bundle.json, so a test changes
// one fact and gets an otherwise consistent bundle.
type bundle struct {
	t       *testing.T
	head    map[string]any
	members []map[string]any
	bodies  map[string][]byte
	extra   fstest.MapFS
}

func loadCase(t *testing.T, name string) *bundle {
	t.Helper()
	dir := filepath.Join(fixtures, "cases", name, "bundle")
	b := &bundle{t: t, bodies: map[string][]byte{}, extra: fstest.MapFS{}}
	b.head = decode(t, readFile(t, filepath.Join(dir, "bundle.json"))).(map[string]any)
	files, _ := filepath.Glob(filepath.Join(dir, "records", "*.json"))
	for _, f := range files {
		b.members = append(b.members, decode(t, readFile(t, f)).(map[string]any))
	}
	bodies, _ := filepath.Glob(filepath.Join(dir, "bodies", "*"))
	for _, f := range bodies {
		b.bodies[filepath.Base(f)] = readFile(t, f)
	}
	return b
}

func cleanPlan(t *testing.T) []byte {
	return readFile(t, filepath.Join(fixtures, "plans", "toyparse-linux-mutate.plan.json"))
}

func (b *bundle) digest(v any) string {
	d, err := canonjson.Digest(v)
	if err != nil {
		b.t.Fatal(err)
	}
	return d
}

func payload(rec map[string]any) map[string]any { return rec["payload"].(map[string]any) }

// campaign returns the campaign record.
func (b *bundle) campaign() map[string]any {
	for _, m := range b.members {
		if m["stream"] == "fuzzmuster.campaign" {
			return m
		}
	}
	b.t.Fatal("no campaign")
	return nil
}

// attempt returns the attempt record of a job.
func (b *bundle) attempt(job string) map[string]any {
	for _, m := range b.members {
		if m["stream"] == "fuzzmuster.attempt" && payload(m)["job_id"] == job {
			return m
		}
	}
	b.t.Fatal("no attempt for " + job)
	return nil
}

func clone(t *testing.T, v any) map[string]any {
	raw, _ := json.Marshal(v)
	return decode(t, raw).(map[string]any)
}

func (b *bundle) pin(rec map[string]any) map[string]any {
	return map[string]any{"stream": rec["stream"], "record_id": rec["record_id"], "revision": rec["revision"], "digest": b.digest(rec)}
}

// repin points every disposition citation at the current digest of the
// attempt record with the cited record id.
func (b *bundle) repin() {
	byID := map[string]map[string]any{}
	for _, m := range b.members {
		if m["stream"] == "fuzzmuster.attempt" {
			byID[m["record_id"].(string)] = m
		}
	}
	for _, m := range b.members {
		if m["stream"] != "fuzzmuster.campaign" {
			continue
		}
		for _, j := range payload(m)["jobs"].([]any) {
			d := j.(map[string]any)
			if p, ok := d["attempt"].(map[string]any); ok {
				if a, ok := byID[p["record_id"].(string)]; ok {
					d["attempt"] = b.pin(a)
				}
			}
			if es, ok := d["earlier_attempts"].([]any); ok {
				for i, e := range es {
					if a, ok := byID[e.(map[string]any)["record_id"].(string)]; ok {
						es[i] = b.pin(a)
					}
				}
			}
		}
	}
}

// files writes the bundle: records named by digest, bundle.json listing them
// in set order, the bodies and any extra entries.
func (b *bundle) files() fstest.MapFS {
	b.repin()
	out := fstest.MapFS{}
	var pins []map[string]any
	for _, m := range b.members {
		p := b.pin(m)
		pins = append(pins, p)
		raw, _ := json.Marshal(m)
		out["records/"+strings.TrimPrefix(p["digest"].(string), "sha256:")+".json"] = &fstest.MapFile{Data: raw}
	}
	sort.Slice(pins, func(i, j int) bool {
		a, c := pins[i], pins[j]
		if a["digest"] != c["digest"] {
			return a["digest"].(string) < c["digest"].(string)
		}
		return a["record_id"].(string) < c["record_id"].(string)
	})
	members := []any{}
	for _, p := range pins {
		members = append(members, map[string]any{"pin": p})
	}
	pl := payload(b.head)
	pl["members"], pl["member_count"] = members, len(members)
	raw, _ := json.Marshal(b.head)
	out["bundle.json"] = &fstest.MapFile{Data: raw}
	for name, data := range b.bodies {
		out["bodies/"+name] = &fstest.MapFile{Data: data}
	}
	for name, f := range b.extra {
		out[name] = f
	}
	return out
}

// problems runs verify and returns "code job record body" lines.
func problems(t *testing.T, fsys fs.FS, plan []byte) []string {
	t.Helper()
	r, err := Verify(fsys, plan)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range r.Validity.Problems {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s %s", p.Code, p.JobID, p.RecordID, p.Body)))
	}
	if (len(out) > 0) != (r.ExitCode == foundry.ExitDataCorrupt) {
		t.Errorf("exit %d with %d problems", r.ExitCode, len(out))
	}
	return out
}

func expect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got == nil {
		got = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("problems:\n got %q\nwant %q", got, want)
	}
}

func TestBuilderReproducesCleanCase(t *testing.T) {
	b := loadCase(t, "complete-clean")
	expect(t, problems(t, b.files(), cleanPlan(t)))
}

func TestDispositionDuplicate(t *testing.T) {
	b := loadCase(t, "complete-clean")
	jobs := payload(b.campaign())["jobs"].([]any)
	payload(b.campaign())["jobs"] = append(jobs, clone(t, jobs[0]))
	expect(t, problems(t, b.files(), cleanPlan(t)), "disposition_duplicate parse_record")
}

func TestDispositionJobNotInPlan(t *testing.T) {
	b := loadCase(t, "complete-clean")
	c := payload(b.campaign())
	c["jobs"] = append(c["jobs"].([]any), map[string]any{
		"job_id": "extra", "task_id": "sha256:" + strings.Repeat("0", 64),
		"state": "not_started", "reason": "unsupported_host", "budget_reached": false,
	})
	expect(t, problems(t, b.files(), cleanPlan(t)), "job_not_in_plan extra")
}

func TestAttemptJobNotInPlan(t *testing.T) {
	b := loadCase(t, "uncited-attempt")
	var extra map[string]any
	for _, m := range b.members {
		if m["stream"] == "fuzzmuster.attempt" && payload(m)["attempt_n"] == float64(2) {
			extra = m
		}
	}
	payload(extra)["job_id"] = "extra"
	expect(t, problems(t, b.files(), cleanPlan(t)), "job_not_in_plan extra "+extra["record_id"].(string))
}

func TestDispositionTaskIDReportedOnce(t *testing.T) {
	b := loadCase(t, "complete-clean")
	camp := b.campaign()
	payload(camp)["jobs"].([]any)[1].(map[string]any)["task_id"] = "sha256:" + strings.Repeat("1", 64)
	expect(t, problems(t, b.files(), cleanPlan(t)), "identity_mismatch parse_stream "+camp["record_id"].(string))
}

func TestCampaignDuplicate(t *testing.T) {
	b := loadCase(t, "complete-clean")
	first := b.campaign()
	second := clone(t, first)
	second["revision"] = 2
	second["supersedes"] = map[string]any{"revision": 1, "digest": b.digest(first)}
	b.members = append(b.members, second)
	id := first["record_id"].(string)
	expect(t, problems(t, b.files(), cleanPlan(t)), "campaign_duplicate  "+id, "campaign_duplicate  "+id)
}

func TestCampaignMissing(t *testing.T) {
	b := loadCase(t, "complete-clean")
	var keep []map[string]any
	for _, m := range b.members {
		if m["stream"] != "fuzzmuster.campaign" {
			keep = append(keep, m)
		}
	}
	b.members = keep
	expect(t, problems(t, b.files(), cleanPlan(t)), "campaign_missing")
}

func TestDispositionCitesAttemptTwice(t *testing.T) {
	b := loadCase(t, "retry-complete")
	d := payload(b.campaign())["jobs"].([]any)[2].(map[string]any)
	d["earlier_attempts"] = []any{d["attempt"]}
	r2 := b.attempt("render_record")
	for _, m := range b.members {
		if m["stream"] == "fuzzmuster.attempt" && payload(m)["attempt_n"] == float64(2) {
			r2 = m
		}
	}
	d["attempt"] = b.pin(r2)
	d["earlier_attempts"] = []any{b.pin(r2)}
	var r1 string
	for _, m := range b.members {
		if m["stream"] == "fuzzmuster.attempt" && payload(m)["job_id"] == "render_record" && payload(m)["attempt_n"] == float64(1) {
			r1 = m["record_id"].(string)
		}
	}
	expect(t, problems(t, b.files(), cleanPlan(t)),
		"disposition_attempt_mismatch render_record", "attempt_not_cited render_record "+r1)
}

// An invalid-JSON member and a well-formed altered member are
// distinguished.
func TestMemberOutsideSubsetIsRecordInvalid(t *testing.T) {
	for name, edit := range map[string]func([]byte) []byte{
		"not json":      func([]byte) []byte { return []byte("not json") },
		"duplicate key": func(raw []byte) []byte { return append([]byte(`{"v":1,`), raw[1:]...) },
		"fraction": func(raw []byte) []byte {
			return bytes.Replace(raw, []byte(`"revision":1`), []byte(`"revision":1.0`), 1)
		},
		"unsafe integer": func(raw []byte) []byte {
			return bytes.Replace(raw, []byte(`"revision":1`), []byte(`"revision":9007199254740992`), 1)
		},
		"oversize": func(raw []byte) []byte {
			return append(raw, bytes.Repeat([]byte(" "), MaxRecordBytes)...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := loadCase(t, "complete-clean")
			fsys := b.files()
			id := b.attempt("parse_stream")["record_id"].(string)
			path := "records/" + strings.TrimPrefix(b.digest(b.attempt("parse_stream")), "sha256:") + ".json"
			fsys[path].Data = edit(fsys[path].Data)
			expect(t, problems(t, fsys, cleanPlan(t)), "record_invalid  "+id)
		})
	}
	t.Run("well-formed altered", func(t *testing.T) {
		b := loadCase(t, "complete-clean")
		fsys := b.files()
		id := b.attempt("parse_stream")["record_id"].(string)
		path := "records/" + strings.TrimPrefix(b.digest(b.attempt("parse_stream")), "sha256:") + ".json"
		fsys[path].Data = bytes.Replace(fsys[path].Data, []byte(`"executions":11900000`), []byte(`"executions":1`), 1)
		expect(t, problems(t, fsys, cleanPlan(t)), "member_digest_mismatch  "+id)
	})
}

// A started attempt without subject_binary is record_invalid.
func TestAttemptWithoutSubjectBinaryIsRecordInvalid(t *testing.T) {
	b := loadCase(t, "complete-clean")
	a := b.attempt("render_record")
	delete(payload(a)["worker_claims"].(map[string]any), "subject_binary")
	expect(t, problems(t, b.files(), cleanPlan(t)), "record_invalid  "+a["record_id"].(string))
}

func TestRecordEnvelopeRules(t *testing.T) {
	for name, edit := range map[string]func(map[string]any){
		"attempt revision 2": func(a map[string]any) {
			a["revision"] = 2
			a["supersedes"] = map[string]any{"revision": 1, "digest": "sha256:" + strings.Repeat("2", 64)}
		},
		"attempt record id": func(a map[string]any) { a["record_id"] = "attempt-" + strings.Repeat("3", 64) },
		"attempt stream":    func(a map[string]any) { a["stream"] = "fuzzmuster.other" },
		"unknown member":    func(a map[string]any) { a["unadmitted"] = true },
		"unknown contract":  func(a map[string]any) { a["payload_contract"] = "contract: other/v0" },
		"body, no payload": func(a map[string]any) {
			delete(a, "payload")
			a["body"] = map[string]any{"digest": "sha256:" + strings.Repeat("4", 64), "length": 1, "media_type": "application/json"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := loadCase(t, "complete-clean")
			a := b.attempt("render_record")
			edit(a)
			// The campaign cites the record by its new id, so it still resolves.
			d := payload(b.campaign())["jobs"].([]any)[2].(map[string]any)
			d["attempt"] = b.pin(a)
			expect(t, problems(t, b.files(), cleanPlan(t)), "record_invalid  "+a["record_id"].(string))
		})
	}
}

func TestSupersedesRevisionOneBefore(t *testing.T) {
	b := loadCase(t, "retry-complete")
	c := b.campaign()
	c["supersedes"].(map[string]any)["revision"] = 3
	c["revision"] = 2
	expect(t, problems(t, b.files(), cleanPlan(t)), "record_invalid  "+c["record_id"].(string))
}

func TestBodyLengthMismatch(t *testing.T) {
	b := loadCase(t, "complete-clean")
	a := b.attempt("parse_record")
	arts := payload(a)["artifacts"].([]any)
	body := arts[len(arts)-1].(map[string]any)["body"].(map[string]any)
	body["length"] = body["length"].(float64) + 1
	expect(t, problems(t, b.files(), cleanPlan(t)), "body_digest_mismatch  "+a["record_id"].(string))
}

func TestUnusableMemberSuppressesUnreferencedBody(t *testing.T) {
	b := loadCase(t, "complete-clean")
	fsys := b.files()
	a := b.attempt("parse_record")
	path := "records/" + strings.TrimPrefix(b.digest(a), "sha256:") + ".json"
	fsys[path].Data = []byte("{")
	expect(t, problems(t, fsys, cleanPlan(t)), "record_invalid  "+a["record_id"].(string))
}

func TestBundleEntriesNotAdmitted(t *testing.T) {
	for name, add := range map[string]fstest.MapFS{
		"extra top-level file": {"notes.txt": {Data: []byte("x")}},
		"subdirectory":         {"records/sub/x": {Data: []byte("x")}},
		"misnamed record":      {"records/record.json": {Data: []byte("{}")}},
		"uppercase body name":  {"bodies/" + strings.Repeat("A", 64): {Data: []byte("x")}},
		"unpinned record":      {"records/" + strings.Repeat("5", 64) + ".json": {Data: []byte("{}")}},
		"symlink body":         {"bodies/" + strings.Repeat("6", 64): {Data: []byte("x"), Mode: fs.ModeSymlink}},
		"symlink bundle.json":  {"bundle.json": {Data: []byte("{}"), Mode: fs.ModeSymlink}},
	} {
		t.Run(name, func(t *testing.T) {
			b := loadCase(t, "complete-clean")
			b.extra = add
			expect(t, problems(t, b.files(), cleanPlan(t)), "bundle_invalid")
		})
	}
}

func TestBundleRecordRules(t *testing.T) {
	for name, edit := range map[string]func(fstest.MapFS){
		"missing bundle.json": func(f fstest.MapFS) { delete(f, "bundle.json") },
		"not json":            func(f fstest.MapFS) { f["bundle.json"].Data = []byte("[") },
		"member count": func(f fstest.MapFS) {
			f["bundle.json"].Data = bytes.Replace(f["bundle.json"].Data, []byte(`"member_count":4`), []byte(`"member_count":3`), 1)
		},
		"list kind": func(f fstest.MapFS) {
			f["bundle.json"].Data = bytes.Replace(f["bundle.json"].Data, []byte(`"kind":"set"`), []byte(`"kind":"list"`), 1)
		},
		"closure claim omitted": func(f fstest.MapFS) {
			f["bundle.json"].Data = bytes.Replace(f["bundle.json"].Data, []byte(`"closure_claim":"none",`), nil, 1)
		},
		"closure claimed": func(f fstest.MapFS) {
			f["bundle.json"].Data = bytes.Replace(f["bundle.json"].Data, []byte(`"closure_claim":"none"`), []byte(`"closure_claim":"complete_at_write"`), 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := loadCase(t, "complete-clean")
			fsys := b.files()
			edit(fsys)
			expect(t, problems(t, fsys, cleanPlan(t)), "bundle_invalid")
		})
	}
	t.Run("members out of order or repeated", func(t *testing.T) {
		for _, swap := range []bool{true, false} {
			b := loadCase(t, "complete-clean")
			fsys := b.files()
			head := decode(t, fsys["bundle.json"].Data).(map[string]any)
			ms := payload(head)["members"].([]any)
			if swap {
				ms[0], ms[1] = ms[1], ms[0]
			} else {
				ms[1] = ms[0]
			}
			fsys["bundle.json"].Data, _ = json.Marshal(head)
			expect(t, problems(t, fsys, cleanPlan(t)), "bundle_invalid")
		}
	})
}

// A real symlink on disk is never followed: os.Root's listing reports it as
// a link and the bundle is refused.
func TestSymlinkOnDiskRefused(t *testing.T) {
	dir := t.TempDir()
	b := loadCase(t, "complete-clean")
	for name, f := range b.files() {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "bodies", strings.Repeat("7", 64))); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on this Windows host")
		}
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	expect(t, problems(t, DirFS(root), cleanPlan(t)), "bundle_invalid")
}

func TestUnusablePlan(t *testing.T) {
	good := cleanPlan(t)
	dupJob := decode(t, good).(map[string]any)
	jobs := dupJob["jobs"].([]any)
	dupJob["jobs"] = append(jobs, jobs[0])
	dupRaw, _ := json.Marshal(dupJob)
	for name, raw := range map[string][]byte{
		"not json":                      []byte("{"),
		"duplicate key":                 append([]byte(`{"v":0,`), good[1:]...),
		"schema":                        bytes.Replace(good, []byte(`"fuzzmuster.plan"`), []byte(`"other"`), 1),
		"duplicate job":                 dupRaw,
		"fraction":                      bytes.Replace(good, []byte(`"count": 3`), []byte(`"count": 3.0`), 1),
		"oversize":                      append(good, bytes.Repeat([]byte(" "), MaxPlanBytes)...),
		"unsafe integer":                bytes.Replace(good, []byte(`"mebibytes": 1024`), []byte(`"mebibytes": 9007199254740993`), 1),
		"control duration out of range": bytes.Replace(good, []byte(`"PT10S"`), []byte(`"P9999999999999W"`), 1),
	} {
		t.Run(name, func(t *testing.T) {
			if bytes.Equal(raw, good) {
				t.Fatal("edit did not apply")
			}
			_, err := Verify(fstest.MapFS{}, raw)
			var pe *PlanError
			if !errors.As(err, &pe) {
				t.Fatalf("err = %v, want a PlanError", err)
			}
		})
	}
}

// The digests the Python fixture builder wrote (record file names, pins and
// the plan digest in every expectation) recompute identically through
// canonprims. The builder shares no code with fuzzmuster, so this is the
// cross-check of the JCS dependency.
func TestCanonAgreesWithFixtureOracle(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(fixtures, "cases", "*", "bundle", "records", "*.json"))
	if len(files) < 60 {
		t.Fatalf("only %d record files", len(files))
	}
	checked := 0
	for _, f := range files {
		if strings.Contains(f, filepath.Join("changed-artifact", "")) {
			continue // edited after collection on purpose
		}
		doc, err := canonjson.Parse(readFile(t, f), MaxRecordBytes)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if want := "sha256:" + strings.TrimSuffix(filepath.Base(f), ".json"); doc.Digest != want {
			t.Errorf("%s: canon digest %s", f, doc.Digest)
		}
		checked++
	}
	plans, _ := filepath.Glob(filepath.Join(fixtures, "plans", "*.plan.json"))
	for _, p := range plans {
		doc, err := canonjson.Parse(readFile(t, p), MaxPlanBytes)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		dirs, _ := filepath.Glob(filepath.Join(fixtures, "cases", "*"))
		for _, d := range dirs {
			var meta struct{ Plan string }
			_ = json.Unmarshal(readFile(t, filepath.Join(d, "case.json")), &meta)
			if filepath.Base(meta.Plan) != filepath.Base(p) {
				continue
			}
			exp := decode(t, readFile(t, filepath.Join(d, "expected.json"))).(map[string]any)
			if exp["plan_digest"] != doc.Digest {
				t.Errorf("%s: plan digest %s, expected.json in %s says %s", p, doc.Digest, d, exp["plan_digest"])
			}
			found = true
		}
		if !found {
			t.Errorf("%s: no case uses this plan", p)
		}
	}
	t.Logf("%d record digests and %d plan digests agree", checked, len(plans))
}

func TestFindingIDRepeatedInAttempt(t *testing.T) {
	b := loadCase(t, "incomplete-with-finding")
	a := b.attempt("parse_stream")
	obs := payload(a)["observations"].(map[string]any)
	fs := obs["findings"].([]any)
	obs["findings"] = append(fs, clone(t, fs[0]))
	expect(t, problems(t, b.files(), cleanPlan(t)), "record_invalid  "+a["record_id"].(string))
}

// A citation of a member already reported does not hide an independent
// fault in the same disposition.
func TestCombinedFaultsBothReported(t *testing.T) {
	b := loadCase(t, "retry-complete")
	var r1 map[string]any
	for _, m := range b.members {
		if m["stream"] == "fuzzmuster.attempt" && payload(m)["job_id"] == "render_record" && payload(m)["attempt_n"] == float64(1) {
			r1 = m
		}
	}
	payload(b.campaign())["jobs"].([]any)[2].(map[string]any)["reason"] = "finding_stop"
	fsys := b.files()
	delete(fsys, "records/"+strings.TrimPrefix(b.digest(r1), "sha256:")+".json")
	expect(t, problems(t, fsys, cleanPlan(t)),
		"member_unresolved  "+r1["record_id"].(string), "disposition_attempt_mismatch render_record")
}

func TestBundleIDNamesCampaignPlan(t *testing.T) {
	b := loadCase(t, "complete-clean")
	b.head["record_id"] = "bundle-" + strings.Repeat("0", 64)
	expect(t, problems(t, b.files(), cleanPlan(t)), "bundle_invalid")
}

// body_not_encrypted names the first offending reference.
func TestBodyNotEncryptedNamesFirstOffendingReference(t *testing.T) {
	b := loadCase(t, "complete-clean")
	arts := payload(b.attempt("parse_record"))["artifacts"].([]any)
	log := clone(t, arts[len(arts)-1])
	delete(log["body"].(map[string]any), "encryption")
	ps := b.attempt("parse_stream")
	payload(ps)["artifacts"] = append(payload(ps)["artifacts"].([]any), log)
	expect(t, problems(t, b.files(), cleanPlan(t)), "body_not_encrypted parse_stream "+ps["record_id"].(string))
}

func TestListingIsBounded(t *testing.T) {
	b := loadCase(t, "complete-clean")
	for i := 0; i < MaxBodyFiles+1; i++ {
		b.extra[fmt.Sprintf("bodies/%064x", i)] = &fstest.MapFile{}
	}
	expect(t, problems(t, b.files(), cleanPlan(t)), "bundle_invalid")
}

// changingFS lists from base but opens some names from a replacement, as a
// concurrent writer could between listing and reading.
type changingFS struct {
	base, swapped fstest.MapFS
}

func (c changingFS) Open(name string) (fs.File, error) {
	if _, ok := c.swapped[name]; ok {
		return c.swapped.Open(name)
	}
	if _, ok := c.swapped["gone:"+name]; ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if _, ok := c.swapped["denied:"+name]; ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return c.base.Open(name)
}

func TestFileChangedAfterListing(t *testing.T) {
	b := loadCase(t, "complete-clean")
	base := b.files()
	var body, record string
	for name := range base {
		switch {
		case strings.HasPrefix(name, "bodies/"):
			body = name
		case strings.HasPrefix(name, "records/") && record == "":
			record = name
		}
	}
	grown := append(append([]byte{}, base[body].Data...), 'x')
	for name, swap := range map[string]fstest.MapFS{
		"body grows":        {body: {Data: grown}},
		"body becomes link": {body: {Data: base[body].Data, Mode: fs.ModeSymlink}},
		"record shrinks":    {record: {Data: base[record].Data[:10]}},
		"record vanishes":   {"gone:" + record: {}},
		"record denied":     {"denied:" + record: {}},
		"body denied":       {"denied:" + body: {}},
		"bundle.json grows": {"bundle.json": {Data: append(append([]byte{}, base["bundle.json"].Data...), ' ')}},
	} {
		t.Run(name, func(t *testing.T) {
			expect(t, problems(t, changingFS{base, swap}, cleanPlan(t)), "bundle_invalid")
		})
	}
}

// hookFS runs a function before opening a name, to change the bundle on
// disk between listing and reading.
type hookFS struct {
	inner fs.FS
	name  string
	hook  func()
}

func (h hookFS) Open(name string) (fs.File, error) {
	if name == h.name && h.hook != nil {
		h.hook()
	}
	return h.inner.Open(name)
}

func writeBundle(t *testing.T, files fstest.MapFS) string {
	t.Helper()
	dir := t.TempDir()
	for name, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// On disk: a body replaced after listing by another file with the same
// bytes, size and time, by a link out of the root, by a link loop or by a
// FIFO is refused, and the FIFO does not block the verifier.
func TestOnDiskSwapAfterListing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file identity and FIFOs are checked on Unix only")
	}
	b := loadCase(t, "complete-clean")
	files := b.files()
	var body string
	for name := range files {
		if strings.HasPrefix(name, "bodies/") {
			body = name
		}
	}
	for name, swap := range map[string]func(path string){
		"same bytes, new inode": func(path string) {
			info, _ := os.Stat(path)
			data, _ := os.ReadFile(path)
			tmp := path + ".new"
			_ = os.WriteFile(tmp, data, 0o644)
			_ = os.Chtimes(tmp, info.ModTime(), info.ModTime())
			_ = os.Rename(tmp, path)
		},
		"link out of the root": func(path string) {
			outside := filepath.Join(t.TempDir(), "outside")
			data, _ := os.ReadFile(path)
			_ = os.WriteFile(outside, data, 0o644)
			_ = os.Remove(path)
			_ = os.Symlink(outside, path)
		},
		"link loop": func(path string) {
			_ = os.Remove(path)
			_ = os.Symlink(filepath.Base(path), path)
		},
		"fifo": func(path string) {
			_ = os.Remove(path)
			if err := mkfifo(path); err != nil {
				t.Skip("no mkfifo: ", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeBundle(t, files)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			path := filepath.Join(dir, filepath.FromSlash(body))
			fsys := hookFS{DirFS(root), body, func() { swap(path) }}
			expect(t, problems(t, fsys, cleanPlan(t)), "bundle_invalid")
		})
	}
	t.Run("unchanged on disk", func(t *testing.T) {
		dir := writeBundle(t, files)
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		expect(t, problems(t, DirFS(root), cleanPlan(t)))
	})
}

// An unreadable campaign is reported once; campaign_missing is not added.
func TestUnreadableCampaignNotAlsoMissing(t *testing.T) {
	b := loadCase(t, "complete-clean")
	c := b.campaign()
	fsys := b.files()
	delete(fsys, "records/"+strings.TrimPrefix(b.digest(c), "sha256:")+".json")
	expect(t, problems(t, fsys, cleanPlan(t)), "member_unresolved  "+c["record_id"].(string))
}

// A body renamed inside the root and replaced by a link to the same
// inode, or a directory replaced by a link to the renamed directory, is
// refused although the bytes are unchanged.
func TestOnDiskSameInodeLinkRefused(t *testing.T) {
	b := loadCase(t, "complete-clean")
	files := b.files()
	var body, record string
	for name := range files {
		switch {
		case strings.HasPrefix(name, "bodies/"):
			body = name
		case strings.HasPrefix(name, "records/") && record == "":
			record = name
		}
	}
	for name, tc := range map[string]struct {
		open string
		swap func(dir string) error
	}{
		"file link to same inode": {body, func(dir string) error {
			p := filepath.Join(dir, filepath.FromSlash(body))
			if err := os.Rename(p, filepath.Join(dir, "moved")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join("..", "moved"), p)
		}},
		"directory link to renamed directory": {record, func(dir string) error {
			if err := os.Rename(filepath.Join(dir, "records"), filepath.Join(dir, "r2")); err != nil {
				return err
			}
			return os.Symlink("r2", filepath.Join(dir, "records"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeBundle(t, files)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			var swapErr error
			fsys := hookFS{DirFS(root), tc.open, func() { swapErr = tc.swap(dir) }}
			got := problems(t, fsys, cleanPlan(t))
			if swapErr != nil {
				if runtime.GOOS == "windows" {
					t.Skip("symlinks need privileges on this Windows host")
				}
				t.Fatal(swapErr)
			}
			expect(t, got, "bundle_invalid")
		})
	}
}

// Pins sharing a digest would re-read one file per pin.
func TestRepeatedDigestPinsRefused(t *testing.T) {
	b := loadCase(t, "complete-clean")
	fsys := b.files()
	head := decode(t, fsys["bundle.json"].Data).(map[string]any)
	ms := payload(head)["members"].([]any)
	extra := clone(t, ms[0])
	extra["pin"].(map[string]any)["revision"] = 2
	ms = append(ms[:1], append([]any{extra}, ms[1:]...)...)
	payload(head)["members"], payload(head)["member_count"] = ms, len(ms)
	fsys["bundle.json"].Data, _ = json.Marshal(head)
	expect(t, problems(t, fsys, cleanPlan(t)), "bundle_invalid")
}

// An attempt reported in check 6 is not judged again in check 8.
func TestCheckSixFaultNotRepeatedInCitations(t *testing.T) {
	t.Run("task id", func(t *testing.T) {
		b := loadCase(t, "complete-clean")
		a := b.attempt("parse_stream")
		payload(a)["task_id"] = "sha256:" + strings.Repeat("8", 64)
		expect(t, problems(t, b.files(), cleanPlan(t)), "identity_mismatch parse_stream "+a["record_id"].(string))
	})
	t.Run("unknown job", func(t *testing.T) {
		b := loadCase(t, "complete-clean")
		a := b.attempt("parse_stream")
		payload(a)["job_id"] = "extra"
		expect(t, problems(t, b.files(), cleanPlan(t)), "job_not_in_plan extra "+a["record_id"].(string))
	})
}

// growingFS serves a file that reports its listed size when opened and a
// larger size after it has been read, as a concurrent append would.
type growingFS struct {
	fstest.MapFS
	name string
}

type growingFile struct {
	fs.File
	stats int
}

func (g *growingFile) Stat() (fs.FileInfo, error) {
	info, err := g.File.Stat()
	g.stats++
	if err != nil || g.stats == 1 {
		return info, err
	}
	return grownInfo{info}, nil
}

type grownInfo struct{ fs.FileInfo }

func (g grownInfo) Size() int64 { return g.FileInfo.Size() + 1 }

func (g growingFS) Open(name string) (fs.File, error) {
	f, err := g.MapFS.Open(name)
	if err != nil || name != g.name {
		return f, err
	}
	return &growingFile{File: f}, nil
}

func TestFileGrowsWhileRead(t *testing.T) {
	b := loadCase(t, "complete-clean")
	fsys := b.files()
	for name := range fsys {
		if strings.HasPrefix(name, "bodies/") || strings.HasPrefix(name, "records/") {
			t.Run(name[:7], func(t *testing.T) {
				expect(t, problems(t, growingFS{fsys, name}, cleanPlan(t)), "bundle_invalid")
			})
		}
	}
}

func (h hookFS) Lstat(name string) (fs.FileInfo, error) { return h.inner.(lstatFS).Lstat(name) }

// An attempt limit whose duration is outside the durable-runner/v0 range is
// record_invalid, not a limit that fails to demonstrate the control.
func TestLimitDurationOutOfRange(t *testing.T) {
	b := loadCase(t, "complete-clean")
	a := b.attempt("render_record")
	for _, l := range payload(a)["worker_claims"].(map[string]any)["limits"].([]any) {
		if l := l.(map[string]any); l["control"] == "engine_input_timeout" {
			l["duration"] = "P9999999999999W"
		}
	}
	expect(t, problems(t, b.files(), cleanPlan(t)), "record_invalid  "+a["record_id"].(string))
}

// Check 13: a corpus manifest artifact without encryption is
// encryption_missing even when the attempt's corpus is encrypted.
func TestPlainCorpusManifestArtifact(t *testing.T) {
	b := loadCase(t, "complete-clean")
	a := b.attempt("render_record")
	for _, art := range payload(a)["artifacts"].([]any) {
		if art := art.(map[string]any); art["role"] == "corpus_manifest" {
			delete(art["body"].(map[string]any), "encryption")
		}
	}
	expect(t, problems(t, b.files(), cleanPlan(t)), "encryption_missing render_record "+a["record_id"].(string))
}

func replayPlan(t *testing.T) []byte {
	return readFile(t, filepath.Join(fixtures, "plans", "toygo-public.plan.json"))
}

// A replay attempt leaves out findings, coverage, corpus and artifacts. Each
// of them present on its own, even empty, is the mutate shape.
func TestReplayAttemptMutateKeys(t *testing.T) {
	b := loadCase(t, "replay-complete-clean")
	expect(t, problems(t, b.files(), replayPlan(t)))
	corpus := payload(loadCase(t, "complete-clean").attempt("parse_record"))["observations"].(map[string]any)["corpus"]
	for key, add := range map[string]func(p map[string]any){
		"artifacts": func(p map[string]any) { p["artifacts"] = []any{} },
		"findings":  func(p map[string]any) { p["observations"].(map[string]any)["findings"] = []any{} },
		"coverage":  func(p map[string]any) { p["observations"].(map[string]any)["coverage"] = []any{} },
		"corpus":    func(p map[string]any) { p["observations"].(map[string]any)["corpus"] = corpus },
	} {
		t.Run(key, func(t *testing.T) {
			b := loadCase(t, "replay-complete-clean")
			a := b.attempt("render")
			add(payload(a))
			expect(t, problems(t, b.files(), replayPlan(t)), "mode_mismatch render "+a["record_id"].(string))
		})
	}
}
