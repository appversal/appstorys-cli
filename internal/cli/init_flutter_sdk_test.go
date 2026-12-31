package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// flutterInitApp writes a minimal Flutter app whose main.dart is mainSrc and,
// when lockVersion is set, a pubspec.lock that resolves the SDK to it.
func flutterInitApp(t *testing.T, mainSrc, lockVersion string) string {
	t.Helper()
	dir := t.TempDir()
	pubspec := "name: probe\nenvironment:\n  sdk: '>=3.0.0 <4.0.0'\n  flutter: '>=3.0.0'\ndependencies:\n  flutter:\n    sdk: flutter\n"
	if err := os.WriteFile(filepath.Join(dir, "pubspec.yaml"), []byte(pubspec), 0o644); err != nil {
		t.Fatal(err)
	}
	if lockVersion != "" {
		lock := "packages:\n  appstorys_sdk_3_0:\n    dependency: \"direct main\"\n    description:\n      name: appstorys_sdk_3_0\n    source: hosted\n    version: \"" + lockVersion + "\"\n"
		if err := os.WriteFile(filepath.Join(dir, "pubspec.lock"), []byte(lock), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib", "main.dart"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// applyFlutterInit plans init for dir, applies it, and returns main.dart.
func applyFlutterInit(t *testing.T, dir string) string {
	t.Helper()
	app := testApp(t, dir)
	info, ok := mustDetect(t, app, project.Flutter)
	if !ok {
		t.Fatal("flutter not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}
	suggestions, err := planInitFlutter(app, sites)
	if err != nil {
		t.Fatalf("planInitFlutter() error = %v", err)
	}
	if len(suggestions) == 0 {
		t.Fatal("no suggestions produced")
	}
	if err := applySuggestions(dir, suggestions); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "lib", "main.dart"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const flutterImport = "import 'package:appstorys_sdk_3_0/appstorys.dart';"

// The SDK before 5.0.4 declares
// initialize(String appId, String accountId, String userId, [onNavigate]): a
// call with a named token argument does not compile against it.
func TestPlanInitFlutterCallMatchesReleasedSDK(t *testing.T) {
	for _, lock := range []string{"5.0.2", "5.0.3"} {
		t.Run("lock="+lock, func(t *testing.T) {
			dir := flutterInitApp(t, "import 'package:flutter/material.dart';\n\nvoid main() {\n  runApp(const MaterialApp());\n}\n", lock)
			got := applyFlutterInit(t, dir)
			want := "AppStorys.initialize(const String.fromEnvironment('APPSTORYS_APP_ID'), const String.fromEnvironment('APPSTORYS_ACCOUNT_ID'), '');"
			if !strings.Contains(got, want) {
				t.Errorf("main.dart =\n%s\nwant the call %s", got, want)
			}
			if strings.Contains(got, "token:") {
				t.Errorf("main.dart still passes a named token argument:\n%s", got)
			}
		})
	}
}

// From 5.0.4 (its pre-releases included) the SDK, and so the 5.0.5 the CLI pins
// for an app without it, declares
// initialize(String apiKey, [String? userId, onNavigate]).
func TestPlanInitFlutterCallMatchesAPIKeySDK(t *testing.T) {
	for _, lock := range []string{"", "5.0.4-dev.1", "5.0.4-dev.3", "5.0.4", "5.0.5", "5.1.0", "6.0.0"} {
		t.Run("lock="+lock, func(t *testing.T) {
			dir := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", lock)
			got := applyFlutterInit(t, dir)
			want := "AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));"
			if !strings.Contains(got, want) {
				t.Errorf("main.dart =\n%s\nwant the call %s", got, want)
			}
		})
	}
}

func TestPlanInitFlutterVersionFromPubspecConstraint(t *testing.T) {
	dir := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", "")
	pubspec := "name: probe\nenvironment:\n  flutter: '>=3.0.0'\ndependencies:\n  flutter:\n    sdk: flutter\n  appstorys_sdk_3_0: ^5.0.4-dev.3\n"
	if err := os.WriteFile(filepath.Join(dir, "pubspec.yaml"), []byte(pubspec), 0o644); err != nil {
		t.Fatal(err)
	}
	got := applyFlutterInit(t, dir)
	if !strings.Contains(got, "AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));") {
		t.Errorf("main.dart =\n%s\nwant the apiKey form for a ^5.0.4-dev.3 constraint", got)
	}
}

func TestPlanInitFlutterTokenExprOverride(t *testing.T) {
	dir := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", "5.0.4")
	app := testApp(t, dir)
	app.Config.Init.TokenExpr = "Secrets.appstorys"
	info, _ := mustDetect(t, app, project.Flutter)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	suggestions, err := planInitFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range suggestions {
		if strings.Contains(s.Snippet, "AppStorys.initialize(Secrets.appstorys);") {
			found = true
		}
	}
	if !found {
		t.Errorf("suggestions = %+v, want the init call to use init.token_expr", suggestions)
	}
}

func TestPlanInitFlutterWritesImport(t *testing.T) {
	cases := map[string]struct {
		src       string
		wantAfter string // the import must come right after this text ("" = start of file)
	}{
		"after the last import": {
			src:       "import 'package:flutter/material.dart';\nimport 'app.dart' as app;\n\nvoid main() {\n  runApp(app.App());\n}\n",
			wantAfter: "import 'app.dart' as app;\n",
		},
		"after exports, before parts": { // Dart rejects an import after a part
			src:       "library main;\n\nimport 'a.dart';\nexport 'b.dart';\npart 'c.dart';\n\nvoid main() {\n  runApp(App());\n}\n",
			wantAfter: "export 'b.dart';\n",
		},
		"no imports": {
			src:       "void main() {\n  runApp(App());\n}\n",
			wantAfter: "",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := applyFlutterInit(t, flutterInitApp(t, tc.src, ""))
			if n := strings.Count(got, flutterImport); n != 1 {
				t.Fatalf("main.dart has %d SDK imports, want 1:\n%s", n, got)
			}
			if !strings.HasPrefix(got[strings.Index(got, tc.wantAfter)+len(tc.wantAfter):], flutterImport) {
				t.Errorf("import not right after %q:\n%s", tc.wantAfter, got)
			}
		})
	}
}

func TestPlanInitFlutterKeepsExistingImport(t *testing.T) {
	src := flutterImport + "\n\nvoid main() {\n  runApp(App());\n}\n"
	got := applyFlutterInit(t, flutterInitApp(t, src, ""))
	if n := strings.Count(got, flutterImport); n != 1 {
		t.Errorf("main.dart has %d SDK imports, want 1:\n%s", n, got)
	}
}

// initialize awaits SharedPreferences (a platform channel), which needs the
// binding: the call goes after WidgetsFlutterBinding.ensureInitialized().
func TestPlanInitFlutterAfterEnsureInitialized(t *testing.T) {
	cases := map[string]string{
		"statement": "void main() {\n  WidgetsFlutterBinding.ensureInitialized();\n  runApp(App());\n}\n",
		"variable":  "void main() async {\n  // keep the splash\n  WidgetsBinding wb = WidgetsFlutterBinding.ensureInitialized();\n  FlutterNativeSplash.preserve(widgetsBinding: wb);\n  runApp(App());\n}\n",
		"final":     "Future<void> main() async {\n    final binding = WidgetsFlutterBinding.ensureInitialized();\n    runApp(App());\n}\n",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			got := applyFlutterInit(t, flutterInitApp(t, src, ""))
			ensure := strings.Index(got, "ensureInitialized()")
			call := strings.Index(got, "AppStorys.initialize(")
			if ensure < 0 || call < 0 || call < ensure {
				t.Fatalf("init call is not after ensureInitialized():\n%s", got)
			}
			// Same indentation as the statement it follows, on its own line.
			lineStart := strings.LastIndex(got[:call], "\n") + 1
			ensureLine := strings.LastIndex(got[:ensure], "\n") + 1
			indent := got[ensureLine : ensureLine+len(got[ensureLine:])-len(strings.TrimLeft(got[ensureLine:], " \t"))]
			if got[lineStart:call] != indent {
				t.Errorf("init call indented %q, want %q:\n%s", got[lineStart:call], indent, got)
			}
		})
	}
}

func TestPlanInitFlutterFirstStatementWithoutBinding(t *testing.T) {
	got := applyFlutterInit(t, flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", ""))
	if !strings.Contains(got, "void main() {\n  AppStorys.initialize(") {
		t.Errorf("init call is not main()'s first statement:\n%s", got)
	}
}

func TestPlanInitFlutterRequiresUserAndIDs(t *testing.T) {
	dir := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", "5.0.2")
	app := testApp(t, dir)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, _ := scanPlatform(app, info)
	suggestions, err := planInitFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	var req string
	for _, s := range suggestions {
		if strings.Contains(s.Snippet, "AppStorys.initialize(") {
			req = strings.Join(s.Requires, " | ")
		}
	}
	for _, want := range []string{"APPSTORYS_APP_ID", "APPSTORYS_ACCOUNT_ID", "user"} {
		if !strings.Contains(req, want) {
			t.Errorf("Requires = %q, want it to mention %s", req, want)
		}
	}
}

// The steps the developer still owns are printed, and the pubspec step only
// while the app does not depend on the SDK.
func TestInitFlutterPrintsItsSteps(t *testing.T) {
	dir := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", "5.0.2")
	out := runRootCmd(t, dir, "init")
	for _, want := range []string{"APPSTORYS_APP_ID", "APPSTORYS_ACCOUNT_ID", "signed-in user's id", "desugaring"} {
		if !strings.Contains(out, want) {
			t.Errorf("init output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "to pubspec.yaml") {
		t.Errorf("init asks to add a dependency the app already has:\n%s", out)
	}

	bare := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", "")
	if out := runRootCmd(t, bare, "init"); !strings.Contains(out, "add `appstorys_sdk_3_0: 5.0.5` to pubspec.yaml") {
		t.Errorf("init output lacks the dependency step for an app without the SDK:\n%s", out)
	}
}

// 5.0.4 dropped flutter_local_notifications, the one dependency that needed
// desugaring, and added setUserId for a login after launch.
func TestInitFlutterStepsForTheAPIKeySDK(t *testing.T) {
	for _, lock := range []string{"", "5.0.5"} {
		out := runRootCmd(t, flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", lock), "init")
		if strings.Contains(out, "desugaring") {
			t.Errorf("lock %q: init asks for desugaring, which this SDK doesn't need:\n%s", lock, out)
		}
		for _, want := range []string{"APPSTORYS_API_TOKEN", "AppStorys.setUserId"} {
			if !strings.Contains(out, want) {
				t.Errorf("lock %q: init output lacks %q:\n%s", lock, want, out)
			}
		}
	}
}
