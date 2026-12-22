package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// The SDK's Swift package, as published.
const (
	appStorysPackageURL = "https://github.com/appversal/Appstorys_iOS"
	// appStorysPackageName is what Xcode writes in the reference's comment: the
	// package name from the repository, not the product name.
	appStorysPackageName = "Appstorys_iOS"
	appStorysProductName = "AppStorys_iOS"
)

// swiftDepsPlan is what `init` should do about the SDK package for an iOS
// project.
type swiftDepsPlan struct {
	Suggestions []suggest.Suggestion
	// Manual is true when the package still has to be added by hand: the project
	// has no Xcode project file to write, or it has one the CLI cannot wire.
	// Without this the applied init call would reference a package nothing
	// links, and nothing would say so.
	Manual bool
	// ManualWhy names what stopped the CLI, for the step it prints.
	ManualWhy string
	// XcodeProject is true when an .xcodeproj exists, which decides whether the
	// manual step is the Xcode one or a Package.swift edit.
	XcodeProject bool
	// Version is the SDK version the CLI supports, so callers that print a step
	// do not read the symbol map a second time.
	Version string
	// OtherAppTargets counts application targets the package was not linked
	// into: a project with two (a demo and a production target, say) compiles
	// the same sources, so the one that is not linked will not build.
	OtherAppTargets int
}

// planInitSwiftDependency proposes wiring the AppStorys_iOS Swift package into
// an iOS project, so `init --apply` leaves the app able to import the SDK
// instead of telling the developer to add the package in Xcode.
//
// An Xcode project needs four things for a package: the reference, the project's
// list of references, the target's product dependency, and a build file in the
// target's frameworks phase (without that last one the package is referenced but
// never linked). Each is a separate insertion into project.pbxproj; the patch
// layer is insertion-only, and applySuggestions applies same-file edits
// highest-offset-first, so they compose.
//
// A project file that already references AppStorys is left alone — including one
// that references it as a local path, which is how a developer pins a workaround
// copy of the SDK. A second reference to the same product is a duplicate, and the
// reader cannot tell the two apart for this purpose. That decision is per project
// file: a repository with several .xcodeproj files wires each of them.
func planInitSwiftDependency(app *App) (swiftDepsPlan, error) {
	var plan swiftDepsPlan

	rels, err := project.XcodeprojRels(app.Root)
	if err != nil {
		return plan, err
	}
	m, err := symbols.LoadPlatform("ios")
	if err != nil {
		return plan, err
	}
	plan.Version = m.SDKVersion

	plan.XcodeProject = len(rels) > 0
	if len(rels) == 0 {
		// Nothing to write: a bare Package.swift manifest is the developer's edit.
		plan.Manual = true
		plan.ManualWhy = "this project has no Xcode project file"
		return plan, nil
	}

	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(app.Root, rel))
		if err != nil {
			plan.Manual = true
			plan.ManualWhy = fmt.Sprintf("%s could not be read", rel)
			continue
		}
		src := string(data)
		appTargets := project.PBXAppTargetIDs(src)
		if len(appTargets) == 0 {
			// Nothing to link the product into: say so rather than leave the
			// applied init call referring to nothing.
			plan.Manual = true
			plan.ManualWhy = "this project has no application target to link the product into"
			continue
		}
		linkedApps := appTargetsLinking(src, appTargets)
		if len(linkedApps) == len(appTargets) {
			// Every application target links the SDK, so the app can import it.
			// A link from another target is not enough: an extension cannot
			// import the SDK, and its link says nothing about the app.
			continue
		}
		if len(linkedApps) > 0 {
			// Some application targets link it and some do not. The CLI links
			// into one target per project file, so completing this is the
			// developer's call — but it must not pass in silence: a target that
			// compiles the init call without the link will not build.
			plan.Manual = true
			plan.ManualWhy = fmt.Sprintf(
				"%d application target(s) do not link AppStorys_iOS — add the product to them in Xcode (Frameworks, Libraries and Embedded Content)",
				len(appTargets)-len(linkedApps))
			continue
		}
		// Either the package is not referenced at all, or it is referenced and
		// nothing the app compiles links it — the state a half-finished Xcode
		// edit leaves behind. Both are completed here rather than reported: the
		// init call this command writes needs the import to compile.
		written := planPBXPackage(app.Root, src, rel, plan.Version)
		if len(written) == 0 {
			// The writer declined — a project file it cannot follow. Silence
			// here would leave the init call unbuildable.
			plan.Manual = true
			plan.ManualWhy = fmt.Sprintf("%s could not be wired automatically", rel)
			continue
		}
		plan.OtherAppTargets += len(appTargets) - 1
		plan.Suggestions = append(plan.Suggestions, written...)
	}
	return plan, nil
}

// appTargetsLinking returns the given application targets that link the
// AppStorys product.
func appTargetsLinking(src string, appTargets []string) []string {
	linked := project.PBXTargetsLinkingProduct(src, appStorysProductName)
	var out []string
	for _, t := range linked {
		for _, a := range appTargets {
			if t == a {
				out = append(out, a)
			}
		}
	}
	return out
}

// appStorysProductDecl matches the SDK's product or package declaration in a
// Package.swift manifest. A bare mention of the name (a comment, a test target
// called AppStorys_iOSTests) is not a declaration, and accepting one would point
// the product at a package that provides nothing with that name.
var appStorysProductDecl = regexp.MustCompile(`(?i)name:\s*"` + appStorysProductName + `"`)

// appStorysReference finds the package reference a project file already has for
// the SDK: a remote reference whose URL names it, or a local one whose manifest
// declares its product. The id it returns is what a product written later has to
// point at.
//
// ok is false when a local reference exists that cannot be read. Such a package
// might be the SDK, and writing a second reference to the same product would
// leave two providers of one product name — worse than declining, which the
// caller turns into a step for the developer.
func appStorysReference(root, rel, src string) (id string, found, ok bool) {
	if id, ok := project.PBXReferenceIDFor(src, appStorysPackageName); ok {
		return id, true, true
	}
	// A local package's relativePath is anchored at the folder that holds the
	// .xcodeproj — SOURCE_ROOT — not at the bundle itself. rel is the path to
	// project.pbxproj, so its directory is the bundle and the one above it is the
	// project folder.
	projectDir := filepath.Dir(filepath.Dir(rel))
	for _, local := range project.PBXLocalReferences(src) {
		manifest := filepath.Join(root, projectDir, local.Path, "Package.swift")
		data, err := os.ReadFile(manifest)
		if err != nil {
			return "", false, false
		}
		if appStorysProductDecl.Match(data) {
			return local.ID, true, true
		}
	}
	return "", false, true
}

// appStorysProduct finds a product dependency object a project file already has
// for the SDK whose own `package` pointer resolves. One that points at a
// reference the file no longer defines is a leftover — reusing it would carry the
// dangling pointer forward.
func appStorysProduct(src string) (string, bool) {
	for _, id := range project.PBXProductDependencyIDs(src, appStorysProductName) {
		pkg, ok := project.PBXObjectAttr(src, id, "package")
		if ok && project.PBXObjectDefined(src, pkg) {
			return id, true
		}
	}
	return "", false
}

// planPBXPackage builds the insertions for one project.pbxproj: whatever the
// project is missing to link the SDK into its app target. A package the project
// already references is not referenced twice — the reference is reused — but the
// product link and the build file are written even then, because a reference
// nothing links cannot be imported.
func planPBXPackage(root, src, rel, version string) []suggest.Suggestion {
	target, ok := project.PBXAppTargetID(src)
	if !ok {
		// No application target: the package would have nothing to link into.
		return nil
	}
	projectID, ok := project.PBXProjectObjectID(src)
	if !ok {
		return nil
	}

	// What the project already has decides what is written. A reference is
	// reused rather than duplicated — and its id is what the product has to point
	// at, so a product written against a fresh id would dangle. An existing
	// product object is reused for the same reason: its own `package` pointer is
	// already resolved.
	refID, hasReference, ok := appStorysReference(root, rel, src)
	if !ok {
		return nil
	}
	if !hasReference {
		refID = pbxPackageID(rel, "reference")
	}
	prodID, hasProduct := appStorysProduct(src)
	if !hasProduct {
		prodID = pbxPackageID(rel, "product")
	}
	buildFileID := pbxPackageID(rel, "buildfile")

	var out []suggest.Suggestion
	add := func(at int, snippet, reason, anchor string) {
		out = append(out, suggest.Suggestion{
			ID:         suggest.StableID("init-dependency", rel, anchor),
			Kind:       "init",
			File:       rel,
			InsertAt:   at,
			Snippet:    snippet,
			Anchor:     anchor,
			Reason:     reason,
			Confidence: 0.9,
			Requires:   []string{iosManualSteps},
		})
	}

	// An object joins the section it belongs to when the file already has one;
	// otherwise it brings its own, with the markers Xcode writes.
	addObject := func(section, object, reason, anchor string) {
		at, ok := project.PBXSectionObjectInsertAt(src, section)
		if !ok {
			return
		}
		if project.PBXHasSection(src, section) {
			add(at, object, reason, anchor)
			return
		}
		add(at, "/* Begin "+section+" section */\n"+object+"/* End "+section+" section */\n\n", reason, anchor)
	}

	// 1. the package reference, when the project has none
	if !hasReference {
		addObject("XCRemoteSwiftPackageReference", fmt.Sprintf(
			"		%s /* XCRemoteSwiftPackageReference \"%s\" */ = {\n"+
				"			isa = XCRemoteSwiftPackageReference;\n"+
				"			repositoryURL = \"%s\";\n"+
				"			requirement = {\n"+
				"				kind = upToNextMajorVersion;\n"+
				"				minimumVersion = %s;\n"+
				"			};\n"+
				"		};\n",
			refID, appStorysPackageName, appStorysPackageURL, version),
			fmt.Sprintf("Add the AppStorys_iOS package reference (%s, from %s)", appStorysPackageURL, version),
			"package-reference")
	}

	// 2. the product a target can link, when the project has none
	if !hasProduct {
		addObject("XCSwiftPackageProductDependency", fmt.Sprintf(
			"		%s /* %s */ = {\n"+
				"			isa = XCSwiftPackageProductDependency;\n"+
				"			package = %s /* XCRemoteSwiftPackageReference \"%s\" */;\n"+
				"			productName = %s;\n"+
				"		};\n",
			prodID, appStorysProductName, refID, appStorysPackageName, appStorysProductName),
			fmt.Sprintf("Add the %s product dependency", appStorysProductName),
			"package-product")
	}

	// 3. the build file that links it
	addObject("PBXBuildFile", fmt.Sprintf("\t\t%s /* %s in Frameworks */ = {isa = PBXBuildFile; productRef = %s /* %s */; };\n",
		buildFileID, appStorysProductName, prodID, appStorysProductName),
		fmt.Sprintf("Link %s into the app target", appStorysProductName), "package-build-file")

	// 4. the project's list of references, when the reference is new
	if !hasReference {
		refEntry := fmt.Sprintf("%s /* XCRemoteSwiftPackageReference \"%s\" */", refID, appStorysPackageName)
		if at, text, ok := project.PBXAppendToList(src, projectID, "packageReferences", refEntry); ok {
			add(at, text, "Record the package reference on the project", "project-package-references")
		} else if at, ok := project.PBXKeyInsertAt(src, projectID); ok {
			add(at, "\n"+project.PBXObjectIndent(src, projectID)+"packageReferences = (\n				"+refEntry+",\n"+
				project.PBXObjectIndent(src, projectID)+");",
				"Record the package reference on the project", "project-package-references")
		}
	}

	// 5. the target's product dependency list
	prodEntry := fmt.Sprintf("%s /* %s */", prodID, appStorysProductName)
	if at, text, ok := project.PBXAppendToList(src, target, "packageProductDependencies", prodEntry); ok {
		add(at, text, fmt.Sprintf("Link %s from the app target", appStorysProductName), "target-package-products")
	} else if at, ok := project.PBXKeyInsertAt(src, target); ok {
		add(at, "\n"+project.PBXObjectIndent(src, target)+"packageProductDependencies = (\n"+"\t\t\t\t"+prodEntry+",\n"+
			project.PBXObjectIndent(src, target)+");",
			fmt.Sprintf("Link %s from the app target", appStorysProductName), "target-package-products")
	}

	// 6. the frameworks phase that actually links it — creating the phase when
	// the target has none, which a project without one still needs.
	frameworksID, hasFrameworks := project.PBXFrameworksPhaseID(src, target)
	if !hasFrameworks {
		// The phase does not exist yet, so the build file goes into the phase
		// being created: there is no list in the original text to insert into.
		frameworksID = pbxPackageID(rel, "frameworks-phase")
		phase := fmt.Sprintf(
			"		%s /* Frameworks */ = {\n"+
				"			isa = PBXFrameworksBuildPhase;\n"+
				"			buildActionMask = 2147483647;\n"+
				"			files = (\n"+
				"				%s /* %s in Frameworks */,\n"+
				"			);\n"+
				"			runOnlyForDeploymentPostprocessing = 0;\n"+
				"		};\n",
			frameworksID, buildFileID, appStorysProductName)
		if at, ok := project.PBXSectionObjectInsertAt(src, "PBXFrameworksBuildPhase"); ok {
			if !project.PBXHasSection(src, "PBXFrameworksBuildPhase") {
				phase = "/* Begin PBXFrameworksBuildPhase section */\n" + phase + "/* End PBXFrameworksBuildPhase section */\n\n"
			}
			add(at, phase, "Add a frameworks build phase to the app target", "frameworks-phase")
		}
		if at, text, ok := project.PBXAppendToList(src, target, "buildPhases",
			fmt.Sprintf("%s /* Frameworks */", frameworksID)); ok {
			add(at, text, "Add the frameworks phase to the app target", "target-build-phases")
		} else if at, ok := project.PBXKeyInsertAt(src, target); ok {
			add(at, "\n"+project.PBXObjectIndent(src, target)+"buildPhases = (\n"+
				fmt.Sprintf("				%s /* Frameworks */,\n", frameworksID)+
				project.PBXObjectIndent(src, target)+");",
				"Add the frameworks phase to the app target", "target-build-phases")
		}
	}
	if at, text, ok := project.PBXAppendToList(src, frameworksID, "files",
		fmt.Sprintf("%s /* %s in Frameworks */", buildFileID, appStorysProductName)); ok {
		add(at, text, fmt.Sprintf("Link %s in the frameworks phase", appStorysProductName), "frameworks-files")
	}

	return out
}

// pbxPackageID is a 24-hex-digit Xcode object id, derived from what it names so
// a re-run of `init` proposes the same ids rather than fresh ones.
func pbxPackageID(rel, kind string) string {
	sum := sha256.Sum256([]byte(rel + "|" + kind + "|" + appStorysPackageURL))
	return strings.ToUpper(hex.EncodeToString(sum[:12]))
}
