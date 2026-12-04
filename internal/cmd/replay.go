package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/fulmenhq/gofulmen/foundry"
	"github.com/spf13/cobra"

	"github.com/fulmenhq/fuzzmuster/internal/replay"
)

// notifySignals delivers SIGINT and SIGTERM for the duration of a replay.
// Tests replace it.
var notifySignals = func() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	return ch, func() { signal.Stop(ch) }
}

// exitNow ends the process on a second signal. Tests replace it.
var exitNow = os.Exit

func signalCode(s os.Signal) int {
	if s == syscall.SIGTERM {
		return foundry.ExitSignalTerm
	}
	return foundry.ExitSignalInt
}

// refusalCode maps a replay refusal to its catalog exit code.
func refusalCode(k replay.Kind) int {
	switch k {
	case replay.PlanUnsupported:
		return foundry.ExitDataInvalid
	case replay.OutUnwritable:
		return foundry.ExitFileWriteError
	case replay.MissingTool:
		return foundry.ExitMissingDependency
	case replay.HostInvalid:
		return foundry.ExitEnvironmentInvalid
	case replay.BuildFailed:
		return foundry.ExitTestError
	case replay.Failed:
		return foundry.ExitFailure
	}
	return foundry.ExitFailure
}

func newReplayCmd() *cobra.Command {
	var planPath, out, projectPath, root, format string
	cmd := &cobra.Command{
		Use:   "replay --plan <plan.json> --out <bundle-dir>",
		Short: "Replay a plan's reviewed seeds and write a result bundle",
		Long: fmt.Sprintf(`Replay a go-native replay plan: build each target's test binary, run every
reviewed seed once under the plan's deadline, write a result bundle to
--out and check it as verify would. No fuzzing engine mutates anything.

The project file (--project) must be the one the plan pins; it supplies each
target's package path and seed sources. Each job runs against a read-only
copy of its seeds, in a private directory with its own home, caches and
temporary files, with no PATH, no proxy and no credentials. Harness output
goes to a log in that directory, never to the console or the bundle. The
directory is removed when every job ran all its cases without a failure;
otherwise its path is printed to stderr.

An existing --out is refused, never replaced. The one exception: an empty
directory created at --out by something else while the finished bundle is
moved there is replaced by the bundle. On a refusal nothing is written to
--out or stdout.
--format json writes a document described by
schemas/fuzzmuster/v0/replay-output.schema.json. See
docs/design/replay-runner.md.

The first SIGINT or SIGTERM stops the running job; replay then writes the
bundle, marking jobs that did not start, and exits with the signal's code.
verify reports such a bundle as %d, or %d if a case failed before the
interrupt. A second signal exits at once, without a bundle.

The build never runs a version control tool and uses no credentials, so a
module that can only be downloaded that way fails the build (%d). Download
such modules into the module cache in a step of your own first (go mod
download), or vendor them.

Linux and macOS only; on other hosts replay refuses with %d.

Exit codes: %d every expected case ran and none failed; %d a case failed;
%d incomplete (a case count that differs, a deadline, a harness that
stopped early or seeds that changed); %d/%d interrupted by SIGINT/SIGTERM;
%d the plan or project file does not exist; %d the plan or project cannot
be replayed; %d --out exists or cannot be written; %d no go command; %d the
host or toolchain does not match the plan; %d a build failed; %d usage.`,
			foundry.ExitTestInterrupted, foundry.ExitTestFailure, foundry.ExitTestError, foundry.ExitEnvironmentInvalid,
			foundry.ExitSuccess, foundry.ExitTestFailure, foundry.ExitTestInterrupted,
			foundry.ExitSignalInt, foundry.ExitSignalTerm, foundry.ExitFileNotFound, foundry.ExitDataInvalid,
			foundry.ExitFileWriteError, foundry.ExitMissingDependency, foundry.ExitEnvironmentInvalid,
			foundry.ExitTestError, foundry.ExitUsage),
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case format != "text" && format != "json":
				return &UsageError{fmt.Errorf("unsupported --format %s (use text or json)", quoted(format))}
			case planPath == "":
				return &UsageError{errors.New("--plan is required: the trusted replay plan")}
			case out == "":
				return &UsageError{errors.New("--out is required: the bundle directory to create")}
			case projectPath == "":
				return &UsageError{errors.New("--project must name the project file")}
			}
			planRaw, err := readPlan(planPath)
			if err != nil {
				return err
			}
			if _, err := os.Stat(projectPath); errors.Is(err, fs.ErrNotExist) {
				return &InputError{foundry.ExitFileNotFound, fmt.Errorf("project file %s: %s", quoted(projectPath), reason(err))}
			}
			rootDir, _, err := projectRoot(cmd, root, projectPath)
			if err != nil {
				return err
			}

			// The first signal interrupts the replay; a second exits at once.
			// finish stops listening and returns the first signal's code, or
			// 0: a signal already delivered when it is called is counted.
			sigs, stop := notifySignals()
			defer stop()
			interrupt := make(chan struct{})
			done, finished := make(chan struct{}), make(chan struct{})
			var sigCode atomic.Int32
			go func() {
				defer close(finished)
				select {
				case s := <-sigs:
					sigCode.Store(int32(signalCode(s)))
					close(interrupt)
				case <-done:
					select {
					case s := <-sigs:
						sigCode.Store(int32(signalCode(s)))
					default:
					}
					return
				}
				select {
				case s := <-sigs:
					exitNow(signalCode(s))
				case <-done:
				}
			}()
			var once sync.Once
			finish := func() int {
				once.Do(func() { close(done); <-finished })
				return int(sigCode.Load())
			}
			defer finish()

			stderr := cmd.ErrOrStderr()
			res, err := replay.Run(replay.Options{
				PlanRaw: planRaw, ProjectPath: projectPath, Root: rootDir, Out: out, Interrupt: interrupt,
				Tool: "fuzzmuster " + info.Version,
			})
			if errors.Is(err, replay.ErrInterrupted) {
				return &ReportExit{int(sigCode.Load()), "interrupted before any bundle was written"}
			}
			var re *replay.Error
			if errors.As(err, &re) {
				if re.KeptDir != "" {
					_, _ = fmt.Fprintf(stderr, "kept: %s\n", strconv.Quote(re.KeptDir))
				}
				return &InputError{refusalCode(re.Kind), re}
			}
			if err != nil {
				return err
			}

			exit, _ := replayExit(res.Report.ExitCode, res.Interrupted, int(sigCode.Load()))
			if format == "json" {
				err = writeReplayJSON(cmd.OutOrStdout(), res, out, exit)
			} else {
				err = writeReplayText(cmd.OutOrStdout(), res, out, exit)
			}
			if res.KeptDir != "" {
				_, _ = fmt.Fprintf(stderr, "kept: %s\n", strconv.Quote(res.KeptDir))
			}
			if err != nil {
				return fmt.Errorf("cannot write report: %w", err)
			}
			// A signal that arrived while the report was written still sets
			// the exit code; the document already written states the code
			// as it was then.
			exit, interrupted := replayExit(res.Report.ExitCode, res.Interrupted, finish())
			switch {
			case interrupted:
				return &ReportExit{exit, "interrupted; the bundle was written"}
			case exit == foundry.ExitSuccess:
				return nil
			}
			return reportExit(res.Report)
		},
	}
	f := cmd.Flags()
	f.StringVar(&planPath, "plan", "", "the trusted replay plan (required)")
	f.StringVar(&out, "out", "", "the bundle directory to create; an existing one is refused (required)")
	f.StringVar(&projectPath, "project", "fuzzmuster.yaml", "the project file the plan pins")
	f.StringVar(&root, "root", "", rootFlagHelp)
	f.StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

// replayExit is the command's exit code: verify's verdict for the bundle,
// unless a signal arrived at any point, even after the last job while the
// bundle was written and checked; then it is the signal's code.
func replayExit(verdict int, runInterrupted bool, sig int) (int, bool) {
	switch {
	case sig != 0:
		return sig, true
	case runInterrupted:
		return foundry.ExitSignalInt, true
	}
	return verdict, false
}

type replayDoc struct {
	V          int    `json:"v"`
	PlanDigest string `json:"plan_digest"`
	Bundle     string `json:"bundle"`
	ExitCode   int    `json:"exit_code"`
}

func writeReplayJSON(w io.Writer, res *replay.Result, out string, exit int) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(replayDoc{V: 0, PlanDigest: res.PlanDigest, Bundle: out, ExitCode: exit})
}

// writeReplayText prints one line per job, then the bundle and exit code.
// Every value is an id, an outcome code, a count or a published ordinal
// label; nothing a harness printed is echoed.
func writeReplayText(w io.Writer, res *replay.Result, out string, exit int) error {
	r := &report{w: w}
	r.printf("plan: %s\n", res.PlanDigest)
	for _, j := range res.Jobs {
		if !j.Started {
			r.printf("job %s: not started, %d expected cases\n", j.JobID, j.Expected)
			continue
		}
		c := j.Cases
		if c.Run != nil {
			r.printf("job %s: %s, %d expected, %d ran, %d failed\n", j.JobID, j.Outcome, c.Expected, *c.Run, *c.Failed)
		} else {
			r.printf("job %s: %s, %d expected, no per-case evidence\n", j.JobID, j.Outcome, c.Expected)
		}
		for _, e := range c.Failures {
			if e.Label != "" {
				r.printf("  %s %s\n", e.Kind, e.Label)
			} else {
				r.printf("  %s\n", e.Kind)
			}
		}
	}
	r.printf("bundle: %s\n", strconv.Quote(out))
	r.printf("exit: %d\n", exit)
	return r.done(nil)
}
