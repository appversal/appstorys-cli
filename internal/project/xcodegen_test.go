package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestXcodeGenIsDetected(t *testing.T) {
	for name, tc := range map[string]struct {
		spec string
		want bool
	}{
		"a spec":         {"name: A\ntargets:\n  A:\n    type: application\n", true},
		"with includes":  {"name: A\ninclude: [base.yml]\n", true},
		"another tool's": {"name: A\nversion: 1\n", false},
		"not yaml":       {"name: [", false},
	} {
		root := writeTree(t, map[string]string{"project.yml": tc.spec, "Sources/A.swift": "import SwiftUI\n"})
		ok, info, err := NewIOSAdapter().Detect(root)
		if err != nil || ok != tc.want || ok && info.MarkerFiles[0] != "project.yml" {
			t.Errorf("%s: %v %+v %v", name, ok, info, err)
		}
	}
}

// A spec's targets say which files are the app's, as an Xcode project's do.
func TestXcodeGenMembership(t *testing.T) {
	root := writeTree(t, map[string]string{
		"project.yml": `name: A
targets:
  A:
    type: application
    platform: iOS
    sources:
      - App
      - path: Shared
        excludes: ["Old/**", "*.gen.swift"]
      - Single.swift
  Watch:
    type: application
    platform: watchOS
    sources: WatchApp
  Ext:
    type: app-extension
    platform: iOS
    sources: [Ext]
  Kit:
    type: framework
    platform: iOS
    sources: Kit
  Tests:
    type: bundle.unit-test
    platform: iOS
    sources: {path: Tests}
  Odd:
    templates: [Base]
    sources: [Odd]
`,
		"App/A.swift": "", "Shared/B.swift": "", "Shared/Old/C.swift": "", "Shared/D.gen.swift": "", "Single.swift": "",
		"WatchApp/W.swift": "", "Ext/E.swift": "", "Kit/K.swift": "", "Tests/T.swift": "", "Odd/O.swift": "",
	})
	files, err := NewIOSAdapter().Files(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(files, " "), "App/A.swift Odd/O.swift Shared/B.swift Single.swift WatchApp/W.swift"; got != want {
		t.Errorf("files = %s\nwant    %s", got, want)
	}
	if m, _ := IOSModuleFiles(root); strings.Join(m, " ") != "Kit/K.swift" {
		t.Errorf("modules = %v", m)
	}
	if elsewhere := IOSOtherPlatforms(root); !elsewhere("WatchApp/W.swift") || elsewhere("App/A.swift") {
		t.Error("the watch app's files aren't told apart")
	}
}

func applyInserts(src string, in []Insertion) string {
	for i := len(in) - 1; i >= 0; i-- {
		src = src[:in[i].At] + in[i].Text + src[in[i].At:]
	}
	return src
}

func TestXcodeGenPackageEdit(t *testing.T) {
	pkg := XcodeGenPackage{Name: "Appstorys_iOS", URL: "https://example.com/sdk", Version: "5.0.6", Product: "AppStorys_iOS"}
	const entry = "  Appstorys_iOS:\n    url: https://example.com/sdk\n    from: \"5.0.6\"\n"
	const dep = "      - package: Appstorys_iOS\n        product: AppStorys_iOS\n"
	for name, tc := range map[string]struct{ spec, want string }{
		"both lists there": {
			"name: A\npackages:\n  # images\n  K:\n    url: u\n    from: \"1.0.0\"\ntargets:\n  A:\n    type: application\n    platform: iOS\n    dependencies:\n      - package: K\n    sources: [S]\n",
			"name: A\npackages:\n" + entry + "  # images\n  K:\n    url: u\n    from: \"1.0.0\"\ntargets:\n  A:\n    type: application\n    platform: iOS\n    dependencies:\n" + dep + "      - package: K\n    sources: [S]\n",
		},
		"neither there": {
			"name: A\n# the targets\ntargets:\n  A:\n    type: application\n    platform: iOS\n  T:\n    type: bundle.unit-test\n    platform: iOS\n",
			"name: A\npackages:\n" + entry + "# the targets\ntargets:\n  A:\n    type: application\n    dependencies:\n" + dep + "    platform: iOS\n  T:\n    type: bundle.unit-test\n    platform: iOS\n",
		},
		"a dash at the key's column": {
			"name: A\ntargets:\n    A:\n        type: application\n        platform: [iOS]\n        dependencies:\n        - sdk: X.framework\n",
			"name: A\npackages:\n    Appstorys_iOS:\n        url: https://example.com/sdk\n        from: \"5.0.6\"\ntargets:\n    A:\n        type: application\n        platform: [iOS]\n        dependencies:\n        - package: Appstorys_iOS\n          product: AppStorys_iOS\n        - sdk: X.framework\n",
		},
		"declared, not linked": {
			"name: A\npackages:\n  SDK:\n    url: https://example.com/sdk\n    from: \"5.0.6\"\ntargets:\n  A:\n    type: application\n    platform: iOS\n",
			"name: A\npackages:\n  SDK:\n    url: https://example.com/sdk\n    from: \"5.0.6\"\ntargets:\n  A:\n    type: application\n    dependencies:\n      - package: SDK\n        product: AppStorys_iOS\n    platform: iOS\n",
		},
		"already there": {
			"name: A\npackages:\n  SDK:\n    url: https://example.com/sdk.git\n    from: \"5.0.6\"\ntargets:\n  A:\n    type: application\n    platform: iOS\n    dependencies:\n      - package: SDK\n        product: AppStorys_iOS\n",
			"",
		},
	} {
		in, why := PlanXcodeGenPackage([]byte(tc.spec), pkg)
		if why != "" {
			t.Errorf("%s: declined: %s", name, why)
			continue
		}
		want := tc.want
		if want == "" {
			want = tc.spec
		}
		if got := applyInserts(tc.spec, in); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, want)
		}
	}
}

// Where a line can't be added for sure, nothing is, and the reason is given.
func TestXcodeGenPackageEditDeclines(t *testing.T) {
	pkg := XcodeGenPackage{Name: "Appstorys_iOS", URL: "https://example.com/sdk", Version: "5.0.6", Product: "AppStorys_iOS"}
	for name, tc := range map[string]struct{ spec, why string }{
		"includes":      {"name: A\ninclude: [b.yml]\ntargets:\n  A:\n    type: application\n    platform: iOS\n", "include"},
		"templates":     {"name: A\ntargets:\n  A:\n    templates: [T]\n    type: application\n    platform: iOS\n", "template"},
		"two apps":      {"name: A\ntargets:\n  A:\n    type: application\n    platform: iOS\n  B:\n    type: application\n    platform: iOS\n", "2 iOS application targets"},
		"no app":        {"name: A\ntargets:\n  A:\n    type: framework\n    platform: iOS\n", "no iOS application target"},
		"an alias":      {"name: A\nx: &d\n  - sdk: X\ntargets:\n  A:\n    type: application\n    platform: iOS\n    dependencies: *d\n", "anchors"},
		"a flow list":   {"name: A\ntargets:\n  A:\n    type: application\n    platform: iOS\n    dependencies: [{sdk: X}]\n", "one line"},
		"a flow map":    {"name: A\npackages: {}\ntargets:\n  A:\n    type: application\n    platform: iOS\n", "one line"},
		"windows lines": {"name: A\r\ntargets:\r\n  A:\r\n    type: application\r\n    platform: iOS\r\n", "line endings"},
	} {
		if in, why := PlanXcodeGenPackage([]byte(tc.spec), pkg); len(in) > 0 || !strings.Contains(why, tc.why) {
			t.Errorf("%s: %v, %q", name, in, why)
		}
	}
}
