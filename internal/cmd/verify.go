package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/fulmenhq/gofulmen/foundry"
	"github.com/spf13/cobra"

	"github.com/fulmenhq/fuzzmuster/internal/verify"
)

// InputError marks an input file or directory that cannot be used. Code is
// the exit code from the Fulmen catalog.
type InputError struct {
	Code int
	Err  error
}

func (e *InputError) Error() string { return e.Err.Error() }
func (e *InputError) Unwrap() error { return e.Err }

// ReportExit carries the exit code of a report that was written in full. The
// report itself states each fact; the message is a one-line summary.
type ReportExit struct {
	Code    int
	Summary string
}

func (e *ReportExit) Error() string { return e.Summary }

func newVerifyCmd() *cobra.Command {
	var planPath, format string
	cmd := &cobra.Command{
		Use:   "verify <bundle-dir> --plan <plan.json>",
		Short: "Check a result bundle against a trusted plan",
		Long: fmt.Sprintf(`Check a result bundle directory against a trusted plan, reading only local
files and never the network. The report states three facts separately:
validity (the bundle is intact and consistent with the plan), completeness
(every required job reached its planned budget or, for a replay plan, ran
every expected case against the pinned seeds) and observations (findings,
replay failure entries and metrics, which are worker claims). Bodies are
never decrypted, and no body bytes or finding inputs are printed: findings
are named by id and kind, and replay failure entries by kind and published
ordinal label.

--format json writes a document described by
schemas/fuzzmuster/v0/verify-report.schema.json. See
docs/design/records-v0.md for the checks.

Exit codes: %d valid, complete, no finding and no failed replay case; %d a
finding or a failed replay case was reported; %d valid but incomplete; %d
the bundle is invalid; %d the plan or bundle path does not exist; %d the
plan cannot be used; %d usage.`,
			foundry.ExitSuccess, foundry.ExitTestFailure, foundry.ExitTestInterrupted,
			foundry.ExitDataCorrupt, foundry.ExitFileNotFound, foundry.ExitDataInvalid, foundry.ExitUsage),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return &UsageError{fmt.Errorf("%s takes one bundle directory, got %d arguments", cmd.CommandPath(), len(args))}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "text" && format != "json" {
				return &UsageError{fmt.Errorf("unsupported --format %s (use text or json)", quoted(format))}
			}
			if planPath == "" {
				return &UsageError{errors.New("--plan is required: the trusted plan to verify against")}
			}
			planRaw, err := readPlan(planPath)
			if err != nil {
				return err
			}
			root, err := os.OpenRoot(args[0])
			if err != nil {
				return &InputError{inputCode(err), fmt.Errorf("bundle %s: %s", quoted(args[0]), reason(err))}
			}
			defer func() { _ = root.Close() }()
			report, err := verify.Verify(verify.DirFS(root), planRaw)
			var pe *verify.PlanError
			if errors.As(err, &pe) {
				return &InputError{foundry.ExitDataInvalid, fmt.Errorf("plan %s: %s", quoted(planPath), quoted(pe.Err.Error()))}
			}
			if err != nil {
				return err
			}
			if format == "json" {
				err = writeVerifyJSON(cmd.OutOrStdout(), report)
			} else {
				err = writeVerifyText(cmd.OutOrStdout(), report)
			}
			if err != nil {
				return fmt.Errorf("cannot write report: %w", err)
			}
			return reportExit(report)
		},
	}
	cmd.Flags().StringVar(&planPath, "plan", "", "the trusted plan (required)")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

// readPlan reads the trusted plan, refusing anything but a regular file
// within the plan size limit.
func readPlan(path string) ([]byte, error) {
	return readInput("plan", path, verify.MaxPlanBytes)
}

// readInput reads an operator's input file, following a link to it but
// refusing anything that is not a regular file, and anything over max
// bytes. The open does not block on a FIFO.
func readInput(what, path string, max int) ([]byte, error) {
	fail := func(code int, why string) error {
		return &InputError{code, fmt.Errorf("%s %s: %s", what, quoted(path), why)}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, fail(inputCode(err), reason(err))
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fail(foundry.ExitDataInvalid, reason(err))
	}
	if !info.Mode().IsRegular() {
		return nil, fail(foundry.ExitDataInvalid, "not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, fail(foundry.ExitDataInvalid, reason(err))
	}
	if len(raw) > max {
		return nil, fail(foundry.ExitDataInvalid, fmt.Sprintf("larger than %d bytes", max))
	}
	return raw, nil
}

// maxDiagnostic bounds any quoted value in a diagnostic.
const maxDiagnostic = 200

// quoted renders a value for stderr as a Go-quoted string, so control
// characters and newlines in a path or a message are escaped, and truncates
// it to a bounded length.
func quoted(s string) string {
	if len(s) > maxDiagnostic {
		s = s[:maxDiagnostic] + "..."
	}
	return strconv.Quote(s)
}

// reason gives the operating-system reason for a file error without
// repeating the path.
func reason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return quoted(err.Error())
}

func inputCode(err error) int {
	if errors.Is(err, fs.ErrNotExist) {
		return foundry.ExitFileNotFound
	}
	return foundry.ExitDataInvalid
}

func reportExit(r *verify.Report) error {
	switch r.ExitCode {
	case foundry.ExitSuccess:
		return nil
	case foundry.ExitDataCorrupt:
		return &ReportExit{r.ExitCode, "the bundle is invalid"}
	case foundry.ExitTestFailure:
		if *r.Observations.FindingCount == 0 {
			return &ReportExit{r.ExitCode, "a replay attempt reported a failed case"}
		}
		return &ReportExit{r.ExitCode, "an attempt reported a finding"}
	case foundry.ExitTestInterrupted:
		return &ReportExit{r.ExitCode, "the bundle is incomplete"}
	}
	return fmt.Errorf("unexpected report exit code %d", r.ExitCode)
}

func writeVerifyJSON(w io.Writer, r *verify.Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// writeVerifyText prints the report facts. Every value printed is an id,
// digest, count or token constrained by the schemas; nothing else from a
// record is echoed.
func writeVerifyText(w io.Writer, r *verify.Report) error {
	out := &report{w: w}
	out.printf("plan: %s\n", r.PlanDigest)
	if r.Validity.Status == "invalid" {
		out.printf("validity: invalid, %d problems\n", len(r.Validity.Problems))
		for _, p := range r.Validity.Problems {
			out.printf("  %s", p.Code)
			if p.JobID != "" {
				out.printf(" job=%s", p.JobID)
			}
			if p.RecordID != "" {
				out.printf(" record=%s", p.RecordID)
			}
			if p.Body != "" {
				out.printf(" body=%s", p.Body)
			}
			out.println("")
		}
		out.println("completeness: not assessed")
		out.println("observations: not assessed")
		out.printf("exit: %d\n", r.ExitCode)
		return out.done(nil)
	}
	out.printf("validity: valid, %d referenced bodies withheld\n", *r.Validity.BodiesWithheld)
	out.printf("completeness: %s\n", r.Completeness.Status)
	for _, j := range *r.Completeness.Jobs {
		req := "optional"
		if j.Required {
			req = "required"
		}
		flag := ""
		switch {
		case j.BudgetReached != nil:
			flag = fmt.Sprintf("budget reached %t", *j.BudgetReached)
		case j.CasesComplete != nil:
			flag = fmt.Sprintf("cases complete %t", *j.CasesComplete)
		}
		if c := j.Cases; c != nil {
			if c.Run != nil {
				flag += fmt.Sprintf(" (%d of %d expected cases ran, %d failed)", *c.Run, c.Expected, *c.Failed)
			} else {
				flag += fmt.Sprintf(" (%d expected cases, no per-case evidence)", c.Expected)
			}
		}
		out.printf("  job %s (%s): %s, %s, %s, %d attempts\n", j.JobID, req, j.State, j.Reason, flag, j.Attempts)
	}
	out.printf("observations (worker claims): %d findings\n", *r.Observations.FindingCount)
	for _, f := range *r.Observations.Findings {
		out.printf("  finding %s %s in job %s, attempt %s\n", f.FindingID, f.Kind, f.JobID, f.AttemptID)
	}
	if r.Observations.Failures != nil {
		out.printf("replay failure entries (worker claims): %d, %d of kind fail\n", len(*r.Observations.Failures), *r.Observations.FailEntryCount)
		for _, f := range *r.Observations.Failures {
			label := ""
			if f.Label != "" {
				label = " " + f.Label
			}
			out.printf("  %s%s in job %s, attempt %s\n", f.Kind, label, f.JobID, f.AttemptID)
		}
	}
	for _, j := range *r.Observations.Jobs {
		out.printf("  job %s: %d executions", j.JobID, j.Executions)
		if j.Coverage != nil {
			out.printf(", coverage %d %s (%s)", j.Coverage.Value, j.Coverage.Unit, j.Coverage.Engine)
		}
		out.printf(", binary %s, attempt %s\n", j.SubjectBinary, j.AttemptID)
	}
	out.printf("exit: %d\n", r.ExitCode)
	return out.done(nil)
}
