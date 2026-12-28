package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/dart"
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
		after         check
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

			ios := slices.ContainsFunc(supported, func(i project.ProjectInfo) bool { return i.Platform == project.IOS })
			if err := after.usable("integrate", apply, ios); err != nil {
				return err
			}

			suggestions, steps, err := planIntegrate(app, supported, only != "screen" && suggestionID == "")
			if err != nil {
				return err
			}
			printSteps := func() {
				for _, step := range steps {
					fmt.Fprintln(app.Out, "Still needed manually —", step)
				}
			}

			all := suggestions
			fromConfig := !cmd.Flags().Changed("min-confidence") && suggestionID == "" && app.Config.Integrate.MinConfidence != 0
			if fromConfig {
				minConfidence = app.Config.Integrate.MinConfidence
			}
			suggestions, err = filterSuggestions(suggestions, only, minConfidence, suggestionID)
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}
			steps = append(steps, androidImportSteps(suggestions)...)

			// JSON consumers always get JSON, including for "nothing to do";
			// the human sentence is only for the other formats.
			if format == "json" {
				return output.WriteJSON(app.Out, suggestions)
			}
			if fromConfig {
				if unfiltered, _ := filterSuggestions(all, only, 0, ""); len(unfiltered) > len(suggestions) {
					fmt.Fprintf(app.Out, "%d change(s) are below integrate.min_confidence (%v) in .appstorys-cli.yaml and left out; --min-confidence 0 shows them.\n\n", len(unfiltered)-len(suggestions), minConfidence)
				}
			}
			if len(suggestions) == 0 {
				if len(steps) > 0 {
					fmt.Fprintln(app.Out, "Integrate has no edit to make here (or none matched the given filters).")
				} else {
					fmt.Fprintln(app.Out, "No integration gaps found (or none matched the given filters).")
				}
				printSteps()
				return after.withoutChanges(app, apply, ios)
			}

			switch {
			case apply:
				if err := checkCleanTree(app); err != nil {
					return err
				}
				if err := applySuggestions(app.Root, suggestions); err != nil {
					return err
				}
				fmt.Fprintf(app.Out, "Applied %d change(s). Screen names are campaign-targeting keys: confirm each one matches what the dashboard expects.\n", len(suggestions))
				if ios {
					return finishApply(app, "integrate", suggestions, steps, "", after)
				}
				printSteps()
				return nil
			case showDiff:
				writeIntegrateDiff(app, suggestions)
				fmt.Fprintln(app.Out, "Nothing was written. Run `appstorys-cli integrate --apply` to write these (needs a git repo with a clean tree).")
				printSteps()
				return nil
			default:
				if err := writeSuggestionReport(app, suggestions); err != nil {
					return err
				}
				printSteps()
				return nil
			}
		},
	}

	cmd.Flags().StringVar(&only, "only", "", "restrict to overlay|screen")
	cmd.Flags().Float64Var(&minConfidence, "min-confidence", 0, "drop suggestions below this confidence, 0 to 1 (default: integrate.min_confidence in .appstorys-cli.yaml)")
	cmd.Flags().StringVar(&suggestionID, "suggestion", "", "act on exactly one suggestion by ID")
	cmd.Flags().BoolVar(&showDiff, "diff", false, "show a unified diff for each suggestion")
	cmd.Flags().BoolVar(&apply, "apply", false, "write the changes (requires a clean git tree)")
	after.flags(cmd)
	cmd.Flags().StringVar(&format, "format", "table", "output format: table|json")

	cmd.AddCommand(newIntegratePlacementCmd())
	return cmd
}

// flutterObserverStep is what the generated AppStorysScreen needs to re-track a
// screen when a route pushed above it pops back: the SDK's route observer must
// be registered on the navigator(s) that own the screens' routes, which the CLI
// cannot find in every app, so it is left to the developer.
const flutterObserverStep = "register `AppStorys.routeObserver` in your navigator's observers (e.g. `MaterialApp(navigatorObservers: [AppStorys.routeObserver])`, or your router's `observers: [...]`), so the SDK re-checks the screen when a pushed route pops back to it"

// flutterNestedNavigatorStep is appended to the observer step when the app
// builds a nested Navigator, which an observer registered on the root
// navigator never sees: a screen shown by the nested route subscribes to that
// nested route, so it gets no didPopNext on a pop-back to it, and a tab switch
// (the common reason for a nested Navigator) changes no route at all. The
// wrapper can't fix that itself, so the step says what does.
func flutterNestedNavigatorStep(file string) string {
	return "; screens inside a nested `Navigator` (a tab shell — " + file + " builds one) get no `didPopNext` from an observer registered on the root navigator, and a tab switch changes no route — for those, call `AppStorys.trackScreen(name, context)` from the tab's own selection handler"
}

// flutterNestedNavigatorFile returns the app's lib/ file whose code constructs
// a nested `Navigator`, or "" when none does.
//
// What counts is the constructor call — `Navigator(key: navigatorKey,
// onGenerateRoute: ..., pages: ...)`, what a tab shell builds per tab.
// `Navigator.of(...)` and `Navigator.push(...)` look up a navigator through the
// context instead of building one, so a file that only calls those has no
// nested Navigator and no caveat: those calls extract with a second part
// ("of", "push"), while a constructor call has none, which is what the
// len(c.Parts) == 1 check separates on.
func flutterNestedNavigatorFile(app *App) (string, error) {
	files, err := allSourceFiles(app, project.Flutter)
	if err != nil {
		return "", err
	}
	slices.Sort(files)
	for _, rel := range files {
		if !strings.HasPrefix(rel, "lib/") {
			continue
		}
		tree, data, closeFn, err := parseDartFile(app.Root, rel)
		if err != nil {
			return "", err
		}
		nested := slices.ContainsFunc(dart.Extract(tree, data), func(c extract.CallExpr) bool {
			return len(c.Parts) == 1 && c.Parts[0] == "Navigator"
		})
		closeFn()
		if nested {
			return rel, nil
		}
	}
	return "", nil
}

// isFlutterWrapper reports whether s is the AppStorysScreen file integrate
// writes, which is what needs the route observer registered.
func isFlutterWrapper(s suggest.Suggestion) bool { return s.Anchor == flutterWrapperAnchor }

// planIntegrate plans integrate for every platform the project has, and what is
// left to the developer; overlay asks for the overlay host's step. It's shared by
// `integrate` and `setup`.
func planIntegrate(app *App, supported []project.ProjectInfo, overlay bool) ([]suggest.Suggestion, []string, error) {
	var suggestions []suggest.Suggestion
	var steps []string // what is left to the developer
	for _, info := range supported {
		sites, err := scanPlatform(app, info)
		if err != nil {
			return nil, nil, err
		}
		s, err := integratePlatform(app, info, sites)
		if err != nil {
			return nil, nil, err
		}
		suggestions = append(suggestions, s...)
		if info.Platform == project.Flutter && slices.ContainsFunc(s, isFlutterWrapper) {
			step := flutterObserverStep
			nested, err := flutterNestedNavigatorFile(app)
			if err != nil {
				return nil, nil, err
			}
			if nested != "" {
				step += flutterNestedNavigatorStep(nested)
			}
			steps = append(steps, "Flutter: "+step+".")
		}
		if info.Platform == project.IOS && overlay {
			step, err := iosOverlayStep(app, sites)
			if err != nil {
				return nil, nil, err
			}
			if step != "" {
				steps = append(steps, "iOS: "+step+".")
			}
		}
	}
	return suggestions, steps, nil
}

// androidImportSteps are the imports suggestions need that the CLI can't write.
func androidImportSteps(suggestions []suggest.Suggestion) []string {
	var steps []string
	for _, s := range suggestions {
		for _, r := range s.Requires {
			if strings.HasSuffix(s.File, ".kt") && strings.HasPrefix(r, androidImportStepPrefix) {
				steps = append(steps, "Android: "+r+".")
			}
		}
	}
	return steps
}

func writeIntegrateDiff(app *App, suggestions []suggest.Suggestion) {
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
				fmt.Fprint(app.Out, renderDiff(app, o.File, []patch.Edit{toEdit(o, !exists)}, original))
				fmt.Fprintln(app.Out)
				continue
			}
			edits = append(edits, toEdit(o, false))
		}
		if len(edits) > 0 {
			fmt.Fprint(app.Out, renderDiff(app, s.File, edits, original))
			fmt.Fprintln(app.Out)
		}
	}
}

// isSetup reports whether a suggestion only makes others compile: an import, or
// the file that holds Flutter's AppStorysScreen.
func isSetup(s suggest.Suggestion) bool {
	return strings.HasPrefix(s.Anchor, "import-") || s.Anchor == flutterWrapperAnchor
}

// needsSetup reports whether s, a change to the code, needs setup to compile.
func needsSetup(s, setup suggest.Suggestion) bool {
	wrap := strings.HasPrefix(s.Anchor, wrapAnchorPrefix)
	switch {
	case setup.Anchor == flutterWrapperAnchor:
		return wrap
	case s.File != setup.File:
		return false
	case strings.HasSuffix(setup.Anchor, "/"+strings.TrimPrefix(flutterWrapperFile, "lib/")):
		return wrap
	case strings.HasSuffix(s.File, ".kt"):
		return strings.Contains(s.Snippet, setup.Anchor[strings.LastIndexByte(setup.Anchor, '.')+1:])
	case strings.HasSuffix(s.File, ".dart"):
		return strings.Contains(s.Snippet, "AppStorys.")
	}
	return true
}

// withSetup is the part of all that keep picks, with the setup it needs: an
// import is added with the calls that need it and dropped with them, whatever
// keep says of the import itself. One that nothing in all needs is keep's call.
func withSetup(all []suggest.Suggestion, keep func(suggest.Suggestion) bool) []suggest.Suggestion {
	out := all[:0:0]
	for _, s := range all {
		picked := keep(s)
		if isSetup(s) {
			needed := false
			for _, o := range all {
				if !isSetup(o) && needsSetup(o, s) {
					if !needed {
						needed, picked = true, false
					}
					picked = picked || keep(o)
				}
			}
		}
		if picked {
			out = append(out, s)
		}
	}
	return out
}

// integratePlatform plans integrate's suggestions for one detected
// platform over its already-scanned call sites. It's shared by
// `integrate` and `status`.
func integratePlatform(app *App, info project.ProjectInfo, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	plan := map[project.Platform]func(*App, []extract.CallSite) ([]suggest.Suggestion, error){
		project.Android: planIntegrateAndroid, project.ReactNative: planIntegrateReactNative,
		project.Flutter: planIntegrateFlutter, project.IOS: planIntegrateSwift,
	}[info.Platform]
	if plan == nil {
		return nil, &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf("integrate doesn't support %s", info.Platform)}
	}
	all, err := plan(app, sites)
	if err != nil {
		return nil, err
	}
	return withSetup(all, func(s suggest.Suggestion) bool { return selected(app, s.File) }), nil
}

// filterSuggestions applies --only/--min-confidence/--suggestion.
// --suggestion returns every suggestion sharing that ID, not just the
// first: a paired edit (e.g. integrate's <AppStorys.Screen> open/close
// tags) shares one ID on purpose, since applying just one half would
// leave broken JSX.
func filterSuggestions(suggestions []suggest.Suggestion, only string, minConfidence float64, id string) ([]suggest.Suggestion, error) {
	if id != "" {
		byID := func(s suggest.Suggestion) bool { return s.ID == id }
		i := slices.IndexFunc(suggestions, byID)
		if i < 0 {
			return nil, fmt.Errorf("no suggestion with ID %q (it may be stale; re-run without --suggestion to list current ones)", id)
		}
		if isSetup(suggestions[i]) {
			return suggestions[i : i+1 : i+1], nil // asked for on its own
		}
		return withSetup(suggestions, byID), nil
	}

	if minConfidence < 0 || minConfidence > 1 {
		return nil, fmt.Errorf("the minimum confidence is a number from 0 to 1, got %v", minConfidence)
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
	return withSetup(suggestions, func(s suggest.Suggestion) bool {
		return (kind == "" || s.Kind == kind) && s.Confidence >= minConfidence
	}), nil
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
