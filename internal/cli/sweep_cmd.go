package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/output"
	"github.com/appversal/appstorys-cli/internal/project"
)

func newSweepCmd() *cobra.Command {
	var format, kind string
	var all bool

	cmd := &cobra.Command{
		Use:   "sweep",
		Short: "List what the integration probably missed, to check in the code",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			switch format {
			case "table", "json", "md", "":
			default:
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("unknown --format %q", format)}
			}
			if kind != "" && !slices.Contains(leadKinds, kind) {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("unknown --kind %q: the kinds are %s", kind, strings.Join(leadKinds, ", "))}
			}

			report, err := buildSweep(app)
			if err != nil {
				return err
			}
			// The counts stay those of every lead.
			report.Leads = slices.DeleteFunc(report.Leads, func(l Lead) bool {
				return kind != "" && l.Kind != kind || !all && l.Dismissed != ""
			})
			return writeSweep(app, format, report)
		},
	}

	cmd.Flags().StringVar(&format, "format", "table", "output format: table|json|md")
	cmd.Flags().StringVar(&kind, "kind", "", "list only this kind of lead: "+strings.Join(leadKinds, "|"))
	cmd.Flags().BoolVar(&all, "all", false, "list dismissed leads too")
	cmd.AddCommand(newSweepDismissCmd(), newSweepRestoreCmd())
	return cmd
}

func newSweepDismissCmd() *cobra.Command {
	var reason string

	cmd := &cobra.Command{
		Use:   "dismiss <id>...",
		Short: "Leave leads out of the sweep, saying why, in .appstorys-cli.yaml",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			why := strings.TrimSpace(reason)
			if why == "" {
				return &CLIError{Code: ExitUsageOrConfig, Err: errors.New("say why with --reason \"...\": it's saved for whoever reads the config next")}
			}
			// Sweep as if these were dismissed already: a group's ID then still finds
			// what is left of it when that's too little to be listed as one.
			for _, id := range args {
				app.Config.Sweep.Dismissed = append(app.Config.Sweep.Dismissed, config.DismissedLead{ID: id, Reason: why})
			}
			report, err := buildSweep(app)
			if err != nil {
				return err
			}
			// Every ID is checked before anything is written, so that a typo can't
			// hide anything.
			var entries []config.DismissedLead
			for _, id := range args {
				i := slices.IndexFunc(report.Leads, func(l Lead) bool { return l.ID == id })
				if i < 0 {
					return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("no lead has the ID %s: run `appstorys-cli sweep` for the current IDs", id)}
				}
				l := report.Leads[i]
				entry := config.DismissedLead{ID: id, Kind: l.Kind, Symbol: l.Symbol, Reason: why}
				if l.canGrow() {
					entry.Count = l.Count
				}
				entries = append(entries, entry)
			}
			return saveSweep(app, "Dismissed", args, func(saved *config.SweepConfig) error {
				for _, e := range entries {
					if at := slices.IndexFunc(saved.Dismissed, dismissalOf(e.ID)); at >= 0 {
						// Both sides of a merge conflict may be there: leave one.
						others := slices.DeleteFunc(slices.Clone(saved.Dismissed[at+1:]), dismissalOf(e.ID))
						saved.Dismissed = append(append(saved.Dismissed[:at], e), others...)
					} else {
						saved.Dismissed = append(saved.Dismissed, e)
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why these aren't worth acting on (required)")
	return cmd
}

func newSweepRestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restore <id>...",
		Short: "Bring dismissed leads back",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			return saveSweep(app, "Restored", args, func(saved *config.SweepConfig) error {
				for _, id := range args {
					if !slices.ContainsFunc(saved.Dismissed, dismissalOf(id)) {
						return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("%s isn't dismissed: `appstorys-cli sweep --all` lists what is", id)}
					}
				}
				for _, id := range args {
					saved.Dismissed = slices.DeleteFunc(saved.Dismissed, dismissalOf(id))
				}
				return nil
			})
		},
	}
}

func dismissalOf(id string) func(config.DismissedLead) bool {
	return func(d config.DismissedLead) bool { return d.ID == id }
}

// saveSweep changes the decisions in the config file in use.
func saveSweep(app *App, done string, ids []string, change func(*config.SweepConfig) error) error {
	path := config.Path(app.Root, app.ConfigPath)
	if err := config.UpdateSweep(path, change); err != nil {
		if errors.As(err, new(*CLIError)) {
			return err
		}
		return &CLIError{Code: ExitUsageOrConfig, Err: err}
	}
	fmt.Fprintf(app.Out, "%s %s in %s; commit it.\n", done, strings.Join(ids, ", "), path)
	return nil
}

var sweepHeaders = []string{"id", "kind", "file:line", "what", "fix"}

func writeSweep(app *App, format string, report SweepReport) error {
	if format == "json" {
		return output.WriteJSON(app.Out, report)
	}
	write := output.WriteTable
	if format == "md" {
		write = output.WriteMarkdownTable
	}
	rows := make([][]string, 0, len(report.Leads))
	for _, l := range report.Leads {
		what, fix := l.Reason, l.Fix
		if l.Dismissed != "" {
			// A reason is free text: keep it to its row.
			fix = "dismissed: " + strings.Join(strings.Fields(l.Dismissed), " ")
		}
		if format == "md" { // either may hold a dismissal's reason
			what, fix = strings.ReplaceAll(what, "|", `\|`), strings.ReplaceAll(fix, "|", `\|`)
		}
		at := fmt.Sprintf("%s:%d", l.File, l.Line)
		if l.isGroup() {
			at = l.File
		}
		rows = append(rows, []string{l.ID, l.Kind, at, what, fix})
	}
	if err := write(app.Out, sweepHeaders, rows); err != nil {
		return err
	}
	// The blank lines keep Markdown from reading these as rows.
	for _, l := range report.Leads {
		if !l.isGroup() {
			continue
		}
		fmt.Fprintf(app.Out, "\n%s (%s) stands for:\n\n", l.File, l.ID)
		for _, e := range l.Evidence {
			fmt.Fprintf(app.Out, "- %s:%d %s\n", e.File, e.Line, e.Note)
		}
	}
	if n := report.NotLoaded.Count; n > 0 {
		fmt.Fprintf(app.Out, "\nNot loaded: %d file(s) the app never loads, in %s\n", n, strings.Join(report.NotLoaded.Folders, ", "))
	}
	for _, c := range report.NotChecked {
		fmt.Fprintf(app.Out, "\nNot checked: %s (%s)\n", platformNames[project.Platform(c.Platform)], c.Reason)
	}
	for _, d := range report.Unmatched {
		fmt.Fprintf(app.Out, "\nMatches nothing: %s (%s); `appstorys-cli sweep restore %s` removes it\n", d.Symbol, d.ID, d.ID)
	}
	_, err := fmt.Fprintf(app.Out, "\n%d open, %d dismissed.\n", report.Open, report.Dismissed)
	return err
}
