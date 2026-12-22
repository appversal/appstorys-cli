package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// danglingIDs returns the ids a written project points at but does not define. A
// `package =` or `productRef =` id with no object behind it is a project Xcode
// cannot resolve the package from — the product would be dropped silently, so
// the check has to be an assertion, not a code read.
func danglingIDs(t *testing.T, src string) []string {
	t.Helper()
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\t\t([A-F0-9]{24})\b`).FindAllStringSubmatch(src, -1) {
		defined[m[1]] = true
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?:package|productRef) = ([A-F0-9]{24})`).FindAllStringSubmatch(src, -1) {
		if !defined[m[1]] {
			out = append(out, m[1])
		}
	}
	return out
}

// The Xcode-project shape a developer has before init: an app target, no
// package wiring at all — not even a frameworks phase.
const xcodeprojNoSDK = "../../testdata/fixtures/ios/xcodeproj-synchronized"

// planDeps copies a fixture, plans the dependency and applies it, returning the
// root and the suggestions.
func planDeps(t *testing.T, fixture string) (string, []suggestionSummary, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, fixture, root)
	app := testApp(t, root)
	before, err := os.ReadFile(filepath.Join(root, "Appversal_demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}

	plan, err := planInitSwiftDependency(app)
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	suggestions := plan.Suggestions
	summary := make([]suggestionSummary, len(suggestions))
	for i, s := range suggestions {
		summary[i] = suggestionSummary{File: s.File, Kind: s.Kind}
	}
	if len(suggestions) == 0 {
		return root, summary, string(before)
	}
	if err := applySuggestions(root, suggestions); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}
	after, err := os.ReadFile(filepath.Join(root, "Appversal_demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}
	return root, summary, string(after)
}

// The point of the ticket: after `init --apply`, the SDK is wired, and the CLI's
// own reader — the one that reported "no dependency found" — agrees.
func TestPlanInitSwiftDependencyWiresAnXcodeProject(t *testing.T) {
	root, summary, edited := planDeps(t, xcodeprojNoSDK)
	if len(summary) == 0 {
		t.Fatal("planInitSwiftDependency() proposed nothing for a project with no SDK")
	}

	pkgs, err := project.SwiftPackages(root)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	var found *project.SwiftPackage
	for i, p := range pkgs {
		if strings.EqualFold(p.Name, appStorysProductName) {
			found = &pkgs[i]
		}
	}
	if found == nil {
		t.Fatalf("after applying, SwiftPackages() = %+v, want %s", pkgs, appStorysProductName)
	}
	if found.Version != "5.0.6" {
		t.Errorf("resolved version = %q, want 5.0.6 (the requirement written)", found.Version)
	}

	// Every piece the linker needs, in the file the CLI wrote.
	for _, want := range []string{
		"isa = XCRemoteSwiftPackageReference;",
		"repositoryURL = \"https://github.com/appversal/Appstorys_iOS\";",
		"minimumVersion = 5.0.6;",
		"isa = XCSwiftPackageProductDependency;",
		"productName = AppStorys_iOS;",
		"productRef = ",
		"packageReferences = (",
		"packageProductDependencies = (",
		"isa = PBXFrameworksBuildPhase;",
	} {
		if !strings.Contains(edited, want) {
			t.Errorf("the written project is missing %q", want)
		}
	}
	if dangling := danglingIDs(t, edited); len(dangling) != 0 {
		t.Errorf("the written project points at undefined ids: %v", dangling)
	}
	// The object table must still close, and the product must be reachable from
	// both lists that make it link.
	if !strings.HasSuffix(strings.TrimSpace(edited), "}") {
		t.Error("the written project does not end with a closing brace")
	}
	target, ok := project.PBXAppTargetID(edited)
	if !ok {
		t.Fatal("the written project has no application target")
	}
	products, ok := project.PBXListIDs(edited, target, "packageProductDependencies")
	if !ok || len(products) != 1 {
		t.Errorf("packageProductDependencies = %v, want one entry", products)
	}
	phase, ok := project.PBXFrameworksPhaseID(edited, target)
	if !ok {
		t.Fatal("the written project has no frameworks phase")
	}
	files, ok := project.PBXListIDs(edited, phase, "files")
	if !ok || len(files) != 1 {
		t.Errorf("frameworks files = %v, want the build file", files)
	}
	// The build file has to be the one the frameworks phase names.
	if len(files) == 1 && !strings.Contains(edited, files[0]+" /* AppStorys_iOS in Frameworks */") {
		t.Errorf("frameworks names %s, which is not the build file written", files[0])
	}
}

// A second init must not add a second reference to the same package.
func TestPlanInitSwiftDependencyIsIdempotent(t *testing.T) {
	root, _, _ := planDeps(t, xcodeprojNoSDK)
	app := testApp(t, root)
	again, err := planInitSwiftDependency(app)
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(again.Suggestions) != 0 {
		t.Errorf("planInitSwiftDependency() proposed %d more change(s) on a wired project", len(again.Suggestions))
	}
	if again.Manual {
		t.Error("planInitSwiftDependency() asked for a manual package step on a project that already has the SDK")
	}
}

// The shipped xcodeproj-spm fixture references the package and lists its product
// on the app target, but no frameworks phase holds a build file for it: the
// package is resolved and never linked, and the init call would not compile. It
// must not read as wired. The CLI completes it — reusing the reference and the
// product it already has, adding only the build file and the phase — and a
// second run then proposes nothing.
func TestPlanInitSwiftDependencyCompletesAProductWithNoBuildFile(t *testing.T) {
	const spm = "../../testdata/fixtures/ios/xcodeproj-spm"
	before, err := os.ReadFile(filepath.Join(spm, "Appversal_demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}
	if target, ok := project.PBXAppTargetID(string(before)); !ok {
		t.Fatal("the fixture has no application target")
	} else if linked := project.PBXTargetsLinkingProduct(string(before), appStorysProductName); len(linked) != 0 {
		t.Fatalf("the fixture reads as linked by %v; it lists the product on %s but has no build file", linked, target)
	}

	root, summary, written := planDeps(t, spm)
	if len(summary) == 0 {
		t.Fatal("planInitSwiftDependency() proposed nothing for a product dependency no frameworks phase links")
	}
	if n := strings.Count(written, "isa = XCRemoteSwiftPackageReference;"); n != 1 {
		t.Errorf("the written project has %d remote references, want the one it had", n)
	}
	if n := strings.Count(written, "isa = XCSwiftPackageProductDependency;"); n != 1 {
		t.Errorf("the written project has %d product dependencies, want the one it had", n)
	}
	target, _ := project.PBXAppTargetID(written)
	if linked := project.PBXTargetsLinkingProduct(written, appStorysProductName); len(linked) != 1 || linked[0] != target {
		t.Errorf("PBXTargetsLinkingProduct() = %v, want the app target %s", linked, target)
	}
	products, _ := project.PBXListIDs(written, target, "packageProductDependencies")
	if len(products) != 1 {
		t.Errorf("the app target lists %v, want its one product, not a second entry", products)
	}
	if dangling := danglingIDs(t, written); len(dangling) != 0 {
		t.Errorf("the written project points at undefined ids: %v", dangling)
	}

	again, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Suggestions) != 0 || again.Manual {
		t.Errorf("a second plan = %+v, want nothing: the app target links the SDK now", again)
	}
}

// What a wired project looks like: the product listed on the app target, a build
// file for it in the target's frameworks phase, and a package pointer that
// resolves. Nothing is added to it and nothing is asked of the developer.
func TestPlanInitSwiftDependencySkipsAProjectThatAlreadyHasTheSDK(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": demoPBX(remoteRef+linkedProduct("R1 /* XCRemoteSwiftPackageReference \"Appstorys_iOS\" */"),
			"R1 /* XCRemoteSwiftPackageReference \"Appstorys_iOS\" */"),
		"Demo/App.swift": demoAppSwift,
	})
	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) != 0 {
		t.Errorf("planInitSwiftDependency() proposed %d change(s) for a project that already has the SDK", len(plan.Suggestions))
	}
	if plan.Manual {
		t.Errorf("plan = %+v, want no manual package step on a project that already has the SDK", plan)
	}
}

// A project with no Xcode project file keeps the manual step: this only writes
// project.pbxproj.
func TestPlanInitSwiftDependencyLeavesAManifestOnlyProjectAlone(t *testing.T) {
	app := testApp(t, "../../testdata/fixtures/ios/minimal")
	plan, err := planInitSwiftDependency(app)
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) != 0 {
		t.Errorf("planInitSwiftDependency() proposed %d change(s) for a manifest-only project", len(plan.Suggestions))
	}
	// The package is still the developer's edit, and they have to be told.
	if !plan.Manual || plan.XcodeProject {
		t.Errorf("plan = %+v, want Manual with no Xcode project", plan)
	}
}

// The ids it writes are derived from what they name, so two runs on the same
// project propose the same objects rather than a fresh set each time.
func TestPlanInitSwiftDependencyUsesStableIDs(t *testing.T) {
	_, _, first := planDeps(t, xcodeprojNoSDK)
	other := filepath.Join(t.TempDir(), "app2")
	copyDir(t, xcodeprojNoSDK, other)
	plan, err := planInitSwiftDependency(testApp(t, other))
	if err != nil {
		t.Fatal(err)
	}
	if err := applySuggestions(other, plan.Suggestions); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(other, "Appversal_demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range pbxIDsIn(first) {
		if !strings.Contains(string(after), id) {
			t.Errorf("the second run did not write id %s", id)
		}
	}
}

// pbxIDsIn returns the 24-hex-digit object ids a project file declares.
func pbxIDsIn(src string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(src, "\n") {
		field := strings.TrimSpace(line)
		if len(field) < 24 {
			continue
		}
		id := field[:24]
		if !isPBXID(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func isPBXID(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

// A project file the CLI cannot wire — here one whose only target is an app
// extension — must say the package is still the developer's step. Applying the
// init call and saying nothing would leave a project that cannot import the SDK.
func TestPlanInitSwiftDependencySaysWhenItCannotWire(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		T1 /* Ext */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Ext;
			productType = "com.apple.product-type.app-extension";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			targets = (
				T1 /* Ext */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	})

	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) != 0 {
		t.Errorf("planInitSwiftDependency() = %+v, want no suggestions (no application target)", plan.Suggestions)
	}
	if !plan.Manual || !plan.XcodeProject {
		t.Errorf("plan = %+v, want Manual with an Xcode project", plan)
	}

	// And the note reaches the developer.
	out := runRootCmd(t, root, "init")
	if !strings.Contains(out, "Add Packages") {
		t.Errorf("init does not tell the developer to add the package:\n%s", out)
	}
}

// A project can reference the package without its app target linking the
// product — a package added in Xcode but never added to the target. The app
// cannot import the SDK in that state, so the CLI completes the wiring rather
// than reporting nothing to do. It must not add a second reference.
func TestPlanInitSwiftDependencyCompletesAReferenceNoAppLinks(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS";
			requirement = {
				kind = upToNextMajorVersion;
				minimumVersion = 5.0.6;
			};
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Demo;
			packageProductDependencies = (
			);
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */,
			);
			targets = (
				T1 /* Demo */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	})

	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) == 0 {
		t.Fatalf("planInitSwiftDependency() proposed nothing for a project whose app target links no product")
	}
	if plan.Manual {
		t.Errorf("plan = %+v, want the CLI to complete the wiring itself", plan)
	}
	if err := applySuggestions(root, plan.Suggestions); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "Demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}
	written := string(data)
	if n := strings.Count(written, "isa = XCRemoteSwiftPackageReference;"); n != 1 {
		t.Errorf("the written project has %d package references, want the one it already had", n)
	}
	target, ok := project.PBXAppTargetID(written)
	if !ok {
		t.Fatal("the written project has no application target")
	}
	if linked := project.PBXTargetsLinkingProduct(written, appStorysProductName); len(linked) != 1 || linked[0] != target {
		t.Errorf("PBXTargetsLinkingProduct() = %v, want the app target %s", linked, target)
	}
	// The product it wrote must point at the reference the project already had.
	if dangling := danglingIDs(t, written); len(dangling) != 0 {
		t.Errorf("the written project points at undefined ids: %v", dangling)
	}
	if !strings.Contains(written, "package = R1 /*") {
		t.Errorf("the product does not point at the project's own reference:\n%s", written)
	}
}

// A product linked only by an app extension does not make the app able to import
// the SDK — and the extension cannot import it either. The app target is what
// the init call is written into, so that is what has to link it.
func TestPlanInitSwiftDependencyWiresTheAppNotTheExtension(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS";
			requirement = {
				kind = upToNextMajorVersion;
				minimumVersion = 5.0.6;
			};
		};
		D1 /* AppStorys_iOS */ = {
			isa = XCSwiftPackageProductDependency;
			package = R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */;
			productName = AppStorys_iOS;
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Demo;
			productType = "com.apple.product-type.application";
		};
		T2 /* Ext */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Ext;
			packageProductDependencies = (
				D1 /* AppStorys_iOS */,
			);
			productType = "com.apple.product-type.app-extension";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */,
			);
			targets = (
				T1 /* Demo */,
				T2 /* Ext */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	})

	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) == 0 {
		t.Fatal("planInitSwiftDependency() proposed nothing: the extension's link is not the app's")
	}
	if err := applySuggestions(root, plan.Suggestions); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "Demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}
	written := string(data)
	target, ok := project.PBXAppTargetID(written)
	if !ok {
		t.Fatal("the written project has no application target")
	}
	linked := project.PBXTargetsLinkingProduct(written, appStorysProductName)
	found := false
	for _, id := range linked {
		if id == target {
			found = true
		}
	}
	if !found {
		t.Errorf("the app target %s does not link the SDK after init; linked: %v", target, linked)
	}
	if n := strings.Count(written, "isa = XCRemoteSwiftPackageReference;"); n != 1 {
		t.Errorf("the written project has %d package references, want 1", n)
	}
	if dangling := danglingIDs(t, written); len(dangling) != 0 {
		t.Errorf("the written project points at undefined ids: %v", dangling)
	}
	if !strings.Contains(written, "package = R1 /*") {
		t.Errorf("the product does not point at the project's own reference:\n%s", written)
	}
}

// A project with several application targets where only some link the SDK: the
// CLI writes nothing into such a file — which of the rest to link is the
// developer's call — so it reports them rather than passing in silence: a target
// that compiles the init call without the link will not build.
func TestPlanInitSwiftDependencyReportsPartlyLinkedAppTargets(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS";
		};
		D1 /* AppStorys_iOS */ = {
			isa = XCSwiftPackageProductDependency;
			package = R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */;
			productName = AppStorys_iOS;
		};
		B1 /* AppStorys_iOS in Frameworks */ = {isa = PBXBuildFile; productRef = D1 /* AppStorys_iOS */; };
		F1 /* Frameworks */ = {
			isa = PBXFrameworksBuildPhase;
			files = (
				B1 /* AppStorys_iOS in Frameworks */,
			);
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
				F1 /* Frameworks */,
			);
			name = Demo;
			packageProductDependencies = (
				D1 /* AppStorys_iOS */,
			);
			productType = "com.apple.product-type.application";
		};
		T2 /* DemoProd */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = DemoProd;
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */,
			);
			targets = (
				T1 /* Demo */,
				T2 /* DemoProd */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	})

	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) != 0 {
		t.Errorf("planInitSwiftDependency() = %+v, want no suggestions (one target links it already)", plan.Suggestions)
	}
	if !plan.Manual || !strings.Contains(plan.ManualWhy, "1 application target(s) do not link") {
		t.Errorf("plan = %+v, want a step naming the target that is not linked", plan)
	}
	out := runRootCmd(t, root, "init")
	if !strings.Contains(out, "do not link AppStorys_iOS") {
		t.Errorf("init does not name the unlinked target:\n%s", out)
	}
}

// A local workaround copy of the SDK is named after its directory, not after the
// repository, so the reference is identified by reading the manifest it points
// at. Adding a second, remote reference next to it would give the project two
// providers of the same product name.
func TestPlanInitSwiftDependencyReusesALocalReference(t *testing.T) {
	// The layout Xcode writes: the .xcodeproj lives in a project folder, and a
	// local package's relativePath is anchored at that folder — so ../… here
	// resolves beside it, not inside the bundle.
	tmp := writeFiles(t, map[string]string{
		"app/Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = ../iOSSDK-Downgraded-15;
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Demo;
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */,
			);
			targets = (
				T1 /* Demo */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"app/Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
		// the checkout the reference points at, beside the project folder
		"iOSSDK-Downgraded-15/Package.swift": `// swift-tools-version:5.9
import PackageDescription
let package = Package(
    name: "AppStorys_iOS",
    products: [.library(name: "AppStorys_iOS", targets: ["AppStorys_iOS"])]
)
`,
	})

	root := filepath.Join(tmp, "app")
	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) == 0 {
		t.Fatal("planInitSwiftDependency() proposed nothing for a local reference nothing links")
	}
	if err := applySuggestions(root, plan.Suggestions); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "Demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}
	written := string(data)
	if n := strings.Count(written, "isa = XCRemoteSwiftPackageReference;"); n != 0 {
		t.Errorf("the written project has %d remote references, want none: the local one provides the product", n)
	}
	// The comment after the pointer names the section the reference is in, as
	// Xcode writes it: a local reference is not an XCRemoteSwiftPackageReference.
	if !strings.Contains(written, `package = L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */;`) {
		t.Errorf("the product does not point at the local reference, with its comment:\n%s", written)
	}
	if dangling := danglingIDs(t, written); len(dangling) != 0 {
		t.Errorf("the written project points at undefined ids: %v", dangling)
	}
}

// A local reference the CLI cannot read might be the SDK. Writing a remote
// reference beside it would give two providers of one product name, so the CLI
// declines and says so instead.
func TestPlanInitSwiftDependencyDeclinesOnAnUnreadableLocalPackage(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		L1 /* XCLocalSwiftPackageReference "../Somewhere" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = ../Somewhere;
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Demo;
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				L1 /* XCLocalSwiftPackageReference "../Somewhere" */,
			);
			targets = (
				T1 /* Demo */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	})

	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) != 0 {
		t.Errorf("planInitSwiftDependency() = %+v, want no suggestions: the local package cannot be read", plan.Suggestions)
	}
	if !plan.Manual || !strings.Contains(plan.ManualWhy, "could not be wired") {
		t.Errorf("plan = %+v, want a step saying the project could not be wired", plan)
	}
	out := runRootCmd(t, root, "init")
	if !strings.Contains(out, "could not be wired") {
		t.Errorf("init does not say it could not wire the project:\n%s", out)
	}
}

// A product object left behind can point at a reference that is gone. Reusing it
// would carry the dangling pointer into the written project, so the CLI writes a
// product of its own instead.
func TestPlanInitSwiftDependencyIgnoresALeftoverProduct(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		D1 /* AppStorys_iOS */ = {
			isa = XCSwiftPackageProductDependency;
			package = GONE /* a reference that no longer exists */;
			productName = AppStorys_iOS;
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Demo;
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			targets = (
				T1 /* Demo */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	})

	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) == 0 {
		t.Fatal("planInitSwiftDependency() proposed nothing for a project whose only product is a leftover")
	}
	if err := applySuggestions(root, plan.Suggestions); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "Demo.xcodeproj/project.pbxproj"))
	if err != nil {
		t.Fatal(err)
	}
	written := string(data)
	if dangling := danglingIDs(t, written); len(dangling) != 0 {
		t.Errorf("the written project points at undefined ids: %v", dangling)
	}
	// The leftover object stays where it is; what matters is that the app target
	// links a product the CLI wrote, whose package pointer resolves.
	target, ok := project.PBXAppTargetID(written)
	if !ok {
		t.Fatal("the written project has no application target")
	}
	products, ok := project.PBXListIDs(written, target, "packageProductDependencies")
	if !ok || len(products) != 1 || products[0] == "D1" {
		t.Fatalf("the app target links %v, want a product the CLI wrote rather than the leftover D1", products)
	}
	if pkg, ok := project.PBXObjectAttr(written, products[0], "package"); !ok || !project.PBXObjectDefined(written, pkg) {
		t.Errorf("the linked product points at %q, which the file does not define", pkg)
	}
}

// A project can hold a remote reference and a local one naming the same package.
// Which is reused has to be the same on every run: the dry run and the --apply
// that follows plan separately, and the developer approves what the first showed.
func TestPlanInitSwiftDependencyPicksTheReferenceDeterministically(t *testing.T) {
	files := map[string]string{
		"app/Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS";
		};
		L1 /* XCLocalSwiftPackageReference "../Appstorys_iOS" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = ../Appstorys_iOS;
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Demo;
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */,
				L1 /* XCLocalSwiftPackageReference "../Appstorys_iOS" */,
			);
			targets = (
				T1 /* Demo */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"app/Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
		"Appstorys_iOS/Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"Appstorys_iOS\")\n",
	}

	var first string
	for run := 0; run < 20; run++ {
		root := filepath.Join(writeFiles(t, files), "app")
		plan, err := planInitSwiftDependency(testApp(t, root))
		if err != nil {
			t.Fatalf("planInitSwiftDependency() error = %v", err)
		}
		var prodID string
		for _, sg := range plan.Suggestions {
			if sg.Anchor == "package-product" {
				prodID = sg.Snippet
			}
		}
		if prodID == "" {
			t.Fatalf("run %d: no product suggestion: %+v", run, plan.Suggestions)
		}
		// The remote reference is the published package, so it wins.
		if !strings.Contains(prodID, "package = R1 /*") {
			t.Fatalf("run %d: the product does not point at the remote reference:\n%s", run, prodID)
		}
		if run == 0 {
			first = prodID
			continue
		}
		if prodID != first {
			t.Fatalf("run %d: the product differs between runs:\n%s\nvs\n%s", run, prodID, first)
		}
	}
}

// Two REMOTE references can name the same package too — an upstream URL and a
// mirror or fork. The one reused has to be the same on every run for the same
// reason: the dry run and the --apply that follows plan separately.
func TestPlanInitSwiftDependencyPicksBetweenTwoRemoteReferences(t *testing.T) {
	files := map[string]string{
		"app/Demo.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS";
		};
		R2 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://git.example.com/mirror/Appstorys_iOS.git";
		};
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
			);
			name = Demo;
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */,
				R2 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */,
			);
			targets = (
				T1 /* Demo */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`,
		"app/Demo/App.swift": `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	}

	var first string
	for run := 0; run < 20; run++ {
		root := filepath.Join(writeFiles(t, files), "app")
		plan, err := planInitSwiftDependency(testApp(t, root))
		if err != nil {
			t.Fatalf("planInitSwiftDependency() error = %v", err)
		}
		var snippet string
		for _, sg := range plan.Suggestions {
			if sg.Anchor == "package-product" {
				snippet = sg.Snippet
			}
		}
		if snippet == "" {
			t.Fatalf("run %d: no product suggestion: %+v", run, plan.Suggestions)
		}
		if run == 0 {
			first = snippet
			continue
		}
		if snippet != first {
			t.Fatalf("run %d: the product differs between runs:\n%s\nvs\n%s", run, snippet, first)
		}
	}
	if !strings.Contains(first, "package = R1 /*") {
		t.Errorf("the product points at %q, want the first reference by id", first)
	}
}

// demoPBX is a one-target project file holding extra objects; packageRefs, when
// set, is the project's packageReferences entry. The app target lists D1 and
// links it through F1 when the objects define them.
func demoPBX(objects, packageRefs string) string {
	refs := ""
	if packageRefs != "" {
		refs = "\t\t\tpackageReferences = (\n\t\t\t\t" + packageRefs + ",\n\t\t\t);\n"
	}
	return `// !$*UTF8*$!
{
	archiveVersion = 1;
	objects = {
` + objects + `		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
				F1 /* Frameworks */,
			);
			name = Demo;
			packageProductDependencies = (
				D1 /* AppStorys_iOS */,
			);
			productType = "com.apple.product-type.application";
		};
		P1 /* Project object */ = {
			isa = PBXProject;
` + refs + `			targets = (
				T1 /* Demo */,
			);
		};
	};
	rootObject = P1 /* Project object */;
}
`
}

const demoAppSwift = `import SwiftUI

@main
struct DemoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`

const remoteRef = `		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS";
			requirement = {
				kind = upToNextMajorVersion;
				minimumVersion = 5.0.6;
			};
		};
`

// linkedProduct is the product D1 pointing at pkg, its build file B1 and the
// frameworks phase F1 that holds it: everything that links the product, whether
// or not pkg resolves.
func linkedProduct(pkg string) string {
	return `		D1 /* AppStorys_iOS */ = {
			isa = XCSwiftPackageProductDependency;
			package = ` + pkg + `;
			productName = AppStorys_iOS;
		};
		B1 /* AppStorys_iOS in Frameworks */ = {isa = PBXBuildFile; productRef = D1 /* AppStorys_iOS */; };
		F1 /* Frameworks */ = {
			isa = PBXFrameworksBuildPhase;
			buildActionMask = 2147483647;
			files = (
				B1 /* AppStorys_iOS in Frameworks */,
			);
			runOnlyForDeploymentPostprocessing = 0;
		};
`
}

// assertDeclines checks that the CLI proposes nothing for the project, says why
// in a step containing want, and that init prints that step and leaves the file
// as it was.
func assertDeclines(t *testing.T, root, rel, want string) {
	t.Helper()
	before, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatalf("planInitSwiftDependency() error = %v", err)
	}
	if len(plan.Suggestions) != 0 {
		t.Errorf("planInitSwiftDependency() proposed %d change(s), want none", len(plan.Suggestions))
	}
	if !plan.Manual || !strings.Contains(plan.ManualWhy, want) {
		t.Errorf("plan.ManualWhy = %q (Manual %v), want a step containing %q", plan.ManualWhy, plan.Manual, want)
	}
	out := runRootCmd(t, root, "init")
	if !strings.Contains(out, want) {
		t.Errorf("init does not print the step %q:\n%s", want, out)
	}
	if strings.Contains(out, "project.pbxproj\n+++") {
		t.Errorf("init proposes a project.pbxproj change it should decline:\n%s", out)
	}
	after, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("init changed project.pbxproj while declining")
	}
}

// A local reference whose folder is named after the SDK is not the SDK until its
// manifest says so. Trusting the name would write a product and build file
// pointing at a package that either is not there (a fresh clone without the
// vendored copy) or does not provide AppStorys_iOS — init would exit 0 and the
// app would not resolve. It declines with a step instead, exactly as a local
// reference with any other name does.
func TestPlanInitSwiftDependencyDoesNotTrustALocalFolderName(t *testing.T) {
	const pbxRel = "app/Demo.xcodeproj/project.pbxproj"
	local := `		L1 /* XCLocalSwiftPackageReference "../Appstorys_iOS" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = ../Appstorys_iOS;
		};
`
	// No product, no build file: only the reference, which nothing links.
	pbx := strings.Replace(demoPBX(local, `L1 /* XCLocalSwiftPackageReference "../Appstorys_iOS" */`),
		"\t\t\t\tF1 /* Frameworks */,\n", "", 1)
	pbx = strings.Replace(pbx, "\t\t\t\tD1 /* AppStorys_iOS */,\n", "", 1)

	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "the folder is absent",
			files: map[string]string{},
			want:  "the local package at ../Appstorys_iOS, which does not exist",
		},
		{
			name: "the manifest does not declare the product",
			files: map[string]string{
				"Appstorys_iOS/Package.swift": `// swift-tools-version:5.9
import PackageDescription
// A fork kept for AppStorys_iOS experiments; it ships something else.
let package = Package(
    name: "Experiments",
    products: [.library(name: "Experiments", targets: ["Experiments"])]
)
`,
			},
			want: "the local package at ../Appstorys_iOS, which does not declare the AppStorys_iOS product",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{
				pbxRel:               pbx,
				"app/Demo/App.swift": demoAppSwift,
			}
			for k, v := range c.files {
				files[k] = v
			}
			tmp := writeFiles(t, files)
			assertDeclines(t, filepath.Join(tmp, "app"), "Demo.xcodeproj/project.pbxproj", c.want)
		})
	}
}

// A product the app target links — build file and all — whose package pointer
// names an object the file does not define is not a link: Xcode cannot resolve
// the package. The patch layer cannot remove the broken product, and a second
// product beside it would give the target two of one name, so this is a step.
func TestPlanInitSwiftDependencyNamesADanglingLinkedProduct(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": demoPBX(linkedProduct("GONE /* a reference that no longer exists */"), ""),
		"Demo/App.swift":                 demoAppSwift,
	})
	assertDeclines(t, root, "Demo.xcodeproj/project.pbxproj",
		"whose package reference GONE is not in the file")
}

// A product the app target links from a local package whose folder is not on
// disk does not link anything this checkout can build — checkable offline, and a
// step rather than silence.
func TestPlanInitSwiftDependencyNamesAMissingLocalPackage(t *testing.T) {
	local := `		L1 /* XCLocalSwiftPackageReference "../Appstorys_iOS" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = ../Appstorys_iOS;
		};
`
	tmp := writeFiles(t, map[string]string{
		"app/Demo.xcodeproj/project.pbxproj": demoPBX(local+linkedProduct(`L1 /* XCLocalSwiftPackageReference "../Appstorys_iOS" */`),
			`L1 /* XCLocalSwiftPackageReference "../Appstorys_iOS" */`),
		"app/Demo/App.swift": demoAppSwift,
	})
	root := filepath.Join(tmp, "app")
	assertDeclines(t, root, "Demo.xcodeproj/project.pbxproj",
		"the local package at ../Appstorys_iOS, which does not exist")

	// With the checkout beside the project folder, the same file is wired and
	// nothing is asked.
	if err := os.MkdirAll(filepath.Join(tmp, "Appstorys_iOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "Appstorys_iOS", "Package.swift"), []byte(`// swift-tools-version:5.9
import PackageDescription
let package = Package(
    name: "Appstorys_iOS",
    products: [.library(name: "AppStorys_iOS", targets: ["AppStorys_iOS"])]
)
`), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Suggestions) != 0 || plan.Manual {
		t.Errorf("plan = %+v, want nothing: the local package is there and linked", plan)
	}
}

// Appversal_demo's shape: Xcode writes a local package's product with no
// `package` pointer and resolves it by name against the project's local
// references. With the checkout missing, the app cannot resolve the package —
// it must be a named step, even though an init call already exists.
func TestPlanInitSwiftDependencyNamesAMissingLocalPackageForAPointerlessProduct(t *testing.T) {
	local := `		L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = "../iOSSDK-Downgraded-15";
		};
`
	pbx := strings.Replace(demoPBX(local+linkedProduct("X"), `L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */`),
		"\t\t\tpackage = X;\n", "", 1)
	tmp := writeFiles(t, map[string]string{
		"app/Demo.xcodeproj/project.pbxproj": pbx,
		"app/Demo/App.swift": `import SwiftUI
import AppStorys_iOS

@main
struct DemoApp: App {
    init() {
        AppStorys.initialize(apiKey: "k", userID: "")
    }
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	})
	root := filepath.Join(tmp, "app")
	assertDeclines(t, root, "Demo.xcodeproj/project.pbxproj",
		"the local package at ../iOSSDK-Downgraded-15, which does not exist")

	// With the checkout there, it is linked and nothing is asked.
	if err := os.MkdirAll(filepath.Join(tmp, "iOSSDK-Downgraded-15"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "iOSSDK-Downgraded-15", "Package.swift"), []byte(`let package = Package(
    name: "Appstorys_iOS",
    products: [.library(name: "AppStorys_iOS", targets: ["AppStorys_iOS"])]
)
`), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := planInitSwiftDependency(testApp(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Suggestions) != 0 || plan.Manual {
		t.Errorf("plan = %+v, want nothing: the local package is there", plan)
	}
}

// status and init must agree. A package that is referenced but not linked (the
// xcodeproj-spm fixture: product listed, no build file) does not resolve the
// import, so sdk.dependency fails and points at init — it used to pass on
// "found". A local SDK package that is not on disk fails with the reason,
// instead of reading as an unknown version.
func TestStatusFailsAnSDKPackageTheAppCannotUse(t *testing.T) {
	t.Run("referenced, not linked", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "app")
		copyDir(t, "../../testdata/fixtures/ios/xcodeproj-spm", root)
		r, _ := runStatusJSON(t, root)
		c := wantStatus(t, r, "sdk.dependency", CheckFail)
		if !strings.Contains(c.Reason, "no application target links it") || !strings.Contains(c.Next, "init") {
			t.Errorf("sdk.dependency = %+v, want the link reason and init as the next step", c)
		}
	})
	t.Run("local package missing", func(t *testing.T) {
		local := `		L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = "../iOSSDK-Downgraded-15";
		};
`
		pbx := strings.Replace(demoPBX(local+linkedProduct("X"), `L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */`),
			"\t\t\tpackage = X;\n", "", 1)
		tmp := writeFiles(t, map[string]string{
			"app/Demo.xcodeproj/project.pbxproj": pbx,
			"app/Demo/App.swift":                 demoAppSwift,
		})
		r, _ := runStatusJSON(t, filepath.Join(tmp, "app"))
		c := wantStatus(t, r, "sdk.dependency", CheckFail)
		if !strings.Contains(c.Reason, "which does not exist") {
			t.Errorf("sdk.dependency reason = %q, want the missing local package named", c.Reason)
		}
	})
}
