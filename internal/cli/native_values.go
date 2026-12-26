package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/code"
)

type nativeKind uint8

const (
	nSome  nativeKind = iota // a value only its type is known of, if that
	nStr                     // s
	nNull                    // null, nil
	nNum                     // a number
	nBool                    // s is true, false or ""
	nObj                     // an instance of t, made with args
	nCase                    // c, a value of the enum t, with args
	nType                    // t itself, or the library's type named s
	nFunc                    // f, called on this
	nSDK                     // the SDK, or its method s
	nList                    // items
	nMap                     // entries
	nPair                    // items[0] to items[1]
	nClass                   // the class object of the type s
)

// nativeValue is one value an expression can have.
type nativeValue struct {
	k       nativeKind
	s       string // nSome: the library's type it comes from, if it does
	typ     string // its type as written in scope, when that's all that's known
	scope   *code.Scope
	t       *code.Type
	c       *code.EnumCase
	f       *code.Func
	this    *nativeValue
	ctor    *code.Func // nObj, nCase: args are its arguments, written in env
	args    []code.Arg
	env     *nativeEnv
	own     bool // nSome: it's the object the code being read is in
	items   []nativeValue
	names   []string // nPair: what a Swift tuple calls its items
	entries []nativeEntry
	open    bool // nMap, nList: it can hold more than is known
}

// nativeEntry is an entry of a map. A key only known at runtime is "[id]".
type nativeEntry struct {
	keys []string
	vals func() []nativeValue
}

// nativeEnv is what the parameters of the functions being read stand for.
type nativeEnv struct {
	fn     *code.Func
	args   []code.Arg
	argEnv *nativeEnv
	this   []nativeValue
	vals   []nativeValue // instead of args, by position
	up     *nativeEnv
}

func (e *nativeEnv) of(fn *code.Func) *nativeEnv {
	for ; e != nil; e = e.up {
		if e.fn == fn {
			return e
		}
	}
	return nil
}

// nativeFree is a parameter no caller has given a value yet; param is -1 for the
// value an extension is called on.
type nativeFree struct {
	fn    *code.Func
	param int
	hard  bool // the value itself, not a condition on it
	own   bool // of the constructor of the object the event is sent from
}

const (
	nativeMaxDepth = 60
	nativeMaxSteps = 60000
	nativeMaxVals  = 3000
	nativeMaxTexts = 300
)

var unknownValue = []nativeValue{{}}

func (r *nativeReader) free(fn *code.Func, param int, own bool) {
	f := nativeFree{fn, param, r.soft == 0, own}
	for i, g := range r.frees {
		if g.fn == fn && g.param == param {
			r.frees[i].hard = g.hard || f.hard
			r.frees[i].own = g.own || own
			return
		}
	}
	r.frees = append(r.frees, f)
}

// fresh runs f with nothing found yet, and forgets what it finds.
func (r *nativeReader) fresh(f func()) {
	frees, steps, guess, soft, depth, read, levels := r.frees, r.steps, r.guess, r.soft, r.depth, r.read, r.levels
	r.frees, r.steps, r.guess, r.soft, r.read, r.levels = nil, 0, false, 0, map[readKey]nativeRead{}, map[*code.Func]*nativeEnv{}
	f()
	r.frees, r.steps, r.guess, r.soft, r.depth, r.read, r.levels = frees, steps, guess, soft, depth, read, levels
}

// readKey is an expression read with the same values for the parameters around it.
type readKey struct {
	n    *code.Node
	env  *nativeEnv
	soft bool
}

// nativeRead is what reading an expression gave, and came across.
type nativeRead struct {
	vs    []nativeValue
	frees []nativeFree
	guess bool
}

// once reads n with f, unless it was read already.
func (r *nativeReader) once(n *code.Node, env *nativeEnv, f func() []nativeValue) []nativeValue {
	key := readKey{n, env, r.soft > 0}
	got, ok := r.read[key]
	if !ok {
		frees, cut, guess := r.frees, r.cut, r.guess
		r.frees, r.guess = nil, false
		vs := f()
		got = nativeRead{vs, r.frees, r.guess}
		r.frees, r.guess = frees, guess
		if r.cut == cut && r.read != nil {
			r.read[key] = got
		}
	}
	r.guess = r.guess || got.guess
	for _, g := range got.frees {
		soft := r.soft
		if !g.hard {
			r.soft = max(soft, 1)
		}
		r.free(g.fn, g.param, g.own)
		r.soft = soft
	}
	return slices.Clip(got.vs) // shared: clone it to change an item
}

// cast gives vs, the value of n and not known, the type an earlier statement casts
// it to: choose(mode as Mode).
func (r *nativeReader) cast(n *code.Node, vs []nativeValue) []nativeValue {
	if n.Scope.File.Swift || len(vs) != 1 || vs[0].k != nSome || vs[0].t != nil {
		return vs
	}
	child := n
	for p := n.Parent; p != nil; child, p = p, p.Parent {
		if p.Kind != code.Block {
			continue
		}
		typ := ""
		for _, s := range p.Kids {
			if s.Start >= child.Start {
				break
			}
			code.Walk(s, func(c *code.Node) bool {
				if c.Kind == code.Cast && c.X != nil && c.X.Kind == code.Ident && c.X.Name == n.Name && !strings.HasSuffix(c.Type, "?") {
					typ = c.Type
				}
				return c.Kind != code.Lambda && c.Kind != code.LocalFunc && c.Kind != code.If && c.Kind != code.Switch
			})
		}
		if typ != "" {
			return r.some(typ, n.Scope)
		}
	}
	return vs
}

// maybeNull reports whether something n is read from, a of a?.b?.c(), isn't
// known and can be null.
func (r *nativeReader) maybeNull(n *code.Node, env *nativeEnv) bool {
	for n != nil && (n.Kind == code.Call || n.Kind == code.Member) {
		if n = n.X; n == nil || n.Kind == code.Member && n.Parent != nil && n.Parent.Kind == code.Call && n.Parent.X == n {
			continue
		}
		r.soft++
		vs := r.eval(n, env)
		r.soft--
		if slices.ContainsFunc(vs, func(v nativeValue) bool {
			return v.k == nNull || v.k == nSome && (v.typ == "" || strings.HasSuffix(v.typ, "?"))
		}) {
			return true
		}
	}
	return false
}

// some is a value of a type written in s.
func (r *nativeReader) some(typ string, s *code.Scope) []nativeValue {
	if typ == "" || s == nil {
		return unknownValue
	}
	if r.isSDK(typ, s) {
		return []nativeValue{{k: nSDK}}
	}
	return []nativeValue{{typ: typ, scope: s, t: r.x.typeOf(typ, s)}}
}

// typed gives values nothing is known of the type they were declared with.
func (r *nativeReader) typed(vs []nativeValue, typ string, s *code.Scope) []nativeValue {
	if typ == "" {
		return vs
	}
	for i, v := range vs {
		if v.k == nSome && v.t == nil && !v.own {
			vs = slices.Clone(vs)
			from := v.s
			if vs[i] = r.some(typ, s)[0]; vs[i].k == nSome && vs[i].t == nil {
				vs[i].s = from
			}
		}
	}
	return vs
}

func add(vs []nativeValue, more ...nativeValue) []nativeValue {
	for i := range more {
		if len(vs) >= nativeMaxVals {
			break
		}
		if !holdsValue(vs, &more[i]) {
			vs = append(vs, more[i])
		}
	}
	return vs
}

func holdsValue(vs []nativeValue, v *nativeValue) bool {
	for i := range vs { // by index: a value is large to copy, and there can be thousands
		if sameValue(&vs[i], v) {
			return true
		}
	}
	return false
}

func sameValue(a, b *nativeValue) bool {
	if a.k != b.k {
		return false
	}
	switch a.k {
	case nStr, nBool:
		return a.s == b.s
	case nNull, nNum:
		return true
	case nCase:
		return a.c == b.c && len(a.args) == 0 && len(b.args) == 0
	case nSome:
		return a.typ == b.typ && a.t == b.t && a.scope == b.scope && a.s == b.s
	case nFunc:
		return a.f == b.f && a.this == b.this
	}
	return false
}

// eval is what n can be. Its result has a value of kind nSome for what can't be
// known, and is empty for something that has no value.
func (r *nativeReader) eval(n *code.Node, env *nativeEnv) []nativeValue {
	if n == nil {
		return unknownValue
	}
	if r.steps++; r.depth > nativeMaxDepth || r.steps > nativeMaxSteps {
		r.cut++
		return unknownValue
	}
	r.depth++
	defer func() { r.depth-- }()
	switch n.Kind {
	case code.Ident, code.Member, code.Call, code.Switch, code.If:
		return r.once(n, env, func() []nativeValue { return r.evalNode(n, env) })
	}
	return r.evalNode(n, env)
}

func (r *nativeReader) evalNode(n *code.Node, env *nativeEnv) []nativeValue {
	switch n.Kind {
	case code.Str:
		return r.text(n, env)
	case code.Num:
		return []nativeValue{{k: nNum}}
	case code.Bool:
		return []nativeValue{{k: nBool, s: n.Name}}
	case code.Null:
		return []nativeValue{{k: nNull}}
	case code.Not, code.IsType:
		return []nativeValue{{k: nBool}}
	case code.This:
		return r.thisOf(n, env)
	case code.Ident:
		vs := r.lookup(n, n.Name, env, false)
		if vs == nil {
			return unknownValue
		}
		return r.cast(n, vs)
	case code.Member:
		return r.member(n, env, false)
	case code.Call:
		return r.callValue(n, env)
	case code.Index:
		return r.index(n, env)
	case code.Cast:
		vs := r.eval(n.X, env)
		return r.typed(vs, n.Type, n.Scope)
	case code.If:
		yes, no := r.truth(n.X, env)
		var out []nativeValue
		if yes {
			out = add(out, r.branch(n.Y, env)...)
		}
		if no && n.Z != nil {
			out = add(out, r.branch(n.Z, env)...)
		}
		return out
	case code.Switch:
		var out []nativeValue
		for _, c := range r.chosen(n, env) {
			out = add(out, r.branch(c.Body, env)...)
		}
		return out
	case code.Elvis:
		left := r.eval(n.X, env)
		var out []nativeValue
		other := len(left) == 0 || r.maybeNull(n.X, env)
		for _, v := range left {
			if v.k == nNull {
				other = true
				continue
			}
			other = other || v.k == nSome
			out = add(out, v)
		}
		if other {
			right := r.eval(n.Y, env)
			if len(out) == 1 && out[0].k == nSome && len(right) == 1 && right[0].k == nMap {
				right[0].open = true
				return right // p ?: emptyMap()
			}
			out = add(out, right...)
		}
		return out
	case code.Binary:
		return r.binary(n, env)
	case code.List:
		v := nativeValue{k: nList}
		for _, k := range n.Kids {
			v.items = append(v.items, r.eval(k, env)...)
		}
		return []nativeValue{v}
	case code.Map:
		v := nativeValue{k: nMap}
		for _, k := range n.Kids {
			v.entries = append(v.entries, r.entry(k.X, k.Y, env))
		}
		return []nativeValue{v}
	case code.Pair:
		return []nativeValue{{k: nPair, items: []nativeValue{r.one(n.X, env), r.one(n.Y, env)}, entries: []nativeEntry{r.entry(n.X, n.Y, env)}}}
	case code.Tuple:
		v := nativeValue{k: nPair, names: n.Names}
		for _, k := range n.Kids {
			v.items = append(v.items, r.one(k, env))
		}
		if len(n.Kids) == 2 {
			v.entries = []nativeEntry{r.entry(n.Kids[0], n.Kids[1], env)}
		}
		return []nativeValue{v}
	case code.Lambda, code.LocalFunc:
		return []nativeValue{{k: nFunc, f: n.Func, env: env}}
	case code.Object:
		return []nativeValue{{k: nObj, t: n.T, env: env}}
	case code.Ref:
		return r.reference(n, env)
	case code.ClassRef:
		if n.X != nil {
			vs := r.eval(n.X, env)
			if len(vs) == 1 && vs[0].t != nil {
				return []nativeValue{{k: nClass, s: vs[0].t.Name, t: vs[0].t}}
			}
			return []nativeValue{{k: nClass, s: n.X.Name}}
		}
	case code.Block:
		return r.branch(n, env)
	case code.Return, code.Assign, code.Var, code.For:
		return nil
	case code.Other:
		if n.Name == "throw" {
			return nil
		}
	}
	return unknownValue
}

// one is what n is when that's one thing.
func (r *nativeReader) one(n *code.Node, env *nativeEnv) nativeValue {
	vs := r.eval(n, env)
	if len(vs) == 1 {
		return vs[0]
	}
	for _, w := range vs {
		if w.k != nStr && w.k != nCase && w.k != nObj {
			return nativeValue{}
		}
	}
	return nativeValue{items: vs} // several: names spreads them again
}

// spread undoes one.
func spread(v nativeValue) []nativeValue {
	if v.k == nSome && len(v.items) > 0 {
		return v.items
	}
	return []nativeValue{v}
}

// branch is the value of a branch: its last statement's.
func (r *nativeReader) branch(n *code.Node, env *nativeEnv) []nativeValue {
	if n == nil {
		return nil
	}
	if n.Kind != code.Block {
		return r.eval(n, env)
	}
	if len(n.Kids) == 0 {
		return nil
	}
	return r.eval(n.Kids[len(n.Kids)-1], env)
}

// texts are vs as strings; all is false when some value isn't a known one.
func texts(vs []nativeValue) (out []string, all bool) {
	all = true
	for _, v := range vs {
		for _, w := range spread(v) {
			switch w.k {
			case nStr:
				out = append(out, w.s)
			case nNull:
			default:
				all = false
			}
		}
	}
	return out, all && len(out) > 0
}

func strs(ss []string, all bool) []nativeValue {
	var out []nativeValue
	seen := map[string]bool{}
	for _, s := range ss {
		if !seen[s] && len(out) < nativeMaxVals {
			seen[s] = true
			out = append(out, nativeValue{k: nStr, s: s})
		}
	}
	if !all {
		out = append(out, nativeValue{typ: "String"})
	}
	return out
}

// text reads a string with values in it.
func (r *nativeReader) text(n *code.Node, env *nativeEnv) []nativeValue {
	out, settled := []string{""}, true
	for _, k := range n.Kids {
		var ss []string
		if k.Kind == code.Text {
			ss = []string{k.Name}
		} else {
			vs := slices.Clone(r.eval(k, env))
			for i, v := range vs {
				switch {
				case v.k != nCase:
				case r.x.isSwift(v.t):
					if d := r.x.propOf(v.t, "description", 0); d != nil {
						vs[i] = nativeValue{}
						if ds := r.propValue(v, d); len(ds) == 1 {
							vs[i] = ds[0]
						}
					} else if len(v.args) == 0 {
						vs[i] = nativeValue{k: nStr, s: v.c.Name}
					}
				case r.x.propOf(v.t, "toString", 0) == nil:
					vs[i] = nativeValue{k: nStr, s: v.c.Name}
				}
			}
			var all bool
			ss, all = texts(vs)
			settled = settled && all
		}
		out = product(out, ss)
		if len(out) > nativeMaxTexts {
			return strs(nil, false)
		}
	}
	return strs(out, settled)
}

func (x *nativeIndex) isSwift(t *code.Type) bool { return t != nil && t.File != nil && t.File.Swift }

func (r *nativeReader) binary(n *code.Node, env *nativeEnv) []nativeValue {
	switch n.Name {
	case "+":
		left, right := r.eval(n.X, env), r.eval(n.Y, env)
		if v, ok := joinMaps(left, right); ok {
			return []nativeValue{v}
		}
		a, okA := texts(left)
		b, okB := texts(right)
		if len(a) == 0 && len(b) == 0 {
			if isNumber(left) && isNumber(right) {
				return []nativeValue{{k: nNum}}
			}
			if !isText(left) && !isText(right) {
				return unknownValue
			}
		}
		if len(a)*len(b) > nativeMaxTexts {
			return strs(nil, false)
		}
		return strs(product(a, b), okA && okB)
	case "-", "*", "/", "%":
		return []nativeValue{{k: nNum}}
	case "==", "!=", "===", "!==", "<", ">", "<=", ">=", "&&", "||", "in":
		return []nativeValue{{k: nBool}}
	}
	return unknownValue
}

func isNumber(vs []nativeValue) bool { return allTypes(vs, extract.PropNumber) }
func isText(vs []nativeValue) bool   { return allTypes(vs, extract.PropString) }

func allTypes(vs []nativeValue, t extract.PropType) bool {
	return len(vs) > 0 && !slices.ContainsFunc(vs, func(v nativeValue) bool { return valueType(v) != t })
}

func (r *nativeReader) entry(k, v *code.Node, env *nativeEnv) nativeEntry {
	return nativeEntry{keys: r.keys(k, env), vals: func() []nativeValue { return r.eval(v, env) }}
}

func (r *nativeReader) keys(k *code.Node, env *nativeEnv) []string {
	vs := r.eval(k, env)
	for i, v := range vs {
		if v.k == nCase { // [Key: Any], where the SDK gets the key's raw value
			vs = slices.Clone(vs)
			if n := r.nameOf(v); len(n) == 1 {
				vs[i] = n[0]
			}
		}
	}
	ss, all := texts(vs)
	if !all {
		ss = append(ss, "["+shownText(k.Scope.File.Path, shortText(k), nil)+"]")
	}
	return ss
}

func shortText(n *code.Node) string {
	s := strings.Join(strings.Fields(n.Source()), " ")
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	return s
}

// joinMaps is left + right when both are maps, or a map and a pair or pairs.
func joinMaps(left, right []nativeValue) (nativeValue, bool) {
	out := nativeValue{k: nMap}
	maps := 0
	for _, vs := range [][]nativeValue{left, right} {
		for _, v := range vs {
			switch v.k {
			case nMap, nPair:
				out.entries = append(out.entries, v.entries...)
				out.open = out.open || v.open
				maps++
			case nList:
				for _, i := range v.items {
					if i.k != nPair {
						return out, false
					}
					out.entries = append(out.entries, i.entries...)
				}
				out.open = out.open || v.open
			case nNull:
			default:
				out.open = true
			}
		}
	}
	return out, maps > 0
}

// truth is whether n can hold, and whether it can not.
func (r *nativeReader) truth(n *code.Node, env *nativeEnv) (yes, no bool) {
	r.soft++
	defer func() { r.soft-- }()
	return r.holds(n, env)
}

func (r *nativeReader) holds(n *code.Node, env *nativeEnv) (yes, no bool) {
	if n == nil {
		return true, true
	}
	known := func(vs []nativeValue) (null, value bool) {
		for _, v := range vs {
			null = null || v.k == nNull || v.k == nSome
			value = value || v.k != nNull
		}
		return null, value
	}
	switch n.Kind {
	case code.Bool:
		return n.Name == "true", n.Name == "false"
	case code.Not:
		yes, no = r.holds(n.X, env)
		return no, yes
	case code.Cond:
		yes = true
		for _, k := range n.Kids {
			y, f := r.holds(k, env)
			yes, no = yes && y, no || f
		}
		return yes, no
	case code.Bind:
		null, value := known(r.eval(n.X, env))
		return value, null
	case code.CasePattern:
		return r.matches(n, r.eval(n.X, env))
	case code.Ident, code.Member:
		for _, v := range r.eval(n, env) {
			yes, no = yes || v.k != nBool || v.s != "false", no || v.k != nBool || v.s != "true"
		}
		return yes, no
	case code.Call:
		if n.X != nil && n.X.Kind == code.Member && (n.X.Name == "isNullOrEmpty" || n.X.Name == "isNullOrBlank" || n.X.Name == "isNotEmpty" || n.X.Name == "isEmpty" || n.X.Name == "isBlank" || n.X.Name == "isNotBlank") {
			ss, all := texts(r.eval(n.X.X, env))
			null, _ := known(r.eval(n.X.X, env))
			empty, full := null || !all, !all
			for _, s := range ss {
				empty, full = empty || strings.TrimSpace(s) == "", full || strings.TrimSpace(s) != ""
			}
			if strings.HasPrefix(n.X.Name, "isNot") {
				return full, empty
			}
			return empty, full
		}
	case code.Binary:
		switch n.Name {
		case "&&":
			a, na := r.holds(n.X, env)
			b, nb := r.holds(n.Y, env)
			return a && b, na || nb
		case "||":
			a, na := r.holds(n.X, env)
			b, nb := r.holds(n.Y, env)
			return a || b, na && nb
		case "==", "!=", "===", "!==":
			left, right := r.eval(n.X, env), r.eval(n.Y, env)
			for _, a := range left {
				for _, b := range right {
					same, sure := equal(a, b)
					yes, no = yes || same || !sure, no || !same || !sure
				}
			}
			if len(left) == 0 || len(right) == 0 {
				yes, no = true, true
			}
			if n.Name[0] == '!' {
				return no, yes
			}
			return yes, no
		}
	}
	return true, true
}

// equal compares two values; sure is false when that takes running the app.
func equal(a, b nativeValue) (same, sure bool) {
	if a.k == nSome || b.k == nSome || a.k == nNum || b.k == nNum {
		return false, false
	}
	if a.k != b.k {
		return false, true
	}
	switch a.k {
	case nNull:
		return true, true
	case nStr:
		return a.s == b.s, true
	case nBool:
		return a.s == b.s, a.s != "" && b.s != ""
	case nCase:
		if a.c == b.c {
			return true, len(a.args) == 0
		}
		return false, true
	case nObj:
		if a.t.Kind == "object" || a.t != b.t {
			return a.t == b.t, true
		}
	}
	return false, false
}

// chosen are the branches of a switch its subject can take.
func (r *nativeReader) chosen(n *code.Node, env *nativeEnv) []code.Case {
	r.soft++
	defer func() { r.soft-- }()
	if n.X == nil { // when { a == b -> }
		var out []code.Case
		for _, c := range n.Cases {
			yes, no := c.Else, !c.Else
			for _, p := range c.Pats {
				y, f := r.holds(p, env)
				yes, no = yes || y, no && f
			}
			if yes {
				out = append(out, c)
			}
			if !no {
				break
			}
		}
		return out
	}
	taken := make([]bool, len(n.Cases))
	subject := r.eval(n.X, env)
	if len(subject) == 0 {
		subject = unknownValue
	}
	for _, v := range subject {
		for i, c := range n.Cases {
			yes, no := c.Else, !c.Else
			for _, p := range c.Pats {
				y, f := r.matches(p, []nativeValue{v})
				yes, no = yes || y, no && f
			}
			if c.If != nil {
				y, f := r.holds(c.If, env)
				yes, no = yes && y, no || f
			}
			if yes {
				taken[i] = true
			}
			if !no {
				break
			}
		}
	}
	var out []code.Case
	for i, c := range n.Cases {
		if taken[i] {
			out = append(out, c)
		}
	}
	return out
}

// fromPair is what the pattern p of a pair calls name, in vs.
func (r *nativeReader) fromPair(vs []nativeValue, p *code.Node, name string) ([]nativeValue, bool) {
	for i, k := range p.Kids {
		var part []nativeValue
		for _, v := range vs {
			part = add(part, r.part(v, i)...)
		}
		if name != "" && p.Names[i] == name {
			return part, true
		}
		if at := slices.Index(k.Names, name); at >= 0 && k.Kind == code.CasePattern {
			return r.payload(part, k, at), true
		}
	}
	return nil, false
}

// matches is whether one of vs can, and can not, match the pattern p.
func (r *nativeReader) matches(p *code.Node, vs []nativeValue) (yes, no bool) {
	for _, v := range vs {
		y, f := true, true
		switch {
		case p.Kind == code.Ident && p.Name == "_":
			f = false
		case v.k == nSome && v.t == nil:
		case p.Kind == code.Tuple:
			if v.k == nPair && len(v.items) == len(p.Kids) {
				f = false
				for i, k := range p.Kids {
					ky, kf := r.matches(k, spread(v.items[i]))
					y, f = y && ky, f || kf
				}
			}
		case p.Kind == code.IsType:
			if t := r.x.typeOf(p.Type, p.Scope); t != nil && v.t != nil {
				is := r.x.isA(v.t, t)
				y, f = is || v.k == nSome && r.x.isA(t, v.t), !is
			}
			if p.Name == "!" {
				y, f = f, y
			}
		case p.Kind == code.CasePattern:
			if v.k == nCase {
				y, f = v.c.Name == p.Name, v.c.Name != p.Name
			}
		case v.k == nSome:
		default:
			env := (*nativeEnv)(nil)
			if v.t != nil && p.Kind == code.Ident { // A, in when (this) of an enum
				if c := r.x.caseOf(v.t, p.Name); c != nil {
					y, f = v.c == c, v.c != c
					break
				}
			}
			for _, w := range r.eval(p, env) {
				same, sure := equal(v, w)
				if w.k == nType && w.t != nil && v.t != nil { // case Buy.self
					same, sure = r.x.isA(v.t, w.t), true
				}
				y, f = same || !sure, !same || !sure
			}
		}
		yes, no = yes || y, no || f
	}
	return yes, no
}

// thisOf is the object n's code is in.
func (r *nativeReader) thisOf(n *code.Node, env *nativeEnv) []nativeValue {
	if n.Name == "" {
		if recv, ok := r.receiver(n, env); ok {
			return recv
		}
	}
	if fn := outerFunc(n); fn != nil {
		if e := env.of(fn); e != nil && e.this != nil {
			return e.this
		}
		if fn.Recv != "" {
			r.free(fn, -1, false)
			return r.some(fn.Recv, n.Scope)
		}
	}
	return r.self(n, env)
}

// self is the object of the type n is written in.
func (r *nativeReader) self(n *code.Node, env *nativeEnv) []nativeValue {
	t := r.x.home(n.Scope)
	for e := env; e != nil; e = e.up {
		for _, v := range e.this {
			if v.t != nil && r.x.isA(v.t, t) {
				return e.this
			}
		}
	}
	if t == nil {
		return unknownValue
	}
	if t.Kind == "object" {
		return []nativeValue{{k: nObj, t: t}}
	}
	if n.Scope.Func != nil && n.Scope.Func.Static && t.File.Swift {
		return []nativeValue{{k: nType, t: t}}
	}
	return []nativeValue{{t: t, typ: t.Name, scope: n.Scope, own: true}}
}

// outerFunc is the function n is in that isn't a lambda.
func outerFunc(n *code.Node) *code.Func {
	for p := n; p != nil; p = p.Parent {
		if p.Kind == code.LocalFunc {
			return p.Func
		}
	}
	return n.Scope.Func
}

// receiver is what this means in the lambda n is in, for one that is called on
// something: x.apply { }, with(x) { }.
func (r *nativeReader) receiver(n *code.Node, env *nativeEnv) ([]nativeValue, bool) {
	for l := n.Parent; l != nil; l = l.Parent {
		if l.Kind == code.LocalFunc {
			return nil, false
		}
		if l.Kind != code.Lambda || n.Scope.File.Swift {
			continue
		}
		if on := calledOn(l); on != nil {
			return r.eval(on, env), true
		}
	}
	return nil, false
}

// calledOn is what the lambda l is called on, for the library's functions that
// do so.
func calledOn(l *code.Node) *code.Node {
	c := l.Parent
	if c == nil || c.Kind != code.Call || c.X == l || c.X == nil {
		return nil
	}
	switch name := calledName(c); {
	case c.X.Kind == code.Member && (name == "apply" || name == "run"):
		return c.X.X
	case c.X.Kind == code.Ident && name == "with" && len(c.Args) == 2:
		return c.Args[0].X
	}
	return nil
}

func eachOf(name string) bool {
	switch name {
	case "forEach", "onEach", "map", "mapNotNull", "filter", "filterNot", "any", "all", "none", "first", "firstOrNull", "find", "associate", "associateBy", "associateWith",
		"flatMap", "compactMap", "sortedBy", "groupBy", "fastForEach", "fastMap", "forEachIndexed", "mapIndexed", "contains", "fastForEachIndexed", "joinToString", "firstNotNullOfOrNull":
		return true
	}
	return false
}

// lookup is what name means at n, or nil for something the app doesn't declare.
// For a call, functions come before properties and all of a name's overloads are
// given.
func (r *nativeReader) lookup(n *code.Node, name string, env *nativeEnv, call bool) []nativeValue {
	if vs, ok := r.local(n, name, env, call); ok {
		return vs
	}
	fn := n.Scope.Func
	if fn != nil {
		if vs, ok := r.param(fn, name, env, n.Scope); ok {
			return vs
		}
	}
	for l := n.Parent; l != nil; l = l.Parent { // in x.apply { }
		if on := calledOn(l); l.Kind == code.Lambda && on != nil {
			if vs := r.on(func() []nativeValue { return r.eval(on, env) }, name, n, env, call); vs != nil {
				return vs
			}
		}
	}
	if outer := outerFunc(n); outer != nil && outer.Recv != "" {
		this := &code.Node{Kind: code.This, Parent: n.Parent, Scope: n.Scope}
		if vs := r.on(func() []nativeValue { return r.thisOf(this, env) }, name, n, env, call); vs != nil {
			return vs
		}
	}
	for t := r.x.home(n.Scope); t != nil; t = t.Outer {
		if t.At != nil && !r.has(t, name, call) { // object : Listener { }, in code that can declare name
			return r.lookup(t.At, name, env, call)
		}
		if fn == nil || fn.Owner != t || !fn.Ctor {
			if n.Scope.Prop != nil && n.Scope.Func == nil || fn == nil {
				if len(t.Ctors) > 0 && !n.Scope.File.Swift { // val x = param
					if vs, ok := r.param(t.Ctors[0], name, r.madeWith(t, env), n.Scope); ok {
						return vs
					}
				}
			}
		}
		on := []nativeValue{{t: t, typ: t.Name, scope: n.Scope, own: true}}
		if !r.has(t, name, call) {
			if vs := r.extension(on[0], name, n, call); vs != nil {
				return vs
			}
			if t.Kind == "enum" && t.File.Swift && (name == "rawValue" || name == "allCases") {
				return r.library(r.enumSelf(n, t, name, env), name, env)
			}
			continue
		}
		for e := env; e != nil; e = e.up {
			if i := slices.IndexFunc(e.this, func(v nativeValue) bool { return v.t != nil && r.x.isA(v.t, t) }); i >= 0 {
				on = e.this
				break
			}
		}
		if t.Kind == "object" && on[0].own {
			on = []nativeValue{{k: nObj, t: t}}
		}
		var out []nativeValue
		for _, v := range on {
			out = add(out, r.memberOf(v, name, n, env, call)...)
		}
		if out != nil {
			return out
		}
	}
	return r.global(n, name, env, call)
}

// enumSelf is what self is for rawValue in the enum t, or t for allCases.
func (r *nativeReader) enumSelf(n *code.Node, t *code.Type, name string, env *nativeEnv) nativeValue {
	if name == "allCases" {
		return nativeValue{k: nType, t: t}
	}
	for e := env; e != nil; e = e.up {
		if len(e.this) == 1 && e.this[0].t == t {
			return e.this[0]
		}
	}
	return nativeValue{t: t, typ: t.Name, scope: n.Scope, own: true}
}

// on is the member name of what it gives, nil when it has none. What was come
// across to find that out doesn't count then.
func (r *nativeReader) on(it func() []nativeValue, name string, n *code.Node, env *nativeEnv, call bool) []nativeValue {
	frees := r.frees
	r.frees = slices.Clone(frees)
	var out []nativeValue
	for _, v := range it() {
		if vs := r.memberOf(v, name, n, env, call); vs != nil {
			out = add(out, vs...)
		}
	}
	if out == nil {
		r.frees = frees
	}
	return out
}

// madeWith is env when it has what t's constructor got, and what the object code
// is in was made with otherwise.
func (r *nativeReader) madeWith(t *code.Type, env *nativeEnv) *nativeEnv {
	if env.of(t.Ctors[0]) != nil {
		return env
	}
	for e := env; e != nil; e = e.up {
		for _, v := range e.this {
			if v.t != nil && r.x.isA(v.t, t) {
				if c := r.made(v, t); c != nil {
					return c
				}
			}
		}
	}
	return env
}

// has reports whether t or a supertype declares name.
func (r *nativeReader) has(t *code.Type, name string, call bool) bool {
	return r.x.propOf(t, name, 0) != nil || r.x.caseOf(t, name) != nil || len(r.x.funcsOf(t, name, 0)) > 0 || swiftField(t, name) >= 0
}

// local is name when a block, lambda or loop around n declares it.
func (r *nativeReader) local(n *code.Node, name string, env *nativeEnv, call bool) ([]nativeValue, bool) {
	child := n
	for p := n.Parent; p != nil; child, p = p, p.Parent {
		switch p.Kind {
		case code.Block:
			for i := len(p.Kids) - 1; i >= 0; i-- {
				s := p.Kids[i]
				if s.Kind == code.LocalFunc && s.Func.Name == name {
					return []nativeValue{{k: nFunc, f: s.Func, env: env}}, true
				}
				if s.Start >= child.Start {
					continue
				}
				if s.Kind == code.Var {
					if at := slices.Index(s.Names, name); at >= 0 {
						return r.variable(p, s, at, name, n, env), true
					}
				}
				if s.Kind == code.Cond { // guard let
					if vs, ok := r.bound(s, name, env); ok {
						return vs, true
					}
				}
			}
		case code.If:
			if child == p.Y {
				if vs, ok := r.bound(p.X, name, env); ok {
					return vs, true
				}
			}
		case code.Cond:
			for _, k := range p.Kids {
				if k == child {
					break
				}
				if vs, ok := r.bound(k, name, env); ok {
					return vs, true
				}
			}
		case code.Switch:
			for _, c := range p.Cases {
				if c.Body != child {
					continue
				}
				if p.Name == name && name != "" {
					return r.eval(p.X, env), true
				}
				for _, q := range c.Pats {
					if q.Kind == code.CasePattern {
						if at := slices.Index(q.Names, name); at >= 0 {
							return r.payload(r.eval(p.X, env), q, at), true
						}
					}
					if q.Kind == code.Tuple { // case (.a(let x), let y)
						if vs, ok := r.fromPair(r.eval(p.X, env), q, name); ok {
							return vs, true
						}
					}
				}
				if p.X != nil && p.X.Kind == code.Ident && p.X.Name == name { // when (name) { "a" -> track(name) }
					var out []nativeValue
					for _, q := range c.Pats {
						if q.Kind == code.Str || q.Kind == code.Member || q.Kind == code.Ident {
							out = add(out, r.eval(q, env)...)
						}
					}
					if _, all := texts(out); all {
						r.soft++
						vs := r.eval(p.X, env)
						r.soft--
						if len(vs) != 1 || vs[0].k == nSome {
							return out, true
						}
					}
				}
			}
		case code.For:
			if child == p.Y {
				if at := slices.Index(p.Names, name); at >= 0 {
					var out []nativeValue
					whole := -1
					if p.Taken {
						whole = at
					}
					vs := r.queued(p.X, whole, 0)
					if vs == nil {
						vs = r.items(r.eval(p.X, env))
					}
					for _, v := range vs {
						if p.Taken {
							out = add(out, r.part(v, at)...)
						} else {
							out = add(out, v)
						}
					}
					return out, true
				}
			}
		case code.Lambda, code.LocalFunc:
			if vs, ok := r.param(p.Func, name, env, n.Scope); ok {
				return vs, true
			}
		}
	}
	return nil, false
}

// bound is name's value when the condition c gives it one.
func (r *nativeReader) bound(c *code.Node, name string, env *nativeEnv) ([]nativeValue, bool) {
	switch {
	case c == nil:
	case c.Kind == code.Cond:
		for i := len(c.Kids) - 1; i >= 0; i-- {
			if vs, ok := r.bound(c.Kids[i], name, env); ok {
				return vs, true
			}
		}
	case c.Kind == code.Bind && slices.Contains(c.Names, name):
		return notNull(r.eval(c.X, env)), true
	case c.Kind == code.CasePattern:
		if at := slices.Index(c.Names, name); at >= 0 {
			return r.payload(r.eval(c.X, env), c, at), true
		}
	}
	return nil, false
}

func notNull(vs []nativeValue) []nativeValue {
	return slices.DeleteFunc(slices.Clone(vs), func(v nativeValue) bool { return v.k == nNull })
}

// payload is the value at of each of vs that is the case p.
func (r *nativeReader) payload(vs []nativeValue, p *code.Node, at int) []nativeValue {
	var out []nativeValue
	for _, v := range vs {
		switch {
		case v.k == nCase && v.c.Name == p.Name:
			if at < len(v.args) {
				out = add(out, r.eval(v.args[at].X, v.env)...)
			} else if at < len(v.c.Params) {
				out = add(out, r.some(v.c.Params[at].Type, &code.Scope{File: v.t.File, Type: v.t})...)
			}
		case v.k == nCase:
		case v.t != nil:
			if c := r.x.caseOf(v.t, p.Name); c != nil && at < len(c.Params) {
				out = add(out, r.some(c.Params[at].Type, &code.Scope{File: v.t.File, Type: v.t})...)
				break
			}
			out = append(out, nativeValue{})
		default:
			out = append(out, nativeValue{})
		}
	}
	return out
}

// variable is the value of name, declared by v in block, where n reads it.
func (r *nativeReader) variable(block, v *code.Node, at int, name string, n *code.Node, env *nativeEnv) []nativeValue {
	var out []nativeValue
	if v.X != nil {
		out = r.eval(v.X, env)
		if v.Name == "by" {
			out = r.delegated(v.X, out, env)
		}
		if v.Taken {
			whole := out
			out = nil
			for _, w := range whole {
				out = add(out, r.part(w, at)...)
			}
		}
	}
	out = r.typed(out, v.Type, v.Scope)
	if v.X == nil && v.Type != "" && !v.Mutable && v.Scope.File.Swift || v.X == nil || v.Mutable {
		var set []nativeValue
		assigned := false
		code.Walk(block, func(a *code.Node) bool {
			if a.Kind == code.Assign && a.Name == "=" && a.X != nil && a.X.Kind == code.Ident && a.X.Name == name && !(a.Start <= n.Start && n.End <= a.End) {
				set, assigned = add(set, r.eval(a.Y, env)...), true
			}
			return true
		})
		if assigned {
			if len(out) == 1 && (out[0].k == nNull || out[0].k == nStr && out[0].s == "") {
				out = nil // var n = "", to be set
			}
			out = add(out, r.typed(set, v.Type, v.Scope)...)
		}
	}
	if len(out) == 0 {
		return r.some(v.Type, v.Scope)
	}
	return r.filled(block, out, name, v.Start, n, env)
}

// filled adds what's put in a map or list after it was made: p["k"] = v,
// p.put("k", v).
func (r *nativeReader) filled(block *code.Node, vs []nativeValue, name string, from uint, n *code.Node, env *nativeEnv) []nativeValue {
	at := slices.IndexFunc(vs, func(v nativeValue) bool { return v.k == nMap || v.k == nList })
	if at < 0 {
		return vs
	}
	is := func(m *code.Node) bool {
		return m != nil && (m.Kind == code.Ident && m.Name == name || m.Kind == code.Member && m.X != nil && m.X.Kind == code.This && m.Name == name)
	}
	v := vs[at]
	changed := false
	code.Walk(block, func(s *code.Node) bool {
		if s.Start < from || s.Start >= n.Start || s.Kind == code.LocalFunc {
			return s.Start < n.Start && s.Kind != code.LocalFunc
		}
		changed = r.put(&v, s, is, env) || changed
		return true
	})
	if !changed {
		return vs
	}
	vs = slices.Clone(vs)
	vs[at] = v
	return vs
}

// put adds to v what the statement s puts in it. is says which expression v is.
func (r *nativeReader) put(v *nativeValue, s *code.Node, is func(*code.Node) bool, env *nativeEnv) bool {
	entries := func(more ...nativeEntry) bool {
		v.entries = append(v.entries[:len(v.entries):len(v.entries)], more...)
		return true
	}
	join := func(x *code.Node) bool {
		if m, ok := joinMaps([]nativeValue{{k: nMap}}, r.eval(x, env)); ok {
			v.open = v.open || m.open
			return entries(m.entries...)
		}
		return false
	}
	switch s.Kind {
	case code.Assign:
		if s.X != nil && s.X.Kind == code.Index && is(s.X.X) && len(s.X.Args) == 1 {
			if v.k == nMap {
				return entries(r.entry(s.X.Args[0].X, s.Y, env))
			}
		} else if s.Name == "+=" && is(s.X) {
			if v.k == nMap {
				return join(s.Y)
			}
			v.items = append(v.items[:len(v.items):len(v.items)], r.items(r.eval(s.Y, env))...)
			return true
		}
	case code.Call:
		if s.X == nil || s.X.Kind != code.Member || !is(s.X.X) {
			return false
		}
		switch s.X.Name {
		case "put", "set", "putIfAbsent":
			if len(s.Args) == 2 && v.k == nMap {
				return entries(r.entry(s.Args[0].X, s.Args[1].X, env))
			}
		case "updateValue":
			if len(s.Args) == 2 {
				return entries(r.entry(s.Args[1].X, s.Args[0].X, env))
			}
		case "putAll", "merge", "plusAssign":
			if len(s.Args) > 0 && v.k == nMap {
				return join(s.Args[0].X)
			}
		case "add", "append":
			if len(s.Args) == 1 && v.k == nList {
				v.items = append(v.items[:len(v.items):len(v.items)], r.eval(s.Args[0].X, env)...)
				return true
			}
		case "addAll":
			if len(s.Args) == 1 && v.k == nList {
				v.items = append(v.items[:len(v.items):len(v.items)], r.items(r.eval(s.Args[0].X, env))...)
				return true
			}
		}
	}
	return false
}

// part is v's component at: of a pair, a data class or a list.
func (r *nativeReader) part(v nativeValue, at int) []nativeValue {
	switch {
	case (v.k == nPair || v.k == nList) && at < len(v.items):
		return spread(v.items[at])
	case (v.k == nObj || v.k == nSome) && v.t != nil && len(v.t.Ctors) > 0 && at < len(v.t.Ctors[0].Params):
		return r.memberOf(v, v.t.Ctors[0].Params[at].Name, nil, nil, false)
	}
	return unknownValue
}

// items are what a loop over vs goes over.
func (r *nativeReader) items(vs []nativeValue) []nativeValue {
	var out []nativeValue
	for _, v := range vs {
		switch v.k {
		case nList:
			for _, i := range v.items {
				out = add(out, spread(i)...)
			}
			if v.open {
				out = append(out, nativeValue{})
			}
		case nMap:
			for _, e := range v.entries {
				ks, _ := strings.CutPrefix(strings.Join(e.keys, ""), "[")
				k := nativeValue{k: nStr, s: ks}
				if len(e.keys) != 1 || strings.HasPrefix(e.keys[0], "[") {
					k = nativeValue{}
				}
				val := nativeValue{}
				if w := e.vals(); len(w) == 1 {
					val = w[0]
				}
				out = append(out, nativeValue{k: nPair, items: []nativeValue{k, val}, entries: []nativeEntry{e}})
			}
		case nNull:
		default:
			args := code.TypeArgs(v.typ)
			if len(args) > 0 {
				out = add(out, r.some(args[len(args)-1], v.scope)...)
			} else {
				out = append(out, nativeValue{})
			}
		}
	}
	return out
}

// param is fn's parameter name, if it has one: what its caller gives it, or a
// value that depends on the caller.
func (r *nativeReader) param(fn *code.Func, name string, env *nativeEnv, s *code.Scope) ([]nativeValue, bool) {
	at, part := -1, -1
	for i, p := range fn.Params {
		if p.Name == name {
			at = i
		} else if strings.HasPrefix(p.Name, "(") {
			if j := slices.Index(strings.Split(strings.Trim(p.Name, "()"), ","), name); j >= 0 {
				at, part = i, j
			}
		}
	}
	implicit := false
	if at < 0 && fn.Lambda != nil && fn.Lambda.Kind == code.Lambda && len(fn.Params) == 0 {
		if name == "it" && !s.File.Swift {
			at, implicit = 0, true
		} else if n, err := strconv.Atoi(strings.TrimPrefix(name, "$")); err == nil && strings.HasPrefix(name, "$") {
			at, implicit = n, true
		}
	}
	if at < 0 {
		return nil, false
	}
	var vs []nativeValue
	var def code.Param
	if !implicit {
		def = fn.Params[at]
	}
	e := env.of(fn)
	if e == nil {
		e = r.levels[fn]
	}
	switch {
	case e != nil && e.vals != nil:
		if at < len(e.vals) {
			vs = spread(e.vals[at])
		} else {
			vs = unknownValue
		}
	case e != nil && !implicit:
		vs = r.argument(fn, at, e)
	case e != nil:
		if at < len(e.args) {
			vs = r.eval(e.args[at].X, e.argEnv)
		} else {
			vs = unknownValue
		}
	default:
		if fn.Lambda != nil && fn.Lambda.Kind == code.Lambda {
			if own, ok := r.given(fn.Lambda, at, part, env); ok {
				if implicit && name == "it" && own == nil {
					return nil, false // a lambda that has no it
				}
				vs = own
				break
			}
		}
		r.free(fn, at, false)
		vs = r.some(def.Type, r.scopeOf(fn))
		if def.Vararg {
			vs = []nativeValue{{k: nList, open: true}}
		}
		if vs[0].typ == "" && vs[0].k == nSome && fn.Lambda != nil {
			vs = r.lambdaType(fn.Lambda, at)
		}
	}
	vs = r.typed(vs, def.Type, r.scopeOf(fn))
	if e != nil && e == r.levels[fn] {
		vs = r.pick(nativeGiven{fn, at}, vs)
	}
	if part >= 0 {
		whole := vs
		vs = nil
		for _, w := range whole {
			vs = add(vs, r.part(w, part)...)
		}
	}
	return vs, true
}

func (r *nativeReader) scopeOf(fn *code.Func) *code.Scope {
	if fn.Lambda != nil && fn.Lambda.Scope != nil {
		return fn.Lambda.Scope
	}
	return &code.Scope{File: fn.File, Type: fn.Owner, Func: fn}
}

// lambdaType is the type of lambda l's parameter at, from what l is given to.
func (r *nativeReader) lambdaType(l *code.Node, at int) []nativeValue {
	c := l.Parent
	if c == nil {
		return unknownValue
	}
	typ, s := "", l.Scope
	switch {
	case c.Kind == code.Call && c.X != l:
		f, i := r.argTarget(c, l)
		if f == nil {
			return unknownValue
		}
		typ, s = f.Params[i].Type, r.scopeOf(f)
	case c.Kind == code.Var:
		typ = c.Type
	default:
		return unknownValue
	}
	if a := funcTypeParams(typ); at < len(a) {
		return r.some(a[at], s)
	}
	return unknownValue
}

// funcTypeParams are the parameter types of `(A, b: B) -> C`.
func funcTypeParams(t string) []string {
	i := strings.LastIndex(t, "->")
	if i < 0 {
		return nil
	}
	t = strings.TrimSpace(t[:i])
	t = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(t), "throws"), "async"))
	from := strings.IndexByte(t, '(')
	if from < 0 || !strings.HasSuffix(t, ")") {
		return nil
	}
	for strings.HasPrefix(t[from:], "((") {
		from++
	}
	args := code.TypeArgs("x<" + strings.Trim(t[from:], "()") + ">")
	for i, a := range args {
		if _, typ, ok := strings.Cut(a, ": "); ok {
			args[i] = typ
		}
	}
	return args
}

// given is parameter at of a lambda one of the library's functions calls: what
// let or forEach passes it. A nil result means it takes no parameter. Only part of
// what a queue holds pairs of needs to be known, if part isn't -1.
func (r *nativeReader) given(l *code.Node, at, part int, env *nativeEnv) ([]nativeValue, bool) {
	c := l.Parent
	if c == nil || c.Kind != code.Call || c.X == l || c.X == nil {
		return nil, false
	}
	name := calledName(c)
	if !l.Scope.File.Swift && r.withoutIt(c, l, name, env) {
		return nil, true
	}
	if c.X.Kind == code.Member && c.X.X != nil {
		switch name {
		case "consumeEach", "collect", "collectLatest", "onEach", "sink":
			if vs := r.queued(c.X.X, part, 0); vs != nil {
				return vs, at == 0
			}
		}
		switch {
		case name == "let" || name == "also" || name == "takeIf" || name == "takeUnless":
			return notNull(r.eval(c.X.X, env)), at == 0
		case name == "apply" || name == "run":
			return nil, true
		case eachOf(name):
			if fs := r.callees(c, env); len(fs) > 0 {
				return nil, false // the app's own
			}
			if strings.HasSuffix(name, "Indexed") {
				if at == 0 {
					return []nativeValue{{k: nNum}}, true
				}
				at--
			}
			on := r.eval(c.X.X, env)
			if l.Scope.File.Swift && (name == "map" || name == "flatMap") && !slices.ContainsFunc(on, func(v nativeValue) bool {
				return v.k == nList || v.k == nMap || strings.HasPrefix(v.typ, "[") || strings.HasPrefix(v.typ, "Set<")
			}) {
				return notNull(on), at == 0 // an optional's
			}
			vs := r.items(on)
			if at == 0 {
				return vs, true
			}
			if at == 1 { // map.forEach { (k, v) -> }
				var out []nativeValue
				for _, v := range vs {
					out = add(out, r.part(v, 1)...)
				}
				return out, true
			}
		}
		return nil, false
	}
	switch name {
	case "with", "buildMap", "buildList", "remember", "lazy":
		return nil, true
	case "items", "itemsIndexed", "ForEach":
		if len(c.Args) > 1 && c.Args[0].X != l && len(r.callees(c, env)) == 0 {
			if name == "itemsIndexed" {
				if at == 0 {
					return []nativeValue{{k: nNum}}, true
				}
				at--
			}
			return r.items(r.eval(c.Args[0].X, env)), at == 0
		}
	}
	return nil, false
}

// queued is what the app puts in n, a channel, a flow or a subject one of its
// properties holds, or nil when n isn't one.
func (r *nativeReader) queued(n *code.Node, part, depth int) []nativeValue {
	for n != nil && n.Kind == code.Call && n.X != nil && n.X.Kind == code.Member { // events.receiveAsFlow()
		n = n.X.X
	}
	if n == nil || depth > 3 {
		return nil
	}
	var out []nativeValue
	for _, p := range r.propsAt(n) {
		if p.Value == nil || p.Value.Kind != code.Call {
			if p.Value != nil {
				out = add(out, r.queued(p.Value, part, depth+1)...)
			}
			continue
		}
		switch calledName(p.Value) {
		case "Channel", "MutableSharedFlow", "PassthroughSubject":
		default:
			if p.Value.X.Kind == code.Member { // val events = _events.asSharedFlow()
				out = add(out, r.queued(p.Value, part, depth+1)...)
			}
			continue
		}
		for _, sent := range r.sent(p) {
			if pair := pairOf(sent); part >= 0 && part < len(pair) {
				items := make([]nativeValue, len(pair))
				items[part] = r.one(pair[part], nil)
				out = append(out, nativeValue{k: nPair, items: items})
				continue
			}
			out = add(out, r.eval(sent, nil)...)
		}
	}
	return out
}

// pairOf are the parts of n when it's written as a pair.
func pairOf(n *code.Node) []*code.Node {
	switch {
	case n.Kind == code.Pair:
		return []*code.Node{n.X, n.Y}
	case n.Kind == code.Call && n.X != nil && n.X.Kind == code.Ident && n.X.Name == "Pair" && len(n.Args) == 2:
		return []*code.Node{n.Args[0].X, n.Args[1].X}
	}
	return nil
}

// sent are the values put in the channel, flow or subject p holds.
func (r *nativeReader) sent(p *code.Prop) []*code.Node {
	if r.sends == nil {
		r.sends = map[*code.Prop][]*code.Node{}
		for _, name := range []string{"trySend", "trySendBlocking", "send", "tryEmit", "emit"} {
			for _, c := range r.x.calls[name] {
				if c.X.Kind != code.Member || c.X.X == nil || len(c.Args) != 1 {
					continue
				}
				for _, to := range r.propsAt(c.X.X) {
					r.sends[to] = append(r.sends[to], c.Args[0].X)
				}
			}
		}
	}
	return r.sends[p]
}

// kotlinNoIt are the functions of Kotlin's, Android's and Compose's that take a
// lambda without a parameter.
var kotlinNoIt = map[string]bool{
	"launch": true, "async": true, "withContext": true, "runBlocking": true, "coroutineScope": true, "supervisorScope": true,
	"withTimeout": true, "withTimeoutOrNull": true, "launchWhenCreated": true, "launchWhenStarted": true, "launchWhenResumed": true,
	"repeatOnLifecycle": true, "launchAndRepeatWithViewLifecycle": true, "runCatching": true, "synchronized": true, "withLock": true, "with": true, "lazy": true, "thread": true,
	"buildMap": true, "buildList": true, "buildSet": true, "buildString": true, "buildJsonObject": true, "flow": true, "channelFlow": true, "callbackFlow": true,
	"post": true, "postDelayed": true, "runOnUiThread": true, "execute": true,
	"remember": true, "rememberSaveable": true, "LaunchedEffect": true, "DisposableEffect": true, "SideEffect": true, "derivedStateOf": true, "clickable": true,
}

// withoutIt reports whether l, a lambda c is given, has no `it`: one inside it
// is that of a lambda around it.
func (r *nativeReader) withoutIt(c, l *code.Node, name string, env *nativeEnv) bool {
	fs := r.callees(c, env)
	if len(fs) == 0 {
		return kotlinNoIt[name]
	}
	for _, v := range fs {
		if v.f == nil {
			return false
		}
		as := match(v.f, c.Args)
		at := slices.IndexFunc(as, func(is []int) bool {
			return slices.ContainsFunc(is, func(i int) bool { return c.Args[i].X == l })
		})
		if at < 0 {
			return false
		}
		typ := v.f.Params[at].Type
		if i := strings.LastIndex(typ, "()"); i < 0 || !strings.HasPrefix(strings.TrimSpace(typ[i+2:]), "->") {
			return false
		}
	}
	return true
}

// argument is what fn's parameter at was called with.
func (r *nativeReader) argument(fn *code.Func, at int, e *nativeEnv) []nativeValue {
	p := fn.Params[at]
	as := match(fn, e.args)
	if as == nil {
		return r.some(p.Type, r.scopeOf(fn))
	}
	if p.Vararg {
		v := nativeValue{k: nList}
		for _, i := range as[at] {
			w := r.eval(e.args[i].X, e.argEnv)
			if e.args[i].Spread {
				for _, l := range w {
					v.items, v.open = append(v.items, l.items...), v.open || l.open || l.k != nList
				}
				continue
			}
			v.items = append(v.items, w...)
		}
		return []nativeValue{v}
	}
	if len(as[at]) > 0 {
		a := e.args[as[at][0]]
		return r.typed(r.expecting(a.X, p.Type, r.scopeOf(fn), e.argEnv), p.Type, r.scopeOf(fn))
	}
	if p.Default != nil {
		return r.eval(p.Default, e)
	}
	if strings.HasSuffix(p.Type, "?") {
		return []nativeValue{{k: nNull}}
	}
	return r.some(p.Type, r.scopeOf(fn))
}

// expecting is n where a typ is wanted, which gives Swift's .name its meaning.
func (r *nativeReader) expecting(n *code.Node, typ string, s *code.Scope, env *nativeEnv) []nativeValue {
	if n != nil && s.File.Swift {
		if _, ok := r.wanted[n]; !ok {
			if t := r.x.typeOf(typ, s); t != nil {
				r.wanted[n] = t
			}
		}
	}
	return r.eval(n, env)
}

// match gives the arguments each of fn's parameters gets, or nil when a call
// with args can't be one of fn.
func match(fn *code.Func, args []code.Arg) [][]int {
	out := make([][]int, len(fn.Params))
	swift := fn.File != nil && fn.File.Swift
	next := 0
	for i, a := range args {
		at := -1
		switch {
		case a.Trailing && !(swift && a.Name != ""):
			for j := len(fn.Params) - 1; j >= 0; j-- {
				if out[j] == nil && (strings.Contains(fn.Params[j].Type, "->") || fn.Params[j].Type == "" || !swift && !plainType(fn.Params[j].Type)) {
					at = j
					break
				}
			}
		case a.Name != "" || swift && fn.Lambda == nil:
			for j := next; j < len(fn.Params); j++ {
				p := fn.Params[j]
				if a.Name == "" && p.Label == "_" || a.Name != "" && p.Label == a.Name {
					at = j
					break
				}
				if swift && p.Default == nil && !p.Vararg && !strings.HasSuffix(p.Type, "?") {
					return nil // Swift's arguments are in order
				}
			}
			if at < 0 && swift && a.Name == "" && i > 0 && next > 0 && fn.Params[next-1].Vararg {
				at = next - 1
			}
			if swift && at >= 0 {
				next = at + 1
			}
			if !swift {
				for j, p := range fn.Params {
					if p.Name == a.Name {
						at = j
					}
				}
			}
		default:
			if next < len(fn.Params) {
				if at = next; !fn.Params[at].Vararg {
					next++
				}
			}
		}
		if at < 0 {
			return nil
		}
		out[at] = append(out[at], i)
	}
	for i, p := range fn.Params {
		if out[i] == nil && p.Default == nil && !p.Vararg && fn.Lambda == nil && !(swift && fn.Ctor && strings.HasSuffix(p.Type, "?")) {
			return nil
		}
	}
	return out
}

// plainType reports whether t can't be a function's type under another name.
func plainType(t string) bool {
	switch strings.Trim(t, "?! ") {
	case "String", "Int", "Long", "Boolean", "Double", "Float", "Any", "Bool":
		return true
	}
	return strings.HasPrefix(t, "Map<") || strings.HasPrefix(t, "List<")
}

// swiftField is where name is among the arguments of the constructor Swift gives
// a struct without one, or -1.
func swiftField(t *code.Type, name string) int {
	if c := memberwise(t); c != nil {
		return slices.IndexFunc(c.Params, func(p code.Param) bool { return p.Name == name })
	}
	return -1
}

// memberwise is the constructor t has without declaring one.
func memberwise(t *code.Type) *code.Func {
	if t.Kind == "struct" && len(t.Ctors) > 0 && t.Ctors[0].Memberwise {
		return t.Ctors[0]
	}
	return nil
}

func (r *nativeReader) global(n *code.Node, name string, env *nativeEnv, call bool) []nativeValue {
	f := n.Scope.File
	real, pkg, imported := realName(name, f)
	in := func(other *code.File, n string) bool {
		if imported {
			return other.Package == pkg
		}
		return r.x.visible(n, other, f)
	}
	var out []nativeValue
	if call {
		for _, fn := range r.x.funcs[real] {
			if fn.Recv == "" && in(fn.File, real) {
				out = append(out, nativeValue{k: nFunc, f: fn})
			}
		}
		if out != nil {
			return out
		}
	}
	var prop *code.Prop
	for _, p := range r.x.props[real] {
		if p.Recv == "" && in(p.File, real) && (prop == nil || p.File == f) {
			prop = p
		}
	}
	if prop != nil {
		return r.propValue(nativeValue{}, prop)
	}
	if imported { // import com.app.Events.OPEN
		if t := nearest(r.x.paths[strings.TrimSuffix(pkg, ".Companion")], f); t != nil {
			v := nativeValue{k: nType, t: t}
			if t.Kind == "object" {
				v.k = nObj
			}
			if vs := r.memberOf(v, real, n, env, call); vs != nil {
				return vs
			}
		}
	}
	for _, im := range f.Imports { // import com.app.Events.*
		if im.Star && !f.Swift {
			if t := nearest(r.x.paths[im.Path], f); t != nil && r.x.caseOf(t, name) != nil {
				return r.memberOf(nativeValue{k: nType, t: t}, name, n, env, call)
			}
		}
	}
	if r.isSDK(name, n.Scope) {
		return []nativeValue{{k: nSDK}}
	}
	if t := r.x.typeOf(name, n.Scope); t != nil {
		if t.Kind == "object" {
			return []nativeValue{{k: nObj, t: t}}
		}
		return []nativeValue{{k: nType, t: t}}
	}
	for _, fn := range r.x.funcs[real] {
		if fn.Recv == "" && in(fn.File, real) {
			out = append(out, nativeValue{k: nFunc, f: fn})
		}
	}
	if out != nil {
		return out
	}
	if imported {
		path := pkg + "." + real
		if real != "" && real[0] >= 'A' && real[0] <= 'Z' {
			return []nativeValue{{k: nType, s: path}}
		}
		return nil
	}
	if name != "" && name[0] >= 'A' && name[0] <= 'Z' && !call {
		return []nativeValue{{k: nType, s: name}}
	}
	return nil
}

// member is n, X.Name. call is as in lookup.
func (r *nativeReader) member(n *code.Node, env *nativeEnv, call bool) []nativeValue {
	if n.X == nil { // .name
		t := r.expected(n, env)
		if t == nil {
			for _, p := range r.x.props[n.Name] { // extension String { static let open = "open" }
				if p.Static && p.Recv == "String" && !call {
					return r.propValue(nativeValue{}, p)
				}
			}
			return unknownValue
		}
		if n.Name == "init" {
			return []nativeValue{{k: nType, t: t}}
		}
		if vs := r.memberOf(nativeValue{k: nType, t: t}, n.Name, n, env, call); vs != nil {
			return vs
		}
		return unknownValue
	}
	if n.X.Kind == code.Super {
		if t := r.x.home(n.Scope); t != nil {
			for _, s := range r.x.supersOf(t) {
				if vs := r.memberOf(nativeValue{t: s, own: true, typ: s.Name, scope: n.Scope}, n.Name, n, env, call); vs != nil {
					return vs
				}
			}
		}
		return unknownValue
	}
	if v, ok := r.dotted(n); ok {
		return []nativeValue{v}
	}
	if m := n.X; n.Scope.File.Swift && m.Kind == code.Ident && r.x.typeOf(m.Name, n.Scope) == nil && r.x.imports(n.Scope.File, m.Name) {
		if vs := r.global(n, n.Name, env, call); vs != nil { // StripeCore.Event
			return vs
		}
	}
	var out []nativeValue
	for _, v := range r.eval(n.X, env) {
		for _, w := range spread(v) {
			if w.k == nNull {
				continue
			}
			vs := r.memberOf(w, n.Name, n, env, call)
			if vs == nil {
				vs = unknownValue
				if w.k == nSome {
					vs = []nativeValue{{s: w.s}}
				}
			}
			out = add(out, vs...)
		}
	}
	return out
}

// dotted is a type written with its package: com.app.Events.
func (r *nativeReader) dotted(n *code.Node) (nativeValue, bool) {
	root := n
	for root.Kind == code.Member && root.X != nil {
		root = root.X
	}
	if root.Kind != code.Ident || !(r.x.isModule(root.Name) || root.Name == "com") {
		return nativeValue{}, false
	}
	name := strings.Join(strings.Fields(n.Source()), "")
	if name == r.sdkImport {
		return nativeValue{k: nSDK}, true
	}
	if t := nearest(r.x.paths[name], n.Scope.File); t != nil && !n.Scope.File.Swift {
		if t.Kind == "object" {
			return nativeValue{k: nObj, t: t}, true
		}
		return nativeValue{k: nType, t: t}, true
	}
	return nativeValue{}, false
}

func (x *nativeIndex) isModule(root string) bool {
	if on, ok := x.mods["\x00"+root]; ok {
		return on
	}
	on := false
	for m := range x.mods {
		first, _, _ := strings.Cut(m, ".")
		on = on || first == root
	}
	x.mods["\x00"+root] = on
	return on
}

// memberOf is v's member name, or nil if there's none that is known. n is where
// it is used.
func (r *nativeReader) memberOf(v nativeValue, name string, n *code.Node, env *nativeEnv, call bool) []nativeValue {
	if v.k == nSDK {
		if v.s == "" && (name == "shared" || name == "getInstance" || name == "INSTANCE" || name == "Companion" || name == "AppStorys") {
			return []nativeValue{v}
		}
		if v.s == "" {
			return []nativeValue{{k: nSDK, s: name}}
		}
		return nil
	}
	if v.t != nil && v.k != nClass {
		from := v.t.File
		if n != nil {
			from = n.Scope.File
		}
		if vs := r.typeMember(v, name, from, call); vs != nil {
			return vs
		}
	}
	if vs := r.extension(v, name, n, call); vs != nil {
		return vs
	}
	return r.library(v, name, env)
}

func (r *nativeReader) typeMember(v nativeValue, name string, from *code.File, call bool) []nativeValue {
	t := v.t
	if name == "name" && t.Kind == "enum" && !t.File.Swift && !call && v.k != nType {
		if v.k == nCase {
			return []nativeValue{{k: nStr, s: v.c.Name}}
		}
		r.guess = true
		var ss []string
		for _, c := range t.Cases {
			ss = append(ss, c.Name)
		}
		return strs(ss, len(ss) > 0)
	}
	if v.k == nCase && v.c.Body != nil {
		body := v
		body.t = v.c.Body
		if p := r.x.propOf(v.c.Body, name, 0); p != nil && !call {
			return r.propValue(v, p)
		}
		if fs := r.x.funcsOf(v.c.Body, name, 0); call && len(fs) > 0 {
			return funcValues(fs, v)
		}
	}
	if v.k == nType {
		if name == "Companion" || name == "self" || name == "init" || name == "Type" {
			return []nativeValue{v}
		}
		if c := r.x.caseOf(t, name); c != nil {
			return []nativeValue{{k: nCase, t: t, c: c, args: c.Args, ctor: ctorOf(t)}}
		}
	}
	funcs := func() []nativeValue { return funcValues(r.x.funcsOf(t, name, 0), v) }
	if call {
		if fs := funcs(); fs != nil {
			return fs
		}
	}
	// One of an abstract type can be any of the types under it.
	if v.k == nSome {
		if vs := r.overridden(v, name); vs != nil {
			return vs
		}
	}
	if p := r.x.propOf(t, name, 0); p != nil {
		return r.propValue(v, p)
	}
	if v.k != nType {
		for _, o := range slices.Concat([]*code.Type{t}, r.x.allSupers(t)) {
			if i := swiftField(o, name); i >= 0 {
				return r.field(v, o, i)
			}
		}
	}
	if c := r.x.caseOf(t, name); c != nil { // a case without its enum's name, in the enum
		return []nativeValue{{k: nCase, t: t, c: c, args: c.Args, ctor: ctorOf(t)}}
	}
	if fs := funcs(); fs != nil {
		return fs
	}
	if in := r.x.nestedType(t, name, from, 0); in != nil && v.k != nSome {
		if in.Kind == "object" {
			return []nativeValue{{k: nObj, t: in}}
		}
		return []nativeValue{{k: nType, t: in}}
	}
	return nil
}

func ctorOf(t *code.Type) *code.Func {
	if len(t.Ctors) > 0 {
		return t.Ctors[0]
	}
	return nil
}

func funcValues(fs []*code.Func, this nativeValue) []nativeValue {
	var out []nativeValue
	for _, f := range fs {
		out = append(out, nativeValue{k: nFunc, f: f, this: &this})
	}
	return out
}

func (x *nativeIndex) allSupers(t *code.Type) []*code.Type {
	var out []*code.Type
	var add func(t *code.Type)
	add = func(t *code.Type) {
		for _, s := range x.supersOf(t) {
			if !slices.Contains(out, s) && len(out) < 50 {
				out = append(out, s)
				add(s)
			}
		}
	}
	add(t)
	return out
}

// under are the types that extend t, at any depth.
func (x *nativeIndex) under(t *code.Type) []*code.Type {
	var out []*code.Type
	seen := map[*code.Type]bool{t: true}
	for next := []*code.Type{t}; len(next) > 0; next = next[1:] {
		for _, s := range x.subs[next[0]] {
			if !seen[s] {
				seen[s] = true
				out, next = append(out, s), append(next, s)
			}
		}
	}
	return out
}

// overridden is what the property name is in the types under v's, when v's own
// has no value for it or is one of several.
func (r *nativeReader) overridden(v nativeValue, name string) []nativeValue {
	base := r.x.propOf(v.t, name, 0)
	if base == nil || base.Get == nil && base.Value == nil && base.Owner != nil && !base.Owner.Abstract && len(base.Owner.Ctors) > 0 {
		return nil
	}
	var out []nativeValue
	some := false
	for _, s := range r.x.under(v.t) {
		if s.File != nil && s.File.Test {
			continue
		}
		if name == "name" && s.Kind == "enum" && !s.File.Swift {
			some = true
			out = add(out, r.typeMember(nativeValue{t: s, typ: s.Name, scope: v.scope}, name, s.File, false)...)
			continue
		}
		p := ownProp(s, name)
		at := swiftField(s, name)
		if (p == nil || p.Value == nil && p.Get == nil) && at < 0 {
			continue
		}
		some = true
		w := nativeValue{t: s, typ: s.Name, scope: v.scope, own: v.own}
		if s.Kind == "object" {
			w = nativeValue{k: nObj, t: s}
		}
		if p != nil && (p.Value != nil || p.Get != nil) {
			out = add(out, r.propValue(w, p)...)
		} else {
			out = add(out, r.field(w, s, at)...)
		}
		if len(out) > nativeMaxTexts {
			return unknownValue
		}
	}
	if !some {
		return nil
	}
	r.guess = true
	if base.Value != nil || base.Get != nil {
		out = add(out, r.propValue(v, base)...)
	}
	return out
}

func ownProp(t *code.Type, name string) *code.Prop {
	for _, p := range t.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// made is what the constructor of t got when v, a t or one of a type under it,
// was made: nil when that isn't known.
func (r *nativeReader) made(v nativeValue, t *code.Type) *nativeEnv {
	if v.t == nil {
		return nil
	}
	this := []nativeValue{v}
	var env *nativeEnv
	cur := v.t
	switch {
	case v.ctor != nil && v.k != nSome:
		env = &nativeEnv{fn: v.ctor, args: v.args, argEnv: v.env, this: this, up: v.env}
	case v.k == nObj || v.k == nCase:
		env = &nativeEnv{this: this, up: v.env}
	}
	if v.k == nCase && v.c.Body != nil && t == v.c.Body {
		return env
	}
	for hops := 0; hops < 10; hops++ {
		if env != nil && env.fn != nil && env.fn.ToSelf { // constructor(x) : this(...)
			for _, c := range cur.Ctors {
				if c != env.fn && match(c, env.fn.Supers) != nil {
					env = &nativeEnv{fn: c, args: env.fn.Supers, argEnv: env, this: this, up: env}
					break
				}
			}
		}
		if cur == t || cur.Path == t.Path && !cur.Local {
			return env
		}
		var next *code.Type
		for _, s := range r.x.supersOf(cur) {
			if s == t || r.x.isA(s, t) {
				next = s
				break
			}
		}
		if next == nil {
			return nil
		}
		args, known := r.superArgs(cur, next, env)
		if !known || len(next.Ctors) == 0 {
			env = nil
		} else {
			ctor := next.Ctors[0]
			for _, c := range next.Ctors {
				if match(c, args) != nil {
					ctor = c
					break
				}
			}
			env = &nativeEnv{fn: ctor, args: args, argEnv: env, this: this, up: env}
		}
		cur = next
	}
	return nil
}

// superArgs are what t's constructor passes to its supertype's.
func (r *nativeReader) superArgs(t, sup *code.Type, env *nativeEnv) ([]code.Arg, bool) {
	for _, s := range t.Supers {
		if s.Args != nil && r.x.typeNamed(code.BaseType(s.Name), t.Outer, t.File) == sup {
			return s.Args, true
		}
	}
	ctors := t.Ctors
	if env != nil && env.fn != nil {
		ctors = []*code.Func{env.fn}
	}
	for _, c := range ctors {
		if c.Supers != nil && !c.ToSelf {
			return c.Supers, true
		}
		var args []code.Arg
		found := false
		code.Walk(c.Body, func(n *code.Node) bool {
			if n.Kind == code.Call && n.X != nil && n.X.Kind == code.Member && n.X.Name == "init" && n.X.X != nil && n.X.X.Kind == code.Super {
				args, found = n.Args, true
			}
			return !found
		})
		if found {
			return args, true
		}
	}
	return nil, false
}

// field is the constructor parameter at of t, which v is or extends.
func (r *nativeReader) field(v nativeValue, t *code.Type, at int) []nativeValue {
	ctor := t.Ctors[0]
	p := ctor.Params[at]
	s := &code.Scope{File: t.File, Type: t}
	if e := r.made(v, t); e != nil {
		if e.fn == ctor {
			return r.argument(ctor, at, e)
		}
		if vs := r.assigned(v, t, p.Name, e); vs != nil {
			return vs
		}
	}
	if v.k == nCase || v.k == nObj && v.ctor != nil {
		return r.some(p.Type, s)
	}
	if e := r.levels[ctor]; e != nil {
		return r.argument(ctor, at, e)
	}
	r.guess = true
	if t.Kind == "enum" && !t.File.Swift {
		var out []nativeValue
		for _, c := range t.Cases {
			this := nativeValue{k: nCase, t: t, c: c, args: c.Args, ctor: ctor}
			out = add(out, r.field(this, t, at)...)
		}
		return out
	}
	r.free(ctor, at, v.own)
	return r.some(p.Type, s)
}

// propValue is v's property p.
func (r *nativeReader) propValue(v nativeValue, p *code.Prop) []nativeValue {
	vs := r.onePropValue(v, p)
	for _, alt := range p.Alts {
		vs = add(slices.Clip(vs), r.onePropValue(v, alt)...)
	}
	return vs
}

func (r *nativeReader) onePropValue(v nativeValue, p *code.Prop) []nativeValue {
	s := &code.Scope{File: p.File, Type: p.Owner, Prop: p}
	env := &nativeEnv{this: []nativeValue{v}, up: v.env}
	if v.k == nSome && v.t == nil && !v.own || v.k == nType && v.t == nil {
		env = nil
	}
	if p.Get != nil {
		if r.active[p.Get] > 1 {
			r.cut++
			return r.some(p.Type, s)
		}
		r.active[p.Get]++
		defer func() { r.active[p.Get]-- }()
		return r.typed(r.returns(p.Get, &nativeEnv{fn: p.Get, this: env.thisOr(nil), up: v.env}), p.Type, s)
	}
	if p.Value == nil {
		if t := p.Owner; t != nil && len(t.Ctors) > 0 {
			if i := slices.IndexFunc(t.Ctors[0].Params, func(q code.Param) bool { return q.Prop && q.Name == p.Name }); i >= 0 {
				vs := r.field(v, t, i)
				if len(vs) == 1 && vs[0].k == nSome && !t.File.Swift || !p.Mutable {
					return r.typed(vs, p.Type, s)
				}
			}
			if vs := r.assigned(v, t, p.Name, r.made(v, t)); vs != nil {
				if v.own { // init(name: String) { self.name = name }
					for i, f := range r.frees {
						r.frees[i].own = f.own || f.fn.Ctor && f.fn.Owner == t
					}
				}
				return r.typed(vs, p.Type, s)
			}
		}
		if typ := r.wrapped(p); typ != nil {
			return typ
		}
		return r.some(p.Type, s)
	}
	if r.reading[p] > 1 {
		r.cut++
		return r.some(p.Type, s)
	}
	r.reading[p]++
	defer func() { r.reading[p]-- }()
	if p.Mutable && p.Type != "" {
		if t := r.x.typeOf(p.Type, s); t != nil && t.Abstract {
			return r.some(p.Type, s) // var analytics: Analytics = NoOp(), to be set
		}
	}
	if p.Owner != nil && v.t != nil && p.Owner.Kind != "extension" {
		if e := r.made(v, p.Owner); e != nil {
			env = e
		}
	}
	vs := r.expecting(p.Value, p.Type, s, env)
	if p.Lazy {
		vs = r.delegated(p.Value, vs, env)
	}
	if p.Mutable && p.Owner != nil {
		if more := r.assigned(v, p.Owner, p.Name, env); more != nil {
			if len(vs) == 1 && (vs[0].k == nNull || vs[0].k == nStr && vs[0].s == "") {
				vs = nil
			}
			vs = add(vs, more...)
		} else if len(vs) == 1 && vs[0].k == nList && len(vs[0].items) == 0 && p.Type != "" { // it's filled later
			vs = r.some(p.Type, s)
		} else if len(vs) == 1 && vs[0].k == nNull && p.Type != "" {
			vs = r.some(p.Type, s) // a library sets it
		}
	}
	return r.typed(vs, p.Type, s)
}

func (e *nativeEnv) thisOr(vs []nativeValue) []nativeValue {
	if e == nil {
		return vs
	}
	return e.this
}

// wrapped is the value of a property its wrapper gets: @Environment(\.analytics),
// @Injected(\.analytics), @Injected(\Container.analytics).
func (r *nativeReader) wrapped(p *code.Prop) []nativeValue {
	if p.Attr == nil || p.Type != "" {
		return nil
	}
	if p.Attr.Kind == code.KeyPath {
		for _, q := range slices.Concat(r.x.props[p.Attr.Name], r.x.typeProps(p.Attr.Name)) {
			if vs := r.propValue(nativeValue{}, q); len(vs) > 0 && (vs[0].t != nil || vs[0].typ != "" || vs[0].k == nSDK) {
				if a := code.TypeArgs(vs[0].typ); vs[0].t == nil && len(a) == 1 { // Factory<Analytics>
					return r.some(a[0], vs[0].scope)
				}
				return vs
			}
		}
		return nil
	}
	if vs := r.eval(p.Attr, nil); len(vs) == 1 && vs[0].k == nType && vs[0].t != nil { // @Environment(Analytics.self)
		return []nativeValue{{t: vs[0].t, typ: vs[0].t.Name, scope: p.Attr.Scope}}
	}
	return nil
}

func (x *nativeIndex) typeProps(name string) []*code.Prop {
	var out []*code.Prop
	for _, t := range []string{"Container", "EnvironmentValues", "DependencyValues", "SharedContainer"} {
		for _, d := range x.types[t] {
			if p := ownProp(d, name); p != nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// assigned is what t's own code sets the property name to, or nil if it doesn't.
func (r *nativeReader) assigned(v nativeValue, t *code.Type, name string, env *nativeEnv) []nativeValue {
	key := assignKey{t, name}
	sets, ok := r.sets[key]
	if !ok {
		for _, f := range slices.Concat(t.Ctors, t.Funcs) {
			code.Walk(f.Body, func(a *code.Node) bool {
				if a.Kind == code.Assign && a.Name == "=" && a.X != nil && (a.X.Kind == code.Ident && a.X.Name == name || a.X.Kind == code.Member && a.X.Name == name && a.X.X != nil && a.X.X.Kind == code.This) {
					if a.X.Kind == code.Member || !hidden(a.X, name) {
						sets = append(sets, a)
					}
				}
				return true
			})
		}
		r.sets[key] = nil                  // for a set that needs itself
		for _, a := range r.x.sets[name] { // x.name = value, elsewhere
			if a.Name != "=" || a.X.X.Kind == code.This {
				continue
			}
			var on []nativeValue
			r.fresh(func() { on = r.eval(a.X.X, nil) })
			if slices.ContainsFunc(on, func(v nativeValue) bool { return v.t != nil && r.x.isA(v.t, t) }) {
				sets = append(sets, a)
			}
		}
		r.sets[key] = sets
	}
	if r.setting[key] {
		r.cut++
	}
	if len(sets) == 0 || r.setting[key] {
		return nil
	}
	r.setting[key] = true
	defer delete(r.setting, key)
	var out []nativeValue
	for _, a := range sets {
		e := env
		if a.X.Kind == code.Member && a.X.X.Kind != code.This {
			out = add(out, notNull(r.eval(a.Y, nil))...)
			continue
		}
		if fn := a.Scope.Func; fn != nil && fn.Ctor && env != nil && env.fn != nil && env.fn != fn && env.fn.Ctor {
			continue // another constructor's
		}
		if e == nil {
			e = &nativeEnv{this: []nativeValue{v}}
		}
		out = add(out, notNull(r.eval(a.Y, e))...)
	}
	return out
}

type assignKey struct {
	t    *code.Type
	name string
}

// hidden reports whether name at n is a parameter or variable.
func hidden(n *code.Node, name string) bool {
	if fn := n.Scope.Func; fn != nil && slices.ContainsFunc(fn.Params, func(p code.Param) bool { return p.Name == name }) {
		return true
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Kind == code.Block && slices.ContainsFunc(p.Kids, func(s *code.Node) bool { return s.Kind == code.Var && slices.Contains(s.Names, name) }) {
			return true
		}
	}
	return false
}

// delegated is the value of `by n`, whose own value is vs.
func (r *nativeReader) delegated(n *code.Node, vs []nativeValue, env *nativeEnv) []nativeValue {
	return vs // lazy, remember and mutableStateOf already give what they hold
}

// extension is what an extension of v's type called name is.
func (r *nativeReader) extension(v nativeValue, name string, n *code.Node, call bool) []nativeValue {
	if n == nil || v.k == nNull {
		return nil
	}
	real, _, _ := realName(name, n.Scope.File)
	if call {
		var out []nativeValue
		unknown := v.k == nSome && v.t == nil && v.typ == "" && !slices.ContainsFunc(r.x.methods[real], func(f *code.Func) bool { return f.Recv == "" })
		for t := r.x.home(n.Scope); t != nil; t = t.Outer { // a class's own extensions
			for _, f := range r.x.funcsOf(t, real, 0) {
				if f.Recv != "" && (unknown || r.extends(v, f.Recv, r.scopeOf(f))) {
					out = append(out, nativeValue{k: nFunc, f: f, this: &v})
				}
			}
		}
		for _, f := range r.x.funcs[real] {
			if f.Recv != "" && r.x.visible(real, f.File, n.Scope.File) && (unknown || r.extends(v, f.Recv, r.scopeOf(f))) {
				out = append(out, nativeValue{k: nFunc, f: f, this: &v})
			}
		}
		return out
	}
	for _, p := range r.x.props[real] {
		if p.Recv != "" && r.x.visible(real, p.File, n.Scope.File) && r.extends(v, p.Recv, &code.Scope{File: p.File}) {
			return r.propValue(v, p)
		}
	}
	return nil
}

// extends reports whether an extension of recv, written in s, can be used on v.
func (r *nativeReader) extends(v nativeValue, recv string, s *code.Scope) bool {
	t := r.x.typeOf(recv, s)
	base := code.BaseType(recv)
	if t != nil {
		if v.k == nType && t.File.Swift || v.k != nType {
			return v.t != nil && r.x.isA(v.t, t)
		}
		return strings.HasSuffix(recv, ".Companion") && v.t == t
	}
	switch v.k {
	case nStr:
		return base == "String" || base == "CharSequence" || base == "Any" || base == "StringProtocol"
	case nNum, nBool, nPair:
		return false
	case nMap:
		return base == "Map" || base == "Dictionary" || base == "MutableMap"
	case nList:
		return base == "List" || base == "Array" || base == "Collection" || base == "Iterable" || base == "Sequence"
	case nType:
		return v.t == nil && v.s != "" && (v.s == base || strings.HasSuffix(v.s, "."+base)) || strings.HasSuffix(recv, ".Companion") && v.t == nil
	}
	if v.t != nil {
		return r.x.extendsLibrary(v.t, 0) && !plainType(base) && !containerType(base)
	}
	if v.typ == "" {
		return !plainType(base)
	}
	have := code.BaseType(v.typ)
	return have == base || !plainType(have) && !plainType(base) && !containerType(base)
}

func containerType(t string) bool {
	switch t {
	case "List", "Map", "Array", "Dictionary", "Collection", "Iterable", "Sequence", "Optional", "Set", "Flow":
		return true
	}
	return false
}

// library is what the languages' own members give.
func (r *nativeReader) library(v nativeValue, name string, env *nativeEnv) []nativeValue {
	switch v.k {
	case nCase:
		switch name {
		case "rawValue":
			return r.rawValue(v)
		case "ordinal":
			return []nativeValue{{k: nNum}}
		}
	case nType:
		if v.t == nil {
			if v.s != "" && strings.Contains(v.s, ".") && name != "class" {
				return []nativeValue{{s: v.s}}
			}
			return nil
		}
		if name == "entries" || name == "allCases" || name == "values" {
			l := nativeValue{k: nList}
			for _, c := range v.t.Cases {
				l.items = append(l.items, nativeValue{k: nCase, t: v.t, c: c, args: c.Args, ctor: ctorOf(v.t)})
			}
			if len(l.items) > 0 {
				return []nativeValue{l}
			}
		}
	case nPair:
		if i := slices.Index(v.names, name); i >= 0 && name != "" {
			return spread(v.items[i])
		}
		if i, err := strconv.Atoi(name); err == nil && i < len(v.items) {
			return spread(v.items[i])
		}
		switch name {
		case "first", "key":
			return spread(v.items[0])
		case "second", "value":
			return spread(v.items[1])
		case "third":
			if len(v.items) > 2 {
				return spread(v.items[2])
			}
		}
	case nList:
		switch name {
		case "first", "last", "firstOrNull", "lastOrNull", "random", "single":
			return r.items([]nativeValue{v})
		case "size", "count":
			return []nativeValue{{k: nNum}}
		case "indices":
			return []nativeValue{{k: nList, items: []nativeValue{{k: nNum}}}}
		}
	case nMap:
		switch name {
		case "keys", "values":
			at := 0
			if name == "values" {
				at = 1
			}
			l := nativeValue{k: nList, open: v.open}
			for _, p := range r.items([]nativeValue{v}) {
				l.items = append(l.items, r.part(p, at)...)
			}
			return []nativeValue{l}
		case "entries":
			return []nativeValue{v}
		case "size", "count":
			return []nativeValue{{k: nNum}}
		}
	case nStr:
		switch name {
		case "rawValue": // a map's key, which is kept as its text
			return []nativeValue{v}
		case "length", "count":
			return []nativeValue{{k: nNum}}
		case "isEmpty", "isNotEmpty":
			return []nativeValue{{k: nBool}}
		}
	case nClass:
		switch name {
		case "simpleName", "name":
			return []nativeValue{{k: nStr, s: v.s}}
		case "java", "kotlin", "javaObjectType":
			return []nativeValue{v}
		}
	case nObj, nSome:
		if name == "javaClass" && v.k == nObj && v.t != nil {
			return []nativeValue{{k: nClass, s: v.t.Name, t: v.t}}
		}
		if name == "rawValue" && v.t != nil && v.t.Kind == "enum" {
			vs := unknownValue
			r.guess = true
			if len(v.t.Cases) <= nativeMaxTexts {
				vs = nil
				for _, c := range v.t.Cases {
					vs = add(vs, r.rawValue(nativeValue{k: nCase, t: v.t, c: c})...)
				}
			}
			return vs
		}
	}
	switch name { // State<T>, Lazy<T>, Provider<T>, a composition local
	case "value", "current", "wrappedValue", "projectedValue", "get", "getValue":
		if v.k == nSome {
			if a := code.TypeArgs(v.typ); len(a) == 1 && v.t == nil {
				return r.some(a[0], v.scope)
			}
		}
		if v.k != nMap && v.k != nList && v.k != nType && v.k != nPair {
			return []nativeValue{v}
		}
	case "size", "length", "count", "ordinal", "hashValue":
		return []nativeValue{{k: nNum}}
	case "isEmpty", "isNotEmpty":
		return []nativeValue{{k: nBool}}
	case "description", "debugDescription", "localizedDescription", "uuidString":
		return []nativeValue{{typ: "String"}}
	}
	return nil
}

// rawValue is the raw value of a Swift enum's case.
func (r *nativeReader) rawValue(v nativeValue) []nativeValue {
	if v.c.Raw != nil {
		return r.eval(v.c.Raw, nil)
	}
	for _, s := range v.t.Supers {
		switch code.BaseType(s.Name) {
		case "String":
			return []nativeValue{{k: nStr, s: v.c.Name}}
		case "Int", "UInt", "Int32", "Double":
			return []nativeValue{{k: nNum}}
		}
	}
	return unknownValue
}

// nameOf is the string that stands for v where an event's name is wanted and
// nothing says which: the raw value of a Swift enum, or the one string a Kotlin
// enum or object is made with.
func (r *nativeReader) nameOf(v nativeValue) []nativeValue {
	if v.t == nil || v.k != nCase && v.k != nObj && v.k != nSome {
		return []nativeValue{v}
	}
	if v.t.File.Swift {
		if v.k == nCase && len(v.t.Supers) > 0 {
			return r.rawValue(v)
		}
	}
	for t := v.t; t != nil; {
		at := -1
		if len(t.Ctors) > 0 {
			for i, p := range t.Ctors[0].Params {
				if p.Prop && code.BaseType(p.Type) == "String" {
					if at >= 0 {
						return unknownValue
					}
					at = i
				}
			}
		}
		if at >= 0 {
			return r.field(v, t, at)
		}
		ss := r.x.supersOf(t)
		if len(ss) == 0 {
			break
		}
		t = ss[0]
	}
	return unknownValue
}

func (r *nativeReader) index(n *code.Node, env *nativeEnv) []nativeValue {
	on := r.eval(n.X, env)
	if len(n.Args) != 1 {
		return unknownValue
	}
	return r.at(on, n.Args[0].X, env)
}

// at is on[key].
func (r *nativeReader) at(on []nativeValue, key *code.Node, env *nativeEnv) []nativeValue {
	var out []nativeValue
	for _, v := range on {
		switch v.k {
		case nMap:
			r.soft++
			keys := r.keys(key, env)
			r.soft--
			known := !slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(k, "[") })
			for _, e := range v.entries {
				if !known || slices.ContainsFunc(e.keys, func(k string) bool { return slices.Contains(keys, k) }) {
					out = add(out, e.vals()...)
				}
			}
			if v.open {
				out = append(out, nativeValue{})
			}
			if len(out) == 0 && len(v.entries) == 0 {
				out = append(out, nativeValue{}) // filled later
			} else if len(out) == 0 || !known {
				out = add(out, nativeValue{k: nNull})
			}
		case nList:
			out = add(out, r.items([]nativeValue{v})...)
		default:
			out = add(out, r.items([]nativeValue{v})...)
		}
	}
	if len(out) == 0 {
		return unknownValue
	}
	return out
}

// reference is X::name or ::name.
func (r *nativeReader) reference(n *code.Node, env *nativeEnv) []nativeValue {
	if n.X == nil {
		if vs := r.lookup(n, n.Name, env, true); vs != nil {
			return vs
		}
		return unknownValue
	}
	var out []nativeValue
	for _, v := range r.eval(n.X, env) {
		out = add(out, r.memberOf(v, n.Name, n, env, true)...)
	}
	if out == nil {
		return unknownValue
	}
	return out
}

// valueType is the type a property gets from v.
func valueType(v nativeValue) extract.PropType {
	switch v.k {
	case nStr:
		return extract.PropString
	case nNum:
		return extract.PropNumber
	case nBool:
		return extract.PropBool
	case nSome:
		if len(v.items) > 0 {
			return valueType(v.items[0])
		}
		switch strings.Trim(v.typ, "?! ") {
		case "String", "CharSequence", "Substring", "NSString", "Character", "Char":
			return extract.PropString
		case "Int", "Long", "Float", "Double", "Short", "Byte", "CGFloat", "Decimal", "UInt", "Int64", "Int32", "UInt64", "NSNumber", "TimeInterval", "BigDecimal":
			return extract.PropNumber
		case "Boolean", "Bool":
			return extract.PropBool
		}
	}
	return extract.PropDynamic
}

func typeOfAll(vs []nativeValue) extract.PropType {
	out := extract.PropType("")
	for _, v := range vs {
		if v.k == nNull {
			continue
		}
		t := valueType(v)
		if out != "" && out != t {
			return extract.PropDynamic
		}
		out = t
	}
	return cmp.Or(out, extract.PropDynamic)
}

// properties adds the keys of vs, a map, to out; ok is false when it can hold
// more than is known.
func properties(vs []nativeValue, out map[string]extract.PropType) bool {
	ok := true
	for _, v := range vs {
		switch v.k {
		case nMap, nPair:
			ok = ok && !v.open
			for _, e := range v.entries {
				t := typeOfAll(e.vals())
				for _, k := range e.keys {
					if old, have := out[k]; have && old != t && old != extract.PropDynamic {
						if t == extract.PropDynamic {
							continue
						}
						out[k] = extract.PropDynamic
						continue
					}
					out[k] = t
				}
			}
		case nNull:
		default:
			ok = false
		}
	}
	return ok
}

func (v nativeValue) String() string { return fmt.Sprintf("{%d %q %s}", v.k, v.s, v.typ) }
