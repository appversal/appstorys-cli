package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/androidxml"
	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/lang/kotlin"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// scanSupportedPlatforms is every platform with an extractor. It matches
// project.AllPlatforms: iOS extracts from Swift via internal/lang/swift,
// with the symbol map generated from the released xcframework's
// .swiftinterface (the SDK is binary-only).
var scanSupportedPlatforms = []project.Platform{project.Android, project.Flutter, project.ReactNative, project.IOS}

// languageFor returns the CallExpr walker and LiteralReader for a
// supported platform, plus an optional extraFromTree hook for concepts
// that can't be expressed as a call/constructor match (e.g. React
// Native's appstorys= tag attribute, which can appear on any element).
// It lives here, not on project.Adapter, to avoid the import cycle
// documented in internal/project/adapter.go.
func languageFor(p project.Platform) (lang *sitter.Language, walk func(*sitter.Tree, []byte) []extract.CallExpr, lr extract.LiteralReader, fileExts []string, extraFromTree func(*sitter.Tree, []byte, string) []extract.CallSite, ok bool) {
	switch p {
	case project.Android:
		return kotlin.Language(), kotlin.Extract, kotlin.LiteralReader{}, []string{".kt"}, nil, true
	case project.Flutter:
		return dart.Language(), dart.Extract, dart.LiteralReader{}, []string{".dart"}, nil, true
	case project.ReactNative:
		return ts.Language(), ts.Extract, ts.LiteralReader{}, []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}, ts.ScanTags, true
	case project.IOS:
		return swift.Language(), swift.Extract, swift.LiteralReader{}, []string{".swift"}, nil, true
	default:
		return nil, nil, nil, nil, nil, false
	}
}

// detectSupported detects the project's platform(s) and narrows them to
// the ones this phase can extract from. restrictTo further narrows
// detection (e.g. from --platform); nil means detect anything the
// config or the project itself indicates.
func detectSupported(app *App, restrictTo []project.Platform) ([]project.ProjectInfo, error) {
	fromConfig := ""
	if len(restrictTo) == 0 && len(app.Config.Platforms) > 0 {
		var err error
		if restrictTo, err = parsePlatforms(app.Config.Platforms); err != nil {
			return nil, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("platforms in .appstorys-cli.yaml: %w", err)}
		}
		fromConfig = fmt.Sprintf(" (platforms in .appstorys-cli.yaml only allows %s)", strings.Join(app.Config.Platforms, ", "))
	}
	infos, err := project.Detect(app.Root, restrictTo)
	if err != nil {
		return nil, err
	}

	var supported []project.ProjectInfo
	for _, info := range infos {
		if slices.Contains(scanSupportedPlatforms, info.Platform) {
			supported = append(supported, info)
		}
	}
	if len(supported) == 0 {
		if len(infos) > 0 {
			return nil, &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(
				"detected platform(s) under %s aren't supported by this command", app.Root)}
		}
		err := fmt.Errorf("no supported platform detected under %s%s", app.Root, fromConfig)
		if apps := project.FindApps(app.Root, restrictTo); len(apps) > 0 {
			first := filepath.ToSlash(filepath.Join(app.Root, apps[0].Root))
			var names []string
			for _, a := range apps[:min(5, len(apps))] {
				names = append(names, fmt.Sprintf("%s (%s)", a.Root, a.Platform))
			}
			if n := len(apps) - 5; n > 0 {
				names = append(names, fmt.Sprintf("and %d more", n))
			}
			err = fmt.Errorf("%w, but there are apps inside it: %s. Run the command again with --root, for example --root %s", err, strings.Join(names, ", "), shellQuote(first))
		}
		return nil, &CLIError{Code: ExitProjectUnsupported, Err: err}
	}
	return supported, nil
}

// scanProject parses every source file for each detected, supported
// platform and returns every matched CallSite, flattened across
// platforms.
func scanProject(app *App, restrictTo []project.Platform) ([]extract.CallSite, []project.Platform, error) {
	return scanProjectWith(app, restrictTo, scanPlatform)
}

func scanProjectWith(app *App, restrictTo []project.Platform, scan func(*App, project.ProjectInfo) ([]extract.CallSite, error)) ([]extract.CallSite, []project.Platform, error) {
	supported, err := detectSupported(app, restrictTo)
	if err != nil {
		return nil, nil, err
	}

	var allSites []extract.CallSite
	var platforms []project.Platform
	for _, info := range supported {
		sites, err := scan(app, info)
		if err != nil {
			return nil, nil, err
		}
		allSites = append(allSites, sites...)
		platforms = append(platforms, info.Platform)
	}
	return allSites, platforms, nil
}

// widgetKey is the kind of a Flutter ValueKey<String>: an element a campaign can
// target, and not a sign of AppStorys in the code.
const widgetKey = "widget-key"

// scanPlatform finds the app's AppStorys call sites on one platform.
func scanPlatform(app *App, info project.ProjectInfo) ([]extract.CallSite, error) {
	sites, err := scanWithKeys(app, info)
	return slices.DeleteFunc(sites, func(s extract.CallSite) bool { return s.Kind == widgetKey }), err
}

// scanWithKeys is scanPlatform with Flutter's widget keys.
func scanWithKeys(app *App, info project.ProjectInfo) ([]extract.CallSite, error) {
	sites, err := platformSites(app, info)
	sites = slices.DeleteFunc(sites, func(s extract.CallSite) bool { return !selected(app, s.File) })
	explainWrappers(sites, *app.Config)
	if info.Platform != project.ReactNative {
		hideValues(sites)
	}
	return sites, err
}

func platformSites(app *App, info project.ProjectInfo) ([]extract.CallSite, error) {
	lang, walk, lr, fileExts, extraFromTree, ok := languageFor(info.Platform)
	if !ok {
		return nil, fmt.Errorf("scan: no extractor for platform %q", info.Platform)
	}

	files, err := allSourceFiles(app, info.Platform)
	if err != nil {
		return nil, err
	}

	sm, err := symbols.LoadPlatform(string(info.Platform))
	if err != nil {
		return nil, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("loading %s symbol map: %w", info.Platform, err)}
	}
	sm = withConfigSymbols(sm, *app.Config)

	opts := extract.Options{ExtraReceivers: app.Config.Receivers}
	if info.Platform == project.ReactNative {
		sites, err := scanReactNative(app, files, sm, opts)
		if err != nil {
			return nil, err
		}
		return resolveReactNativeNames(app.Root, sites)
	}
	if info.Platform == project.Android {
		return scanAndroid(app, files, sm, opts)
	}
	if info.Platform == project.IOS {
		return scanIOS(app, files, sm, opts)
	}

	pool, err := parse.NewPool(lang, 0)
	if err != nil {
		return nil, fmt.Errorf("starting parser pool: %w", err)
	}
	defer pool.Close()

	var sites []extract.CallSite
	for _, rel := range files {
		if !slices.Contains(fileExts, filepath.Ext(rel)) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(app.Root, rel))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		tree, err := pool.Parse(context.Background(), data)
		if err != nil {
			return nil, fmt.Errorf("parsing %s: %w", rel, err)
		}
		calls := walk(tree, data)
		if info.Platform == project.Flutter {
			calls = slices.DeleteFunc(calls, func(c extract.CallExpr) bool { return c.Method() == "ValueKey" && !stringKey(c, data) })
		}
		sites = append(sites, extract.Match(calls, rel, data, info.Platform, sm, lr, opts)...)
		if extraFromTree != nil {
			sites = append(sites, extraFromTree(tree, data, rel)...)
		}
		tree.Close()
	}
	// A declared helper's own SDK call forwards its parameter: it's the
	// helper, not an event, once its callers are read through the config.
	kept := sites[:0]
	for _, s := range sites {
		if s.Dynamic && isConfigHelperBody(*app.Config, s) {
			continue
		}
		kept = append(kept, s)
	}
	sites = kept
	if info.Platform == project.Flutter {
		sites = dropWrapperInternals(sites)
		if sites, err = resolveFlutterNames(app.Root, files, sites, *app.Config); err != nil {
			return nil, err
		}
	}
	return sites, nil
}

// dropWrapperInternals removes the trackScreen calls inside the AppStorysScreen
// that integrate generates (its initState and its didPopNext re-track): they
// track whatever name a route passes in, so they are dynamic by design, and each
// use of the wrapper is its own screen site.
func dropWrapperInternals(sites []extract.CallSite) []extract.CallSite {
	out := sites[:0]
	for _, s := range sites {
		if s.File == flutterWrapperFile && s.Kind == "screen" && s.Dynamic && strings.HasPrefix(s.Enclosing, "_AppStorysScreenState.") {
			continue
		}
		out = append(out, s)
	}
	return out
}

// scanAndroidLayoutXML scans one Android layout XML file for
// OverlayLayoutView/WidgetView, the two layout-XML symbols the Kotlin
// tree-sitter walk doesn't see.
func scanAndroidLayoutXML(app *App, rel string) ([]extract.CallSite, error) {
	data, err := os.ReadFile(filepath.Join(app.Root, rel))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", rel, err)
	}
	sites, err := androidxml.Scan(rel, data)
	if err != nil {
		return nil, err
	}
	return sites, nil
}

// allSourceFiles lists the app's source files on p, those the config leaves out
// included: names other files use can be declared there.
func allSourceFiles(app *App, p project.Platform) ([]string, error) {
	adapter, ok := project.ByPlatform(p)
	if !ok {
		return nil, fmt.Errorf("no adapter for platform %q", p)
	}
	files, err := adapter.Files(app.Root)
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	return files, nil
}

var stringKeyRe = regexp.MustCompile(`^(?:(?:const|new)\s+)?ValueKey\s*<\s*String\s*>`)

// stringKey reports whether a Dart ValueKey is one the SDK can match, a
// ValueKey<String>. One whose type depends on a variable's isn't counted.
func stringKey(c extract.CallExpr, src []byte) bool {
	if len(c.Args) > 0 && c.Args[0].Node != nil && c.Args[0].Node.Kind() == "string_literal" {
		return true
	}
	return c.Node != nil && stringKeyRe.Match(src[c.Node.StartByte():])
}

// sourceFiles lists the app's source files on p that the config's include and
// exclude leave in.
func sourceFiles(app *App, p project.Platform) ([]string, error) {
	files, err := allSourceFiles(app, p)
	return slices.DeleteFunc(files, func(f string) bool { return !selected(app, f) }), err
}

// selected reports whether the config's include and exclude leave file in.
func selected(app *App, file string) bool {
	return parse.Selected(file, app.Config.Include, app.Config.Exclude)
}
