package cli

import (
	"cmp"
	"encoding/xml"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/lang/code"
)

// nativeIndex holds what an Android or iOS app declares, for following an
// event's name from file to file.
type nativeIndex struct {
	files   []*code.File
	byFile  map[string]*code.File
	types   map[string][]*code.Type // by name, nested ones included
	paths   map[string][]*code.Type // by full name
	funcs   map[string][]*code.Func // outside a type, extensions included
	props   map[string][]*code.Prop
	methods map[string][]*code.Func // of a type
	aliases map[string][]aliasOf
	calls   map[string][]*code.Node // by the name called
	refs    map[string][]*code.Node
	sets    map[string][]*code.Node
	subs    map[*code.Type][]*code.Type
	supers  map[*code.Type][]*code.Type
	found   map[typeKey]*code.Type
	strings map[string]string // Android's string resources
	mods    map[string]bool   // the packages the app itself has
}

type aliasOf struct {
	to   string
	file *code.File
}

type typeKey struct {
	in   *code.Type
	file *code.File
	name string
}

func newNativeIndex(files []*code.File) *nativeIndex {
	x := &nativeIndex{
		files: files, byFile: map[string]*code.File{}, types: map[string][]*code.Type{}, paths: map[string][]*code.Type{},
		funcs: map[string][]*code.Func{}, props: map[string][]*code.Prop{}, methods: map[string][]*code.Func{},
		aliases: map[string][]aliasOf{}, calls: map[string][]*code.Node{}, refs: map[string][]*code.Node{}, sets: map[string][]*code.Node{},
		subs: map[*code.Type][]*code.Type{}, supers: map[*code.Type][]*code.Type{}, found: map[typeKey]*code.Type{}, mods: map[string]bool{},
	}
	var all, extensions []*code.Type
	var add func(t *code.Type)
	add = func(t *code.Type) {
		if t.Kind == "extension" {
			extensions = append(extensions, t)
		} else {
			all = append(all, t)
			if !t.Local {
				x.types[t.Name] = append(x.types[t.Name], t)
				x.paths[t.Path] = append(x.paths[t.Path], t)
			}
		}
		for _, in := range t.Types {
			add(in)
		}
		for _, c := range t.Cases {
			if c.Body != nil {
				c.Body.Local = true
				all = append(all, c.Body)
			}
		}
	}
	for _, f := range files {
		x.byFile[f.Path] = f
		x.mods[f.Package] = true
		f.Named = map[string]string{}
		for _, im := range f.Imports {
			name := cmp.Or(im.Alias, im.Path[strings.LastIndexByte(im.Path, '.')+1:])
			if _, ok := f.Named[name]; !ok && !im.Star && !f.Swift {
				f.Named[name] = im.Path
			}
		}
		for _, t := range f.Types {
			add(t)
		}
		for _, t := range f.Locals {
			add(t)
		}
		for name, to := range f.Aliases {
			x.aliases[name] = append(x.aliases[name], aliasOf{to, f})
		}
		for _, fn := range f.Funcs {
			x.funcs[fn.Name] = append(x.funcs[fn.Name], fn)
		}
		for _, p := range f.Props {
			x.props[p.Name] = append(x.props[p.Name], p)
		}
		if f.Test {
			continue // a test's calls aren't the app's
		}
		for _, c := range f.Calls {
			if name := calledName(c); name != "" && !preview(c) {
				x.calls[name] = append(x.calls[name], c)
			}
		}
		for _, r := range f.Refs {
			x.refs[r.Name] = append(x.refs[r.Name], r)
		}
		for _, a := range f.Sets {
			x.sets[a.X.Name] = append(x.sets[a.X.Name], a)
		}
	}
	x.extend(extensions)
	for _, t := range all {
		for _, f := range t.Funcs {
			x.methods[f.Name] = append(x.methods[f.Name], f)
		}
	}
	for _, t := range all {
		for _, s := range x.supersOf(t) {
			x.subs[s] = append(x.subs[s], t)
		}
	}
	for _, t := range all {
		for _, f := range t.Funcs {
			x.inheritDefaults(t, f)
		}
	}
	return x
}

// inheritDefaults gives a Kotlin override the default arguments of what it
// overrides, which it can't write itself.
func (x *nativeIndex) inheritDefaults(t *code.Type, f *code.Func) {
	if t.File.Swift || len(f.Params) == 0 {
		return
	}
	for _, s := range x.allSupers(t) {
		for _, g := range s.Funcs {
			if g.Name != f.Name || len(g.Params) != len(f.Params) {
				continue
			}
			for i := range f.Params {
				if f.Params[i].Default == nil {
					f.Params[i].Default = g.Params[i].Default
				}
			}
		}
	}
}

// extend puts what Swift extensions add into the types they extend, and lists
// those of a library's types as Kotlin's extensions are.
func (x *nativeIndex) extend(extensions []*code.Type) {
	for range 2 { // an extension can be of a type another one adds
		for i, e := range extensions {
			if e == nil {
				continue
			}
			t := x.typeNamed(e.Name, nil, e.File)
			if t == nil {
				continue
			}
			extensions[i] = nil
			t.Funcs, t.Props = append(t.Funcs, e.Funcs...), append(t.Props, e.Props...)
			t.Cases, t.Ctors = append(t.Cases, e.Cases...), append(t.Ctors, e.Ctors...)
			t.Supers = append(t.Supers, e.Supers...)
			for _, f := range slices.Concat(e.Funcs, e.Ctors) {
				f.Owner = t
			}
			for _, p := range e.Props {
				p.Owner = t
			}
			for _, in := range e.Types {
				in.Outer = t
				t.Types = append(t.Types, in)
				old := in.Path
				in.Path = t.Path + "." + in.Name
				x.paths[old] = slices.DeleteFunc(x.paths[old], func(o *code.Type) bool { return o == in })
				x.paths[in.Path] = append(x.paths[in.Path], in)
			}
		}
		clear(x.found)
	}
	for _, e := range extensions {
		if e == nil {
			continue
		}
		for _, f := range e.Funcs {
			f.Recv = e.Name
			x.funcs[f.Name] = append(x.funcs[f.Name], f)
		}
		for _, p := range e.Props {
			p.Recv = e.Name
			x.props[p.Name] = append(x.props[p.Name], p)
		}
	}
}

// preview reports whether c only shows a component in Xcode's or Android Studio's
// previews, which don't run in the app.
func preview(c *code.Node) bool {
	s := c.Scope
	return s.Func != nil && s.Func.Preview || s.File.Swift && s.Type != nil && slices.ContainsFunc(s.Type.Supers, func(u code.SuperType) bool { return u.Name == "PreviewProvider" })
}

// calledName is the last name of what c calls.
func calledName(c *code.Node) string {
	if c.X == nil {
		return ""
	}
	switch c.X.Kind {
	case code.Ident, code.Member:
		return c.X.Name
	}
	return ""
}

// home is the type code in s is in, with the real type for an extension's.
func (x *nativeIndex) home(s *code.Scope) *code.Type {
	t := s.Type
	if t != nil && t.Kind == "extension" {
		if r := x.typeNamed(t.Name, nil, s.File); r != nil {
			return r
		}
	}
	return t
}

// typeOf is the app's type written as name in s, or nil for another's.
func (x *nativeIndex) typeOf(name string, s *code.Scope) *code.Type {
	name = code.BaseType(name)
	if name == "" || s == nil {
		return nil
	}
	in := x.home(s)
	if s.Type != nil && s.Type.Kind == "extension" { // its own typealias
		first, rest, _ := strings.Cut(name, ".")
		if to := code.BaseType(s.Type.Aliases[first]); to != "" && to != first {
			name = strings.TrimSuffix(to+"."+rest, ".")
		}
	}
	return x.typeNamed(name, in, s.File)
}

func (x *nativeIndex) typeNamed(name string, in *code.Type, f *code.File) *code.Type {
	key := typeKey{in, f, name}
	if t, ok := x.found[key]; ok {
		return t
	}
	x.found[key] = nil // for an alias of itself
	t := x.findType(name, in, f)
	x.found[key] = t
	return t
}

func (x *nativeIndex) findType(name string, in *code.Type, f *code.File) *code.Type {
	first, rest, nested := strings.Cut(name, ".")
	t := x.firstType(first, in, f)
	for nested && t != nil {
		var next string
		next, rest, nested = strings.Cut(rest, ".")
		if next == "Companion" || next == "Type" {
			continue
		}
		t = x.nestedType(t, next, f, 0)
	}
	if t == nil && f.Swift && strings.Contains(name, ".") {
		if module, in, _ := strings.Cut(name, "."); x.imports(f, module) { // StripeCore.Event
			t = x.typeNamed(in, nil, f)
		}
	}
	if t == nil && strings.Contains(name, ".") {
		t = nearest(x.paths[name], f)
	}
	return t
}

// imports reports whether the Swift file f imports module, or is part of it.
func (x *nativeIndex) imports(f *code.File, module string) bool {
	return slices.ContainsFunc(f.Imports, func(im code.Import) bool { return im.Path == module }) || strings.Contains("/"+f.Path, "/"+module+"/")
}

func (x *nativeIndex) firstType(name string, in *code.Type, f *code.File) *code.Type {
	if name == "Self" && f.Swift {
		return in
	}
	for t := in; t != nil; t = t.Outer {
		if t.Name == name && !t.Local && t.Kind != "extension" {
			return t
		}
		if n := x.nestedType(t, name, f, 0); n != nil {
			return n
		}
	}
	for _, t := range f.Locals {
		if t.Name == name {
			return t
		}
	}
	if f.Swift {
		if t := nearest(slices.DeleteFunc(slices.Clone(x.types[name]), func(t *code.Type) bool { return t.Outer != nil }), f); t != nil {
			return t
		}
		if a := x.aliasFor(name, f); a.to != "" && code.BaseType(a.to) != name {
			return x.typeNamed(code.BaseType(a.to), nil, a.file)
		}
		return nil
	}
	alias := func(as []aliasOf) *code.Type {
		for _, a := range as {
			if b := code.BaseType(a.to); b != "" && b != name {
				return x.typeNamed(b, nil, a.file)
			}
		}
		return nil
	}
	for _, im := range f.Imports {
		if im.Star || cmp.Or(im.Alias, im.Path[strings.LastIndexByte(im.Path, '.')+1:]) != name {
			continue
		}
		if t := nearest(x.paths[im.Path], f); t != nil {
			return t
		}
		pkg, last := path.Ext(im.Path), ""
		if pkg != "" {
			last, pkg = pkg[1:], strings.TrimSuffix(im.Path, pkg)
		}
		return alias(slices.DeleteFunc(slices.Clone(x.aliases[last]), func(a aliasOf) bool { return a.file.Package != pkg }))
	}
	pkgs := []string{f.Package}
	for _, im := range f.Imports {
		if im.Star {
			pkgs = append(pkgs, im.Path)
		}
	}
	for _, pkg := range pkgs {
		if t := nearest(x.paths[strings.TrimPrefix(pkg+"."+name, ".")], f); t != nil {
			return t
		}
		if t := alias(slices.DeleteFunc(slices.Clone(x.aliases[name]), func(a aliasOf) bool { return a.file.Package != pkg })); t != nil {
			return t
		}
	}
	return nil
}

// aliasFor is the alias name means in the Swift file f: its own, if it has one.
func (x *nativeIndex) aliasFor(name string, f *code.File) aliasOf {
	as := x.aliases[name]
	if i := slices.IndexFunc(as, func(a aliasOf) bool { return a.file == f }); i >= 0 {
		return as[i]
	}
	if len(as) > 0 {
		return as[0]
	}
	return aliasOf{}
}

// nestedType is the type name in t, for code in f.
func (x *nativeIndex) nestedType(t *code.Type, name string, f *code.File, depth int) *code.Type {
	var ins []*code.Type
	for _, in := range t.Types {
		if in.Name == name && (!in.Private || f == nil || in.File == f) {
			ins = append(ins, in)
		}
	}
	if len(ins) == 1 || len(ins) > 1 && f == nil {
		return ins[0]
	}
	if len(ins) > 1 {
		return nearest(ins, f)
	}
	if to, ok := t.Aliases[name]; ok && code.BaseType(to) != name {
		return x.typeNamed(code.BaseType(to), t, t.File)
	}
	if depth < 4 {
		for _, s := range t.Supers {
			if base := code.BaseType(s.Name); base != name && base != t.Name {
				if st := x.typeNamed(base, t.Outer, t.File); st != nil && st != t {
					if n := x.nestedType(st, name, f, depth+1); n != nil {
						return n
					}
				}
			}
		}
	}
	return nil
}

// nearest is the one of ts that f's module would see: a build variant or another
// target can declare the same type again.
func nearest(ts []*code.Type, f *code.File) *code.Type {
	var best *code.Type
	most := -1
	for _, t := range ts {
		n := 0
		for n < len(t.File.Path) && n < len(f.Path) && t.File.Path[n] == f.Path[n] {
			n++
		}
		if t.File.Test && !f.Test {
			n = 0
		}
		if t.File == f {
			n++
		}
		if n > most {
			best, most = t, n
		}
	}
	return best
}

func (x *nativeIndex) supersOf(t *code.Type) []*code.Type {
	if s, ok := x.supers[t]; ok {
		return s
	}
	x.supers[t] = nil
	var out []*code.Type
	for _, s := range t.Supers {
		if st := x.typeNamed(code.BaseType(s.Name), t.Outer, t.File); st != nil && st != t && !slices.Contains(out, st) {
			out = append(out, st)
		}
	}
	x.supers[t] = out
	return out
}

// isA reports whether t is sup, or extends it.
func (x *nativeIndex) isA(t, sup *code.Type) bool {
	return x.isAt(t, sup, 0)
}

func (x *nativeIndex) isAt(t, sup *code.Type, depth int) bool {
	if t == nil || sup == nil || depth > 10 {
		return false
	}
	if t == sup || t.Path == sup.Path && !t.Local {
		return true
	}
	return slices.ContainsFunc(x.supersOf(t), func(s *code.Type) bool { return x.isAt(s, sup, depth+1) })
}

// extendsLibrary reports whether some supertype of t isn't the app's: t can have
// members the CLI doesn't see.
func (x *nativeIndex) extendsLibrary(t *code.Type, depth int) bool {
	if depth > 10 {
		return true
	}
	ss := x.supersOf(t)
	return len(ss) < len(t.Supers) || slices.ContainsFunc(ss, func(s *code.Type) bool { return x.extendsLibrary(s, depth+1) })
}

// funcsOf are the functions called name on a t: its own, or its nearest
// supertype's.
func (x *nativeIndex) funcsOf(t *code.Type, name string, depth int) []*code.Func {
	var out []*code.Func
	for _, f := range t.Funcs {
		if f.Name == name {
			out = append(out, f)
		}
	}
	if depth < 10 {
		for _, s := range x.supersOf(t) {
			have := out // of s, both a protocol's method and an extension's, with its defaults
			for _, f := range x.funcsOf(s, name, depth+1) {
				if !slices.ContainsFunc(have, func(o *code.Func) bool {
					return len(o.Params) == len(f.Params) && sameLabels(o, f) && x.sameTypes(o, f)
				}) {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// sameTypes is false when a parameter of a can't be b's: they're overloads.
func (x *nativeIndex) sameTypes(a, b *code.Func) bool {
	in := func(f *code.Func) *code.Scope { return &code.Scope{File: f.File, Type: f.Owner, Func: f} }
	return slices.EqualFunc(a.Params, b.Params, func(p, q code.Param) bool {
		pb, qb := code.BaseType(p.Type), code.BaseType(q.Type)
		if pb == qb {
			return true
		}
		pt, qt := x.typeOf(p.Type, in(a)), x.typeOf(q.Type, in(b))
		if pt == nil && !plainType(p.Type) || qt == nil && !plainType(q.Type) {
			return true // a type parameter, or a library's
		}
		return pt != nil && qt != nil && (x.isA(pt, qt) || x.isA(qt, pt))
	})
}

func sameLabels(a, b *code.Func) bool {
	if !a.File.Swift {
		return true
	}
	return slices.EqualFunc(a.Params, b.Params, func(p, q code.Param) bool { return p.Label == q.Label })
}

// propOf is t's property name: its own, or its nearest supertype's.
func (x *nativeIndex) propOf(t *code.Type, name string, depth int) *code.Prop {
	var bare *code.Prop
	for _, p := range t.Props {
		if p.Name == name {
			if p.Value != nil || p.Get != nil {
				return p
			}
			bare = p // a protocol's, which an extension may define
		}
	}
	if bare != nil {
		return bare
	}
	if len(t.Ctors) > 0 && !t.File.Swift {
		for _, p := range t.Ctors[0].Params {
			if p.Prop && p.Name == name {
				return &code.Prop{Name: name, Type: p.Type, Owner: t, File: t.File}
			}
		}
	}
	if depth < 10 {
		var found *code.Prop
		for _, s := range x.supersOf(t) {
			if p := x.propOf(s, name, depth+1); p != nil && (found == nil || found.Value == nil && found.Get == nil) {
				found = p
			}
		}
		return found
	}
	return nil
}

func (x *nativeIndex) caseOf(t *code.Type, name string) *code.EnumCase {
	for _, c := range t.Cases {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// visible reports whether f, at the top of its file, can be used by name in from:
// it's in the same package or imported.
func (x *nativeIndex) visible(name string, f, from *code.File) bool {
	if from.Swift || f == from || f.Package == from.Package {
		return true
	}
	for _, im := range from.Imports {
		if im.Star && im.Path == f.Package || im.Path == f.Package+"."+name {
			return true
		}
	}
	return false
}

// realName is what name was imported as, and the package it's in.
func realName(name string, f *code.File) (real, pkg string, imported bool) {
	if path, ok := f.Named[name]; ok {
		i := strings.LastIndexByte(path, '.')
		return path[i+1:], path[:max(i, 0)], true
	}
	return name, "", false
}

var (
	javaPackage = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`)
	javaTokens  = regexp.MustCompile(`"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|//[^\n]*|/\*[\s\S]*?\*/|\b(?:class|interface|enum)\s+(\w+)[^{};]*\{|\bstatic\s+final\s+(?:@\w+\s+)?String\s+(\w+)\s*=\s*"((?:\\.|[^"\\\n])*)"\s*;|\bfinal\s+static\s+String\s+(\w+)\s*=\s*"((?:\\.|[^"\\\n])*)"\s*;|[{}]`)
)

// javaConstants reads the string constants of a Java file, which Kotlin code may
// use as event names. The CLI reads nothing else in Java.
func javaConstants(src []byte, rel string) *code.File {
	f := &code.File{Path: rel, Src: src, Aliases: map[string]string{}}
	if m := javaPackage.FindSubmatch(src); m != nil {
		f.Package = string(m[1])
	}
	var open []*code.Type // nil for a block that's no type
	for _, m := range javaTokens.FindAllSubmatchIndex(src, -1) {
		text := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return string(src[m[2*i]:m[2*i+1]])
		}
		var in *code.Type
		for _, t := range open {
			if t != nil {
				in = t
			}
		}
		switch {
		case text(1) != "":
			t := &code.Type{Name: text(1), Kind: "class", Aliases: map[string]string{}}
			if in != nil {
				in.Types = append(in.Types, t)
			} else {
				f.Types = append(f.Types, t)
			}
			open = append(open, t)
		case (text(2) != "" || text(4) != "") && in != nil:
			name, value := text(2)+text(4), text(3)+text(5)
			s := &code.Node{Kind: code.Str, Kids: []*code.Node{{Kind: code.Text, Name: strings.ReplaceAll(value, `\"`, `"`)}}}
			in.Props = append(in.Props, &code.Prop{Name: name, Type: "String", Value: s, Static: true})
		case text(0) == "{":
			open = append(open, nil)
		case text(0) == "}" && len(open) > 0:
			open = open[:len(open)-1]
		}
	}
	code.AdoptFile(f)
	return f
}

// androidStrings reads the app's string resources, in their default language.
func androidStrings(root string, files []string) map[string]string {
	out := map[string]string{}
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		var res struct {
			Strings []struct {
				Name string `xml:"name,attr"`
				Text string `xml:",chardata"`
			} `xml:"string"`
		}
		if xml.Unmarshal(data, &res) != nil {
			continue
		}
		for _, s := range res.Strings {
			if _, ok := out[s.Name]; !ok {
				out[s.Name] = strings.NewReplacer(`\'`, "'", `\"`, `"`, `\n`, "\n", `\@`, "@", `\?`, "?").Replace(strings.Trim(strings.TrimSpace(s.Text), `"`))
			}
		}
	}
	return out
}
