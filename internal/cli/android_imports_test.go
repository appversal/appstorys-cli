package cli

import (
	"slices"
	"strings"
	"testing"
)

const (
	navApp = "import androidx.compose.runtime.Composable\n\n@Composable\nfun Nav() {\n    NavHost(navController = c, startDestination = \"home\") {\n        composable(\"home\") {\n            Home()\n        }\n    }\n}\n"
	navRel = "app/src/main/java/com/app/Nav.kt"
	effect = "import androidx.compose.runtime.LaunchedEffect\n"
)

func navProject(nav string, more map[string]string) map[string]string {
	files := legacyAndroid(androidDep, androidImport, `AppStorys.initialize(token = BuildConfig.T)`)
	files[navRel] = "package com.app\n\n" + nav
	for rel, src := range more {
		files[rel] = src
	}
	return files
}

// What integrate writes has to compile: each name it adds is imported once.
func TestAndroidIntegrateImportsWhatItAdds(t *testing.T) {
	const overlay = "import com.appversal.appstorys.ui.overlayElements\n"
	other := map[string]string{"app/src/main/java/com/app/Old.kt": "package com.app\n\n" + overlay + "\nfun old() {}\n"}
	for name, tc := range map[string]struct {
		nav    string
		more   map[string]string
		want   []string
		absent []string
		step   bool
	}{
		"nothing imported":         {navApp, nil, []string{effect, androidImport}, nil, true},
		"another file has it":      {navApp, other, []string{effect, androidImport, overlay}, nil, false},
		"the effect is there":      {effect + navApp, nil, []string{effect}, nil, true},
		"through its package":      {"import androidx.compose.runtime.*\n" + navApp, nil, nil, []string{effect}, true},
		"overlay already imported": {overlay + navApp, nil, []string{overlay, effect}, nil, false},
		"the SDK package":          {"import com.appversal.appstorys.*\n" + navApp, nil, []string{effect}, []string{androidImport}, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeFiles(t, navProject(tc.nav, tc.more))
			gitInitCommit(t, root)
			out := runRootCmd(t, root, "integrate", "--apply")
			src := readRootFile(t, root, navRel)
			for _, call := range []string{"LaunchedEffect(Unit)", "overlayElements()"} {
				if !strings.Contains(src, call) {
					t.Fatalf("no %s:\n%s", call, src)
				}
			}
			for _, w := range tc.want {
				if n := strings.Count(src, w); n != 1 {
					t.Errorf("%q is there %d times:\n%s", w, n, src)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(src, a) {
					t.Errorf("%q isn't needed:\n%s", a, src)
				}
			}
			// The package of overlayElements is only known from the app itself.
			if got := strings.Contains(out, "import overlayElements") && strings.Contains(out, navRel); got != tc.step {
				t.Errorf("the overlay's import is left to the developer = %v, want %v:\n%s", got, tc.step, out)
			}
		})
	}
}

// Each import comes with the change that needs it, and only then.
func TestAndroidImportsFollowTheirCalls(t *testing.T) {
	other := map[string]string{"app/src/main/java/com/app/Old.kt": "package com.app\nimport com.appversal.appstorys.ui.overlayElements\n"}
	for only, want := range map[string][3]bool{"overlay": {false, false, true}, "screen": {true, true, false}} {
		root := writeFiles(t, navProject(navApp, other))
		gitInitCommit(t, root)
		runRootCmd(t, root, "integrate", "--apply", "--only", only)
		src := readRootFile(t, root, navRel)
		got := [3]bool{strings.Contains(src, effect), strings.Contains(src, androidImport), strings.Contains(src, "import com.appversal.appstorys.ui.overlayElements")}
		if got != want {
			t.Errorf("--only %s: effect, SDK, overlay imports = %v, want %v:\n%s", only, got, want, src)
		}
	}
	// With only the screens asked for, the overlay's import isn't a step.
	root := writeFiles(t, navProject(navApp, nil))
	if out := runRootCmd(t, root, "integrate", "--only", "screen"); strings.Contains(out, "import overlayElements") {
		t.Errorf("a step for a change that wasn't asked for:\n%s", out)
	}
}

// The overlay in an Activity's setContent needs its import too.
func TestAndroidActivityOverlayImport(t *testing.T) {
	files := navProject(navApp, nil)
	delete(files, navRel)
	files["app/src/main/AndroidManifest.xml"] = `<manifest xmlns:android="http://schemas.android.com/apk/res/android"><application android:name=".App"><activity android:name=".MainActivity"/></application></manifest>`
	const rel = "app/src/main/java/com/app/MainActivity.kt"
	files[rel] = "package com.app\n\nimport android.os.Bundle\n\nclass MainActivity : ComponentActivity() {\n    override fun onCreate(b: Bundle?) {\n        super.onCreate(b)\n        setContent {\n            Home()\n        }\n    }\n}\n"
	out := runRootCmd(t, writeFiles(t, files), "integrate")
	if !strings.Contains(out, "import overlayElements") || !strings.Contains(out, rel) {
		t.Errorf("no step for the overlay's import:\n%s", out)
	}
	files["app/src/main/java/com/app/Old.kt"] = "package com.app\nimport com.appversal.appstorys.ui.overlayElements\n"
	out = runRootCmd(t, writeFiles(t, files), "integrate", "--diff")
	if !slices.Contains(strings.Split(out, "\n"), "+import com.appversal.appstorys.ui.overlayElements") || strings.Contains(out, "Android: import") {
		t.Errorf("the import isn't copied from the app's other file:\n%s", out)
	}
}

// setup writes the same changes, so it leaves the same step.
func TestAndroidSetupSaysWhatToImport(t *testing.T) {
	root := writeFiles(t, navProject(navApp, nil))
	gitInitCommit(t, root)
	if out := runRootCmd(t, root, "setup"); !strings.Contains(out, "import overlayElements") {
		t.Errorf("not in the dry run:\n%s", out)
	}
	if out := runRootCmd(t, root, "setup", "--apply"); !strings.Contains(out, "import overlayElements") {
		t.Errorf("not in the report:\n%s", out)
	}
}
