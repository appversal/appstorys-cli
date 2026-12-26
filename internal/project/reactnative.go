package project

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/parse"
)

type reactNativeAdapter struct{}

// NewReactNativeAdapter returns the React Native platform adapter.
func NewReactNativeAdapter() Adapter { return reactNativeAdapter{} }

func (reactNativeAdapter) Platform() Platform { return ReactNative }

type packageJSON struct {
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

func readPackageJSON(dir string) (doc packageJSON, err error) {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return doc, err
	}
	return doc, json.Unmarshal(data, &doc)
}

func (reactNativeAdapter) Detect(root string) (bool, ProjectInfo, error) {
	const rel = "package.json"
	if !fileExists(root, rel) {
		return false, ProjectInfo{}, nil
	}
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return false, ProjectInfo{}, err
	}
	var doc packageJSON
	if err := json.Unmarshal(data, &doc); err != nil {
		return false, ProjectInfo{}, nil
	}
	_, inDeps := doc.Dependencies["react-native"]
	_, inDevDeps := doc.DevDependencies["react-native"]
	if !inDeps && !inDevDeps {
		return false, ProjectInfo{}, nil
	}
	return true, ProjectInfo{
		Platform:    ReactNative,
		Root:        root,
		MarkerFiles: []string{rel},
	}, nil
}

// Files lists the app's own source. Tests, mocks and stories aren't part of the
// app, .web files never run on a phone, and .d.ts files hold no code.
func (reactNativeAdapter) Files(root string) ([]string, error) {
	files, err := parse.Walk(root, parse.WalkOptions{
		Include: []string{"*.ts", "*.tsx", "*.js", "*.jsx", "*.mjs", "*.cjs"},
		KeepDir: sourceFolder,
	})
	if err != nil {
		return nil, err
	}
	kept := files[:0]
	for _, f := range files {
		if IsReactNativeAppFile(f) {
			kept = append(kept, f)
		}
	}
	return kept, nil
}

// sourceFolder reports whether dir, named like build output, is part of the
// app's source: a feature called "build" in src/, not a package's build/ or
// anything under the native projects.
func sourceFolder(dir string) bool {
	parents := strings.Split(path.Dir(dir), "/")
	if path.Base(dir) != "build" && path.Base(dir) != "generated" || parents[0] == "android" || parents[0] == "ios" {
		return false
	}
	return slices.Contains(parents, "src") || slices.Contains(parents, "app")
}

// IsReactNativeAppFile reports whether the source file rel, relative to the
// app's root, is code the app can run on a phone. A folder called just "test" or
// "tests" is the project's own suite at the root; deeper, it can be a feature.
func IsReactNativeAppFile(rel string) bool {
	return !rnNotAppCode.MatchString("/"+rel) && !rnRootTests.MatchString(rel)
}

var rnRootTests = regexp.MustCompile(`^tests?/`)

var rnNotAppCode = regexp.MustCompile(`/(__[\w-]*tests?__|__mocks__|__integrations__|__fixtures__|__snapshots__|__typechecks__|e2e|\.storybook|\.rnstorybook|\.expo|\.yarn)/|\.(test|tests|spec|stories|story|mock|mocks|web|d|e2e)\.(tsx?|jsx?|[mc]js)$`)

func (reactNativeAdapter) Language(file string) *sitter.Language { return nil }
func (reactNativeAdapter) CallQueries() []Query                  { return nil }
func (reactNativeAdapter) InitDetector() Detector                { return nil }
func (reactNativeAdapter) ScreenDetectors() []Detector           { return nil }
func (reactNativeAdapter) EventDetectors() []Detector            { return nil }
func (reactNativeAdapter) Formatter() Formatter                  { return nil }
