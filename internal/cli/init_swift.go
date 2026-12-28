package cli

import (
	"fmt"
	"slices"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// What the generated call passes until the developer fills it in, as in the
// SDK's documentation. status fails while either is there.
const (
	iosKeyPlaceholder  = "YOUR_API_KEY"
	iosUserPlaceholder = "YOUR_USER_ID"
)

// planInitSwift proposes the AppStorys init call for an iOS app where the SDK
// documents it: in a `.task` on the SwiftUI root view, beside the overlay host
// integrate adds. An app without a root view the CLI can find, such as a UIKit
// one, gets it in the init of its @main App or app delegate.
//
// The SDK holds a screen that is tracked before the call until it is made, so
// the first screen isn't lost to a .task, which runs after its onAppear.
//
// The `import` of the SDK's module is proposed with it when the file has none;
// the SDK package by planInitSwiftDependency. The key and the user's id are
// placeholders in the call: the CLI creates no file for the key, and never edits
// build settings or an Info.plist for it.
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
	entry, ok := swift.AppEntryPoint(appTargetClasses(app, classes))
	if !ok {
		return nil, &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(
			"no @main App or app delegate found to host the init call")}
	}

	key := app.Config.Init.TokenExpr
	if key == "" {
		key = `"` + iosKeyPlaceholder + `"`
	}
	userID := app.Config.Init.UserIDExpr
	if userID == "" {
		userID = `"` + iosUserPlaceholder + `"`
	}
	call := fmt.Sprintf("AppStorys.initialize(apiKey: %s, userID: %s)", key, userID)

	file := entry.File
	tree, data, closeFn, err := parseSwiftFile(app.Root, file)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	// The call names AppStorys, which only resolves with the SDK's module
	// imported: writing the call without it leaves an app that does not compile,
	// even with the package linked.
	imp, err := iosImportSuggestion(tree, data, file)
	if err != nil {
		return nil, err
	}

	if at, found := swift.LocateWindowGroupContent(tree, data); found && slices.Contains(entry.Supertypes, "App") && swift.InType(tree, data, entry.Name, at) {
		unit, modifier := swift.IndentUnit(data), swift.ModifierIndent(data, at)
		return append([]suggest.Suggestion{{
			ID:       suggest.StableID("init", file, "root-task-"+entry.Name),
			Kind:     "init",
			File:     file,
			InsertAt: at,
			Snippet: fmt.Sprintf("\n%[1]s.task {\n%[1]s%[2]sAppStorys.initialize(\n%[1]s%[2]s%[2]sapiKey: %[3]s,\n%[1]s%[2]s%[2]suserID: %[4]s\n%[1]s%[2]s)\n%[1]s}",
				modifier, unit, key, userID),
			Anchor:     entry.Name,
			Reason:     "Add the AppStorys init call to the SwiftUI root view",
			Confidence: 0.8,
			Requires:   []string{iosKeyRequires},
		}}, imp...), nil
	}

	if at, found := swift.LocateClassInitializer(tree, data, entry.Name); found {
		return append([]suggest.Suggestion{{
			ID:         suggest.StableID("init", file, "init-body-"+entry.Name),
			Kind:       "init",
			File:       file,
			InsertAt:   at,
			Snippet:    "\n" + statementIndent(data, at, swift.IndentUnit(data)) + separated(data, at, call),
			Anchor:     entry.Name,
			Reason:     fmt.Sprintf("Add the AppStorys init call to %s's init", entry.Name),
			Confidence: 0.8,
			Requires:   []string{iosKeyRequires},
		}}, imp...), nil
	}

	at, found := swift.LocateClassBody(tree, data, entry.Name)
	if !found {
		return nil, fmt.Errorf("could not re-locate %s in %s", entry.Name, file)
	}
	unit := swift.IndentUnit(data)
	member := swift.LineIndent(data, at) + unit
	head, super := "init() {", ""
	if !slices.Contains(entry.Supertypes, "App") {
		// An app delegate is a class derived from NSObject, which has an init().
		head, super = "override init() {", member+unit+"super.init()\n"
	}
	snippet := fmt.Sprintf("\n%s%s\n%s%[1]s%[4]s%[5]s\n%[1]s}\n", member, head, super, unit, call)
	return append([]suggest.Suggestion{{
		ID:         suggest.StableID("init", file, "new-init-"+entry.Name),
		Kind:       "init",
		File:       file,
		InsertAt:   at,
		Snippet:    snippet,
		Anchor:     entry.Name,
		Reason:     fmt.Sprintf("%s has no init; adding one to place the AppStorys init call", entry.Name),
		Confidence: 0.7,
		Requires:   []string{iosKeyRequires},
	}}, imp...), nil
}

// iosImportSuggestion proposes `import <the SDK module>` for the file that gets
// the init call, or nothing when the file already imports it. The module name is
// the symbol map's, the same one the skill tells an agent to import.
func iosImportSuggestion(tree *sitter.Tree, data []byte, file string) ([]suggest.Suggestion, error) {
	m, err := symbols.LoadPlatform("ios")
	if err != nil {
		return nil, err
	}
	if m.Import == "" {
		return nil, nil
	}
	at, snippet, present := swift.LocateImport(tree, data, m.Import)
	if present {
		return nil, nil
	}
	return []suggest.Suggestion{{
		ID:         suggest.StableID("init", file, "import-"+m.Import),
		Kind:       "init",
		File:       file,
		InsertAt:   at,
		Snippet:    snippet,
		Anchor:     "import-" + m.Import,
		Reason:     fmt.Sprintf("Import %s, which the init call needs", m.Import),
		Confidence: 0.9,
		Requires:   []string{iosKeyRequires},
	}}, nil
}

// iosKeyStep and iosUserIDStep are what is left to do about the placeholders of
// the call in a file.
const (
	iosKeyStep    = "replace " + iosKeyPlaceholder + " in %s with your AppStorys API key, or with an expression that reads it if it has to stay out of the source"
	iosUserIDStep = "replace " + iosUserPlaceholder + " in %s with the signed-in user's id, or one the app makes once and saves: an id that is new on every launch counts as a new user each time (or set init.user_id_expr)"
)

// iosTokenExprStep is the key step when the generated call reads the key with
// init.token_expr: the app has its own wiring.
const iosTokenExprStep = "make sure what init.token_expr reads holds the AppStorys API key in every build configuration — the CLI never chooses, reads or stores it"

// iosManualSteps is the key step for a call that reads the AppStorysAPIToken
// Info.plist key, which init wrote up to version 1.0.1, without the wiring that
// went with it.
const iosManualSteps = "map an .xcconfig build setting (or the AppStorysAPIToken Info.plist key directly) to the key the generated call reads — the CLI never chooses, reads or stores it, and never edits Info.plist"

// iosKeyRequires is what every iOS init suggestion still needs from the
// developer: the key's value, which the CLI never chooses, reads or stores.
const iosKeyRequires = "the AppStorys API key, where the init report says"

// iosPasteKeyStep is what is left in an app whose key init wired through
// AppStorys.xcconfig, up to version 1.0.1: the key itself.
const iosPasteKeyStep = "paste your AppStorys API key into %s (`%s = <key>`) — the CLI wired the build settings that carry it to the init call, but it never chooses, reads or stores the key"

// iosSPMManualSteps is for a project with no Xcode project file: the package
// wiring writes project.pbxproj, so a bare Package.swift manifest keeps the step
// by hand.
const iosSPMManualSteps = "add the AppStorys_iOS package to Package.swift (`.package(url: \"%s\", from: \"%s\")` plus the product in the target's dependencies) — this CLI only writes project.pbxproj"

// iosXcodeManualSteps is for an Xcode project the CLI cannot wire. The init call
// it writes would not compile without the package, so the step has to be printed,
// saying what stopped the CLI.
const iosXcodeManualSteps = "add the AppStorys_iOS package in Xcode (File > Add Packages > %s, set to Embed & Sign) — %s"

// iosOtherTargetsSteps is for a project with more than one application target.
// The CLI links the package into one; a target it did not link will not build if
// it compiles the file holding the init call.
const iosOtherTargetsSteps = "%d application target(s) were not linked — link the AppStorys_iOS package there too if they compile the file with the init call"
