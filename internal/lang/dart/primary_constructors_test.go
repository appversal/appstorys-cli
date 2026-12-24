package dart

import (
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/extract"
)

// Dart 3.13 primary constructors: every header, parameter and body form in the
// feature specification (dart-lang/language, accepted/3.13), each checked
// against `dart analyze` 3.13.4. Column 2 is the class Classes must report,
// "" for declarations that aren't classes.
func TestPrimaryConstructorForms(t *testing.T) {
	for _, c := range []struct{ name, class, super, src string }{
		{"empty", "A", "", `class A() {}`},
		{"semicolon body", "A", "", `class A();`},
		{"const", "A", "W", `class const A({super.key}) extends W {}`},
		{"state", "_AState", "State", `class _AState() extends State<A> {}`},
		{"positional declaring", "A", "", `class A(var int x, final int y);`},
		{"optional positional", "A", "", `class A(final int x, [final int y = 0]);`},
		{"named and required", "A", "", `class A({required final int x, var int? y, final String s = 'a'});`},
		{"trailing comma", "A", "W", "class const A({\n  super.key,\n  required final int id,\n}) extends W {}"},
		{"field parameter", "A", "", `class A(this.a) { final int a; }`},
		{"function parameter", "A", "", `class A(final int Function(int) cb, void other(int x));`},
		{"parameter annotation", "A", "", `class A({@override required final int x}) {}`},
		{"named constructor", "A", "", `class const A._(final int v);`},
		{"new constructor", "A", "", `class A.new(final int v);`},
		{"generic", "A", "W", `class const A<T extends Object?>.of(final T v) extends W<T> with M implements I {}`},
		{"modifiers", "A", "W", `final class const A(final String m) extends W;`},
		{"sealed", "A", "", `sealed class const A();`},
		{"abstract", "A", "W", `abstract class A<T>() extends W<T> { T get v; }`},
		{"body part", "A", "", `class A(var int x) { this : assert(x > 0) { print(x); } }`},
		{"initializers only", "A", "W", `class A(int x) extends W { final int y; this : y = x, super(x); }`},
		{"block only", "A", "", `class A() { this { print('a'); } }`},
		{"bare this", "A", "", "class A() {\n  /// doc\n  this;\n}"},
		{"new heads", "A", "", `class A { final int x; new(this.x); const new named(this.x) : assert(x > 0); }`},
		{"factory heads", "A", "", `class A { const new _(); factory() => const A._(); factory fromJson(Object j) => A(); }`},
		{"redirecting factory", "A", "", `class A { const factory({int x}) = _A; }`},
		{"enum", "", "", `enum const E(final int n) { one(1), two(2); int get d => n * 2; }`},
		{"enum empty", "", "", `enum E() { a, b }`},
		{"extension type", "", "", `extension type const Id._(final String v) { int get l => v.length; }`},
		{"mixin semicolon", "", "", `mixin M;`},
	} {
		t.Run(c.name, func(t *testing.T) {
			tree := parse(t, c.src)
			if tree.RootNode().HasError() {
				t.Fatalf("doesn't parse: %s", tree.RootNode().ToSexp())
			}
			got := Classes(tree, []byte(c.src), "a.dart")
			if c.class == "" {
				if len(got) != 0 {
					t.Errorf("Classes() = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Name != c.class || got[0].Supertype != c.super {
				t.Errorf("Classes() = %+v, want %s extends %q", got, c.class, c.super)
			}
		})
	}
}

// Insert points are byte offsets into the original file: non-ASCII text before
// them must not shift them.
func TestPrimaryConstructorEditOffsets(t *testing.T) {
	src := `// ♞ café
class const Board({super.key, final String title = '♔'}) extends StatefulWidget {
  @override
  State<Board> createState() => _BoardState();
}

class _BoardState() extends State<Board> {
  this {
    print('♛');
  }

  @override
  void initState() {
    super.initState();
  }

  @override
  Widget build(BuildContext context) {
    return const Text('é');
  }
}
`
	tree, b := parse(t, src), []byte(src)
	if ci := Classes(tree, b, "a.dart"); len(ci) != 2 || ci[1].StateOf != "Board" {
		t.Fatalf("Classes() = %+v, want Board and its State", ci)
	}
	at, ok := LocateClassBody(tree, b, "_BoardState")
	if !ok || !strings.HasSuffix(src[:at], "class _BoardState() extends State<Board> {") {
		t.Errorf("LocateClassBody = %d, %v", at, ok)
	}
	at, ok = LocateClassMethod(tree, b, "_BoardState", "initState")
	if !ok || !strings.HasSuffix(src[:at], "void initState() {") {
		t.Errorf("LocateClassMethod = %d, %v", at, ok)
	}
	start, end, ok := LocateBuildResult(tree, b, "_BoardState")
	if !ok || src[start:end] != "const Text('é')" {
		t.Errorf("LocateBuildResult = %d..%d, %v", start, end, ok)
	}
}

// `this : super(...)` passes arguments up just as `A() : super(...)` does, with
// the parameters declared in the class header.
func TestSuperCallsPrimaryConstructor(t *testing.T) {
	for name, src := range map[string]string{
		"initializers only": `class A(final String id, {String? s}) extends E { this : super('buy', id); }`,
		"with a body":       `class A(final String id, {String? s}) extends E { this : super('buy', id) { print(id); } }`,
		"new head":          `class A extends E { new(String id, {String? s}) : super('buy', id); }`,
		"old, with a body":  `class A extends E { A(String id, {String? s}) : super('buy', id) { print(id); } }`,
	} {
		t.Run(name, func(t *testing.T) {
			got := SuperCalls(parse(t, src), []byte(src))
			if len(got) != 1 {
				t.Fatalf("SuperCalls() = %+v, want one", got)
			}
			sc := got[0]
			if sc.Class != "A" || sc.Superclass != "E" || len(sc.Args) != 2 || argText(sc.Args[0]) != "'buy'" || argText(sc.Args[1]) != "id" {
				t.Errorf("SuperCalls() = %+v", sc)
			}
			if len(sc.Params) != 2 || sc.Params[0] != (Param{Name: "id"}) || sc.Params[1] != (Param{Name: "s", Named: true}) {
				t.Errorf("Params = %+v, want id and named s", sc.Params)
			}
		})
	}
}

func argText(a extract.Arg) string { return a.Text }
