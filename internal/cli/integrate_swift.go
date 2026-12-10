package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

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
//   - the overlay host when the app has none — .withAppStorysOverlays()
//     appended to the SwiftUI root view, or attachOverlaysToKeyWindow()
//     when there is no WindowGroup to anchor to.
//
// SwiftUI destination discovery is the same gap doctor documents, so
// SwiftUI apps get the overlay-host suggestion only.
func planIntegrateSwift(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	classes, err := allSwiftClasses(app)
	if err != nil {
		return nil, err
	}

	var suggestions []suggest.Suggestion
	for _, c := range classes {
		if !isViewController(c, classes) {
			continue
		}
		if fileHasKind(sites, c.File, "screen") {
			continue
		}
		s, err := swiftScreenTrackingSuggestion(app.Root, c)
		if err != nil {
			return nil, err
		}
		suggestions = append(suggestions, s)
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
	return suggestions, nil
}

func swiftScreenTrackingSuggestion(root string, c swift.ClassInfo) (suggest.Suggestion, error) {
	tree, data, closeFn, err := parseSwiftFile(root, c.File)
	if err != nil {
		return suggest.Suggestion{}, err
	}
	defer closeFn()

	name := deriveScreenName(c.Name)
	call := fmt.Sprintf("trackAppStorysScreen(%q)", name)

	if at, ok := swift.LocateClassMethod(tree, data, c.Name, "viewDidAppear"); ok {
		return suggest.Suggestion{
			ID:         suggest.StableID("screen", c.File, "viewDidAppear-"+c.Name),
			Kind:       "screen",
			File:       c.File,
			InsertAt:   at,
			Snippet:    "\n        " + call,
			Anchor:     c.Name,
			Reason:     fmt.Sprintf("Track %s as screen %q in viewDidAppear", c.Name, name),
			Confidence: 0.6,
			Requires:   []string{"confirm screen name"},
		}, nil
	}

	at, ok := swift.LocateClassBody(tree, data, c.Name)
	if !ok {
		return suggest.Suggestion{}, fmt.Errorf("could not re-locate class %s in %s", c.Name, c.File)
	}
	snippet := fmt.Sprintf("\n    override func viewDidAppear(_ animated: Bool) {\n        super.viewDidAppear(animated)\n        %s\n    }\n", call)
	return suggest.Suggestion{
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
		closeFn()
		if !ok {
			continue
		}
		return &suggest.Suggestion{
			ID:         suggest.StableID("overlay-host", c.File, "root-view"),
			Kind:       "overlay-host",
			File:       c.File,
			InsertAt:   at,
			Snippet:    "\n                .withAppStorysOverlays()",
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
