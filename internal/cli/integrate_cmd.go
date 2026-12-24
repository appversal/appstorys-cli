package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/output"
	"github.com/appversal/appstorys-cli/internal/patch"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

func newIntegrateCmd() *cobra.Command {
	var (
		only          string
		minConfidence float64
		suggestionID  string
		showDiff      bool
		apply         bool
		build         bool
		format        string
	)

	cmd := &cobra.Command{
		Use:   "integrate",
		Short: "Suggest and apply overlay-host and screen-tracking call sites",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			supported, err := detectSupported(app, nil)
			if err != nil {
				return err
			}

			var suggestions []suggest.Suggestion
			ios := false
			for _, info := range supported {
				if info.Platform == project.IOS {
					ios = true
				}
				sites, err := scanPlatform(app, info)
				if err != nil {
					return err
				}
				s, err := integratePlatform(app, info, sites)
				if err != nil {
					return err
				}
				suggestions = append(suggestions, s...)
			}

			suggestions, err = filterSuggestions(suggestions, only, minConfidence, suggestionID)
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}

			// JSON consumers always get JSON, including for "nothing to do";
			// the human sentence is only for the other formats.
			if format == "json" {
				return output.WriteJSON(app.Out, suggestions)
			}
			if len(suggestions) == 0 {
				fmt.Fprintln(app.Out, "No integration gaps found (or none matched the given filters).")
				return nil
			}

			switch {
			case apply:
				clean, err := patch.GitClean(app.Root)
				if err != nil {
					return &CLIError{Code: ExitRefused, Err: fmt.Errorf("checking git status: %w", err)}
				}
				if !clean {
					return &CLIError{Code: ExitRefused, Err: fmt.Errorf("git working tree is not clean; commit or stash before --apply")}
				}
				if err := applySuggestions(app.Root, suggestions); err != nil {
					return err
				}
				fmt.Fprintf(app.Out, "Applied %d change(s). Screen names are campaign-targeting keys: confirm each one matches what the dashboard expects.\n", len(suggestions))
				if ios {
					return finishApply(app, "integrate", suggestions, nil, "", build)
				}
				return nil
			case showDiff:
				seenID := map[string]bool{}
				for _, s := range suggestions {
					if seenID[s.ID] {
						continue
					}
					seenID[s.ID] = true
					fmt.Fprintf(app.Out, "# [%s] %s\n", s.ID, s.Reason)
					original, exists := readTarget(app.Root, s.File)
					// Suggestions sharing an ID are halves of one edit (a
					// wrap's open and close): shown together, since each
					// alone is a line that does not parse.
					var edits []patch.Edit
					for _, o := range suggestions {
						if o.ID != s.ID {
							continue
						}
						if o.File != s.File || !exists {
							fmt.Fprint(app.Out, patch.Render(toEdit(o, !exists), original))
							fmt.Fprintln(app.Out)
							continue
						}
						edits = append(edits, toEdit(o, false))
					}
					if len(edits) > 0 {
						fmt.Fprint(app.Out, patch.RenderMany(s.File, edits, original))
						fmt.Fprintln(app.Out)
					}
				}
				fmt.Fprintln(app.Out, "Nothing was written. Run `appstorys-cli integrate --apply` to write these (needs a git repo with a clean tree).")
				return nil
			default:
				return writeSuggestionReport(app, suggestions)
			}
		},
	}

	cmd.Flags().StringVar(&only, "only", "", "restrict to overlay|screen")
	cmd.Flags().Float64Var(&minConfidence, "min-confidence", 0, "drop suggestions below this confidence (0..1)")
	cmd.Flags().StringVar(&suggestionID, "suggestion", "", "act on exactly one suggestion by ID")
	cmd.Flags().BoolVar(&showDiff, "diff", false, "show a unified diff for each suggestion")
	cmd.Flags().BoolVar(&apply, "apply", false, "write the changes (requires a clean git tree)")
	cmd.Flags().BoolVar(&build, "build", false, "with --apply on iOS: compile the app for the iOS Simulator afterwards and report the result (needs macOS with Xcode; xcodebuild may download the project's Swift packages)")
	cmd.Flags().StringVar(&format, "format", "table", "output format: table|json")

	cmd.AddCommand(newIntegratePlacementCmd())
	return cmd
}

// withWrapperSetup adds, to a selection holding a React Native screen wrap, the
// SDK import its file is missing, and to one holding a Flutter route wrap, what
// that needs to compile: creating AppStorysScreen and importing it into the
// wrapped route's file, when those are still pending.
func withWrapperSetup(all, selected []suggest.Suggestion) []suggest.Suggestion {
	files := map[string]bool{}
	for _, s := range selected {
		if strings.HasPrefix(s.Anchor, wrapAnchorPrefix) {
			files[s.File] = true
		}
	}
	rnFiles := map[string]bool{}
	for _, s := range selected {
		if s.Kind == "screen" && rnSourceExt.MatchString(s.File) {
			rnFiles[s.File] = true
		}
	}
	if len(files) == 0 && len(rnFiles) == 0 {
		return selected
	}
	picked := map[string]bool{}
	for _, s := range selected {
		picked[s.ID] = true
	}
	out := selected
	for _, s := range all {
		if picked[s.ID] {
			continue
		}
		wrapperFile := s.Anchor == flutterWrapperAnchor
		wrapperImport := files[s.File] && strings.HasPrefix(s.Anchor, "import-") && strings.HasSuffix(s.Anchor, "/"+strings.TrimPrefix(flutterWrapperFile, "lib/"))
		if len(files) == 0 {
			wrapperFile = false
		}
		if wrapperFile || wrapperImport || (rnFiles[s.File] && s.Anchor == rnImportAnchor) {
			out = append(out, s)
		}
	}
	return out
}

// filterSuggestions applies --only/--min-confidence/--suggestion.
// --suggestion returns every suggestion sharing that ID, not just the
// first: a paired edit (e.g. integrate's <AppStorys.Screen> open/close
// tags) shares one ID on purpose, since applying just one half would
// leave broken JSX.
// integratePlatform plans integrate's suggestions for one detected
// platform over its already-scanned call sites. It's shared by
// `integrate` and `status`.
func integratePlatform(app *App, info project.ProjectInfo, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	switch info.Platform {
	case project.Android:
		return planIntegrateAndroid(app, sites)
	case project.ReactNative:
		return planIntegrateReactNative(app, sites)
	case project.Flutter:
		return planIntegrateFlutter(app, sites)
	case project.IOS:
		return planIntegrateSwift(app, sites)
	default:
		return nil, &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(
			"integrate doesn't support %s yet (only android, react-native and flutter are implemented so far)", info.Platform)}
	}
}

func filterSuggestions(suggestions []suggest.Suggestion, only string, minConfidence float64, id string) ([]suggest.Suggestion, error) {
	if id != "" {
		var matched []suggest.Suggestion
		for _, s := range suggestions {
			if s.ID == id {
				matched = append(matched, s)
			}
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("no suggestion with ID %q (it may be stale; re-run without --suggestion to list current ones)", id)
		}
		return withWrapperSetup(suggestions, matched), nil
	}

	var kind string
	switch only {
	case "":
		// no kind filter
	case "overlay":
		kind = "overlay-host"
	case "screen":
		kind = "screen"
	default:
		return nil, fmt.Errorf("--only must be overlay or screen, got %q", only)
	}

	out := suggestions[:0:0]
	for _, s := range suggestions {
		if kind != "" && s.Kind != kind {
			continue
		}
		if s.Confidence < minConfidence {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

var suggestionHeaders = []string{"id", "kind", "file", "confidence", "reason"}

func writeSuggestionReport(app *App, suggestions []suggest.Suggestion) error {
	seenID := map[string]bool{}
	rows := make([][]string, 0, len(suggestions))
	for _, s := range suggestions {
		if seenID[s.ID] {
			continue // paired edit (e.g. an open/close JSX tag pair): one row per logical suggestion
		}
		seenID[s.ID] = true
		rows = append(rows, []string{s.ID, s.Kind, s.File, fmt.Sprintf("%.2f", s.Confidence), s.Reason})
	}
	if err := output.WriteTable(app.Out, suggestionHeaders, rows); err != nil {
		return err
	}
	fmt.Fprintln(app.Out, "\nRun with --diff to see the change, or --suggestion <id> --apply to apply just one.")
	return nil
}
