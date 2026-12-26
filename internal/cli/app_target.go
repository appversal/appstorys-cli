package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/project"
)

// appTargetClasses are those of classes that the target init sets up compiles,
// or all of them when it has no entry point there. A project's App Clip, watch
// app or second app has an entry point of its own, which isn't where the SDK
// goes.
func appTargetClasses(app *App, classes []swift.ClassInfo) []swift.ClassInfo {
	rel, _, ok := iosPrimaryProject(app.Root)
	if !ok || project.IsGenerated(app.Root) {
		return classes
	}
	data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(rel)))
	if err != nil {
		return classes
	}
	target, _ := project.PBXAppTargetID(string(data))
	compiled := map[string]bool{}
	var out []swift.ClassInfo
	for _, c := range classes {
		if _, seen := compiled[c.File]; !seen {
			// Only an entry point's file matters, and there are few.
			_, entry := swift.AppEntryPoint([]swift.ClassInfo{c})
			if !entry {
				continue
			}
			compiled[c.File] = slices.Contains(project.PBXAppTargetsCompiling(app.Root, rel, c.File), target)
		}
	}
	for _, c := range classes {
		if in, entry := compiled[c.File]; !entry || in {
			out = append(out, c)
		}
	}
	if _, ok := swift.AppEntryPoint(out); !ok {
		return classes
	}
	return out
}

// targetsNeedingSDK are those of a project's application targets that have to
// link the SDK. An App Clip or an app for another platform does only when it
// compiles a file that imports it.
func targetsNeedingSDK(app *App, rel, src string, targets []string) ([]string, error) {
	if !slices.ContainsFunc(targets, func(t string) bool { return !project.PBXIsMainApp(src, t) }) ||
		!slices.ContainsFunc(targets, func(t string) bool { return project.PBXIsMainApp(src, t) }) {
		return targets, nil
	}
	files, err := sourceFiles(app, project.IOS)
	if err != nil {
		return nil, err
	}
	var using []string
	for _, f := range files {
		if data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(f))); err == nil && strings.HasSuffix(f, ".swift") && strings.Contains(string(data), "import "+appStorysProductName) {
			using = append(using, f)
		}
	}
	users := project.PBXAppTargetsCompiling(app.Root, rel, using...)
	var out []string
	for _, t := range targets {
		if project.PBXIsMainApp(src, t) || slices.Contains(users, t) {
			out = append(out, t)
		}
	}
	return out, nil
}
