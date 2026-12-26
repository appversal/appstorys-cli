package project

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/appversal/appstorys-cli/internal/parse"
)

// XcodeGenSpec is the file XcodeGen generates an Xcode project from.
const XcodeGenSpec = "project.yml"

// XcodeGenManifest is XcodeGenSpec when root's project is generated from one, or
// "". What is written to that project is lost when it is generated again.
func XcodeGenManifest(root string) string {
	if spec := readXcodeGen(root); spec != nil {
		return XcodeGenSpec
	}
	return ""
}

// IsGenerated reports whether Tuist or XcodeGen writes root's Xcode project, so
// that nothing else should.
func IsGenerated(root string) bool { return TuistManifest(root) != "" || XcodeGenManifest(root) != "" }

// readXcodeGen returns the top-level mapping of root's spec, nil without one.
func readXcodeGen(root string) *yaml.Node {
	data, err := os.ReadFile(filepath.Join(root, XcodeGenSpec))
	if err != nil {
		return nil
	}
	return xcodeGenSpec(data)
}

func xcodeGenSpec(data []byte) *yaml.Node {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) != 1 {
		return nil
	}
	top := doc.Content[0]
	targets := yamlValue(top, "targets")
	if yamlValue(top, "name") == nil || (targets == nil || targets.Kind != yaml.MappingNode) && yamlValue(top, "include") == nil {
		return nil
	}
	return top
}

// yamlPair returns the key and value nodes of a mapping's entry, nil without it.
func yamlPair(m *yaml.Node, key string) (k, v *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func yamlValue(m *yaml.Node, key string) *yaml.Node {
	_, v := yamlPair(m, key)
	return v
}

func yamlText(m *yaml.Node, key string) string {
	if v := yamlValue(m, key); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

// xcodeGenTarget is a target as far as the spec itself says: one that takes its
// type from a template or a variable has none.
type xcodeGenTarget struct {
	key, node *yaml.Node
	kind      string
	platforms []string
	sources   []xcodeGenSource
}

type xcodeGenSource struct {
	path     string
	excludes []string
}

func xcodeGenTargets(top *yaml.Node) []xcodeGenTarget {
	targets := yamlValue(top, "targets")
	if targets == nil || targets.Kind != yaml.MappingNode {
		return nil
	}
	var out []xcodeGenTarget
	for i := 0; i+1 < len(targets.Content); i += 2 {
		t := xcodeGenTarget{key: targets.Content[i], node: targets.Content[i+1], kind: yamlText(targets.Content[i+1], "type")}
		t.platforms = yamlStrings(yamlValue(t.node, "platform"))
		sources := yamlValue(t.node, "sources")
		if sources != nil && sources.Kind != yaml.SequenceNode {
			sources = &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{sources}}
		}
		if sources != nil {
			for _, s := range sources.Content {
				src := xcodeGenSource{path: s.Value}
				if s.Kind == yaml.MappingNode {
					src = xcodeGenSource{yamlText(s, "path"), yamlStrings(yamlValue(s, "excludes"))}
				}
				if src.path != "" && !strings.Contains(src.path, "${") {
					src.path = path.Clean(src.path)
					t.sources = append(t.sources, src)
				}
			}
		}
		out = append(out, t)
	}
	return out
}

func yamlStrings(n *yaml.Node) []string {
	switch {
	case n == nil:
		return nil
	case n.Kind == yaml.ScalarNode:
		return []string{n.Value}
	}
	var out []string
	for _, c := range n.Content {
		out = append(out, c.Value)
	}
	return out
}

func (t xcodeGenTarget) onIOS() bool {
	return slices.ContainsFunc(t.platforms, func(p string) bool { return strings.EqualFold(p, "iOS") || p == "auto" })
}

func (t xcodeGenTarget) app() bool {
	return t.kind == "application" || strings.HasPrefix(t.kind, "application.")
}

// addXcodeGenTargets adds what the targets of root's spec compile. A target the
// spec doesn't say the type of isn't read, and its files stay.
func (m *TargetMembership) addXcodeGenTargets(root string) {
	files, err := parse.Walk(root, parse.WalkOptions{Include: []string{"*.swift"}})
	if err != nil {
		return
	}
	for _, t := range xcodeGenTargets(readXcodeGen(root)) {
		if t.kind == "" || strings.Contains(t.kind, "${") {
			continue
		}
		inFiles, inDirs := m.OtherFiles, m.OtherDirs
		if t.app() {
			inFiles, inDirs = m.AppFiles, m.AppDirs
		}
		for _, s := range t.sources {
			module := strings.HasPrefix(t.kind, "framework") || strings.HasPrefix(t.kind, "library")
			if strings.HasSuffix(s.path, ".swift") {
				inFiles[s.path] = true
				m.ModuleFiles[s.path] = m.ModuleFiles[s.path] || module
				continue
			}
			inDirs[s.path] = true
			m.ModuleDirs[s.path] = m.ModuleDirs[s.path] || module
			for _, f := range files {
				if rel, ok := strings.CutPrefix(f, s.path+"/"); ok && t.app() && parse.Covers(s.excludes, rel) {
					m.AppExcluded[f] = true
				}
			}
		}
	}
	for f := range m.AppFiles {
		delete(m.OtherFiles, f)
		delete(m.AppExcluded, f)
	}
	m.Resolved = len(m.AppFiles) > 0 || len(m.AppDirs) > 0
}

// XcodeGenPackage is a remote Swift package for a spec.
type XcodeGenPackage struct{ Name, URL, Version, Product string }

// Insertion is text to insert at a byte offset.
type Insertion struct {
	At   int
	Text string
}

// XcodeGenDependency is what a spec says of a package: where it declares it, at
// which version, and whether every iOS application target depends on it.
type XcodeGenDependency struct {
	Key, Version string
	Line         int
	Linked       bool
	Exact        bool // Version is the one it pins, not a minimum
}

// ReadXcodeGenDependency finds the package at url in root's spec. ok is false
// when the spec itself doesn't declare it.
func ReadXcodeGenDependency(root, url string) (dep XcodeGenDependency, ok bool) {
	top := readXcodeGen(root)
	key, node := xcodeGenPackageNode(top, url)
	if key == nil {
		return dep, false
	}
	dep = XcodeGenDependency{Key: key.Value, Line: key.Line}
	for _, k := range []string{"from", "exactVersion", "minorVersion", "majorVersion", "version", "minVersion"} {
		if v := yamlText(node, k); v != "" {
			dep.Version, dep.Exact = v, k == "exactVersion" || k == "version"
			break
		}
	}
	apps := 0
	linked := 0
	for _, t := range xcodeGenTargets(top) {
		if t.app() && t.onIOS() {
			apps++
			if t.dependsOn(dep.Key) {
				linked++
			}
		}
	}
	dep.Linked = apps > 0 && linked == apps
	return dep, true
}

func (t xcodeGenTarget) dependsOn(pkg string) bool {
	deps := yamlValue(t.node, "dependencies")
	return deps != nil && slices.ContainsFunc(deps.Content, func(d *yaml.Node) bool { return yamlText(d, "package") == pkg })
}

func xcodeGenPackageNode(top *yaml.Node, url string) (key, value *yaml.Node) {
	plain := func(s string) string {
		return strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git"))
	}
	packages := yamlValue(top, "packages")
	if packages == nil {
		return nil, nil
	}
	for i := 0; i+1 < len(packages.Content); i += 2 {
		if u := yamlText(packages.Content[i+1], "url"); u != "" && plain(u) == plain(url) {
			return packages.Content[i], packages.Content[i+1]
		}
	}
	return nil, nil
}

// PlanXcodeGenPackage returns the lines that add pkg to a spec and to its one iOS
// application target, in order, none when they are there. Where that can't be
// done for sure it returns why, and no lines: a spec made of several files or
// templates, or one that isn't written a key to a line. The result is read back
// and has to be the spec with just those entries.
func PlanXcodeGenPackage(data []byte, pkg XcodeGenPackage) (inserts []Insertion, why string) {
	top := xcodeGenSpec(data)
	switch {
	case top == nil:
		return nil, "it could not be read"
	case yamlValue(top, "include") != nil:
		return nil, "it uses include, so the app's target can be in another file"
	case hasAnchors(top):
		return nil, "it uses YAML anchors"
	case bytes.Contains(data, []byte("\r\n")):
		return nil, "it has Windows line endings"
	}
	var apps []xcodeGenTarget
	for _, t := range xcodeGenTargets(top) {
		if yamlValue(t.node, "templates") != nil && (t.app() || t.kind == "") {
			return nil, "its target " + t.key.Value + " uses a template"
		}
		if t.app() && t.onIOS() {
			apps = append(apps, t)
		}
	}
	if len(apps) == 0 {
		return nil, "it has no iOS application target the CLI can read"
	}
	if len(apps) > 1 {
		return nil, fmt.Sprintf("it has %d iOS application targets", len(apps))
	}
	app := apps[0]

	lines := lineStarts(data)
	after := func(n *yaml.Node) int { return lines[min(n.Line, len(lines)-1)] } // the line below n's
	indent := func(n *yaml.Node) string { return strings.Repeat(" ", n.Column-1) }
	targetsKey, targets := yamlPair(top, "targets")
	unit := strings.Repeat(" ", max(app.key.Column-targetsKey.Column, 1))

	var want any
	if yaml.Unmarshal(data, &want) != nil {
		return nil, "it could not be read"
	}
	spec, _ := want.(map[string]any)

	key, _ := xcodeGenPackageNode(top, pkg.URL)
	name := pkg.Name
	if key != nil {
		name = key.Value
	} else {
		in := Insertion{}
		pad := unit
		packagesKey, packages := yamlPair(top, "packages")
		switch {
		case packagesKey == nil:
			// Above the targets, and the comment that goes with them.
			line := targetsKey.Line - 1
			for line > 0 && strings.HasPrefix(string(data[lines[line-1]:]), "#") {
				line--
			}
			in = Insertion{lines[line], "packages:\n"}
		case !blockStyle(packages, yaml.MappingNode, packagesKey):
			return nil, "its packages are written on one line"
		case yamlValue(packages, pkg.Name) != nil:
			return nil, "it has another package called " + pkg.Name
		default:
			in, pad = Insertion{At: after(packagesKey)}, indent(packages.Content[0])
		}
		in.Text += fmt.Sprintf("%[1]s%[2]s:\n%[1]s%[3]surl: %[4]s\n%[1]s%[3]sfrom: %[5]q\n", pad, pkg.Name, unit, pkg.URL, pkg.Version)
		inserts = append(inserts, in)
		all, _ := spec["packages"].(map[string]any)
		if all == nil {
			all = map[string]any{}
			spec["packages"] = all
		}
		all[pkg.Name] = map[string]any{"url": pkg.URL, "from": pkg.Version}
	}

	if !app.dependsOn(name) {
		if targets.Style&yaml.FlowStyle != 0 || app.node.Style&yaml.FlowStyle != 0 {
			return nil, "its target " + app.key.Value + " is written on one line"
		}
		depsKey, deps := yamlPair(app.node, "dependencies")
		in, pad := Insertion{}, ""
		switch {
		case depsKey == nil:
			typeKey, _ := yamlPair(app.node, "type")
			in = Insertion{after(typeKey), indent(typeKey) + "dependencies:\n"}
			pad = indent(typeKey) + unit
		case !blockStyle(deps, yaml.SequenceNode, depsKey):
			return nil, "the dependencies of its target " + app.key.Value + " are written on one line"
		default:
			in, pad = Insertion{At: after(depsKey)}, indent(deps)
		}
		in.Text += fmt.Sprintf("%[1]s- package: %[2]s\n%[1]s  product: %[3]s\n", pad, name, pkg.Product)
		inserts = append(inserts, in)
		target, _ := spec["targets"].(map[string]any)[app.key.Value].(map[string]any)
		old, _ := target["dependencies"].([]any)
		target["dependencies"] = append([]any{map[string]any{"package": name, "product": pkg.Product}}, old...)
	}
	slices.SortFunc(inserts, func(a, b Insertion) int { return a.At - b.At })

	out := string(data)
	for i := len(inserts) - 1; i >= 0; i-- {
		out = out[:inserts[i].At] + inserts[i].Text + out[inserts[i].At:]
	}
	var got any
	if yaml.Unmarshal([]byte(out), &got) != nil || !reflect.DeepEqual(got, want) {
		return nil, "its layout is one the CLI can't add lines to"
	}
	return inserts, ""
}

// blockStyle reports whether a key's value is a collection with entries, each on
// lines of its own.
func blockStyle(v *yaml.Node, kind yaml.Kind, key *yaml.Node) bool {
	return v.Kind == kind && v.Style&yaml.FlowStyle == 0 && len(v.Content) > 0 && v.Content[0].Line > key.Line
}

func hasAnchors(n *yaml.Node) bool {
	return n.Anchor != "" || n.Kind == yaml.AliasNode || slices.ContainsFunc(n.Content, hasAnchors)
}

var lineStart = regexp.MustCompile(`(?m)^`)

// lineStarts are the offsets of data's lines, and its end.
func lineStarts(data []byte) []int {
	var out []int
	for _, m := range lineStart.FindAllIndex(data, -1) {
		out = append(out, m[0])
	}
	if out[len(out)-1] != len(data) {
		out = append(out, len(data))
	}
	return out
}
