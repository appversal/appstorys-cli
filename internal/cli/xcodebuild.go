package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/appversal/appstorys-cli/internal/project"
)

// buildResult is the outcome of compiling the app for the iOS Simulator.
type buildResult struct {
	OK      bool
	Scheme  string
	Errors  []string // the distinct compiler errors, at most maxBuildErrors
	Log     string   // where the full output was written
	Skipped string   // why no build ran
	derived string   // xcodebuild's output folder
}

const maxBuildErrors = 10

// buildIOSApp compiles the app for the iOS Simulator with xcodebuild, so the
// report can say whether what the CLI wrote compiles — the one check static
// analysis cannot make. It needs macOS and Xcode; elsewhere it says so. It
// keeps its derived data in the user cache directory so
// a second run is incremental.
func buildIOSApp(root string) buildResult {
	if runtime.GOOS != "darwin" {
		return buildResult{Skipped: "building needs macOS with Xcode"}
	}
	if _, err := exec.LookPath("xcodebuild"); err != nil {
		return buildResult{Skipped: "xcodebuild is not on PATH (install Xcode)"}
	}
	// The project init wires the key into, so "Build passed" is about the
	// project that was changed.
	primary, _, ok := iosPrimaryProject(root)
	if !ok && project.XcodeGenManifest(root) != "" {
		return buildResult{Skipped: "there is no Xcode project yet: " + xcodeGenGenerate}
	}
	if !ok {
		return buildResult{Skipped: "no Xcode project with an application target to build"}
	}
	rels := []string{primary}
	xcodeproj := path.Dir(primary)
	container := []string{"-project", xcodeproj}
	// A workspace beside the project (CocoaPods, or the developer's own) is
	// what Xcode builds from.
	if ws, _ := filepath.Glob(filepath.Join(root, path.Dir(xcodeproj), "*.xcworkspace")); len(ws) > 0 {
		sort.Strings(ws)
		rel, _ := filepath.Rel(root, ws[0])
		container = []string{"-workspace", filepath.ToSlash(rel)}
	}

	scheme, err := pickScheme(root, container, rels[0])
	if err != nil {
		return buildResult{Skipped: err.Error()}
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	abs, _ := filepath.Abs(root)
	sum := sha256.Sum256([]byte(abs))
	derived := filepath.Join(cache, "appstorys-cli", "DerivedData", hex.EncodeToString(sum[:6]))

	args := simulatorBuildArgs(container, scheme, derived)
	cmd := exec.Command("xcodebuild", args...)
	cmd.Dir = root
	out, runErr := cmd.CombinedOutput()

	text := hideKey(string(out))

	log := filepath.Join(derived, "appstorys-cli-build.log")
	if err := os.MkdirAll(derived, 0o755); err == nil {
		_ = os.WriteFile(log, []byte(text), 0o644)
	} else {
		log = ""
	}
	res := buildResult{Scheme: scheme, Log: log, derived: derived}
	res.OK = runErr == nil && strings.Contains(text, "** BUILD SUCCEEDED **")
	if !res.OK {
		res.Errors = buildErrors(text, root)
		if len(res.Errors) == 0 {
			res.Errors = []string{"xcodebuild failed without a compiler error; see the log"}
		}
	}
	return res
}

// simulatorBuildArgs are xcodebuild's arguments for a simulator build. It is
// signed ad hoc, which needs no certificate, team or profile: an app that isn't
// signed at all has no keychain access, and the SDK fails when it launches
// although the build passed.
func simulatorBuildArgs(container []string, scheme, derived string) []string {
	return append(append([]string{}, container...),
		"-scheme", scheme,
		"-destination", "generic/platform=iOS Simulator",
		"-derivedDataPath", derived,
		"CODE_SIGN_IDENTITY=-",
		"CODE_SIGN_STYLE=Manual",
		"DEVELOPMENT_TEAM=",
		"PROVISIONING_PROFILE_SPECIFIER=",
		"build")
}

// pickScheme chooses the scheme to build: the one named like the app target
// when there is one, else the first. xcodebuild lists autocreated schemes too.
func pickScheme(root string, container []string, pbxprojRel string) (string, error) {
	cmd := exec.Command("xcodebuild", append([]string{"-list", "-json"}, container...)...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("xcodebuild -list failed; open the project in Xcode once, then re-run")
	}
	var listed struct {
		Project   struct{ Schemes []string } `json:"project"`
		Workspace struct{ Schemes []string } `json:"workspace"`
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		return "", fmt.Errorf("could not read xcodebuild's scheme list")
	}
	schemes := append(listed.Project.Schemes, listed.Workspace.Schemes...)
	if len(schemes) == 0 {
		return "", fmt.Errorf("the project has no scheme to build")
	}
	appTarget := ""
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(pbxprojRel))); err == nil {
		src := string(data)
		if target, ok := project.PBXAppTargetID(src); ok {
			appTarget, _ = project.PBXObjectAttr(src, target, "name")
		}
	}
	return chooseScheme(schemes, appTarget), nil
}

// chooseScheme prefers the scheme named like the app target, and otherwise the
// first in sorted order — not xcodebuild's listing order — so two runs on the
// same project build the same scheme and their results compare.
func chooseScheme(schemes []string, appTarget string) string {
	sorted := append([]string(nil), schemes...)
	sort.Strings(sorted)
	for _, s := range sorted {
		if appTarget != "" && s == appTarget {
			return s
		}
	}
	return sorted[0]
}

// buildErrors returns the distinct `error:` lines of an xcodebuild log, with
// paths made root-relative so they read like the rest of the report.
func buildErrors(log, root string) []string {
	abs, _ := filepath.Abs(root)
	real, _ := filepath.EvalSymlinks(abs)
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "error:") || strings.HasPrefix(line, "|") || strings.HasPrefix(line, "`") {
			continue
		}
		for _, prefix := range []string{real + "/", abs + "/", strings.TrimPrefix(real, "/private") + "/"} {
			if prefix != "/" {
				line = strings.ReplaceAll(line, prefix, "")
			}
		}
		if seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
		if len(out) == maxBuildErrors {
			break
		}
	}
	return out
}
