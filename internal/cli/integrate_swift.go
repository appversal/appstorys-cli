package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// planIntegrateSwift proposes the iOS edits from the spec's F6 table:
//
//   - screen tracking for every UIViewController subclass that isn't a
//     container controller and has none — trackAppStorysScreen
//     in viewDidAppear (creating one if missing, the same way the Android
//     and Flutter planners create a missing hook);
//
//   - the overlay host when the app has none — .withAppStorysOverlays()
//     appended to the SwiftUI root view, or attachOverlaysToKeyWindow()
//     after the window becomes key in a UIKit app (see swiftOverlayPlan).
//
//   - screen tracking for every SwiftUI screen (see swiftScreens), with
//     .trackAppStorysScreen appended to the view its body returns, or, when
//     there is no one view or it's in a local package, where it is shown.
//
// Every file it writes a call into also gets `import AppStorys_iOS` when it
// does not import the SDK: the calls do not compile without it. Only files an
// application target compiles are considered (allSwiftClasses reads the
// project's target membership): an extension or a local Swift package cannot
// see the SDK.
func planIntegrateSwift(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	screens, _, err := swiftScreens(app, sites)
	if err != nil {
		return nil, err
	}

	var suggestions []suggest.Suggestion
	for _, sc := range screens {
		s, err := swiftTrackingSuggestions(app.Root, sc)
		if err != nil {
			return nil, err
		}
		for i := range s {
			s[i].Reason += " (a screen because " + sc.By + ")"
			for _, name := range sc.Similar {
				s[i].Reason += fmt.Sprintf("; similar to %q", name)
			}
		}
		suggestions = append(suggestions, s...)
	}

	classes, err := allSwiftClasses(app)
	if err != nil {
		return nil, err
	}
	if !anyKind(sites, "overlay-host") {
		s, _, err := swiftOverlayPlan(app, classes)
		if err != nil {
			return nil, err
		}
		if s != nil {
			suggestions = append(suggestions, *s)
		}
	}

	// One import per file that gets a call, in file order so the plan is the
	// same on every run.
	seen := map[string]bool{}
	var files []string
	for _, s := range suggestions {
		if !seen[s.File] {
			seen[s.File] = true
			files = append(files, s.File)
		}
	}
	for _, file := range files {
		tree, data, closeFn, err := parseSwiftFile(app.Root, file)
		if err != nil {
			return nil, err
		}
		imp, err := iosImportSuggestion(tree, data, file)
		closeFn()
		if err != nil {
			return nil, err
		}
		for i := range imp {
			imp[i].Kind = suggestionKindIn(suggestions, file)
			imp[i].Reason = "Import AppStorys_iOS, which the call added to this file needs"
		}
		suggestions = append(suggestions, imp...)
	}
	return suggestions, nil
}

// suggestionKindIn returns the kind of the first suggestion for file, so the
// import that goes with a call is listed, filtered and applied with it.
func suggestionKindIn(suggestions []suggest.Suggestion, file string) string {
	for _, s := range suggestions {
		if s.File == file {
			return s.Kind
		}
	}
	return "screen"
}

// uikitScreenName proposes a screen name for a view controller, whose type is
// also called just ...Controller (QRScannerController -> QR Scanner).
func uikitScreenName(typeName string) string {
	if name := strings.TrimSuffix(typeName, "Controller"); name != "" && !strings.HasSuffix(typeName, "ViewController") {
		typeName = name
	}
	return deriveScreenName(typeName)
}

// swiftUIScreenName proposes a screen name for a SwiftUI view: its type name
// without a View or Tab suffix (AboutView -> About, SettingsTab -> Settings).
func swiftUIScreenName(typeName string) string {
	for _, suf := range []string{"View", "Tab"} {
		if strings.HasSuffix(typeName, suf) && len(typeName) > len(suf) {
			typeName = strings.TrimSuffix(typeName, suf)
			break
		}
	}
	return deriveScreenName(typeName)
}

func swiftScreenTrackingSuggestion(root string, s swiftScreen) (*suggest.Suggestion, error) {
	c, name := s.Class, s.Name
	tree, data, closeFn, err := parseSwiftFile(root, c.File)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	call := fmt.Sprintf("trackAppStorysScreen(%q)", name)

	unit := swift.IndentUnit(data)
	if at, ok := swift.LocateClassMethod(tree, data, c.Name, "viewDidAppear"); ok {
		return &suggest.Suggestion{
			ID:         suggest.StableID("screen", c.File, "viewDidAppear-"+c.Name),
			Kind:       "screen",
			File:       c.File,
			InsertAt:   at,
			Snippet:    "\n" + statementIndent(data, at, unit) + separated(data, at, call),
			Anchor:     c.Name,
			Reason:     fmt.Sprintf("Track %s as screen %q in viewDidAppear", c.Name, name),
			Confidence: 0.6,
			Requires:   []string{"confirm screen name"},
		}, nil
	}

	at, ok := swift.LocateClassBody(tree, data, c.Name)
	if !ok {
		return nil, fmt.Errorf("could not re-locate class %s in %s", c.Name, c.File)
	}
	member := swift.LineIndent(data, at) + unit
	snippet := fmt.Sprintf("\n%soverride func viewDidAppear(_ animated: Bool) {\n%[1]s%[2]ssuper.viewDidAppear(animated)\n%[1]s%[2]s%[3]s\n%[1]s}\n", member, unit, call)
	return &suggest.Suggestion{
		ID:         suggest.StableID("screen", c.File, "new-viewDidAppear-"+c.Name),
		Kind:       "screen",
		File:       c.File,
		InsertAt:   at,
		Snippet:    snippet,
		Anchor:     c.Name,
		Reason:     fmt.Sprintf("%s has no viewDidAppear; adding one to track screen %q", c.Name, name),
		Confidence: 0.55,
		Requires:   []string{"confirm screen name"},
	}, nil
}

// uikitOverlayAnchor marks the overlay host that goes on a UIKit window.
const uikitOverlayAnchor = "key-window"

// swiftOverlayPlan is the edit that adds the app's one overlay host, or the step
// left to the developer when there is no place that is sure to be right.
func swiftOverlayPlan(app *App, classes []swift.ClassInfo) (*suggest.Suggestion, string, error) {
	// Prefer the SwiftUI root view: the spec wants exactly one
	// .withAppStorysOverlays() there. The App can be spread over extensions.
	step := ""
	for _, c := range appTargetClasses(app, classes) {
		if !supertypesOf(classes, c.Name)["App"] {
			continue
		}
		tree, data, closeFn, err := parseSwiftFile(app.Root, c.File)
		if err != nil {
			return nil, "", err
		}
		at, ok := swift.LocateWindowGroupContent(tree, data)
		closeFn()
		if !ok {
			if step == "" {
				step = fmt.Sprintf("campaigns need an overlay host: add .withAppStorysOverlays() once, to the root view that %s (%s:%d) shows", c.Name, c.File, c.Line)
			}
			continue
		}
		return &suggest.Suggestion{
			ID:         suggest.StableID("overlay-host", c.File, "root-view"),
			Kind:       "overlay-host",
			File:       c.File,
			InsertAt:   at,
			Snippet:    "\n" + swift.ModifierIndent(data, at) + ".withAppStorysOverlays()",
			Anchor:     c.Name,
			Reason:     "Add the overlay host to the SwiftUI root view",
			Confidence: 0.6,
		}, "", nil
	}
	if step != "" {
		return nil, step, nil
	}
	return uikitOverlayPlan(app, classes)
}

// uikitOverlayPlan is swiftOverlayPlan for a UIKit app: the host goes on the key
// window, right after the one makeKeyAndVisible() call of the app's launch.
func uikitOverlayPlan(app *App, classes []swift.ClassInfo) (*suggest.Suggestion, string, error) {
	files, err := sourceFiles(app, project.IOS)
	if err != nil {
		return nil, "", err
	}
	elsewhere := project.IOSOtherPlatforms(app.Root)
	type place struct {
		swift.KeyWindow
		file   string
		indent string
	}
	var launch, other []place
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(file)))
		if err != nil {
			return nil, "", fmt.Errorf("reading %s: %w", file, err)
		}
		if elsewhere(file) || !strings.Contains(string(data), "makeKeyAndVisible") {
			continue
		}
		tree, data, closeFn, err := parseSwiftFile(app.Root, file)
		if err != nil {
			return nil, "", err
		}
		for _, w := range swift.KeyWindows(tree, data) {
			p := place{w, file, swift.LineIndent(data, w.End)}
			if w.Launch {
				launch = append(launch, p)
			} else {
				other = append(other, p)
			}
		}
		closeFn()
	}
	if len(launch) == 1 && launch[0].Safe {
		p := launch[0]
		return &suggest.Suggestion{
			ID:         suggest.StableID("overlay-host", p.file, uikitOverlayAnchor),
			Kind:       "overlay-host",
			File:       p.file,
			InsertAt:   p.End,
			Snippet:    "\n" + p.indent + "AppStorys.attachOverlaysToKeyWindow()",
			Anchor:     uikitOverlayAnchor,
			Reason:     fmt.Sprintf("Add the overlay host to the app's window, after it becomes key (line %d)", p.Line),
			Confidence: 0.6,
		}, "", nil
	}

	const step = "campaigns need an overlay host: call AppStorys.attachOverlaysToKeyWindow() once, after the app's window becomes key"
	if len(launch) == 0 {
		launch = other
	}
	var at []string
	for _, p := range launch {
		at = append(at, fmt.Sprintf("%s:%d", p.file, p.Line))
	}
	if len(at) > 0 {
		more := ""
		if n := len(at) - 3; n > 0 {
			at, more = at[:3], fmt.Sprintf(" and %d more", n)
		}
		return nil, step + ". makeKeyAndVisible() is called at " + strings.Join(at, ", ") + more + ", and the CLI can't tell which is safe to follow", nil
	}
	for _, c := range classes {
		if slices.Contains(c.Supertypes, "UIWindowSceneDelegate") && !elsewhere(c.File) {
			return nil, step + ". A storyboard makes the window key after scene(_:willConnectTo:options:) returns, so the CLI has no call to follow in " + c.File, nil
		}
	}
	return nil, step, nil
}

// iosOverlayStep is the overlay host step left to the developer, "" when the app
// has a host or integrate adds it.
func iosOverlayStep(app *App, sites []extract.CallSite) (string, error) {
	if anyKind(sites, "overlay-host") {
		return "", nil
	}
	classes, err := allSwiftClasses(app)
	if err != nil {
		return "", err
	}
	_, step, err := swiftOverlayPlan(app, classes)
	return step, err
}

func anyKind(sites []extract.CallSite, kind string) bool {
	for _, s := range sites {
		if s.Kind == kind {
			return true
		}
	}
	return false
}

func parseSwiftFile(root, rel string) (*sitter.Tree, []byte, func(), error) {
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading %s: %w", rel, err)
	}
	pool, err := parse.NewPool(swift.Language(), 0)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("starting parser pool: %w", err)
	}
	tree, err := pool.Parse(context.Background(), data)
	if err != nil {
		pool.Close()
		return nil, nil, nil, fmt.Errorf("parsing %s: %w", rel, err)
	}
	return tree, data, func() { tree.Close(); pool.Close() }, nil
}

// statementIndent is the indentation of a statement inserted at offset, which
// is either just after a function's opening brace (one step deeper than the
// line holding it) or just after an existing first statement (the same as it).
func statementIndent(data []byte, at int, unit string) string {
	indent := swift.LineIndent(data, at)
	if at > 0 && strings.HasSuffix(strings.TrimRight(string(data[:at]), " \t"), "{") {
		return indent + unit
	}
	return indent
}
