// Package plan derives a fuzzmuster plan from a project file, one of its
// profiles, the seed directories and a revision. The derivation is
// deterministic: the same inputs give the same plan and plan digest. See
// docs/design/records-v0.md, "Deriving a plan".
package plan

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/project"
	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// Kind classifies a refusal so the command can choose its exit code.
type Kind int

const (
	// Invalid is input that cannot produce a plan.
	Invalid Kind = iota
	// MissingSeedDir is a declared seed directory that does not exist.
	MissingSeedDir
)

// Error is a refusal to derive a plan.
type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func invalid(format string, a ...any) error {
	return &Error{Invalid, fmt.Sprintf(format, a...)}
}

// maxGaps bounds the gaps one refusal lists.
const maxGaps = 20

// maxQuoted bounds a value quoted in a refusal, in bytes.
const maxQuoted = 200

// quote quotes a value for a refusal, cut to maxQuoted bytes.
func quote(s string) string {
	if len(s) > maxQuoted {
		s = s[:maxQuoted] + "..."
	}
	return strconv.Quote(s)
}

var engines = map[string]string{"cargo-fuzz": "libfuzzer", "go-native": "go-fuzz-native"}

// Selection is a profile checked against the v0 plan producer's rules, with
// the targets it runs.
type Selection struct {
	project *project.Project
	name    string
	profile project.Profile
	targets []project.Target // sorted by name
	adapter string
}

// requires reports whether the profile requires the named control.
func requires(prof project.Profile, control string) bool {
	for _, c := range prof.Requires {
		if c.Control == control {
			return true
		}
	}
	return false
}

// Select checks the named profile. v0 plans cover a mutate profile with a
// platform and a toolchain, and a replay profile with a toolchain whose
// targets declare expected_cases. A profile's targets share one adapter, and
// its toolchain names that adapter's toolchain. Every gap is reported at
// once, so a starter file can be completed in one pass.
func Select(p *project.Project, name string) (*Selection, error) {
	prof, ok := p.Profiles[name]
	if !ok {
		return nil, invalid("profile %s is not defined in the project file", quote(name))
	}
	var gaps []string
	gap := func(format string, a ...any) { gaps = append(gaps, fmt.Sprintf(format, a...)) }
	if prof.Mode == "mutate" && prof.Platform == nil {
		gap("profile %s has no platform; a mutate plan needs one", name)
	}
	if prof.Toolchain == nil {
		gap("profile %s has no toolchain; a plan needs one", name)
	}
	byName := map[string]project.Target{}
	for _, t := range p.Targets {
		byName[t.Name] = t
	}
	var targets []project.Target
	if prof.Targets == nil {
		targets = append(targets, p.Targets...)
	} else {
		for _, n := range prof.Targets {
			targets = append(targets, byName[n])
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })
	if prof.Mode == "replay" {
		if !requires(prof, "worker_deadline_kill") {
			gap("profile %s is a replay profile without a worker_deadline_kill requirement; a replay never runs a target without a deadline", name)
		}
		for _, t := range targets {
			if t.ExpectedCases == 0 {
				gap("profile %s is a replay profile, and target %s declares no expected_cases; a replay plan needs the reviewed case count", name, t.Name)
			}
		}
	}
	adapter := targets[0].Adapter
	mixed := false
	for _, t := range targets[1:] {
		if t.Adapter != adapter {
			gap("profile %s mixes the %s and %s adapters; a plan has one toolchain", name, adapter, t.Adapter)
			mixed = true
			break
		}
	}
	if tc := prof.Toolchain; tc != nil && !mixed {
		switch {
		case adapter == "cargo-fuzz" && (tc.Rust == "" || tc.Go != ""):
			gap("profile %s runs cargo-fuzz targets, so its toolchain must name rust and only rust", name)
		case adapter == "go-native" && (tc.Go == "" || tc.Rust != ""):
			gap("profile %s runs go-native targets, so its toolchain must name go and only go", name)
		}
	}
	switch {
	case len(gaps) == 1:
		return nil, invalid("%s", gaps[0])
	case len(gaps) > 1:
		if len(gaps) > maxGaps {
			gaps = append(gaps[:maxGaps], fmt.Sprintf("and %d more", len(gaps)-maxGaps))
		}
		return nil, invalid("profile %s cannot be planned until all of these are fixed:\n  %s", name, strings.Join(gaps, "\n  "))
	}
	return &Selection{project: p, name: name, profile: prof, targets: targets, adapter: adapter}, nil
}

// Options are the inputs that do not come from the project file.
type Options struct {
	FileDigest     string // byte digest of the project file
	Revision       string // full lowercase commit id
	AdapterVersion string // optional
	Budget         string // optional override of the profile's per_target
}

// Result is a derived plan.
type Result struct {
	Plan      []byte            // the plan, indented, with a final newline
	Digest    string            // the plan's document digest
	Manifests map[string][]byte // job id -> seed manifest, indented
}

type budget struct {
	PerJob string `json:"per_job"`
	Total  string `json:"total"`
}

type control struct {
	Control   string `json:"control"`
	Duration  string `json:"duration,omitempty"`
	Mebibytes *int64 `json:"mebibytes,omitempty"`
}

type job struct {
	JobID    string `json:"job_id"`
	Target   string `json:"target"`
	Entry    string `json:"entry"`
	Required bool   `json:"required"`
	Budget   string `json:"budget,omitempty"`         // mutate
	Expected int64  `json:"expected_cases,omitempty"` // replay
	Seeds    struct {
		ManifestDigest string `json:"manifest_digest"`
		Count          int64  `json:"count"`
	} `json:"seeds"`
}

type document struct {
	V       int    `json:"v"`
	Kind    string `json:"kind"`
	Project struct {
		Name       string `json:"name"`
		FileDigest string `json:"file_digest"`
	} `json:"project"`
	Source struct {
		VCS      string `json:"vcs"`
		Revision string `json:"revision"`
	} `json:"source"`
	Profile struct {
		Name string `json:"name"`
		Mode string `json:"mode"`
	} `json:"profile"`
	Platform *struct {
		OS   string `json:"os"`
		Arch string `json:"arch"`
	} `json:"platform,omitempty"`
	Toolchain struct {
		Adapter        string `json:"adapter"`
		AdapterVersion string `json:"adapter_version,omitempty"`
		Engine         string `json:"engine"`
		Toolchain      string `json:"toolchain,omitempty"`
		Sanitizer      string `json:"sanitizer,omitempty"`
	} `json:"toolchain"`
	RequiredControls []control `json:"required_controls"`
	Budget           *budget   `json:"budget,omitempty"`
	Jobs             []job     `json:"jobs"`
}

// Build derives the plan, reading each selected target's seeds from seeds.
func (s *Selection) Build(seeds SeedReader, o Options) (*Result, error) {
	replay := s.profile.Mode == "replay"
	var perTarget, total string
	switch {
	case replay && o.Budget != "":
		return nil, invalid("profile %s is a replay profile; a budget applies to mutate profiles only", s.name)
	case !replay:
		perTarget = s.profile.Budget.PerTarget
		if o.Budget != "" {
			perTarget = o.Budget
		}
		var err error
		if total, err = multiply(perTarget, int64(len(s.targets))); err != nil {
			return nil, err
		}
	}

	var d document
	d.V, d.Kind = 0, "fuzzmuster.plan"
	d.Project.Name, d.Project.FileDigest = s.project.Name, o.FileDigest
	d.Source.VCS, d.Source.Revision = "git", o.Revision
	d.Profile.Name, d.Profile.Mode = s.name, s.profile.Mode
	if pl := s.profile.Platform; pl != nil {
		d.Platform = &struct {
			OS   string `json:"os"`
			Arch string `json:"arch"`
		}{pl.OS, pl.Arch}
	}
	tc := &d.Toolchain
	tc.Adapter, tc.AdapterVersion, tc.Engine = s.adapter, o.AdapterVersion, engines[s.adapter]
	tc.Toolchain = s.profile.Toolchain.Rust + s.profile.Toolchain.Go // exactly one is set
	tc.Sanitizer = s.profile.Toolchain.Sanitizer

	d.RequiredControls = []control{}
	for _, c := range s.profile.Requires {
		// The schema checks a duration's grammar; its value must also be
		// within the durable-runner ceiling, as verify requires.
		if c.Duration != "" {
			if _, err := records.Micros(c.Duration); err != nil {
				return nil, invalid("control %s: %v", c.Control, err)
			}
		}
		d.RequiredControls = append(d.RequiredControls, control{c.Control, c.Duration, c.Mebibytes})
	}
	sort.Slice(d.RequiredControls, func(i, j int) bool { return d.RequiredControls[i].Control < d.RequiredControls[j].Control })
	if !replay {
		d.Budget = &budget{perTarget, total}
	}

	// Each seed root is digested and serialized once; jobs sharing a root
	// share the result, so retained manifest data is bounded by the seed
	// walk's entry limit, not multiplied by the number of jobs.
	type pinned struct {
		digest string
		count  int64
		raw    []byte
	}
	byRoot := map[string]*pinned{}
	manifests := map[string][]byte{}
	for _, t := range s.targets {
		pin, ok := byRoot[t.Seeds.Key()]
		if !ok {
			m, err := seeds.Of(t.Seeds)
			if err != nil {
				return nil, err
			}
			pin = &pinned{count: int64(len(m.Entries))}
			if pin.digest, err = canonjson.Digest(m); err != nil {
				return nil, err
			}
			if pin.raw, err = indent(m); err != nil {
				return nil, err
			}
			byRoot[t.Seeds.Key()] = pin
		}
		j := job{JobID: t.Name, Target: t.Name, Entry: t.Entry, Required: true, Budget: perTarget}
		if replay {
			j.Expected = t.ExpectedCases
		}
		j.Seeds.ManifestDigest, j.Seeds.Count = pin.digest, pin.count
		d.Jobs = append(d.Jobs, j)
		manifests[t.Name] = pin.raw
	}

	raw, err := indent(d)
	if err != nil {
		return nil, err
	}
	// The plan must be one the verifier accepts as trusted input.
	doc, err := canonjson.Parse(raw, 16<<20)
	if err != nil {
		return nil, invalid("derived plan is outside the admitted JSON subset: %s", quote(err.Error()))
	}
	val, err := records.NewValidator()
	if err != nil {
		return nil, err
	}
	if err := val.Validate(records.SchemaPlan, doc.Value); err != nil {
		return nil, invalid("derived plan does not match the plan schema: %s", quote(err.Error()))
	}
	return &Result{Plan: raw, Digest: doc.Digest, Manifests: manifests}, nil
}

func indent(v any) ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}
