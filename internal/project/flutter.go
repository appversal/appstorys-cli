package project

import (
	"os"
	"path/filepath"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	"gopkg.in/yaml.v3"

	"github.com/appversal/appstorys-cli/internal/parse"
)

type flutterAdapter struct{}

// NewFlutterAdapter returns the Flutter platform adapter.
func NewFlutterAdapter() Adapter { return flutterAdapter{} }

func (flutterAdapter) Platform() Platform { return Flutter }

type pubspecFile struct {
	Environment map[string]any `yaml:"environment"`
	Flutter     any            `yaml:"flutter"`
}

func (flutterAdapter) Detect(root string) (bool, ProjectInfo, error) {
	const rel = "pubspec.yaml"
	if !fileExists(root, rel) {
		return false, ProjectInfo{}, nil
	}
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return false, ProjectInfo{}, err
	}
	var doc pubspecFile
	if err := yaml.Unmarshal(data, &doc); err != nil {
		// Not valid YAML: treat as "not a Flutter project" rather than
		// a hard detection error, matching Detect's contract of
		// returning false for a non-match.
		return false, ProjectInfo{}, nil
	}

	isFlutter := doc.Flutter != nil
	if v, ok := doc.Environment["flutter"]; ok && v != nil {
		isFlutter = true
	}
	if !isFlutter {
		return false, ProjectInfo{}, nil
	}
	return true, ProjectInfo{
		Platform:    Flutter,
		Root:        root,
		MarkerFiles: []string{rel},
	}, nil
}

// Files lists the app's Dart files: those under its own lib/, and under the
// lib/ of each local package it depends on by path (packages/app_ui). Code
// that ships lives in a package's lib/, so tests, integration_test/,
// test_driver/, benchmarks, tool/ and build scripts are left out; so is any
// other package in the repo the app doesn't depend on (an example or gallery
// app inside packages/), whose calls and ValueKeys aren't the app's.
func (flutterAdapter) Files(root string) ([]string, error) {
	files, err := parse.Walk(root, parse.WalkOptions{
		Include: []string{"**/lib/**/*.dart"},
	})
	if err != nil {
		return nil, err
	}
	roots := []string{"lib/"}
	for _, dir := range pathDependencies(root) {
		roots = append(roots, strings.TrimSuffix(dir, "/")+"/lib/")
	}
	var out []string
	for _, f := range files {
		for _, r := range roots {
			if strings.HasPrefix(f, r) {
				out = append(out, f)
				break
			}
		}
	}
	return out, nil
}

// pathDependencies returns the root-relative directories of the app's path
// dependencies (dependencies, dev_dependencies and dependency_overrides with
// a `path:`) that are inside the repo.
func pathDependencies(root string) []string {
	data, err := os.ReadFile(filepath.Join(root, "pubspec.yaml"))
	if err != nil {
		return nil
	}
	var doc struct {
		Dependencies    map[string]any `yaml:"dependencies"`
		DevDependencies map[string]any `yaml:"dev_dependencies"`
		Overrides       map[string]any `yaml:"dependency_overrides"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return nil
	}
	var out []string
	for _, deps := range []map[string]any{doc.Dependencies, doc.DevDependencies, doc.Overrides} {
		for _, v := range deps {
			m, ok := v.(map[string]any)
			if !ok {
				continue
			}
			p, ok := m["path"].(string)
			if !ok {
				continue
			}
			rel, err := filepath.Rel(root, filepath.Join(root, p))
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			out = append(out, filepath.ToSlash(rel))
		}
	}
	return out
}

func (flutterAdapter) Language(file string) *sitter.Language { return nil }
func (flutterAdapter) CallQueries() []Query                  { return nil }
func (flutterAdapter) InitDetector() Detector                { return nil }
func (flutterAdapter) ScreenDetectors() []Detector           { return nil }
func (flutterAdapter) EventDetectors() []Detector            { return nil }
func (flutterAdapter) Formatter() Formatter                  { return nil }
