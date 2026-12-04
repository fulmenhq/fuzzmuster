package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fulmenhq/gofulmen/appidentity"
	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/config"
	"github.com/fulmenhq/fuzzmuster/internal/doctor"
	"github.com/fulmenhq/fuzzmuster/internal/plan"
	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// newDoctorCmd creates the doctor command. It checks this installation, the
// project file, its seeds and profiles, and whether the toolchains its
// targets need are on PATH. Nothing is run and host controls are not
// checked; the report says so rather than implying a host is ready to fuzz.
func newDoctorCmd(identity *appidentity.Identity) *cobra.Command {
	var projectPath, root, profile, format string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check this installation, the project file and the toolchains it needs",
		Long: `Check this fuzzmuster installation, the project file, its seed
directories and profiles, and whether the toolchains its targets need are on
PATH. No tool is run, so versions are not checked, and host controls are not
checked in this build. Passing checks are preflight evidence: they do not
show that a run would be contained or its limits enforced.

The seeds of every declared target are checked with the rules and limits
plan applies. A plan checks only its profile's targets, so the per-plan
limits are applied to each mutate profile's seeds, not to all at once.

` + rootLong + `

Every check runs and is reported as ok, warn, fail or not_checked. A warn
never changes the exit code. A missing toolchain is a warn unless --profile
names a profile whose targets need it.

The report goes to stdout, as text or with --format json
(schemas/fuzzmuster/v0/doctor-report.schema.json).

Exit codes, from the first failing check in report order:
  0   every check passed or warned
  1   the app identity is incomplete
  20  the operator configuration cannot be loaded
  21  a toolchain the --profile needs is not on PATH
  51  the --project file does not exist
  52  --root, a declared seed directory or a seed source does not exist
  60  the project file, a seed or a profile is invalid
  64  usage error`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "text" && format != "json" {
				return &UsageError{fmt.Errorf("unsupported --format %s (use text or json)", quoted(format))}
			}
			if cmd.Flags().Changed("project") && projectPath == "" {
				return &UsageError{errors.New("--project must not be empty")}
			}
			if cmd.Flags().Changed("profile") && profile == "" {
				return &UsageError{errors.New("--profile must not be empty")}
			}
			dir, rootGiven, rootErr := projectRoot(cmd, root, projectPath)
			if rootErr != nil {
				return rootErr
			}
			r := diagnose(identity, projectPath, cmd.Flags().Changed("project"), profile, dir, rootGiven)
			out := cmd.OutOrStdout()
			var err error
			if format == "json" {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				err = enc.Encode(r)
			} else {
				err = writeDoctorText(out, identity.BinaryName, r)
			}
			if err != nil {
				return fmt.Errorf("cannot write report: %w", err)
			}
			if r.ExitCode != 0 {
				return &ReportExit{r.ExitCode, "a doctor check failed"}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&projectPath, "project", "fuzzmuster.yaml", "the project file to check; when the default is absent, project checks are not run")
	f.StringVar(&root, "root", "", rootFlagHelp)
	f.StringVar(&profile, "profile", "", "a profile whose toolchains must be on PATH")
	f.StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

// diagnose runs every check, in report order.
func diagnose(identity *appidentity.Identity, projectPath string, explicit bool, profileName, rootDir string, rootGiven bool) *doctor.Report {
	r := &doctor.Report{V: 0, Checks: []doctor.Check{}}

	if identity.BinaryName == "" || identity.Vendor == "" {
		r.Add(doctor.Failed(doctor.Identity, foundry.ExitFailure, "the app identity is incomplete"))
	} else {
		r.Add(doctor.Passed(doctor.Identity, "%s, vendor %s", identity.BinaryName, identity.Vendor))
	}

	switch path, err := config.ConfigPath(identity); {
	case err != nil:
		r.Add(doctor.Failed(doctor.Config, foundry.ExitConfigInvalid, "%v", err))
	case configErr != nil:
		r.Add(doctor.Failed(doctor.Config, foundry.ExitConfigInvalid, "%v", configErr))
	default:
		if _, err := os.Lstat(path); err == nil {
			r.Add(doctor.Passed(doctor.Config, "%s", quoted(path)))
		} else {
			r.Add(doctor.Passed(doctor.Config, "%s is absent; none is needed", quoted(path)))
		}
	}

	p := loadProject(r, projectPath, explicit)
	checkSeeds(r, p, rootDir, rootGiven)
	prof := checkProfiles(r, p, profileName)
	checkTools(r, p, prof)
	r.Add(doctor.Skipped(doctor.HostControls, "host controls are not checked in this build; the checks above are preflight evidence, not containment"))
	return r
}

func loadProject(r *doctor.Report, path string, explicit bool) *project.Project {
	if !explicit {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			r.Add(doctor.Skipped(doctor.Project, "no %s here; pass --project to check one", quoted(path)))
			return nil
		}
	}
	raw, err := readInput("project file", path, project.MaxBytes)
	if err != nil {
		code := foundry.ExitDataInvalid
		var ie *InputError
		if errors.As(err, &ie) {
			code = ie.Code
		}
		r.Add(doctor.Failed(doctor.Project, code, "%v", err))
		return nil
	}
	p, err := project.Parse(raw)
	if err != nil {
		r.Add(doctor.Failed(doctor.Project, foundry.ExitDataInvalid, "project file %s: %s", quoted(path), quoted(err.Error())))
		return nil
	}
	r.Add(doctor.Passed(doctor.Project, "%s: %s, %s", quoted(path), count(len(p.Targets), "target"), count(len(p.Profiles), "profile")))
	return p
}

// checkSeeds checks the seeds of every declared target with the planner's
// own walk and limits, so doctor and plan refuse the same seeds. A plan
// checks only its profile's targets; the per-plan limits are applied to each
// mutate profile's seeds, not to every target's at once.
func checkSeeds(r *doctor.Report, p *project.Project, dir string, rootGiven bool) {
	if p == nil {
		r.Add(doctor.Skipped(doctor.Seeds, "no project file was loaded"))
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		r.Add(doctor.Failed(doctor.Seeds, foundry.ExitDataInvalid, "project directory %s: %s", quoted(dir), reason(err)))
		return
	}
	defer func() { _ = root.Close() }()
	c, err := plan.CheckSeeds(p, root)
	if err != nil {
		pe := withRootHint(planError(err), dir, rootGiven, p)
		code := foundry.ExitDataInvalid
		var ie *InputError
		if errors.As(pe, &ie) {
			code = ie.Code
		}
		r.Add(doctor.Failed(doctor.Seeds, code, "%v", pe))
		return
	}
	if c.Roots == 0 {
		r.Add(doctor.Passed(doctor.Seeds, "no target declares seeds"))
		return
	}
	detail := fmt.Sprintf("%s, %s, for every declared target", count(c.Roots, "seed source"), count(c.Files, "file"))
	if len(c.Profiles) > 0 {
		detail += "; within the per-plan limits for mutate profiles " + strings.Join(c.Profiles, ", ")
	}
	r.Add(doctor.Passed(doctor.Seeds, "%s", detail))
}

// checkProfiles checks each mutate profile against the v0 plan rules and
// finds the --profile, if one is named. It returns that profile's targets'
// adapters.
func checkProfiles(r *doctor.Report, p *project.Project, name string) map[string]bool {
	if p == nil {
		r.Add(doctor.Skipped(doctor.Profiles, "no project file was loaded"))
		return nil
	}
	names := make([]string, 0, len(p.Profiles))
	for n := range p.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	var mutate []string
	for _, n := range names {
		if p.Profiles[n].Mode != "mutate" {
			continue
		}
		if _, err := plan.Select(p, n); err != nil {
			r.Add(doctor.Failed(doctor.Profiles, foundry.ExitDataInvalid, "%v", planError(err)))
			return nil
		}
		mutate = append(mutate, n)
	}
	var adapters map[string]bool
	if name != "" {
		prof, ok := p.Profiles[name]
		if !ok {
			r.Add(doctor.Failed(doctor.Profiles, foundry.ExitDataInvalid, "profile %s is not defined in the project file", quoted(name)))
			return nil
		}
		adapters = map[string]bool{}
		for _, t := range p.Targets {
			if len(prof.Targets) == 0 || contains(prof.Targets, t.Name) {
				adapters[t.Adapter] = true
			}
		}
	}
	detail := count(len(names), "profile")
	if len(mutate) > 0 {
		detail += "; mutate profiles " + strings.Join(mutate, ", ") + " meet the v0 plan rules"
	}
	r.Add(doctor.Passed(doctor.Profiles, "%s", detail))
	return adapters
}

// count is n and the noun, plural unless n is 1.
func count(n int, noun string) string {
	switch {
	case n == 1:
		return "1 " + noun
	case strings.HasSuffix(noun, "y"):
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(noun, "y"))
	default:
		return fmt.Sprintf("%d %ss", n, noun)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// checkTools looks for the toolchain of each adapter the project's targets
// use. required holds the adapters of the --profile's targets.
func checkTools(r *doctor.Report, p *project.Project, required map[string]bool) {
	for _, tool := range []struct {
		id, name, adapter, unchecked string
	}{
		{doctor.ToolCargo, "cargo", "cargo-fuzz", "its version and cargo fuzz itself are not checked"},
		{doctor.ToolGo, "go", "go-native", "its version is not checked"},
	} {
		if p == nil {
			r.Add(doctor.Skipped(tool.id, "no project file was loaded, so the toolchains it needs are not known"))
			continue
		}
		used := false
		for _, t := range p.Targets {
			if t.Adapter == tool.adapter {
				used = true
			}
		}
		if !used {
			r.Add(doctor.Skipped(tool.id, "no %s targets", tool.adapter))
			continue
		}
		r.Add(doctor.Tool(tool.id, tool.name, tool.adapter, tool.unchecked, required[tool.adapter], foundry.ExitMissingDependency))
	}
}

func writeDoctorText(w io.Writer, name string, r *doctor.Report) error {
	out := &report{w: w}
	out.printf("=== %s doctor ===\n", name)
	for _, c := range r.Checks {
		out.printf("%s: %s", c.ID, c.Status)
		if c.Status == doctor.Fail {
			out.printf(" (exit %d)", c.Code)
		}
		out.printf(": %s\n", c.Detail)
	}
	out.printf("exit: %d\n", r.ExitCode)
	return out.done(nil)
}
