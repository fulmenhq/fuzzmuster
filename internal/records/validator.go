package records

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v5"

	"github.com/fulmenhq/fuzzmuster/schemas"
)

const v0 = "https://schemas.fulmenhq.dev/fuzzmuster/v0/"

// Schema ids of the documents fuzzmuster validates.
const (
	SchemaProject      = v0 + "project.schema.json"
	SchemaPlan         = v0 + "plan.schema.json"
	SchemaManifest     = v0 + "seed-manifest.schema.json"
	SchemaCampaign     = v0 + "campaign.schema.json"
	SchemaAttempt      = v0 + "attempt.schema.json"
	SchemaReport       = v0 + "verify-report.schema.json"
	SchemaPlanOutput   = v0 + "plan-output.schema.json"
	SchemaDoctorReport = v0 + "doctor-report.schema.json"
	SchemaInitOutput   = v0 + "init-output.schema.json"
	SchemaReplayOutput = v0 + "replay-output.schema.json"
	SchemaRecord       = "contract:durable-record/v1/record.schema.json"
	SchemaCollection   = "contract:record-collection/v0/record-collection.schema.json"
)

// embedded lists the schema files resolved at run time, below schemas/.
var embedded = []string{
	"third_party/crucible/schemas/durable-record/v1/record.schema.json",
	"third_party/crucible/schemas/durable-runner/v0/task-definition.schema.json",
	"third_party/crucible/schemas/record-collection/v0/record-collection.schema.json",
	"fuzzmuster/v0/common.schema.json",
	"fuzzmuster/v0/project.schema.json",
	"fuzzmuster/v0/plan.schema.json",
	"fuzzmuster/v0/seed-manifest.schema.json",
	"fuzzmuster/v0/campaign.schema.json",
	"fuzzmuster/v0/attempt.schema.json",
	"fuzzmuster/v0/verify-report.schema.json",
	"fuzzmuster/v0/plan-output.schema.json",
	"fuzzmuster/v0/doctor-report.schema.json",
	"fuzzmuster/v0/init-output.schema.json",
	"fuzzmuster/v0/replay-output.schema.json",
}

// Validator checks decoded JSON values against the v0 schemas.
type Validator struct {
	schemas map[string]*jsonschema.Schema
}

var shared = sync.OnceValues(func() (*Validator, error) { return compile(schemas.FS()) })

// NewValidator returns the validator over the embedded schemas. Every $ref
// resolves from the embedded files; nothing is read from the working
// directory or the network.
func NewValidator() (*Validator, error) { return shared() }

func compile(fsys fs.FS) (*Validator, error) {
	c := jsonschema.NewCompiler()
	c.Draft = jsonschema.Draft2020
	c.LoadURL = func(url string) (io.ReadCloser, error) {
		return nil, fmt.Errorf("schema %s is not embedded; schemas never load from files or the network", url)
	}
	for _, path := range embedded {
		raw, err := fs.ReadFile(fsys, path)
		if err != nil {
			return nil, err
		}
		var head struct {
			ID string `json:"$id"`
		}
		if err := json.Unmarshal(raw, &head); err != nil || head.ID == "" {
			return nil, fmt.Errorf("%s: no $id", path)
		}
		if err := c.AddResource(head.ID, bytes.NewReader(raw)); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	v := &Validator{schemas: map[string]*jsonschema.Schema{}}
	for _, id := range []string{SchemaProject, SchemaPlan, SchemaManifest, SchemaCampaign, SchemaAttempt, SchemaReport, SchemaPlanOutput, SchemaDoctorReport, SchemaInitOutput, SchemaReplayOutput, SchemaRecord, SchemaCollection} {
		s, err := c.Compile(id)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		v.schemas[id] = s
	}
	return v, nil
}

// Validate checks doc, a value decoded from JSON, against the schema id.
func (v *Validator) Validate(id string, doc any) error {
	s, ok := v.schemas[id]
	if !ok {
		return fmt.Errorf("unknown schema %s", id)
	}
	return s.Validate(doc)
}
