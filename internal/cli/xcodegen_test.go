package cli

import (
	"os"
	"strings"
	"testing"
)

const xcodegenSpec = `name: Sample
targets:
  Sample:
    type: application
    platform: iOS
    sources: [Sources]
`

const swiftUIApp = "import SwiftUI\n\n@main struct A: App {\n    var body: some Scene {\n        WindowGroup {\n            Text(\"x\")\n        }\n    }\n}\n"

// init writes the package into the spec, never into the project generated from
// it, and leaves the key and the generating to the developer.
func TestInitXcodeGen(t *testing.T) {
	pbx, err := os.ReadFile("../../testdata/fixtures/ios/xcodeproj-buildable/Sample.xcodeproj/project.pbxproj")
	if err != nil {
		t.Fatal(err)
	}
	for name, extra := range map[string]map[string]string{
		"not generated yet": {},
		"generated":         {"Sample.xcodeproj/project.pbxproj": string(pbx)},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeFiles(t, with(map[string]string{"project.yml": xcodegenSpec, "Sources/A.swift": swiftUIApp}, extra))
			gitInitCommit(t, root)
			out := runRootCmd(t, root, "init", "--apply", "--build")
			spec := readRootFile(t, root, "project.yml")
			if !strings.Contains(spec, "url: https://github.com/appversal/Appstorys_iOS") || !strings.Contains(spec, "- package: Appstorys_iOS") {
				t.Errorf("project.yml =\n%s", spec)
			}
			if !strings.Contains(readRootFile(t, root, "Sources/A.swift"), "AppStorys.initialize(") {
				t.Error("no init call")
			}
			if g := extra["Sample.xcodeproj/project.pbxproj"]; g != "" && readRootFile(t, root, "Sample.xcodeproj/project.pbxproj") != g {
				t.Error("the generated project was changed")
			}
			for _, want := range []string{"xcodegen generate", "APPSTORYS_API_TOKEN", "AppStorysAPIToken", "Build        not run: ", "Swift package, added to project.yml"} {
				if !strings.Contains(out, want) {
					t.Errorf("no %q in\n%s", want, out)
				}
			}
			if strings.Contains(out, "in Xcode (File") {
				t.Errorf("sends the developer to Xcode:\n%s", out)
			}
			r, _ := runStatusJSON(t, root)
			if c := statusCheck(t, r, "sdk.dependency"); c.Status != CheckPass || c.File != "project.yml" {
				t.Errorf("sdk.dependency = %+v", c)
			}
		})
	}
}

func TestXcodeGenSpecTheCLICantEdit(t *testing.T) {
	spec := "name: Sample\ninclude: [base.yml]\n"
	root := writeFiles(t, map[string]string{"project.yml": spec, "Sources/A.swift": swiftUIApp})
	gitInitCommit(t, root)
	out := runRootCmd(t, root, "init", "--apply")
	if got := readRootFile(t, root, "project.yml"); got != spec {
		t.Errorf("project.yml =\n%s", got)
	}
	for _, want := range []string{"it uses include", "packages:", "- package: Appstorys_iOS", "`product: AppStorys_iOS`", "xcodegen generate"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	r, _ := runStatusJSON(t, root)
	if c := statusCheck(t, r, "sdk.dependency"); c.Status != CheckFail || !strings.Contains(c.Manual, "project.yml") {
		t.Errorf("sdk.dependency = %+v", c)
	}
}

func TestXcodeGenDeclaredNotLinked(t *testing.T) {
	root := writeFiles(t, map[string]string{"project.yml": "packages:\n  SDK:\n    url: https://github.com/appversal/Appstorys_iOS\n    exactVersion: 5.0.6\n" + xcodegenSpec, "Sources/A.swift": swiftUIApp})
	r, _ := runStatusJSON(t, root)
	if c := statusCheck(t, r, "sdk.dependency"); c.Status != CheckFail || !strings.Contains(c.Reason, "no application target") || c.Next == "" {
		t.Errorf("sdk.dependency = %+v", c)
	}
}
