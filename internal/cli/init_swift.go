package cli

import (
	"fmt"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// planInitSwift proposes the AppStorys init call for an iOS app, per the
// spec's placement: the @main App's init (SwiftUI) or the app delegate's
// application(_:didFinishLaunchingWithOptions:).
//
// Only the init call is proposed. Dependency wiring (the AppStorys_iOS SPM
// package) and token storage (an .xcconfig build setting feeding the
// Info.plist key) are printed as manual steps — project.pbxproj and
// Info.plist are never edited by the patch layer.
func planInitSwift(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	for _, s := range sites {
		if s.Kind == "init" {
			return nil, nil // won't move an existing (possibly misplaced) call
		}
	}

	classes, err := allSwiftClasses(app)
	if err != nil {
		return nil, err
	}
	entry, ok := swift.AppEntryPoint(classes)
	if !ok {
		return nil, &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(
			"no @main App or app delegate found to host the init call")}
	}

	tokenExpr := app.Config.Init.TokenExpr
	if tokenExpr == "" {
		tokenExpr = `(Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String) ?? ""`
	}

	file := entry.File
	tree, data, closeFn, err := parseSwiftFile(app.Root, file)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	if at, found := swift.LocateClassInitializer(tree, data, entry.Name); found {
		return []suggest.Suggestion{{
			ID:         suggest.StableID("init", file, "init-body-"+entry.Name),
			Kind:       "init",
			File:       file,
			InsertAt:   at,
			Snippet:    fmt.Sprintf("\n        AppStorys.initialize(apiKey: %s, userID: \"\")", tokenExpr),
			Anchor:     entry.Name,
			Reason:     fmt.Sprintf("Add the AppStorys init call to %s's init", entry.Name),
			Confidence: 0.8,
			Requires:   []string{iosManualSteps},
		}}, nil
	}

	at, found := swift.LocateClassBody(tree, data, entry.Name)
	if !found {
		return nil, fmt.Errorf("could not re-locate %s in %s", entry.Name, file)
	}
	snippet := fmt.Sprintf("\n    init() {\n        AppStorys.initialize(apiKey: %s, userID: \"\")\n    }\n", tokenExpr)
	return []suggest.Suggestion{{
		ID:         suggest.StableID("init", file, "new-init-"+entry.Name),
		Kind:       "init",
		File:       file,
		InsertAt:   at,
		Snippet:    snippet,
		Anchor:     entry.Name,
		Reason:     fmt.Sprintf("%s has no init; adding one to place the AppStorys init call", entry.Name),
		Confidence: 0.7,
		Requires:   []string{iosManualSteps},
	}}, nil
}

// iosManualSteps is what the developer has to do by hand: the package, and the
// API key. The SDK takes the key as an argument (it reads no Info.plist key of
// its own), so the generated call reads a build-time value — the same shape
// the other platforms use — and the developer supplies it there.
const iosManualSteps = "add the AppStorys_iOS package in Xcode (File > Add Packages > https://github.com/appversal/Appstorys_iOS, set to Embed & Sign) and map an .xcconfig build setting to the AppStorysAPIToken Info.plist key the generated call reads; project.pbxproj and Info.plist are never edited"
