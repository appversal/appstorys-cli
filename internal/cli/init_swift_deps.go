package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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
	// Tuist is true when Tuist generates the Xcode project from manifests.
	Tuist bool
	// XcodeGen is true when XcodeGen generates it from project.yml.
	XcodeGen bool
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
// A project file whose application targets all link AppStorys is left alone —
// linked meaning a build file in the frameworks phase, not merely a product
// dependency. A reference the project already has, remote or a local workaround
// copy whose manifest declares the product, is reused rather than duplicated:
// a second reference to the same product is worse than a manual step. That
// decision is per project file: a repository with several .xcodeproj files wires
// each of them.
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

	if project.TuistManifest(app.Root) != "" {
		// Tuist writes the Xcode project, so an edit there would be lost.
		plan.Tuist = true
		plan.Manual = !tuistSDKDependency(app.Root).Found || !tuistLinksSDK(app.Root)
		return plan, nil
	}
	if project.XcodeGenManifest(app.Root) != "" {
		plan.XcodeGen = true
		return plan, planXcodeGenDependency(app.Root, &plan)
	}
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
		linkedApps, broken := appTargetsLinking(app.Root, rel, src, appTargets)
		if broken != "" {
			// An application target uses the SDK's product, but through a link
			// that cannot resolve. The patch layer only inserts, so it cannot
			// remove the broken object, and writing a second product beside it
			// would give the target two providers of one name.
			plan.Manual = true
			plan.ManualWhy = broken
			continue
		}
		// Whether an App Clip links it says nothing of the app, unless it uses it.
		needing, err := targetsNeedingSDK(app, rel, src, appTargets)
		if err != nil {
			return plan, err
		}
		unlinked := slices.DeleteFunc(slices.Clone(needing), func(t string) bool { return slices.Contains(linkedApps, t) })
		if len(unlinked) == 0 {
			// Every application target links the SDK, so the app can import it.
			// A link from another target is not enough: an extension cannot
			// import the SDK, and its link says nothing about the app.
			continue
		}
		if len(linkedApps) > 0 {
			// Some application targets link it and some do not. The CLI writes
			// only into a project file none of whose application targets link
			// the SDK, and then into one of them; here it writes nothing, and
			// which of the rest to link is the developer's call — but it must
			// not pass in silence: a target that compiles the init call without
			// the link will not build.
			plan.Manual = true
			plan.ManualWhy = fmt.Sprintf(
				"%d application target(s) do not link AppStorys_iOS — add the product to them in Xcode (Frameworks, Libraries and Embedded Content)",
				len(unlinked))
			continue
		}
		// Either the package is not referenced at all, or it is referenced and
		// nothing the app compiles links it — the state a half-finished Xcode
		// edit leaves behind, such as a product dependency with no build file in
		// the frameworks phase. Both are completed here rather than reported: the
		// init call this command writes needs the import to compile.
		written, why := planPBXPackage(app.Root, src, rel, plan.Version)
		if len(written) == 0 {
			// The writer declined. Silence here would leave the init call
			// unbuildable, so the step says what stopped it.
			plan.Manual = true
			plan.ManualWhy = fmt.Sprintf("%s could not be wired automatically", rel)
			if why != "" {
				plan.ManualWhy += ": " + why
			}
			continue
		}
		plan.OtherAppTargets += len(needing) - 1
		plan.Suggestions = append(plan.Suggestions, written...)
	}
	return plan, nil
}

// appTargetsLinking returns the given application targets that link the
// AppStorys product: a build file for it in the target's frameworks phase, a
// product dependency the target lists, and a package pointer that resolves —
// to a local package that exists on disk and declares the product, when it is
// local. Naming the product in packageProductDependencies alone does not link
// it.
//
// broken is a step for the developer when an application target uses the
// product through a link that cannot resolve — a package pointer to an object
// the file does not define, or a local package that is missing or is not the
// SDK. Such a target is neither linked nor safe to complete. Targets are
// visited in id order, so the step is the same on every run.
func appTargetsLinking(root, rel, src string, appTargets []string) (linked []string, broken string) {
	for _, a := range appTargets {
		isLinked := false
		for _, p := range project.PBXTargetProducts(src, a, appStorysProductName) {
			if p.Package != "" && !p.PackageDefined {
				if broken == "" {
					broken = fmt.Sprintf(
						"%s: the app target uses the %s product %s, whose package reference %s is not in the file — remove the product in Xcode (Frameworks, Libraries and Embedded Content) and run init again",
						rel, appStorysProductName, p.ProductID, p.Package)
				}
				continue
			}
			if p.Package == "" {
				// Xcode writes a local package's product with no `package`
				// pointer and resolves it by name against the project's local
				// package references. It links only if one of them is there and
				// provides the product.
				if why := pointerlessProductProblem(root, rel, src); why != "" {
					if broken == "" {
						broken = fmt.Sprintf(
							"%s: the app target uses the %s product from %s — restore that checkout or replace it with %s in Xcode (Package Dependencies)",
							rel, appStorysProductName, why, appStorysPackageURL)
					}
					continue
				}
			}
			if p.Local {
				if state, why := localPackage(root, rel, p.LocalPath); state != localIsSDK {
					if broken == "" {
						broken = fmt.Sprintf(
							"%s: the app target uses the %s product from %s — restore that checkout or replace it with %s in Xcode (Package Dependencies)",
							rel, appStorysProductName, why, appStorysPackageURL)
					}
					continue
				}
			}
			if p.Linked() {
				isLinked = true
			}
		}
		if isLinked {
			linked = append(linked, a)
		}
	}
	return linked, broken
}

// pointerlessProductProblem says why a product with no `package` pointer cannot
// resolve, or "" when it can (or the CLI cannot tell). Such a product is
// resolved by name against the project's local package references, so it
// resolves when one of them provides the SDK. A project with no local
// reference at all — an older Xcode that added the package folder as a file
// reference — is not judged: there is nothing the CLI can read.
func pointerlessProductProblem(root, rel, src string) string {
	locals := project.PBXLocalReferences(src)
	if len(locals) == 0 {
		return ""
	}
	first := ""
	for _, l := range locals {
		state, why := localPackage(root, rel, l.Path)
		if state == localIsSDK {
			return ""
		}
		if first == "" {
			first = why
		}
	}
	return first
}

// localPackageState is what reading a local package reference found.
type localPackageState int

const (
	localIsSDK      localPackageState = iota // the manifest declares the product
	localMissing                             // nothing at relativePath
	localUnreadable                          // a folder with no readable Package.swift
	localNotSDK                              // a manifest that does not declare the product
)

// localPackage reads the local package a reference points at and says whether
// it provides the SDK; why describes it for a step when it does not. Xcode
// anchors relativePath at the folder that holds the .xcodeproj — SOURCE_ROOT —
// not at the bundle itself; rel is the path to project.pbxproj, so its directory
// is the bundle and the one above it is the project folder.
func localPackage(root, rel, relativePath string) (state localPackageState, why string) {
	projectDir := path.Dir(path.Dir(rel))
	dir := filepath.Join(root, filepath.FromSlash(projectDir), filepath.FromSlash(relativePath))
	if _, err := os.Stat(dir); err != nil {
		return localMissing, fmt.Sprintf("the local package at %s, which does not exist", relativePath)
	}
	data, err := os.ReadFile(filepath.Join(dir, "Package.swift"))
	if err != nil {
		return localUnreadable, fmt.Sprintf("the local package at %s, whose Package.swift could not be read", relativePath)
	}
	if !appStorysProductDecl.Match(data) {
		return localNotSDK, fmt.Sprintf("the local package at %s, which does not declare the %s product", relativePath, appStorysProductName)
	}
	return localIsSDK, ""
}

// appStorysProductDecl matches the SDK's product or package declaration in a
// Package.swift manifest. A bare mention of the name (a comment, a test target
// called AppStorys_iOSTests) is not a declaration, and accepting one would point
// the product at a package that provides nothing with that name.
var appStorysProductDecl = regexp.MustCompile(`(?i)name:\s*"` + appStorysProductName + `"`)

// appStorysReference finds the package reference a project file already has for
// the SDK: a remote reference whose URL names it, or a local one whose manifest
// declares its product. The id it returns is what a product written later has to
// point at, and comment is the one Xcode writes after a pointer to it.
//
// A local reference is identified by its manifest, never by its folder name: a
// folder called Appstorys_iOS can be missing or hold some other package.
//
// declined is non-empty when a local reference exists that might be the SDK but
// cannot be confirmed — its manifest cannot be read, or its folder is named
// after the SDK and its manifest does not declare the product. Writing a second
// reference beside it could leave two providers of one product name, and
// reusing it would point the app at a package it cannot resolve; declining is
// better than either, and the caller turns the reason into a step.
func appStorysReference(root, rel, src string) (id, comment string, found bool, declined string) {
	if id, ok := project.PBXRemoteReferenceIDFor(src, appStorysPackageName); ok {
		return id, fmt.Sprintf("XCRemoteSwiftPackageReference \"%s\"", appStorysPackageName), true, ""
	}
	for _, local := range project.PBXLocalReferences(src) {
		state, why := localPackage(root, rel, local.Path)
		if state == localIsSDK {
			return local.ID, fmt.Sprintf("XCLocalSwiftPackageReference \"%s\"", local.Path), true, ""
		}
		namedLikeTheSDK := strings.EqualFold(filepath.Base(local.Path), appStorysPackageName)
		if namedLikeTheSDK || state != localNotSDK {
			return "", "", false, "it references " + why
		}
		// A readable package that is not the SDK and is not named like it is
		// some other dependency: it says nothing about this one.
	}
	return "", "", false, ""
}

// appStorysProduct finds a product dependency object a project file already has
// for the SDK whose own `package` pointer is the reference the CLI is reusing.
// One that points at a reference the file no longer defines is a leftover —
// reusing it would carry the dangling pointer forward — and one that points at
// some other reference is not the package the CLI identified as the SDK.
func appStorysProduct(src, refID string) (string, bool) {
	for _, id := range project.PBXProductDependencyIDs(src, appStorysProductName) {
		pkg, ok := project.PBXObjectAttr(src, id, "package")
		if ok && pkg == refID && project.PBXObjectDefined(src, pkg) {
			return id, true
		}
	}
	return "", false
}

// planPBXPackage builds the insertions for one project.pbxproj: whatever the
// project is missing to link the SDK into its app target. What the target or
// the project already has is reused, not written twice — a product the target
// already lists, a build file already in its frameworks phase, a reference the
// project already has — and the pieces still missing are written even then,
// because a reference or a product dependency nothing links cannot be imported.
//
// When it writes nothing, why names what stopped it, for the developer's step.
// The caller has already declined a target whose existing link cannot resolve.
func planPBXPackage(root, src, rel, version string) ([]suggest.Suggestion, string) {
	target, ok := project.PBXAppTargetID(src)
	if !ok {
		// No application target: the package would have nothing to link into.
		return nil, "it has no application target"
	}
	projectID, ok := project.PBXProjectObjectID(src)
	if !ok {
		return nil, "it has no project object"
	}

	// What the target already uses comes first: a product it lists, or links,
	// whose package resolves is the one to finish wiring — it carries its own
	// reference, so nothing else is written for it. Products are in id order.
	var (
		prodID, refID, refComment string
		hasProduct, hasReference  bool
		listed                    bool
		buildFileID               string
	)
	for _, p := range project.PBXTargetProducts(src, target, appStorysProductName) {
		if p.Package == "" || p.PackageDefined {
			prodID, hasProduct, listed, buildFileID = p.ProductID, true, p.Listed, p.BuildFile
			break
		}
	}
	hasBuildFile := buildFileID != ""

	if !hasProduct {
		// A reference is reused rather than duplicated — and its id is what the
		// product has to point at, so a product written against a fresh id would
		// dangle. An existing product object is reused only when its own
		// `package` pointer is that reference.
		var declined string
		refID, refComment, hasReference, declined = appStorysReference(root, rel, src)
		if declined != "" {
			return nil, declined
		}
		if !hasReference {
			refID = pbxPackageID(rel, "reference")
			refComment = fmt.Sprintf("XCRemoteSwiftPackageReference \"%s\"", appStorysPackageName)
		}
		prodID, hasProduct = appStorysProduct(src, refID)
		if !hasProduct {
			prodID = pbxPackageID(rel, "product")
		}
		// A product the target does not use, reused or new, has to be listed.
		listed = false
	}
	if !hasBuildFile {
		buildFileID = pbxPackageID(rel, "buildfile")
	}
	writeReference := !hasReference && refID != ""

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
			Requires:   []string{iosKeyRequires},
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
	if writeReference {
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
				"			package = %s /* %s */;\n"+
				"			productName = %s;\n"+
				"		};\n",
			prodID, appStorysProductName, refID, refComment, appStorysProductName),
			fmt.Sprintf("Add the %s product dependency", appStorysProductName),
			"package-product")
	}

	// 3. the build file that links it, unless the frameworks phase has one
	if !hasBuildFile {
		addObject("PBXBuildFile", fmt.Sprintf("\t\t%s /* %s in Frameworks */ = {isa = PBXBuildFile; productRef = %s /* %s */; };\n",
			buildFileID, appStorysProductName, prodID, appStorysProductName),
			fmt.Sprintf("Link %s into the app target", appStorysProductName), "package-build-file")
	}

	// 4. the project's list of references, when the reference is new
	if writeReference {
		refEntry := fmt.Sprintf("%s /* XCRemoteSwiftPackageReference \"%s\" */", refID, appStorysPackageName)
		if at, text, ok := project.PBXAppendToList(src, projectID, "packageReferences", refEntry); ok {
			add(at, text, "Record the package reference on the project", "project-package-references")
		} else if at, ok := project.PBXKeyInsertAt(src, projectID); ok {
			add(at, "\n"+project.PBXObjectIndent(src, projectID)+"packageReferences = (\n				"+refEntry+",\n"+
				project.PBXObjectIndent(src, projectID)+");",
				"Record the package reference on the project", "project-package-references")
		}
	}

	// 5. the target's product dependency list, unless it already names the product
	prodEntry := fmt.Sprintf("%s /* %s */", prodID, appStorysProductName)
	if listed {
		// nothing to add
	} else if at, text, ok := project.PBXAppendToList(src, target, "packageProductDependencies", prodEntry); ok {
		add(at, text, fmt.Sprintf("Link %s from the app target", appStorysProductName), "target-package-products")
	} else if at, ok := project.PBXKeyInsertAt(src, target); ok {
		add(at, "\n"+project.PBXObjectIndent(src, target)+"packageProductDependencies = (\n"+"\t\t\t\t"+prodEntry+",\n"+
			project.PBXObjectIndent(src, target)+");",
			fmt.Sprintf("Link %s from the app target", appStorysProductName), "target-package-products")
	}
	if hasBuildFile {
		// The frameworks phase already links it; only the list entry was missing.
		return out, ""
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

	if len(out) == 0 {
		return nil, "the CLI could not find where to insert the package in it"
	}
	return out, ""
}

// pbxPackageID is a 24-hex-digit Xcode object id, derived from what it names so
// a re-run of `init` proposes the same ids rather than fresh ones.
func pbxPackageID(rel, kind string) string {
	sum := sha256.Sum256([]byte(rel + "|" + kind + "|" + appStorysPackageURL))
	return strings.ToUpper(hex.EncodeToString(sum[:12]))
}
