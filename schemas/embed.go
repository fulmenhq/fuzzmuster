// Package schemas embeds the JSON Schemas that fuzzmuster resolves at run
// time: the fuzzmuster v0 schemas and the copied crucible schemas they
// reference. It holds the files only; the committed files in this directory
// are the single source.
package schemas

import (
	"embed"
	"io/fs"
)

//go:embed fuzzmuster/v0/*.schema.json
//go:embed third_party/crucible/schemas/durable-record/v1/record.schema.json
//go:embed third_party/crucible/schemas/durable-runner/v0/task-definition.schema.json
//go:embed third_party/crucible/schemas/record-collection/v0/record-collection.schema.json
var files embed.FS

// FS returns the embedded schemas, read-only, by their path below schemas/.
func FS() fs.FS { return files }
