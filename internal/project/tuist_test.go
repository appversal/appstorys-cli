package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func tuistApp(t *testing.T, files map[string]string) string {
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

const tuistManifest = `import ProjectDescription
func app(name: String) -> Target {
    .target(name: name, product: .app, sources: "Mail/**", dependencies: [.target(name: "Core")])
}
let project = Project(name: "Mail", targets: [
    app(name: "Mail"),
    .target(name: "Share", product: .appExtension, sources: ["Share/**", "Mail/Views/**"]),
    Target(name: "Core", product: .framework, sources: [.glob("Core/**/*.swift", excluding: ["Mail/Old/**"])]),
    .target(name: "Tests", product: .unitTests, sources: "Tests/**"),
])
`

func TestTuistProject(t *testing.T) {
	files := map[string]string{
		"Project.swift":                tuistManifest,
		"Tuist/Package.swift":          "import PackageDescription",
		"Tuist/ProjectHelpers/A.swift": "import ProjectDescription",
		"Mail/App.swift":               "",
		"Mail/Views/List.swift":        "",
		"Mail/Old/Kept.swift":          "",
		"Share/Share.swift":            "",
		"Core/Net/Client.swift":        "",
		"Tests/AppTests.swift":         "",
		"Unlisted/Something.swift":     "",
	}
	root := tuistApp(t, files)
	infos, err := Detect(root, nil)
	if err != nil || len(infos) != 1 || infos[0].Platform != IOS {
		t.Fatalf("Detect = %+v, %v", infos, err)
	}
	got, err := NewIOSAdapter().Files(root)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if s := strings.Join(got, " "); s != "Mail/App.swift Mail/Old/Kept.swift Mail/Views/List.swift Unlisted/Something.swift" {
		t.Errorf("app files = %s", s)
	}
	if mods, _ := IOSModuleFiles(root); !slices.Equal(mods, []string{"Core/Net/Client.swift"}) {
		t.Errorf("module files = %v", mods)
	}
}

func TestTuistWorkspace(t *testing.T) {
	root := tuistApp(t, map[string]string{
		"Workspace.swift":                  "import ProjectDescription\nlet workspace = Workspace(name: \"W\", projects: [\"Projects/**\"])",
		"Projects/App/Project.swift":       "import ProjectDescription\nlet project = Project(name: \"A\", targets: [.target(name: \"A\", product: .app, sources: [\"Sources/**\"])])",
		"Projects/App/Sources/App.swift":   "",
		"Projects/Core/Project.swift":      "import ProjectDescription\nlet project = Project(name: \"C\", targets: [.target(name: \"C\", product: .staticFramework, sources: [\"Sources/**\"])])",
		"Projects/Core/Sources/Core.swift": "",
	})
	got, err := NewIOSAdapter().Files(root)
	if err != nil || !slices.Equal(got, []string{"Projects/App/Sources/App.swift"}) {
		t.Errorf("app files = %v, %v", got, err)
	}
	if ok, _, _ := NewIOSAdapter().Detect(root); !ok {
		t.Error("the workspace wasn't detected")
	}
}

// A file that only shares the manifest's name is no Tuist project.
func TestProjectSwiftOfAnotherKind(t *testing.T) {
	root := tuistApp(t, map[string]string{"Project.swift": "struct Project {}"})
	if ok, _, _ := NewIOSAdapter().Detect(root); ok {
		t.Error("detected")
	}
}
