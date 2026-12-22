package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// planIntegrateSwift proposes the iOS edits from the spec's F6 table:
//
//   - screen tracking for every UIViewController subclass that isn't a
//     container controller and has none in its file — trackAppStorysScreen
//     in viewDidAppear (creating one if missing, the same way the Android
//     and Flutter planners create a missing hook);
//
//   - the overlay host when the app has none — .withAppStorysOverlays()
//     appended to the SwiftUI root view, or attachOverlaysToKeyWindow()
//     when there is no WindowGroup to anchor to.
//
//   - screen tracking for every SwiftUI screen — a View whose body holds a
//     navigation container or sets its own .navigationTitle — with
//     .trackAppStorysScreen appended to the view its body returns.
//
// Every file it writes a call into also gets `import AppStorys_iOS` when it
// does not import the SDK: the calls do not compile without it. Only files an
// application target compiles are considered (allSwiftClasses reads the
// project's target membership): an extension or a local Swift package cannot
// see the SDK.
func planIntegrateSwift(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	classes, err := allSwiftClasses(app)
	if err != nil {
		return nil, err
	}

	var suggestions []suggest.Suggestion
	for _, c := range classes {
		uikit := isViewController(c, classes)
		if !uikit && !c.SwiftUIScreen {
			continue
		}
		if fileHasKind(sites, c.File, "screen") {
			continue
		}
		var s *suggest.Suggestion
		if uikit {
			s, err = swiftScreenTrackingSuggestion(app.Root, c)
		} else {
			s, err = swiftUIScreenTrackingSuggestion(app.Root, c)
		}
		if err != nil {
			return nil, err
		}
		if s != nil {
			suggestions = append(suggestions, *s)
		}
	}

	if !anyKind(sites, "overlay-host") {
		s, err := swiftOverlaySuggestion(app.Root, classes)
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

// swiftUIScreenTrackingSuggestion appends .trackAppStorysScreen to the view a
// SwiftUI screen's body returns. It proposes nothing when the body is not one
// expression; doctor still reports the screen as untracked, with no safe edit.
func swiftUIScreenTrackingSuggestion(root string, c swift.ClassInfo) (*suggest.Suggestion, error) {
	tree, data, closeFn, err := parseSwiftFile(root, c.File)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	at, ok := swift.LocateViewBodyEnd(tree, data, c.Name)
	if !ok {
		return nil, nil
	}
	name := swiftUIScreenName(c.Name)
	return &suggest.Suggestion{
		ID:         suggest.StableID("screen", c.File, "swiftui-body-"+c.Name),
		Kind:       "screen",
		File:       c.File,
		InsertAt:   at,
		Snippet:    fmt.Sprintf("\n%s.trackAppStorysScreen(%q)", swift.ModifierIndent(data, at), name),
		Anchor:     c.Name,
		Reason:     fmt.Sprintf("Track SwiftUI view %s as screen %q", c.Name, name),
		Confidence: 0.55,
		Requires:   []string{"confirm screen name"},
	}, nil
}

func swiftScreenTrackingSuggestion(root string, c swift.ClassInfo) (*suggest.Suggestion, error) {
	tree, data, closeFn, err := parseSwiftFile(root, c.File)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	name := deriveScreenName(c.Name)
	call := fmt.Sprintf("trackAppStorysScreen(%q)", name)

	unit := swift.IndentUnit(data)
	if at, ok := swift.LocateClassMethod(tree, data, c.Name, "viewDidAppear"); ok {
		return &suggest.Suggestion{
			ID:         suggest.StableID("screen", c.File, "viewDidAppear-"+c.Name),
			Kind:       "screen",
			File:       c.File,
			InsertAt:   at,
			Snippet:    "\n" + statementIndent(data, at, unit) + call,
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

func swiftOverlaySuggestion(root string, classes []swift.ClassInfo) (*suggest.Suggestion, error) {
	// Prefer the SwiftUI root view: the spec wants exactly one
	// .withAppStorysOverlays() there.
	for _, c := range classes {
		supers := supertypesOf(classes, c.Name)
		if !supers["App"] {
			continue
		}
		tree, data, closeFn, err := parseSwiftFile(root, c.File)
		if err != nil {
			return nil, err
		}
		at, ok := swift.LocateWindowGroupContent(tree, data)
		if !ok {
			closeFn()
			continue
		}
		defer closeFn()
		return &suggest.Suggestion{
			ID:         suggest.StableID("overlay-host", c.File, "root-view"),
			Kind:       "overlay-host",
			File:       c.File,
			InsertAt:   at,
			Snippet:    "\n" + swift.ModifierIndent(data, at) + ".withAppStorysOverlays()",
			Anchor:     c.Name,
			Reason:     "Add the overlay host to the SwiftUI root view",
			Confidence: 0.6,
		}, nil
	}

	// UIKit: no WindowGroup to anchor to. attachOverlaysToKeyWindow()
	// belongs in the app delegate's launch hook, which we won't create
	// blind — report it as a manual step instead of guessing an anchor.
	return nil, nil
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
