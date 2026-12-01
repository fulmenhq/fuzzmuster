package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
	var name, format string
	var adapters []string
	cmd := &cobra.Command{
		Use:   "init [dir]",
		Short: "Write a starter project file listing the fuzz targets found",
		Long: `Write <dir>/fuzzmuster.yaml (dir defaults to the current directory),
listing the fuzz targets found below dir. Discovery suggests; the file
decides, so review it before committing it.

  cargo-fuzz  each fuzz_targets/<name>.rs beside a Cargo.toml. These are
              candidates found by layout: the Cargo.toml is not read.
  go-native   each package-level func FuzzXxx(f *testing.F) in a _test.go
              file. Build tags are not evaluated and nothing is compiled.
              A fuzz test in dir itself cannot be listed, as a v0 project
              file cannot name its own directory as a target path.

init reads files only. It runs nothing, fetches nothing and follows no
link, and it skips hidden directories, vendor, testdata, target and
node_modules. The file names no seeds and has one replay profile, public;
add reviewed seed directories, and a mutate profile when you plan mutation
runs. An existing file is never replaced.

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
			out := filepath.Join(dir, "fuzzmuster.yaml")
			if err := outfile.Create(out, data); err != nil {
				return &InputError{foundry.ExitFileWriteError, fmt.Errorf("%s: %s", quoted(out), writeReason(err))}
			}
			return writeInitOutput(cmd.OutOrStdout(), format, out, targets)
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "the project name (default: the directory's name)")
	f.StringSliceVar(&adapters, "adapter", nil, "find only this adapter's targets: cargo-fuzz or go-native (repeatable)")
	f.StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

// renderProject writes the starter project file. Every value has been
// checked against the project schema's patterns and is written quoted, so
// a name such as 123 or null stays a string.
func renderProject(name string, targets []discover.Target) []byte {
	var b strings.Builder
	b.WriteString(`# fuzzmuster project file, written by fuzzmuster init from the fuzz
# targets it found. Discovery suggests; this file decides. cargo-fuzz
# targets were found by layout, without reading Cargo.toml. Review it, give
# each target its reviewed seed directory (seeds: <dir>), and add a mutate
# profile when you plan mutation runs.
`)
	fmt.Fprintf(&b, "version: 0\nproject: %s\ntargets:\n", strconv.Quote(name))
	for _, t := range targets {
		fmt.Fprintf(&b, "  - name: %s\n    adapter: %s\n    path: %s\n    entry: %s\n",
			strconv.Quote(t.Name), strconv.Quote(t.Adapter), strconv.Quote(t.Path), strconv.Quote(t.Entry))
	}
	b.WriteString(`profiles:
  # Replays the reviewed seeds only. Never mutates.
  public:
    mode: replay
`)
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
