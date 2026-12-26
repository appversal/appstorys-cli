package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// xcodeGenAnchor marks the lines init adds to a spec for the SDK's package.
const xcodeGenAnchor = "xcodegen-package"

// planXcodeGenDependency adds the SDK's package to project.yml, which XcodeGen
// writes the Xcode project from, or says why the developer has to.
func planXcodeGenDependency(root string, plan *swiftDepsPlan) error {
	if dep, ok := project.ReadXcodeGenDependency(root, appStorysPackageURL); ok && dep.Linked {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(root, project.XcodeGenSpec))
	if err != nil {
		return fmt.Errorf("reading %s: %w", project.XcodeGenSpec, err)
	}
	lines, why := project.PlanXcodeGenPackage(data, project.XcodeGenPackage{
		Name: appStorysPackageName, URL: appStorysPackageURL, Version: plan.Version, Product: appStorysProductName,
	})
	plan.Manual, plan.ManualWhy = why != "", why
	for _, l := range lines {
		plan.Suggestions = append(plan.Suggestions, suggest.Suggestion{
			// One edit: a package nothing depends on, or the reverse, is no use.
			ID:         suggest.StableID("init", project.XcodeGenSpec, xcodeGenAnchor),
			Kind:       "init",
			File:       project.XcodeGenSpec,
			InsertAt:   l.At,
			Snippet:    l.Text,
			Anchor:     xcodeGenAnchor,
			Reason:     "Add the AppStorys_iOS package to the app target in " + project.XcodeGenSpec,
			Confidence: 0.8,
		})
	}
	return nil
}

const xcodeGenGenerate = "run `xcodegen generate`, which writes the Xcode project from " + project.XcodeGenSpec

// xcodeGenSteps says how the SDK gets into an XcodeGen app.
func xcodeGenSteps(version string) string {
	return fmt.Sprintf("in %[1]s, add `%[2]s: {url: %[3]s, from: \"%[4]s\"}` under `packages:` and `- package: %[2]s` with `product: %[5]s` to the app target's `dependencies:`, then %[6]s",
		project.XcodeGenSpec, appStorysPackageName, appStorysPackageURL, version, appStorysProductName, xcodeGenGenerate)
}

// xcodeGenKeyStep is what is left to do about the API key.
const xcodeGenKeyStep = "get the key to the call: define `" + iosKeySetting + " = <key>` in an .xcconfig that the app target's `configFiles:` in " + project.XcodeGenSpec +
	" name, and add `" + iosPlistKey + ": $(" + iosKeySetting + ")` to its Info.plist (`info: properties:` if XcodeGen writes that) — the CLI never chooses, reads or stores the key"
