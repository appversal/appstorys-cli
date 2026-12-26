package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// This file finds what is left of an integration with another version of the
// SDK: init arguments the version in use doesn't take, packages that aren't the
// SDK's, and calls this CLI doesn't know.

// eachCall visits the calls of the files under root that name AppStorys.
func eachCall(root string, p project.Platform, files []string, visit func(file string, c extract.CallExpr, src []byte)) error {
	lang, walk, _, exts, _, ok := languageFor(p)
	if !ok {
		return nil
	}
	pool, err := parse.NewPool(lang, 1)
	if err != nil {
		return err
	}
	defer pool.Close()
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !slices.Contains(exts, filepath.Ext(rel)) || !strings.Contains(string(data), "AppStorys") {
			continue
		}
		tree, err := pool.Parse(context.Background(), data)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", rel, err)
		}
		for _, c := range walk(tree, data) {
			visit(rel, c, data)
		}
		tree.Close()
	}
	return nil
}

// envSuffix ends the name of an id that has one for each environment: APP_ID_PROD.
const envSuffix = `(?:_?(?:prod|production|live|release|preprod|staging|stage|stg|dev|develop|development|debug|test|testing|qa|uat|beta|sandbox|demo|android|ios))?\b`

var (
	appIDRe     = regexp.MustCompile(`(?i)app_?id` + envSuffix)
	accountIDRe = regexp.MustCompile(`(?i)account_?id` + envSuffix)
	keyWord     = regexp.MustCompile(`(?i)key|token`)
	lastName    = regexp.MustCompile(`(\w+)[^\w]*$`)
)

// takesIDs reports whether args, of a React Native or Flutter call, start with an
// app id and an account id, in either order.
func takesIDs(args []string) bool {
	if len(args) < 2 {
		return false
	}
	is := func(arg string, id *regexp.Regexp) bool {
		found := false
		for _, v := range ternaryValues(arg) {
			v, _, _ = strings.Cut(withoutLookups(v), "??")
			v, _, _ = strings.Cut(v, "||")
			if m := lastName.FindStringSubmatch(v); m != nil && keyWord.MatchString(m[1]) && !id.MatchString(m[1]) {
				return false // the id's key: apps.appId.key
			}
			found = found || id.MatchString(v)
		}
		return found
	}
	return is(args[0], appIDRe) && is(args[1], accountIDRe) || is(args[0], accountIDRe) && is(args[1], appIDRe)
}

// passesIDs reports whether a React Native or Flutter call with args passes the
// app and account ids to a version of the SDK that takes a key.
func passesIDs(p project.Platform, version string, args []string) bool {
	if p != project.ReactNative && p != project.Flutter || !apiKeyInit(version) {
		return false
	}
	n := len(args)
	if takesIDs(args) {
		return true
	}
	if p == project.ReactNative {
		return n > 2
	}
	return n > 3 || n == 3 && strings.ContainsAny(args[2][:min(1, len(args[2]))], `'"`)
}

// lookupEnd matches what a lookup's bracket comes after: a name, and maybe type
// arguments or a null check.
var lookupEnd = regexp.MustCompile(`(\w+)(?:<[\w?, ]+>)?[?!]*\.?\s*$`)

// withoutLookups is an expression without its comments and what calls and indexes
// in it are given: keyFor(appId) is a key, not an app id. What names a setting
// stays, as in Config.get('APP_ID'), and so does what String() is given. Of what else
// is given beside a quoted name, nothing does.
func withoutLookups(expr string) string {
	r := textReader{src: expr, ext: ".js"}
	r.code(0)
	inString := func(i int) bool {
		return slices.ContainsFunc(r.spans, func(s textSpan) bool { return s.from <= i && i < s.to })
	}
	var out strings.Builder
	for i := 0; i < len(expr); i++ {
		if k := slices.IndexFunc(r.spans, func(s textSpan) bool { return s.comment && s.from == i }); k >= 0 {
			i = r.spans[k].to - 1
			continue
		}
		if m := lookupEnd.FindStringSubmatch(out.String()); m != nil && (expr[i] == '(' || expr[i] == '[') && !inString(i) {
			end := (&textReader{src: expr, ext: ".js"}).code(i + 1)
			given := expr[i+1 : end]
			quoted := strings.ContainsAny(given, "'\"`")
			if m[1] != "String" && (!quoted || strings.Contains(given, "$") || keyWord.MatchString(m[1])) {
				i = end
				continue
			}
			out.WriteByte(expr[i])
			given = withoutLookups(given)
			if m[1] != "String" {
				given = strings.Join(quotedWords.FindAllString(given, -1), " ")
			}
			out.WriteString(given)
			i = end - 1
			continue
		}
		out.WriteByte(expr[i])
	}
	return out.String()
}

// ternaryValues are the values expr can have: a ternary's, without its condition,
// or expr.
func ternaryValues(expr string) []string {
	depth, ask, open := 0, -1, 0
	r := textReader{src: expr, ext: ".js"}
	r.code(0)
	for i := 0; i < len(expr); i++ {
		if k := slices.IndexFunc(r.spans, func(s textSpan) bool { return s.from == i }); k >= 0 {
			i = r.spans[k].to - 1
			continue
		}
		switch expr[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '?':
			if i+1 < len(expr) && strings.IndexByte("?.[", expr[i+1]) >= 0 {
				i++ // ??, ?. and ?[
				continue
			}
			if depth == 0 {
				if ask < 0 {
					ask = i
				} else {
					open++
				}
			}
		case ':':
			if depth != 0 || ask < 0 {
				continue
			}
			if open > 0 {
				open--
				continue
			}
			return append(ternaryValues(expr[ask+1:i]), ternaryValues(expr[i+1:])...)
		}
	}
	return []string{expr}
}

// sdkVersionInUse is the SDK version the app resolves, or the one the CLI knows
// when the app doesn't say.
func sdkVersionInUse(app *App, p project.Platform) (string, error) {
	dep, err := detectSDKDependency(app.Root, p)
	if err != nil || dep.Version != "" {
		return dep.Version, err
	}
	sm, err := symbols.LoadPlatform(string(p))
	if err != nil {
		return "", err
	}
	return sm.SDKVersion, nil
}

// checkInitArguments finds init calls written for another version of the SDK
// than the one the app resolves. React Native has its own check.
func checkInitArguments(app *App, p project.Platform, sites []extract.CallSite) ([]DoctorResult, error) {
	var files []string
	for _, s := range sites {
		if s.Kind == "init" && !slices.Contains(files, s.File) {
			files = append(files, s.File)
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	version, err := sdkVersionInUse(app, p)
	if err != nil {
		return nil, err
	}
	var out []DoctorResult
	err = eachCall(app.Root, p, files, func(file string, c extract.CallExpr, src []byte) {
		if c.Node == nil {
			return
		}
		at := c.Node.StartPosition()
		if !slices.ContainsFunc(sites, func(s extract.CallSite) bool {
			return s.Kind == "init" && s.File == file && s.Line == int(at.Row)+1 && strings.HasSuffix(s.Via, "."+c.Method())
		}) {
			return
		}
		if problem := initProblem(p, version, c, src); problem != "" {
			out = append(out, DoctorResult{Check: "init-arguments", Screen: "-", File: file, Line: int(at.Row) + 1, TrackedAs: "-", Overlay: "-", Status: problem})
		}
	})
	return out, err
}

// olderAndroidCall is what is said of an Android call with ids. What changed, and
// when, isn't known.
const olderAndroidCall = "looks like an older SDK's"

// initProblem is the doctor status of an init call that doesn't fit version, or
// "". It names parameters, never the values passed.
func initProblem(p project.Platform, version string, c extract.CallExpr, src []byte) string {
	var labels, texts []string
	for _, a := range c.Args {
		if a.Name != "" {
			labels = append(labels, a.Name)
		}
		texts = append(texts, argSource(a, src))
	}
	v := normalizeVersion(version)
	switch p {
	case project.IOS:
		if keyed := slices.Contains(labels, "apiKey"); atLeast(version, [3]int{5, 0, 2}) && !keyed {
			return fmt.Sprintf("fail: SDK %s takes %s(apiKey:userID:), but the call passes (%s)", v, c.Method(), strings.Join(append(labels, ""), ":"))
		} else if keyed && !atLeast(version, [3]int{5, 0, 2}) {
			return fmt.Sprintf("fail: SDK %s takes the account and app ids, but the call passes apiKey, which came in 5.0.2", v)
		}
	case project.Flutter:
		n := len(texts)
		if passesIDs(p, version, texts) {
			return fmt.Sprintf("fail: SDK %s takes initialize(apiKey, [userId, onNavigate]), but the call passes the app and account ids older versions took", v)
		} else if n < 3 && !apiKeyInit(version) {
			return fmt.Sprintf("fail: SDK %s takes initialize(appId, accountId, userId, [onNavigate]), but the call passes %d argument(s)", v, n)
		}
	case project.Android:
		// The signature of each Android version isn't confirmed: a warning.
		ids, labelled := androidIDs(c.Args, src)
		if len(ids) == 0 {
			return ""
		}
		old := []string{"the app and account ids"}
		if labelled {
			old = nil
			for _, a := range ids {
				if app, account := idLabel(a.Name); app || account {
					old = append(old, a.Name)
				}
			}
		}
		return fmt.Sprintf("warn: the call passes %s, which %s: the current one takes a single API key, as in initialize(token = ...)", strings.Join(old, " and "), olderAndroidCall)
	}
	return ""
}

// otherPackage is an import of an AppStorys package that isn't the SDK's.
type otherPackage struct {
	Name, File string
	Line       int
}

var importRes = map[project.Platform]*regexp.Regexp{
	project.Android:     regexp.MustCompile(`(?m)^[ \t]*import[ \t]+([\w.]+)`),
	project.Flutter:     regexp.MustCompile(`(?m)^[ \t]*import[ \t]+['"]package:([\w.]+)/`),
	project.ReactNative: regexp.MustCompile(`(?m)^[^/\n]*(?:\bfrom|\bimport|\brequire\()[ \t]*['"]((?:@[\w.-]+/)?[\w.-]+)[^'"\n]*['"]`),
	project.IOS:         regexp.MustCompile(`(?m)^[ \t]*(?:@\w+[ \t]+)*import[ \t]+(?:(?:struct|class|enum|func|protocol|typealias|let|var)[ \t]+)?(\w+)`),
}

var (
	kotlinPackageRe = regexp.MustCompile(`(?m)^[ \t]*package[ \t]+([\w.]+)`)
	pubspecNameRe   = regexp.MustCompile(`(?m)^name:[ \t]*['"]?(\w+)`)
)

// otherPackages are the AppStorys packages the app imports that are neither the
// SDK's nor its own, each at its first import.
func otherPackages(app *App, p project.Platform) ([]otherPackage, error) {
	if importRes[p] == nil {
		return nil, nil
	}
	root := app.Root
	files, err := sourceFiles(app, p)
	if err != nil {
		return nil, err
	}
	var found []otherPackage
	own := map[string]bool{}
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		if m := kotlinPackageRe.FindSubmatch(data); p == project.Android && m != nil {
			own[string(m[1])] = true
		}
		for _, m := range importRes[p].FindAllSubmatchIndex(data, -1) {
			name := string(data[m[2]:m[3]])
			if !strings.Contains(strings.ToLower(name), "appstorys") || slices.ContainsFunc(found, func(o otherPackage) bool { return o.Name == name }) {
				continue
			}
			found = append(found, otherPackage{name, rel, strings.Count(string(data[:m[2]]), "\n") + 1})
		}
	}
	if len(found) == 0 {
		return nil, nil
	}
	if data, err := os.ReadFile(filepath.Join(root, "pubspec.yaml")); err == nil {
		if m := pubspecNameRe.FindSubmatch(data); m != nil {
			own[string(m[1])] = true
		}
	}
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil
	}
	return slices.DeleteFunc(found, func(o otherPackage) bool {
		switch p {
		case project.Android:
			for pkg := range own {
				if strings.HasPrefix(o.Name, pkg+".") {
					return true
				}
			}
			return strings.HasPrefix(o.Name, "com.appversal.appstorys.")
		case project.Flutter:
			return o.Name == flutterPackage || own[o.Name]
		case project.ReactNative:
			return o.Name == reactNativePackage || exists(o.Name) || exists("src/"+o.Name)
		default:
			return o.Name == appStorysProductName || slices.ContainsFunc(files, func(f string) bool { return strings.Contains("/"+f, "/"+o.Name+"/") }) || exists(o.Name)
		}
	}), nil
}

// otherPackageChecks warns of the packages otherPackages finds.
func otherPackageChecks(app *App, p project.Platform) ([]StatusCheck, error) {
	others, err := otherPackages(app, p)
	var out []StatusCheck
	for _, o := range others {
		out = append(out, StatusCheck{
			ID: "sdk.other", Title: "No other AppStorys package is used", Status: CheckWarn, File: o.File, Line: o.Line,
			Reason: o.Name + " isn't the SDK this CLI supports, so nothing done through it was checked",
			Manual: "if it's an older AppStorys SDK, remove its dependency, imports and calls",
		})
	}
	return out, err
}

// unknownCalls are the app's calls on AppStorys that sm doesn't have, the first
// of each: `AppStorys.setup (App.swift:4)`.
func unknownCalls(app *App, p project.Platform) ([]string, error) {
	sm, err := symbols.LoadPlatform(string(p))
	if err != nil {
		return nil, err
	}
	files, err := sourceFiles(app, p)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, s := range sm.Symbols {
		seen[s.Call] = true
	}
	var out []string
	err = eachCall(app.Root, p, files, func(file string, c extract.CallExpr, _ []byte) {
		name := "AppStorys." + c.Method()
		if len(c.Parts) < 2 || c.Parts[0] != "AppStorys" || c.Node == nil || seen[name] || c.Method() == "getInstance" && len(c.Args) == 0 {
			return
		}
		seen[name] = true
		out = append(out, fmt.Sprintf("%s (%s:%d)", name, file, c.Node.StartPosition().Row+1))
	})
	return out, err
}

// olderInitHint says which unknown calls could be another version's init.
func olderInitHint(app *App, p project.Platform) (string, error) {
	calls, err := unknownCalls(app, p)
	if err != nil || len(calls) == 0 {
		return "", err
	}
	more := ""
	if n := len(calls) - 3; n > 0 {
		calls, more = calls[:3], fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("the app has calls this CLI doesn't know, %s%s: if one is an older version's init, replace it", strings.Join(calls, ", "), more), nil
}

// legacyNotes are what init has to say of an earlier integration before it adds
// its own call.
func legacyNotes(app *App, p project.Platform, adding bool) ([]string, error) {
	var notes []string
	others, err := otherPackages(app, p)
	if err != nil {
		return nil, err
	}
	for _, o := range others {
		notes = append(notes, fmt.Sprintf("the app already uses %s (%s:%d): if it's an older AppStorys SDK, remove its dependency, imports and calls before you apply this, or both will run.", o.Name, o.File, o.Line))
	}
	if adding {
		hint, err := olderInitHint(app, p)
		if err != nil {
			return nil, err
		}
		if hint != "" {
			notes = append(notes, hint+".")
		}
	}
	return notes, nil
}

// separated is a statement to insert at the start of a body, with a semicolon
// when the body goes on on the same line.
func separated(data []byte, at int, statement string) string {
	line, _, _ := strings.Cut(string(data[at:]), "\n")
	if line = strings.TrimSpace(line); line == "" || line[0] == '}' || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") {
		return statement
	}
	return statement + ";"
}
