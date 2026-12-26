package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
)

// sdkDependency is what the project's build files say about the
// AppStorys SDK. Version is empty when the dependency exists but its
// version can't be read statically (a git or path dependency, or a
// catalog reference that doesn't resolve).
type sdkDependency struct {
	Found   bool
	Version string
	File    string
	Line    int
	// Minimum is true when Version is the least an iOS project asks for, not
	// what it resolves to or pins.
	Minimum bool
}

var (
	wholeVersionRe = regexp.MustCompile(`^[=v ]*\d+\.\d+\.\d+[\w.+-]*$`)
	majorRe        = regexp.MustCompile(`\d+`)
)

// olderThan reports whether the app's SDK is known to be older than supported. A
// range or a minimum isn't one version: it can bring supported, unless it is of
// an earlier major version and has no other end.
func (d sdkDependency) olderThan(supported string) bool {
	v := strings.TrimSpace(d.Version)
	if d.Minimum || strings.HasPrefix(v, "^") || strings.HasPrefix(v, "~") {
		if strings.ContainsAny(v, "<>| ") {
			return false
		}
		has, _ := strconv.Atoi(majorRe.FindString(v))
		want, _ := strconv.Atoi(majorRe.FindString(supported))
		return has < want
	}
	m := regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`).FindStringSubmatch(supported)
	if m == nil || !wholeVersionRe.MatchString(v) {
		return false
	}
	var want [3]int
	for i := range want {
		want[i], _ = strconv.Atoi(m[i+1])
	}
	return !atLeast(v, want)
}

// detectSDKDependency reads the build and lock files for p. A lock file's
// resolved version is preferred over the declared range when present.
func detectSDKDependency(root string, p project.Platform) (sdkDependency, error) {
	switch p {
	case project.Android:
		return androidSDKDependency(root)
	case project.Flutter:
		return flutterSDKDependency(root)
	case project.ReactNative:
		return reactNativeSDKDependency(root)
	case project.IOS:
		return iosSDKDependency(root)
	default:
		return sdkDependency{}, nil
	}
}

var (
	androidCoordRe   = regexp.MustCompile(`(?i)appstorys-android-sdk[\w-]*:([0-9][\w.+-]*)`)
	tomlVersionRe    = regexp.MustCompile(`\bversion\s*=\s*"([^"]+)"`)
	tomlVersionRefRe = regexp.MustCompile(`\bversion\.ref\s*=\s*"([^"]+)"`)
)

func androidSDKDependency(root string) (sdkDependency, error) {
	files, err := parse.Walk(root, parse.WalkOptions{Include: []string{"build.gradle", "build.gradle.kts", "*.versions.toml"}})
	if err != nil {
		return sdkDependency{}, fmt.Errorf("listing build files: %w", err)
	}
	var best sdkDependency
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return sdkDependency{}, fmt.Errorf("reading %s: %w", rel, err)
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if !strings.Contains(strings.ToLower(line), "appstorys-android-sdk") || commentedOut(line) {
				continue
			}
			dep := sdkDependency{Found: true, File: rel, Line: i + 1}
			if m := androidCoordRe.FindStringSubmatch(line); m != nil {
				dep.Version = m[1]
			} else if m := tomlVersionRe.FindStringSubmatch(line); m != nil {
				dep.Version = m[1]
			} else if m := tomlVersionRefRe.FindStringSubmatch(line); m != nil {
				dep.Version = tomlVersion(lines, m[1])
			}
			if dep.Version != "" {
				return dep, nil
			}
			if !best.Found {
				best = dep
			}
		}
	}
	return best, nil
}

// commentedOut reports whether the whole line is a comment.
func commentedOut(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*")
}

// tomlVersion finds `name = "x"` in a version catalog's [versions] table.
func tomlVersion(lines []string, name string) string {
	re := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(name) + `\s*=\s*"([^"]+)"`)
	inVersions := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			inVersions = t == "[versions]"
			continue
		}
		if inVersions {
			if m := re.FindStringSubmatch(line); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

const flutterPackage = "appstorys_sdk_3_0"

func flutterSDKDependency(root string) (sdkDependency, error) {
	// pubspec.lock: "  appstorys_sdk_3_0:" then indented keys incl. version.
	if data, err := os.ReadFile(filepath.Join(root, "pubspec.lock")); err == nil {
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if strings.TrimRight(line, " \r") != "  "+flutterPackage+":" {
				continue
			}
			for j := i + 1; j < len(lines) && strings.HasPrefix(lines[j], "    "); j++ {
				if v, ok := strings.CutPrefix(strings.TrimSpace(lines[j]), "version:"); ok {
					return sdkDependency{Found: true, Version: unquote(v), File: "pubspec.lock", Line: j + 1}, nil
				}
			}
		}
	}

	data, err := os.ReadFile(filepath.Join(root, "pubspec.yaml"))
	if os.IsNotExist(err) {
		return sdkDependency{}, nil
	}
	if err != nil {
		return sdkDependency{}, fmt.Errorf("reading pubspec.yaml: %w", err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(t, flutterPackage+":"); ok && line != t {
			dep := sdkDependency{Found: true, File: "pubspec.yaml", Line: i + 1}
			if v = unquote(stripComment(v)); !strings.HasPrefix(v, "{") { // {git: {url: ...}}
				dep.Version = v
			}
			return dep, nil
		}
	}
	return sdkDependency{}, nil
}

const reactNativePackage = "@appstorys/appstorys-react-native"

// reactNativeSDKDependency reads the installed package first, hoisted to a
// workspace root or not: it's the version the app builds with whatever the
// package manager. Then package-lock.json, then package.json's range.
func reactNativeSDKDependency(root string) (sdkDependency, error) {
	declared, err := declaredReactNativeSDK(root)
	if err != nil {
		return sdkDependency{}, err
	}
	if declared.Found {
		if v := installedPackageVersion(root, reactNativePackage); v != "" {
			declared.Version = v
			return declared, nil
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "package-lock.json")); err == nil {
		var lock struct {
			Packages map[string]struct {
				Version string `json:"version"`
			} `json:"packages"`
		}
		if json.Unmarshal(data, &lock) == nil {
			if p, ok := lock.Packages["node_modules/"+reactNativePackage]; ok && p.Version != "" {
				return sdkDependency{Found: true, Version: p.Version, File: "package-lock.json", Line: lineOf(data, `"node_modules/`+reactNativePackage+`"`)}, nil
			}
		}
	}
	return declared, nil
}

func declaredReactNativeSDK(root string) (sdkDependency, error) {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if os.IsNotExist(err) {
		return sdkDependency{}, nil
	}
	if err != nil {
		return sdkDependency{}, fmt.Errorf("reading package.json: %w", err)
	}
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return sdkDependency{}, fmt.Errorf("parsing package.json: %w", err)
	}
	v, ok := pkg.Dependencies[reactNativePackage]
	if !ok {
		v, ok = pkg.DevDependencies[reactNativePackage]
	}
	if !ok {
		return sdkDependency{}, nil
	}
	dep := sdkDependency{Found: true, File: "package.json", Line: lineOf(data, `"`+reactNativePackage+`"`)}
	if regexp.MustCompile(`^[\^~>=v ]*[0-9]`).MatchString(v) {
		dep.Version = v
	}
	return dep, nil
}

const iosPackage = "Appstorys_iOS"

// iosVersionRe matches the first quoted string on a Package.swift line
// that starts with a digit — the version requirement in
// `.package(url: "...", from: "5.0.3")`.
var exactRe = regexp.MustCompile(`\bexact\b`)

var iosVersionRe = regexp.MustCompile(`"([0-9][^"]*)"`)

// iosSDKDependency reads Swift Package Manager's files, and the Xcode project
// files that replace them when the package is added through Xcode. A lock
// file's resolved version is preferred over a declared requirement.
func iosSDKDependency(root string) (sdkDependency, error) {
	if data, err := os.ReadFile(filepath.Join(root, "Package.resolved")); err == nil {
		if dep, ok := iosPinDependency(data, "Package.resolved"); ok {
			return dep, nil
		}
	}

	if project.TuistManifest(root) != "" {
		return tuistSDKDependency(root), nil
	}
	if project.XcodeGenManifest(root) != "" {
		if dep, ok := project.ReadXcodeGenDependency(root, appStorysPackageURL); ok {
			return sdkDependency{Found: true, Version: dep.Version, File: project.XcodeGenSpec, Line: dep.Line, Minimum: !dep.Exact}, nil
		}
		// One it includes can be in the generated project.
	}

	// Added through Xcode (File > Add Packages): the package reference lives in
	// project.pbxproj and the resolved version in the project's workspace, so a
	// project wired up this way has no Package.swift at the root to find.
	pkgs, err := project.SwiftPackages(root)
	if err != nil {
		return sdkDependency{}, fmt.Errorf("reading Xcode package references: %w", err)
	}
	for _, p := range pkgs {
		if !strings.Contains(strings.ToLower(p.URL+" "+p.Name), strings.ToLower(iosPackage)) {
			continue
		}
		return sdkDependency{Found: true, Version: p.Version, File: p.File, Line: p.Line, Minimum: path.Base(p.File) != "Package.resolved"}, nil
	}

	data, err := os.ReadFile(filepath.Join(root, "Package.swift"))
	if os.IsNotExist(err) {
		return sdkDependency{}, nil
	}
	if err != nil {
		return sdkDependency{}, fmt.Errorf("reading Package.swift: %w", err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(strings.ToLower(line), strings.ToLower(iosPackage)) || commentedOut(line) {
			continue
		}
		dep := sdkDependency{Found: true, File: "Package.swift", Line: i + 1}
		if m := iosVersionRe.FindStringSubmatch(line); m != nil {
			dep.Version, dep.Minimum = m[1], !exactRe.MatchString(line)
		}
		return dep, nil
	}
	return sdkDependency{}, nil
}

// tuistPackage is where a Tuist project declares its Swift packages.
const tuistPackage = "Tuist/Package.swift"

var tuistSDKRe = regexp.MustCompile(`(?i)url:\s*"[^"]*` + iosPackage + `[^"]*"([^"]*(?:"[^"]*")?)`)

// tuistSDKDependency reads the packages a Tuist project declares: in its
// Package.swift, or in the manifests themselves.
func tuistSDKDependency(root string) sdkDependency {
	const lock = "Tuist/Package.resolved"
	if data, err := os.ReadFile(filepath.Join(root, lock)); err == nil {
		if dep, ok := iosPinDependency(data, lock); ok {
			return dep
		}
	}
	for _, rel := range append([]string{tuistPackage, "Package.swift"}, project.TuistFiles(root)...) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		at := tuistSDKRe.FindSubmatchIndex(data)
		if at == nil {
			continue
		}
		dep := sdkDependency{Found: true, File: rel, Line: strings.Count(string(data[:at[0]]), "\n") + 1}
		if m := iosVersionRe.FindSubmatch(data[at[2]:at[3]]); m != nil {
			dep.Version, dep.Minimum = string(m[1]), !exactRe.Match(data[at[2]:at[3]])
		}
		return dep
	}
	return sdkDependency{}
}

// tuistLinksSDK reports whether a manifest names the SDK's product, which a
// target needs to import it.
func tuistLinksSDK(root string) bool {
	return slices.ContainsFunc(project.TuistFiles(root), func(rel string) bool {
		if strings.HasSuffix(rel, "Package.swift") {
			return false
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil && strings.Contains(string(data), `"`+appStorysProductName+`"`)
	})
}

// tuistSteps says how the SDK gets into a Tuist app.
func tuistSteps(version string) string {
	return fmt.Sprintf("add `.package(url: \"%s\", from: \"%s\")` to %s and `.external(name: \"%s\")` to the app target's dependencies in its manifest, then run `tuist install` and `tuist generate`", appStorysPackageURL, version, tuistPackage, appStorysProductName)
}

// iosPinDependency returns the dependency a Package.resolved pins for the
// AppStorys SDK, if it pins one at a version.
func iosPinDependency(data []byte, file string) (sdkDependency, bool) {
	for _, p := range project.ReadPackageResolved(data) {
		if !strings.EqualFold(p.Identity, iosPackage) &&
			!strings.Contains(strings.ToLower(p.Location), strings.ToLower(iosPackage)) {
			continue
		}
		if p.Version == "" {
			continue
		}
		return sdkDependency{Found: true, Version: p.Version, File: file, Line: p.Line}, true
	}
	return sdkDependency{}, false
}

func lineOf(data []byte, needle string) int {
	i := strings.Index(string(data), needle)
	if i < 0 {
		return 0
	}
	return strings.Count(string(data[:i]), "\n") + 1
}

func stripComment(s string) string {
	if i := strings.Index(s, " #"); i >= 0 {
		s = s[:i]
	}
	return s
}

func unquote(s string) string {
	return strings.Trim(strings.TrimSpace(s), `"'`)
}

// normalizeVersion drops range operators and a leading v so "^5.0.2",
// "~5.0.2", ">=5.0.2" and "5.0.2" compare equal.
func normalizeVersion(v string) string {
	return strings.TrimLeft(strings.TrimSpace(v), "^~>=v ")
}
