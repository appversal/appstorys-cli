package cli

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/output"
)

func newStatusCmd() *cobra.Command {
	var (
		format string
		push   bool
		dryRun bool
		actor  string
	)

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the integration checklist: what passes, what fails, and the command that fixes each failure",
		Long: "Runs the dependency, init, screen and lint checks together and prints one checklist. " +
			"Every check has a stable ID. A failing check names the command that fixes it (Next) or what to do " +
			"by hand (Manual). Exits 1 when any check fails. Writes nothing.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			if dryRun && !push {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("--dry-run only applies with --push")}
			}
			if actor != "human" && actor != "agent" {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("--actor must be human or agent, got %q", actor)}
			}

			report, err := buildStatus(app)
			if err != nil {
				return err
			}

			report.Update = app.updateNotice()

			if dryRun {
				// Show exactly what --push would send, and send nothing.
				key, appID := app.Config.Link.PathKey, app.Config.Link.AppID
				if key == "" {
					if key, err = newPathKey(); err != nil {
						return err
					}
					fmt.Fprintln(app.ErrOut, "This repo isn't linked yet, so the hashes below use a throwaway key and appId is empty.")
				}
				// The exact request body, not the usual envelope.
				enc := json.NewEncoder(app.Out)
				enc.SetIndent("", "  ")
				if err := enc.Encode(buildPushPayload(report, appID, key, actor, gitState(app.Root))); err != nil {
					return err
				}
			} else {
				if err := writeStatus(app, format, report); err != nil {
					return err
				}
				if push {
					if err := pushStatus(cmd.Context(), app, report, actor); err != nil {
						return err
					}
				}
			}
			if report.Summary.Fail > 0 {
				return &CLIError{Code: ExitFindings, Err: fmt.Errorf("status found failing checks")}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&format, "format", "table", "output format: table|json|md")
	cmd.Flags().BoolVar(&push, "push", false, "also upload the checklist to the AppStorys dashboard (needs `appstorys-cli link`)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "with --push: print the exact payload instead of sending it")
	cmd.Flags().StringVar(&actor, "actor", "human", "who is running this, shown on the dashboard: human|agent")
	return cmd
}

var statusHeaders = []string{"status", "check", "file:line", "detail"}

func statusRows(report StatusReport) [][]string {
	multi := len(report.Platforms) > 1
	rows := make([][]string, 0, len(report.Checks))
	for _, c := range report.Checks {
		id := c.ID
		if multi {
			id = c.Platform + "/" + id
		}
		loc := "-"
		if c.File != "" {
			loc = c.File
			if c.Line > 0 {
				loc += ":" + strconv.Itoa(c.Line)
			}
		}
		detail := c.Reason
		if detail == "" {
			detail = c.Title
		}
		switch {
		case c.Next != "":
			detail += " → run: " + c.Next
		case c.Manual != "" && c.Status != CheckSkip:
			detail += " → " + c.Manual
		}
		rows = append(rows, []string{c.Status, id, loc, detail})
	}
	return rows
}

func writeStatus(app *App, format string, report StatusReport) error {
	switch format {
	case "json":
		return output.WriteJSON(app.Out, report)
	case "md", "table", "":
		write := output.WriteTable
		if format == "md" {
			write = output.WriteMarkdownTable
		}
		if err := write(app.Out, statusHeaders, statusRows(report)); err != nil {
			return err
		}
		s := report.Summary
		fmt.Fprintf(app.Out, "\n%d passed, %d failed, %d warnings, %d unknown, %d skipped.", s.Pass, s.Fail, s.Warn, s.Unknown, s.Skip)
		switch {
		case report.Complete:
			fmt.Fprintln(app.Out, " Integration checks are complete for what the CLI found. It may have missed screens: compare the list with the app.")
		case s.Fail > 0:
			fmt.Fprintln(app.Out, " Not complete: fix the failures from the top down, then re-run status.")
		case unsupportedSDK(report):
			fmt.Fprintln(app.Out, " No failures, but not complete: the app's SDK version is older than this CLI knows, so start with sdk.dependency.")
		default:
			fmt.Fprintln(app.Out, " No failures, but not complete: confirm the unknown and skipped checks by hand.")
		}
		return nil
	default:
		return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("unknown --format %q", format)}
	}
}
