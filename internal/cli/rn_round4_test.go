package cli

import (
	"strings"
	"testing"
)

// Registration styles the recogniser used to miss; each test names the app it
// was cut from, when there is one.

const rnHome = "export const Home = () => <View />;\n"

func rnNav(screens string) string {
	return "const N = () => <Stack.Navigator>" + screens + "</Stack.Navigator>;\n"
}

func rnDoctorRow(t *testing.T, app *App, check, screen string) *DoctorResult {
	t.Helper()
	rows, err := doctorReactNative(app, rnScan(t, app))
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if rows[i].Check == check && (screen == "" || rows[i].Screen == screen) {
			return &rows[i]
		}
	}
	return nil
}

func TestRNChildFunctions(t *testing.T) { // Jitsi, Expensify
	app := rnApp(t, map[string]string{
		"src/nav.tsx": `import { Home } from './home';
const withProps = C => props => <C {...props} />;
const N = () => {
  const renderMap = () => <View />;
  return <Stack.Navigator>
    <Stack.Screen name="Home">{ Home }</Stack.Screen>
    <Stack.Screen name="Map">{renderMap}</Stack.Screen>
    <Stack.Screen name="Wrapped">{withProps(Other)}</Stack.Screen>
    <Stack.Screen name="OnlyOptions" options={{}}>{/* nothing */}</Stack.Screen>
  </Stack.Navigator>;
};
const Other = () => <View />;
`,
		"src/home.tsx": rnHome,
	})
	assertRows(t, app, "Home src/home.tsx", "Map src/nav.tsx", "Wrapped src/nav.tsx")
}

func TestRNBareScreenElements(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/a.tsx":    "const { Navigator, Screen } = createStackNavigator();\nconst N = () => <Navigator><Screen name=\"A\" component={A} /></Navigator>;\nconst A = () => <View />;\n",
		"src/b.tsx":    "const { Navigator, Screen: Page } = createStackNavigator();\nconst N = () => <Navigator><Page name=\"B\" component={B} /></Navigator>;\nconst B = () => <View />;\n",
		"src/c.tsx":    "const S = Stack.Screen;\nconst N = () => <Stack.Navigator><S name=\"C\" component={C} /></Stack.Navigator>;\nconst C = () => <View />;\n",
		"src/d.tsx":    "import { Navigator, Screen } from './stack';\nconst N = () => <Navigator><Screen name=\"D\" component={D} /></Navigator>;\nconst D = () => <View />;\n",
		"src/stack.ts": "export const { Navigator, Screen } = createStackNavigator();\n",
		// An app's own layout component, and a form library's field.
		"src/e.tsx": "import { Screen } from './ui';\nconst Input = () => <View />;\nexport const E = () => <Screen name=\"E\"><Field name=\"email\" component={Input} /></Screen>;\n",
	})
	assertRows(t, app, "A src/a.tsx", "B src/b.tsx", "C src/c.tsx", "D src/d.tsx")
}

func TestRNScreensInLoops(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"object values, one without a component", map[string]string{ // Rainbow
			"src/nav.tsx":   "import { Pages } from './pages';\n" + rnNav(`{Object.values(Pages).map(({ component, key }) => component && (<Stack.Screen component={component} key={key} name={key} />))}`),
			"src/pages.ts":  "import { A } from './a';\nexport const Pages = { default: { component: null, key: 'Default' }, a: { component: A, key: 'APage' }, b: { component: withX(B), key: 'BPage' } };\nconst B = () => <View />;\n",
			"src/a.tsx":     "export const A = () => <View />;\n",
			"src/unused.ts": "export const component = 1;\n",
		}, []string{"APage src/a.tsx", "BPage src/pages.ts"}},
		{"ids looked up in a map", map[string]string{ // iNaturalist
			"src/nav.tsx":  "import { STEPS } from './steps';\nconst MAP: Record<string, X> = { one: One, two: Two };\nconst One = () => <View />;\nconst Two = () => <View />;\n" + rnNav(`{STEPS.map(({ id }) => (<Stack.Screen key={id} name={id} component={MAP[id]} />))}`),
			"src/steps.ts": "export const STEPS = [{ id: 'one' }, { id: 'two' }] as const;\n",
		}, []string{"one src/nav.tsx", "two src/nav.tsx"}},
		{"array of items, by member, filtered", map[string]string{
			"src/nav.tsx": "const more = [{ name: 'B', component: B }];\nconst items = [{ name: 'A', component: A }, ...more];\nconst A = () => <View />;\nconst B = () => <View />;\n" + rnNav(`{items.filter(i => i.on).map(s => <Stack.Screen key={s.name} name={s.name} component={s.component} />)}`),
		}, []string{"A src/nav.tsx", "B src/nav.tsx"}},
		{"entries, and spread items", map[string]string{
			"src/nav.tsx": "const map = { A, [NAMES.B]: B };\nconst NAMES = { B: 'Bee' };\nconst list = [{ name: 'C', component: C, options: {} }];\nconst A = () => <View />;\nconst B = () => <View />;\nconst C = () => <View />;\n" + rnNav(`{Object.entries(map).map(([name, component]) => <Stack.Screen name={name} component={component} />)}{list.map(s => <Stack.Screen key={s.name} {...s} />)}`),
		}, []string{"A src/nav.tsx", "Bee src/nav.tsx", "C src/nav.tsx"}},
		{"modules by name", map[string]string{ // Ledger
			"src/nav.tsx": "import * as families from './families';\n" + rnNav(`{Object.keys(families).map(name => {
  const { component, options } = families[name as keyof typeof families];
  const screenComponent = component as React.ComponentType;
  return <Stack.Screen key={name} name={name} component={screenComponent} options={options} />;
})}`),
			"src/families/index.ts":          "export * from './cosmos';\nexport * from './tron';\n",
			"src/families/cosmos/index.ts":   "import * as CosmosFlow from './Flow';\nexport { CosmosFlow };\n",
			"src/families/cosmos/Flow.tsx":   "const component = () => <View />;\nconst options = {};\nexport { component, options };\n",
			"src/families/tron/index.ts":     "import * as TronVote from './Vote';\nexport { TronVote };\n",
			"src/families/tron/Vote.tsx":     "function Vote() { return <View />; }\nexport { Vote as component };\n",
			"src/families/tron/unrelated.ts": "",
		}, []string{"CosmosFlow src/families/cosmos/Flow.tsx", "TronVote src/families/tron/Vote.tsx"}},
		{"a loop in a loop", map[string]string{ // Ledger
			"src/nav.tsx": "const flows = { x: { screens: [{ name: 'X1', component: X1 }] }, y: {} };\nconst X1 = () => <View />;\n" + rnNav(`{Object.values(flows).flatMap(f => (f?.screens ?? []).map(({ name, component }) => <Stack.Screen name={name} component={component} />))}`),
		}, []string{"X1 src/nav.tsx"}},
		{"react-native-navigation", map[string]string{
			"src/nav.tsx": "const s = { A, B };\nconst A = () => <View />;\nconst B = () => <View />;\nObject.keys(s).forEach(k => Navigation.registerComponent(k, () => s[k]));\n",
		}, []string{"A src/nav.tsx", "B src/nav.tsx"}},
		{"a list the source doesn't settle stays one row", map[string]string{ // mittatb
			"src/nav.tsx":   "import { component } from './other';\n" + rnNav(`{config?.steps.map(({ name, component }) => <Stack.Screen name={name} component={component} />)}`),
			"src/other.tsx": "export const component = () => <View />;\n",
		}, []string{"component -"}},
	} {
		t.Run(tc.name, func(t *testing.T) { assertRows(t, rnApp(t, tc.files), tc.want...) })
	}
}

func TestRNSpreadProps(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/nav.tsx": "import { home } from './home';\n" + rnNav(`<Stack.Screen {...home} /><Stack.Screen name="Mine" {...home} />`) +
			"const M = () => React.createElement(Stack.Screen, { name: 'Made', component: Made });\nconst Made = () => <View />;\n",
		"src/home.tsx": "export const home = { name: 'Home', component: Home };\nconst Home = () => <View />;\n",
	})
	assertRows(t, app, "Home src/home.tsx", "Made src/nav.tsx", "Mine src/home.tsx")
}

func TestRNRequiresInsideFunctions(t *testing.T) { // Uniswap
	app := rnApp(t, map[string]string{
		"src/nav.tsx":  "const N = () => <Stack.Navigator>{__DEV__ && (() => { const { Home, Two: Second } = require('./home'); return <><Stack.Screen name=\"Home\" component={Home} /><Stack.Screen name=\"Two\" component={Second} /></>; })()}</Stack.Navigator>;\n",
		"src/home.tsx": rnHome + "export const Two = () => <View />;\n",
	})
	assertRows(t, app, "Home src/home.tsx", "Two src/home.tsx")
}

func TestRNPagesWithTabs(t *testing.T) {
	tab := "const Tabs = createMaterialTopTabNavigator();\nconst A = () => <View />;\n"
	t.Run("its own content", func(t *testing.T) { // Pixelfed
		app := rnApp(t, map[string]string{
			"src/nav.tsx":    "import Search from './search';\n" + rnNav(`<Stack.Screen name="Search" component={Search} />`),
			"src/search.tsx": tab + "export default function Search() {\n  if (loading) return <Text>Wait</Text>;\n  return <SafeAreaView><Stack.Screen options={{ title: 'x' }} /><View><Input placeholder=\"q\" /></View><Tabs.Navigator><Tabs.Screen name=\"A\" component={A} /></Tabs.Navigator></SafeAreaView>;\n}\n",
		})
		assertRows(t, app, "A src/search.tsx", "Search src/search.tsx")
		// Hosting it too would show each of A's campaigns twice.
		s, err := planIntegrateReactNative(app, rnScan(t, app))
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range s {
			if strings.Contains(x.Snippet, `name="Search"`) {
				t.Errorf("wraps the page around its tabs: %+v", x)
			}
		}
		r := rnDoctorRow(t, app, "screen", "Search")
		if r == nil {
			t.Fatal("no Search row")
		}
		if !strings.HasPrefix(r.Status, "warn:") || !strings.Contains(r.Note, "trackScreen") {
			t.Errorf("row = %+v", r)
		}
		report, err := buildStatus(app)
		if err != nil {
			t.Fatal(err)
		}
		if c := statusCheck(t, report, "screen.tracked:Search"); c.Status != CheckWarn || !strings.Contains(c.Manual, "trackScreen") {
			t.Errorf("tracked = %+v", c)
		}
		if c := statusCheck(t, report, "screen.overlay:Search"); c.Status != CheckPass {
			t.Errorf("overlay = %+v", c)
		}
	})
	t.Run("only a frame", func(t *testing.T) { // Notesnook, Rainbow, Expensify, Medusa
		app := rnApp(t, map[string]string{
			"src/nav.tsx": tab + rnNav(`<Stack.Screen name="Main" component={Main} />`) + `
const Main = () => {
  const back = () => <Text>Back</Text>;
  return <View style={x}><Overlay onPress={close} /><Provider><Tabs.Navigator tabBar={p => <Text>{p.x}</Text>} screenOptions={{ headerLeft: back }}><Tabs.Screen name="A" component={A} /></Tabs.Navigator></Provider><ResizeHandle /></View>;
};
`,
		})
		assertRows(t, app, "A src/nav.tsx")
	})
	t.Run("tabs known only at runtime", func(t *testing.T) { // Zulip
		app := rnApp(t, map[string]string{
			"src/nav.tsx": tab + rnNav(`<Stack.Screen name="Reactions" component={Reactions} />`) + `
const Reactions = ({ list }) => <Frame>
  <Tabs.Navigator>{list.map(r => <Tabs.Screen name={r.name} component={() => <Users ids={r.ids} />} />)}</Tabs.Navigator>
</Frame>;
`,
		})
		if got := rnRows(t, app); !strings.Contains(got, "Reactions src/nav.tsx") {
			t.Errorf("got:\n%s", got)
		}
		if got := integrateFiles(t, app); got != "src/nav.tsx" {
			t.Errorf("integrate edits %q", got)
		}
	})
}

func TestRNCommonJSComponents(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/nav.js": `const A = require('./a');
const { B } = require('./b');
import C from './c';
const All = require('./all');
const N = () => <S.Navigator><S.Screen name="A" component={A} /><S.Screen name="B" component={B} /><S.Screen name="C" component={C} /><S.Screen name="D" component={require('./d').default} /><S.Screen name="E" component={All.E} /><S.Screen name="F" component={require('./f')} /></S.Navigator>;
`,
		"src/a.js":   "const A = () => <View />;\nmodule.exports = A;\n",
		"src/b.js":   "const B = () => <View />;\nmodule.exports = { B };\n",
		"src/c.js":   "module.exports = class C extends React.Component { render() { return <View />; } };\n",
		"src/d.js":   "const D = () => <View />;\nexports.default = D;\n",
		"src/all.js": "module.exports.E = () => <View />;\n",
		"src/f.js":   "module.exports = require('./f2');\n",
		"src/f2.js":  "module.exports = () => <View />;\n",
	})
	assertRows(t, app, "A src/a.js", "B src/b.js", "C src/c.js", "D src/d.js", "E src/all.js", "F src/f2.js")
}

func TestRNCommonJSRoutes(t *testing.T) {
	app := rnApp(t, map[string]string{
		"package.json":    `{"main":"expo-router/entry","dependencies":{"react-native":"0.76.0","expo":"52","expo-router":"4"}}`,
		"app/_layout.tsx": "export default function L() { return <Stack />; }\n",
		"app/a.js":        "module.exports = () => <View />;\n",
		"app/helpers.js":  "module.exports = { one: 1 };\n",
	})
	assertRows(t, app, "/a app/a.js")
}

func TestRNConfigInVariables(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/a.tsx":      "import { createNativeStackNavigator as make } from '@react-navigation/native-stack';\nimport { config } from './config';\nconst g = { screens: { Grouped } };\nconst Grouped = () => <View />;\nconst One = createNativeStackNavigator(config);\nconst Two = createNativeStackNavigator({ groups: { G: g } });\nconst Three = make({ screens: { Renamed } });\nconst Renamed = () => <View />;\n",
		"src/config.tsx": "const Home = () => <View />;\nexport const config = { initialRouteName: 'Home', screens: { Home } };\n",
	})
	assertRows(t, app, "Grouped src/a.tsx", "Home src/config.tsx", "Renamed src/a.tsx")
}

func TestRNOldNavigationInVariables(t *testing.T) {
	app := rnApp(t, map[string]string{
		"package.json": `{"dependencies":{"react-native":"0.76.0","react-navigation":"4"}}`,
		"src/nav.js":   "import { createStackNavigator, StackNavigator } from 'react-navigation';\nconst routes = { Home: { screen: Home }, About };\nconst Home = () => <View />;\nconst About = () => <View />;\nconst S = createStackNavigator(routes);\nconst O = StackNavigator({ Old: { screen: Old } });\nconst Old = () => <View />;\n",
	})
	assertRows(t, app, "About src/nav.js", "Home src/nav.js", "Old src/nav.js")
}

func TestRNSourceFoldersNamedLikeOutput(t *testing.T) {
	screen := func(n string) string {
		return "const " + n + " = () => <View />;\n" + rnNav(`<Stack.Screen name="`+n+`" component={`+n+`} />`)
	}
	app := rnApp(t, map[string]string{
		".gitignore":                         "/feature\n/lib/\n",
		"src/screens/build/nav.tsx":          screen("Build"), // a workout app's "build your plan"
		"src/generated/nav.tsx":              screen("Generated"),
		"src/feature/nav.tsx":                screen("Feature"), // `/feature` is the root's only
		"feature/nav.tsx":                    screen("Ignored"),
		"build/nav.js":                       screen("Out"),
		"modules/m/build/nav.js":             screen("ModuleOut"),
		"android/app/build/generated/nav.js": screen("AndroidOut"),
	})
	assertRows(t, app, "Build src/screens/build/nav.tsx", "Feature src/feature/nav.tsx", "Generated src/generated/nav.tsx")
}

func TestRNUnreadRegistrationsAreReported(t *testing.T) {
	table := func(names ...string) string {
		out := "export const routeScreens = {\n"
		for _, n := range names {
			out += "  " + n + ": { Component: " + n + "Screen, queries: [q] },\n"
		}
		out += "};\n"
		for _, n := range names {
			out += "const " + n + "Screen = () => <View />;\n"
		}
		return out
	}
	base := func() map[string]string {
		return map[string]string{
			"src/nav.tsx":    rnNav(`<Stack.Screen name="Home" component={Home} />{all.map(register)}`) + rnHome,
			"src/routes.tsx": table("A", "B", "C", "D", "E", "F"),
		}
	}
	unread := func(t *testing.T, app *App) StatusCheck {
		t.Helper()
		report, err := buildStatus(app)
		if err != nil {
			t.Fatal(err)
		}
		return statusCheck(t, report, "screens.unread")
	}
	t.Run("a route table", func(t *testing.T) { // Eigen
		app := rnApp(t, base())
		assertRows(t, app, "Home src/nav.tsx")
		if r := rnDoctorRow(t, app, "unread-screens", ""); r == nil || r.File != "src/routes.tsx" || !strings.HasPrefix(r.Status, "warn:") {
			t.Errorf("doctor row = %+v", r)
		}
		c := unread(t, app)
		if c.Status != CheckWarn || !strings.Contains(c.Reason, "src/routes.tsx:1: routeScreens looks like a route table with 6 components") {
			t.Errorf("check = %s %q", c.Status, c.Reason)
		}
		if !strings.Contains(c.Manual, "object: routeScreens") || !strings.Contains(c.Manual, "component_key: Component") {
			t.Errorf("manual = %q", c.Manual)
		}
	})
	t.Run("silent once configured", func(t *testing.T) {
		f := base()
		f[".appstorys-cli.yaml"] = "version: 1\nscreens:\n  route_tables:\n    - object: routeScreens\n      component_key: Component\n"
		app := rnApp(t, f)
		if c := unread(t, app); c.Status != CheckPass {
			t.Errorf("check = %+v", c)
		}
		if got := rnRows(t, app); strings.Count(got, "\n") != 6 {
			t.Errorf("got:\n%s", got)
		}
	})
	t.Run("a wrapper that passes its props on", func(t *testing.T) {
		app := rnApp(t, map[string]string{
			"src/nav.tsx": "const AppScreen = (props) => <Stack.Screen {...props} />;\n" + rnNav(`<AppScreen name="Home" component={Home} />`) + rnHome,
		})
		c := unread(t, app)
		if c.Status != CheckWarn || !strings.Contains(c.Reason, "src/nav.tsx:1: couldn't read which screens Stack.Screen registers") || !strings.Contains(c.Manual, "screens.route_helpers") {
			t.Errorf("check = %+v", c)
		}
	})
	t.Run("a config built by a call", func(t *testing.T) { // Fleetbase
		app := rnApp(t, map[string]string{
			"src/nav.tsx": "const S = createNativeStackNavigator({ screens: Object.fromEntries(ORDER.map(n => [n, find(n)])) });\n",
		})
		if c := unread(t, app); c.Status != CheckWarn || !strings.Contains(c.Reason, "src/nav.tsx:1: couldn't read which screens createNativeStackNavigator registers") {
			t.Errorf("check = %+v", c)
		}
	})
	t.Run("not for other maps of components", func(t *testing.T) { // Bluesky, Ledger, IO
		app := rnApp(t, map[string]string{
			"src/nav.tsx":                   rnNav(`<Stack.Screen name="Home" component={Home} />`) + rnHome,
			"src/avatars.tsx":               strings.ReplaceAll(table("A", "B", "C", "D", "E", "F"), "Screen", "Emoji"),
			"src/landingScreen/banners.tsx": "export const banners = { a: { component: () => <View /> }, b: { component: () => <View /> }, c: { component: () => <View /> }, d: { component: () => <View /> }, e: { component: () => <View /> } };\n",
			"src/icons.tsx":                 "const I = () => <View />;\nexport const icons = { a: I, b: I, c: I, d: I, e: I, f: I };\n",
		})
		if c := unread(t, app); c.Status != CheckPass {
			t.Errorf("check = %+v", c)
		}
	})
	t.Run("not for Expo Router's options", func(t *testing.T) { // Streamyfin
		app := rnApp(t, map[string]string{
			"package.json":    `{"main":"expo-router/entry","dependencies":{"react-native":"0.76.0","expo":"52","expo-router":"4"}}`,
			"app/_layout.tsx": "import { Stack } from 'expo-router';\nexport default function L(p) { return <Stack><Stack.Screen {...p.player} /></Stack>; }\n",
			"app/index.tsx":   "export default () => <View />;\n",
		})
		if c := unread(t, app); c.Status != CheckPass {
			t.Errorf("check = %+v", c)
		}
	})
}

func TestRNTheSDKsOwnScreenIsNotARegistration(t *testing.T) { // Ledger, after integrate
	app := rnApp(t, map[string]string{
		"src/nav.tsx": "import { AppStorys } from '@appstorys/appstorys-react-native';\nimport { AppStorys as SDK, Screen } from '@appstorys/appstorys-react-native';\n" +
			rnNav(`<Stack.Screen name="Home" component={Home} /><Stack.Screen name="Two" component={Two} /><Stack.Screen name="Three" component={Three} />`) + `
const Home = () => { return <AppStorys.Screen name="Home">{useMemo(() => (<View />), [])}</AppStorys.Screen>; };
const Two = () => <SDK.Screen name="Two">{renderBody()}</SDK.Screen>;
const Three = (p) => <Screen name="Three" {...p}>{body}</Screen>;
`,
	})
	assertRows(t, app, "Home src/nav.tsx", "Three src/nav.tsx", "Two src/nav.tsx")
	if r := rnDoctorRow(t, app, "unread-screens", ""); r != nil {
		t.Errorf("row = %+v", r)
	}
}

func TestRNPageAroundNamedTabsWithoutSource(t *testing.T) { // Ledger's AnalyticsOptInPrompt
	app := rnApp(t, map[string]string{
		"src/nav.tsx": rnNav(`<Stack.Screen name="OptIn" component={OptIn} />`) +
			"const OptIn = () => <Tabs.Navigator><Tabs.Screen name=\"Main\" component={variants[active].main} /></Tabs.Navigator>;\n",
	})
	assertRows(t, app, "Main -")
}
