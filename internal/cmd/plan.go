package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/fulmenhq/gofulmen/foundry"
	"github.com/spf13/cobra"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/outfile"
	"github.com/fulmenhq/fuzzmuster/internal/plan"
	"github.com/fulmenhq/fuzzmuster/internal/project"
	"github.com/fulmenhq/fuzzmuster/internal/records"
)

func newPlanCmd() *cobra.Command {
	var profile, projectPath, root, out, revision, adapterVersion, budget, manifests, format string
	cmd := &cobra.Command{
		Use:   "plan --profile <name> --revision <commit> --out <plan.json>",
		Short: "Derive a plan from a project profile, its seeds and a revision",
		Long: fmt.Sprintf(`Derive a plan from one profile of the project file, the selected targets'
seeds and the subject revision, and write it to --out. A mutate profile
needs a platform, a toolchain and a budget; a replay profile needs a
toolchain, and a reviewed expected_cases on each of its targets.
The derivation is deterministic, and the plan digest is printed on stdout.
The digest, not the file's bytes, is what a run and verify are bound to.

--revision is asserted by the caller: plan records it as the subject
revision and does not check the checkout against it, or run git at all.
From a git checkout, pass --revision "$(git rev-parse HEAD)".

%s

--out and any --seed-manifests file are never replaced. --format json
writes a document described by schemas/fuzzmuster/v0/plan-output.schema.json.
See docs/design/records-v0.md for the derivation.

Exit codes: %d written; %d the project file does not exist; %d --root, a
seed directory or a seed source does not exist; %d the project, profile or seeds
cannot produce a plan; %d an output file exists or cannot be written; %d
usage.`,
			rootLong, foundry.ExitSuccess, foundry.ExitFileNotFound, foundry.ExitDirectoryNotFound,
			foundry.ExitDataInvalid, foundry.ExitFileWriteError, foundry.ExitUsage),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// A flag given with an empty value (an unset shell variable, say)
			// is a usage error, never the same as leaving the flag out.
			for _, name := range []string{"project", "revision", "adapter-version", "budget", "seed-manifests"} {
				if fl := cmd.Flags().Lookup(name); fl.Changed && fl.Value.String() == "" {
					return &UsageError{fmt.Errorf("--%s was given an empty value", name)}
				}
			}
			switch {
			case format != "text" && format != "json":
				return &UsageError{fmt.Errorf("unsupported --format %s (use text or json)", quoted(format))}
			case profile == "":
				return &UsageError{errors.New("--profile is required")}
			case out == "":
				return &UsageError{errors.New("--out is required: the file the plan is written to")}
			case revision == "":
				return &UsageError{errors.New(`--revision is required: the subject revision, for example "$(git rev-parse HEAD)"`)}
			case !revisionShape.MatchString(revision):
				return &UsageError{errors.New("--revision must be a full lowercase commit id (40 or 64 hex digits)")}
			case len(adapterVersion) > 64:
				return &UsageError{errors.New("--adapter-version must be 1 to 64 bytes")}
			}
			if budget != "" {
				if _, err := records.Micros(budget); err != nil {
					return &UsageError{fmt.Errorf("--budget: %v", err)}
				}
			}

			raw, err := readInput("project file", projectPath, project.MaxBytes)
			if err != nil {
				return err
			}
			p, err := project.Parse(raw)
			if err != nil {
				return &InputError{foundry.ExitDataInvalid, fmt.Errorf("project file %s: %s", quoted(projectPath), quoted(err.Error()))}
			}
			sel, err := plan.Select(p, profile)
			if err != nil {
				return planError(err)
			}
			dir, rootGiven, err := projectRoot(cmd, root, projectPath)
			if err != nil {
				return err
			}
			rootFS, err := os.OpenRoot(dir)
			if err != nil {
				return &InputError{foundry.ExitDataInvalid, fmt.Errorf("project directory %s: %s", quoted(dir), reason(err))}
			}
			defer func() { _ = rootFS.Close() }()
			seeds := &plan.DirSeeds{Root: rootFS}
			res, err := sel.Build(seeds, plan.Options{
				FileDigest:     canonjson.ByteDigest(raw),
				Revision:       revision,
				AdapterVersion: adapterVersion,
				Budget:         budget,
			})
			if err != nil {
				return withRootHint(planError(err), dir, rootGiven, p)
			}

			// Every output is checked before any is written, and a failure
			// part way removes what this run wrote, so a retry can succeed.
			var outputs []output
			if manifests != "" {
				ids := make([]string, 0, len(res.Manifests))
				for id := range res.Manifests {
					ids = append(ids, id)
				}
				sort.Strings(ids)
				for _, id := range ids {
					outputs = append(outputs, output{filepath.Join(manifests, id+".json"), res.Manifests[id]})
				}
			}
			outputs = append(outputs, output{out, res.Plan})
			if err := writeAll(outputs); err != nil {
				return err
			}
			return writePlanOutput(cmd.OutOrStdout(), format, res.Digest)
		},
	}
	f := cmd.Flags()
	f.StringVar(&profile, "profile", "", "the profile to plan (required)")
	f.StringVar(&projectPath, "project", "fuzzmuster.yaml", "the project file")
	f.StringVar(&root, "root", "", rootFlagHelp)
	f.StringVar(&out, "out", "", "the plan file to write; never replaced (required)")
	f.StringVar(&revision, "revision", "", "the subject revision, asserted by the caller (required)")
	f.StringVar(&adapterVersion, "adapter-version", "", "the adapter version to record; omitted when not given")
	f.StringVar(&budget, "budget", "", "per-target budget overriding a mutate profile's (a duration such as PT30M)")
	f.StringVar(&manifests, "seed-manifests", "", "also write each job's seed manifest to <dir>/<job_id>.json")
	f.StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

// revisionShape is plan.schema.json's source.revision: a full lowercase
// commit id, SHA-1 or SHA-256.
var revisionShape = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func planError(err error) error {
	var pe *plan.Error
	if errors.As(err, &pe) {
		code := foundry.ExitDataInvalid
		if pe.Kind == plan.MissingSeedDir {
			code = foundry.ExitDirectoryNotFound
		}
		// The planner quotes every value in its messages that has not been
		// validated, so the sentence itself is printed as it is.
		return &InputError{code, errors.New(pe.Msg)}
	}
	return err
}

type output struct {
	path string
	data []byte
}

// writeAll refuses before writing anything if any output already exists.
// It then writes every output to a temporary file first, so a failure there
// publishes nothing, and only then links each into place. If a link fails
// (another writer took the name since the check), the outputs already
// published are named in the error and left alone: removing a file by name
// cannot be made safe against a concurrent writer.
func writeAll(outputs []output) error {
	// Two outputs clash if they are in the same directory, however it is
	// reached, under names that differ at most in case, which a
	// case-insensitive file system treats as one.
	type place struct {
		dir  fs.FileInfo
		name string
		path string
	}
	var places []place
	for _, o := range outputs {
		dir, err := os.Stat(filepath.Dir(o.path))
		if err != nil {
			return &InputError{foundry.ExitFileWriteError, fmt.Errorf("output %s: %s", quoted(o.path), reason(err))}
		}
		name := filepath.Base(o.path)
		for _, q := range places {
			if os.SameFile(q.dir, dir) && strings.EqualFold(q.name, name) {
				return &InputError{foundry.ExitFileWriteError, fmt.Errorf("output %s clashes with output %s (--out must not be a seed manifest)", quoted(o.path), quoted(q.path))}
			}
		}
		places = append(places, place{dir, name, o.path})
	}
	for _, o := range outputs {
		_, err := os.Lstat(o.path)
		switch {
		case err == nil:
			return &InputError{foundry.ExitFileWriteError, fmt.Errorf("output %s: %s", quoted(o.path), outfile.ErrExists)}
		case !errors.Is(err, fs.ErrNotExist):
			// A name that cannot even be described (too long, a parent
			// that is not a directory, no permission) is refused before
			// anything is written.
			return &InputError{foundry.ExitFileWriteError, fmt.Errorf("output %s: %s", quoted(o.path), reason(err))}
		}
	}
	var pending []*outfile.Pending
	discard := func() {
		for _, p := range pending {
			_ = p.Discard()
		}
	}
	for _, o := range outputs {
		p, err := outfile.Prepare(o.path, o.data)
		if err != nil {
			discard()
			return &InputError{foundry.ExitFileWriteError, fmt.Errorf("output %s: %s", quoted(o.path), reason(err))}
		}
		pending = append(pending, p)
	}
	var published []string
	for i, p := range pending {
		if err := publish(p); err != nil {
			for _, rest := range pending[i+1:] {
				_ = rest.Discard()
			}
			// A *outfile.LeftoverError means this output was written; its
			// message says so.
			msg := fmt.Sprintf("output %s: %s", quoted(p.Path), writeReason(err))
			if len(published) > 0 {
				msg += "; already written by this run and left in place: " + strings.Join(published, ", ")
			}
			return &InputError{foundry.ExitFileWriteError, errors.New(msg)}
		}
		published = append(published, quoted(p.Path))
	}
	return nil
}

// publish links an output into place; tests replace it to interfere.
var publish = (*outfile.Pending).Publish

func writeReason(err error) string {
	var left *outfile.LeftoverError
	if errors.Is(err, outfile.ErrExists) || errors.As(err, &left) {
		return quoted(err.Error())
	}
	return reason(err)
}

func writePlanOutput(w io.Writer, format, digest string) error {
	var err error
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		err = enc.Encode(struct {
			PlanDigest string `json:"plan_digest"`
		}{digest})
	} else {
		_, err = fmt.Fprintln(w, digest)
	}
	if err != nil {
		return fmt.Errorf("cannot write output: %w", err)
	}
	return nil
}
