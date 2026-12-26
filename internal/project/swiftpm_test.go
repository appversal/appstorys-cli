package project

import (
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"testing"
)

// The fixture is an Xcode project that added the SDK through Xcode: the
// package reference is in project.pbxproj and the version Xcode resolved is
// pinned in the project's workspace, with no Package.swift at the root.
func TestSwiftPackagesReadsAnXcodeProjectReference(t *testing.T) {
	pkgs, err := SwiftPackages("../../testdata/fixtures/ios/xcodeproj-spm")
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	// The fixture also lists an XCSwiftPackageProductDependency for the same
	// product; the reference covers it, so it is not reported twice.
	if len(pkgs) != 1 {
		t.Fatalf("SwiftPackages() = %+v, want exactly the one Appstorys_iOS reference", pkgs)
	}
	p := pkgs[0]
	if p.Name != "Appstorys_iOS" {
		t.Errorf("Name = %q, want Appstorys_iOS", p.Name)
	}
	if p.URL != "https://github.com/appversal/Appstorys_iOS.git" {
		t.Errorf("URL = %q", p.URL)
	}
	// The project declares a 5.0.0 minimum; the pin is what Xcode resolved, so
	// it wins.
	if p.Version != "5.0.6" {
		t.Errorf("Version = %q, want the resolved 5.0.6", p.Version)
	}
	want := "Appversal_demo.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved"
	if p.File != want {
		t.Errorf("File = %q, want %q", p.File, want)
	}
	if p.Line == 0 {
		t.Error("Line = 0, want the pin's line")
	}
}

// Before Xcode resolves anything there is no lock file, and the declared
// minimum is all the project says.
func TestSwiftPackagesUsesTheDeclaredMinimum(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, pbxPackageRef("Appstorys_iOS", "https://github.com/appversal/Appstorys_iOS.git", "5.0.3"))

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Version != "5.0.3" || pkgs[0].File != "App.xcodeproj/project.pbxproj" {
		t.Fatalf("SwiftPackages() = %+v, want the declared minimum from project.pbxproj", pkgs)
	}
}

// A project that references packages, but not ours, must not report ours.
func TestSwiftPackagesReportsWhatTheProjectReferences(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, pbxPackageRef("Kingfisher", "https://github.com/onevcat/Kingfisher.git", "8.0.0"))

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Name != "Kingfisher" {
		t.Fatalf("SwiftPackages() = %+v, want the Kingfisher reference", pkgs)
	}
}

// A local package has a relativePath, not a repositoryURL, and is not a remote
// dependency the SDK check is about.
func TestSwiftPackagesIgnoresLocalPackages(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		R1 /* XCLocalSwiftPackageReference "Shared" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = Shared;
		};
	};
}
`)

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 0 {
		t.Fatalf("SwiftPackages() = %+v, want no remote packages", pkgs)
	}
}

// A project this scanner cannot follow yields nothing rather than an error or a
// guess, and a directory with no Xcode project is not an error either.
func TestSwiftPackagesOnProjectsItCannotRead(t *testing.T) {
	tests := []struct {
		name    string
		project string
	}{
		{"unparsable", "this is not a project file\n"},
		{"no objects table", "{ archiveVersion = 1; }\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writePBX(t, dir, tt.project)
			pkgs, err := SwiftPackages(dir)
			if err != nil {
				t.Fatalf("SwiftPackages() error = %v", err)
			}
			if len(pkgs) != 0 {
				t.Errorf("SwiftPackages() = %+v, want nothing", pkgs)
			}
		})
	}

	pkgs, err := SwiftPackages(t.TempDir())
	if err != nil {
		t.Fatalf("SwiftPackages() on an empty directory error = %v", err)
	}
	if len(pkgs) != 0 {
		t.Errorf("SwiftPackages() = %+v, want nothing", pkgs)
	}
}

func TestReadPackageResolved(t *testing.T) {
	pins := ReadPackageResolved([]byte(`{"pins":[{"identity":"appstorys_ios","location":"https://github.com/appversal/Appstorys_iOS.git","state":{"version":"5.0.3"}}],"version":3}`))
	if len(pins) != 1 {
		t.Fatalf("ReadPackageResolved() = %+v, want one pin", pins)
	}
	if pins[0].Identity != "appstorys_ios" || pins[0].Version != "5.0.3" {
		t.Errorf("pin = %+v", pins[0])
	}

	if got := ReadPackageResolved([]byte("not json")); got != nil {
		t.Errorf("ReadPackageResolved() on garbage = %+v, want nil", got)
	}
}

// pbxPackageRef is a minimal project.pbxproj whose app target depends on one
// remote Swift package, the way Xcode writes it.
func pbxPackageRef(name, url, minimumVersion string) string {
	return `// !$*UTF8*$!
{
	archiveVersion = 1;
	classes = {
	};
	objectVersion = 56;
	objects = {
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				R1 /* XCRemoteSwiftPackageReference "` + name + `" */,
			);
			targets = (
				T1 /* App */,
			);
		};
		T1 /* App */ = {
			isa = PBXNativeTarget;
			name = App;
			packageProductDependencies = (
				D1 /* ` + name + ` */,
			);
			productType = "com.apple.product-type.application";
		};
		R1 /* XCRemoteSwiftPackageReference "` + name + `" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "` + url + `";
			requirement = {
				kind = upToNextMajorVersion;
				minimumVersion = ` + minimumVersion + `;
			};
		};
		D1 /* ` + name + ` */ = {
			isa = XCSwiftPackageProductDependency;
			package = R1 /* XCRemoteSwiftPackageReference "` + name + `" */;
			productName = ` + name + `;
		};
	};
	rootObject = P1 /* Project object */;
}
`
}

// xcodeResolved is a Package.resolved as Xcode writes it into a project's
// workspace.
func xcodeResolved(identity, location, version string) string {
	return `{"pins":[{"identity":"` + identity + `","kind":"remoteSourceControl","location":"` + location +
		`","state":{"revision":"5f0a1ff4045d044e","version":"` + version + `"}}],"version":3}`
}

// TestSwiftPackagesPinWinsOverTheRequirement pins the precedence the whole
// check depends on: a project can declare a 5.0.0 floor and resolve 5.0.3.
func TestSwiftPackagesPinWinsOverTheRequirement(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, pbxPackageRef("Appstorys_iOS", "https://github.com/appversal/Appstorys_iOS.git", "5.0.0"))
	resolved := filepath.Join(dir, "App.xcodeproj", "project.xcworkspace", "xcshareddata", "swiftpm")
	if err := os.MkdirAll(resolved, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(resolved, "Package.resolved"),
		[]byte(xcodeResolved("appstorys_ios", "https://github.com/appversal/Appstorys_iOS.git", "5.0.3")), 0o644); err != nil {
		t.Fatal(err)
	}

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Version != "5.0.3" {
		t.Fatalf("SwiftPackages() = %+v, want the resolved 5.0.3", pkgs)
	}
}

// A project whose project.pbxproj cannot be read has still recorded what it
// resolved: reporting "no dependency" from an unreadable file is the failure
// this reader exists to avoid.
func TestSwiftPackagesReadsTheWorkspacePinWithoutTheProject(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("chmod 000 does not make a file unreadable for root, or on Windows")
	}
	dir := t.TempDir()
	writePBX(t, dir, pbxPackageRef("Appstorys_iOS", "https://github.com/appversal/Appstorys_iOS.git", "5.0.0"))
	resolved := filepath.Join(dir, "App.xcodeproj", "project.xcworkspace", "xcshareddata", "swiftpm")
	if err := os.MkdirAll(resolved, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(resolved, "Package.resolved"),
		[]byte(xcodeResolved("appstorys_ios", "https://github.com/appversal/Appstorys_iOS.git", "5.0.3")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "App.xcodeproj", "project.pbxproj"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "App.xcodeproj", "project.pbxproj"), 0o644) })

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Name != "appstorys_ios" || pkgs[0].Version != "5.0.3" {
		t.Fatalf("SwiftPackages() = %+v, want the workspace pin", pkgs)
	}
	if pkgs[0].File != "App.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved" {
		t.Errorf("File = %q, want the workspace lock file", pkgs[0].File)
	}
}

// A commented-out requirement is not the requirement.
func TestSwiftPackagesIgnoresACommentedOutRequirement(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS.git";
			requirement = {
				/* was minimumVersion = 9.9.9; */
				kind = upToNextMajorVersion;
				minimumVersion = 5.0.3;
			};
		};
	};
}
`)

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Version != "5.0.3" {
		t.Fatalf("SwiftPackages() = %+v, want the declared 5.0.3", pkgs)
	}
}

// A project that names the same package twice must always get the same verdict:
// the object table is a map, so without the ordering this flips between runs.
func TestSwiftPackagesIsDeterministicWhenAPackageIsNamedTwice(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS.git";
			requirement = {
				kind = upToNextMajorVersion;
				minimumVersion = 5.0.3;
			};
		};
		R2 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS.git";
			requirement = {
				kind = exactVersion;
				minimumVersion = 4.0.0;
			};
		};
	};
}
`)

	for i := 0; i < 20; i++ {
		pkgs, err := SwiftPackages(dir)
		if err != nil {
			t.Fatalf("SwiftPackages() error = %v", err)
		}
		// The strongest declared minimum comes first, every run.
		if len(pkgs) != 2 || pkgs[0].Version != "5.0.3" || pkgs[1].Version != "4.0.0" {
			t.Fatalf("run %d: SwiftPackages() = %+v, want 5.0.3 then 4.0.0", i, pkgs)
		}
	}
}

// A reference the developer added but has not linked to a target yet still
// counts: Xcode writes the reference when the package is added, and requiring
// the product-dependency hop as well would put back the missing-dependency
// report this reader exists to avoid. An app that never links the product still
// fails the init checks, so nothing is hidden.
func TestSwiftPackagesReportsAReferenceThatIsNotLinkedYet(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */,
			);
			targets = (
				T1 /* App */,
			);
		};
		T1 /* App */ = {
			isa = PBXNativeTarget;
			name = App;
			productType = "com.apple.product-type.application";
		};
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS.git";
			requirement = {
				kind = upToNextMajorVersion;
				minimumVersion = 5.0.3;
			};
		};
	};
}
`)

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Name != "Appstorys_iOS" || pkgs[0].Version != "5.0.3" {
		t.Fatalf("SwiftPackages() = %+v, want the referenced package", pkgs)
	}
}

// Versions order the way a developer reads them: 5.0.10 is newer than 5.0.9,
// which a string comparison gets wrong.
func TestSwiftPackagesOrdersVersionsNumerically(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		R1 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS.git";
			requirement = {
				kind = upToNextMajorVersion;
				minimumVersion = 5.0.9;
			};
		};
		R2 /* XCRemoteSwiftPackageReference "Appstorys_iOS" */ = {
			isa = XCRemoteSwiftPackageReference;
			repositoryURL = "https://github.com/appversal/Appstorys_iOS.git";
			requirement = {
				kind = exactVersion;
				minimumVersion = 5.0.10;
			};
		};
	};
}
`)

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 2 || pkgs[0].Version != "5.0.10" || pkgs[1].Version != "5.0.9" {
		t.Fatalf("SwiftPackages() = %+v, want 5.0.10 then 5.0.9", pkgs)
	}
}

// A project we cannot even parse is not a reason to report no dependency: the
// workspace's lock file still says what was resolved.
func TestSwiftPackagesReadsTheWorkspacePinWhenTheProjectIsUnparsable(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, "not a project file\n")
	resolved := filepath.Join(dir, "App.xcodeproj", "project.xcworkspace", "xcshareddata", "swiftpm")
	if err := os.MkdirAll(resolved, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(resolved, "Package.resolved"),
		[]byte(xcodeResolved("appstorys_ios", "https://github.com/appversal/Appstorys_iOS.git", "5.0.3")), 0o644); err != nil {
		t.Fatal(err)
	}

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Name != "appstorys_ios" || pkgs[0].Version != "5.0.3" {
		t.Fatalf("SwiftPackages() = %+v, want the workspace pin", pkgs)
	}
}

// compareVersions has to be a total order, not merely right for the easy pairs.
// The cycle this pins out: comparing whole strings gave
// compareVersions("5.0.10", "5.0.9") > 0 and ("5.0.9", "5.0.3-beta") > 0 but
// ("5.0.10", "5.0.3-beta") < 0, which makes a sort over it run-dependent.
func TestCompareVersionsIsATotalOrder(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"5.0.3", "5.0.3", 0},
		{"5.0.9", "5.0.10", -1},
		{"5.0.10", "5.0.9", 1},
		{"5.0.3", "5.0.3-beta", 1},
		{"5.0.10", "5.0.3-beta", 1},
		{"5.0.9", "5.0.3-beta", 1},
		{"4.0.0", "5.0.0", -1},
		{"5", "5.0.0", 0},
		{"5.0.1", "5", 1},
		{"", "1.0.0", -1},
		{"main", "5.0.0", -1},
		{"main", "develop", 1},
	}
	for _, tt := range tests {
		if got := sign(compareVersions(tt.a, tt.b)); got != tt.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
		if got := sign(compareVersions(tt.b, tt.a)); got != -tt.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d (antisymmetry)", tt.b, tt.a, got, -tt.want)
		}
	}

	// Sorting the same set from many different starting orders must always give
	// the same answer; a comparator with a cycle does not.
	versions := []string{"5.0.3-beta", "5.0.10", "5.0.9", "5.0.3", "main", "4.0.0", "5.0.0"}
	want := append([]string(nil), versions...)
	sortVersions(want)
	for i := 0; i < 50; i++ {
		shuffled := append([]string(nil), versions...)
		rand.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		sortVersions(shuffled)
		if !reflect.DeepEqual(shuffled, want) {
			t.Fatalf("run %d: sorted to %v, want %v", i, shuffled, want)
		}
	}
}

func sortVersions(v []string) {
	sort.Slice(v, func(i, j int) bool { return compareVersions(v[i], v[j]) > 0 })
}

func sign(n int) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

// A package added as a local path leaves no repository URL and no resolved pin,
// so the product a target links is the only evidence it is there. Without it,
// a wired-up project reads as having no dependency at all.
func TestSwiftPackagesReportsALocalPackagesProduct(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		P1 /* Project object */ = {
			isa = PBXProject;
			packageReferences = (
				L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */,
			);
			targets = (
				T1 /* App */,
			);
		};
		T1 /* App */ = {
			isa = PBXNativeTarget;
			name = App;
			packageProductDependencies = (
				D1 /* AppStorys_iOS */,
			);
			productType = "com.apple.product-type.application";
		};
		L1 /* XCLocalSwiftPackageReference "../iOSSDK-Downgraded-15" */ = {
			isa = XCLocalSwiftPackageReference;
			relativePath = "../iOSSDK-Downgraded-15";
		};
		D1 /* AppStorys_iOS */ = {
			isa = XCSwiftPackageProductDependency;
			productName = AppStorys_iOS;
		};
	};
}
`)

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Name != "AppStorys_iOS" {
		t.Fatalf("SwiftPackages() = %+v, want the linked product", pkgs)
	}
	if pkgs[0].URL != "" || pkgs[0].Version != "" {
		t.Errorf("URL = %q, Version = %q, want both empty for a local package", pkgs[0].URL, pkgs[0].Version)
	}
	if pkgs[0].Line == 0 {
		t.Error("Line = 0, want the product dependency's line")
	}
}

// The same product listed by several targets is one dependency, and a product
// no target links is not one at all: Xcode can leave a product object behind
// when a package is removed, and reporting that as a dependency would be a
// false pass on a project that does not have the SDK.
func TestSwiftPackagesDeduplicatesProductsAndIgnoresUnlinkedOnes(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		T1 /* App */ = {
			isa = PBXNativeTarget;
			name = App;
			packageProductDependencies = (
				D1 /* AppStorys_iOS */,
				D2 /* AppStorys_iOS */,
				D3 /* Kingfisher */,
			);
			productType = "com.apple.product-type.application";
		};
		D1 /* AppStorys_iOS */ = { isa = XCSwiftPackageProductDependency; productName = AppStorys_iOS; };
		D2 /* AppStorys_iOS */ = { isa = XCSwiftPackageProductDependency; productName = AppStorys_iOS; };
		D3 /* Kingfisher */ = { isa = XCSwiftPackageProductDependency; productName = Kingfisher; };
		D4 /* LeftBehind */ = { isa = XCSwiftPackageProductDependency; productName = LeftBehind; };
	};
}
`)

	pkgs, err := SwiftPackages(dir)
	if err != nil {
		t.Fatalf("SwiftPackages() error = %v", err)
	}
	if len(pkgs) != 2 || pkgs[0].Name != "AppStorys_iOS" || pkgs[1].Name != "Kingfisher" {
		t.Fatalf("SwiftPackages() = %+v, want AppStorys_iOS then Kingfisher and nothing else", pkgs)
	}
}
