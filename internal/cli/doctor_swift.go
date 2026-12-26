package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
)

// containerControllers are UIKit base classes that host other view
// controllers rather than being screens themselves; the spec excludes
// them from screen discovery.
var containerControllers = map[string]bool{
	"UINavigationController": true,
	"UITabBarController":     true,
	"UIPageViewController":   true,
	"UISplitViewController":  true,
}

// doctorSwift runs the spec's F6 checks for iOS.
//
// See swiftScreens for what counts as a screen and as tracking one.
func doctorSwift(app *App, sites []extract.CallSite) ([]DoctorResult, error) {
	classes, err := allSwiftClasses(app)
	if err != nil {
		return nil, err
	}
	results := []DoctorResult{checkInitSwift(classes, sites)}
	screens, hidden, err := swiftScreens(app, sites)
	if err != nil {
		return nil, err
	}
	results = append(results, checkScreensSwift(screens, anyKind(sites, "overlay-host"))...)
	host := checkOverlayHostSwift(sites)
	if host.Note, err = iosOverlayStep(app, sites); err != nil {
		return nil, err
	}
	results = append(results, host)
	if len(hidden) > 0 {
		results = append(results, DoctorResult{Check: packageScreensCheck, Screen: "-", File: "-", TrackedAs: "-", Overlay: "-", Status: "info: " + packageScreensNote(hidden)})
	}
	return results, nil
}

// checkInitSwift verifies there is exactly one init call and that it sits
// where the spec says it belongs: the @main App's init (SwiftUI) or
// AppDelegate.application(_:didFinishLaunchingWithOptions:) (UIKit).
func checkInitSwift(classes []swift.ClassInfo, sites []extract.CallSite) DoctorResult {
	var inits []extract.CallSite
	for _, s := range sites {
		if s.Kind == "init" {
			inits = append(inits, s)
		}
	}
	switch {
	case len(inits) == 0:
		return DoctorResult{Check: "init", Screen: "-", File: "-", Status: noInitCall}
	case len(inits) > 1:
		return DoctorResult{Check: "init", Screen: "-", File: inits[0].File, Line: inits[0].Line,
			Status: fmt.Sprintf("fail: %d init calls found, expected exactly one", len(inits))}
	}

	site := inits[0]
	typeName, funcName := splitEnclosing(site.Enclosing)
	// A bare enclosing name is a type when the call sits in the type itself —
	// a SwiftUI `body`'s `.task {}`, the placement the SDK documents — and a
	// function otherwise. The extractor says which; before, this check assumed
	// a function, so the documented placement failed as "not inside a type
	// declaration".
	if typeName == "" && site.EnclosingIsType {
		typeName, funcName = funcName, ""
	}
	if typeName == "" {
		return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line,
			Status: "fail: init is not inside a type declaration"}
	}

	supers := supertypesOf(classes, typeName)

	// SwiftUI: the @main App type, in its init or a root .task.
	if supers["App"] {
		if funcName == "init" || funcName == "task" || funcName == "" {
			return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line, Status: "pass"}
		}
		return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line,
			Status: fmt.Sprintf("fail: init is in %s.%s, not the @main App's init", typeName, funcName)}
	}

	// UIKit: the app delegate's launch hook.
	if supers["UIApplicationDelegate"] || supers["UIResponder"] || funcName == "application" {
		return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line,
			Status: "warn: heuristic: init is in the app delegate rather than the @main App"}
	}

	return DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line,
		Status: fmt.Sprintf("fail: init is in %s, which is neither the @main App nor the app delegate", typeName)}
}

// packageScreensCheck is the row for screens the app target never shows itself.
const packageScreensCheck = "package-screens"

func packageScreensNote(names []string) string {
	list := strings.Join(names, ", ")
	if n := len(names) - 5; n > 0 {
		list = fmt.Sprintf("%s and %d more", strings.Join(names[:5], ", "), n)
	}
	return fmt.Sprintf("%d screen(s) are shown only by the code of your local packages or frameworks, which can't see the SDK, so they aren't tracked: %s. To track one, add AppStorys_iOS to its package and .trackAppStorysScreen to the view", len(names), list)
}

// checkScreensSwift reports one row per screen.
//
// Unlike Android, iOS has no per-screen overlay host — the spec wants one
// .withAppStorysOverlays() on the root view — so the overlay column
// reflects whether the app has a host at all, not whether this screen's
// own file does.
func checkScreensSwift(screens []swiftScreen, overlayAppWide bool) []DoctorResult {
	var results []DoctorResult
	for _, s := range screens {
		r := DoctorResult{Check: "screen", Screen: s.Class.Name, File: s.Class.File, Line: s.Class.Line, TrackedAs: "-", Overlay: "missing", Status: "pass", ScreenBy: s.By}
		if s.Package {
			r.File, r.Line = s.Shown[0].File, s.Shown[0].Line
		}
		switch {
		case s.Tracked != nil && s.Tracked.Dynamic:
			r.TrackedAs = "<dynamic>"
		case s.Tracked != nil && s.Tracked.Name != "":
			r.TrackedAs = s.Tracked.Name
		}
		if overlayAppWide {
			r.Overlay = "root"
		}
		switch {
		case s.Tracked == nil:
			r.Status = "fail: not tracked"
		case len(s.Missing) > 0:
			r.Status = fmt.Sprintf("fail: not tracked where %s:%d shows it", s.Missing[0].File, s.Missing[0].Line)
		case !overlayAppWide:
			r.Status = "fail: no overlay host"
		}
		results = append(results, r)
	}
	return results
}

// checkOverlayHostSwift reports the app-wide overlay host. iOS has no
// per-screen host: the spec wants exactly one .withAppStorysOverlays() on
// the root view (or attachOverlaysToKeyWindow() on the key window).
func checkOverlayHostSwift(sites []extract.CallSite) DoctorResult {
	var hosts []extract.CallSite
	for _, s := range sites {
		if s.Kind == "overlay-host" {
			hosts = append(hosts, s)
		}
	}
	switch {
	case len(hosts) == 0:
		return DoctorResult{Check: "overlay-host", Screen: "-", File: "-", Overlay: "missing",
			Status: "fail: no .withAppStorysOverlays() / attachOverlaysToKeyWindow() found"}
	case len(hosts) > 1:
		return DoctorResult{Check: "overlay-host", Screen: "-", File: hosts[0].File, Line: hosts[0].Line,
			Overlay: "duplicate", Status: fmt.Sprintf("warn: %d overlay hosts found; campaigns will duplicate", len(hosts))}
	default:
		return DoctorResult{Check: "overlay-host", Screen: "-", File: hosts[0].File, Line: hosts[0].Line,
			Overlay: "root", Status: "pass"}
	}
}

// enclosingType returns the type part of an Enclosing value like
// "CartViewController.viewDidAppear", or "" for a bare function.
func enclosingType(enclosing string) string {
	if i := strings.LastIndex(enclosing, "."); i >= 0 {
		return enclosing[:i]
	}
	return ""
}

// isViewController reports whether c is a screen: a class whose
// supertypes reach UIViewController, excluding container controllers.
func isViewController(c swift.ClassInfo, classes []swift.ClassInfo) bool {
	seen := map[string]bool{}
	for _, sup := range c.Supertypes {
		if containerControllers[sup] {
			return false
		}
	}
	// Walk the supertype chain (best effort — the direct supertype may
	// itself be an app class that extends UIViewController).
	queue := append([]string(nil), c.Supertypes...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		if name == "UIViewController" {
			return true
		}
		if containerControllers[name] {
			return false
		}
		for next := range supertypesOf(classes, name) {
			queue = append(queue, next)
		}
	}
	return false
}

func supertypesOf(classes []swift.ClassInfo, name string) map[string]bool {
	out := map[string]bool{}
	for _, c := range classes {
		if c.Name == name {
			for _, s := range c.Supertypes {
				out[s] = true
			}
		}
	}
	return out
}

// splitEnclosing splits "Type.func" into its parts, tolerating a bare
// function or bare type.
func splitEnclosing(enclosing string) (typeName, funcName string) {
	if enclosing == "" {
		return "", ""
	}
	if i := strings.LastIndex(enclosing, "."); i >= 0 {
		return enclosing[:i], enclosing[i+1:]
	}
	// A bare name is a function (enclosingName prefers funcName alone).
	return "", enclosing
}

func allSwiftClasses(app *App) ([]swift.ClassInfo, error) {
	files, err := sourceFiles(app, project.IOS)
	if err != nil {
		return nil, err
	}

	pool, err := parse.NewPool(swift.Language(), 0)
	if err != nil {
		return nil, fmt.Errorf("starting parser pool: %w", err)
	}
	defer pool.Close()

	var classes []swift.ClassInfo
	for _, rel := range files {
		if filepath.Ext(rel) != ".swift" {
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
		classes = append(classes, swift.Classes(tree, data, rel)...)
		tree.Close()
	}
	return classes, nil
}
