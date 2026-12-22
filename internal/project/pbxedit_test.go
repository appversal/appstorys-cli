package project

import (
	"os"
	"strings"
	"testing"
)

// pbxFixture is a small project with an app target, an extension target and no
// package wiring — the shape a developer's project has before `init` adds the
// SDK, and the shape this file's helpers have to edit.
const pbxFixture = `// !$*UTF8*$!
{
	archiveVersion = 1;
	classes = {
	};
	objectVersion = 77;
	objects = {

/* Begin PBXFileReference section */
		F1 /* Demo.app */ = {isa = PBXFileReference; path = Demo.app; sourceTree = BUILT_PRODUCTS_DIR; };
/* End PBXFileReference section */

/* Begin PBXGroup section */
		G1 = {
			isa = PBXGroup;
			children = (
				F1 /* Demo.app */,
			);
			sourceTree = "<group>";
		};
/* End PBXGroup section */

/* Begin PBXNativeTarget section */
		T1 /* Demo */ = {
			isa = PBXNativeTarget;
			buildPhases = (
				S1 /* Sources */,
			);
			buildRules = (
			);
			dependencies = (
			);
			name = Demo;
			productName = Demo;
			productReference = F1 /* Demo.app */;
			productType = "com.apple.product-type.application";
		};
		T2 /* Ext */ = {
			isa = PBXNativeTarget;
			buildPhases = (
				S2 /* Sources */,
			);
			name = Ext;
			productType = "com.apple.product-type.app-extension";
		};
/* End PBXNativeTarget section */

/* Begin PBXProject section */
		P1 /* Project object */ = {
			isa = PBXProject;
			attributes = {
				BuildIndependentTargetsInParallel = 1;
			};
			buildConfigurationList = C1;
			mainGroup = G1;
			targets = (
				T1 /* Demo */,
				T2 /* Ext */,
			);
		};
/* End PBXProject section */
	};
	rootObject = P1 /* Project object */;
}
`

func TestPBXObjectsInsertAtAddsAnObject(t *testing.T) {
	at, ok := PBXObjectsInsertAt(pbxFixture)
	if !ok {
		t.Fatal("PBXObjectsInsertAt() found nothing")
	}
	edited := string(insertAt(pbxFixture, at, "\n\t\tNEW /* Thing */ = {isa = PBXThing; name = Thing; };\n\t"))
	if !strings.Contains(edited, "NEW /* Thing */") {
		t.Fatalf("inserted object is not in the file:\n%s", edited)
	}
	if _, ok := parsePBXObjects(edited)["NEW"]; !ok {
		t.Error("the edited file does not parse the new object")
	}
	// The object table must still close, and the root object survive.
	if _, ok := parsePBXObjects(edited)["P1"]; !ok {
		t.Error("the project object was lost")
	}
}

func TestPBXAppendToListAppendsToTheList(t *testing.T) {
	at, text, ok := PBXAppendToList(pbxFixture, "T1", "buildPhases", "S9 /* Frameworks */")
	if !ok {
		t.Fatal("PBXAppendToList(T1, buildPhases) found nothing")
	}
	edited := string(insertAt(pbxFixture, at, text))
	if got := parsePBXObjects(edited)["T1"].lists["buildPhases"]; len(got) != 2 || got[1] != "S9" {
		t.Errorf("buildPhases = %v, want [S1 S9]\n%s", got, edited)
	}
	// The extension target must be untouched.
	if got := parsePBXObjects(edited)["T2"].lists["buildPhases"]; len(got) != 1 || got[0] != "S2" {
		t.Errorf("T2 buildPhases = %v, want [S2]", got)
	}
}

// A list that puts its last entry and its closing paren on one line — and one
// whose last entry has no trailing comma — still needs a separator. Without it
// CoreFoundation's plist parser, which is what Xcode reads project.pbxproj with,
// stops at the missing comma and refuses the file.
func TestPBXAppendToListKeepsCompactAndUntrailedListsParseable(t *testing.T) {
	cases := []struct {
		name  string
		entry string
		file  string
	}{
		{"compact list", "S1", strings.Replace(pbxFixture, "buildPhases = (\n				S1 /* Sources */,\n			);", "buildPhases = (S1 /* Sources */);", 1)},
		{"no trailing comma", "S1", strings.Replace(pbxFixture, "				S1 /* Sources */,\n", "				S1 /* Sources */\n", 1)},
		{"empty list on one line", "", strings.Replace(pbxFixture, "buildPhases = (\n\t\t\t\tS1 /* Sources */,\n\t\t\t);", "buildPhases = ();", 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at, text, ok := PBXAppendToList(tc.file, "T1", "buildPhases", "S9 /* Frameworks */")
			if !ok {
				t.Fatalf("PBXAppendToList() found no list in the %s shape", tc.name)
			}
			edited := string(insertAt(tc.file, at, text))
			got := parsePBXObjects(edited)["T1"].lists["buildPhases"]
			if len(got) == 0 || got[len(got)-1] != "S9" {
				t.Fatalf("buildPhases = %v, want S9 last\n%s", got, edited)
			}
			if tc.entry != "" {
				if got[0] != tc.entry {
					t.Errorf("buildPhases = %v, want the original entry %s first", got, tc.entry)
				}
			}
			// The delimiter still balances and closes.
			if strings.Count(edited, "(") != strings.Count(edited, ")") {
				t.Errorf("parens no longer balance:\n%s", edited)
			}
			if !strings.Contains(edited, "S9 /* Frameworks */,") {
				t.Errorf("the appended entry is not a comma-terminated line:\n%s", edited)
			}
		})
	}
}

func TestPBXAppendToListReportsAMissingKey(t *testing.T) {
	// The fixture's targets carry no packageProductDependencies, so the caller
	// has to write the key itself.
	if _, _, ok := PBXAppendToList(pbxFixture, "T1", "packageProductDependencies", "D1"); ok {
		t.Error("PBXAppendToList() found a list that is not there")
	}
	at, ok := PBXKeyInsertAt(pbxFixture, "T1")
	if !ok {
		t.Fatal("PBXKeyInsertAt() found nothing")
	}
	edited := string(insertAt(pbxFixture, at, "\n\t\t\tpackageProductDependencies = (\n\t\t\t\tD1 /* AppStorys_iOS */,\n\t\t\t);"))
	objs := parsePBXObjects(edited)
	if got := objs["T1"].lists["packageProductDependencies"]; len(got) != 1 || got[0] != "D1" {
		t.Fatalf("packageProductDependencies = %v, want [D1]\n%s", got, edited)
	}
	if objs["T1"].attrs["productType"] != "com.apple.product-type.application" {
		t.Error("the new key displaced the object's own attributes")
	}
}

func TestPBXSectionInsertAtKeepsTheFilesOrder(t *testing.T) {
	at, ok := PBXSectionInsertAt(pbxFixture, "XCRemoteSwiftPackageReference")
	if !ok {
		t.Fatal("PBXSectionInsertAt() found nothing")
	}
	// X sorts after PBXProject, so the new section belongs at the end.
	edited := string(insertAt(pbxFixture, at, "\n/* Begin XCRemoteSwiftPackageReference section */\n\t\tR1 /* XCRemoteSwiftPackageReference \"x\" */ = {isa = XCRemoteSwiftPackageReference; repositoryURL = \"x\"; };\n/* End XCRemoteSwiftPackageReference section */\n"))
	if strings.Index(edited, "Begin XCRemoteSwiftPackageReference") < strings.Index(edited, "End PBXProject section") {
		t.Error("the new section was inserted before a section that sorts earlier")
	}
	if _, ok := parsePBXObjects(edited)["R1"]; !ok {
		t.Error("the new section's object does not parse")
	}

	// A section that sorts first goes before PBXFileReference.
	at, ok = PBXSectionInsertAt(pbxFixture, "PBXBuildFile")
	if !ok {
		t.Fatal("PBXSectionInsertAt(PBXBuildFile) found nothing")
	}
	if at > strings.Index(pbxFixture, "/* Begin PBXFileReference section */") {
		t.Error("PBXBuildFile was not placed before PBXFileReference")
	}
}

func TestPBXFrameworksPhaseLookup(t *testing.T) {
	if _, ok := PBXFrameworksPhaseID(pbxFixture, "T1"); ok {
		t.Error("PBXFrameworksPhaseID() found a phase the fixture does not have")
	}
	withPhase := strings.Replace(pbxFixture, "T1 /* Demo */ = {\n\t\t\tisa = PBXNativeTarget;",
		"F9 /* Frameworks */ = {\n\t\t\tisa = PBXFrameworksBuildPhase;\n\t\t\tfiles = (\n\t\t\t);\n\t\t};\n\t\tT1 /* Demo */ = {\n\t\t\tisa = PBXNativeTarget;", 1)
	withPhase = strings.Replace(withPhase, "S1 /* Sources */,", "S1 /* Sources */,\n\t\t\t\tF9 /* Frameworks */,", 1)
	id, ok := PBXFrameworksPhaseID(withPhase, "T1")
	if !ok || id != "F9" {
		t.Fatalf("PBXFrameworksPhaseID() = %q, %v; want F9, true", id, ok)
	}
	if _, ok := PBXFrameworksPhaseID(withPhase, "T2"); ok {
		t.Error("PBXFrameworksPhaseID() attributed T1's phase to T2")
	}
	at, text, ok := PBXAppendToList(withPhase, "F9", "files", "B1 /* AppStorys_iOS in Frameworks */")
	if !ok {
		t.Fatal("PBXAppendToList(F9, files) found nothing")
	}
	edited := string(insertAt(withPhase, at, text))
	if got := parsePBXObjects(edited)["F9"].lists["files"]; len(got) != 1 || got[0] != "B1" {
		t.Errorf("frameworks files = %v, want [B1]", got)
	}
}

func TestPBXAppTargetIDPicksTheApplication(t *testing.T) {
	id, ok := PBXAppTargetID(pbxFixture)
	if !ok || id != "T1" {
		t.Fatalf("PBXAppTargetID() = %q, %v; want T1, true (the extension is not the app)", id, ok)
	}
	if id, ok := PBXProjectObjectID(pbxFixture); !ok || id != "P1" {
		t.Fatalf("PBXProjectObjectID() = %q, %v; want P1, true", id, ok)
	}
}

func TestPBXPackageNamesReadsReferencesAndProducts(t *testing.T) {
	if names := PBXPackageNames(pbxFixture); len(names) != 0 {
		t.Errorf("PBXPackageNames() = %v, want nothing for a project with no packages", names)
	}
	withRef := strings.Replace(pbxFixture, "/* Begin PBXGroup section */",
		"/* Begin XCRemoteSwiftPackageReference section */\n"+
			"\t\tR1 /* XCRemoteSwiftPackageReference \"Appstorys_iOS\" */ = {isa = XCRemoteSwiftPackageReference; repositoryURL = \"https://github.com/appversal/Appstorys_iOS.git\"; };\n"+
			"\t\tR2 /* XCLocalSwiftPackageReference \"../iOSSDK-Downgraded-15\" */ = {isa = XCLocalSwiftPackageReference; relativePath = ../iOSSDK-Downgraded-15; };\n"+
			"\t\tD1 /* AppStorys_iOS */ = {isa = XCSwiftPackageProductDependency; productName = AppStorys_iOS; };\n"+
			"/* End XCRemoteSwiftPackageReference section */\n\n/* Begin PBXGroup section */", 1)
	names := PBXPackageNames(withRef)
	want := map[string]bool{"Appstorys_iOS": true, "iOSSDK-Downgraded-15": true, "AppStorys_iOS": true}
	if len(names) != len(want) {
		t.Fatalf("PBXPackageNames() = %v, want the reference and product names", names)
	}
	for _, n := range names {
		if !want[n] {
			t.Errorf("PBXPackageNames() = %v, unexpected %q", names, n)
		}
	}
}

func TestPBXHelpersOnARealProject(t *testing.T) {
	path := "../../testdata/fixtures/ios/xcodeproj-synchronized/Appversal_demo.xcodeproj/project.pbxproj"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	target, ok := PBXAppTargetID(src)
	if !ok {
		t.Fatal("PBXAppTargetID() found no application target in the fixture")
	}
	if _, ok := PBXProjectObjectID(src); !ok {
		t.Error("PBXProjectObjectID() found no project object")
	}
	if _, ok := PBXObjectsInsertAt(src); !ok {
		t.Error("PBXObjectsInsertAt() found no insertion point")
	}
	if _, ok := PBXKeyInsertAt(src, target); !ok {
		t.Error("PBXKeyInsertAt() found no insertion point in the app target")
	}
	// The fixture has no package wiring: both list keys must be reported absent
	// so the caller writes them.
	if _, _, ok := PBXAppendToList(src, target, "packageProductDependencies", "D1"); ok {
		t.Error("PBXAppendToList() found a list the fixture does not have")
	}
}

func insertAt(src string, at int, text string) []byte {
	out := make([]byte, 0, len(src)+len(text))
	out = append(out, src[:at]...)
	out = append(out, text...)
	out = append(out, src[at:]...)
	return out
}

func TestPBXTargetsLinkingProductIsPerTarget(t *testing.T) {
	withProduct := strings.Replace(pbxFixture, "/* Begin PBXGroup section */",
		"/* Begin XCRemoteSwiftPackageReference section */\n"+
			"\t\tR1 /* XCRemoteSwiftPackageReference \"Appstorys_iOS\" */ = {isa = XCRemoteSwiftPackageReference; repositoryURL = \"https://github.com/appversal/Appstorys_iOS\"; };\n"+
			"/* End XCRemoteSwiftPackageReference section */\n\n"+
			"/* Begin XCSwiftPackageProductDependency section */\n"+
			"\t\tD1 /* AppStorys_iOS */ = {isa = XCSwiftPackageProductDependency; package = R1 /* XCRemoteSwiftPackageReference \"Appstorys_iOS\" */; productName = AppStorys_iOS; };\n"+
			"/* End XCSwiftPackageProductDependency section */\n\n"+
			"/* Begin PBXBuildFile section */\n"+
			"\t\tB1 /* AppStorys_iOS in Frameworks */ = {isa = PBXBuildFile; productRef = D1 /* AppStorys_iOS */; };\n"+
			"/* End PBXBuildFile section */\n\n"+
			"/* Begin PBXFrameworksBuildPhase section */\n"+
			"\t\tF2 /* Frameworks */ = {isa = PBXFrameworksBuildPhase; files = (\n\t\t\t\tB1 /* AppStorys_iOS in Frameworks */,\n\t\t\t); };\n"+
			"/* End PBXFrameworksBuildPhase section */\n\n/* Begin PBXGroup section */", 1)
	if ids := PBXTargetsLinkingProduct(withProduct, "AppStorys_iOS"); len(ids) != 0 {
		t.Errorf("PBXTargetsLinkingProduct() = %v, want nothing: no target lists the product", ids)
	}

	// The extension (T2) lists it but has no build file for it: referenced, not
	// linked.
	listed := strings.Replace(withProduct, "\t\t\tname = Ext;", "\t\t\tname = Ext;\n\t\t\tpackageProductDependencies = (\n\t\t\t\tD1 /* AppStorys_iOS */,\n\t\t\t);", 1)
	if ids := PBXTargetsLinkingProduct(listed, "AppStorys_iOS"); len(ids) != 0 {
		t.Errorf("PBXTargetsLinkingProduct() = %v, want nothing: a product dependency with no build file in a frameworks phase is not linked", ids)
	}

	// The extension (T2) links it — the build file is in its frameworks phase; the
	// app (T1) does not.
	linked := strings.Replace(listed, "\t\t\t\tS2 /* Sources */,", "\t\t\t\tS2 /* Sources */,\n\t\t\t\tF2 /* Frameworks */,", 1)
	ids := PBXTargetsLinkingProduct(linked, "AppStorys_iOS")
	if len(ids) != 1 || ids[0] != "T2" {
		t.Errorf("PBXTargetsLinkingProduct() = %v, want [T2] (the extension, not the app)", ids)
	}
	if ids := PBXTargetsLinkingProduct(linked, "appstorys_ios"); len(ids) != 1 {
		t.Errorf("PBXTargetsLinkingProduct() = %v, want the product found case-insensitively", ids)
	}
	products := PBXTargetProducts(linked, "T2", "AppStorys_iOS")
	if len(products) != 1 || products[0].ProductID != "D1" || !products[0].Listed || products[0].BuildFile != "B1" || !products[0].PackageDefined || products[0].Local {
		t.Errorf("PBXTargetProducts(T2) = %+v, want D1 listed, linked by B1, from the remote R1", products)
	}

	// The same link with the product's package pointer dangling is not a link.
	dangling := strings.Replace(linked, "package = R1 /*", "package = GONE /*", 1)
	if ids := PBXTargetsLinkingProduct(dangling, "AppStorys_iOS"); len(ids) != 0 {
		t.Errorf("PBXTargetsLinkingProduct() = %v, want nothing: the product's package pointer does not resolve", ids)
	}
	if p := PBXTargetProducts(dangling, "T2", "AppStorys_iOS"); len(p) != 1 || p[0].Package != "GONE" || p[0].PackageDefined {
		t.Errorf("PBXTargetProducts(T2) = %+v, want D1 with the dangling pointer GONE", p)
	}
}

// A reference the project already has is reused by id rather than duplicated.
func TestPBXRemoteReferenceIDForFindsTheExistingReference(t *testing.T) {
	if _, ok := PBXRemoteReferenceIDFor(pbxFixture, "Appstorys_iOS"); ok {
		t.Error("PBXRemoteReferenceIDFor() found a reference the fixture does not have")
	}
	withRef := strings.Replace(pbxFixture, "/* Begin PBXGroup section */",
		"/* Begin XCRemoteSwiftPackageReference section */\n"+
			"\t\tR1 /* XCRemoteSwiftPackageReference \"Appstorys_iOS\" */ = {isa = XCRemoteSwiftPackageReference; repositoryURL = \"https://github.com/appversal/Appstorys_iOS.git\"; };\n"+
			"\t\tR2 /* XCLocalSwiftPackageReference \"../iOSSDK-Downgraded-15\" */ = {isa = XCLocalSwiftPackageReference; relativePath = ../iOSSDK-Downgraded-15; };\n"+
			"/* End XCRemoteSwiftPackageReference section */\n\n/* Begin PBXGroup section */", 1)
	if id, ok := PBXRemoteReferenceIDFor(withRef, "Appstorys_iOS"); !ok || id != "R1" {
		t.Errorf("PBXRemoteReferenceIDFor() = %q, %v; want R1, true (URL without the .git suffix)", id, ok)
	}
	// A local reference is never matched by its folder name, not even one named
	// after the SDK: the folder may be missing or hold another package, and only
	// its manifest can say.
	if id, ok := PBXRemoteReferenceIDFor(withRef, "iOSSDK-Downgraded-15"); ok {
		t.Errorf("PBXRemoteReferenceIDFor() = %q, want nothing: R2 is a local reference", id)
	}
	localOnly := strings.Replace(pbxFixture, "/* Begin PBXGroup section */",
		"/* Begin XCLocalSwiftPackageReference section */\n"+
			"\t\tL1 /* XCLocalSwiftPackageReference \"../Appstorys_iOS\" */ = {isa = XCLocalSwiftPackageReference; relativePath = ../Appstorys_iOS; };\n"+
			"/* End XCLocalSwiftPackageReference section */\n\n/* Begin PBXGroup section */", 1)
	if id, ok := PBXRemoteReferenceIDFor(localOnly, "Appstorys_iOS"); ok {
		t.Errorf("PBXRemoteReferenceIDFor() = %q, want nothing: a folder named after the package is not the package", id)
	}
}
