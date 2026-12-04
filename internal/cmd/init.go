package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/discover"
	"github.com/fulmenhq/fuzzmuster/internal/outfile"
	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// projectName is project.schema.json's project pattern.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func newInitCmd() *cobra.Command {
	var name, format, out string
	var adapters []string
	cmd := &cobra.Command{
		Use:   "init [dir]",
		Short: "Write a starter project file listing the fuzz targets found",
		Long: `Write <dir>/fuzzmuster.yaml (dir defaults to the current directory), or
the file --out names, listing the fuzz targets found below dir. Discovery
suggests; the file decides, so review it before committing it. Target
paths in the file are relative to dir; with --out outside dir, pass
--project <file> --root <dir> to doctor, plan and replay.

  cargo-fuzz  each fuzz_targets/<name>.rs beside a Cargo.toml. These are
              candidates found by layout: the Cargo.toml is not read.
  go-native   each package-level func FuzzXxx(f *testing.F) in a _test.go
              file. Build tags are not evaluated and nothing is compiled.
              A fuzz test in dir itself cannot be listed, as a v0 project
              file cannot name its own directory as a target path.

Target names are suggestions. A cargo-fuzz name is the file's stem; a
go-native name is the function's name after Fuzz, in snake case
(FuzzParseRecord is parse_record). When targets of both adapters are
found, every name takes its toolchain's prefix and a dot (rust.load,
go.load). Targets of one adapter that share a name also take the last
element of their path (go.kv.load); targets that still share a name are
refused. Names follow the adapters found, so with --adapter go-native the
names stay bare. Profiles and records refer to targets by name, so settle
the names before committing the file.

init reads files only. It runs nothing, fetches nothing and follows no
link, and it skips hidden directories, vendor, testdata, target and
node_modules. The file names no seeds and has one replay profile, public,
or with both adapters one per toolchain, go.public and rust.public. Before
plan accepts a replay profile it needs a toolchain, a worker_deadline_kill
requirement and each target's reviewed expected_cases; add reviewed seeds,
and a mutate profile when you plan mutation runs.

An existing file is never replaced, so init never renames a target in a
project file: name targets added later by hand.

stdout carries the path written, or with --format json a document
(schemas/fuzzmuster/v0/init-output.schema.json).

Exit codes:
  0   the file was written
  52  dir does not exist or is not a directory
  54  the file exists, or could not be written
  60  no targets were found, or one cannot be written as found
  64  usage error, including a --name, or a directory name, that does not fit`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return &UsageError{fmt.Errorf("init takes at most one directory, got %d arguments", len(args))}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "text" && format != "json" {
				return &UsageError{fmt.Errorf("unsupported --format %s (use text or json)", quoted(format))}
			}
			for _, a := range adapters {
				if a != "cargo-fuzz" && a != "go-native" {
					return &UsageError{fmt.Errorf("unsupported --adapter %s (use cargo-fuzz or go-native)", quoted(a))}
				}
			}
			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			if cmd.Flags().Changed("out") && out == "" {
				return &UsageError{errors.New("--out was given an empty value")}
			}
			if cmd.Flags().Changed("name") && !projectName.MatchString(name) {
				return &UsageError{fmt.Errorf("--name %s must be lower-case letters, digits, '.', '_' or '-', starting with a letter or digit, at most 64 bytes", quoted(name))}
			}
			info, err := os.Stat(dir)
			switch {
			case err != nil:
				return &InputError{foundry.ExitDirectoryNotFound, fmt.Errorf("directory %s: %s", quoted(dir), reason(err))}
			case !info.IsDir():
				return &InputError{foundry.ExitDirectoryNotFound, fmt.Errorf("%s is not a directory", quoted(dir))}
			}
			if !cmd.Flags().Changed("name") {
				abs, err := filepath.Abs(dir)
				if err != nil {
					return &InputError{foundry.ExitDirectoryNotFound, fmt.Errorf("directory %s: %s", quoted(dir), reason(err))}
				}
				name = filepath.Base(abs)
				if !projectName.MatchString(name) {
					return &UsageError{fmt.Errorf("the directory name %s does not fit a project name; pass --name", quoted(name))}
				}
			}

			root, err := os.OpenRoot(dir)
			if err != nil {
				return &InputError{foundry.ExitDirectoryNotFound, fmt.Errorf("directory %s: %s", quoted(dir), reason(err))}
			}
			defer func() { _ = root.Close() }()
			targets, err := discover.Find(root, adapters)
			var de *discover.Error
			switch {
			case errors.As(err, &de):
				return &InputError{foundry.ExitDataInvalid, err}
			case err != nil:
				return err
			case len(targets) == 0:
				return &InputError{foundry.ExitDataInvalid, fmt.Errorf("no fuzz targets found below %s", quoted(dir))}
			}

			data := renderProject(name, targets)
			// The file is checked as plan and doctor will read it.
			if _, err := project.Parse(data); err != nil {
				return fmt.Errorf("the project file init would write does not load: %w", err)
			}
			if out == "" {
				out = filepath.Join(dir, "fuzzmuster.yaml")
			}
			if err := outfile.Create(out, data); err != nil {
				return &InputError{foundry.ExitFileWriteError, fmt.Errorf("%s: %s", quoted(out), writeReason(err))}
			}
			if err := writeInitOutput(cmd.OutOrStdout(), format, out, targets); err != nil {
				return err
			}
			stderr := cmd.ErrOrStderr()
			_, _ = fmt.Fprintln(stderr, "target names are suggestions: profiles and records refer to them, so settle them before committing the file")
			if cmd.Flags().Changed("out") {
				// Absolute paths, so the hint works from any directory.
				absDir, absOut := dir, out
				if a, err := filepath.Abs(dir); err == nil {
					absDir = a
				}
				if a, err := filepath.Abs(out); err == nil {
					absOut = a
				}
				_, _ = fmt.Fprintf(stderr, "target paths are relative to %s: pass --project %s --root %s to doctor, plan and replay\n", quoted(absDir), quoted(absOut), quoted(absDir))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "the project name (default: the directory's name)")
	f.StringVar(&out, "out", "", "the project file to write (default: <dir>/fuzzmuster.yaml); never replaced")
	f.StringSliceVar(&adapters, "adapter", nil, "find only this adapter's targets: cargo-fuzz or go-native (repeatable)")
	f.StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

// toolchains are the toolchain key each adapter's profile names, with an
// example value for the comment that asks for it.
var toolchains = map[string][2]string{"cargo-fuzz": {"rust", "nightly-2026-11-01"}, "go-native": {"go", "go1.26.11"}}

// renderProject writes the starter project file. Every value has been
// checked against the project schema's patterns and is written quoted, so
// a name such as 123 or null stays a string. A plan has one toolchain, so
// targets of two adapters get a replay profile each.
func renderProject(name string, targets []discover.Target) []byte {
	var b strings.Builder
	b.WriteString(`# fuzzmuster project file, written by fuzzmuster init from the fuzz
# targets it found. Discovery suggests; this file decides. cargo-fuzz
# targets were found by layout, without reading Cargo.toml. Review it, and
# settle the target names before committing it: profiles and records refer
# to targets by name. Give each target its reviewed seeds (seeds: <dir>),
# and add a mutate profile when you plan mutation runs.
`)
	fmt.Fprintf(&b, "version: 0\nproject: %s\ntargets:\n", strconv.Quote(name))
	var adapters []string
	byAdapter := map[string][]string{}
	for _, t := range targets {
		fmt.Fprintf(&b, "  - name: %s\n    adapter: %s\n    path: %s\n    entry: %s\n",
			strconv.Quote(t.Name), strconv.Quote(t.Adapter), strconv.Quote(t.Path), strconv.Quote(t.Entry))
		if byAdapter[t.Adapter] == nil {
			adapters = append(adapters, t.Adapter)
		}
		byAdapter[t.Adapter] = append(byAdapter[t.Adapter], t.Name)
	}
	sort.Slice(adapters, func(i, j int) bool { return toolchains[adapters[i]][0] < toolchains[adapters[j]][0] })
	b.WriteString("profiles:\n")
	for _, a := range adapters {
		tc := toolchains[a]
		fmt.Fprintf(&b, `  # Replays the reviewed seeds only. Never mutates. Before plan accepts
  # this profile it needs a toolchain, a worker_deadline_kill requirement
  # and each target's reviewed expected_cases; plan lists what is still
  # missing. The toolchain names %s, e.g. %s: %s.
`, tc[0], tc[0], tc[1])
		if len(adapters) == 1 {
			b.WriteString("  public:\n    mode: replay\n")
			break
		}
		fmt.Fprintf(&b, "  %s.public:\n    mode: replay\n    targets:\n", tc[0])
		for _, n := range byAdapter[a] {
			fmt.Fprintf(&b, "      - %s\n", strconv.Quote(n))
		}
	}
	return []byte(b.String())
}

func writeInitOutput(w io.Writer, format, path string, targets []discover.Target) error {
	var err error
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		err = enc.Encode(struct {
			ProjectFile string            `json:"project_file"`
			Targets     []discover.Target `json:"targets"`
		}{path, targets})
	} else {
		_, err = fmt.Fprintln(w, path)
	}
	if err != nil {
		return fmt.Errorf("cannot write output: %w", err)
	}
	return nil
}
