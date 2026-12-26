package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
)

const tuistApp = `import ProjectDescription
let project = Project(name: "A", targets: [.target(name: "A", product: .app, sources: ["Sources/**"], dependencies: [DEPS])])
`

func TestTuistDependency(t *testing.T) {
	swiftPackage := "import PackageDescription\nlet package = Package(name: \"D\", dependencies: [\n  .package(\n    url: \"https://github.com/appversal/Appstorys_iOS\",\n    from: \"5.0.6\"\n  ),\n])\n"
	app := "import SwiftUI\n@main struct A: App { var body: some Scene { WindowGroup { Text(\"x\") } } }\n"
	for _, tc := range []struct {
		name   string
		files  map[string]string
		status string
		want   string
	}{
		{"none", map[string]string{"Project.swift": strings.Replace(tuistApp, "DEPS", "", 1)}, CheckFail, "Tuist/Package.swift"},
		{"linked", map[string]string{"Project.swift": strings.Replace(tuistApp, "DEPS", `.external(name: "AppStorys_iOS")`, 1), "Tuist/Package.swift": swiftPackage}, CheckPass, ""},
		{"not linked", map[string]string{"Project.swift": strings.Replace(tuistApp, "DEPS", "", 1), "Tuist/Package.swift": swiftPackage}, CheckFail, `.external(name: "AppStorys_iOS")`},
		{"old version", map[string]string{"Project.swift": strings.Replace(tuistApp, "DEPS", `.external(name: "AppStorys_iOS")`, 1), "Tuist/Package.swift": strings.Replace(swiftPackage, "5.0.6", "5.0.0", 1)}, CheckWarn, "5.0.0"},
		{"in the project", map[string]string{"Project.swift": strings.Replace(tuistApp, "DEPS", `.package(product: "AppStorys_iOS")`, 1) + `let p = [Package.remote(url: "https://github.com/appversal/Appstorys_iOS", requirement: .exact("5.0.6"))]`}, CheckPass, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "Sources/A.swift", app)
			for name, body := range tc.files {
				writeFile(t, root, name, body)
			}
			report, err := buildStatus(&App{Config: &config.Config{}, Root: root})
			if err != nil {
				t.Fatal(err)
			}
			c := statusCheck(t, report, "sdk.dependency")
			if c.Status != tc.status || !strings.Contains(c.Reason+c.Manual, tc.want) {
				t.Errorf("got %+v", c)
			}
			if strings.Contains(c.Manual, "project.pbxproj") {
				t.Errorf("Tuist writes the Xcode project itself: %s", c.Manual)
			}
		})
	}
}

// The generated Xcode project may be there: init must not write to it.
func TestInitLeavesTuistsXcodeProjectAlone(t *testing.T) {
	root := t.TempDir()
	project, err := os.ReadFile("../../testdata/fixtures/ios/xcodeproj-buildable/Sample.xcodeproj/project.pbxproj")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "Sources/A.swift", "import SwiftUI\n@main struct A: App { var body: some Scene { WindowGroup { Text(\"x\") } } }\n")
	writeFile(t, root, "Project.swift", strings.Replace(tuistApp, "DEPS", "", 1))
	writeFile(t, root, "A.xcodeproj/project.pbxproj", string(project))
	var out bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--root", root, "--no-color", "init"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); strings.Contains(s, "+++ b/A.xcodeproj") || !strings.Contains(s, "Tuist/Package.swift") || !strings.Contains(s, "AppStorys.initialize(") {
		t.Errorf("init:\n%s", s)
	}
}
