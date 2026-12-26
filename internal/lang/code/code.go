// Package code is the part of a Kotlin or Swift file that says which values its
// calls send: types, functions, properties and expressions, with what the two
// languages share written the same way. internal/lang/kotlin and
// internal/lang/swift make it from their own syntax trees, so the CLI's event
// reader follows both languages with one set of rules.
package code

import "strings"

// Kind says which fields of a Node are set.
type Kind uint8

const (
	Other       Kind = iota // Kids are the expressions in it
	Str                     // a string: Kids are Text and the expressions in it
	Text                    // Name is the text
	Num                     // a number
	Bool                    // Name is true or false
	Null                    // null, nil
	Ident                   // Name
	This                    // this, self; Name is the label in this@Name
	Super                   // super
	Member                  // X.Name; X is nil in Swift's .name
	Call                    // X(Args)
	Index                   // X[Args]
	If                      // if X then Y else Z; Z may be nil
	Switch                  // when or switch over X (nil without one); Name is the subject's variable
	Elvis                   // X ?: Y, X ?? Y
	Binary                  // X Name Y
	Not                     // !X
	Cast                    // X as Type
	IsType                  // X is Type; X is nil in a case
	List                    // Kids
	Map                     // Kids are Pairs
	Pair                    // X to Y
	Tuple                   // Kids, with their Names in Swift's (name: x)
	Lambda                  // Func
	Block                   // Kids are statements
	Var                     // Names = X, of type Type
	Assign                  // X Name Y, Name is =, += ...
	Return                  // X, may be nil
	For                     // Names over X, Y is the body
	Object                  // T, an object expression
	Ref                     // X::Name or ::Name
	ClassRef                // X::class, X.self
	KeyPath                 // \.Name, or \.a.b with Names
	LocalFunc               // Func, declared in a block
	Cond                    // Kids that all hold, of an if or guard
	Bind                    // if let Names = X
	CasePattern             // Name, a case, giving its values Names; X is the value matched, or nil
)

// Node is an expression or statement.
type Node struct {
	Kind       Kind
	Name       string
	Type       string
	X, Y, Z    *Node
	Kids       []*Node
	Args       []Arg
	Cases      []Case
	Names      []string // "" for one that's skipped
	Taken      bool     // Var: Names are the parts of X, not X itself
	Mutable    bool     // Var: it can be assigned again
	Func       *Func
	T          *Type
	Start, End uint
	Line, Col  int
	Parent     *Node
	Scope      *Scope
}

// Arg is an argument of a call.
type Arg struct {
	Name     string
	X        *Node
	Spread   bool // *X
	Trailing bool // a lambda after the parentheses
}

// Case is a branch of a Switch.
type Case struct {
	Pats []*Node
	If   *Node // what has to hold too: case .a where on
	Else bool
	Body *Node
}

// Scope is what a piece of code is written in.
type Scope struct {
	File *File
	Type *Type // the innermost type, if any
	Func *Func // the function whose body it is, if any
	Prop *Prop // or the property
}

// File is one source file.
type File struct {
	Path    string
	Package string
	Imports []Import
	Types   []*Type // the ones not in another type
	Funcs   []*Func // functions and properties outside a type
	Props   []*Prop
	Aliases map[string]string // typealias → type
	Named   map[string]string // the name of what an import brings in → its path
	Locals  []*Type           // types declared in a function
	Calls   []*Node           // every call
	Refs    []*Node           // every X::Name, and in Swift every name that isn't called
	Sets    []*Node           // every x.name = y
	Swift   bool
	Test    bool // a test's
	Src     []byte
}

// Import is one import line.
type Import struct {
	Path  string // com.app.Events, or a Swift module
	Alias string
	Star  bool
}

// Type is a class, object, enum, struct, interface, protocol or Swift extension.
type Type struct {
	Name     string
	Path     string // its full name: package and outer types included
	Kind     string // class, object, enum, struct, interface, extension
	Abstract bool   // an interface, or a class that can't be made
	Supers   []SuperType
	Ctors    []*Func
	Funcs    []*Func
	Props    []*Prop
	Cases    []*EnumCase
	Types    []*Type
	Aliases  map[string]string
	Outer    *Type
	At       *Node // the expression an anonymous object is made by
	File     *File
	Local    bool
	Private  bool // to its file
}

// SuperType is a type another one extends, with what its constructor gets.
type SuperType struct {
	Name string
	Args []Arg
}

// EnumCase is a value of an enum.
type EnumCase struct {
	Name   string
	Args   []Arg   // Kotlin: what the constructor gets
	Raw    *Node   // Swift: its raw value
	Params []Param // Swift: its associated values
	Body   *Type   // Kotlin: what it overrides
	Owner  *Type
}

// Func is a function, method, constructor, getter or lambda.
type Func struct {
	Name       string
	Recv       string // the type it extends
	Params     []Param
	Body       *Node // a Block, or the expression it returns
	Ret        string
	Owner      *Type
	File       *File
	Static     bool
	Ctor       bool
	Lambda     *Node // the node it's written in, for a lambda
	Supers     []Arg // a constructor's this(...) or super(...) arguments
	ToSelf     bool  // Supers is for another constructor of the same type
	Line       int
	Preview    bool // it only shows a component in the editor
	Memberwise bool // the constructor Swift gives a type that writes none
}

// Param is a parameter.
type Param struct {
	Label   string // Swift: what a call writes, _ for nothing; else the name
	Name    string
	Type    string
	Default *Node
	Vararg  bool
	Prop    bool // it's a property of the type too
}

// Prop is a property or global.
type Prop struct {
	Name     string
	Recv     string
	Type     string
	Value    *Node
	Lazy     bool // Value is what `by` is given
	Get      *Func
	Sets     []*Func // what runs when it is set
	Static   bool
	Mutable  bool
	Abstract bool
	Attr     *Node   // Swift: the property wrapper's argument
	Wrapper  string  // Swift: the property wrapper
	Alts     []*Prop // Swift: the same property in the other branches of an #if
	Owner    *Type
	File     *File
}

// Walk visits n and what's in it, but not local types' members. It doesn't go
// into a node visit returns false for.
func Walk(n *Node, visit func(*Node) bool) {
	if n == nil || !visit(n) {
		return
	}
	Walk(n.X, visit)
	Walk(n.Y, visit)
	Walk(n.Z, visit)
	for _, k := range n.Kids {
		Walk(k, visit)
	}
	for _, a := range n.Args {
		Walk(a.X, visit)
	}
	for _, c := range n.Cases {
		for _, p := range c.Pats {
			Walk(p, visit)
		}
		Walk(c.If, visit)
		Walk(c.Body, visit)
	}
	if n.Func != nil && (n.Kind == Lambda || n.Kind == LocalFunc) {
		for _, p := range n.Func.Params {
			Walk(p.Default, visit)
		}
		Walk(n.Func.Body, visit)
	}
}

// Adopt gives n's children their parents, and everything in n its scope, and
// lists its calls and references in the scope's file.
func Adopt(n *Node, s *Scope) {
	if n == nil {
		return
	}
	n.Scope = s
	switch n.Kind {
	case Call:
		s.File.Calls = append(s.File.Calls, n)
	case Assign:
		if n.X != nil && n.X.Kind == Member && n.X.X != nil {
			s.File.Sets = append(s.File.Sets, n)
		}
	case Ref:
		s.File.Refs = append(s.File.Refs, n)
	case Ident, Member:
		if s.File.Swift && !(n.Parent != nil && (n.Parent.Kind == Call || n.Parent.Kind == Member) && n.Parent.X == n) {
			s.File.Refs = append(s.File.Refs, n)
		}
	}
	child := func(c *Node) {
		if c != nil {
			c.Parent = n
			Adopt(c, s)
		}
	}
	child(n.X)
	child(n.Y)
	child(n.Z)
	for _, k := range n.Kids {
		child(k)
	}
	for _, a := range n.Args {
		child(a.X)
	}
	for _, c := range n.Cases {
		for _, p := range c.Pats {
			child(p)
		}
		child(c.If)
		child(c.Body)
	}
	if n.Kind == Object && n.T != nil {
		n.T.Outer, n.T.At = s.Type, n
	}
	if n.Func != nil {
		n.Func.File = s.File
		for _, p := range n.Func.Params {
			child(p.Default)
		}
		child(n.Func.Body)
	}
}

// AdoptFile does so for everything in f.
func AdoptFile(f *File) {
	var props func(ps []*Prop, t *Type)
	props = func(ps []*Prop, t *Type) {
		for _, p := range ps {
			props(p.Alts, t)
			p.File, p.Owner = f, t
			s := &Scope{File: f, Type: t, Prop: p}
			Adopt(p.Value, s)
			Adopt(p.Attr, s)
			if p.Get != nil {
				p.Get.File, p.Get.Owner = f, t
				Adopt(p.Get.Body, &Scope{File: f, Type: t, Prop: p, Func: p.Get})
			}
			for _, fn := range p.Sets {
				fn.File, fn.Owner = f, t
				Adopt(fn.Body, &Scope{File: f, Type: t, Prop: p, Func: fn})
			}
		}
	}
	funcs := func(fs []*Func, t *Type) {
		for _, fn := range fs {
			fn.File, fn.Owner = f, t
			s := &Scope{File: f, Type: t, Func: fn}
			for _, p := range fn.Params {
				if !fn.Memberwise { // its defaults are the properties'
					Adopt(p.Default, s)
				}
			}
			for _, a := range fn.Supers {
				Adopt(a.X, s)
			}
			Adopt(fn.Body, s)
		}
	}
	var adopt func(t *Type, path string)
	adopt = func(t *Type, path string) {
		t.File, t.Path = f, strings.TrimPrefix(path+"."+t.Name, ".")
		funcs(t.Ctors, t)
		for _, sup := range t.Supers {
			s := &Scope{File: f, Type: t}
			if len(t.Ctors) > 0 {
				s.Func = t.Ctors[0]
			}
			for _, a := range sup.Args {
				Adopt(a.X, s)
			}
		}
		props(t.Props, t)
		funcs(t.Funcs, t)
		for _, c := range t.Cases {
			c.Owner = t
			for _, a := range c.Args {
				Adopt(a.X, &Scope{File: f, Type: t})
			}
			Adopt(c.Raw, &Scope{File: f, Type: t})
			if c.Body != nil {
				c.Body.Outer = t
				adopt(c.Body, t.Path)
			}
		}
		for _, in := range t.Types {
			in.Outer = t
			adopt(in, t.Path)
		}
	}
	props(f.Props, nil)
	funcs(f.Funcs, nil)
	for _, t := range f.Types {
		adopt(t, f.Package)
	}
	for _, t := range f.Locals {
		t.Local = true
		adopt(t, f.Path)
	}
}

// Source is n's source text.
func (n *Node) Source() string {
	if n == nil || n.Scope == nil || n.End > uint(len(n.Scope.File.Src)) {
		return ""
	}
	return string(n.Scope.File.Src[n.Start:n.End])
}

// BaseType is a written type's own name: Set for `Set<Event>?`, a.B for `a.B`.
func BaseType(t string) string {
	t = strings.TrimSpace(t)
	for _, p := range []string{"any ", "some ", "inout ", "@escaping ", "@autoclosure ", "@JvmSuppressWildcards "} {
		t = strings.TrimPrefix(t, p)
	}
	if in := strings.TrimRight(t, "?!"); strings.HasPrefix(in, "(") && strings.HasSuffix(in, ")") && !strings.ContainsAny(in, ",>") {
		return BaseType(in[1 : len(in)-1]) // (any Analytics)?
	}
	if strings.HasPrefix(t, "(") || strings.Contains(t, "->") {
		return ""
	}
	if i := strings.IndexByte(t, '<'); i >= 0 {
		t = t[:i]
	}
	return strings.Trim(t, "?! ")
}

// TypeArgs are a written type's arguments: Event for `Set<Event>` and `[Event]`.
func TypeArgs(t string) []string {
	if t := strings.Trim(strings.TrimSpace(t), "?!"); strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") { // a pair's
		parts := split(t[1:len(t)-1], ',')
		for i, p := range parts {
			if ls := split(p, ':'); len(ls) == 2 {
				p = ls[1]
			}
			parts[i] = strings.TrimSpace(p)
		}
		return parts
	}
	t = strings.Trim(strings.TrimSpace(t), "?!")
	var in string
	if i := strings.IndexByte(t, '<'); i >= 0 && strings.HasSuffix(t, ">") {
		in = t[i+1 : len(t)-1]
	} else if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
		in = t[1 : len(t)-1]
		if parts := split(in, ':'); len(parts) == 2 {
			return []string{strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])}
		}
	}
	if in == "" {
		return nil
	}
	parts := split(in, ',')
	for i, p := range parts {
		p = strings.TrimSpace(p)
		for _, v := range []string{"out ", "in "} {
			p = strings.TrimPrefix(p, v)
		}
		parts[i] = p
	}
	return parts
}

// split cuts s at each sep that's in no brackets.
func split(s string, sep byte) []string {
	var out []string
	depth, from := 0, 0
	for i := range len(s) {
		switch s[i] {
		case '<', '(', '[':
			depth++
		case '>':
			if i == 0 || s[i-1] != '-' {
				depth--
			}
		case ')', ']':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, s[from:i])
				from = i + 1
			}
		}
	}
	return append(out, s[from:])
}
