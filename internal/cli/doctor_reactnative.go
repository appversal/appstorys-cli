package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/project"
)

// doctorReactNative checks a React Native app: init where the app starts (see
// findRoot), a working SDK import and init call, and tracking plus an overlay
// host for every screen it registers (see rnIndex.screens).
//
// Tracking is looked for in the screen component's own source, so two screens
// in one file are told apart.
func doctorReactNative(app *App, sites []extract.CallSite) ([]DoctorResult, error) {
	inv, err := reactNativeInventory(app)
	if err != nil {
		return nil, err
	}
	defer inv.close()
	results := []DoctorResult{checkReactNativeInit(sites, inv)}
	usage, err := checkReactNativeUsage(app, sites, inv)
	if err != nil {
		return nil, err
	}
	results = append(results, usage...)
	if c := reactNativeRequirements(app.Root); c.Status == CheckFail {
		results = append(results, DoctorResult{Check: "requirements", Screen: "-", File: "package.json", TrackedAs: "-", Overlay: "-", Status: "fail: " + c.Reason})
	}
	results = append(results, checkReactNativeScreens(sites, inv)...)
	for _, u := range inv.Unread {
		results = append(results, DoctorResult{Check: rnUnreadCheck, Screen: "-", File: u.File, Line: u.Line, TrackedAs: "-", Overlay: "-", Status: "warn: " + u.problem(), Note: u.fix()})
	}
	if len(inv.Unused) > 0 {
		results = append(results, DoctorResult{Check: rnUnusedCheck, Screen: "-", File: "-", TrackedAs: "-", Overlay: "-", Status: "info: " + unusedNote(inv.Unused)})
	}
	return results, nil
}

const (
	rnUnusedCheck = "unused-screens"
	rnUnreadCheck = "unread-screens"

	// rnInnerOverlay is the Overlay of a page whose inner screens host them.
	rnInnerOverlay = "inner"
)

// unusedNote says which screens were left out, by the files registering them.
func unusedNote(unused []rnScreen) string {
	var files []string
	for _, s := range unused {
		if !slices.Contains(files, s.File) {
			files = append(files, s.File)
		}
	}
	slices.Sort(files)
	list := strings.Join(files[:min(3, len(files))], ", ")
	if n := len(files) - 3; n > 0 {
		list += fmt.Sprintf(", and %d more", n)
	}
	return fmt.Sprintf("%d screen(s) in files the app never loads were left out (%s); list one under screens.extra to include it", len(unused), list)
}

func checkReactNativeInit(sites []extract.CallSite, inv rnInventory) DoctorResult {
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
	row := DoctorResult{Check: "init", Screen: "-", File: site.File, Line: site.Line, Status: "pass"}
	switch {
	case inv.RootErr != nil:
		row.Status = "warn: heuristic: " + inv.RootErr.Error()
	case !siteIn(site, inv.Root.Mod.File, inv.Root.node()):
		in := site.Enclosing
		if in == "" {
			in = "no component"
		}
		row.Status = fmt.Sprintf("fail: init is in %s, not in %s (%s), where the app starts", in, inv.Root.Name, inv.Root.Mod.File)
	}
	return row
}

var rnReceiverUse = regexp.MustCompile(`\bAppStorys\s*\.`)

// checkReactNativeUsage finds what would stop the app compiling or the SDK
// starting: AppStorys used without a working import, and an init call that
// doesn't fit the SDK version the app resolves.
func checkReactNativeUsage(app *App, sites []extract.CallSite, inv rnInventory) ([]DoctorResult, error) {
	var out []DoctorResult
	checked := map[string]bool{}
	for _, s := range sites {
		if s.Kind == "tag" || !strings.HasPrefix(s.Via, "AppStorys.") || checked[s.File] {
			continue
		}
		checked[s.File] = true
		m := inv.Index.module(s.File)
		if m == nil {
			continue
		}
		row := DoctorResult{Check: "sdk-import", Screen: "-", File: s.File, Line: s.Line, TrackedAs: "-", Overlay: "-"}
		if !rnReceiverUse.Match(m.Src) { // reached under another name, or through the config's receivers
			for _, ref := range m.Imports {
				if ref.Spec == reactNativePackage && ref.Name == "default" && !ref.Type {
					row.Status = "fail: the SDK has no default export: write `import { AppStorys } from '" + reactNativePackage + "'`"
					out = append(out, row)
					break
				}
			}
			continue
		}
		ref, imported := m.Imports["AppStorys"]
		_, declared := m.Decls["AppStorys"]
		switch {
		case !imported && !declared:
			row.Status = "fail: AppStorys isn't imported in " + s.File
		case imported && ref.Spec == reactNativePackage && ref.Name == "default":
			row.Status = "fail: the SDK has no default export: write `import { AppStorys } from '" + reactNativePackage + "'`"
		case imported && ref.Type:
			row.Status = "fail: AppStorys is imported as a type only"
		default:
			continue
		}
		out = append(out, row)
	}

	version, _, err := reactNativeSDKVersion(app.Root)
	if err != nil {
		return nil, err
	}
	for _, s := range sites {
		if s.Kind != "init" {
			continue
		}
		m := inv.Index.module(s.File)
		if m == nil {
			continue
		}
		call := callAt(m, s)
		if call == nil {
			continue
		}
		row := DoctorResult{Check: "init-arguments", Screen: "-", File: s.File, Line: s.Line, TrackedAs: "-", Overlay: "-"}
		args := ts.CallArgs(call)
		want, need := "initialize(appId, accountId, userId?)", 2
		if apiKeyInit(version) {
			want, need = "initialize(apiKey, userId?)", 1
		}
		if len(args) < need {
			row.Status = fmt.Sprintf("fail: SDK %s takes %s, but the call passes %d argument(s)", normalizeVersion(version), want, len(args))
			out = append(out, row)
			continue
		}
		var texts []string
		for _, a := range args {
			texts = append(texts, m.Text(a))
		}
		if passesIDs(project.ReactNative, version, texts) {
			row.Status = fmt.Sprintf("fail: SDK %s takes %s, but the call passes the app and account ids older versions took", normalizeVersion(version), want)
			out = append(out, row)
			continue
		}
		for _, a := range args {
			if a.Kind() != "identifier" || m.Text(a) == "undefined" {
				continue
			}
			name := m.Text(a)
			if len(regexp.MustCompile(`\b`+regexp.QuoteMeta(name)+`\b`).FindAllIndex(m.Src, 2)) < 2 {
				row.Status = fmt.Sprintf("fail: %s isn't defined in %s", name, s.File)
				out = append(out, row)
				break
			}
		}
	}
	return out, nil
}

// callAt is the call or JSX element s was read from.
func callAt(m *ts.Module, s extract.CallSite) *sitter.Node {
	var found *sitter.Node
	ts.Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		p := n.StartPosition()
		if int(p.Row)+1 == s.Line && int(p.Column)+1 == s.Col {
			switch n.Kind() {
			case "call_expression", "jsx_opening_element", "jsx_self_closing_element":
				if found == nil {
					found = n
				}
			}
		}
		return found == nil && int(p.Row) < s.Line && int(n.EndPosition().Row)+1 >= s.Line
	})
	return found
}

func checkReactNativeScreens(sites []extract.CallSite, inv rnInventory) []DoctorResult {
	var results []DoctorResult
	names := inv.namesByComponent()
	for _, s := range inv.Screens {
		if s.Comp == nil {
			results = append(results, DoctorResult{
				Check: "screen", Screen: s.label(), File: "-", TrackedAs: "-", Overlay: "-",
				Status: fmt.Sprintf("warn: heuristic: couldn't find the source of %s, registered at %s:%d", s.CompName, s.File, s.Line),
			})
			continue
		}
		row := DoctorResult{Check: "screen", Screen: s.label(), File: s.Comp.Mod.File, Line: s.Comp.line(), TrackedAs: "-", Overlay: "missing", Status: "pass"}
		if tracked := inv.Index.screenSites(sites, *s.Comp, "screen"); len(tracked) > 0 {
			row.TrackedAs = tracked[0].Name
			if tracked[0].Dynamic {
				row.TrackedAs = "<dynamic>"
			}
		}
		if len(inv.Index.screenSites(sites, *s.Comp, "overlay-host")) > 0 {
			row.Overlay = "root"
		}
		if len(s.Inner) > 0 && row.Overlay == "missing" {
			row.Overlay = rnInnerOverlay
		}
		switch {
		case row.TrackedAs == "-" && row.Overlay == rnInnerOverlay:
			row.Status = "warn: not tracked: it shows other screens inside it"
			row.Note = wrapProblem(s, names)
		case row.TrackedAs == "-":
			row.Status = "fail: not tracked"
			row.Note = wrapProblem(s, names)
		case row.Overlay == "missing":
			row.Status = "fail: no overlay host"
		}
		results = append(results, row)
	}
	return results
}

func (s rnScreen) compKey() string {
	return fmt.Sprintf("%s\x00%d", s.Comp.Mod.File, s.Comp.Node.StartByte())
}

// namesByComponent lists the screen names each component is registered under.
func (inv rnInventory) namesByComponent() map[string][]string {
	out := map[string][]string{}
	for _, s := range inv.Screens {
		if s.Comp == nil {
			continue
		}
		if n := s.label(); !slices.Contains(out[s.compKey()], n) {
			out[s.compKey()] = append(out[s.compKey()], n)
		}
	}
	return out
}

// wrapProblem says why integrate can't wrap s, or "" when it can. names is
// namesByComponent.
func wrapProblem(s rnScreen, names map[string][]string) string {
	if s.Comp == nil {
		return "its source wasn't found"
	}
	file := s.Comp.Mod.File
	if n := names[s.compKey()]; len(n) > 1 {
		list := strings.Join(n[:min(3, len(n))], ", ")
		if len(n) > 3 {
			list += ", ..."
		}
		return fmt.Sprintf("%s is registered under %d names (%s), so one name in its source would be wrong for the others: pass the route's name (`<AppStorys.Screen name={route.name}>`), or set one under screens.names", s.Comp.Name, len(n), list)
	}
	if len(s.Inner) > 0 {
		list := strings.Join(s.Inner[:min(3, len(s.Inner))], ", ")
		if len(s.Inner) > 3 {
			list += ", ..."
		}
		return fmt.Sprintf("it shows other screens inside it (%s), and an AppStorys.Screen around them would show their campaigns twice: to target the page itself call AppStorys.trackScreen(%q) when it opens, or list it under screens.ignore", list, s.label())
	}
	if s.Name == "" {
		why := "it's registered without a name"
		if s.NameExpr != "" {
			why = "its name `" + s.Shown + "` isn't settled by the source"
		}
		return why + ": set it under screens.names as " + s.label() + ": <name>"
	}
	if strings.HasPrefix(file, "../") {
		return "its source is in another package (" + file + "), which integrate doesn't edit"
	}
	if strings.HasSuffix(file, ".ts") {
		return file + " can't hold JSX"
	}
	fn := ts.RenderFunc(s.Comp.Node, s.Comp.Mod.Src)
	if fn == nil {
		return "the class has no render method of its own"
	}
	if len(ts.ReturnedExprs(fn, s.Comp.Mod.Src)) == 0 {
		return "it returns nothing to wrap"
	}
	return ""
}
