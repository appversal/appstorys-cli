package cli

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/kotlin"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/patch"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// newIntegratePlacementCmd inserts one inline placement (stories,
// widget, reels or milestone, in the detected platform's own syntax) at
// a location the developer names explicitly. Per the spec, placements
// are product decisions the CLI never guesses at.
func newIntegratePlacementCmd() *cobra.Command {
	var (
		kind     string
		position string
		at       string
		apply    bool
	)

	cmd := &cobra.Command{
		Use:   "placement",
		Short: "Insert an inline placement call at a specific location",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			file, line, err := parseFileLine(at)
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}

			supported, err := detectSupported(app, nil)
			if err != nil {
				return err
			}
			if len(supported) != 1 {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf(
					"%d platforms detected under %s; point --root at the one project you mean", len(supported), app.Root)}
			}
			if _, err := placementSnippet(supported[0].Platform, kind, position); err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}

			data, exists := readTarget(app.Root, file)
			if !exists {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("%s not found", file)}
			}
			insertAt, err := lineStartOffset(data, line)
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}
			plan, err := planPlacement(app, supported[0].Platform, file, line, insertAt, kind, position)
			if err != nil {
				return err
			}
			if plan.Existing != nil {
				fmt.Fprintf(app.Out, "This placement is already in %s:%d; nothing to add. The same one twice in a file shows its campaigns twice: to do that on purpose, add the second by hand.\n", file, plan.Existing.Line)
				return nil
			}
			note := func() {
				if plan.Note != "" {
					fmt.Fprintln(app.Out, "Still needed manually —", plan.Note)
				}
			}

			if !apply {
				for _, s := range plan.Edits {
					original, _ := readTarget(app.Root, s.File)
					fmt.Fprintf(app.Out, "# %s\n", s.Reason)
					fmt.Fprint(app.Out, renderDiff(app, s.File, []patch.Edit{toEdit(s, false)}, original))
					fmt.Fprintln(app.Out)
				}
				fmt.Fprintln(app.Out, "Nothing was written. Re-run with the same flags plus `--apply` to write it (needs a git repo with a clean tree).")
				note()
				return nil
			}

			if err := checkCleanTree(app); err != nil {
				return err
			}
			if err := applySuggestions(app.Root, plan.Edits); err != nil {
				return err
			}
			fmt.Fprintln(app.Out, "Applied.")
			note()
			return nil
		},
	}

	cmd.Flags().StringVar(&kind, "kind", "", "placement kind: widget|stories|reels|milestone (reels/milestone: android only)")
	cmd.Flags().StringVar(&position, "position", "", "widget position (required for widget/milestone)")
	cmd.Flags().StringVar(&at, "at", "", "location to insert before, as file:line")
	cmd.Flags().BoolVar(&apply, "apply", false, "write the change (requires a clean git tree)")
	_ = cmd.MarkFlagRequired("kind")
	_ = cmd.MarkFlagRequired("at")
	return cmd
}

// placementPlan is what adding a placement takes.
type placementPlan struct {
	Existing *extract.CallSite // the same placement, already in the file
	Edits    []suggest.Suggestion
	Note     string // what is left to the developer
}

// planPlacement plans a placement in file and the SDK import it needs. A file
// has a placement once: after the first run its lines have moved, so where the
// same command points then says nothing, and the same position twice in a file
// is what lint reports as duplicate-widget-position.
func planPlacement(app *App, p project.Platform, file string, line, insertAt int, kind, position string) (placementPlan, error) {
	body, err := placementSnippet(p, kind, position)
	if err != nil {
		return placementPlan{}, err
	}
	lang, walk, lr, exts, _, _ := languageFor(p)
	if !slices.Contains(exts, path.Ext(file)) {
		return placementPlan{}, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("%s isn't a %s source file (%s)", file, p, strings.Join(exts, ", "))}
	}
	sm, err := symbols.LoadPlatform(string(p))
	if err != nil {
		return placementPlan{}, err
	}
	data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(file)))
	if err != nil {
		return placementPlan{}, fmt.Errorf("reading %s: %w", file, err)
	}
	pool, err := parse.NewPool(lang, 1)
	if err != nil {
		return placementPlan{}, err
	}
	defer pool.Close()
	tree, err := pool.Parse(context.Background(), data)
	if err != nil {
		return placementPlan{}, fmt.Errorf("parsing %s: %w", file, err)
	}
	defer tree.Close()

	// What the snippet calls: AppStorys.widgets, Widget.
	callee := strings.TrimLeft(body[:strings.IndexAny(body, "( /")], "<")
	if p == project.ReactNative {
		callee = "AppStorys." + map[string]string{"widget": "Widgets", "stories": "Stories"}[kind]
	}
	for _, s := range extract.Match(walk(tree, data), file, data, p, sm, lr, extract.Options{ExtraReceivers: app.Config.Receivers}) {
		if s.Kind == "placement" && s.Via == callee && (position == "" || s.Position == position) {
			return placementPlan{Existing: &s}, nil
		}
	}

	plan := placementPlan{Edits: []suggest.Suggestion{{
		ID:         suggest.StableID("placement", file, fmt.Sprintf("%d:%s:%s", line, kind, position)),
		Kind:       "placement",
		File:       file,
		InsertAt:   insertAt,
		Snippet:    "    " + body + "\n",
		Reason:     fmt.Sprintf("Insert %s placement at %s:%d", kind, file, line),
		Confidence: 1, // developer-directed, not detected
	}}}
	var imp []suggest.Suggestion
	switch p {
	case project.Flutter:
		if imp, err = flutterImportSuggestion(app.Root, tree, data, file); err != nil {
			return placementPlan{}, err
		}
	case project.ReactNative:
		if ins, present := ts.NewModule(tree, data, file).NamedImport(reactNativePackage, "AppStorys"); !present {
			imp = []suggest.Suggestion{{ID: suggest.StableID("placement", file, rnImportAnchor), File: file, InsertAt: ins.At, Snippet: ins.Text, Anchor: rnImportAnchor, Confidence: 0.9}}
		}
	case project.Android:
		if imp, plan.Note, err = androidPlacementImport(app, tree, data, file, callee); err != nil {
			return placementPlan{}, err
		}
	}
	for i := range imp {
		imp[i].Kind = "placement"
		imp[i].Reason = "Import the AppStorys SDK, which the placement needs"
	}
	plan.Edits = append(plan.Edits, imp...)
	return plan, nil
}

// androidPlacementImport imports the SDK's composable name into file, or returns
// the step that leaves it to the developer.
func androidPlacementImport(app *App, tree *sitter.Tree, data []byte, file, name string) ([]suggest.Suggestion, string, error) {
	if importsComposable(tree, data, name) {
		return nil, "", nil
	}
	from, err := androidComposableImport(app, name)
	if err != nil {
		return nil, "", err
	}
	if from == "" {
		return nil, "Android: " + androidImportStep(name, file) + ".", nil
	}
	at, snippet, _ := kotlin.LocateImport(tree, data, from)
	return []suggest.Suggestion{{ID: suggest.StableID("placement", file, "import-"+name), File: file, InsertAt: at, Snippet: snippet, Anchor: "import-" + from, Confidence: 0.9}}, "", nil
}

const androidSDKPackage = "com.appversal.appstorys"

// importsComposable reports whether a file imports the SDK's composable name.
func importsComposable(tree *sitter.Tree, data []byte, name string) bool {
	_, imports := kotlin.Imports(tree, data)
	return slices.ContainsFunc(imports, func(im kotlin.Import) bool {
		return strings.HasPrefix(im.Path+".", androidSDKPackage+".") && (im.Star || im.Alias == "" && strings.HasSuffix(im.Path, "."+name))
	})
}

// androidComposableImport is where the app imports the SDK's composable name
// from, or "" when no file does. The symbol map doesn't have the package the
// composables are in.
func androidComposableImport(app *App, name string) (string, error) {
	files, err := sourceFiles(app, project.Android)
	if err != nil {
		return "", err
	}
	re := regexp.MustCompile(`(?m)^[ \t]*import[ \t]+(` + regexp.QuoteMeta(androidSDKPackage) + `\.(?:\w+\.)*` + name + `)[ \t]*\r?$`)
	for _, rel := range files {
		if path.Ext(rel) != ".kt" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(rel)))
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", rel, err)
		}
		if m := re.FindSubmatch(data); m != nil {
			return string(m[1]), nil
		}
	}
	return "", nil
}

// placementSnippet returns one inline placement in the detected
// platform's own syntax: a Compose call (Android), a JSX element (React
// Native) or a list element with a trailing comma (Flutter, where
// placements sit inside a children: [...] list).
func placementSnippet(platform project.Platform, kind, position string) (string, error) {
	needPosition := func() error {
		if position == "" {
			return fmt.Errorf("--position is required for --kind %s", kind)
		}
		return nil
	}

	switch platform {
	case project.Android:
		switch kind {
		case "widget", "milestone":
			if err := needPosition(); err != nil {
				return "", err
			}
			call := map[string]string{"widget": "Widget", "milestone": "Milestone"}[kind]
			return fmt.Sprintf("%s(position = %q)", call, position), nil
		case "stories":
			return "Stories()", nil
		case "reels":
			return "Reels()", nil
		}
	case project.ReactNative:
		switch kind {
		case "widget":
			if err := needPosition(); err != nil {
				return "", err
			}
			return fmt.Sprintf("<AppStorys.Widgets position=%q />", position), nil
		case "stories":
			return "<AppStorys.Stories />", nil
		}
	case project.Flutter:
		switch kind {
		case "widget":
			if err := needPosition(); err != nil {
				return "", err
			}
			return fmt.Sprintf("AppStorys.widgets(position: %q),", position), nil
		case "stories":
			return "AppStorys.stories(),", nil
		}
	}
	return "", fmt.Errorf("--kind %q isn't available for %s (android: widget, milestone, stories, reels; react-native and flutter: widget, stories)", kind, platform)
}

func parseFileLine(at string) (file string, line int, err error) {
	idx := strings.LastIndex(at, ":")
	if idx < 0 {
		return "", 0, fmt.Errorf("--at must be file:line, got %q", at)
	}
	file = path.Clean(filepath.ToSlash(at[:idx]))
	line, err = strconv.Atoi(at[idx+1:])
	if err != nil || line < 1 {
		return "", 0, fmt.Errorf("--at must be file:line with a positive line number, got %q", at)
	}
	return file, line, nil
}

func lineStartOffset(data []byte, line int) (int, error) {
	if line == 1 {
		return 0, nil
	}
	count := 1
	for i, b := range data {
		if b == '\n' {
			count++
			if count == line {
				return i + 1, nil
			}
		}
	}
	return 0, fmt.Errorf("file has fewer than %d lines", line)
}
