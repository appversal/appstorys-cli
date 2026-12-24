package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/project"
)

// rnScreen is one screen the app registers, with its component resolved.
type rnScreen struct {
	Name     string // the name campaigns target; "" when the source doesn't settle it
	NameExpr string // the name's source text when Name is ""
	File     string // where it's registered
	Line     int
	Via      string
	CompName string // the component as the registration names it
	Comp     *rnComponent
	Guess    bool // see ts.Route
}

// label is what reports call the screen.
func (s rnScreen) label() string {
	switch {
	case s.Name != "":
		return s.Name
	case s.Comp != nil && s.Comp.Name != "":
		return s.Comp.Name
	}
	return s.CompName
}

// rnInventory is what doctor, init, integrate and status need to know about a
// React Native app, gathered once.
type rnInventory struct {
	Index   *rnIndex
	Files   []string
	Screens []rnScreen
	// Unused are the screens left out because the app never loads the file that
	// registers them.
	Unused  []rnScreen
	Root    rnRoot
	RootErr error
}

func (inv rnInventory) close() { inv.Index.close() }

func reactNativeInventory(app *App) (rnInventory, error) {
	adapter, _ := project.ByPlatform(project.ReactNative)
	files, err := adapter.Files(app.Root)
	if err != nil {
		return rnInventory{}, fmt.Errorf("listing files: %w", err)
	}
	x, err := newRNIndex(app.Root)
	if err != nil {
		return rnInventory{}, err
	}
	inv := rnInventory{Index: x, Files: files}
	inv.Root, inv.RootErr = x.findRoot(files, app.Config.Init)
	if inv.RootErr == nil {
		x.unused = x.findUnused(files, inv.Root.Mod.File)
	}
	inv.Screens, inv.Unused = x.screens(app, files)
	return inv, nil
}

func rnRouteHelpers(app *App) (helpers []ts.RouteHelper, tables []ts.RouteTable) {
	for _, h := range app.Config.Screens.RouteHelpers {
		rh := ts.RouteHelper{Call: h.Call, Component: ts.ArgPointer{Pos: h.WidgetArg.Position, Name: h.WidgetArg.Named}}
		if h.WidgetArg.Path != "" {
			rh.Component.Name = h.WidgetArg.Path
		}
		if h.NameArg != nil {
			rh.Name = ts.ArgPointer{Pos: h.NameArg.Position, Name: h.NameArg.Named}
			if h.NameArg.Path != "" {
				rh.Name.Name = h.NameArg.Path
			}
		}
		helpers = append(helpers, rh)
	}
	for _, t := range app.Config.Screens.RouteTables {
		tables = append(tables, ts.RouteTable{Object: t.Object, ComponentKey: t.ComponentKey})
	}
	return helpers, tables
}

// screens lists the app's screens, one per name and component, and apart from
// them those registered in files the app never loads. Navigators aren't screens:
// what they show is.
func (x *rnIndex) screens(app *App, files []string) (screens, unused []rnScreen) {
	helpers, tables := rnRouteHelpers(app)
	needles := []string{".Screen", "Navigator", "Navigation.registerComponent", "setLazyComponentRegistrator", "screen:"}
	configured := map[string]bool{} // what the config names is meant, loaded or not
	for _, h := range helpers {
		needles = append(needles, h.Call)
		configured[h.Call] = true
	}
	for _, t := range tables {
		needles = append(needles, t.Object)
		configured[t.Object] = true
	}
	mods := x.modulesWith(files, needles)

	oldRouter := x.depends("react-navigation")
	seen := map[string]bool{}
	leftOut := map[string]rnScreen{}
	add := func(s rnScreen) {
		switch {
		case s.Comp != nil && s.Comp.Navigator:
			return
		case s.Comp != nil && !project.IsReactNativeAppFile(s.Comp.Mod.File):
			return // a .web component: it never shows on a phone
		case s.Comp == nil && s.Guess && !(oldRouter && strings.HasSuffix(s.Via, "Navigator")):
			return
		}
		cfg := app.Config.Screens
		comp := s.CompName
		if s.Comp != nil && s.Comp.Name != "" {
			comp = s.Comp.Name
		}
		for _, n := range []string{comp, s.CompName} {
			if name, ok := cfg.Names[n]; ok && n != "" {
				s.Name, s.NameExpr = name, ""
			}
		}
		if slices.Contains(cfg.Ignore, comp) || slices.Contains(cfg.Ignore, s.CompName) || (s.Name != "" && slices.Contains(cfg.Ignore, s.Name)) {
			return
		}
		key := s.Name + "\x00" + s.NameExpr + "\x00" + s.CompName
		if s.Comp != nil {
			key = fmt.Sprintf("%s\x00%s\x00%s\x00%d", s.Name, s.NameExpr, s.Comp.Mod.File, s.Comp.Node.StartByte())
		}
		if seen[key] {
			return
		}
		if x.unused[s.File] && s.Via != "screens.extra" && !configured[s.Via] {
			leftOut[key] = s
			return
		}
		seen[key] = true
		screens = append(screens, s)
	}
	expoDir := x.expoRouterDir(files)
	// Each platform can load a different file for the same import.
	for _, platform := range []string{"ios", "android"} {
		x.platform = platform
		for _, m := range mods {
			if strings.Contains(path.Base(m.File), "."+otherPlatform(platform)+".") {
				continue
			}
			var found []rnScreen
			for _, r := range ts.Routes(m, helpers, tables) {
				found = append(found, x.expand(m, r, 0)...)
			}
			isMap := slices.ContainsFunc(found, func(s rnScreen) bool { return s.Via == ts.ViaScreenMap && s.Comp != nil })
			for _, s := range found {
				s.Guess = s.Guess && !(isMap && s.Via == ts.ViaScreenMap)
				add(s)
			}
		}
		if expoDir != "" {
			for _, s := range x.expoScreens(files, expoDir) {
				add(s)
			}
		}
	}
	x.platform = "ios"
	for _, name := range app.Config.Screens.Extra {
		for _, c := range x.exportedComponents(files, name) {
			add(rnScreen{Name: name, File: c.Mod.File, Line: c.line(), Via: "screens.extra", CompName: name, Comp: &c})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(leftOut)) {
		if !seen[key] {
			unused = append(unused, leftOut[key])
		}
	}
	return dropUnresolvedTwins(screens), dropUnresolvedTwins(unused)
}

// expand resolves one registration: a screen, or for a spread each entry of the
// object it names.
func (x *rnIndex) expand(m *ts.Module, r ts.Route, hops int) []rnScreen {
	if !r.Spread {
		return []rnScreen{x.screen(m, r)}
	}
	v, ok := x.value(m, r.Component, 0)
	if !ok || v.Node == nil || hops > rnMaxHops {
		return nil
	}
	var out []rnScreen
	if v.Node.Kind() == "ternary_expression" { // `...(TRUCKS ? { Trucks } : {})`
		for _, side := range []string{"consequence", "alternative"} {
			r.Component = v.Node.ChildByFieldName(side)
			out = append(out, x.expand(v.Mod, r, hops+1)...)
		}
		return out
	}
	if v.Node.Kind() != "object" {
		return nil
	}
	for _, e := range ts.EntryRoutes(v.Mod, v.Node, r.Via) {
		e.Guess = r.Guess
		out = append(out, x.expand(v.Mod, e, hops+1)...)
	}
	return out
}

// dropUnresolvedTwins removes a row whose component wasn't found on one
// platform when the same registration resolved on the other.
func dropUnresolvedTwins(in []rnScreen) []rnScreen {
	found := map[string]bool{}
	for _, s := range in {
		if s.Comp != nil {
			found[s.Name+"\x00"+s.CompName] = true
		}
	}
	out := in[:0]
	for _, s := range in {
		if s.Comp == nil && found[s.Name+"\x00"+s.CompName] {
			continue
		}
		out = append(out, s)
	}
	return out
}

func otherPlatform(p string) string {
	if p == "ios" {
		return "android"
	}
	return "ios"
}

func (x *rnIndex) screen(m *ts.Module, r ts.Route) rnScreen {
	s := rnScreen{Name: r.Name, File: m.File, Line: r.Line, Via: r.Via, Guess: r.Guess, CompName: componentLabel(m, r.Component)}
	if s.Name == "" && r.NameNode != nil {
		if v, ok := x.stringValue(m, r.NameNode, 0); ok {
			s.Name = v
		} else {
			s.NameExpr = m.Text(r.NameNode)
		}
	}
	n := r.Component
	if v, ok := x.value(m, n, 0); ok && v.Node != nil {
		switch {
		case r.Loader && ts.IsFunction(v.Node):
			m, n = v.Mod, ts.LazyValue(v.Node, v.Mod.Src)
		case v.Node.Kind() == "object": // `export const Boot = { screen: BootScreen }`
			if screen := ts.ScreenOf(v.Node, v.Mod.Src); screen != nil {
				m, n = v.Mod, screen
			}
		}
	}
	if c, ok := x.component(m, n, 0); ok {
		s.Comp = &c
	}
	return s
}

// componentLabel is the component's name as written at its registration.
func componentLabel(m *ts.Module, n *sitter.Node) string {
	n = ts.Unwrap(n)
	switch n.Kind() {
	case "identifier", "member_expression", "shorthand_property_identifier":
		return m.Text(n)
	}
	last := ""
	ts.Walk(n, func(c *sitter.Node) bool { // withX(require('@screens/about').default)
		if s := ts.RequireSpec(c, m.Src); s != "" {
			last = path.Base(s)
		} else if last == "" && c.Kind() == "identifier" && m.Text(c)[0] >= 'A' && m.Text(c)[0] <= 'Z' {
			last = m.Text(c)
		}
		return true
	})
	if last == "" {
		return "(inline)"
	}
	return last
}

// exportedComponents finds the components called name, for screens.extra.
func (x *rnIndex) exportedComponents(files []string, name string) []rnComponent {
	var out []rnComponent
	for _, m := range x.modulesWith(files, []string{name}) {
		d, ok := m.Decls[name]
		if !ok {
			continue
		}
		if c, ok := x.component(m, d, 0); ok {
			c.Name = name
			out = append(out, c)
		}
	}
	return out
}

func rnPackageJSON(dir string) (p struct {
	Main            string            `json:"main"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}) {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err == nil {
		_ = json.Unmarshal(data, &p)
	}
	return p
}

func (x *rnIndex) depends(pkg string) bool {
	p := rnPackageJSON(x.root)
	return p.Dependencies[pkg] != "" || p.DevDependencies[pkg] != ""
}

// expoRouterDir is the directory whose files are Expo Router's routes: the one
// the app passes to require.context itself, else app/ or src/app/. "" when the
// app doesn't use Expo Router.
func (x *rnIndex) expoRouterDir(files []string) string {
	if !x.depends("expo-router") {
		return ""
	}
	hasRoutes := func(dir string) bool {
		for _, f := range files {
			if path.Dir(f) == dir && (rnLayout.MatchString(path.Base(f)) || strings.HasPrefix(path.Base(f), "index.")) {
				return true
			}
		}
		return false
	}
	for _, m := range x.modulesWith(files, []string{"require.context"}) {
		if dir := ts.RequireContextDir(m); dir != "" {
			if d := path.Join(path.Dir(m.File), dir); hasRoutes(d) {
				return d
			}
		}
	}
	for _, d := range []string{"app", "src/app"} {
		if hasRoutes(d) {
			return d
		}
	}
	return ""
}

var (
	rnLayout     = regexp.MustCompile(`^_layout\.(tsx|ts|jsx|js)$`)
	rnRouteGroup = regexp.MustCompile(`^\(.*\)$`)
)

// expoScreens lists Expo Router's routes: every file under dir, other than
// layouts and `+` files, is a screen. Its name is its URL (`/feed/[id]`), the
// route groups' folders left out as Expo leaves them out; two files that share a
// URL keep their groups, so each name is one screen.
func (x *rnIndex) expoScreens(files []string, dir string) []rnScreen {
	type route struct{ file, url, full string }
	var routes []route
	count := map[string]int{}
	for _, f := range files {
		rel, ok := strings.CutPrefix(f, dir+"/")
		if !ok || strings.HasPrefix(path.Base(f), "+") || strings.HasPrefix(path.Base(f), "_") {
			continue
		}
		if strings.Contains(path.Base(f), "."+otherPlatform(x.platform)+".") {
			continue
		}
		rel = rnSourceExt.ReplaceAllString(rel, "")
		rel = strings.TrimSuffix(strings.TrimSuffix(rel, "."+x.platform), ".native")
		var url, full []string
		for _, seg := range strings.Split(rel, "/") {
			if seg == "index" {
				continue
			}
			full = append(full, seg)
			if !rnRouteGroup.MatchString(seg) {
				url = append(url, seg)
			}
		}
		r := route{f, "/" + strings.Join(url, "/"), "/" + strings.Join(full, "/")}
		count[r.url]++
		routes = append(routes, r)
	}
	var out []rnScreen
	for _, r := range routes {
		m := x.module(r.file)
		if m == nil {
			continue
		}
		name := r.url
		if count[r.url] > 1 {
			name = r.full
		}
		s := rnScreen{Name: name, File: r.file, Line: 1, Via: "expo-router", CompName: "default export"}
		if _, ok := m.Exports["default"]; !ok {
			continue // not a route: Expo ignores a file with no default export
		}
		if v, ok := x.exported(m, "default", 0); ok && v.Node != nil {
			if c, ok := x.component(v.Mod, v.Node, 0); ok {
				if c.Name == "" {
					c.Name = v.Name
				}
				if onlyRedirects(c) {
					continue
				}
				s.Comp, s.CompName = &c, c.Name
			}
		}
		out = append(out, s)
	}
	return out
}

// onlyRedirects reports whether every value c returns is a <Redirect>, which
// shows nothing.
func onlyRedirects(c rnComponent) bool {
	fn := ts.RenderFunc(c.Node, c.Mod.Src)
	if fn == nil {
		return false
	}
	rets := ts.ReturnedExprs(fn, c.Mod.Src)
	for _, r := range rets {
		if v := ts.Unwrap(r); !ts.IsJSX(v) || ts.JSXName(v, c.Mod.Src) != "Redirect" {
			return false
		}
	}
	return len(rets) > 0
}

// rnRoot is where the app starts, and so where init goes.
type rnRoot struct {
	Mod *ts.Module
	// Component is the root component, or nil when the app starts in Func.
	Component *rnComponent
	Func      *sitter.Node
	Name      string // for messages
}

func (r rnRoot) node() *sitter.Node {
	if r.Component != nil {
		return r.Component.Node
	}
	return r.Func
}

// rnNotTheApp matches a registration that isn't the app itself: a share or
// action extension, a home-screen widget, Storybook.
var rnNotTheApp = regexp.MustCompile(`(?i)share([^d]|$)|extension|storybook|widget|bubble|headless|carplay|androidauto`)

// findRoot finds the app's entry point:
//
//  1. init.entry, when set.
//  2. Expo Router: the root _layout.
//  3. Otherwise what the entry file (package.json's main, or index.js) and the
//     files it loads register with AppRegistry or Expo's registerRootComponent,
//     leaving out extensions, widgets and Storybook.
//  4. react-native-navigation: the app-launched listener, since such an app
//     registers no root component.
func (x *rnIndex) findRoot(files []string, cfg config.InitConfig) (rnRoot, error) {
	if cfg.Entry != "" {
		return x.entryNamed(files, cfg.Entry)
	}
	if dir := x.expoRouterDir(files); dir != "" {
		for _, ext := range []string{"tsx", "jsx", "js", "ts"} {
			m := x.moduleIfFile(path.Join(dir, "_layout."+ext))
			if m == nil {
				continue
			}
			if v, ok := x.exported(m, "default", 0); ok && v.Node != nil {
				if c, ok := x.component(v.Mod, v.Node, 0); ok {
					return rnRoot{Mod: c.Mod, Component: &c, Name: c.Name}, nil
				}
			}
			return rnRoot{}, unsupported("couldn't read the root layout %s: set init.entry in .appstorys-cli.yaml to the component to initialize in", m.File)
		}
		return rnRoot{}, unsupported("this Expo Router app has no root layout: create %s/_layout.tsx, then run init again", dir)
	}

	entry := x.entryFile()
	visited := map[string]bool{}
	var regs, others []rnRoot
	var listener rnRoot
	unread := ""
	var visit func(file string, depth int)
	visit = func(file string, depth int) {
		if file == "" || visited[file] || strings.Contains(file, "node_modules/") {
			return
		}
		visited[file] = true
		m := x.module(file)
		if m == nil {
			return
		}
		if fn := ts.LaunchedListener(m); fn != nil && listener.Mod == nil {
			if v, ok := x.value(m, fn, 0); ok && v.Node != nil && ts.IsFunction(v.Node) {
				listener = rnRoot{Mod: v.Mod, Func: v.Node, Name: "the app-launched listener"}
			}
		}
		for _, r := range ts.Registrations(m) {
			c, ok := x.component(m, r.Component, 0)
			if !ok {
				unread = fmt.Sprintf("%s (registered at %s:%d)", componentLabel(m, r.Component), m.File, r.Line)
				continue
			}
			if rnNotTheApp.MatchString(r.Name) || rnNotTheApp.MatchString(c.Mod.File) || rnNotTheApp.MatchString(c.Name) {
				others = append(others, rnRoot{Mod: c.Mod, Component: &c, Name: c.Name})
				continue
			}
			regs = append(regs, rnRoot{Mod: c.Mod, Component: &c, Name: c.Name})
		}
		if depth > 0 {
			for _, spec := range ts.ModuleRefs(m) {
				if len(regs) == 0 {
					visit(x.file(file, spec), depth-1)
				}
			}
		}
	}
	visit(entry, 2)
	if len(regs) == 0 && listener.Mod == nil {
		for _, m := range x.modulesWith(files, []string{"registerComponent", "registerRootComponent", "registerAppLaunchedListener"}) {
			visit(m.File, 0)
		}
	}
	switch {
	case listener.Mod != nil:
		return listener, nil
	case len(regs) > 0:
		return regs[0], nil
	case unread == "" && len(others) == 1:
		return others[0], nil // the only registration there is, whatever it's called
	case unread != "":
		return rnRoot{}, unsupported("couldn't find the source of the root component %s: set init.entry in .appstorys-cli.yaml to the component to initialize in", unread)
	}
	if m := x.moduleIfFile(x.source("App")); m != nil && x.depends("expo") {
		// Expo's default entry registers App's default export itself.
		if v, ok := x.exported(m, "default", 0); ok && v.Node != nil {
			if c, ok := x.component(v.Mod, v.Node, 0); ok {
				return rnRoot{Mod: c.Mod, Component: &c, Name: c.Name}, nil
			}
		}
	}
	return rnRoot{}, unsupported("no root component found (AppRegistry.registerComponent, registerRootComponent, an Expo Router layout, or react-native-navigation's app-launched listener): set init.entry in .appstorys-cli.yaml to the component or function to initialize in")
}

func unsupported(format string, args ...any) error {
	return &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(format, args...)}
}

func (x *rnIndex) moduleIfFile(rel string) *ts.Module {
	if rel == "" || !x.isFile(rel) {
		return nil
	}
	return x.module(rel)
}

func (x *rnIndex) entryFile() string {
	if main := rnPackageJSON(x.root).Main; main != "" && !strings.HasPrefix(main, "expo") && !strings.Contains(main, "node_modules") {
		if f := x.source(path.Clean(main)); f != "" {
			return f
		}
	}
	return x.source("index")
}

// entryNamed finds the component or function called name for init.entry.
func (x *rnIndex) entryNamed(files []string, name string) (rnRoot, error) {
	var found []rnRoot
	for _, m := range x.modulesWith(files, []string{name}) {
		d, ok := m.Decls[name]
		if !ok {
			continue
		}
		if c, ok := x.component(m, d, 0); ok && !c.Navigator || ok && ts.IsFunction(c.Node) {
			found = append(found, rnRoot{Mod: c.Mod, Component: &c, Name: name})
		} else if v, ok := x.value(m, d, 0); ok && v.Node != nil && ts.IsFunction(v.Node) {
			found = append(found, rnRoot{Mod: v.Mod, Func: v.Node, Name: name})
		}
	}
	if len(found) == 0 {
		return rnRoot{}, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("init.entry: no component or function named %s found", name)}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Mod.File < found[j].Mod.File })
	for _, f := range found[1:] {
		if f.node().Id() != found[0].node().Id() {
			return rnRoot{}, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("init.entry: %s is declared in both %s and %s; rename one or initialize by hand", name, found[0].Mod.File, f.Mod.File)}
		}
	}
	return found[0], nil
}

// siteIn reports whether s is inside node of file.
func siteIn(s extract.CallSite, file string, node *sitter.Node) bool {
	return s.File == file && s.Line >= int(node.StartPosition().Row)+1 && s.Line <= int(node.EndPosition().Row)+1
}

// screenSites are the calls of kind in c, or in the project component that is
// the root of what c returns (a route file that only renders its screen).
func (x *rnIndex) screenSites(sites []extract.CallSite, c rnComponent, kind string) []extract.CallSite {
	var out []extract.CallSite
	collect := func(c rnComponent) {
		for _, s := range sites {
			if s.Kind == kind && siteIn(s, c.Mod.File, c.Node) {
				out = append(out, s)
			}
		}
	}
	collect(c)
	if len(out) > 0 {
		return out
	}
	if fn := ts.RenderFunc(c.Node, c.Mod.Src); fn != nil {
		for _, r := range ts.ReturnedExprs(fn, c.Mod.Src) {
			if root := ts.Unwrap(r); ts.IsJSX(root) {
				if inner, ok := x.element(c.Mod, root, 0); ok && inner.Node.Id() != c.Node.Id() {
					collect(inner)
				}
			}
		}
	}
	return out
}
