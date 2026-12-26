package cli

import (
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/lang/code"
)

// callees are the app's functions and types c can call, with what they're called
// on. The SDK's methods are among them, as nSDK.
func (r *nativeReader) callees(c *code.Node, env *nativeEnv) []nativeValue {
	if c.X == nil {
		return nil
	}
	var vs []nativeValue
	switch c.X.Kind {
	case code.Ident:
		vs = r.lookup(c.X, c.X.Name, env, true)
	case code.Member:
		vs = r.member(c.X, env, true)
	default:
		vs = r.eval(c.X, env)
	}
	var out []nativeValue
	for _, v := range vs {
		switch v.k {
		case nFunc:
			if match(v.f, c.Args) != nil {
				out = append(out, v)
			}
		case nSDK:
			out = append(out, v)
		case nType:
			if v.t == nil {
				break
			}
			for _, k := range v.t.Ctors {
				if match(k, c.Args) != nil {
					out = append(out, nativeValue{k: nFunc, f: k, t: v.t})
					break
				}
			}
		case nCase: // .buy(id: 1)
			if len(v.c.Params) > 0 {
				out = append(out, v)
			}
		case nObj, nSome: // useCase("x")
			if v.t == nil {
				break
			}
			for _, name := range []string{"invoke", "callAsFunction"} {
				for _, f := range r.x.funcsOf(v.t, name, 0) {
					if match(f, c.Args) != nil {
						out = append(out, nativeValue{k: nFunc, f: f, this: &v})
					}
				}
			}
		}
	}
	if len(out) > 1 { // the overload that takes the most of its arguments without defaults
		best := slices.MinFunc(out, func(a, b nativeValue) int { return r.spare(a, c, env) - r.spare(b, c, env) })
		out = slices.DeleteFunc(out, func(v nativeValue) bool { return r.spare(v, c, env) > r.spare(best, c, env) })
	}
	return out
}

// spare is how far v's parameters are from c's arguments.
func (r *nativeReader) spare(v nativeValue, c *code.Node, env *nativeEnv) int {
	if v.k != nFunc {
		return 0
	}
	n := 0
	for i, a := range match(v.f, c.Args) {
		if len(a) == 0 {
			n++
		} else if x := c.Args[a[0]].X; x != nil && !(fits(x, v.f.Params[i].Type) && r.suits(x, v.f.Params[i].Type, r.scopeOf(v.f), env)) {
			n += 100
		} else if x != nil && x.Kind == code.Member && x.X == nil && r.x.typeOf(v.f.Params[i].Type, r.scopeOf(v.f)) == nil {
			n += 10 // .name, of a type that isn't known to have it
		}
	}
	return n
}

// suits is false when what x is known to be can't be a typ, written in s.
func (r *nativeReader) suits(x *code.Node, typ string, s *code.Scope, env *nativeEnv) bool {
	base := code.BaseType(typ)
	if base == "" || base == "Any" || len(base) == 1 || x.Kind == code.Lambda {
		return true
	}
	root := x
	for (root.Kind == code.Member || root.Kind == code.Call) && root.X != nil {
		root = root.X
	}
	if root.Kind == code.Member { // .name
		t := r.x.typeOf(base, s)
		return t == nil && !plainType(base) || t != nil && (root.Name == "init" || r.has(t, root.Name, false) || r.has(t, root.Name, true) || r.x.nestedType(t, root.Name, x.Scope.File, 0) != nil)
	}
	frees := r.frees
	r.frees = nil
	vs := r.eval(x, env)
	r.frees = frees
	t := r.x.typeOf(base, s)
	can := func(v nativeValue) bool {
		switch v.k {
		case nStr:
			return t == nil && (base == "String" || base == "CharSequence" || base == "StringProtocol")
		case nNum:
			return t == nil && base != "String" && base != "Boolean" && base != "Bool"
		case nBool:
			return t == nil && (base == "Boolean" || base == "Bool")
		case nMap:
			return t == nil && !(plainType(base) && !strings.Contains(typ, "Map"))
		case nCase, nObj:
			if t == nil {
				return !plainType(typ) && r.x.extendsLibrary(v.t, 0)
			}
			return r.x.isA(v.t, t)
		case nSome:
			switch {
			case v.t != nil && t != nil:
				return r.x.isA(v.t, t) || r.x.isA(t, v.t)
			case v.t != nil:
				return !plainType(typ) && r.x.extendsLibrary(v.t, 0)
			case v.typ != "" && plainType(v.typ):
				return t == nil && (!plainType(typ) || code.BaseType(v.typ) == base)
			}
		}
		return true
	}
	return len(vs) == 0 || slices.ContainsFunc(vs, func(v nativeValue) bool { return v.k == nNull || can(v) })
}

// fits is false when a literal can't be a typ.
func fits(x *code.Node, typ string) bool {
	switch x.Kind {
	case code.Str:
		return !plainType(typ) || slices.Contains([]string{"String", "Any"}, code.BaseType(typ))
	case code.Num:
		return code.BaseType(typ) != "String"
	case code.Lambda:
		return !plainType(typ)
	case code.Call:
		switch base := code.BaseType(typ); calledName(x) {
		case "toFloat", "toInt", "toDouble", "toLong":
			return base != "String" && base != "Boolean"
		case "toString", "lowercase", "uppercase":
			return !plainType(typ) || base == "String" || base == "Any"
		}
	}
	return true
}

// callValue is what a call returns.
func (r *nativeReader) callValue(c *code.Node, env *nativeEnv) []nativeValue {
	fs := r.callees(c, env)
	if len(fs) > 0 {
		var out []nativeValue
		for _, v := range fs {
			switch {
			case v.k == nSDK:
				if v.s == "" {
					out = append(out, v) // getInstance()
				} else {
					out = append(out, nativeValue{})
				}
			case v.k == nCase:
				v.args, v.env, v.ctor = c.Args, env, nil
				out = append(out, v)
			case v.f.Ctor:
				out = append(out, nativeValue{k: nObj, t: v.t, ctor: v.f, args: c.Args, env: env})
			default:
				out = add(out, r.result(v, c.Args, env)...)
			}
		}
		return out
	}
	name := calledName(c)
	if c.X != nil && c.X.Kind == code.Member && c.X.X != nil {
		if vs := r.method(c, name, env); vs != nil {
			return vs
		}
	} else if vs := r.builtin(c, name, env); vs != nil {
		return vs
	}
	if vs := r.typeCalled(c, env); len(vs) == 1 && vs[0].k == nType && vs[0].t == nil && strings.Contains(vs[0].s, ".") {
		return []nativeValue{{s: vs[0].s}} // an object of a library's type
	}
	if c.X != nil && (c.X.Kind == code.Ident || c.X.Kind == code.Member) {
		if vs := r.eval(c.X, env); len(vs) == 1 && vs[0].k == nSome {
			if typ := funcReturns(vs[0].typ); typ != "" {
				return r.some(typ, vs[0].scope)
			}
		}
	}
	if c.Type != "" { // inject<Analytics>()
		args := code.TypeArgs("x<" + c.Type + ">")
		typ := args[len(args)-1]
		if strings.HasSuffix(name, "OrNull") {
			typ += "?"
		}
		return r.some(typ, c.Scope)
	}
	return unknownValue
}

// typeCalled is the type c makes an object of, when c is written as if it does.
func (r *nativeReader) typeCalled(c *code.Node, env *nativeEnv) []nativeValue {
	if c.X != nil && c.X.Kind == code.Ident && c.X.Name != "" && c.X.Name[0] >= 'A' && c.X.Name[0] <= 'Z' {
		return r.lookup(c.X, c.X.Name, env, true)
	}
	return nil
}

// funcReturns is C for the type `(A, B) -> C`.
func funcReturns(t string) string {
	t = strings.TrimSpace(t)
	for strings.HasPrefix(t, "(") && strings.HasSuffix(strings.TrimRight(t, "?!"), ")") {
		t = strings.TrimSpace(strings.TrimSuffix(strings.TrimRight(t[1:], "?!"), ")"))
	}
	depth := 0
	for i := range len(t) {
		switch t[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '-':
			if depth == 0 && strings.HasPrefix(t[i:], "->") {
				return strings.TrimSpace(t[i+2:])
			}
		}
	}
	return ""
}

// result is what the function v returns for args.
func (r *nativeReader) result(v nativeValue, args []code.Arg, argEnv *nativeEnv) []nativeValue {
	f := v.f
	s := r.scopeOf(f)
	env := &nativeEnv{fn: f, args: args, argEnv: argEnv, up: v.env}
	if v.this != nil {
		env.this = []nativeValue{*v.this}
		if v.this.env != nil && env.up == nil {
			env.up = v.this.env
		}
	}
	if r.active[f] > 1 {
		r.cut++
		return r.some(f.Ret, s)
	}
	r.active[f]++
	defer func() { r.active[f]-- }()
	if f.Body == nil { // an interface's
		var out []nativeValue
		if v.this != nil && v.this.t != nil {
			for _, t := range r.x.under(v.this.t) {
				for _, g := range t.Funcs {
					if g.Name == f.Name && len(g.Params) == len(f.Params) && g.Body != nil && !t.File.Test {
						this := nativeValue{t: t, typ: t.Name, scope: s}
						out = add(out, r.returns(g, &nativeEnv{fn: g, args: args, argEnv: argEnv, this: []nativeValue{this}})...)
					}
				}
			}
		}
		if len(out) == 0 || len(out) > nativeMaxTexts {
			return r.some(f.Ret, s)
		}
		return r.typed(out, f.Ret, s)
	}
	return r.typed(r.returns(f, env), f.Ret, s)
}

// returns are the values f's body returns.
func (r *nativeReader) returns(f *code.Func, env *nativeEnv) []nativeValue {
	b := f.Body
	if b == nil {
		return unknownValue
	}
	if r.steps++; r.depth > nativeMaxDepth || r.steps > nativeMaxSteps {
		r.cut++
		return unknownValue
	}
	if b.Kind != code.Block {
		return r.expecting(b, f.Ret, r.scopeOf(f), env)
	}
	var out []nativeValue
	lambda := f.Lambda != nil && f.Lambda.Kind == code.Lambda
	if n := len(b.Kids); n > 0 && (lambda || n == 1 && b.Scope.File.Swift) {
		if last := b.Kids[n-1]; !lambda || last.Kind != code.Return {
			out = add(out, r.expecting(last, f.Ret, r.scopeOf(f), env)...)
		}
		if lambda && !b.Scope.File.Swift {
			return out
		}
	}
	var visit func(n *code.Node) bool // reports whether nothing runs after n
	visit = func(n *code.Node) bool {
		if n == nil {
			return false
		}
		switch n.Kind {
		case code.Return:
			if n.X != nil {
				out = add(out, r.expecting(n.X, f.Ret, r.scopeOf(f), env)...)
			}
			return true
		case code.Lambda, code.LocalFunc, code.Object:
			return false
		case code.If:
			yes, no := r.truth(n.X, env)
			a, b := !yes, !no
			if yes {
				a = visit(n.Y)
			}
			if no {
				b = visit(n.Z)
			}
			return a && b
		case code.Switch:
			cs := r.chosen(n, env)
			ends := len(cs) > 0
			for _, c := range cs {
				ends = visit(c.Body) && ends
			}
			return ends
		case code.Block:
			for _, k := range n.Kids {
				if visit(k) {
					return true
				}
			}
			return false
		case code.Cond: // guard ... else { return }
			_, no := r.truth(n, env)
			if no && n.Z != nil {
				visit(n.Z)
			}
			return false
		case code.Other:
			if n.Name == "throw" {
				return true
			}
		}
		for _, k := range slices.Concat([]*code.Node{n.X, n.Y, n.Z}, n.Kids) {
			visit(k)
		}
		if n.Kind == code.Call && calledName(n) == "synchronized" {
			for _, a := range n.Args {
				if a.Trailing {
					visit(a.X.Func.Body)
				}
			}
		}
		return false
	}
	visit(b)
	if n := len(b.Kids); len(out) == 0 && n > 0 && b.Kids[n-1].Kind == code.Call {
		switch calledName(b.Kids[n-1]) {
		case "fatalError", "preconditionFailure", "error", "TODO":
			return nil
		}
	}
	if len(out) == 0 {
		return unknownValue
	}
	return out
}

// lambdaResult is what the lambda argument of c returns, given vals.
func (r *nativeReader) lambdaResult(c *code.Node, env *nativeEnv, vals ...nativeValue) []nativeValue {
	for _, a := range c.Args {
		if a.X.Kind == code.KeyPath && len(vals) > 0 { // map(\.name)
			on := vals[:1]
			for _, name := range a.X.Names {
				var out []nativeValue
				for _, v := range on {
					if vs := r.memberOf(v, name, a.X, env, false); vs != nil {
						out = add(out, vs...)
					} else {
						out = append(out, nativeValue{})
					}
				}
				on = out
			}
			return on
		}
		for _, v := range r.eval(a.X, env) {
			if v.k == nFunc && (v.f.Lambda != nil || a.X.Kind == code.Ref || a.X.Kind == code.Member || a.X.Kind == code.Ident) {
				return r.returnsOf(v, vals)
			}
		}
	}
	return unknownValue
}

func (r *nativeReader) returnsOf(v nativeValue, vals []nativeValue) []nativeValue {
	env := &nativeEnv{fn: v.f, up: v.env}
	if vals != nil {
		env.vals = vals
	}
	if v.this != nil {
		env.this = []nativeValue{*v.this}
	}
	if vals == nil {
		env.fn = nil
	}
	return r.returns(v.f, env)
}

// builtin is a call of one of the languages' own functions.
func (r *nativeReader) builtin(c *code.Node, name string, env *nativeEnv) []nativeValue {
	args := c.Args
	switch name {
	case "listOf", "setOf", "mutableListOf", "arrayOf", "mutableSetOf", "arrayListOf", "listOfNotNull", "persistentListOf", "sequenceOf", "immutableListOf", "Array", "Set", "ArrayList", "linkedSetOf", "emptyList", "emptySet", "flowOf":
		if name == "Array" || name == "Set" || name == "ArrayList" {
			if len(args) != 1 || args[0].Trailing || args[0].Name != "" {
				return []nativeValue{{k: nList}}
			}
			return r.eval(args[0].X, env)
		}
		v := nativeValue{k: nList}
		for _, a := range args {
			vs := r.eval(a.X, env)
			if a.Spread {
				for _, w := range vs {
					v.items, v.open = append(v.items, w.items...), v.open || w.open || w.k != nList
				}
				continue
			}
			v.items = append(v.items, notNull(vs)...)
		}
		return []nativeValue{v}
	case "mapOf", "mutableMapOf", "hashMapOf", "linkedMapOf", "emptyMap", "HashMap", "LinkedHashMap", "mutableStateMapOf", "persistentMapOf", "sortedMapOf", "bundleOf", "Dictionary":
		v := nativeValue{k: nMap}
		for _, a := range args {
			if name == "HashMap" && a.X.Kind == code.Num || a.Trailing {
				continue
			}
			m, ok := joinMaps([]nativeValue{{k: nMap}}, r.eval(a.X, env))
			v.entries = append(v.entries, m.entries...)
			v.open = v.open || !ok || m.open
		}
		return []nativeValue{v}
	case "buildMap", "buildList":
		v := nativeValue{k: nMap}
		if name == "buildList" {
			v.k = nList
		}
		if len(args) > 0 {
			return []nativeValue{r.filledIn(v, args[len(args)-1].X, env)}
		}
	case "Pair":
		if len(args) == 2 {
			return []nativeValue{{k: nPair, items: []nativeValue{r.one(args[0].X, env), r.one(args[1].X, env)}, entries: []nativeEntry{r.entry(args[0].X, args[1].X, env)}}}
		}
	case "error", "TODO", "fatalError", "preconditionFailure":
		return []nativeValue{}
	case "Triple":
		if len(args) == 3 {
			return []nativeValue{{k: nPair, items: []nativeValue{r.one(args[0].X, env), r.one(args[1].X, env), r.one(args[2].X, env)}}}
		}
	case "stringResource", "getString", "getText":
		if len(args) > 0 {
			return r.resource(args[0].X, env)
		}
	case "remember", "rememberSaveable", "lazy", "run", "derivedStateOf", "synchronized", "withContext", "runBlocking", "DispatchQueue", "rememberUpdatedState", "mutableStateOf", "MutableStateFlow", "flow", "async", "checkNotNull", "requireNotNull", "State", "Lazy", "ObservedObject", "StateObject", "with":
		if len(args) > 0 {
			last := args[len(args)-1]
			if last.X != nil && last.X.Kind == code.Lambda {
				if vs := r.lambdaResult(c, env); len(vs) > 0 && !(len(vs) == 1 && vs[0].k == nSome && vs[0].typ == "") {
					return vs
				}
			} else if name != "remember" {
				if vs := r.eval(args[0].X, env); c.Type == "" {
					return vs
				}
			}
		}
	case "String", "Substring", "NSString":
		if len(args) == 0 {
			return []nativeValue{{k: nStr}}
		}
		switch args[0].Name {
		case "format":
			return r.format(args[0].X, args[1:], env)
		case "describing", "reflecting", "":
			vs := slices.Clone(r.eval(args[0].X, env))
			for i, v := range vs {
				if v.k == nCase {
					vs[i] = nativeValue{k: nStr, s: v.c.Name}
				} else if v.k == nType && v.t != nil {
					vs[i] = nativeValue{k: nStr, s: v.t.Name}
				} else if v.k == nClass {
					vs[i] = nativeValue{k: nStr, s: v.s}
				}
			}
			ss, all := texts(vs)
			return strs(ss, all)
		}
		return strs(nil, false)
	case "Int", "Double", "Float", "CGFloat", "NSNumber", "Decimal", "abs", "min", "max":
		return []nativeValue{{k: nNum}}
	case "Bool":
		return []nativeValue{{k: nBool}}
	case "type":
		if len(args) == 1 && args[0].Name == "of" {
			vs := r.eval(args[0].X, env)
			if len(vs) == 1 && vs[0].t != nil && (vs[0].k == nObj || len(r.x.subs[vs[0].t]) == 0) {
				return []nativeValue{{k: nClass, s: vs[0].t.Name, t: vs[0].t}}
			}
		}
	}
	return nil
}

// filledIn is v with what the lambda l, called on it, puts in it.
func (r *nativeReader) filledIn(v nativeValue, l *code.Node, env *nativeEnv) nativeValue {
	if l == nil || l.Kind != code.Lambda {
		v.open = true
		return v
	}
	it := ""
	if len(l.Func.Params) == 1 {
		it = l.Func.Params[0].Name
	}
	is := func(m *code.Node) bool {
		return m != nil && (m.Kind == code.This && m.Name == "" || m.Kind == code.Ident && (m.Name == "it" || it != "" && m.Name == it))
	}
	code.Walk(l.Func.Body, func(s *code.Node) bool {
		if s.Kind == code.Call && s.X != nil && s.X.Kind == code.Ident { // put(k, v), on this
			on := *s
			x := *s.X
			x.Kind, x.X = code.Member, &code.Node{Kind: code.This}
			on.X = &x
			r.put(&v, &on, is, env)
			return true
		}
		r.put(&v, s, is, env)
		return true
	})
	return v
}

var resourceName = regexp.MustCompile(`^(?:[\w.]+\.)?R\.string\.(\w+)$`)

// resource is a string resource's text: R.string.name.
func (r *nativeReader) resource(n *code.Node, env *nativeEnv) []nativeValue {
	if m := resourceName.FindStringSubmatch(strings.Join(strings.Fields(n.Source()), "")); m != nil {
		if s, ok := r.x.strings[m[1]]; ok {
			return []nativeValue{{k: nStr, s: s}}
		}
	}
	return []nativeValue{{typ: "String"}}
}

var formatVerb = regexp.MustCompile(`%(?:\d+\$)?(?:[-+0 #,]*\d*(?:\.\d+)?)?(?:l?l?[dfsuxX]|@)`)

func (r *nativeReader) format(f *code.Node, args []code.Arg, env *nativeEnv) []nativeValue {
	formats, all := texts(r.eval(f, env))
	if !all || len(formats) != 1 {
		return strs(nil, false)
	}
	parts := formatVerb.Split(formats[0], -1)
	verbs := formatVerb.FindAllString(formats[0], -1)
	if len(verbs) > len(args) {
		return strs(nil, false)
	}
	out := []string{parts[0]}
	for i := range verbs {
		if strings.Contains(verbs[i], "$") {
			return strs(nil, false)
		}
		ss, ok := texts(r.eval(args[i].X, env))
		if !ok {
			return strs(nil, false)
		}
		if out = product(product(out, ss), []string{parts[i+1]}); len(out) > nativeMaxTexts {
			return strs(nil, false)
		}
	}
	return strs(out, true)
}

// method is a call X.name(...) of one of the languages' own methods.
func (r *nativeReader) method(c *code.Node, name string, env *nativeEnv) []nativeValue {
	args := c.Args
	on := r.eval(c.X.X, env)
	arg := func(i int) ([]string, bool) {
		if i >= len(args) {
			return nil, false
		}
		return texts(r.eval(args[i].X, env))
	}
	mapText := func(f func(string) string) []nativeValue {
		ss, all := texts(on)
		for i, s := range ss {
			ss[i] = f(s)
		}
		if len(ss) == 0 && !isText(on) {
			return unknownValue
		}
		return strs(ss, all)
	}
	switch name {
	case "lowercase", "toLowerCase", "lowercased", "toLowerCaseAsciiOnly":
		return mapText(strings.ToLower)
	case "uppercase", "toUpperCase", "uppercased":
		return mapText(strings.ToUpper)
	case "trim", "trimIndent", "trimmingCharacters", "intern", "asString", "orEmpty", "toString", "toMap", "toMutableMap", "toList", "toSet", "toMutableList", "asSequence", "asIterable", "reversed", "sorted", "shuffled", "distinct", "toTypedArray", "asList", "filterNotNull", "drop", "dropFirst", "take", "dropLast", "filterValues", "eraseToAnyPublisher", "asStateFlow", "collectAsState", "collectAsStateWithLifecycle", "asReversed", "toImmutableList", "toPersistentList", "enumerated", "requireValue":
		if name == "toString" {
			var out []nativeValue
			for _, v := range on {
				if v.k == nCase {
					v = nativeValue{k: nStr, s: v.c.Name}
				} else if v.k != nStr {
					v = nativeValue{typ: "String"}
				}
				out = add(out, v)
			}
			return out
		}
		if name == "toMap" || name == "toMutableMap" {
			if m, ok := joinMaps([]nativeValue{{k: nMap}}, on); ok {
				return []nativeValue{m}
			}
		}
		return on
	case "filter", "filterNot", "filterKeys", "sortedBy", "sortedByDescending", "onEach", "mapValues", "compactMapValues":
		for _, v := range on {
			if v.k == nMap || v.k == nList {
				if name == "mapValues" || name == "compactMapValues" {
					m := nativeValue{k: nMap, open: v.open}
					for _, e := range v.entries {
						m.entries = append(m.entries, nativeEntry{e.keys, func() []nativeValue {
							vs := e.vals()
							if len(vs) != 1 {
								return unknownValue
							}
							return r.lambdaResult(c, env, vs[0])
						}})
					}
					return []nativeValue{m}
				}
				return []nativeValue{v}
			}
		}
		return on
	case "replace", "replacingOccurrences":
		a, okA := arg(0)
		b, okB := arg(1)
		if okA && okB && len(a) == 1 && len(b) == 1 {
			return mapText(func(s string) string { return strings.ReplaceAll(s, a[0], b[0]) })
		}
		return strs(nil, false)
	case "removePrefix", "removeSuffix", "plus", "appending":
		if m, ok := r.plusMap(on, args, env); ok && name == "plus" {
			return []nativeValue{m}
		}
		a, ok := arg(0)
		if !ok || len(a) != 1 {
			return strs(nil, false)
		}
		return mapText(func(s string) string {
			switch name {
			case "removePrefix":
				return strings.TrimPrefix(s, a[0])
			case "removeSuffix":
				return strings.TrimSuffix(s, a[0])
			}
			return s + a[0]
		})
	case "format":
		if len(on) == 1 && on[0].k == nType || c.X.X.Kind == code.Ident && c.X.X.Name == "String" {
			if len(args) > 0 {
				return r.format(args[0].X, args[1:], env)
			}
			return nil
		}
		return r.format(c.X.X, args, env)
	case "getString", "getText", "getStringOrNull":
		if len(args) > 0 {
			return r.resource(args[0].X, env)
		}
	case "let", "run", "map", "flatMap", "compactMap", "mapNotNull":
		if name == "let" || name == "run" {
			var out []nativeValue
			for _, v := range notNull(on) {
				out = add(out, r.lambdaResult(c, env, v)...)
			}
			if slices.ContainsFunc(on, func(v nativeValue) bool { return v.k == nNull }) {
				out = add(out, nativeValue{k: nNull})
			}
			return out
		}
		l := nativeValue{k: nList}
		optional := false
		for _, v := range on {
			if v.k == nNull {
				optional = true
				continue
			}
			if v.k != nList && v.k != nMap {
				if c.Scope.File.Swift && !strings.HasPrefix(v.typ, "[") {
					optional = true
					l.items = append(l.items, r.lambdaResult(c, env, v)...)
					continue
				}
				l.open = true
				continue
			}
			l.open = l.open || v.open
			for _, i := range r.items([]nativeValue{v}) {
				l.items = append(l.items, r.lambdaResult(c, env, i)...)
			}
		}
		if optional {
			return l.items
		}
		return []nativeValue{l}
	case "associate", "associateBy", "associateWith":
		m := nativeValue{k: nMap}
		for _, i := range r.items(on) {
			if i.k == nSome {
				m.open = true
				continue
			}
			for _, v := range r.lambdaResult(c, env, i) {
				if v.k == nPair {
					m.entries = append(m.entries, v.entries...)
				} else {
					m.open = true
				}
			}
		}
		return []nativeValue{m}
	case "apply", "also":
		if len(args) == 1 {
			for i, v := range on {
				if v.k == nMap || v.k == nList {
					on = slices.Clone(on)
					on[i] = r.filledIn(v, args[0].X, env)
				}
			}
		}
		return on
	case "merging":
		if m, ok := r.plusMap(on, args[:min(1, len(args))], env); ok {
			return []nativeValue{m}
		}
	case "getValue", "getOrDefault", "getOrElse", "get", "getOrNull":
		if len(args) > 0 && slices.ContainsFunc(on, func(v nativeValue) bool { return v.k == nMap || v.k == nList }) {
			vs := r.at(on, args[0].X, env)
			if name == "getOrDefault" && len(args) == 2 && slices.ContainsFunc(vs, func(v nativeValue) bool { return v.k == nNull || v.k == nSome }) {
				vs = add(notNull(vs), r.eval(args[1].X, env)...)
			}
			return vs
		}
	case "first", "last", "firstOrNull", "lastOrNull", "find", "random", "single", "elementAt", "randomElement":
		return r.items(on)
	case "joinToString", "joined":
		if ss, ok := r.joined(on, c, name, env); ok {
			return strs(ss, true)
		}
		return strs(nil, false)
	case "substring", "substringBefore", "substringAfter", "substringBeforeLast", "substringAfterLast", "replaceFirstChar", "capitalize", "capitalized", "padStart", "take_", "toJson", "ifEmpty_":
		return strs(nil, false)
	case "toInt", "toLong", "toDouble", "toFloat", "roundToInt", "toIntOrNull", "coerceAtLeast", "coerceAtMost", "size", "hashCode", "indexOf":
		return []nativeValue{{k: nNum}}
	case "isEmpty", "isNotEmpty", "isNullOrEmpty", "isNullOrBlank", "isBlank", "isNotBlank", "contains", "startsWith", "endsWith", "hasPrefix", "hasSuffix", "equals", "toBoolean", "any", "all", "none", "containsKey":
		return []nativeValue{{k: nBool}}
	case "values":
		if len(on) == 1 && on[0].k == nType {
			return r.library(on[0], "values", env)
		}
	case "init":
		return nil
	}
	if len(args) == 0 { // provider.get(), state.value()
		var out []nativeValue
		for _, v := range on {
			if v.k == nNull {
				continue
			}
			if vs := r.library(v, name, env); vs != nil {
				out = add(out, vs...)
			}
		}
		return out
	}
	return nil
}

// joined are the texts that c, a joinToString or joined call on the lists on,
// makes when every item is known.
func (r *nativeReader) joined(on []nativeValue, c *code.Node, name string, env *nativeEnv) ([]string, bool) {
	sep := []string{""}
	if name == "joinToString" {
		sep[0] = ", "
	}
	if len(c.Args) > 1 {
		return nil, false
	}
	if len(c.Args) == 1 {
		a := c.Args[0]
		ss, all := texts(r.eval(a.X, env))
		if a.Name != "" && a.Name != "separator" || !all || len(ss) != 1 {
			return nil, false
		}
		sep = ss
	}
	var out []string
	for _, v := range on {
		if v.k != nList || v.open || len(v.items) == 0 {
			return nil, false
		}
		one := []string{""}
		for i, item := range v.items {
			ss, all := texts([]nativeValue{item})
			if !all {
				return nil, false
			}
			if i > 0 {
				one = product(one, sep)
			}
			if one = product(one, ss); len(one) > nativeMaxTexts {
				return nil, false
			}
		}
		out = append(out, one...)
	}
	return out, len(out) > 0
}

func (r *nativeReader) plusMap(on []nativeValue, args []code.Arg, env *nativeEnv) (nativeValue, bool) {
	if len(args) == 0 {
		return nativeValue{}, false
	}
	return joinMaps(on, r.eval(args[0].X, env))
}

// expected is the type wanted where Swift's .name is.
func (r *nativeReader) expected(n *code.Node, env *nativeEnv) *code.Type {
	if t, ok := r.wanted[n]; ok {
		return t
	}
	r.wanted[n] = nil
	t := r.expect(n, env)
	r.wanted[n] = t
	return t
}

func (r *nativeReader) expect(n *code.Node, env *nativeEnv) *code.Type {
	p, child := n.Parent, n
	for p != nil && (p.Kind == code.Member || p.Kind == code.Call) && p.X == child {
		p, child = p.Parent, p // .buy(id: 1), .init(), .open.with(x)
	}
	if t, ok := r.wanted[child]; ok && t != nil && child != n {
		return t
	}
	valueOf := func(m *code.Node) *code.Type {
		for _, v := range r.eval(m, env) {
			if v.t != nil && v.k != nType {
				return v.t
			}
		}
		return nil
	}
	for ; p != nil; child, p = p, p.Parent {
		switch p.Kind {
		case code.Call:
			f, i := r.argTarget(p, child)
			if f != nil {
				return r.x.typeOf(f.Params[i].Type, r.scopeOf(f))
			}
			return r.onlyWith(n)
		case code.Pair:
			at := 0
			if child == p.Y {
				at = 1
			}
			if t, ok := r.mapType(p.Parent, at); ok {
				return t
			}
		case code.Tuple:
			typ, s := r.tupleFor(p)
			if a := code.TypeArgs(typ); len(a) == len(p.Kids) {
				return r.x.typeOf(a[slices.Index(p.Kids, child)], s)
			}
			return nil
		case code.If, code.Elvis, code.Block, code.List, code.Map:
			if p.Kind == code.If && child == p.X {
				return nil
			}
			if t, ok := r.wanted[p]; ok && t != nil {
				return t
			}
			if p.Kind == code.Elvis && child == p.Y {
				if t := valueOf(p.X); t != nil {
					return t
				}
			}
			if p.Kind == code.List {
				if t := r.elementType(p); t != nil {
					return t
				}
			}
		case code.Switch:
			for _, c := range p.Cases {
				if slices.Contains(c.Pats, child) {
					return valueOf(p.X)
				}
			}
		case code.Binary:
			other := p.X
			if child == p.X {
				other = p.Y
			}
			return valueOf(other)
		case code.Var:
			return r.x.typeOf(p.Type, p.Scope)
		case code.Assign:
			return valueOf(p.X)
		case code.Lambda:
			return r.lambdaWants(p, env)
		case code.Return:
			for l := p.Parent; l != nil; l = l.Parent {
				if l.Kind == code.Lambda {
					return r.lambdaWants(l, env)
				}
				if l.Kind == code.LocalFunc {
					break
				}
			}
			if fn := outerFunc(p); fn != nil {
				return r.x.typeOf(fn.Ret, r.scopeOf(fn))
			}
			return nil
		}
	}
	s := n.Scope
	if s.Func != nil {
		for _, q := range s.Func.Params {
			if q.Default == child {
				return r.x.typeOf(q.Type, s)
			}
		}
		if s.Func.Ret != "" {
			return r.x.typeOf(s.Func.Ret, s)
		}
	}
	if s.Prop != nil {
		return r.x.typeOf(s.Prop.Type, s)
	}
	return nil
}

// lambdaWants is the type of what the closure l has to return: that of the place
// it's called at once for, { ... }(), or what it's given to asks for.
func (r *nativeReader) lambdaWants(l *code.Node, env *nativeEnv) *code.Type {
	if l.Func.Ret != "" {
		return r.x.typeOf(l.Func.Ret, l.Scope)
	}
	p := l.Parent
	if p != nil && p.Kind == code.Call && p.X == l {
		return r.expected(p, env)
	}
	typ, s := "", l.Scope
	switch {
	case p != nil && p.Kind == code.Call:
		f, i := r.argTarget(p, l)
		if f == nil {
			return nil
		}
		typ, s = f.Params[i].Type, r.scopeOf(f)
	case p != nil && p.Kind == code.Var:
		typ = p.Type
	case p == nil && s.Prop != nil:
		typ = s.Prop.Type
	}
	if i := strings.LastIndex(typ, "->"); i >= 0 {
		return r.x.typeOf(strings.Trim(typ[i+2:], " )?"), s)
	}
	return nil
}

// tupleFor is the type the pair t is written for, through the branches and the
// closures called at once it's in.
func (r *nativeReader) tupleFor(t *code.Node) (string, *code.Scope) {
	for n := t; ; n = n.Parent {
		switch p := n.Parent; {
		case p == nil:
			return r.writtenFor(n)
		case p.Kind == code.If, p.Kind == code.Elvis, p.Kind == code.Switch, p.Kind == code.Block, p.Kind == code.Call && p.X == n:
		case p.Kind == code.Return:
			l := p.Parent
			for l != nil && l.Kind != code.Lambda && l.Kind != code.LocalFunc {
				l = l.Parent
			}
			if l == nil {
				return r.writtenFor(n)
			}
			if n = l; l.Func.Ret != "" {
				return l.Func.Ret, l.Scope
			}
			if l.Parent == nil || l.Parent.Kind != code.Call || l.Parent.X != l {
				return "", nil
			}
		case p.Kind == code.Lambda:
			if p.Func.Ret != "" {
				return p.Func.Ret, p.Scope
			}
		default:
			return r.writtenFor(n)
		}
	}
}

// mapType is the type of the keys (at is 0) or values (1) of the map m, from
// what it's written for.
func (r *nativeReader) mapType(m *code.Node, at int) (*code.Type, bool) {
	typ, s := r.writtenFor(m)
	if a := code.TypeArgs(typ); len(a) == 2 {
		return r.x.typeOf(a[at], s), true
	}
	return nil, false
}

// elementType is what a list written where a [Event] is wanted holds.
func (r *nativeReader) elementType(l *code.Node) *code.Type {
	typ, s := r.writtenFor(l)
	if a := code.TypeArgs(typ); len(a) > 0 {
		return r.x.typeOf(a[0], s)
	}
	return nil
}

// writtenFor is the type of what l is given to.
func (r *nativeReader) writtenFor(l *code.Node) (string, *code.Scope) {
	typ, s := "", l.Scope
	switch p := l.Parent; {
	case p != nil && p.Kind == code.Return || p == nil && s.Prop == nil || p != nil && p.Kind == code.Block && s.Func != nil && p == s.Func.Body:
		if s.Func != nil {
			typ = s.Func.Ret
		}
	case p == nil && s.Prop != nil:
		typ = s.Prop.Type
	case p != nil && p.Kind == code.Var:
		typ = p.Type
	case p != nil && p.Kind == code.Call:
		if f, i := r.argTarget(p, l); f != nil {
			typ, s = f.Params[i].Type, r.scopeOf(f)
		}
	}
	return typ, s
}

// onlyWith is the one type that has n's name as a case or static member, for a
// call the CLI can't see the declaration of.
func (r *nativeReader) onlyWith(n *code.Node) *code.Type {
	var found *code.Type
	for _, ts := range r.x.types {
		for _, t := range ts {
			if t.File.Test || r.x.caseOf(t, n.Name) == nil {
				continue
			}
			if found != nil && found != t {
				return nil
			}
			found = t
		}
	}
	return found
}

// argTarget is the parameter the argument a of c is for. Of several overloads it's
// the first whose type the app declares.
func (r *nativeReader) argTarget(c, a *code.Node) (*code.Func, int) {
	at := slices.IndexFunc(c.Args, func(x code.Arg) bool { return x.X == a })
	if at < 0 {
		return nil, 0
	}
	var fn *code.Func
	param := 0
	for _, v := range r.static(c) {
		f, p := v.f, -1
		switch {
		case v.k == nCase && v.c != nil && at < len(v.c.Params):
			f, p = &code.Func{Params: v.c.Params, File: v.t.File, Owner: v.t}, at
		case v.k == nFunc:
			for i, as := range match(v.f, c.Args) {
				if slices.Contains(as, at) {
					p = i
				}
			}
		}
		if p < 0 {
			continue
		}
		if r.x.typeOf(f.Params[p].Type, r.scopeOf(f)) != nil {
			return f, p
		}
		if fn == nil {
			fn, param = f, p
		}
	}
	return fn, param
}

// static is callees with no caller known, which is the same each time.
func (r *nativeReader) static(c *code.Node) []nativeValue {
	if vs, ok := r.called[c]; ok {
		return vs
	}
	r.called[c] = nil
	var vs []nativeValue
	r.fresh(func() { vs = r.callees(c, nil) })
	r.called[c] = vs
	return vs
}
