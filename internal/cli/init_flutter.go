package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// planInitFlutter proposes the AppStorys.initialize(...) call in main(), right
// after WidgetsFlutterBinding.ensureInitialized() when main() calls it (the
// SDK's initialize awaits SharedPreferences, a platform channel, which needs
// the binding) and as main()'s first statement otherwise, plus the SDK import
// when main.dart lacks it. The call is not awaited, per the spec.
//
// The call's shape follows the SDK version the app resolves (pubspec.lock,
// then the pubspec.yaml constraint, then the version the CLI pins): see
// flutterInitCall.
//
// Dependency wiring (appstorys_sdk_3_0 in pubspec.yaml and, before 5.0.4, Android
// core library desugaring for flutter_local_notifications) isn't generated:
// pubspec.yaml and Gradle files are left as documented manual steps.
func planInitFlutter(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	for _, s := range sites {
		if s.Kind == "init" {
			return nil, nil // won't move an existing (possibly misplaced) call, same policy as Android/RN
		}
	}

	inv, err := flutterInventoryFor(app)
	if err != nil {
		return nil, err
	}
	file, key, err := inv.initEntry(app.Config.Init)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(filepath.Join(app.Root, file))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}
	pool, err := parse.NewPool(dart.Language(), 1)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	tree, err := pool.Parse(context.Background(), data)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", file, err)
	}
	defer tree.Close()

	at, indent, found := dart.LocateInitPoint(tree, data, key, initAnchor(app.Config.Init))
	if !found {
		return nil, fmt.Errorf("could not re-locate %s() in %s", key, file)
	}

	call, requires, err := flutterInitCall(app)
	if err != nil {
		return nil, err
	}

	imp, err := flutterImportSuggestion(app.Root, tree, data, file)
	if err != nil {
		return nil, err
	}
	for i := range imp {
		imp[i].Kind = "init"
		imp[i].Reason = "Import the AppStorys SDK, which the init call needs"
	}

	return append(imp, suggest.Suggestion{
		ID:         suggest.StableID("init", file, "main-init-call"),
		Kind:       "init",
		File:       file,
		InsertAt:   at,
		Snippet:    "\n" + indent + call,
		Reason:     fmt.Sprintf("Add the AppStorys init call to %s(), before runApp", key),
		Confidence: 0.85,
		Requires:   requires,
	}), nil
}

const (
	flutterDepsRequires    = "add `appstorys_sdk_3_0: %s` to pubspec.yaml (the exact version: a range can bring one this CLI doesn't know)"
	flutterDesugarRequires = "enable Android core library desugaring (not yet automated)"
)

// flutterInitCall returns the init call for the SDK version the app resolves,
// and the steps the developer still owns for it. The SDK changed the
// signature in 5.0.4 (its pre-releases included):
//
//	5.0.0–5.0.3: initialize(String appId, String accountId, String userId, [onNavigate])
//	5.0.4+:      initialize(String apiKey, [String? userId, onNavigate])
//
// The IDs and the key are read from --dart-define values, never written into
// source. init.token_expr replaces the key expression of the 5.0.4+ call; the
// older call has no key, so it does not apply there.
func flutterInitCall(app *App) (call string, requires []string, err error) {
	version, depends, err := flutterSDKVersion(app.Root)
	if err != nil {
		return "", nil, err
	}
	sm, err := symbols.LoadPlatform("flutter")
	if err != nil {
		return "", nil, err
	}
	ic := app.Config.Init
	or := func(v, def string) string {
		if v != "" {
			return v
		}
		return def
	}
	if apiKeyInit(version) {
		if !depends {
			requires = append(requires, fmt.Sprintf(flutterDepsRequires, sm.SDKVersion))
		}
		if ic.TokenExpr == "" {
			requires = append(requires, "build with --dart-define=APPSTORYS_API_TOKEN=<your key> (the CLI never chooses, reads or stores it)")
		}
		args := or(ic.TokenExpr, "const String.fromEnvironment('APPSTORYS_API_TOKEN')")
		if ic.UserIDExpr != "" {
			args += ", " + ic.UserIDExpr
		} else {
			requires = append(requires, "pass the signed-in user's id as the second argument when it is known at launch (or set init.user_id_expr), and call AppStorys.setUserId(id) after a login; until then the SDK uses an anonymous id")
		}
		return fmt.Sprintf("AppStorys.initialize(%s);", args), requires, nil
	}
	// Only an app that already depends on an older SDK gets here.
	requires = []string{flutterDesugarRequires}
	if ic.AppIDExpr == "" || ic.AccountIDExpr == "" {
		requires = append(requires, "build with --dart-define=APPSTORYS_APP_ID=<app id> and --dart-define=APPSTORYS_ACCOUNT_ID=<account id> from the AppStorys dashboard (or set init.app_id_expr and init.account_id_expr)")
	}
	if ic.UserIDExpr == "" {
		requires = append(requires, "replace '' with the signed-in user's id: the SDK tracks nothing for an empty user, and calling initialize again with a new user id re-initializes it (or set init.user_id_expr)")
	}
	return fmt.Sprintf("AppStorys.initialize(%s, %s, %s);",
		or(ic.AppIDExpr, "const String.fromEnvironment('APPSTORYS_APP_ID')"),
		or(ic.AccountIDExpr, "const String.fromEnvironment('APPSTORYS_ACCOUNT_ID')"),
		or(ic.UserIDExpr, "''")), requires, nil
}

// flutterSDKVersion is the SDK version the app resolves: pubspec.lock first,
// then the pubspec.yaml constraint's lower bound, then the version the CLI
// pins when the app does not depend on the SDK yet. depends reports whether
// the app already depends on it.
func flutterSDKVersion(root string) (version string, depends bool, err error) {
	dep, err := flutterSDKDependency(root)
	if err != nil {
		return "", false, err
	}
	if dep.Found && dep.Version != "" {
		return dep.Version, true, nil
	}
	m, err := symbols.LoadPlatform("flutter")
	if err != nil {
		return "", false, err
	}
	return m.SDKVersion, dep.Found, nil
}

// apiKeyInit reports whether version (a resolved version or a
// constraint such as ^5.0.4-dev.3 or '>=5.0.4 <6.0.0') is 5.0.4 or later,
// pre-releases of 5.0.4 included. A version it cannot read counts as older.
func apiKeyInit(version string) bool { return atLeast(version, [3]int{5, 0, 4}) }

func atLeast(version string, want [3]int) bool {
	m := regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`).FindStringSubmatch(version)
	if m == nil {
		return false
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	for i := range v {
		if v[i] != want[i] {
			return v[i] > want[i]
		}
	}
	return true
}

// flutterImportSuggestion imports the SDK into file when it is not imported
// there yet, or into its library when it is a part file, which can't have
// imports. Callers set Kind and Reason to match the call that needs it.
func flutterImportSuggestion(root string, tree *sitter.Tree, data []byte, file string) ([]suggest.Suggestion, error) {
	m, err := symbols.LoadPlatform("flutter")
	if err != nil {
		return nil, err
	}
	uri := strings.TrimPrefix(m.Import, "import ")
	if uri == "" {
		return nil, nil
	}
	if dart.PartOf(tree) {
		lib, err := dartLibraryOf(root, file)
		if err != nil || lib == "" {
			return nil, err
		}
		t, d, closeFn, err := parseDartFile(root, lib)
		if err != nil {
			return nil, err
		}
		defer closeFn()
		tree, data, file = t, d, lib
	}
	at, snippet, present := dart.LocateImport(tree, data, uri, m.Receivers[0])
	if present {
		return nil, nil
	}
	return []suggest.Suggestion{{
		ID:         suggest.StableID("init", file, "import-"+uri),
		File:       file,
		InsertAt:   at,
		Snippet:    snippet,
		Anchor:     "import-" + uri,
		Confidence: 0.9,
	}}, nil
}

// dartLibraryOf is the file whose part directive names the part file part, or
// "" when none does.
func dartLibraryOf(root, part string) (string, error) {
	files, err := parse.Walk(root, parse.WalkOptions{Include: []string{"*.dart"}})
	if err != nil {
		return "", fmt.Errorf("listing files: %w", err)
	}
	pkg, _ := pubspecName(root)
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !bytes.Contains(data, []byte("part ")) {
			continue
		}
		tree, data, closeFn, err := parseDartFile(root, rel)
		if err != nil {
			return "", err
		}
		parts := resolveDartImports(dart.Parts(tree, data), rel, pkg)
		closeFn()
		if slices.Contains(parts, part) {
			return rel, nil
		}
	}
	return "", nil
}

// flutterBinding matches a statement that initializes the Flutter binding:
// WidgetsFlutterBinding.ensureInitialized(), and the apps' own bindings
// (SentryWidgetsFlutterBinding, PlayLichessBinding, OffscreenTreeBinding).
// Other packages' ensureInitialized() (MediaKit) don't count.
var flutterBinding = regexp.MustCompile(`\b\w*Binding\.ensureInitialized\(`)

// initAnchor is the statement the init call goes after: init.after when set,
// else the binding's initialization (the SDK awaits SharedPreferences, a
// platform channel, which needs the binding).
func initAnchor(cfg config.InitConfig) func(string) bool {
	if cfg.After != "" {
		return func(stmt string) bool { return strings.Contains(stmt, cfg.After) }
	}
	return flutterBinding.MatchString
}
