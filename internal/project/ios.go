package project

import (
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
	files, err := parse.Walk(root, parse.WalkOptions{
		Include: []string{"*.swift"},
	})
	if err != nil {
		return nil, err
	}
	return keepAppTargetFiles(root, files), nil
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

// readTargetMembership resolves the project's Xcode targets, if it has any.
func readTargetMembership(root string) TargetMembership {
	matches, err := globOneLevelDown(root, "project.pbxproj")
	if err != nil {
		return TargetMembership{}
	}
	// globOneLevelDown looks inside every immediate subdirectory; only keep
	// the matches that came from a *.xcodeproj directory.
	var pbxproj []string
	for _, m := range matches {
		dir := m[:len(m)-len("/project.pbxproj")]
		if hasSuffixDotXcodeproj(dir) {
			pbxproj = append(pbxproj, m)
		}
	}
	if len(pbxproj) == 0 {
		return TargetMembership{}
	}
	return ReadTargetMembership(root, pbxproj)
}

// SkippedNonAppSwiftFiles counts the Swift files under root that belong only
// to a non-application Xcode target, so a command can say out loud what it did
// not check instead of leaving the developer to wonder.
func SkippedNonAppSwiftFiles(root string) int {
	membership := readTargetMembership(root)
	if !membership.Resolved {
		return 0
	}
	files, err := parse.Walk(root, parse.WalkOptions{
		Include: []string{"*.swift"},
	})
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
