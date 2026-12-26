package project

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/lang/swift/grammar"
	"github.com/appversal/appstorys-cli/internal/parse"
)

// TuistManifest is the manifest at root of a project Tuist generates the Xcode
// project of, or "". That Xcode project is usually not in the repository, and
// what is written to it is lost when it is generated again.
func TuistManifest(root string) string {
	for _, name := range []string{"Workspace.swift", "Project.swift"} {
		if isTuistManifest(filepath.Join(root, name)) {
			return name
		}
	}
	return ""
}

func isTuistManifest(file string) bool {
	data, err := os.ReadFile(file)
	return err == nil && strings.Contains(string(data), "import ProjectDescription")
}

// TuistFiles are the manifests and their helpers under root: Swift files that
// aren't the app's code.
func TuistFiles(root string) []string {
	files, err := parse.Walk(root, parse.WalkOptions{Include: []string{"*.swift"}})
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(files, func(f string) bool { return !isTuistFile(root, f) })
}

func isTuistFile(root, rel string) bool {
	if strings.HasPrefix(rel, "Tuist/") || strings.Contains(rel, "/Tuist/") {
		return true
	}
	switch path.Base(rel) {
	case "Project.swift", "Workspace.swift", "Tuist.swift", "Config.swift":
		return isTuistManifest(filepath.Join(root, filepath.FromSlash(rel)))
	}
	return false
}

// addTuistTargets adds the folders the targets of root's manifests compile. A
// target whose product or sources are computed isn't read, and its files stay.
func (m *TargetMembership) addTuistTargets(root string) {
	for _, rel := range TuistFiles(root) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		p := sitter.NewParser()
		if p.SetLanguage(sitter.NewLanguage(grammar.Language())) != nil {
			p.Close()
			return
		}
		tree := p.Parse(data, nil)
		m.addTargetsIn(tree.RootNode(), data, path.Dir(rel))
		tree.Close()
		p.Close()
	}
	m.Resolved = len(m.AppFiles) > 0 || len(m.AppDirs) > 0
}

func (m *TargetMembership) addTargetsIn(n *sitter.Node, src []byte, dir string) {
	if n.Kind() == "value_arguments" {
		product, sources := argument(n, src, "product"), argument(n, src, "sources")
		if product != nil && sources != nil {
			kind := strings.TrimPrefix(product.Utf8Text(src), ".")
			for _, glob := range literals(sources, src) {
				m.addTuistSource(path.Join(dir, glob), kind)
			}
		}
	}
	for i := range n.ChildCount() {
		m.addTargetsIn(n.Child(i), src, dir)
	}
}

func (m *TargetMembership) addTuistSource(glob, product string) {
	files, dirs := m.OtherFiles, m.OtherDirs
	switch product {
	case "app", "appClip":
		files, dirs = m.AppFiles, m.AppDirs
	case "framework", "staticFramework", "dynamicLibrary", "staticLibrary":
		m.ModuleFiles[glob], m.ModuleDirs[globDir(glob)] = true, true
	case "appExtension", "extensionKitExtension", "unitTests", "uiTests", "messagesExtension", "stickerPackExtension",
		"watch2App", "watch2Extension", "tvTopShelfExtension", "bundle", "commandLineTool", "macro", "xpc", "systemExtension":
	default:
		return // computed
	}
	if !strings.ContainsAny(glob, "*?{[") {
		if strings.HasSuffix(glob, ".swift") {
			files[glob] = true
		} else {
			dirs[glob] = true
		}
	} else if dir := globDir(glob); dir != "." {
		dirs[dir] = true
	}
}

// globDir is the folder everything glob matches is in.
func globDir(glob string) string {
	if i := strings.IndexAny(glob, "*?{["); i >= 0 {
		return path.Dir(glob[:i] + "x")
	}
	return glob
}

// argument is the value of args' argument called name.
func argument(args *sitter.Node, src []byte, name string) *sitter.Node {
	for i := range args.NamedChildCount() {
		a := args.NamedChild(i)
		if label := a.ChildByFieldName("name"); label != nil && label.Utf8Text(src) == name {
			return a.ChildByFieldName("value")
		}
	}
	return nil
}

// literals are the string literals in n, those a glob excludes left out.
func literals(n *sitter.Node, src []byte) []string {
	if n.Kind() == "line_string_literal" {
		return []string{strings.Trim(n.Utf8Text(src), `"`)}
	}
	if label := n.ChildByFieldName("name"); n.Kind() == "value_argument" && label != nil && label.Utf8Text(src) == "excluding" {
		return nil
	}
	var out []string
	for i := range n.NamedChildCount() {
		out = append(out, literals(n.NamedChild(i), src)...)
	}
	return out
}
