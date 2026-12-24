package ts

import (
	"strings"
	"testing"
)

func TestPlanComponentInit(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"mount-only effect": {
			"function App() {\n  useEffect(() => {\n    other();\n  }, []);\n  return <View />;\n}\n",
			"function App() {\n  useEffect(() => {\n    INIT();\n    other();\n  }, []);\n  return <View />;\n}\n",
		},
		"no effect": {
			"function App() {\n  return <View />;\n}\n",
			"function App() {\n  useEffect(() => {\n    INIT();\n  }, []);\n\n  return <View />;\n}\n",
		},
		"effect with dependencies isn't mount-only": {
			"function App() {\n  useEffect(() => {\n    changed();\n  }, [prop]);\n  return <View />;\n}\n",
			"function App() {\n  useEffect(() => {\n    INIT();\n  }, []);\n\n  useEffect(() => {\n    changed();\n  }, [prop]);\n  return <View />;\n}\n",
		},
		"arrow component": {
			"const App = () => {\n  return <View />;\n};\n",
			"const App = () => {\n  useEffect(() => {\n    INIT();\n  }, []);\n\n  return <View />;\n};\n",
		},
		"class with componentDidMount": { // rocketchat
			"class App extends React.Component {\n\tcomponentDidMount() {\n\t\tother();\n\t}\n\trender() {\n\t\treturn <View />;\n\t}\n}\n",
			"class App extends React.Component {\n\tcomponentDidMount() {\n\t\tINIT();\n\t\tother();\n\t}\n\trender() {\n\t\treturn <View />;\n\t}\n}\n",
		},
		"class without one": { // ledger
			"class App extends Component {\n  render() {\n    return <View />;\n  }\n}\n",
			"class App extends Component {\n  componentDidMount() {\n    INIT();\n  }\n\n  render() {\n    return <View />;\n  }\n}\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := module(t, tc.src)
			plan, ok := PlanComponentInit(m.Decls["App"], m.Src, "INIT();", "useEffect")
			if !ok {
				t.Fatal("no plan")
			}
			if got := apply(tc.src, plan.Edits...); got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestPlanComponentInitExpressionBody(t *testing.T) {
	src := "const App = () => <View />;\n"
	m := module(t, src)
	plan, ok := PlanComponentInit(m.Decls["App"], m.Src, "INIT();", "useEffect")
	if !ok {
		t.Fatal("no plan")
	}
	got := apply(src, plan.Edits...)
	tree := parse(t, got)
	defer tree.Close()
	if tree.RootNode().HasError() || !strings.Contains(got, "return") || !strings.Contains(got, "INIT();") {
		t.Errorf("got:\n%s", got)
	}
}

func TestWrapReturnsEveryReturn(t *testing.T) {
	src := `function Screen() {
  if (loading) return <Spinner />;
  if (!user) {
    return null;
  }
  const row = items.map(i => { return <Row i={i} />; });
  return user.ok ? <A /> : <B />;
}
`
	m := module(t, src)
	got := apply(src, WrapReturns(m.Decls["Screen"], m.Src, "<S>", "</S>")...)
	tree := parse(t, got)
	defer tree.Close()
	if tree.RootNode().HasError() {
		t.Fatalf("doesn't parse:\n%s", got)
	}
	if n := strings.Count(got, "<S>"); n != 2 {
		t.Errorf("%d wraps, want 2 (not null, not the callback's row):\n%s", n, got)
	}
	if !strings.Contains(got, "return null;") || !strings.Contains(got, "return <Row i={i} />;") {
		t.Errorf("wrapped what isn't the screen's own output:\n%s", got)
	}
}
