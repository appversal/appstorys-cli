package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

func findCheck(r StatusReport, id string) *StatusCheck {
	for i := range r.Checks {
		if r.Checks[i].ID == id {
			return &r.Checks[i]
		}
	}
	return nil
}

func runStatusJSON(t *testing.T, root string) (StatusReport, error) {
	t.Helper()
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--root", root, "status", "--format", "json"})
	runErr := cmd.Execute()

	var env struct {
		SchemaVersion int
		Data          StatusReport
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("status output is not a JSON envelope: %v\n%s", err, out.String())
	}
	if env.SchemaVersion != 1 {
		t.Fatalf("schemaVersion = %d, want 1", env.SchemaVersion)
	}
	return env.Data, runErr
}

func wantExit(t *testing.T, err error, code int) {
	t.Helper()
	if code == ExitOK {
		if err != nil {
			t.Fatalf("Execute() error = %v, want success", err)
		}
		return
	}
	var cliErr *CLIError
	if !errors.As(err, &cliErr) || cliErr.Code != code {
		t.Fatalf("Execute() error = %v, want exit %d", err, code)
	}
}

func wantStatus(t *testing.T, r StatusReport, id, status string) *StatusCheck {
	t.Helper()
	c := findCheck(r, id)
	if c == nil {
		t.Fatalf("no %s check in %+v", id, r.Checks)
	}
	if c.Status != status {
		t.Fatalf("%s status = %q (%s), want %q", id, c.Status, c.Reason, status)
	}
	return c
}

func TestStatusFailingScreenPointsAtSuggestion(t *testing.T) {
	root := "../../testdata/fixtures/flutter/routes-app"
	r, err := runStatusJSON(t, root)
	wantExit(t, err, ExitFindings)

	wantStatus(t, r, "sdk.dependency", CheckPass)
	wantStatus(t, r, "init.location", CheckPass)
	wantStatus(t, r, "screen.tracked:HomeScreen", CheckPass)
	c := wantStatus(t, r, "screen.tracked:SettingsScreen", CheckFail)
	// SettingsScreen (stateful, no Stack) is fixed by wrapping its route.
	want := "appstorys-cli integrate --suggestion " + suggest.StableID("screen", "lib/main.dart", "wrap-open-/settings-SettingsScreen") + " --diff --root " + root
	if c.Next != want {
		t.Errorf("Next = %q, want %q", c.Next, want)
	}
	if r.Complete {
		t.Error("Complete = true with a failing check")
	}
}

func TestStatusReactNativeOverlayUsesScreenWrap(t *testing.T) {
	r, err := runStatusJSON(t, "../../testdata/fixtures/reactnative/navigator-app")
	wantExit(t, err, ExitFindings)

	tracked := wantStatus(t, r, "screen.tracked:Settings", CheckFail)
	overlay := wantStatus(t, r, "screen.overlay:Settings", CheckFail)
	if tracked.Next == "" || overlay.Next != tracked.Next {
		t.Errorf("overlay Next = %q, want the same <AppStorys.Screen> suggestion as tracking (%q)", overlay.Next, tracked.Next)
	}
}

func TestStatusMissingInitSkipsDependentChecks(t *testing.T) {
	r, err := runStatusJSON(t, "../../testdata/fixtures/android/init-missing-app")
	wantExit(t, err, ExitFindings)

	c := wantStatus(t, r, "init.present", CheckFail)
	if !strings.HasPrefix(c.Next, "appstorys-cli init ") {
		t.Errorf("init.present Next = %q, want the init command", c.Next)
	}
	wantStatus(t, r, "init.single", CheckSkip)
	wantStatus(t, r, "init.location", CheckSkip)
	if findCheck(r, "lint.init-missing") != nil {
		t.Error("lint.init-missing duplicates init.present and should be left out")
	}
}

func TestStatusMisplacedInit(t *testing.T) {
	r, err := runStatusJSON(t, "../../testdata/fixtures/android/doctor-broken")
	wantExit(t, err, ExitFindings)

	c := wantStatus(t, r, "init.location", CheckFail)
	if !strings.Contains(c.Reason, "BrokenApp") || c.Manual == "" {
		t.Errorf("init.location = %+v, want the doctor reason and manual instructions", c)
	}
}

// No discovered screens must never read as a complete integration.
func TestStatusNoScreensIsNotComplete(t *testing.T) {
	r, err := runStatusJSON(t, "../../testdata/fixtures/flutter/sample-app")
	wantExit(t, err, ExitOK)

	wantStatus(t, r, "screens.discovered", CheckUnknown)
	if r.Complete {
		t.Error("Complete = true although no screens were checked")
	}
}

func TestStatusIDsAreUnique(t *testing.T) {
	for _, root := range []string{
		"../../testdata/fixtures/android/sample-app",
		"../../testdata/fixtures/flutter/routes-app",
		"../../testdata/fixtures/reactnative/navigator-app",
	} {
		r, _ := runStatusJSON(t, root)
		seen := map[string]bool{}
		for _, c := range r.Checks {
			key := c.Platform + "/" + c.ID
			if seen[key] {
				t.Errorf("%s: duplicate check ID %s", root, key)
			}
			seen[key] = true
		}
	}
}

// iOS used to be detected but unsupported: every scanner command exited
// 3. It now runs the same pipeline as the other platforms, so status must
// produce a checklist rather than ExitProjectUnsupported.
func TestStatusIOSIsSupported(t *testing.T) {
	for _, root := range []string{
		"../../testdata/fixtures/ios/minimal",
		"../../testdata/fixtures/ios/sample-app",
	} {
		cmd := NewRootCmd()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetArgs([]string{"--root", root, "status"})
		var cliErr *CLIError
		if err := cmd.Execute(); errors.As(err, &cliErr) && cliErr.Code == ExitProjectUnsupported {
			t.Errorf("status %s = ExitProjectUnsupported, want a checklist (err=%v)", root, err)
		}
	}
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDetectSDKDependency(t *testing.T) {
	tests := []struct {
		name     string
		platform project.Platform
		files    map[string]string
		found    bool
		version  string
		file     string
	}{
		{
			name: "gradle kts coordinate", platform: project.Android,
			files: map[string]string{"app/build.gradle.kts": "dependencies {\n    implementation(\"com.github.appversal:AppStorys-Android-SDK-Downgraded:5.0.2\")\n}\n"},
			found: true, version: "5.0.2", file: "app/build.gradle.kts",
		},
		{
			name: "version catalog with version.ref", platform: project.Android,
			files: map[string]string{
				"gradle/libs.versions.toml": "[versions]\nappstorys = \"5.0.1\"\n\n[libraries]\nappstorys = { module = \"com.github.appversal:AppStorys-Android-SDK-Downgraded\", version.ref = \"appstorys\" }\n",
				"app/build.gradle.kts":      "dependencies { implementation(libs.appstorys) }\n",
			},
			found: true, version: "5.0.1", file: "gradle/libs.versions.toml",
		},
		{
			name: "gradle without the SDK", platform: project.Android,
			files: map[string]string{"app/build.gradle.kts": "dependencies {}\n"},
		},
		{
			name: "pubspec.lock wins over pubspec.yaml", platform: project.Flutter,
			files: map[string]string{
				"pubspec.yaml": "dependencies:\n  appstorys_sdk_3_0: ^5.0.0\n",
				"pubspec.lock": "packages:\n  appstorys_sdk_3_0:\n    dependency: \"direct main\"\n    source: hosted\n    version: \"5.0.2\"\n  other:\n    version: \"1.0.0\"\n",
			},
			found: true, version: "5.0.2", file: "pubspec.lock",
		},
		{
			name: "pubspec git dependency has no static version", platform: project.Flutter,
			files: map[string]string{"pubspec.yaml": "dependencies:\n  appstorys_sdk_3_0:\n    git: https://example.com/sdk.git\n"},
			found: true, version: "", file: "pubspec.yaml",
		},
		{
			name: "package-lock wins over package.json", platform: project.ReactNative,
			files: map[string]string{
				"package.json":      `{"dependencies": {"@appstorys/appstorys-react-native": "^5.0.0"}}`,
				"package-lock.json": `{"packages": {"node_modules/@appstorys/appstorys-react-native": {"version": "5.0.3"}}}`,
			},
			found: true, version: "5.0.3", file: "package-lock.json",
		},
		{
			name: "package.json file: dependency has no static version", platform: project.ReactNative,
			files: map[string]string{"package.json": `{"dependencies": {"@appstorys/appstorys-react-native": "file:../sdk"}}`},
			found: true, version: "", file: "package.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dep, err := detectSDKDependency(writeFiles(t, tt.files), tt.platform)
			if err != nil {
				t.Fatalf("detectSDKDependency() error = %v", err)
			}
			if dep.Found != tt.found || dep.Version != tt.version || dep.File != tt.file {
				t.Errorf("got %+v, want found=%v version=%q file=%q", dep, tt.found, tt.version, tt.file)
			}
		})
	}
}

func TestDependencyCheckStatuses(t *testing.T) {
	tests := []struct {
		dep  sdkDependency
		want string
	}{
		{sdkDependency{}, CheckFail},
		{sdkDependency{Found: true}, CheckUnknown},
		{sdkDependency{Found: true, Version: "^5.0.2"}, CheckPass},
		{sdkDependency{Found: true, Version: "4.9.0"}, CheckWarn},
	}
	for _, tt := range tests {
		if got := dependencyCheck(project.Flutter, tt.dep, "5.0.2").Status; got != tt.want {
			t.Errorf("dependencyCheck(%+v) = %q, want %q", tt.dep, got, tt.want)
		}
	}
}
