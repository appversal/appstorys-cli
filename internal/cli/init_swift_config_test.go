package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// The minimal SwiftUI app that builds in Xcode as it is: one application
// target, a generated Info.plist, no xcconfig.
const xcodeprojBuildable = "../../testdata/fixtures/ios/xcodeproj-buildable"

// initAndApplySwift plans everything `init` writes for an iOS app (the call,
// the package, the key wiring), applies it and returns the config plan.
func initAndApplySwift(t *testing.T, root string) swiftConfigPlan {
	t.Helper()
	app := testApp(t, root)
	info, ok := mustDetect(t, app, project.IOS)
	if !ok {
		t.Fatal("ios not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	call, err := planInitSwift(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	deps, err := planInitSwiftDependency(app)
	if err != nil {
		t.Fatal(err)
	}
	config, err := planInitSwiftConfig(app, len(call) > 0)
	if err != nil {
		t.Fatal(err)
	}
	all := append(append(call, deps.Suggestions...), config.Suggestions...)
	if err := applySuggestions(root, all); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}
	return config
}

// "Configure" without the key: init creates AppStorys.xcconfig with an empty
// APPSTORYS_API_TOKEN and bases the app target's configurations on it, and
// creates AppStorys-Info.plist (only AppStorysAPIToken = $(APPSTORYS_API_TOKEN))
// as the target's INFOPLIST_FILE, which Xcode merges into the Info.plist it
// generates. The developer pastes the key into one file.
func TestPlanInitSwiftConfigWiresTheKeyWithoutAValue(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	config := initAndApplySwift(t, root)

	if config.Xcconfig != "AppStorys.xcconfig" {
		t.Errorf("Xcconfig = %q, want AppStorys.xcconfig beside the .xcodeproj", config.Xcconfig)
	}
	if len(config.Steps) != 0 {
		t.Errorf("Steps = %v, want none: the target generates its Info.plist and has no xcconfig", config.Steps)
	}
	plist := readRootFile(t, root, "AppStorys-Info.plist")
	if !strings.Contains(plist, "<key>AppStorysAPIToken</key>\n\t<string>$(APPSTORYS_API_TOKEN)</string>") {
		t.Errorf("AppStorys-Info.plist does not carry the key from the setting:\n%s", plist)
	}
	xc := readRootFile(t, root, "AppStorys.xcconfig")
	if !strings.Contains(xc, "\nAPPSTORYS_API_TOKEN =\n") {
		t.Errorf("AppStorys.xcconfig does not define an empty APPSTORYS_API_TOKEN:\n%s", xc)
	}

	pbx := readRootFile(t, root, "Sample.xcodeproj/project.pbxproj")
	target, _ := project.PBXAppTargetID(pbx)
	configs := project.PBXTargetBuildConfigs(pbx, target)
	if len(configs) == 0 {
		t.Fatal("the app target has no build configurations")
	}
	for _, cfg := range configs {
		base, ok := project.PBXObjectAttr(pbx, cfg, "baseConfigurationReference")
		if !ok || !project.PBXObjectDefined(pbx, base) {
			t.Errorf("configuration %s is not based on a defined xcconfig reference (%q)", cfg, base)
		}
		if p, ok := project.PBXFilePath(pbx, "Sample.xcodeproj/project.pbxproj", base); !ok || p != "AppStorys.xcconfig" {
			t.Errorf("the base configuration resolves to %q, want AppStorys.xcconfig", p)
		}
		if v, ok := project.PBXBuildSetting(pbx, cfg, "INFOPLIST_FILE"); !ok || v != "AppStorys-Info.plist" {
			t.Errorf("INFOPLIST_FILE = %q, want AppStorys-Info.plist", v)
		}
	}
	// The project-level configuration is not the app's: left as it was.
	projectID, _ := project.PBXProjectObjectID(pbx)
	for _, cfg := range project.PBXTargetBuildConfigs(pbx, projectID) {
		if _, ok := project.PBXObjectAttr(pbx, cfg, "baseConfigurationReference"); ok {
			t.Errorf("the project-level configuration %s was given a base configuration", cfg)
		}
	}
	if dangling := danglingIDs(t, pbx); len(dangling) != 0 {
		t.Errorf("the written project points at undefined ids: %v", dangling)
	}
	if strings.Count(pbx, "{") != strings.Count(pbx, "}") || strings.Count(pbx, "(") != strings.Count(pbx, ")") {
		t.Error("the written project's braces or parentheses do not balance")
	}

	// A second run proposes nothing: the key is wired.
	again, err := planInitSwiftConfig(testApp(t, root), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Suggestions) != 0 {
		t.Errorf("a second plan proposed %d change(s)", len(again.Suggestions))
	}
}

// A target that already has an xcconfig (IceCubesApp's shape) keeps it: init
// includes AppStorys.xcconfig from it, with #include? so a missing file does
// not break the build, instead of replacing the developer's base configuration.
func TestPlanInitSwiftConfigIncludesFromAnExistingXcconfig(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	pbxPath := filepath.Join(root, "Sample.xcodeproj/project.pbxproj")
	data, err := os.ReadFile(pbxPath)
	if err != nil {
		t.Fatal(err)
	}
	pbx := strings.Replace(string(data), "/* Begin PBXFileReference section */\n",
		"/* Begin PBXFileReference section */\n\t\tC10000000000000000000001 /* Base.xcconfig */ = {isa = PBXFileReference; lastKnownFileType = text.xcconfig; path = Base.xcconfig; sourceTree = \"<group>\"; };\n", 1)
	pbx = strings.Replace(pbx, "\t\tA1000000000000000000000C /* Debug */ = {\n\t\t\tisa = XCBuildConfiguration;\n",
		"\t\tA1000000000000000000000C /* Debug */ = {\n\t\t\tisa = XCBuildConfiguration;\n\t\t\tbaseConfigurationReference = C10000000000000000000001 /* Base.xcconfig */;\n", 1)
	if err := os.WriteFile(pbxPath, []byte(pbx), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Base.xcconfig"), []byte("SWIFT_VERSION = 5.0"), 0o644); err != nil {
		t.Fatal(err)
	}

	initAndApplySwift(t, root)
	base := readRootFile(t, root, "Base.xcconfig")
	if base != "SWIFT_VERSION = 5.0\n\n#include? \"AppStorys.xcconfig\"\n" {
		t.Errorf("Base.xcconfig =\n%q\nwant the include appended on its own line", base)
	}
	written := readRootFile(t, root, "Sample.xcodeproj/project.pbxproj")
	if n := strings.Count(written, "baseConfigurationReference"); n != 1 {
		t.Errorf("the project has %d base configuration references, want the developer's one only", n)
	}
	if !strings.Contains(written, "INFOPLIST_FILE = AppStorys-Info.plist;") {
		t.Error("the partial Info.plist was not set as INFOPLIST_FILE")
	}
}

// A target with an Info.plist of its own keeps it as it is: the CLI never edits
// one, so it says exactly what to add — and writes no partial plist that would
// fight the developer's for INFOPLIST_FILE.
func TestPlanInitSwiftConfigNamesTheInfoPlistStep(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	pbxPath := filepath.Join(root, "Sample.xcodeproj/project.pbxproj")
	data, _ := os.ReadFile(pbxPath)
	pbx := strings.Replace(string(data), "GENERATE_INFOPLIST_FILE = YES;", "GENERATE_INFOPLIST_FILE = NO;\n\t\t\t\tINFOPLIST_FILE = Sample/Info.plist;", 1)
	if err := os.WriteFile(pbxPath, []byte(pbx), 0o644); err != nil {
		t.Fatal(err)
	}
	config, err := planInitSwiftConfig(testApp(t, root), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Steps) != 1 || !strings.Contains(config.Steps[0], "add the key AppStorysAPIToken with the value $(APPSTORYS_API_TOKEN) to Sample/Info.plist") {
		t.Errorf("Steps = %v, want the Info.plist step naming the file", config.Steps)
	}
	for _, s := range config.Suggestions {
		if strings.Contains(s.File, "Info.plist") || strings.Contains(s.Snippet, "INFOPLIST_FILE") {
			t.Errorf("a target with its own Info.plist got %s: %q", s.File, s.Snippet)
		}
	}
}

// A developer with their own key wiring (init.token_expr) or an init call the
// CLI did not write gets no key wiring: the call may read the key some other
// way.
func TestPlanInitSwiftConfigLeavesCustomWiringAlone(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	app := testApp(t, root)
	if plan, _ := planInitSwiftConfig(app, false); len(plan.Suggestions) != 0 {
		t.Error("key wiring proposed without an init call written by the CLI")
	}
	app.Config.Init.TokenExpr = "Secrets.key"
	if plan, _ := planInitSwiftConfig(app, true); len(plan.Suggestions) != 0 {
		t.Error("key wiring proposed despite init.token_expr")
	}
}
