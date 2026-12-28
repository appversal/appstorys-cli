package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
)

// iosKeySource is what an iOS init call passes as its API key, or as the ids an
// SDK before 5.0.2 takes, as far as the source says. It never holds the expression or its value.
type iosKeySource int

const (
	iosNoKey       iosKeySource = iota // no init call passes what its SDK takes
	iosEmptyKey                        // an empty string
	iosPlaceholder                     // the documentation's stand-in for it
	iosLiteral                         // a string in the source; both, for ids
	iosPlist                           // the Info.plist key init's wiring fills, and nothing else
	iosMaybePlist                      // the source names that key, but the call may have another
	iosOwnKey                          // the app's own expression
)

// iosKeyRead says where the app's init call gets its key, or, with ids, the app
// and account ids an SDK before 5.0.2 takes. On a later one those are no key:
// init.arguments fails the call.
//
// user reports whether the call passes a stand-in for the user's id.
func iosKeyRead(app *App, sites []extract.CallSite) (source iosKeySource, ids, user bool, at extract.CallSite, err error) {
	var files []string
	for _, s := range sites {
		if s.Kind == "init" {
			files = append(files, s.File)
		}
	}
	if len(files) == 0 {
		return iosNoKey, false, false, at, nil
	}
	version, err := sdkVersionInUse(app, project.IOS)
	if err != nil {
		return iosNoKey, false, false, at, err
	}
	takesKey := atLeast(version, [3]int{5, 0, 2})
	err = eachCall(app.Root, project.IOS, files, func(file string, c extract.CallExpr, src []byte) {
		if source != iosNoKey || c.Node == nil {
			return
		}
		for _, s := range sites {
			if s.Kind != "init" || s.File != file || s.Line != int(c.Node.StartPosition().Row)+1 || !strings.HasSuffix(s.Via, "."+c.Method()) {
				continue
			}
			var passed []extract.Arg
			for _, a := range c.Args {
				if a.Name == "apiKey" {
					passed, ids = []extract.Arg{a}, false
					break
				}
				if app, account := idLabel(a.Name); !takesKey && (app || account) {
					passed, ids = append(passed, a), true
				}
			}
			if len(passed) == 0 {
				continue
			}
			at = s
			for _, a := range c.Args {
				user = user || a.Name == "userID" && placeholder(argSource(a, src))
			}
			switch empty, literal := literalArgs(project.IOS, passed, src); {
			case empty:
				source = iosEmptyKey
			case slices.ContainsFunc(passed, func(a extract.Arg) bool { return placeholder(argSource(a, src)) }):
				source = iosPlaceholder
			case literal && (!ids || len(passed) > 1):
				source = iosLiteral
			case !ids && readsOnlyInfoPlist(c.Node, argSource(passed[0], src), src):
				source = iosPlist
			case !ids && strings.Contains(string(src), iosPlistKey):
				source = iosMaybePlist
			default:
				source = iosOwnKey
			}
			return
		}
	})
	return source, ids, user, at, err
}

// placeholder reports whether text, an argument as the source has it, is a string
// that stands for a value still to be filled in, such as "YOUR_API_KEY".
func placeholder(text string) bool {
	text = strings.ToUpper(strings.Trim(strings.TrimSpace(text), "\"'`<>"))
	return strings.HasPrefix(text, "YOUR_") || strings.HasPrefix(text, "YOUR-") || strings.HasPrefix(text, "YOUR ")
}

// literalArgs reports whether one of args is an empty string, and whether all are
// strings with the value in them.
func literalArgs(p project.Platform, args []extract.Arg, src []byte) (empty, literal bool) {
	literal = len(args) > 0
	for _, a := range args {
		none, value := literalKey(p, argSource(a, src))
		empty, literal = empty || none, literal && value
	}
	return empty, literal
}

// iosKeyCheck is status's word on the API key, or on the ids. The CLI never
// reads their value, so what it can say is where the key goes, not that it is
// there: it stays unknown, and the report incomplete, until the developer
// confirms it in the config. A key it can see is missing, or an Info.plist
// without the entry that carries it, fails whatever the config says.
func iosKeyCheck(app *App, sites []extract.CallSite) ([]StatusCheck, error) {
	source, ids, user, at, err := iosKeyRead(app, sites)
	if err != nil || source == iosNoKey {
		return nil, err
	}
	w := wordsFor(ids)
	c := StatusCheck{ID: "init.key", Title: w.title, Status: CheckPass, File: at.File, Line: at.Line}
	var missing []string
	if source == iosPlist {
		missing = iosEntryMissing(app.Root, at.File)
	}
	switch {
	case len(missing) > 0:
		steps, err := iosMissingSteps(app, at.File, missing)
		if err != nil {
			return nil, err
		}
		// Reason is sent by --push, so the file is named in Manual.
		c.Status = CheckFail
		c.Reason = noPlistEntry
		c.Manual = strings.Join(steps, "; ")
	case source == iosEmptyKey:
		c.Status = CheckFail
		c.Reason = "the init call passes " + w.empty + ": the app runs, and the SDK does nothing"
		c.Manual = "pass " + w.it + " from a build setting or your own configuration, not a string in the source"
	case source == iosPlaceholder:
		c.Status = CheckFail
		c.Reason = "the init call passes a placeholder, not " + w.it + ": the app runs, and the SDK does nothing"
		c.Manual = "replace it with the value from the AppStorys dashboard"
	case source == iosLiteral || app.Config.Init.KeyConfirmed:
	default:
		c.Status = CheckUnknown
		c.Reason = "the CLI never reads the value of the " + w.what + ", so it can't tell whether " + w.isSet + "; with an empty one the app builds and runs, and the SDK does nothing"
		where := "make sure every build configuration sets " + w.it + " the init call reads"
		if source == iosPlist || source == iosMaybePlist {
			if f := iosWiredXcconfig(app.Root); f != "" {
				where = fmt.Sprintf("paste the key into %s (`%s = <key>`) if it isn't there", f, iosKeySetting)
				steps, err := iosProjectKeySteps(app, at.File)
				if err != nil {
					return nil, err
				}
				// The first is that same step.
				if source == iosPlist && len(steps) > 1 {
					where += "; the key doesn't reach the app without this too, unless it is done: " + strings.Join(steps[1:], "; ")
				}
			}
		}
		c.Manual = where + ", then " + confirmKey
	}
	checks := []StatusCheck{c}
	if user {
		checks = append(checks, StatusCheck{ID: "init.user_id", Title: "The user's id is set in the init call", Status: CheckFail, File: at.File, Line: at.Line,
			Reason: "the init call passes a placeholder as the user's id, so every user is the same one",
			Manual: "replace it with the signed-in user's id, or one the app makes once and saves: an id that is new on every launch counts as a new user each time"})
	}
	return checks, nil
}

// keyWords are how init.key speaks of what the init call passes.
type keyWords struct{ what, title, empty, it, isSet string }

func wordsFor(ids bool) keyWords {
	if ids {
		return keyWords{"app and account ids", "The app and account ids are set where init reads them", "an empty app or account id", "the ids", "they are set"}
	}
	return keyWords{"API key", "The API key is set where init reads it", "an empty API key", "the key", "it is set"}
}

// literalKey reports whether text, an argument as the source has it, is an empty
// string or a string with the value in it.
func literalKey(p project.Platform, text string) (empty, literal bool) {
	text = strings.TrimSpace(text)
	if len(text) < 2 || text[0] != text[len(text)-1] || !strings.ContainsRune("\"'`", rune(text[0])) {
		return false, false
	}
	body := text[1 : len(text)-1]
	interpolated := strings.Contains(body, map[project.Platform]string{project.IOS: `\(`, project.ReactNative: "${"}[p])
	if p == project.Android || p == project.Flutter {
		interpolated = strings.Contains(body, "$")
	}
	return body == "", body != "" && !interpolated && !strings.Contains(body, text[:1])
}

// keyArgs are the arguments of an init call that identify the account: the API
// key, or the app and account ids of an older SDK (ids).
func keyArgs(p project.Platform, version string, args []extract.Arg, src []byte) (keys []extract.Arg, ids bool) {
	if p == project.Android {
		for _, a := range args {
			if a.Name == "token" {
				return []extract.Arg{a}, false
			}
		}
		if len(args) == 1 && args[0].Name == "" {
			return args, false
		}
		keys, _ = androidIDs(args, src)
		return keys, len(keys) > 0
	}
	n := 2
	if apiKeyInit(version) {
		n = 1
	}
	return args[:min(n, len(args))], n == 2
}

// keyCheck is iosKeyCheck for the other platforms, whose key comes from the
// build or the environment: unset, it is an empty string, and nothing fails.
func keyCheck(app *App, p project.Platform, sites []extract.CallSite) ([]StatusCheck, error) {
	if p == project.IOS {
		return iosKeyCheck(app, sites)
	}
	i := slices.IndexFunc(sites, func(s extract.CallSite) bool { return s.Kind == "init" })
	if i < 0 {
		return nil, nil
	}
	version, err := sdkVersionInUse(app, p)
	if err != nil {
		return nil, err
	}

	at, ids := sites[i], p != project.Android && !apiKeyInit(version)
	empty, literal, older, standIn := false, false, false, false
	err = eachCall(app.Root, p, []string{at.File}, func(_ string, c extract.CallExpr, src []byte) {
		if c.Node == nil || int(c.Node.StartPosition().Row)+1 != at.Line || !strings.HasSuffix(at.Via, "."+c.Method()) {
			return
		}
		passed := slices.DeleteFunc(slices.Clone(c.Args), func(a extract.Arg) bool { return a.Node != nil && strings.Contains(a.Node.Kind(), "comment") })
		var texts []string
		for _, a := range passed {
			texts = append(texts, argSource(a, src))
		}
		older = passesIDs(p, version, texts)
		var args []extract.Arg
		args, ids = keyArgs(p, version, passed, src)
		empty, literal = literalArgs(p, args, src)
		standIn = slices.ContainsFunc(args, func(a extract.Arg) bool { return placeholder(argSource(a, src)) })
		if p == project.Android && ids && len(args) == 1 {
			literal = false // one id says nothing of the other
		}
	})
	if err != nil || older { // init.arguments fails that
		return nil, err
	}

	where := map[project.Platform]string{
		project.Android:     "make sure every build sets the key the init call reads (the wiring `init` writes takes it from the APPSTORYS_API_TOKEN environment variable at build time)",
		project.Flutter:     "make sure every build passes what the init call reads (the call `init` writes takes it from --dart-define)",
		project.ReactNative: "make sure the app's environment defines what the init call reads, in every build",
	}[p]
	if ids && p == project.Android {
		where = "make sure every build sets the ids the init call reads"
	}
	w := wordsFor(ids)
	c := StatusCheck{ID: "init.key", Title: w.title, Status: CheckPass, File: at.File, Line: at.Line}
	switch {
	case empty:
		c.Status = CheckFail
		c.Reason = "the init call passes " + w.empty + ": the app runs, and the SDK does nothing"
		c.Manual = "pass the value from the AppStorys dashboard, read from the app's build or environment"
	case standIn:
		c.Status = CheckFail
		c.Reason = "the init call passes a placeholder, not " + w.it + ": the app runs, and the SDK does nothing"
		c.Manual = "pass the value from the AppStorys dashboard, read from the app's build or environment"
	case literal || app.Config.Init.KeyConfirmed:
	default:
		c.Status = CheckUnknown
		c.Reason = "the CLI doesn't read the environment or the files that hold the " + w.what + ", so it can't tell whether " + w.isSet + "; when empty, the app builds and runs, and the SDK does nothing"
		c.Manual = where + ", then " + confirmKey
	}
	return []StatusCheck{c}, nil
}

const confirmKey = "set `init.key_confirmed: true` in .appstorys-cli.yaml"

// iosKeyReminder is the key step of an init run that finds the call already
// there, or "" when there is nothing to say: the developer confirmed the key, or
// the call reads it in a way of the app's own.
func iosKeyReminder(app *App, sites []extract.CallSite) (string, error) {
	source, _, user, at, err := iosKeyRead(app, sites)
	if err != nil {
		return "", err
	}
	var left []string
	if source == iosPlaceholder {
		left = append(left, fmt.Sprintf(iosKeyStep, at.File))
	}
	if user {
		left = append(left, fmt.Sprintf(iosUserIDStep, at.File))
	}
	if source != iosPlist && source != iosMaybePlist {
		return strings.Join(left, "; "), nil
	}
	if source == iosPlist {
		if missing := iosEntryMissing(app.Root, at.File); len(missing) > 0 {
			steps, err := iosMissingSteps(app, at.File, missing)
			return noPlistEntry + ": " + strings.Join(steps, "; "), err
		}
	}
	if app.Config.Init.KeyConfirmed {
		return "", nil
	}
	steps := []string{iosManualSteps}
	if project.XcodeGenManifest(app.Root) != "" {
		steps = []string{xcodeGenKeyStep}
	}
	again, err := iosProjectKeySteps(app, at.File)
	if err != nil {
		return "", err
	}
	if len(again) > 0 {
		steps = again
	}
	return "the API key, unless it is set already (the CLI never reads its value, so it can't tell): " + strings.Join(steps, "; ") + "; then " + confirmKey + " and this isn't repeated", nil
}

const noPlistEntry = "the init call reads " + iosPlistKey + " from the app's Info.plist, which has no such entry, so the key never reaches the SDK"

// iosMissingSteps are what is left to do when missing, the steps for an entry
// the Info.plist lacks, are: with the key confirmed, only those.
func iosMissingSteps(app *App, file string, missing []string) ([]string, error) {
	if app.Config.Init.KeyConfirmed {
		return missing, nil
	}
	return iosProjectKeySteps(app, file)
}

// iosProjectKeySteps are iosWiringSteps for the target that compiles file, which
// has the init call. When that isn't clear they are for the one init wires, and
// for the Info.plist of every application target. There are none without an Xcode
// project.
func iosProjectKeySteps(app *App, file string) ([]string, error) {
	if project.IsGenerated(app.Root) {
		return nil, nil
	}
	rel, target, clear := iosInitTarget(app.Root, file)
	apps := []string{target}
	if !clear {
		var ok bool
		if rel, _, ok = iosPrimaryProject(app.Root); !ok {
			return nil, nil
		}
	}
	data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", rel, err)
	}
	src := string(data)
	if !clear {
		target, _ = project.PBXAppTargetID(src)
		apps = project.PBXAppTargetIDs(src)
	}
	return iosWiringSteps(app.Root, rel, src, target, apps), nil
}

// iosWiringSteps are the steps init's key wiring leaves for target, in the
// project at rel, and those for the Info.plists of apps.
func iosWiringSteps(root, rel, src, target string, apps []string) []string {
	var steps []string
	if f := iosWiredXcconfig(root); f != "" {
		steps = append(steps, fmt.Sprintf(iosPasteKeyStep, f, iosKeySetting))
	}
	for _, cfg := range project.PBXTargetBuildConfigs(src, target) {
		if base, ok := project.PBXObjectAttr(src, cfg, "baseConfigurationReference"); ok && base != "" {
			where := "its xcconfig"
			if p, ok := project.PBXFilePath(src, rel, base); ok {
				where = p
			}
			if path.Base(where) != iosXcconfigName {
				name, _ := project.PBXObjectAttr(src, cfg, "name")
				steps = append(steps, ownXcconfigStep(name, where))
			}
		}
	}
	for _, t := range apps {
		for _, step := range ownPlistSteps(root, rel, src, t, func(e plistEntry) bool { return e != plistHas }) {
			if !containsString(steps, step) {
				steps = append(steps, step)
			}
		}
	}
	return steps
}

// iosWiredXcconfig is the AppStorys.xcconfig init created, or "". It looks only
// at whether the file exists.
func iosWiredXcconfig(root string) string {
	rels, err := project.XcodeprojRels(root)
	if err != nil {
		return ""
	}
	for _, rel := range rels {
		f := path.Join(path.Dir(path.Dir(rel)), iosXcconfigName)
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err == nil {
			return f
		}
	}
	return ""
}
