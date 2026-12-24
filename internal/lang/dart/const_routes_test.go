package dart

import "testing"

// `=> const Widget()` is the idiomatic builder (prefer_const_constructors), and
// what flutter/samples provider_shopper uses.
func TestGoRoutesConstBuilder(t *testing.T) {
	src := `final r = GoRouter(routes: [
  GoRoute(path: '/login', builder: (context, state) => const MyLogin()),
  GoRoute(path: '/b', builder: (c, s) => MyB()),
  GoRoute(path: '/d', builder: (c, s) => const MyD(key: k)),
]);`
	tree := parse(t, src)
	got := GoRoutes(tree, []byte(src))
	want := []string{"MyLogin", "MyB", "MyD"}
	if len(got) != len(want) {
		t.Fatalf("GoRoutes() = %+v, want %d routes", got, len(want))
	}
	for i, w := range want {
		if got[i].WidgetName != w {
			t.Errorf("route %d widget = %q, want %q", i, got[i].WidgetName, w)
		}
		expr := src[got[i].ExprStart:got[i].ExprEnd]
		if expr[len(expr)-1] != ')' || (expr[0] != 'c' && expr[0] != 'M') {
			t.Errorf("route %d expression = %q, want the whole returned widget", i, expr)
		}
	}
}

func TestMaterialAppRoutesConstBuilder(t *testing.T) {
	src := `final a = MaterialApp(routes: {'/': (context) => const Home(), '/s': (context) => Settings()});`
	tree := parse(t, src)
	got := MaterialAppRoutes(tree, []byte(src))
	if len(got) != 2 || got[0].WidgetName != "Home" || got[1].WidgetName != "Settings" {
		t.Fatalf("MaterialAppRoutes() = %+v, want Home and Settings", got)
	}
}

// A route the CLI already wrapped resolves to the screen inside, and records
// the name it is tracked as.
func TestGoRoutesWrapped(t *testing.T) {
	for _, src := range []string{
		`final r = GoRoute(path: '/c', builder: (c, s) => AppStorysScreen(name: 'Cart', child: const MyCart()));`,
		`final r = GoRoute(path: '/c', builder: (c, s) => const AppStorysScreen(name: 'Cart', child: MyCart()));`,
	} {
		tree := parse(t, src)
		got := GoRoutes(tree, []byte(src))
		if len(got) != 1 || got[0].WidgetName != "MyCart" || got[0].Wrapped != "Cart" {
			t.Errorf("GoRoutes(%s) = %+v, want MyCart wrapped as Cart", src, got)
		}
	}
}

// const constructor calls are calls: `const AppStorysScreen(...)` must still be
// found once the analyzer's prefer_const_constructors has added the const.
func TestExtractConstObject(t *testing.T) {
	src := `final w = const AppStorysScreen(name: 'Cart', child: MyCart());`
	tree := parse(t, src)
	calls := Extract(tree, []byte(src))
	found := false
	for _, c := range calls {
		if len(c.Parts) == 1 && c.Parts[0] == "AppStorysScreen" && len(c.Args) == 2 && c.Args[0].Name == "name" {
			found = true
		}
	}
	if !found {
		t.Errorf("Extract() = %+v, want the const AppStorysScreen call with its arguments", calls)
	}
}

// `static const routeName` keys are the usual idiom (Flutter Gallery's studies:
// CraneApp.defaultRoute); the source text stands in for the path.
func TestMaterialAppRoutesConstantKeys(t *testing.T) {
	src := `final a = MaterialApp(routes: {CraneApp.defaultRoute: (context) => const _Home(), homeRoute: (c) => Home(), '/x': (c) => X()});`
	tree := parse(t, src)
	got := MaterialAppRoutes(tree, []byte(src))
	want := [][2]string{{"CraneApp.defaultRoute", "_Home"}, {"homeRoute", "Home"}, {"/x", "X"}}
	if len(got) != len(want) {
		t.Fatalf("MaterialAppRoutes() = %+v, want %d routes", got, len(want))
	}
	for i, w := range want {
		if got[i].Path != w[0] || got[i].WidgetName != w[1] {
			t.Errorf("route %d = (%q, %q), want (%q, %q)", i, got[i].Path, got[i].WidgetName, w[0], w[1])
		}
	}
}

// AppFlowy's shape: a constant path, a block-body pageBuilder returning a
// page that wraps the screen.
func TestGoRoutesConstantPathAndPageBuilder(t *testing.T) {
	src := `GoRoute r() {
  return GoRoute(
    path: MobileHomeSettingPage.routeName,
    pageBuilder: (context, state) {
      return const MaterialExtendedPage(child: MobileHomeSettingPage(), name: MobileHomeSettingPage.routeName);
    },
  );
}`
	got := GoRoutes(parse(t, src), []byte(src))
	if len(got) != 1 || got[0].Path != "MobileHomeSettingPage.routeName" {
		t.Fatalf("GoRoutes() = %+v, want the route with its constant path", got)
	}
	var names []string
	for _, w := range got[0].Chain {
		names = append(names, w.Name)
	}
	if len(names) != 2 || names[0] != "MaterialExtendedPage" || names[1] != "MobileHomeSettingPage" {
		t.Errorf("chain = %v, want [MaterialExtendedPage MobileHomeSettingPage]", names)
	}
}
