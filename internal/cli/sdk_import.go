package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/lang/kotlin"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/rules"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// This file finds Android, iOS and Flutter files that call AppStorys and can't
// see it, which don't compile. A name can also come from a re-export, an alias
// or a wildcard import: those are followed where the source has them, and where
// it doesn't the file is reported as one the CLI couldn't check. React Native
// has its own check.

const sdkName = "AppStorys"

// sdkVisibility is whether a file sees the SDK.
type sdkVisibility int

const (
	sdkUnseen sdkVisibility = iota
	sdkSeen
	sdkUnsure
)

// checkSDKImports is a failing row for each file that calls AppStorys without
// importing it, and an info row for the files it can't tell about.
func checkSDKImports(app *App, p project.Platform, sites []extract.CallSite) ([]DoctorResult, error) {
	if p == project.ReactNative || len(sites) == 0 {
		return nil, nil
	}
	all, err := allSourceFiles(app, p)
	if err != nil {
		return nil, err
	}
	files := slices.DeleteFunc(slices.Clone(all), func(f string) bool { return !selected(app, f) })
	uses := map[string]int{} // the line of the first call that names AppStorys
	err = eachCall(app.Root, p, files, func(file string, c extract.CallExpr, src []byte) {
		if len(c.Parts) < 2 || c.Parts[0] != sdkName || c.Node == nil {
			return
		}
		if p == project.Flutter && !bytes.HasPrefix(src[c.Node.StartByte():], []byte(sdkName)) {
			return // sdk.AppStorys, through an import that was found
		}
		if line := int(c.Node.StartPosition().Row) + 1; uses[file] == 0 || line < uses[file] {
			uses[file] = line
		}
	})
	if err != nil {
		return nil, err
	}

	var sees func(file string) (sdkVisibility, error)
	switch p {
	case project.IOS:
		sees, err = iosSDKVisibility(app, uses, sites)
	case project.Android:
		sees, err = androidSDKVisibility(app, all, len(uses) > 0)
	case project.Flutter:
		sees, err = flutterSDKVisibility(app, all, len(uses) > 0)
	}
	if err != nil || sees == nil {
		return nil, err
	}

	var rows []DoctorResult
	var unsure []string
	for _, f := range files {
		line, ok := uses[f]
		if !ok {
			continue
		}
		v, err := sees(f)
		if err != nil {
			return nil, err
		}
		switch v {
		case sdkUnseen:
			rows = append(rows, DoctorResult{Check: "sdk-import", Screen: "-", File: f, Line: line, TrackedAs: "-", Overlay: "-",
				Status: "fail: AppStorys isn't imported in " + f + ", so it doesn't compile"})
		case sdkUnsure:
			unsure = append(unsure, f)
		}
	}
	if len(unsure) > 0 {
		more := ""
		if n := len(unsure) - 3; n > 0 {
			unsure, more = unsure[:3], fmt.Sprintf(" and %d more", n)
		}
		rows = append(rows, DoctorResult{Check: "sdk-import", Screen: "-", File: "-", TrackedAs: "-", Overlay: "-",
			Status: "info: AppStorys may reach " + strings.Join(unsure, ", ") + more + " through another module the CLI can't read, so the import wasn't checked there"})
	}
	return rows, nil
}

// declaresSDKName matches an app's own type, alias or global called AppStorys,
// which its calls then mean.
var declaresSDKName = regexp.MustCompile(`\b(?:class|struct|enum|actor|protocol|typealias|object|interface|typedef|mixin|extension type|val)\s+` + sdkName + `\b`)

// anyFile reports whether a file's text matches re.
func anyFile(root string, files []string, re *regexp.Regexp) (bool, error) {
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return false, fmt.Errorf("reading %s: %w", rel, err)
		}
		if re.Match(data) {
			return true, nil
		}
	}
	return false, nil
}

func always(v sdkVisibility) func(string) (sdkVisibility, error) {
	return func(string) (sdkVisibility, error) { return v, nil }
}

const swiftImportHead = `(?m)(?:^|;)[ \t]*(?:@?\w+(?:\([^)\n]*\))?[ \t]+)*?`

var (
	swiftSDKImport   = regexp.MustCompile(swiftImportHead + `import[ \t]+(?:(?:struct|class|enum|func|protocol|typealias|let|var)[ \t]+)?` + appStorysProductName + `\b`)
	swiftSDKReexport = regexp.MustCompile(swiftImportHead + `@_exported[ \t]+(?:\w+[ \t]+)*?import[ \t]+(?:\w+[ \t]+)?` + appStorysProductName + `\b`)
)

// iosSDKVisibility: a file needs its own import, unless one of the app's modules
// re-exports the SDK. Calls that are only modifiers (.trackAppStorysScreen) are
// found through any import in the module, so they fail when there is none: then
// uses gets the first of them.
func iosSDKVisibility(app *App, uses map[string]int, sites []extract.CallSite) (func(string) (sdkVisibility, error), error) {
	all, err := parse.Walk(app.Root, parse.WalkOptions{Include: []string{"*.swift"}})
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	all = append(all, project.IOSOutsidePackages(app.Root)...)
	if own, err := anyFile(app.Root, all, declaresSDKName); err != nil || own {
		return always(sdkSeen), err
	}
	if re, err := anyFile(app.Root, all, swiftSDKReexport); err != nil || re {
		return always(sdkSeen), err
	}
	imported, err := anyFile(app.Root, all, swiftSDKImport)
	if err != nil {
		return nil, err
	}
	if !imported {
		// With no dependency on the package either, the SDK can only come from
		// a library that wraps it.
		if dep, err := iosSDKDependency(app.Root); err != nil || !dep.Found {
			return always(sdkUnsure), err
		}
		if len(uses) == 0 {
			for _, s := range sites {
				if strings.HasPrefix(s.Via, "*.") {
					uses[s.File] = s.Line
					break
				}
			}
		}
		return always(sdkUnseen), nil
	}
	return func(file string) (sdkVisibility, error) {
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(file)))
		if err != nil {
			return sdkUnsure, fmt.Errorf("reading %s: %w", file, err)
		}
		if swiftSDKImport.Match(data) {
			return sdkSeen, nil
		}
		for _, m := range importRes[project.IOS].FindAllSubmatch(data, -1) {
			if strings.Contains(strings.ToLower(string(m[1])), "appstorys") {
				return sdkUnsure, nil // another SDK's module: sdk.other reports it
			}
		}
		return sdkUnseen, nil
	}, nil
}

// kotlinPlatformPackage matches packages a wildcard import can't bring the SDK
// from.
var kotlinPlatformPackage = regexp.MustCompile(`^(?:android|androidx|kotlin|kotlinx|java|javax|dagger|com\.google)(?:\.|$)`)

// androidSDKVisibility: a Kotlin file imports the SDK by name or by package, or
// is in a package that has it.
func androidSDKVisibility(app *App, files []string, used bool) (func(string) (sdkVisibility, error), error) {
	if !used {
		return nil, nil
	}
	m, err := symbols.LoadPlatform(string(project.Android))
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, rel := range files {
		if filepath.Ext(rel) != ".kt" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		if declaresSDKName.Match(data) {
			return always(sdkSeen), nil
		}
		if m := kotlinPackageRe.FindSubmatch(data); m != nil {
			own[string(m[1])] = true
		}
	}
	return func(file string) (sdkVisibility, error) {
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(file)))
		if err != nil {
			return sdkUnsure, fmt.Errorf("reading %s: %w", file, err)
		}
		tree, closeFn, err := parseKotlinFile(data)
		if err != nil {
			return sdkUnsure, err
		}
		defer closeFn()
		if _, _, present := kotlin.LocateImport(tree, data, m.Import); present {
			return sdkSeen, nil
		}
		_, imports := kotlin.Imports(tree, data)
		v := sdkUnseen
		for _, im := range imports {
			switch {
			case im.Alias == sdkName, im.Alias == "" && !im.Star && strings.HasSuffix(im.Path, "."+sdkName):
				return sdkSeen, nil
			case im.Star && !own[im.Path] && !kotlinPlatformPackage.MatchString(im.Path):
				v = sdkUnsure
			}
		}
		return v, nil
	}, nil
}

// flutterSDKVisibility: a Dart file sees the SDK through its library's imports
// (its own, unless it is a part), and what those export in turn.
func flutterSDKVisibility(app *App, files []string, used bool) (func(string) (sdkVisibility, error), error) {
	if !used {
		return nil, nil
	}
	if own, err := anyFile(app.Root, files, declaresSDKName); err != nil || own {
		return always(sdkSeen), err
	}
	pkg, err := pubspecName(app.Root)
	if err != nil {
		return nil, err
	}
	public := publicPackages(app.Root)

	type library struct {
		partOf     bool
		directives []dart.Directive
	}
	read := func(file string) (library, bool, error) {
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(file)))
		if err != nil {
			return library{}, false, nil // generated, or not there
		}
		pool, err := parse.NewPool(dart.Language(), 1)
		if err != nil {
			return library{}, false, err
		}
		defer pool.Close()
		tree, err := pool.Parse(context.Background(), data)
		if err != nil {
			return library{}, false, fmt.Errorf("parsing %s: %w", file, err)
		}
		defer tree.Close()
		return library{dart.PartOf(tree), dart.Directives(tree, data)}, true, nil
	}
	var visible func(file string, exports bool, seen map[string]bool) (sdkVisibility, error)
	visible = func(file string, exports bool, seen map[string]bool) (sdkVisibility, error) {
		if seen[file] {
			return sdkUnseen, nil
		}
		seen[file] = true
		lib, ok, err := read(file)
		if err != nil || !ok {
			return sdkUnsure, err
		}
		result := sdkUnseen
		for _, d := range lib.directives {
			if d.Export != exports || !d.Brings(sdkName) {
				continue
			}
			v := sdkUnseen
			name, _, _ := strings.Cut(strings.TrimPrefix(d.URI, "package:"), "/")
			switch {
			case strings.HasPrefix(d.URI, "package:"+flutterPackage+"/"):
				v = sdkSeen
			case strings.HasPrefix(d.URI, "dart:"):
			case !strings.HasPrefix(d.URI, "package:") || name == pkg:
				for _, f := range resolveDartImports([]string{d.URI}, file, pkg) {
					if v, err = visible(f, true, seen); err != nil {
						return sdkUnsure, err
					}
				}
			case !public[name]:
				v = sdkUnsure
			}
			if v == sdkSeen {
				return v, nil
			}
			if v == sdkUnsure {
				result = v
			}
		}
		return result, nil
	}
	return func(file string) (sdkVisibility, error) {
		lib, ok, err := read(file)
		if err != nil || !ok {
			return sdkUnsure, err
		}
		if lib.partOf {
			if file, err = dartLibraryOf(app.Root, file); err != nil || file == "" {
				return sdkUnsure, err
			}
		}
		return visible(file, false, map[string]bool{})
	}, nil
}

// publicPackages are the app's dependencies that are Flutter's or published on
// pub.dev, which have no AppStorys of their own. One from git, a path or a
// private host can wrap the SDK.
func publicPackages(root string) map[string]bool {
	out := map[string]bool{"flutter": true}
	data, err := os.ReadFile(filepath.Join(root, "pubspec.yaml"))
	if err != nil {
		return out
	}
	var doc struct {
		Dependencies map[string]any `yaml:"dependencies"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return out
	}
	for name, v := range doc.Dependencies {
		m, isMap := v.(map[string]any)
		out[name] = !isMap || m["sdk"] != nil || len(m) == 1 && m["version"] != nil
	}
	return out
}

// checkIOSPackage is a failing row when an iOS app that uses the SDK doesn't
// depend on its package, or no application target links it, and a warning when
// it is on a version this CLI doesn't know.
func checkIOSPackage(app *App) ([]DoctorResult, error) {
	sm, err := symbols.LoadPlatform(string(project.IOS))
	if err != nil {
		return nil, err
	}
	c, err := sdkDependencyCheck(app, project.IOS, sm)
	if err != nil || c.Status != CheckFail && c.Status != CheckWarn {
		return nil, err
	}
	status := "fail: " + c.Reason
	if c.Status == CheckWarn {
		status = "warn: " + c.Reason + ": " + c.Manual
	}
	file := c.File
	if file == "" {
		file = "-"
	}
	return []DoctorResult{{Check: "sdk-dependency", Screen: "-", File: file, Line: c.Line, TrackedAs: "-", Overlay: "-", Status: status}}, nil
}

// buildFindings are lint's findings for what stops the app compiling: the rows
// of doctor's that say so.
func buildFindings(app *App, p project.Platform, sites []extract.CallSite) ([]rules.Finding, error) {
	if len(sites) == 0 {
		return nil, nil
	}
	rows, err := checkSDKImports(app, p, sites)
	if err != nil {
		return nil, err
	}
	if p == project.IOS {
		pkg, err := checkIOSPackage(app)
		if err != nil {
			return nil, err
		}
		rows = append(pkg, rows...)
	}
	var out []rules.Finding
	for _, r := range rows {
		reason, failed := strings.CutPrefix(r.Status, "fail: ")
		if !failed {
			continue
		}
		f := rules.Finding{RuleID: "sdk-import-missing", Severity: rules.SeverityError, Message: reason, Site: extract.CallSite{File: r.File, Line: r.Line, Platform: p}}
		if r.Check == "sdk-dependency" {
			f.RuleID = "sdk-not-linked"
		}
		if r.File == "-" {
			f.Site.File = ""
		}
		if s, ok := app.Config.Rules[f.RuleID]; ok {
			f.Severity = rules.Severity(s)
		}
		if f.Severity != rules.SeverityOff {
			out = append(out, f)
		}
	}
	return out, nil
}

// sdkImportLine is the import a file on p needs.
func sdkImportLine(p project.Platform) string {
	m, err := symbols.LoadPlatform(string(p))
	switch {
	case p == project.ReactNative:
		return "import { AppStorys } from '" + reactNativePackage + "';"
	case err != nil:
		return ""
	case p == project.Flutter:
		return "import '" + m.Import + "';"
	}
	return "import " + m.Import
}
