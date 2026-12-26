package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/output"
	"github.com/appversal/appstorys-cli/internal/project"
)

func newDoctorCmd() *cobra.Command {
	var format string
	var after check

	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check init placement, screen tracking and overlay hosts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			supported, err := detectSupported(app, nil)
			if err != nil {
				return err
			}

			if err := after.usable("doctor", true, slices.ContainsFunc(supported, func(i project.ProjectInfo) bool { return i.Platform == project.IOS })); err != nil {
				return err
			}

			var results []DoctorResult
			for _, info := range supported {
				sites, err := scanPlatform(app, info)
				if err != nil {
					return err
				}
				r, err := doctorPlatform(app, info, sites)
				if err != nil {
					return err
				}
				results = append(results, r...)
			}

			if after.Run {
				// On stderr, so the report stays one that can be parsed.
				_, run := after.do(app.Root, app.ErrOut)
				results = append(results, run.doctorRow())
			}

			if err := writeDoctorResults(app, format, results); err != nil {
				return err
			}
			for _, r := range results {
				if strings.HasPrefix(r.Status, "fail:") || strings.HasPrefix(r.Status, "warn: run: ") {
					return &CLIError{Code: ExitFindings, Err: fmt.Errorf("doctor found failing checks")}
				}
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&after.Run, "run", false, "on iOS: build the app, run it on a simulator and report whether AppStorys started, from the SDK's log")
	after.simulatorFlag(cmd)
	cmd.Flags().StringVar(&format, "format", "table", "output format: table|json|md")
	return cmd
}

// doctorPlatform runs doctor's checks for one detected platform over
// its already-scanned call sites. It's shared by `doctor` and `status`.
func doctorPlatform(app *App, info project.ProjectInfo, sites []extract.CallSite) ([]DoctorResult, error) {
	rows, err := platformRows(app, info, sites)
	rows = slices.DeleteFunc(rows, func(r DoctorResult) bool { return r.Check == "screen" && r.File != "-" && !selected(app, r.File) })
	if err != nil {
		return nil, err
	}
	for i, r := range rows {
		if r.Check != "init" || r.Status != noInitCall {
			continue
		}
		unread, err := unreadInit(app, info.Platform, sites)
		if err != nil {
			return nil, err
		}
		if unread != nil {
			rows[i].File, rows[i].Line = unread.File, unread.Line
			rows[i].Status = "warn: " + unread.unchecked()
		}
	}
	if info.Platform == project.ReactNative {
		return rows, nil
	}
	if info.Platform == project.IOS && len(sites) > 0 {
		pkg, err := checkIOSPackage(app)
		if err != nil {
			return nil, err
		}
		rows = append(rows, pkg...)
	}
	imports, err := checkSDKImports(app, info.Platform, sites)
	if err != nil {
		return nil, err
	}
	args, err := checkInitArguments(app, info.Platform, sites)
	return append(append(rows, imports...), args...), err
}

func platformRows(app *App, info project.ProjectInfo, sites []extract.CallSite) ([]DoctorResult, error) {
	switch info.Platform {
	case project.Android:
		return doctorAndroid(app, sites)
	case project.ReactNative:
		return doctorReactNative(app, sites)
	case project.Flutter:
		return doctorFlutter(app, sites)
	case project.IOS:
		return doctorSwift(app, sites)
	default:
		return nil, &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(
			"doctor doesn't support %s yet (only android, react-native and flutter are implemented so far)", info.Platform)}
	}
}

var doctorHeaders = []string{"check", "screen", "file:line", "tracked as", "overlay", "status"}

// saysWhy reports whether the rows say what made each type a screen.
func saysWhy(results []DoctorResult) bool {
	return slices.ContainsFunc(results, func(r DoctorResult) bool { return r.ScreenBy != "" })
}

func doctorHeadersFor(results []DoctorResult) []string {
	if saysWhy(results) {
		return append(slices.Clone(doctorHeaders), "a screen because")
	}
	return doctorHeaders
}

func doctorRows(results []DoctorResult) [][]string {
	why := saysWhy(results)
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		loc := "-"
		if r.File != "" && r.File != "-" {
			loc = r.File
			if r.Line > 0 {
				loc += ":" + strconv.Itoa(r.Line)
			}
		}
		trackedAs := r.TrackedAs
		if trackedAs == "" {
			trackedAs = "-"
		}
		overlay := r.Overlay
		if overlay == "" {
			overlay = "-"
		}
		screen := r.Screen
		if screen == "" {
			screen = "-"
		}
		row := []string{r.Check, screen, loc, trackedAs, overlay, r.Status}
		if why {
			by := r.ScreenBy
			if by == "" {
				by = "-"
			}
			row = append(row, by)
		}
		rows = append(rows, row)
	}
	return rows
}

func writeDoctorResults(app *App, format string, results []DoctorResult) error {
	switch format {
	case "json":
		return output.WriteJSON(app.Out, results)
	case "md":
		return output.WriteMarkdownTable(app.Out, doctorHeadersFor(results), doctorRows(results))
	case "table", "":
		return output.WriteTable(app.Out, doctorHeadersFor(results), doctorRows(results))
	default:
		return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("unknown --format %q", format)}
	}
}
