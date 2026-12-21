package cli

import (
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// The reported defect: a project that adds the SDK through Xcode (File > Add
// Packages) has no Package.swift at the root — the reference is in
// project.pbxproj and the resolved version in the project's workspace — so
// status said "no AppStorys SDK dependency found" on a project that is wired up.
func TestIOSDependencyAddedThroughXcode(t *testing.T) {
	dep, err := detectSDKDependency("../../testdata/fixtures/ios/xcodeproj-spm", project.IOS)
	if err != nil {
		t.Fatalf("detectSDKDependency() error = %v", err)
	}
	wantFile := "Appversal_demo.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved"
	if !dep.Found || dep.Version != "5.0.3" || dep.File != wantFile {
		t.Fatalf("got %+v, want found at %s with 5.0.3", dep, wantFile)
	}

	check := dependencyCheck(project.IOS, dep, "5.0.3")
	if check.Status != CheckPass {
		t.Errorf("sdk.dependency = %s (%s), want pass", check.Status, check.Reason)
	}
	if check.File != wantFile || check.Line == 0 {
		t.Errorf("check points at %s:%d, want the resolved pin", check.File, check.Line)
	}
}

func TestIOSDependencyShapes(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		found   bool
		version string
		file    string
	}{
		{
			name: "xcode project before Xcode resolved anything",
			files: map[string]string{
				"App.xcodeproj/project.pbxproj": pbxSwiftPackageRef("Appstorys_iOS", "https://github.com/appversal/Appstorys_iOS.git", "5.0.3"),
			},
			found: true, version: "5.0.3", file: "App.xcodeproj/project.pbxproj",
		},
		{
			name: "xcode project with another package",
			files: map[string]string{
				"App.xcodeproj/project.pbxproj": pbxSwiftPackageRef("Kingfisher", "https://github.com/onevcat/Kingfisher.git", "8.0.0"),
			},
		},
		{
			name: "xcode project that cannot be read",
			files: map[string]string{
				"App.xcodeproj/project.pbxproj": "not a project file\n",
			},
		},
		{
			name: "swift package app declaring the requirement",
			files: map[string]string{
				"Package.swift": "// swift-tools-version:5.9\nlet package = Package(name: \"T\", dependencies: [.package(url: \"https://github.com/appversal/Appstorys_iOS.git\", from: \"5.0.3\")])\n",
			},
			found: true, version: "5.0.3", file: "Package.swift",
		},
		{
			name: "swift package app whose lock file pins the version",
			files: map[string]string{
				"Package.swift":    "// swift-tools-version:5.9\nlet package = Package(name: \"T\", dependencies: [.package(url: \"https://github.com/appversal/Appstorys_iOS.git\", from: \"5.0.0\")])\n",
				"Package.resolved": `{"pins":[{"identity":"appstorys_ios","location":"https://github.com/appversal/Appstorys_iOS.git","state":{"version":"5.0.3"}}],"version":3}`,
			},
			found: true, version: "5.0.3", file: "Package.resolved",
		},
		{
			name: "ios project without the SDK",
			files: map[string]string{
				"Package.swift": "// swift-tools-version:5.9\nlet package = Package(name: \"T\")\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dep, err := detectSDKDependency(writeFiles(t, tt.files), project.IOS)
			if err != nil {
				t.Fatalf("detectSDKDependency() error = %v", err)
			}
			if dep.Found != tt.found || dep.Version != tt.version || dep.File != tt.file {
				t.Errorf("got %+v, want found=%v version=%q file=%q", dep, tt.found, tt.version, tt.file)
			}
		})
	}
}

// A missing iOS dependency has to say what to do about it: the SDK is added in
// Xcode, not in a Package.swift the developer would have to invent.
func TestIOSDependencyHowTo(t *testing.T) {
	got := dependencyHowTo(project.IOS, "5.0.3")
	for _, want := range []string{"Appstorys_iOS", "File > Add Packages", "5.0.3", "Embed & Sign"} {
		if !strings.Contains(got, want) {
			t.Errorf("dependencyHowTo() = %q, want it to mention %q", got, want)
		}
	}
}

// pbxSwiftPackageRef is a minimal project.pbxproj whose app target depends on
// one remote Swift package.
func pbxSwiftPackageRef(name, url, minimumVersion string) string {
	return `// !$*UTF8*$!
{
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
