package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/parse"
)

// rnIndex follows references between a React Native app's source files, the
// way Metro and TypeScript would: relative imports with platform suffixes,
// tsconfig path aliases, and packages of the same workspace. Paths are relative
// to the app's root and slash-separated, so a file of a sibling workspace
// package starts with "../".
type rnIndex struct {
	root     string
	platform string // "ios" or "android": which X.<platform>.tsx an import means
	pool     *parse.Pool

	mu         sync.Mutex
	mods       map[string]*ts.Module
	resolved   map[string]string
	aliases    []rnAlias
	baseURL    string
	workspace  map[string]string              // package name → its directory
	navigators map[string]bool                // isNavigator's answers
	unused     map[string]bool                // files the app never loads; see findUnused
	bound      map[uintptr]map[string]rnValue // a loop function's parameters, for the item being read
	unread     []rnUnread                     // see screens
	events     *rnEventReader                 // set when events are read, which follows calls too
}

type rnAlias struct {
	prefix, suffix string
	exact          bool
	targets        []string // root-relative, with the "*" kept
}

func newRNIndex(root string) (*rnIndex, error) {
	pool, err := parse.NewPool(ts.Language(), 0)
	if err != nil {
		return nil, fmt.Errorf("starting parser pool: %w", err)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	x := &rnIndex{root: abs, platform: "ios", pool: pool, mods: map[string]*ts.Module{}, resolved: map[string]string{}, navigators: map[string]bool{}, bound: map[uintptr]map[string]rnValue{}}
	x.workspace = workspacePackages(abs)
	x.readTSConfig(filepath.Join(abs, "tsconfig.json"), 0)
	return x, nil
}

func (x *rnIndex) close() {
	for _, m := range x.mods {
		if m != nil {
			m.Tree.Close()
		}
	}
	x.mods = nil
	x.pool.Close()
}

// module parses rel once. It returns nil when the file can't be read.
func (x *rnIndex) module(rel string) *ts.Module {
	x.mu.Lock()
	m, ok := x.mods[rel]
	x.mu.Unlock()
	if ok {
		return m
	}
	if src, err := os.ReadFile(filepath.Join(x.root, filepath.FromSlash(rel))); err == nil {
		if strings.HasSuffix(rel, ".json") {
			src = append([]byte("module.exports = "), src...)
		}
		if tree, err := x.pool.Parse(context.Background(), src); err == nil {
			m = ts.NewModule(tree, src, rel)
		}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if prev, ok := x.mods[rel]; ok { // parsed meanwhile by another goroutine
		if m != nil && prev != nil {
			m.Tree.Close()
		}
		return prev
	}
	x.mods[rel] = m
	return m
}

// modulesWith loads, in parallel, every file whose text contains one of needles.
func (x *rnIndex) modulesWith(files []string, needles []string) []*ts.Module {
	out := make([]*ts.Module, len(files))
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				data, err := os.ReadFile(filepath.Join(x.root, filepath.FromSlash(files[i])))
				if err == nil && containsAny(string(data), needles) {
					out[i] = x.module(files[i])
				}
			}
		}()
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	kept := out[:0]
	for _, m := range out {
		if m != nil {
			kept = append(kept, m)
		}
	}
	return kept
}

func containsAny(s string, needles []string) bool {
	for _, n := range needles {
		if n != "" && strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// file finds the source file spec means when imported from the file from, or "".
func (x *rnIndex) file(from, spec string) string {
	key := x.platform + "\x00" + spec
	if strings.HasPrefix(spec, ".") {
		key = x.platform + "\x00" + path.Join(path.Dir(from), spec) + "\x00"
	}
	x.mu.Lock()
	if f, ok := x.resolved[key]; ok {
		x.mu.Unlock()
		return f
	}
	x.mu.Unlock()
	f := x.findFile(from, spec)
	x.mu.Lock()
	x.resolved[key] = f
	x.mu.Unlock()
	return f
}

func (x *rnIndex) findFile(from, spec string) string {
	if strings.HasPrefix(spec, ".") {
		if f := path.Join(path.Dir(from), spec); x.events != nil && strings.HasSuffix(f, ".json") && x.isFile(f) {
			return f
		}
		return x.source(path.Join(path.Dir(from), spec))
	}
	for _, a := range x.aliases {
		mid := ""
		if a.exact {
			if spec != a.prefix {
				continue
			}
		} else {
			if !strings.HasPrefix(spec, a.prefix) || !strings.HasSuffix(spec, a.suffix) || len(spec) < len(a.prefix)+len(a.suffix) {
				continue
			}
			mid = spec[len(a.prefix) : len(spec)-len(a.suffix)]
		}
		for _, t := range a.targets {
			if f := x.source(path.Clean(strings.Replace(t, "*", mid, 1))); f != "" {
				return f
			}
		}
	}
	if x.baseURL != "" {
		if f := x.source(path.Join(x.baseURL, spec)); f != "" {
			return f
		}
	}
	name, sub := splitPackage(spec)
	if dir, ok := x.workspace[name]; ok {
		if sub == "" {
			sub = x.packageEntry(dir, false)
		}
		for _, s := range []string{sub, "src/" + sub} {
			if f := x.source(path.Join(dir, s)); f != "" {
				return f
			}
		}
	}
	// Aliases set only in Babel or Metro config: the usual ones are the app's
	// root and its src/. The file has to exist there, so this can't invent one.
	for _, base := range []string{".", "src"} {
		if f := x.source(path.Join(base, spec)); f != "" {
			return f
		}
	}
	if dir := x.nodeModule(name); dir != "" {
		if sub == "" {
			sub = x.packageEntry(dir, true)
		}
		return x.source(path.Join(dir, sub))
	}
	return ""
}

func splitPackage(spec string) (name, sub string) {
	parts := strings.SplitN(spec, "/", 3)
	n := 1
	if strings.HasPrefix(spec, "@") && len(parts) > 1 {
		n = 2
	}
	name = strings.Join(parts[:n], "/")
	return name, strings.TrimPrefix(strings.TrimPrefix(spec, name), "/")
}

// nodeModule is the directory of an installed package, hoisted ones included.
func (x *rnIndex) nodeModule(name string) string {
	for dir := "."; ; dir = path.Join(dir, "..") {
		p := path.Join(dir, "node_modules", name)
		if st, err := os.Stat(filepath.Join(x.root, filepath.FromSlash(p))); err == nil && st.IsDir() {
			return p
		}
		if x.exists(path.Join(dir, ".git")) || filepath.Dir(filepath.Join(x.root, dir)) == filepath.Join(x.root, dir) {
			return ""
		}
	}
}

func (x *rnIndex) packageEntry(dir string, types bool) string {
	var p struct{ Main, Types, Typings, Source string }
	data, err := os.ReadFile(filepath.Join(x.root, filepath.FromSlash(dir), "package.json"))
	if err != nil || json.Unmarshal(data, &p) != nil {
		return "index"
	}
	order := []string{p.Source, p.Main, p.Types, p.Typings}
	if types {
		order = []string{p.Types, p.Typings, p.Main}
	}
	for _, e := range order {
		if e != "" && x.source(path.Join(dir, e)) != "" {
			return e
		}
	}
	return "index"
}

func (x *rnIndex) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(x.root, filepath.FromSlash(rel)))
	return err == nil
}

func (x *rnIndex) isFile(rel string) bool {
	st, err := os.Stat(filepath.Join(x.root, filepath.FromSlash(rel)))
	return err == nil && !st.IsDir()
}

var rnSourceExt = regexp.MustCompile(`\.(tsx|ts|jsx|js|mjs|cjs)$`)

// source resolves a path without its extension to a file, preferring the
// platform's variant, then a directory's index file.
func (x *rnIndex) source(base string) string {
	if strings.Contains(base, "node_modules/") {
		// Like TypeScript, read the types beside an installed package's compiled
		// code: its enums and constants are still named there.
		for _, b := range []string{rnSourceExt.ReplaceAllString(base, ""), path.Join(base, "index")} {
			if x.isFile(b + ".d.ts") {
				return b + ".d.ts"
			}
		}
	}
	if rnSourceExt.MatchString(base) && x.isFile(base) {
		return base
	}
	bases := []string{base, path.Join(base, "index")}
	if s := rnSourceExt.ReplaceAllString(base, ""); s != base {
		bases = append([]string{s}, bases...) // './x.js' written for './x.ts'
	}
	for _, b := range bases {
		for _, p := range []string{"." + x.platform, ".native", ""} {
			for _, e := range []string{".tsx", ".ts", ".jsx", ".js", ".mjs", ".cjs"} {
				if x.isFile(b + p + e) {
					return b + p + e
				}
			}
		}
		if x.isFile(b + ".d.ts") {
			return b + ".d.ts"
		}
	}
	return ""
}

var (
	jsoncComment  = regexp.MustCompile(`("(?:[^"\\]|\\.)*")|//[^\n]*|/\*[\s\S]*?\*/`)
	jsoncTrailing = regexp.MustCompile(`("(?:[^"\\]|\\.)*")|,(\s*[}\]])`)
)

// readTSConfig reads compilerOptions.paths and baseUrl, following extends. The
// nearest file that sets one wins, as in TypeScript.
func (x *rnIndex) readTSConfig(file string, depth int) {
	data, err := os.ReadFile(file)
	if err != nil || depth > 5 {
		return
	}
	clean := jsoncComment.ReplaceAll(data, []byte("$1"))
	clean = jsoncTrailing.ReplaceAll(clean, []byte("$1$2"))
	var c struct {
		Extends         any
		CompilerOptions struct {
			BaseURL string              `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if json.Unmarshal(clean, &c) != nil {
		return
	}
	rel := func(p string) string {
		r, err := filepath.Rel(x.root, filepath.Join(filepath.Dir(file), filepath.FromSlash(p)))
		if err != nil {
			return p
		}
		return filepath.ToSlash(r)
	}
	if x.baseURL == "" && c.CompilerOptions.BaseURL != "" {
		x.baseURL = rel(c.CompilerOptions.BaseURL)
	}
	if x.aliases == nil && len(c.CompilerOptions.Paths) > 0 {
		for pattern, targets := range c.CompilerOptions.Paths {
			a := rnAlias{prefix: pattern, exact: true}
			if i := strings.Index(pattern, "*"); i >= 0 {
				a.prefix, a.suffix, a.exact = pattern[:i], pattern[i+1:], false
			}
			for _, t := range targets {
				if c.CompilerOptions.BaseURL != "" {
					t = path.Join(c.CompilerOptions.BaseURL, t)
				}
				a.targets = append(a.targets, rel(t))
			}
			x.aliases = append(x.aliases, a)
		}
		sort.Slice(x.aliases, func(i, j int) bool {
			a, b := x.aliases[i], x.aliases[j]
			if a.exact != b.exact {
				return a.exact
			}
			if len(a.prefix) != len(b.prefix) {
				return len(a.prefix) > len(b.prefix)
			}
			return a.prefix < b.prefix
		})
	}
	var parents []string
	switch e := c.Extends.(type) {
	case string:
		parents = []string{e}
	case []any:
		for i := len(e) - 1; i >= 0; i-- { // a later entry overrides an earlier one
			if s, ok := e[i].(string); ok {
				parents = append(parents, s)
			}
		}
	}
	for _, p := range parents {
		if !strings.HasPrefix(p, ".") {
			name, sub := splitPackage(p)
			dir, ok := x.workspace[name]
			if !ok {
				continue // a published base config has no paths of this app
			}
			p = filepath.Join(x.root, filepath.FromSlash(dir), filepath.FromSlash(sub))
		} else {
			p = filepath.Join(filepath.Dir(file), filepath.FromSlash(p))
		}
		if filepath.Ext(p) != ".json" {
			p += ".json"
		}
		x.readTSConfig(p, depth+1)
	}
}

// workspacePackages maps the names of the packages in root's monorepo (npm,
// yarn, bun or pnpm workspaces) to their directories, relative to root. Empty
// for an app that isn't in one.
func workspacePackages(root string) map[string]string {
	out := map[string]string{}
	for dir := root; ; dir = filepath.Dir(dir) {
		if globs := workspaceGlobs(dir); len(globs) > 0 {
			for _, g := range globs {
				if strings.HasPrefix(g, "!") {
					continue
				}
				g = strings.TrimSuffix(strings.ReplaceAll(g, "**", "*"), "/")
				matches, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(g), "package.json"))
				for _, m := range matches {
					var p struct{ Name string }
					data, err := os.ReadFile(m)
					if err != nil || json.Unmarshal(data, &p) != nil || p.Name == "" {
						continue
					}
					if rel, err := filepath.Rel(root, filepath.Dir(m)); err == nil {
						out[p.Name] = filepath.ToSlash(rel)
					}
				}
			}
			return out
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil || filepath.Dir(dir) == dir {
			return out
		}
	}
}

func workspaceGlobs(dir string) []string {
	if data, err := os.ReadFile(filepath.Join(dir, "pnpm-workspace.yaml")); err == nil {
		var globs []string
		in := false
		for line := range strings.SplitSeq(string(data), "\n") {
			t := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "packages:"):
				in = true
			case in && strings.HasPrefix(t, "- "):
				globs = append(globs, unquote(stripComment(t[2:])))
			case in && t != "" && !strings.HasPrefix(t, "#"):
				in = false
			}
		}
		if len(globs) > 0 {
			return globs
		}
	}
	var p struct{ Workspaces json.RawMessage }
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(data, &p) != nil || p.Workspaces == nil {
		return nil
	}
	var list []string
	if json.Unmarshal(p.Workspaces, &list) == nil {
		return list
	}
	var obj struct{ Packages []string }
	_ = json.Unmarshal(p.Workspaces, &obj)
	return obj.Packages
}

// rnValue is what a reference leads to: a node of a module, or a whole module
// when Node is nil.
type rnValue struct {
	Mod  *ts.Module
	Node *sitter.Node
	Name string // the last name it went by
	// Key is set instead of Node for an object's or module's key, which the
	// source doesn't hold as an expression.
	Key string

	// The rest is only set while events are read.
	SDK   string   // part of the AppStorys SDK: "*", "AppStorys" or "AppStorys.trackEvent"
	Undef bool     // undefined: an argument or property nobody passed
	Omit  []string // properties `{ a, ...rest }` took out of it
	Rest  *rnArgs  // the arguments `...args` holds
}

const rnMaxHops = 25

// value follows n, an expression in m, to what it stands for: through imports,
// re-exports, constants, members of objects, enums and classes. ok is false when
// it leads out of the source the CLI can read.
func (x *rnIndex) value(m *ts.Module, n *sitter.Node, hops int) (rnValue, bool) {
	n = ts.Unwrap(n)
	if n == nil || hops > rnMaxHops {
		return rnValue{}, false
	}
	if x.events != nil {
		return x.events.remember(n, func() (rnValue, bool) {
			if v, ok, done := x.eventValue(m, n, hops); done {
				return v, ok
			}
			return x.sourceValue(m, n, hops)
		})
	}
	return x.sourceValue(m, n, hops)
}

// sourceValue is value for what doesn't depend on calls.
func (x *rnIndex) sourceValue(m *ts.Module, n *sitter.Node, hops int) (rnValue, bool) {
	switch n.Kind() {
	case "identifier", "shorthand_property_identifier":
		return x.local(m, m.Text(n), n, hops+1)
	case "member_expression":
		obj, prop := n.ChildByFieldName("object"), n.ChildByFieldName("property")
		if obj == nil || prop == nil {
			return rnValue{}, false
		}
		return x.member(m, obj, m.Text(prop), hops+1)
	case "subscript_expression":
		obj, index := n.ChildByFieldName("object"), n.ChildByFieldName("index")
		if obj == nil || index == nil {
			return rnValue{}, false
		}
		key, ok := x.stringValue(m, index, hops+1)
		if !ok {
			return rnValue{}, false
		}
		return x.member(m, obj, key, hops+1)
	case "call_expression":
		if spec := ts.RequireSpec(n, m.Src); spec != "" {
			if t := x.module(x.file(m.File, spec)); t != nil {
				return rnValue{Mod: t}, true
			}
			return rnValue{}, false
		}
		if f := n.ChildByFieldName("function"); f != nil && m.Text(f) == "Object.freeze" {
			if args := ts.CallArgs(n); len(args) == 1 {
				return x.value(m, args[0], hops+1)
			}
		}
	case "new_expression":
		if c := n.ChildByFieldName("constructor"); c != nil {
			return x.value(m, c, hops+1)
		}
	}
	return rnValue{Mod: m, Node: n}, true
}

// local follows a name used at site in m.
func (x *rnIndex) local(m *ts.Module, name string, site *sitter.Node, hops int) (rnValue, bool) {
	named := func(v rnValue, ok bool) (rnValue, bool) {
		if v.Name == "" {
			v.Name = name
		}
		return v, ok
	}
	// A variable of an enclosing function hides the module's.
	if site != nil {
		for p := site.Parent(); p != nil; p = p.Parent() {
			if x.events != nil {
				if v, ok, done := x.eventScope(p, m, name, site, hops); done {
					return named(v, ok)
				}
			}
			if ts.IsFunction(p) {
				if v, ok := x.bound[p.Id()][name]; ok {
					return named(v, v.Mod != nil)
				}
				if x.events == nil && declaresParam(p, m, name) {
					return rnValue{}, false // whatever the caller passes
				}
			}
			if p.Kind() != "statement_block" || x.events != nil && !slices.Contains(x.events.blockNames(m, p), name) {
				continue
			}
			if d, prop := blockDecl(p, m, name); d != nil && d.Id() != site.Id() {
				if prop != "" {
					return named(x.member(m, d, prop, hops+1))
				}
				return named(x.value(m, d, hops+1))
			}
		}
	}
	if d, ok := m.Decls[name]; ok {
		if x.events != nil && d.Parent() != nil && len(x.events.reassigned(m, d.Parent(), m.Tree.RootNode(), name)) > 0 {
			return rnValue{Mod: m, Node: d.Parent(), Name: name}, true
		}
		return named(x.value(m, d, hops+1))
	}
	if ref, ok := m.Imports[name]; ok {
		return named(x.imported(m, ref, hops+1))
	}
	if d, ok := m.Destructured[name]; ok {
		return named(x.member(m, d.From, d.Prop, hops+1))
	}
	return rnValue{}, false
}

// declaresParam reports whether name is one of fn's parameters.
func declaresParam(fn *sitter.Node, m *ts.Module, name string) bool {
	for _, p := range ts.Params(fn) {
		known, unknown := ts.Bindings(p, m.Src)
		if slices.Contains(unknown, name) || slices.ContainsFunc(known, func(b ts.Binding) bool { return b.Name == name }) {
			return true
		}
	}
	return false
}

// blockDecl is the initializer of name when block itself declares it, and the
// property of it that name is, for `const { name } = init`.
func blockDecl(block *sitter.Node, m *ts.Module, name string) (init *sitter.Node, prop string) {
	for i := range block.NamedChildCount() {
		c := block.NamedChild(i)
		if c.Kind() == "function_declaration" {
			if id := c.ChildByFieldName("name"); id != nil && m.Text(id) == name {
				return c, ""
			}
		}
		if c.Kind() != "lexical_declaration" && c.Kind() != "variable_declaration" {
			continue
		}
		for j := range c.NamedChildCount() {
			d := c.NamedChild(j)
			id := d.ChildByFieldName("name")
			if id == nil {
				continue
			}
			known, _ := ts.Bindings(id, m.Src)
			for _, b := range known {
				if b.Name == name && b.Pos < 0 && (b.Prop != "" || id.Kind() == "identifier") {
					return d.ChildByFieldName("value"), b.Prop
				}
			}
		}
	}
	return nil, ""
}

func (x *rnIndex) imported(m *ts.Module, ref ts.ImportRef, hops int) (rnValue, bool) {
	if x.events != nil && ref.Spec == reactNativePackage {
		return sdkMember(rnValue{Mod: m, SDK: "*"}, ref.Name), true
	}
	f := x.file(m.File, ref.Spec)
	if f == "" {
		x.events.notInstalled(ref.Spec)
		return rnValue{}, false
	}
	t := x.module(f)
	if t == nil {
		return rnValue{}, false
	}
	if ref.Name == "*" {
		return rnValue{Mod: t}, true
	}
	return x.exported(t, ref.Name, hops+1)
}

func (x *rnIndex) exported(m *ts.Module, name string, hops int) (rnValue, bool) {
	if hops > rnMaxHops {
		return rnValue{}, false
	}
	if e, ok := m.Exports[name]; ok {
		switch {
		case e.From != nil:
			return x.imported(m, *e.From, hops+1)
		case e.Node != nil:
			return x.value(m, e.Node, hops+1)
		default:
			return x.local(m, e.Local, nil, hops+1)
		}
	}
	if name == "default" {
		return rnValue{}, false // `export *` leaves the default out
	}
	for _, spec := range m.StarExports {
		if v, ok := x.imported(m, ts.ImportRef{Spec: spec, Name: name}, hops+1); ok {
			return v, true
		}
	}
	return rnValue{}, false
}

func (x *rnIndex) member(m *ts.Module, objExpr *sitter.Node, prop string, hops int) (rnValue, bool) {
	obj, ok := x.value(m, objExpr, hops+1)
	if !ok {
		return rnValue{}, false
	}
	v, ok := x.memberOf(obj, prop, hops+1)
	if ok && v.Name == "" {
		v.Name = prop
	}
	return v, ok
}

func (x *rnIndex) memberOf(obj rnValue, prop string, hops int) (rnValue, bool) {
	if hops > rnMaxHops {
		return rnValue{}, false
	}
	if obj.Key != "" {
		return rnValue{}, false
	}
	if x.events != nil {
		if v, ok, done := x.eventMember(obj, prop, hops); done {
			return v, ok
		}
	}
	if obj.Node == nil {
		return x.exported(obj.Mod, prop, hops+1)
	}
	switch {
	case obj.Node.Kind() == "object":
		entries := ts.ObjectEntries(obj.Node, obj.Mod.Src)
		for i := len(entries) - 1; i >= 0; i-- { // a later property wins
			e := entries[i]
			if e.Key == prop {
				return x.value(obj.Mod, e.Value, hops+1)
			}
			if e.Key == "" && e.KeyNode == nil {
				if spread, ok := x.value(obj.Mod, e.Value, hops+1); ok {
					if v, ok := x.memberOf(spread, prop, hops+1); ok {
						return v, true
					}
				}
			}
		}
	case obj.Node.Kind() == "enum_declaration":
		if v, ok := ts.EnumMember(obj.Node, obj.Mod.Src, prop); ok {
			return x.value(obj.Mod, v, hops+1)
		}
	case ts.IsClass(obj.Node):
		if v := ts.ClassMember(obj.Node, obj.Mod.Src, prop); v != nil {
			// `event = event`: inside the class body the right side is the
			// module's name, which value looks up as usual.
			return x.value(obj.Mod, v, hops+1)
		}
	}
	return rnValue{}, false
}

// stringValue is the one string n stands for.
func (x *rnIndex) stringValue(m *ts.Module, n *sitter.Node, hops int) (string, bool) {
	v := x.stringValues(m, n, hops)
	if len(v) != 1 {
		return "", false
	}
	return v[0], true
}

// stringValues are the strings n can stand for: one for a literal or a constant,
// both sides of a `cond ? 'a' : 'b'`. nil when any of them isn't settled by the
// source.
func (x *rnIndex) stringValues(m *ts.Module, n *sitter.Node, hops int) []string {
	v, ok := x.value(m, n, hops+1)
	if ok && v.Key != "" {
		return []string{v.Key}
	}
	if !ok || v.Node == nil {
		return nil
	}
	switch v.Node.Kind() {
	case "string":
		if s, ok := (ts.LiteralReader{}).StringLiteral(v.Node, v.Mod.Src); ok {
			return []string{s}
		}
	case "template_string":
		text := v.Mod.Text(v.Node)
		if !strings.Contains(text, "${") && !strings.Contains(text, `\`) {
			return []string{strings.Trim(text, "`")}
		}
	case "ternary_expression":
		a := x.stringValues(v.Mod, v.Node.ChildByFieldName("consequence"), hops+1)
		b := x.stringValues(v.Mod, v.Node.ChildByFieldName("alternative"), hops+1)
		if a != nil && b != nil {
			return append(a, b...)
		}
	}
	return nil
}

// rnComponent is a component's own source: a function or class.
type rnComponent struct {
	Mod  *ts.Module
	Node *sitter.Node
	Name string
	// Navigator is true when it shows other screens rather than being one.
	Navigator bool
}

func (c rnComponent) line() int { return int(c.Node.StartPosition().Row) + 1 }

// component follows n to the component it renders, through lazy loading
// (`lazy(() => import('./x'))`) and higher-order components (`memo(X)`,
// `connect(a)(X)`, `Sentry.wrap(X)`, `withSuspense({ Component: X })`).
func (x *rnIndex) component(m *ts.Module, n *sitter.Node, hops int) (rnComponent, bool) {
	v, ok := x.value(m, n, hops+1)
	if !ok {
		return rnComponent{}, false
	}
	return x.componentOf(v, hops)
}

// componentOf is component for a value already followed.
func (x *rnIndex) componentOf(v rnValue, hops int) (rnComponent, bool) {
	if hops > rnMaxHops || v.Key != "" || v.SDK != "" || v.Undef {
		return rnComponent{}, false
	}
	if v.Node == nil {
		var ok bool
		v, ok = x.exported(v.Mod, "default", hops+1)
		if !ok || v.Node == nil {
			return rnComponent{}, false
		}
	}
	name := v.Name
	if id := v.Node.ChildByFieldName("name"); id != nil && (ts.IsFunction(v.Node) || ts.IsClass(v.Node)) {
		name = v.Mod.Text(id)
	}
	named := func(c rnComponent, ok bool) (rnComponent, bool) {
		if c.Name == "" {
			c.Name = name
		}
		return c, ok
	}
	src := v.Mod.Src
	switch {
	case ts.IsNavigatorValue(v.Mod, v.Node):
		return rnComponent{Mod: v.Mod, Node: v.Node, Name: name, Navigator: true}, true
	case ts.IsClass(v.Node):
		if !ts.IsComponentClass(v.Node, src) {
			return rnComponent{}, false
		}
		return rnComponent{Mod: v.Mod, Node: v.Node, Name: name}, true
	case ts.IsFunction(v.Node):
		if !ts.ShowsJSX(v.Node, src) && !(name != "" && name[0] >= 'A' && name[0] <= 'Z') {
			return rnComponent{}, false
		}
		return rnComponent{Mod: v.Mod, Node: v.Node, Name: name, Navigator: x.isNavigator(v, hops)}, true
	case v.Node.Kind() == "ternary_expression":
		for _, side := range []string{"consequence", "alternative"} {
			if c, ok := x.component(v.Mod, v.Node.ChildByFieldName(side), hops+1); ok {
				return named(c, ok)
			}
		}
	case v.Node.Kind() == "binary_expression": // `Cached || require('./x').default`
		if op := v.Node.ChildByFieldName("operator"); op != nil && (v.Mod.Text(op) == "||" || v.Mod.Text(op) == "??") {
			for _, side := range []string{"right", "left"} {
				if c, ok := x.component(v.Mod, v.Node.ChildByFieldName(side), hops+1); ok {
					return named(c, ok)
				}
			}
		}
	case v.Node.Kind() == "call_expression":
		args := ts.CallArgs(v.Node)
		if len(args) == 0 {
			return rnComponent{}, false
		}
		if c, ok := x.lazyComponent(v.Mod, args[0], hops); ok {
			return named(c, ok)
		}
		for _, a := range args {
			a = ts.Unwrap(a)
			if a.Kind() == "object" {
				// The last three are Platform.select's.
				for _, key := range []string{"Component", "component", "screen", x.platform, "native", "default"} {
					if p, ok := ts.Property(a, src, key); ok {
						if c, ok := x.component(v.Mod, p, hops+1); ok {
							return named(c, ok)
						}
					}
				}
				continue
			}
			if ts.IsFunction(a) { // withAccess(() => require('./x').default)
				if l := ts.LazyValue(a, src); ts.LoadsModule(l, src) {
					a = l
				}
			}
			if c, ok := x.component(v.Mod, a, hops+1); ok {
				return named(c, ok)
			}
		}
	}
	return rnComponent{}, false
}

// lazyComponent reads the thunk of lazy(): `() => import('./x')`, optionally
// with `.then(m => ({ default: m.X }))`.
func (x *rnIndex) lazyComponent(m *ts.Module, thunk *sitter.Node, hops int) (rnComponent, bool) {
	if !ts.IsFunction(thunk) {
		return rnComponent{}, false
	}
	spec, export := "", "default"
	ts.Walk(thunk, func(n *sitter.Node) bool {
		if s := ts.DynamicImportSpec(n, m.Src); s != "" && spec == "" {
			spec = s
		}
		if d, ok := ts.Property(n, m.Src, "default"); ok {
			if d = ts.Unwrap(d); d.Kind() == "member_expression" {
				d = d.ChildByFieldName("property")
			}
			export = m.Text(d)
		}
		return true
	})
	if spec == "" {
		return rnComponent{}, false
	}
	t := x.module(x.file(m.File, spec))
	if t == nil {
		return rnComponent{}, false
	}
	e, ok := t.Exports[export]
	if !ok {
		return rnComponent{}, false
	}
	switch {
	case e.Node != nil:
		return x.component(t, e.Node, hops+1)
	case e.From != nil:
		v, ok := x.imported(t, *e.From, hops+1)
		if !ok || v.Node == nil {
			return rnComponent{}, false
		}
		return x.component(v.Mod, v.Node, hops+1)
	}
	v, ok := x.local(t, e.Local, nil, hops+1)
	if !ok || v.Node == nil {
		return rnComponent{}, false
	}
	c, ok := x.component(v.Mod, v.Node, hops+1)
	if ok && c.Name == "" {
		c.Name = e.Local
	}
	return c, ok
}

// isNavigator reports whether function v renders a navigator, itself or as the
// root of what it returns (`return <MainTabs />`).
func (x *rnIndex) isNavigator(v rnValue, hops int) bool {
	key := fmt.Sprintf("%s\x00%s\x00%d", x.platform, v.Mod.File, v.Node.StartByte())
	if known, ok := x.navigators[key]; ok {
		return known
	}
	is := x.showsNavigator(v, hops)
	x.navigators[key] = is
	return is
}

func (x *rnIndex) showsNavigator(v rnValue, hops int) bool {
	if ts.RendersNavigator(v.Node, v.Mod.Src) {
		return true
	}
	for _, r := range ts.ReturnedExprs(v.Node, v.Mod.Src) {
		root := ts.Unwrap(r)
		if root == nil || !ts.IsJSX(root) {
			continue
		}
		if c, ok := x.element(v.Mod, root, hops+1); ok && c.Navigator {
			return true
		}
	}
	return false
}

// element is the project component a JSX element renders.
func (x *rnIndex) element(m *ts.Module, el *sitter.Node, hops int) (rnComponent, bool) {
	if el.Kind() == "jsx_element" {
		el = el.ChildByFieldName("open_tag")
	}
	if el == nil || hops > rnMaxHops {
		return rnComponent{}, false
	}
	name := el.ChildByFieldName("name")
	if name == nil || (name.Kind() == "identifier" && m.Text(name)[0] >= 'a' && m.Text(name)[0] <= 'z') {
		return rnComponent{}, false
	}
	return x.component(m, name, hops+1)
}
