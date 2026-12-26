package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/androidxml"
	"github.com/appversal/appstorys-cli/internal/lang/kotlin"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// planInitAndroid figures out what's missing for Android's init step —
// an Application subclass, its manifest registration, and the
// AppStorys.initialize(...) call itself — and returns the Suggestions
// needed to fix it.
//
// Dependency wiring (the JitPack repo in settings.gradle.kts, the SDK
// dependency and buildConfigField in the app module's build.gradle.kts)
// isn't generated yet: reliably inserting into those Gradle Kotlin DSL
// blocks needs trailing-lambda call detection this phase's Kotlin
// extractor doesn't have (it only handles parenthesized call
// arguments), and getting that wrong risks a broken build file — a much
// worse outcome than just not proposing the edit yet.
func planInitAndroid(app *App, sites []extract.CallSite, classes []kotlin.ClassInfo, older bool) (suggestions []suggest.Suggestion, step string, err error) {
	manifestPath, err := findManifest(app.Root)
	if err != nil {
		return nil, "", err
	}
	if manifestPath == "" {
		return nil, "", &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf("AndroidManifest.xml not found under %s", app.Root)}
	}
	manifestData, err := os.ReadFile(filepath.Join(app.Root, manifestPath))
	if err != nil {
		return nil, "", fmt.Errorf("reading %s: %w", manifestPath, err)
	}
	manifest, err := androidxml.ParseManifest(manifestData)
	if err != nil {
		return nil, "", err
	}

	tokenExpr := app.Config.Init.TokenExpr
	if tokenExpr == "" {
		tokenExpr = "BuildConfig.APPSTORYS_API_TOKEN"
	}

	registeredClass := androidxml.SimpleName(manifest.ApplicationName)
	var appClass *kotlin.ClassInfo
	for i := range classes {
		if hasSupertype(classes[i], "Application") && (registeredClass == "" || classes[i].Name == registeredClass) {
			appClass = &classes[i]
			break
		}
	}
	hasInit := slices.ContainsFunc(sites, func(s extract.CallSite) bool { return s.Kind == "init" })

	switch {
	case appClass != nil:
		if registeredClass == "" {
			suggestions = append(suggestions, manifestRegisterSuggestion(manifestPath, manifestData, appClass.Name))
		}
		if hasInit {
			break
		}
		s, err := initCallSuggestion(app.Root, *appClass, tokenExpr)
		if err != nil {
			return nil, "", err
		}
		suggestions = append(suggestions, s)
		if suggestions, err = withAndroidImports(app, suggestions); err != nil {
			return nil, "", err
		}
	case hasInit:
	case registeredClass != "":
		// The manifest can name only one class, and has: the call goes there.
		if step, err = applicationClassStep(app, manifest.ApplicationName, classes, tokenExpr); err != nil {
			return nil, "", err
		}
	default:
		file, content, err := newApplicationClassFile(app.Root, manifestPath, manifest, tokenExpr)
		if err != nil {
			return nil, "", err
		}
		suggestions = append(suggestions, suggest.Suggestion{
			ID:         suggest.StableID("init", file, "new-application-class"),
			Kind:       "init",
			File:       file,
			Snippet:    content,
			Reason:     "No Application subclass found; creating one with the AppStorys init call",
			Confidence: 0.9,
			Requires:   []string{"register in manifest"},
		}, manifestRegisterSuggestion(manifestPath, manifestData, "App"))
	}

	gradle, err := planGradleAndroid(app, manifestPath, !older)
	if err != nil {
		return nil, "", err
	}
	return append(suggestions, gradle...), step, nil
}

// applicationClassStep is what is left to do when the CLI can't write to the class
// that the manifest names: add the call there.
func applicationClassStep(app *App, name string, classes []kotlin.ClassInfo, tokenExpr string) (string, error) {
	call := fmt.Sprintf("`AppStorys.initialize(token = %s)`", tokenExpr)
	if strings.Contains(name, "${") {
		return fmt.Sprintf("Android: the manifest's Application class is %s, which Gradle sets through manifestPlaceholders: add %s to onCreate of the class that build.gradle gives there", name, call), nil
	}
	simple := androidxml.SimpleName(name)
	for _, c := range classes {
		if c.Name == simple {
			return fmt.Sprintf("Android: add %s to onCreate of %s (%s:%d), the Application class the manifest names", call, name, c.File, c.Line), nil
		}
	}
	// In Java, or in Kotlin that the parser can't read.
	files, err := parse.Walk(app.Root, parse.WalkOptions{Include: []string{"*.kt", "*.java"}})
	if err != nil {
		return "", fmt.Errorf("listing files: %w", err)
	}
	class := regexp.MustCompile(`\bclass\s+` + regexp.QuoteMeta(simple) + `\b`)
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(f)))
		if err != nil || !class.Match(data) {
			continue
		}
		src := codeOnly(f, string(data))
		at := class.FindStringIndex(src)
		if at == nil {
			continue
		}
		place := fmt.Sprintf("%s:%d", f, strings.Count(src[:at[0]], "\n")+1)
		if path.Ext(f) == ".java" {
			return fmt.Sprintf("Android: init the SDK in onCreate of %s (%s), the Application class the manifest names: the call in Kotlin is %s, and the CLI doesn't write Java", name, place, call), nil
		}
		return fmt.Sprintf("Android: add %s to onCreate of %s (%s), the Application class the manifest names", call, name, place), nil
	}
	return fmt.Sprintf("Android: the manifest names %s as the Application class, and the CLI doesn't find it in the app's sources: add %s to its onCreate, or name a subclass of it that has the call", name, call), nil
}

// olderAndroidInit is where the app's init call is when it looks like an older
// SDK's, or "".
func olderAndroidInit(app *App, sites []extract.CallSite, unread *foundInit) (string, error) {
	if unread != nil {
		if ids, _ := androidIDs(unread.Args, nil); len(ids) > 0 {
			return unread.place(), nil
		}
		return "", nil
	}
	rows, err := checkInitArguments(app, project.Android, sites)
	for _, r := range rows {
		if strings.Contains(r.Status, olderAndroidCall) {
			return fmt.Sprintf("%s:%d", r.File, r.Line), nil
		}
	}
	return "", err
}

func hasSupertype(c kotlin.ClassInfo, name string) bool {
	for _, s := range c.Supertypes {
		if s == name {
			return true
		}
	}
	return false
}

func manifestRegisterSuggestion(manifestPath string, manifestData []byte, className string) suggest.Suggestion {
	insertAt := 0
	if idx := bytes.Index(manifestData, []byte("<application")); idx >= 0 {
		insertAt = idx + len("<application")
	}
	return suggest.Suggestion{
		ID:         suggest.StableID("init", manifestPath, "register-application"),
		Kind:       "init",
		File:       manifestPath,
		InsertAt:   insertAt,
		Snippet:    fmt.Sprintf(` android:name=".%s"`, className),
		Reason:     fmt.Sprintf("Register %s as the app's Application class in AndroidManifest.xml", className),
		Confidence: 0.9,
	}
}

func newApplicationClassFile(root, manifestPath string, manifest androidxml.ManifestInfo, tokenExpr string) (file, content string, err error) {
	pkg, err := derivePackage(root, manifestPath, manifest)
	if err != nil {
		return "", "", err
	}

	manifestDir := path.Dir(manifestPath)
	srcDir := path.Join(manifestDir, "java")
	if _, statErr := os.Stat(filepath.Join(root, srcDir)); statErr != nil {
		if _, kErr := os.Stat(filepath.Join(root, manifestDir, "kotlin")); kErr == nil {
			srcDir = path.Join(manifestDir, "kotlin")
		}
	}
	packagePath := strings.ReplaceAll(pkg, ".", "/")
	file = path.Join(srcDir, packagePath, "App.kt")

	content = fmt.Sprintf(`package %s

import android.app.Application
import com.appversal.appstorys.AppStorys

class App : Application() {
    override fun onCreate() {
        super.onCreate()
        AppStorys.initialize(token = %s)
    }
}
`, pkg, tokenExpr)
	return file, content, nil
}

// derivePackage resolves the app's package name: the manifest's
// package attribute if present, otherwise (newer AGP projects) the
// `namespace = "..."` assignment inside the app module's
// android { ... } block in build.gradle.kts.
func derivePackage(root, manifestPath string, manifest androidxml.ManifestInfo) (string, error) {
	if manifest.Package != "" {
		return manifest.Package, nil
	}

	moduleDir := path.Dir(path.Dir(path.Dir(manifestPath)))
	moduleGradle := path.Join(moduleDir, "build.gradle.kts")
	if fileExistsAt(root, moduleGradle) {
		data, err := os.ReadFile(filepath.Join(root, moduleGradle))
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", moduleGradle, err)
		}
		tree, closeFn, err := parseKotlinFile(data)
		if err != nil {
			return "", err
		}
		defer closeFn()
		if block, ok := kotlin.FindBlockNode(tree, data, "android"); ok {
			if ns, ok := kotlin.FindStringAssignment(block, data, "namespace"); ok {
				return ns, nil
			}
		}
	}

	return "", &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf(
		"could not determine the app's package: AndroidManifest.xml has no package attribute, and %s has no android.namespace assignment — create the Application class manually",
		moduleGradle)}
}

func initCallSuggestion(root string, appClass kotlin.ClassInfo, tokenExpr string) (suggest.Suggestion, error) {
	data, err := os.ReadFile(filepath.Join(root, appClass.File))
	if err != nil {
		return suggest.Suggestion{}, fmt.Errorf("reading %s: %w", appClass.File, err)
	}
	pool, err := parse.NewPool(kotlin.Language(), 1)
	if err != nil {
		return suggest.Suggestion{}, err
	}
	defer pool.Close()
	tree, err := pool.Parse(context.Background(), data)
	if err != nil {
		return suggest.Suggestion{}, fmt.Errorf("parsing %s: %w", appClass.File, err)
	}
	defer tree.Close()

	bodyAt, methods, found := kotlin.LocateClass(tree, data, appClass.Name)
	if !found {
		return suggest.Suggestion{}, fmt.Errorf("could not re-locate class %s in %s", appClass.Name, appClass.File)
	}

	call := fmt.Sprintf("AppStorys.initialize(token = %s)", tokenExpr)

	if at, ok := methods["onCreate"]; ok {
		return suggest.Suggestion{
			ID:         suggest.StableID("init", appClass.File, "onCreate-init-call"),
			Kind:       "init",
			File:       appClass.File,
			InsertAt:   at,
			Snippet:    "\n        " + separated(data, at, call),
			Reason:     fmt.Sprintf("Add the AppStorys init call to %s.onCreate", appClass.Name),
			Confidence: 0.9,
		}, nil
	}

	snippet := fmt.Sprintf("\n    override fun onCreate() {\n        super.onCreate()\n        %s\n    }\n", call)
	return suggest.Suggestion{
		ID:         suggest.StableID("init", appClass.File, "new-onCreate"),
		Kind:       "init",
		File:       appClass.File,
		InsertAt:   bodyAt,
		Snippet:    snippet,
		Reason:     fmt.Sprintf("%s has no onCreate; adding one with the AppStorys init call", appClass.Name),
		Confidence: 0.85,
	}, nil
}

// androidNames are the names init and integrate write into Kotlin files, with
// what each is imported from. The composables' own package isn't in the symbol
// map: overlayElements comes from where the app imports it already.
var androidNames = []struct{ name, use, path string }{
	{"AppStorys", "AppStorys.", ""},
	{"LaunchedEffect", "LaunchedEffect(", "androidx.compose.runtime.LaunchedEffect"},
	{"overlayElements", "overlayElements(", ""},
}

// withAndroidImports adds the imports that the calls suggested for each file
// need and the file lacks. One whose package the CLI can't tell is put in the
// call's Requires instead.
func withAndroidImports(app *App, suggestions []suggest.Suggestion) ([]suggest.Suggestion, error) {
	m, err := symbols.LoadPlatform("android")
	if err != nil {
		return nil, err
	}
	done, from := map[string]bool{}, map[string]string{}
	for i, s := range suggestions {
		if filepath.Ext(s.File) != ".kt" {
			continue
		}
		data, exists := readTarget(app.Root, s.File)
		if !exists {
			continue // a new file, which has its own
		}
		for _, n := range androidNames {
			if !strings.Contains(s.Snippet, n.use) || done[s.File+" "+n.name] {
				continue
			}
			done[s.File+" "+n.name] = true
			tree, closeFn, err := parseKotlinFile(data)
			if err != nil {
				return nil, err
			}
			path, present := n.path, false
			switch {
			case n.name == "AppStorys":
				path = m.Import
			case path == "":
				if present = importsComposable(tree, data, n.name); present {
					break
				}
				if _, known := from[n.name]; !known { // it reads the app's files: once
					from[n.name], err = androidComposableImport(app, n.name)
				}
				path = from[n.name]
			}
			var at int
			var snippet string
			if err == nil && path != "" && !present {
				at, snippet, present = kotlin.LocateImport(tree, data, path)
			}
			closeFn()
			switch {
			case err != nil:
				return nil, err
			case present:
			case path == "":
				suggestions[i].Requires = append(suggestions[i].Requires, androidImportStep(n.name, s.File))
			default:
				reason := "Import " + n.name + ", which the call added to this file needs"
				if n.name == "AppStorys" {
					reason = "Import the AppStorys SDK, which the call added to this file needs"
				}
				suggestions = append(suggestions, suggest.Suggestion{
					ID: suggest.StableID(s.Kind, s.File, "import-"+path), Kind: s.Kind, File: s.File, InsertAt: at, Snippet: snippet,
					Anchor: "import-" + path, Reason: reason, Confidence: 0.9,
				})
			}
		}
	}
	return suggestions, nil
}

const androidImportStepPrefix = "import "

// androidImportStep is what is left to do about a composable whose package the
// CLI can't tell.
func androidImportStep(name, file string) string {
	return fmt.Sprintf(androidImportStepPrefix+"%s from the AppStorys SDK in %s (Android Studio offers it on the unresolved name): the CLI doesn't know its package, and no other file of the app imports it", name, file)
}

// androidUserIDNote is what is left to do about the user id. The symbol map
// doesn't have the Android SDK's parameter for it, so the call leaves it out.
func androidUserIDNote(ic config.InitConfig) string {
	unused := ""
	if ic.UserIDExpr != "" {
		unused = " (init.user_id_expr isn't used on Android)"
	}
	return "Android: the generated call passes no user id, because the CLI doesn't know that parameter's name on Android: add the signed-in user's id as the SDK's documentation shows" + unused + "."
}
