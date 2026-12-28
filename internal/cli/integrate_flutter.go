package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// planIntegrateFlutter proposes screen-tracking and overlay-host
// suggestions for every MaterialApp(routes: {...}) entry: trackScreen(
// name, context) in the route widget's State.initState (creating one if
// missing, mirroring how planInitAndroid/planInitReactNative create a
// missing hook), and ...AppStorys.overlayElements() inside the screen's
// existing Stack.
//
// Per the spec, wrapping a screen's body in a new Stack when one is
// absent is "diff only, never auto-apply" — rather than half-implement
// that distinction, a screen with no Stack simply gets no overlay-host
// suggestion at all here (see dart.StackChildrenInsertPoint), left to
// doctor's report instead of a suggestion this command can't safely
// apply anyway.
func planIntegrateFlutter(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	inv, err := flutterInventoryFor(app)
	if err != nil {
		return nil, err
	}

	// First decide what each untracked screen needs, then name them all at
	// once: names are campaign-targeting keys, so two screens must never
	// share one (Gallery's studies each have a _Home).
	type planned struct {
		route dart.Route
		sc    screenClass
		wrap  *wrapItem
		name  string
	}
	var plan []planned
	for _, route := range inv.Routes {
		if route.WidgetName == "" || route.Wrapped != "" {
			continue
		}
		sc, ok, _ := inv.resolveScreen(route.WidgetName, route.File)
		if !ok {
			continue // doctor already reports this as heuristic-missing or ambiguous
		}
		if !strings.HasPrefix(sc.File, "lib/") || (route.File != "" && !strings.HasPrefix(route.File, "lib/")) {
			// A screen in a local package: that package can't import the
			// app's AppStorysScreen and may not depend on the SDK. doctor
			// reports it; the developer decides.
			continue
		}
		// A StatelessWidget has no initState to track it in, and a screen with
		// no Stack has nowhere for the host: wrap what the route returns in
		// AppStorysScreen, which does both inside the page. A stateful screen
		// that has a Stack keeps the in-screen edits.
		//
		// Where: a route-table entry is wrapped where the table returns the
		// screen; anything else (a page route pushed from several places, an
		// @RoutePage class, a screens.extra class) is wrapped in the screen's
		// own build method, once.
		untracked := !fileHasKind(sites, sc.File, "screen") && !fileHasKind(sites, sc.File, "overlay-host")
		hasStack, err := fileHasStack(app.Root, sc.File)
		if err != nil {
			return nil, err
		}
		p := planned{route: route, sc: sc}
		if untracked && (sc.State.Name == "" || !hasStack) {
			switch {
			case route.File != "" && route.ExprEnd > route.ExprStart:
				p.wrap = &wrapItem{File: route.File, Start: route.ExprStart, End: route.ExprEnd, Path: route.Path}
			case strings.HasPrefix(sc.File, "lib/"):
				cls := sc.Widget.Name
				if sc.State.Name != "" {
					cls = sc.State.Name
				}
				tree, data, closeFn, err := parseDartFile(app.Root, sc.File)
				if err != nil {
					return nil, err
				}
				start, end, ok := dart.LocateBuildResult(tree, data, cls)
				closeFn()
				if ok {
					p.wrap = &wrapItem{File: sc.File, Start: start, End: end, InScreen: true}
				}
			}
		}
		plan = append(plan, p)
	}
	names := uniqueScreenNames(sites, app.Config.Screens.Names, len(plan), func(i int) (string, string) {
		return plan[i].sc.Widget.Name, plan[i].sc.File
	})
	for i := range plan {
		plan[i].name = names[i]
	}

	var suggestions []suggest.Suggestion
	var wrapped []wrapItem
	for _, p := range plan {
		file, stateClass := p.sc.File, p.sc.State.Name
		if p.wrap != nil {
			w := *p.wrap
			w.Name, w.Widget, w.ScreenFile = p.name, p.sc.Widget.Name, file
			wrapped = append(wrapped, w)
			continue
		}
		if p.route.Wrapped == "" && !p.route.Table && p.route.ExprEnd == 0 && stateClass == "" {
			continue // a screen whose build result can't be wrapped (several returns): doctor reports it
		}

		if !fileHasKind(sites, file, "screen") && stateClass != "" {
			s, err := flutterScreenTrackingSuggestion(app.Root, stateClass, file, p.name)
			if err != nil {
				return nil, err
			}
			suggestions = append(suggestions, s)
		}

		if !fileHasKind(sites, file, "overlay-host") {
			s, err := flutterOverlaySuggestion(app.Root, file)
			if err != nil {
				return nil, err
			}
			if s != nil {
				suggestions = append(suggestions, *s)
			}
		}
	}

	// A hand-wrapped app (every route already returns AppStorysScreen) plans
	// no wrap items, yet its wrapper file may still be missing — the docs'
	// refresh is to delete lib/appstorys_screen.dart and re-run integrate.
	// Its screens use the wrapper from their own files, so that alone is
	// reason to offer the file back.
	if len(wrapped) > 0 || flutterUsesWrapper(sites) {
		w, err := flutterWrapSuggestions(app, wrapped)
		if err != nil {
			return nil, err
		}
		suggestions = append(suggestions, w...)
	}

	// trackScreen and overlayElements name AppStorys, which only resolves with
	// the SDK imported in that file.
	seen := map[string]bool{}
	var files []string
	for _, s := range suggestions {
		if !seen[s.File] {
			seen[s.File] = true
			files = append(files, s.File)
		}
	}
	for _, file := range files {
		if !fileCallsSDK(suggestions, file) {
			continue // only the wrapper is used there, which imports the SDK itself
		}
		tree, data, closeFn, err := parseDartFile(app.Root, file)
		if err != nil {
			return nil, err
		}
		imp, err := flutterImportSuggestion(app.Root, tree, data, file)
		closeFn()
		if err != nil {
			return nil, err
		}
		for i := range imp {
			imp[i].Kind = suggestionKindIn(suggestions, file)
			imp[i].Reason = "Import the AppStorys SDK, which the call added to this file needs"
		}
		suggestions = append(suggestions, imp...)
	}
	return suggestions, nil
}

func flutterScreenTrackingSuggestion(root, stateClass, file, screenName string) (suggest.Suggestion, error) {
	tree, data, closeFn, err := parseDartFile(root, file)
	if err != nil {
		return suggest.Suggestion{}, err
	}
	defer closeFn()

	call := fmt.Sprintf("AppStorys.trackScreen(%q, context);", screenName)

	if at, ok := dart.LocateClassMethod(tree, data, stateClass, "initState"); ok {
		return suggest.Suggestion{
			ID:         suggest.StableID("screen", file, "initState-"+stateClass),
			Kind:       "screen",
			File:       file,
			InsertAt:   at,
			Snippet:    "\n    " + call,
			Anchor:     stateClass,
			Reason:     fmt.Sprintf("Track %s as screen %q in initState", stateClass, screenName),
			Confidence: 0.6,
			Requires:   []string{"confirm screen name"},
		}, nil
	}

	at, ok := dart.LocateClassBody(tree, data, stateClass)
	if !ok {
		return suggest.Suggestion{}, fmt.Errorf("could not re-locate class %s in %s", stateClass, file)
	}
	snippet := fmt.Sprintf("\n  @override\n  void initState() {\n    super.initState();\n    %s\n  }\n", call)
	return suggest.Suggestion{
		ID:         suggest.StableID("screen", file, "new-initState-"+stateClass),
		Kind:       "screen",
		File:       file,
		InsertAt:   at,
		Snippet:    snippet,
		Anchor:     stateClass,
		Reason:     fmt.Sprintf("%s has no initState; adding one to track screen %q", stateClass, screenName),
		Confidence: 0.55,
		Requires:   []string{"confirm screen name"},
	}, nil
}

func flutterOverlaySuggestion(root, file string) (*suggest.Suggestion, error) {
	tree, data, closeFn, err := parseDartFile(root, file)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	at, ok := dart.StackChildrenInsertPoint(tree, data)
	if !ok {
		return nil, nil
	}
	return &suggest.Suggestion{
		ID:         suggest.StableID("overlay-host", file, "stack-children"),
		Kind:       "overlay-host",
		File:       file,
		InsertAt:   at,
		Snippet:    blockSnippet(data, at, listSeparator(data, at)+"\n        ...AppStorys.overlayElements(),"),
		Reason:     "Add the overlay host inside the screen's Stack",
		Confidence: 0.6,
	}, nil
}

// fileCallsSDK reports whether a suggestion for file writes an AppStorys call
// (rather than only AppStorysScreen, or creating the wrapper, which carries
// its own import).
func fileCallsSDK(suggestions []suggest.Suggestion, file string) bool {
	for _, s := range suggestions {
		if s.File == file && strings.Contains(s.Snippet, "AppStorys.") && s.Anchor != flutterWrapperAnchor {
			return true
		}
	}
	return false
}

// flutterUsesWrapper reports whether the app's code uses AppStorysScreen from
// a file other than the wrapper itself: a screen wrapped by hand (or by a
// previous integrate). It is how integrate still offers to create a deleted
// lib/appstorys_screen.dart when every screen is already wrapped.
func flutterUsesWrapper(sites []extract.CallSite) bool {
	for _, s := range sites {
		if s.Via == dart.ScreenWrapper && s.File != flutterWrapperFile {
			return true
		}
	}
	return false
}

// flutterWrapperFile is where integrate writes AppStorysScreen.
const (
	// wrapAnchorPrefix marks the two insertions of one wrap, which are
	// applied and shown together.
	wrapAnchorPrefix     = "wrap:"
	flutterWrapperFile   = "lib/appstorys_screen.dart"
	flutterWrapperAnchor = "appstorys-screen-wrapper"
)

// flutterWrapperSource is AppStorysScreen: it tracks the screen in initState and
// re-tracks on didPopNext (so a pushed route popping back does not leave the
// popped screen's campaigns on this one), and hosts its campaigns and the
// capture button inside the page, where the Navigator's Overlay (which the
// SDK's layers need) is an ancestor. The RepaintBoundary is what the SDK's
// screenshot looks for above the capture button; without one its fallback fails.
const flutterWrapperSource = `// Generated by appstorys-cli integrate. Tracks a screen with AppStorys and
// hosts its campaigns; edit freely. Each route that shows a screen returns
// AppStorysScreen(name: 'Screen name', child: TheScreen()).
import 'package:flutter/widgets.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';

class AppStorysScreen extends StatefulWidget {
  const AppStorysScreen({super.key, required this.name, required this.child});

  /// The name the screen is tracked and targeted by. Never rename it once
  /// campaigns use it.
  final String name;
  final Widget child;

  @override
  State<AppStorysScreen> createState() => _AppStorysScreenState();
}

class _AppStorysScreenState extends State<AppStorysScreen> with RouteAware {
  bool _tracked = false;

  @override
  void initState() {
    super.initState();
    // After the first frame: trackScreen updates state that widgets already
    // on screen listen to, which must not change while a frame is being
    // built. The overlays are only built once the screen is tracked, so they
    // never show the previous screen's campaigns.
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      AppStorys.trackScreen(widget.name, context);
      setState(() => _tracked = true);
    });
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    // Subscribe to the SDK's route observer, so didPopNext fires when a route
    // pushed above this screen pops back to it. AppStorys.routeObserver must be
    // registered in the app's navigatorObservers for the callback to fire.
    AppStorys.routeObserver.subscribe(this, ModalRoute.of(context)!);
  }

  // A route that was pushed above this screen has popped: re-report this
  // screen, so the SDK stops showing the popped screen's campaigns here.
  // Without this, trackScreen runs once (in initState) and the SDK keeps the
  // last screen's campaigns on every mounted host, so a campaign leaks onto
  // every other screen the user visits.
  @override
  void didPopNext() {
    if (!mounted) return;
    AppStorys.trackScreen(widget.name, context);
  }

  @override
  void dispose() {
    AppStorys.routeObserver.unsubscribe(this);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return RepaintBoundary(
      child: Stack(
        children: [
          widget.child,
          if (_tracked) ...AppStorys.overlayElements(),
          if (_tracked) AppStorys.captureScreen(widget.name, context),
        ],
      ),
    );
  }
}
`

// flutterWrapSuggestions wraps each route's returned widget in
// AppStorysScreen, creating the wrapper once and importing it where it's used.
// wrapItem is one route to wrap, with the name chosen for its screen and the
// file the screen's widget is in.
type wrapItem struct {
	// File, Start and End are the expression to wrap: what a route table
	// returns, or the result of the screen's own build method (InScreen).
	File       string
	Start, End int
	InScreen   bool
	Path       string // the route's path, for a route-table wrap
	Widget     string
	Name       string
	ScreenFile string
}

func flutterWrapSuggestions(app *App, items []wrapItem) ([]suggest.Suggestion, error) {
	var out []suggest.Suggestion
	if _, err := os.Stat(filepath.Join(app.Root, flutterWrapperFile)); os.IsNotExist(err) {
		out = append(out, suggest.Suggestion{
			ID:         suggest.StableID("screen", flutterWrapperFile, flutterWrapperAnchor),
			Kind:       "screen",
			File:       flutterWrapperFile,
			Snippet:    flutterWrapperSource,
			Anchor:     flutterWrapperAnchor,
			Reason:     "Create AppStorysScreen, which tracks a screen and hosts its campaigns",
			Confidence: 0.6,
		})
	} else if err != nil {
		return nil, err
	}

	pkg, err := pubspecName(app.Root)
	if err != nil {
		return nil, err
	}
	imported := map[string]bool{}
	for _, it := range items {
		name := it.Name
		// The anchor names the screen's file too, so status can tell which of
		// two same-named widgets a wrap is for.
		anchor := wrapAnchorPrefix + it.Path + ":" + it.Widget + "@" + it.ScreenFile
		reason := fmt.Sprintf("Track %s as screen %q and host its campaigns (route %s)", it.Widget, name, it.Path)
		if it.InScreen {
			reason = fmt.Sprintf("Track %s as screen %q and host its campaigns, in its build method", it.Widget, name)
		}
		id := suggest.StableID("screen", it.File, "wrap-open-"+it.Path+"-"+it.Widget)
		out = append(out,
			suggest.Suggestion{
				ID:         id,
				Kind:       "screen",
				File:       it.File,
				InsertAt:   it.Start,
				Snippet:    fmt.Sprintf("%s(name: %q, child: ", dart.ScreenWrapper, name),
				Anchor:     anchor,
				Reason:     reason,
				Confidence: 0.6,
				Requires:   []string{"confirm screen name"},
			},
			suggest.Suggestion{
				// The same ID as the opening half: --suggestion selects
				// both, and applying one alone would not parse.
				ID:         id,
				Kind:       "screen",
				File:       it.File,
				InsertAt:   it.End,
				Snippet:    ")",
				Anchor:     anchor,
				Reason:     fmt.Sprintf("Close the AppStorysScreen around %s", it.Widget),
				Confidence: 0.6,
			})

		if imported[it.File] || pkg == "" || !strings.HasPrefix(it.File, "lib/") {
			continue
		}
		imported[it.File] = true
		uri := "package:" + pkg + "/" + strings.TrimPrefix(flutterWrapperFile, "lib/")
		tree, data, closeFn, err := parseDartFile(app.Root, it.File)
		if err != nil {
			return nil, err
		}
		at, snippet, present := dart.LocateImport(tree, data, uri, dart.ScreenWrapper)
		closeFn()
		if present {
			continue
		}
		out = append(out, suggest.Suggestion{
			ID:         suggest.StableID("screen", it.File, "import-"+uri),
			Kind:       "screen",
			File:       it.File,
			InsertAt:   at,
			Snippet:    snippet,
			Anchor:     "import-" + uri,
			Reason:     "Import AppStorysScreen where it is used",
			Confidence: 0.6,
		})
	}
	return out, nil
}

// pubspecName is the package name in pubspec.yaml, for package: imports.
func pubspecName(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "pubspec.yaml"))
	if err != nil {
		return "", fmt.Errorf("reading pubspec.yaml: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "name:"); ok {
			return strings.Trim(strings.TrimSpace(stripComment(v)), `"'`), nil
		}
	}
	return "", nil
}

// uniqueScreenNames names n screens, given each one's widget name and file,
// so that no two share a name and none takes a name the app already tracks.
// The base is deriveScreenName(widget) (MyCart → My Cart). A colliding base is
// qualified by its folder (lib/studies/crane/app.dart's _Home → Crane Home);
// one still colliding gets a number. Screens in the same file share a name:
// they're the same screen reached by two routes.
func uniqueScreenNames(sites []extract.CallSite, configured map[string]string, n int, at func(i int) (widget, file string)) []string {
	taken := map[string]bool{}
	for _, s := range sites {
		if s.Kind == "screen" && !s.Dynamic && s.Name != "" {
			taken[s.Name] = true
		}
	}
	type key struct{ widget, file string }
	base := map[key]string{}
	count := map[string]int{}
	for i := range n {
		w, f := at(i)
		k := key{w, f}
		if _, ok := base[k]; ok {
			continue
		}
		base[k] = deriveScreenName(w)
		count[base[k]]++
	}
	chosen := map[key]string{}
	used := map[string]bool{}
	out := make([]string, n)
	for i := range n {
		w, f := at(i)
		k := key{w, f}
		if name, ok := chosen[k]; ok {
			out[i] = name
			continue
		}
		name := base[k]
		if c, ok := configured[w]; ok && c != "" {
			// screens.names: the developer's own name, as given.
			used[c] = true
			chosen[k] = c
			out[i] = c
			continue
		}
		if count[name] > 1 || taken[name] {
			if dir := path.Base(path.Dir(f)); dir != "lib" && dir != "." && dir != "screens" && dir != "pages" {
				name = deriveScreenName(dir) + " " + name
			}
		}
		for j := 2; taken[name] || used[name]; j++ {
			name = fmt.Sprintf("%s %d", base[k], j)
		}
		used[name] = true
		chosen[k] = name
		out[i] = name
	}
	return out
}

// fileHasStack reports whether file has a Stack(children: [...]) the overlay
// host can be added to.
func fileHasStack(root, file string) (bool, error) {
	tree, data, closeFn, err := parseDartFile(root, file)
	if err != nil {
		return false, err
	}
	defer closeFn()
	_, ok := dart.StackChildrenInsertPoint(tree, data)
	return ok, nil
}

// listSeparator is the comma a list element inserted at at needs: none after
// `[` or an element that already ends with one, else one (a Stack whose last
// child has no trailing comma).
func listSeparator(data []byte, at int) string {
	i := at - 1
	for i >= 0 && (data[i] == ' ' || data[i] == '\t' || data[i] == '\n' || data[i] == '\r') {
		i--
	}
	if i < 0 || data[i] == ',' || data[i] == '[' {
		return ""
	}
	return ","
}
