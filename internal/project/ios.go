package project

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/parse"
)

type iosAdapter struct{}

// NewIOSAdapter returns the iOS platform adapter.
func NewIOSAdapter() Adapter { return iosAdapter{} }

func (iosAdapter) Platform() Platform { return IOS }

func (iosAdapter) Detect(root string) (bool, ProjectInfo, error) {
	if fileExists(root, "Package.swift") {
		return true, ProjectInfo{
			Platform:    IOS,
			Root:        root,
			MarkerFiles: []string{"Package.swift"},
		}, nil
	}
	if manifest := TuistManifest(root); manifest != "" {
		return true, ProjectInfo{Platform: IOS, Root: root, MarkerFiles: []string{manifest}}, nil
	}
	matches, err := globOneLevelDown(root, "project.pbxproj")
	if err != nil {
		return false, ProjectInfo{}, err
	}
	// globOneLevelDown looks inside every immediate subdirectory; only
	// keep matches that came from a *.xcodeproj directory.
	var pbxproj []string
	for _, m := range matches {
		dir := m[:len(m)-len("/project.pbxproj")]
		if hasSuffixDotXcodeproj(dir) {
			pbxproj = append(pbxproj, m)
		}
	}
	if len(pbxproj) == 0 {
		if manifest := XcodeGenManifest(root); manifest != "" {
			return true, ProjectInfo{Platform: IOS, Root: root, MarkerFiles: []string{manifest}}, nil
		}
		return false, ProjectInfo{}, nil
	}
	return true, ProjectInfo{
		Platform:    IOS,
		Root:        root,
		MarkerFiles: pbxproj,
	}, nil
}

func hasSuffixDotXcodeproj(dir string) bool {
	const suffix = ".xcodeproj"
	return len(dir) > len(suffix) && dir[len(dir)-len(suffix):] == suffix
}

func (iosAdapter) Files(root string) ([]string, error) {
	files, err := swiftFiles(root)
	if err != nil {
		return nil, err
	}
	return keepAppTargetFiles(root, files), nil
}

// swiftFiles are root's Swift files, without what only describes the project to
// Tuist.
func swiftFiles(root string) ([]string, error) {
	files, err := parse.Walk(root, parse.WalkOptions{Include: []string{"*.swift"}})
	if err != nil || TuistManifest(root) == "" {
		return files, err
	}
	return slices.DeleteFunc(files, func(f string) bool { return isTuistFile(root, f) }), nil
}

// keepAppTargetFiles drops the files that belong only to a non-application
// Xcode target: an app extension, a framework, a test bundle. Those are not
// the app's code — an extension cannot import the SDK, so a tracking or
// overlay call suggested there does not compile — and the CLI is blind to
// targets when it walks the tree.
//
// A project it cannot resolve, and a file no target lists, are kept: the
// filter only ever drops what a project says belongs somewhere else.
func keepAppTargetFiles(root string, files []string) []string {
	membership := readTargetMembership(root)
	if !membership.Resolved {
		return files
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		if membership.Keeps(f) {
			kept = append(kept, f)
		}
	}
	return kept
}

// IOSModuleFiles are the Swift files under root of the app's own frameworks and
// local packages, which Files leaves out: its helpers can be there.
func IOSModuleFiles(root string) ([]string, error) {
	membership := readTargetMembership(root)
	if !membership.Resolved {
		return nil, nil
	}
	files, err := swiftFiles(root)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, func(f string) bool { return !membership.Module(f) }), nil
}

var outsidePath = regexp.MustCompile(`(?:relativePath|path) = "?((?:\.\./)+[^";]+)"?;`)

// IOSOutsidePackages are the Swift files, relative to root, of the local packages
// the app's Xcode projects use from next to root (../Modules), tests left out.
func IOSOutsidePackages(root string) []string {
	pbxproj, err := XcodeprojRels(root)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, rel := range pbxproj {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		for _, m := range outsidePath.FindAllSubmatch(data, -1) {
			dir := path.Join(path.Dir(path.Dir(rel)), string(m[1]))
			if seen[dir] || !strings.HasPrefix(dir, "../") {
				continue
			}
			seen[dir] = true
			at := filepath.Join(root, filepath.FromSlash(dir))
			if _, err := os.Stat(filepath.Join(at, "Package.swift")); err != nil {
				continue
			}
			files, err := parse.Walk(at, parse.WalkOptions{Include: []string{"*.swift"}})
			if err != nil {
				continue
			}
			for _, f := range files {
				if !strings.HasPrefix(f, "Tests/") {
					out = append(out, dir+"/"+f)
				}
			}
		}
	}
	return out
}

// readTargetMembership resolves the project's Xcode targets, if it has any.
func readTargetMembership(root string) TargetMembership {
	pbxproj, err := XcodeprojRels(root)
	if err != nil {
		return TargetMembership{}
	}
	m := ReadTargetMembership(root, pbxproj)
	if !m.Resolved && TuistManifest(root) != "" {
		m.addTuistTargets(root)
	}
	if !m.Resolved && XcodeGenManifest(root) != "" {
		m.addXcodeGenTargets(root)
	}
	return m
}

// SkippedNonAppSwiftFiles counts the Swift files under root that belong only
// to a non-application Xcode target, so a command can say out loud what it did
// not check instead of leaving the developer to wonder.
func SkippedNonAppSwiftFiles(root string) int {
	membership := readTargetMembership(root)
	if !membership.Resolved {
		return 0
	}
	files, err := swiftFiles(root)
	if err != nil {
		return 0
	}
	n := 0
	for _, f := range files {
		if !membership.Keeps(f) {
			n++
		}
	}
	return n
}

func (iosAdapter) Language(file string) *sitter.Language { return nil }
func (iosAdapter) CallQueries() []Query                  { return nil }
func (iosAdapter) InitDetector() Detector                { return nil }
func (iosAdapter) ScreenDetectors() []Detector           { return nil }
func (iosAdapter) EventDetectors() []Detector            { return nil }
func (iosAdapter) Formatter() Formatter                  { return nil }
