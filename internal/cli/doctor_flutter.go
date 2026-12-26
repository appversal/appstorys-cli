package cli

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
)

// parseDartFile reads and parses root/file, returning the tree, its
// source bytes, and a cleanup function that closes both the tree and
// the single-parser pool backing it.
func parseDartFile(root, file string) (tree *sitter.Tree, data []byte, closeFn func(), err error) {
	data, err = os.ReadFile(filepath.Join(root, file))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading %s: %w", file, err)
	}
	pool, err := parse.NewPool(dart.Language(), 1)
	if err != nil {
		return nil, nil, nil, err
	}
	tree, err = pool.Parse(context.Background(), data)
	if err != nil {
		pool.Close()
		return nil, nil, nil, fmt.Errorf("parsing %s: %w", file, err)
	}
	return tree, data, func() { tree.Close(); pool.Close() }, nil
}

// doctorFlutter runs the spec's F6 checks for Flutter: init in main()
// or the root widget's State.initState, and screen tracking + overlay
// host for every MaterialApp(routes: {...}) entry and every GoRoute
// (go_router), including nested ones.
//
// Screen discovery only covers those two mechanisms — the spec's other
// two (onGenerateRoute, Navigator.push) aren't matched (see
// dart.MaterialAppRoutes and dart.GoRoutes), so screens registered
// those ways don't appear here at all.
//
// A route widget's file for tracking/overlay correlation is its State
// class's file if it's a StatefulWidget (matching the spec's
// "State.initState" requirement), or the widget's own file if it's
// stateless — file-level correlation, the same heuristic granularity
// doctorAndroid and doctorReactNative already use.
func doctorFlutter(app *App, sites []extract.CallSite) ([]DoctorResult, error) {
	inv, err := flutterInventoryFor(app)
	if err != nil {
		return nil, err
	}

	_, entryKey, _ := inv.initEntry(app.Config.Init)
	results := []DoctorResult{checkFlutterInit(sites, inv, entryKey)}
	results = append(results, checkFlutterScreens(sites, inv)...)
	trackers := map[string]bool{dart.ScreenWrapper: true}
	for _, t := range app.Config.Screens.Trackers {
		trackers[t.Widget] = true
	}
	screenFiles := map[string]bool{}
	for _, r := range results {
		if r.Check == "screen" && r.File != "-" {
			screenFiles[r.File] = true
		}
	}
	results = append(results, checkFlutterWrapperUses(sites, inv, trackers, screenFiles)...)
	return results, nil
}

// checkFlutterWrapperUses reports each AppStorysScreen(name:, child:) use as a
// screen that is tracked and hosts its overlays, wherever it is: in routing
// the CLI can't read (onGenerateRoute, custom route tables, Navigator.push) a
// wrapped screen is still integrated. A use that is a discovered route's
// builder is already reported with that route, by its widget.
// screenFiles are the files of screens already reported: a tracker inside one
// of them is that screen's own (an in-screen wrap), not another screen.
func checkFlutterWrapperUses(sites []extract.CallSite, inv flutterInventory, trackers, screenFiles map[string]bool) []DoctorResult {
	covered := map[string]bool{}
	for _, r := range inv.Routes {
		if r.Wrapped != "" {
			covered[r.File+"\x00"+r.Wrapped] = true
		}
	}
	var results []DoctorResult
	for _, s := range sites {
		if s.Kind != "screen" || !trackers[s.Via] || screenFiles[s.File] {
			continue
		}
		if !s.Dynamic && covered[s.File+"\x00"+s.Name] {
			continue
		}
		screen, trackedAs := s.Name, s.Name
		if s.Dynamic {
			// A name built at runtime (one per item, say): unique per use.
			screen = fmt.Sprintf("%s@%s:%d", s.Via, s.File, s.Line)
			trackedAs = "<dynamic>"
		}
		results = append(results, DoctorResult{
			Check: "screen", Screen: screen, File: s.File, Line: s.Line,
			TrackedAs: trackedAs, Overlay: "wrapper", Status: "pass",
		})
	}
	return results
}

// checkFlutterInit passes an init call in main(), in the function init would
// choose (the shared bootstrap every entry file calls, or init.entry), or in
// the root widget's initState.
func checkFlutterInit(sites []extract.CallSite, inv flutterInventory, entryKey string) DoctorResult {
	var inits []extract.CallSite
	for _, s := range sites {
		if s.Kind == "init" {
			inits = append(inits, s)
		}
	}
	if len(inits) == 0 {
		return DoctorResult{Check: "init", Screen: "-", File: "-", Status: noInitCall}
	}
	if len(inits) > 1 {
		return DoctorResult{Check: "init", Screen: "-", File: inits[0].File, Line: inits[0].Line,
			Status: fmt.Sprintf("fail: %d init calls found, expected exactly one", len(inits))}
	}
	site := inits[0]

	if site.Enclosing == "main" || (entryKey != "" && site.Enclosing == entryKey) {
		return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line, Status: "pass"}
	}

	if inv.RootWidget == "" {
		return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line,
			Status: "fail: no runApp(...) call found to identify the root widget"}
	}

	var rootState string
	for _, c := range inv.Classes {
		if stateBases[c.Supertype] && c.StateOf == inv.RootWidget {
			rootState = c.Name
			break
		}
	}
	if rootState != "" && site.Enclosing == rootState+".initState" {
		return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line, Status: "pass"}
	}

	display := site.Enclosing
	if display == "" {
		display = "(no enclosing function)"
	}
	return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line,
		Status: fmt.Sprintf("fail: init is in %s, not main() or %s's initState", display, inv.RootWidget)}
}

func checkFlutterScreens(sites []extract.CallSite, inv flutterInventory) []DoctorResult {
	var results []DoctorResult
	for _, route := range inv.Routes {
		if route.WidgetName == "" {
			continue // builder shape we couldn't resolve; not silently guessed
		}
		sc, ok, ambiguous := inv.resolveScreen(route.WidgetName, route.File)
		if !ok {
			status := "warn: heuristic: source file for this widget was not found"
			if ambiguous {
				status = "warn: heuristic: several classes are named " + route.WidgetName + ", and none is in or imported by " + route.File
			}
			results = append(results, DoctorResult{
				Check: "screen", Screen: route.WidgetName, File: "-", TrackedAs: "-", Overlay: "-",
				Status: status,
			})
			continue
		}
		file, line := sc.File, sc.Line

		if route.Wrapped != "" {
			// The route returns AppStorysScreen(name:, child:), which
			// tracks the screen and hosts its campaigns.
			results = append(results, DoctorResult{
				Check: "screen", Screen: route.WidgetName, File: file, Line: line,
				TrackedAs: route.Wrapped, Overlay: "wrapper", Status: "pass",
			})
			continue
		}

		tracked := fileHasKind(sites, file, "screen")
		overlay := fileHasKind(sites, file, "overlay-host")

		trackedAs := "-"
		for _, s := range sites {
			if s.File == file && s.Kind == "screen" {
				if s.Dynamic {
					trackedAs = "<dynamic>"
				} else {
					trackedAs = s.Name
				}
				break
			}
		}
		overlayStatus := "missing"
		if overlay {
			overlayStatus = "root"
		}
		status := "pass"
		switch {
		case !tracked:
			status = "fail: not tracked"
		case !overlay:
			status = "fail: no overlay host"
		}

		results = append(results, DoctorResult{
			Check: "screen", Screen: route.WidgetName, File: file, Line: line,
			TrackedAs: trackedAs, Overlay: overlayStatus, Status: status,
		})
	}
	return results
}

// flutterInventory is the groundwork doctor, init and integrate all
// need for Flutter, gathered by walking every source file once.
type flutterInventory struct {
	Files      []string
	Classes    []dart.ClassInfo
	Routes     []dart.Route
	RootWidget string
	MainFile   string
	// Imports maps each file to the project files it imports (package: URIs
	// of this package and relative URIs, resolved to root-relative paths).
	Imports map[string][]string
	// Mains lists every file with a top-level main() (flavor entry points:
	// main_development.dart, main_production.dart, ...).
	Mains []string
	// Functions maps each top-level function ("bootstrap") and method
	// ("AppBootstrap.run") to its file; a name declared twice maps to "".
	Functions map[string]string
	// MainCalls lists, per entry file, the calls main() makes, anywhere in
	// its body ("bootstrap", "AppBootstrap.run").
	MainCalls map[string][]string
	// Unparsed lists the files with syntax the parser can't read (a
	// syntax error, or a language feature newer than Dart 3.13): screens and calls in
	// them may be missed.
	Unparsed []string
}

// initEntry chooses the function the init call belongs in, and its file:
//
//   - init.entry from .appstorys-cli.yaml, when set.
//   - With one entry file, its main().
//   - With several (flavors, F-Droid builds, a device-preview entry), the one
//     project function every main() calls: they funnel into a shared
//     bootstrap (Lichess bootstrapApp, VGV bootstrap, Hiddify lazyBootstrap),
//     which is where init belongs for every build.
//   - Otherwise lib/main.dart's main(), else the first entry file's.
func (inv flutterInventory) initEntry(cfg config.InitConfig) (file, key string, err error) {
	if cfg.Entry != "" {
		if cfg.Entry == "main" && len(inv.Mains) > 0 {
			return inv.preferredMain(), "main", nil
		}
		if f := inv.Functions[cfg.Entry]; f != "" {
			return f, cfg.Entry, nil
		}
		return "", "", &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("init.entry %q in .appstorys-cli.yaml: no function or method with that name (or several) in the app's lib/ code", cfg.Entry)}
	}
	if len(inv.Mains) == 0 {
		return "", "", &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf("no main() function found")}
	}
	if len(inv.Mains) > 1 {
		var shared []string
		for _, call := range inv.MainCalls[inv.Mains[0]] {
			if inv.Functions[call] == "" || slices.Contains(shared, call) {
				continue
			}
			inAll := true
			for _, m := range inv.Mains[1:] {
				if !slices.Contains(inv.MainCalls[m], call) {
					inAll = false
					break
				}
			}
			if inAll {
				shared = append(shared, call)
			}
		}
		if len(shared) == 1 {
			return inv.Functions[shared[0]], shared[0], nil
		}
	}
	return inv.preferredMain(), "main", nil
}

func (inv flutterInventory) preferredMain() string {
	if slices.Contains(inv.Mains, "lib/main.dart") {
		return "lib/main.dart"
	}
	return inv.Mains[0]
}

// screenClass is what a route's widget resolves to.
type screenClass struct {
	Widget dart.ClassInfo
	// State is the widget's State class, or "" for a StatelessWidget.
	State dart.ClassInfo
	// File and Line are where tracking belongs: the State class for a
	// StatefulWidget, the widget itself otherwise.
	File string
	Line int
}

// resolveScreen finds the class a route's widget name refers to. Class names
// aren't unique across a project (Flutter Gallery has four HomePage classes
// and two private _Home ones), so it prefers the route's own file, which is
// the only place a private (_) class is visible; then a file the route's file
// imports; then a class that is the only one with that name. ambiguous is true
// when several candidates remain: doctor reports it rather than guessing.
func (inv flutterInventory) resolveScreen(name, fromFile string) (sc screenClass, ok, ambiguous bool) {
	var candidates []dart.ClassInfo
	for _, c := range inv.Classes {
		if c.Name == name && !stateBases[c.Supertype] {
			candidates = append(candidates, c)
		}
	}
	pick := func(match func(dart.ClassInfo) bool) []dart.ClassInfo {
		var out []dart.ClassInfo
		for _, c := range candidates {
			if match(c) {
				out = append(out, c)
			}
		}
		return out
	}
	var chosen []dart.ClassInfo
	if same := pick(func(c dart.ClassInfo) bool { return c.File == fromFile }); len(same) > 0 || strings.HasPrefix(name, "_") {
		chosen = same
	} else {
		imported := map[string]bool{}
		for _, f := range inv.Imports[fromFile] {
			imported[f] = true
		}
		chosen = pick(func(c dart.ClassInfo) bool { return imported[c.File] })
		if len(chosen) == 0 {
			chosen = candidates
		}
	}
	switch {
	case len(chosen) == 0:
		return sc, false, false
	case len(chosen) > 1:
		return sc, false, true
	}
	sc.Widget = chosen[0]
	sc.File, sc.Line = sc.Widget.File, sc.Widget.Line
	if statefulBases[sc.Widget.Supertype] {
		var states []dart.ClassInfo
		for _, c := range inv.Classes {
			if stateBases[c.Supertype] && c.StateOf == name {
				states = append(states, c)
			}
		}
		for _, c := range states {
			if c.File == sc.Widget.File {
				sc.State = c
			}
		}
		if sc.State.Name == "" && len(states) == 1 {
			sc.State = states[0]
		}
		if sc.State.Name == "" {
			return sc, false, len(states) > 1
		}
		sc.File, sc.Line = sc.State.File, sc.State.Line
	}
	return sc, true, false
}

func flutterInventoryFor(app *App) (flutterInventory, error) {
	var inv flutterInventory

	files, err := allSourceFiles(app, project.Flutter)
	if err != nil {
		return inv, err
	}
	inv.Imports = map[string][]string{}
	inv.Functions = map[string]string{}
	inv.MainCalls = map[string][]string{}
	pkg, _ := pubspecName(app.Root)
	helpers := routeHelpers(app.Config.Screens.RouteHelpers)

	pool, err := parse.NewPool(dart.Language(), 0)
	if err != nil {
		return inv, fmt.Errorf("starting parser pool: %w", err)
	}
	defer pool.Close()

	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(app.Root, rel))
		if err != nil {
			return inv, fmt.Errorf("reading %s: %w", rel, err)
		}
		tree, err := pool.Parse(context.Background(), data)
		if err != nil {
			return inv, fmt.Errorf("parsing %s: %w", rel, err)
		}
		inv.Classes = append(inv.Classes, dart.Classes(tree, data, rel)...)
		inv.Imports[rel] = resolveDartImports(dart.ImportURIs(tree, data), rel, pkg)
		if !selected(app, rel) {
			// Known, so that a route to a widget here isn't taken for one
			// that's missing, and otherwise left alone.
			tree.Close()
			continue
		}
		inv.Files = append(inv.Files, rel)
		if tree.RootNode().HasError() {
			inv.Unparsed = append(inv.Unparsed, rel)
		}
		found := append(dart.MaterialAppRoutes(tree, data), dart.GoRoutes(tree, data)...)
		found = append(found, dart.PageRoutes(tree, data, helpers)...)
		found = append(found, dart.AnnotatedClasses(tree, data, "RoutePage")...)
		for _, r := range found {
			r.File = rel
			inv.Routes = append(inv.Routes, r)
		}
		if inv.RootWidget == "" {
			if name, ok := dart.RunAppWidget(tree, data); ok {
				inv.RootWidget = name
			}
		}
		if _, ok := dart.LocateTopLevelFunction(tree, data, "main"); ok {
			if inv.MainFile == "" {
				inv.MainFile = rel
			}
			inv.Mains = append(inv.Mains, rel)
			for _, c := range dart.Extract(tree, data) {
				if c.Enclosing == "main" {
					inv.MainCalls[rel] = append(inv.MainCalls[rel], strings.Join(c.Parts, "."))
				}
			}
		}
		for key := range dart.FunctionParams(tree, data) {
			if _, seen := inv.Functions[key]; seen {
				inv.Functions[key] = "" // declared twice: not a safe target
				continue
			}
			inv.Functions[key] = rel
		}
		tree.Close()
	}
	inv.Routes = slices.DeleteFunc(inv.selectScreens(app.Config.Screens), func(r dart.Route) bool {
		return slices.ContainsFunc(inv.Classes, func(c dart.ClassInfo) bool { return c.Name == r.WidgetName && !selected(app, c.File) }) &&
			!slices.ContainsFunc(inv.Classes, func(c dart.ClassInfo) bool { return c.Name == r.WidgetName && selected(app, c.File) })
	})
	return inv, nil
}

func routeHelpers(cfg []config.RouteHelperConfig) []dart.RouteHelper {
	var out []dart.RouteHelper
	for _, h := range cfg {
		out = append(out, dart.RouteHelper{Call: h.Call, Pos: h.WidgetArg.Position, Name: h.WidgetArg.Named})
	}
	return out
}

// isProjectWidget reports whether the project defines a widget class name.
func (inv flutterInventory) isProjectWidget(name string) bool {
	for _, c := range inv.Classes {
		if c.Name == name && !stateBases[c.Supertype] {
			return true
		}
	}
	return false
}

// selectScreens turns what the readers found into one route per screen. Along
// a builder's widget chain the screen is the first class the project defines
// (FocusScope, MaterialPage and the like are wrappers); screens.ignore drops
// a widget, screens.extra adds classes no route shows; and a screen reached
// from several places is kept once, preferring a route that already wraps it,
// then a route-table entry, which can be wrapped where it is.
func (inv flutterInventory) selectScreens(cfg config.ScreensConfig) []dart.Route {
	ignored := map[string]bool{}
	for _, n := range cfg.Ignore {
		ignored[n] = true
	}
	var candidates []dart.Route
	for _, r := range inv.Routes {
		if len(r.Chain) > 0 {
			picked := false
			for i, w := range r.Chain {
				if w.Name == dart.ScreenWrapper || ignored[w.Name] || !inv.isProjectWidget(w.Name) {
					continue
				}
				r.Use(i)
				picked = true
				break
			}
			if !picked {
				continue
			}
		}
		if r.WidgetName == "" || ignored[r.WidgetName] || ignored[cfg.Names[r.WidgetName]] {
			continue
		}
		candidates = append(candidates, r)
	}
	for _, name := range cfg.Extra {
		for _, c := range inv.Classes {
			if c.Name == name && !stateBases[c.Supertype] {
				candidates = append(candidates, dart.Route{WidgetName: name, File: c.File, Line: c.Line})
			}
		}
	}

	rank := func(r dart.Route) int {
		switch {
		case r.Wrapped != "":
			return 0
		case r.Table && r.ExprEnd > r.ExprStart:
			return 1
		default:
			return 2
		}
	}
	best := map[string]int{} // resolved class → index in out
	var out []dart.Route
	for _, r := range candidates {
		sc, ok, _ := inv.resolveScreen(r.WidgetName, r.File)
		if !ok {
			out = append(out, r) // doctor reports it as unresolved or ambiguous
			continue
		}
		key := sc.Widget.File + ":" + sc.Widget.Name
		if i, seen := best[key]; seen {
			if rank(r) < rank(out[i]) {
				out[i] = r
			}
			continue
		}
		best[key] = len(out)
		out = append(out, r)
	}
	return out
}

// statefulBases and stateBases are the widget base classes with a separate
// State class: Flutter's own, Riverpod's and flutter_hooks'.
var (
	statefulBases = map[string]bool{
		"StatefulWidget": true, "ConsumerStatefulWidget": true,
		"StatefulHookWidget": true, "StatefulHookConsumerWidget": true, "HookStatefulWidget": true,
	}
	stateBases = map[string]bool{"State": true, "ConsumerState": true}
)

// resolveDartImports turns a file's import URIs into root-relative paths:
// package:<this package>/x is lib/x, and a relative URI is resolved against
// the importing file's directory. Other packages and dart: libraries are
// dropped.
func resolveDartImports(uris []string, file, pkg string) []string {
	var out []string
	for _, u := range uris {
		switch {
		case pkg != "" && strings.HasPrefix(u, "package:"+pkg+"/"):
			out = append(out, "lib/"+strings.TrimPrefix(u, "package:"+pkg+"/"))
		case strings.Contains(u, ":"):
			// another package, or dart:
		default:
			out = append(out, path.Clean(path.Join(path.Dir(file), u)))
		}
	}
	return out
}
