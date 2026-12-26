package cli

import (
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

func newSetupCmd() *cobra.Command {
	var apply bool
	after := check{Build: true}

	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Do init and integrate in one go, then build the app and report",
		Long: "Adds the SDK, the init call, the overlay host and screen tracking, as `init` and `integrate` do, and on iOS builds the app.\n" +
			"Without --apply it shows the changes and writes nothing. The integration is not complete until `appstorys-cli status` says so.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())
			supported, err := detectSupported(app, nil)
			if err != nil {
				return err
			}
			ios := slices.ContainsFunc(supported, func(i project.ProjectInfo) bool { return i.Platform == project.IOS })
			if err := after.usable("setup", apply, ios); err != nil {
				return err
			}

			// Both are planned before anything is written, so what stops
			// either stops setup with the project as it was.
			first, err := planInit(app, supported)
			if err != nil {
				return err
			}
			second, err := planSetupIntegrate(app, supported)
			if err != nil {
				return err
			}
			if !apply {
				writeInitDiff(app, first.Changes)
				writeIntegrateDiff(app, second.Changes)
				if len(first.Changes)+len(second.Changes) == 0 {
					fmt.Fprintln(app.Out, "Nothing to add: init and integrate have no change to make here.")
				} else {
					fmt.Fprintln(app.Out, "Nothing was written. Run `appstorys-cli setup --apply` to write these (needs a git repo with a clean tree).")
				}
				for _, note := range append(first.Notes, second.Notes...) {
					fmt.Fprintln(app.Out, "Still needed manually —", note)
				}
				return nil
			}
			if err := checkCleanTree(app); err != nil {
				return err
			}
			return applySetup(app, supported, first, after)
		},
	}
	cmd.Flags().BoolVar(&apply, "apply", false, "write the changes (requires a clean git tree)")
	after.flags(cmd)
	return cmd
}

// planSetupIntegrate is integrate's plan as `integrate` would apply it: without
// what the project's config says to leave out.
func planSetupIntegrate(app *App, supported []project.ProjectInfo) (initPlan, error) {
	all, steps, err := planIntegrate(app, supported, true)
	if err != nil {
		return initPlan{}, err
	}
	kept, err := filterSuggestions(all, "", app.Config.Integrate.MinConfidence, "")
	if err != nil {
		return initPlan{}, &CLIError{Code: ExitUsageOrConfig, Err: err}
	}
	steps = append(steps, androidImportSteps(kept)...)
	if n := len(all) - len(kept); n > 0 {
		steps = append(steps, fmt.Sprintf("%d change(s) are below integrate.min_confidence (%v) in .appstorys-cli.yaml and left out; `appstorys-cli integrate --min-confidence 0` shows them.", n, app.Config.Integrate.MinConfidence))
	}
	return initPlan{Changes: kept, Notes: steps}, nil
}

// setupStep is one of setup's steps and how it went.
type setupStep struct{ Name, Outcome string }

const (
	stepDone       = "done"
	stepNothing    = "nothing to add"
	stepNotReached = "not reached"
)

// applySetup writes init's changes, plans integrate on the result and writes
// that, then builds and runs the app. Whatever happens it ends with one report
// that says how far it got. It takes nothing back: the developer may want what
// works, so it says how to.
func applySetup(app *App, supported []project.ProjectInfo, first initPlan, after check) error {
	r := applyReport{Command: "setup", Changes: first.Changes, Manual: first.Notes, Version: first.Version, Elsewhere: !first.IOS}
	step := func(name, outcome string) { r.Steps = append(r.Steps, setupStep{name, outcome}) }
	write := func(changes []suggest.Suggestion) (string, error) {
		if len(changes) == 0 {
			return stepNothing, nil
		}
		if err := applySuggestions(app.Root, changes); err != nil {
			return "FAILED: " + err.Error(), err
		}
		return stepDone, nil
	}

	outcome, failed := write(first.Changes)
	step("init", outcome)
	if failed != nil {
		r.Changes = nil // the files are in the list of what to undo
		step("integrate", stepNotReached)
	} else {
		second, err := planSetupIntegrate(app, supported)
		if err != nil {
			outcome, failed = "FAILED: "+err.Error(), err
		} else if outcome, failed = write(second.Changes); failed == nil {
			r.Changes = append(slices.Clone(r.Changes), second.Changes...)
			r.Manual = append(slices.Clone(r.Manual), second.Notes...)
		}
		step("integrate", outcome)
	}
	// Before the build, which can add files of Xcode's.
	cfg, temp := configFiles(app)
	r.Undo = undoSteps(app.Root, cfg, temp)

	if first.IOS {
		if failed != nil {
			step("build", stepNotReached)
			step("run", stepNotReached)
		} else {
			r.check(app, after)
			step("build", r.buildOutcome())
			step("run", r.runOutcome())
		}
	}
	r.Failed = failed != nil || r.buildOutcome() == "FAILED"
	r.write(app.Out)
	if failed != nil {
		return fmt.Errorf("setup stopped before it was finished; what it wrote is still there: %w", failed)
	}
	return checksErr(r, "the app does not build after setup --apply; the changes are written — review them with `git diff`, fix or revert")
}

func (r applyReport) buildOutcome() string {
	switch {
	case r.Build == nil:
		return "turned off"
	case r.Build.Skipped != "":
		return "not run"
	case r.Build.OK:
		return stepDone
	}
	return "FAILED"
}

func (r applyReport) runOutcome() string {
	switch {
	case r.Run == nil:
		return "not asked for (--run)"
	case r.Run.Skipped:
		return stepNotReached
	case r.Run.State == runOK:
		return stepDone
	case r.Run.State == runFailed:
		return "FAILED"
	}
	return "could not tell"
}

// undoSteps say how to take back everything written since the tree was clean.
// keep names files, from root, that setup didn't write and undoing must leave.
func undoSteps(root string, keep ...string) []string {
	cmd := exec.Command("git", "status", "--porcelain", "-z", "-uall", "--", ".")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	prefix, err := exec.Command("git", "-C", root, "rev-parse", "--show-prefix").Output()
	if err != nil {
		return nil
	}
	var changed, added []string
	for _, entry := range strings.Split(string(out), "\x00") {
		if len(entry) < 4 {
			continue
		}
		name := strings.TrimPrefix(entry[3:], strings.TrimSpace(string(prefix)))
		if slices.Contains(keep, name) {
			continue
		}
		file := shellQuote(name)
		if strings.HasPrefix(entry, "??") {
			added = append(added, file)
		} else {
			changed = append(changed, file)
		}
	}
	var steps []string
	if len(changed) > 0 {
		steps = append(steps, "git restore "+strings.Join(changed, " "))
	}
	if len(added) > 0 {
		steps = append(steps, "delete the new files: "+strings.Join(added, " "))
	}
	return steps
}

// writeSteps prints how far setup got and, when it didn't get to the end, how to
// go back.
func (r applyReport) writeSteps(w io.Writer) {
	for i, s := range r.Steps {
		label := ""
		if i == 0 {
			label = "Steps"
		}
		fmt.Fprintf(w, "  %-12s %s: %s\n", label, s.Name, s.Outcome)
	}
	if r.Failed && len(r.Undo) > 0 {
		fmt.Fprintln(w, "  To undo      from the project's folder:")
		for _, u := range r.Undo {
			fmt.Fprintf(w, "                 %s\n", u)
		}
	}
}
