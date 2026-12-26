package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
)

// The apps in this file are cut down from open-source ones; each test names the
// app whose shape it keeps.

func rnApp(t *testing.T, files map[string]string) *App {
	t.Helper()
	root := t.TempDir()
	if _, ok := files["package.json"]; !ok {
		files["package.json"] = `{"dependencies":{"react-native":"0.76.0"}}`
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(config.LoadOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return &App{Config: cfg, Root: root}
}

func rnScan(t *testing.T, app *App) []extract.CallSite {
	t.Helper()
	sites, err := scanPlatform(app, project.ProjectInfo{Platform: project.ReactNative})
	if err != nil {
		t.Fatal(err)
	}
	return sites
}

// rnRows renders doctor's screen rows as "name file" lines.
func rnRows(t *testing.T, app *App) string {
	t.Helper()
	rows, err := doctorReactNative(app, rnScan(t, app))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		if r.Check == "screen" {
			out = append(out, r.Screen+" "+r.File)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func read(t *testing.T, app *App, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(app.Root, file))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := parse.NewPool(ts.Language(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tree, err := pool.Parse(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if hasSyntaxError(tree.RootNode()) {
		t.Errorf("%s doesn't parse:\n%s", file, data)
	}
	return string(data)
}

// rnInit applies init and returns the one file it changed.
func rnInit(t *testing.T, app *App) (file, body string) {
	t.Helper()
	s, err := planInitReactNative(app, rnScan(t, app))
	if err != nil {
		t.Fatal(err)
	}
	if len(s) == 0 {
		t.Fatal("init proposed nothing")
	}
	if err := applySuggestions(app.Root, s); err != nil {
		t.Fatal(err)
	}
	rows, err := doctorReactNative(app, rnScan(t, app))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Check != "screen" && r.Status != "pass" {
			t.Errorf("after init, %s: %s", r.Check, r.Status)
		}
	}
	return s[0].File, read(t, app, s[0].File)
}

const expoPkg = `{"main":"%s","dependencies":{"react-native":"0.76.0","expo":"52"%s}}`

func TestRNInitRoot(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		file  string
		want  []string // in order
	}{
		"expo router layout (obytes)": {
			files: map[string]string{
				"package.json":        fmt.Sprintf(expoPkg, "expo-router/entry", `,"expo-router":"4"`),
				"src/app/_layout.tsx": "import * as React from 'react';\nimport { Stack } from 'expo-router';\n\nexport default function RootLayout() {\n  return <Stack />;\n}\n",
				"src/app/index.tsx":   "export default function Home() { return <View />; }\n",
			},
			file: "src/app/_layout.tsx",
			want: []string{"import { AppStorys } from", "RootLayout() {", "React.useEffect(() => {", "AppStorys.initialize(process.env.EXPO_PUBLIC_APPSTORYS_APP_ID ?? '', process.env.EXPO_PUBLIC_APPSTORYS_ACCOUNT_ID ?? '')"},
		},
		"registerRootComponent of a conditional Sentry.wrap (eigen)": {
			files: map[string]string{
				"package.json": fmt.Sprintf(expoPkg, "index.js", ""),
				"index.js":     "import { registerRootComponent } from 'expo';\nimport { App } from './src/App';\nregisterRootComponent(App);\n",
				"src/App.tsx":  "import { useEffect } from 'react';\nconst InnerApp = () => {\n  return <Main />;\n};\nconst Wrapped = !__DEV__ ? Sentry.wrap(InnerApp) : InnerApp;\nexport const App = Wrapped;\n",
			},
			file: "src/App.tsx",
			want: []string{"InnerApp = () => {", "  useEffect(() => {\n    AppStorys.initialize("},
		},
		"share extension registered first (mattermost)": {
			files: map[string]string{
				"index.ts":              "import { AppRegistry } from 'react-native';\nimport ShareExtension from './share_extension';\nimport App from './App';\nAppRegistry.registerComponent('MattermostShare', () => ShareExtension);\nAppRegistry.registerComponent('Mattermost', () => App);\n",
				"share_extension.tsx":   "export default function ShareExtension() { return <View />; }\n",
				"App.tsx":               "export default function App() {\n  return <View />;\n}\n",
				"App.test.tsx":          "AppRegistry.registerComponent('T', () => Test);\n",
				"node_modules/x/a.json": "{}",
			},
			file: "App.tsx",
			want: []string{"import { useEffect } from 'react'", "function App() {", "AppStorys.initialize(process.env.APPSTORYS_APP_ID"},
		},
		"react-native-navigation listener (mattermost 2.32)": {
			files: map[string]string{
				"index.ts": "import { Navigation } from 'react-native-navigation';\nimport { start } from './start';\nNavigation.events().registerAppLaunchedListener(async () => {\n  start();\n});\n",
				"start.ts": "export function start() {}\n",
			},
			file: "index.ts",
			want: []string{"registerAppLaunchedListener(async () => {", "AppStorys.initialize(", "start();"},
		},
		"class behind require().default (rocketchat)": {
			files: map[string]string{
				"index.js":        "import './app/register';\n",
				"app/register.ts": "import { AppRegistry } from 'react-native';\nAppRegistry.registerComponent('RocketChat', () => require('./index').default);\n",
				"app/index.tsx":   "import React from 'react';\nexport default class Root extends React.Component {\n\tcomponentDidMount() {\n\t\tthis.listen();\n\t}\n\trender() {\n\t\treturn <View />;\n\t}\n}\n",
			},
			file: "app/index.tsx",
			want: []string{"componentDidMount() {\n\t\tAppStorys.initialize(", "this.listen();"},
		},
		"react-native-config (ledger)": {
			files: map[string]string{
				"package.json": `{"dependencies":{"react-native":"0.76.0","react-native-config":"1"}}`,
				"index.js":     "import { AppRegistry } from 'react-native';\nimport App from './App';\nAppRegistry.registerComponent('a', () => App);\n",
				"App.tsx":      "import React, { useEffect } from 'react';\nexport default function App() {\n  useEffect(() => {\n    go();\n  }, []);\n  return <View />;\n}\n",
			},
			file: "App.tsx",
			want: []string{"import Config from 'react-native-config'", "AppStorys.initialize(Config.APPSTORYS_APP_ID ?? '', Config.APPSTORYS_ACCOUNT_ID ?? '')", "go();"},
		},
		"init.entry and init.after": {
			files: map[string]string{
				"index.js":            "import { AppRegistry } from 'react-native';\nimport App from './App';\nAppRegistry.registerComponent('a', () => App);\n",
				"App.tsx":             "export default function App() { return <View />; }\n",
				"boot.ts":             "export async function boot() {\n  await loadKeys();\n  other();\n}\n",
				".appstorys-cli.yaml": "version: 1\ninit:\n  entry: boot\n  after: loadKeys(\n  app_id_expr: keys.app\n  account_id_expr: keys.account\n",
			},
			file: "boot.ts",
			want: []string{"await loadKeys();", "AppStorys.initialize(keys.app, keys.account);", "other();"},
		},
		"SDK 5.0.4 takes the API key alone": {
			files: map[string]string{
				"package.json": `{"dependencies":{"react-native":"0.76.0","@appstorys/appstorys-react-native":"^5.0.4-dev.3"}}`,
				"node_modules/@appstorys/appstorys-react-native/package.json": `{"version":"5.0.4-dev.3"}`,
				"index.js": "import { AppRegistry } from 'react-native';\nimport App from './App';\nAppRegistry.registerComponent('a', () => App);\n",
				"App.tsx":  "export default function App() {\n  return <View />;\n}\n",
			},
			file: "App.tsx",
			want: []string{"AppStorys.initialize(process.env.APPSTORYS_API_TOKEN ?? '');"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			file, body := rnInit(t, rnApp(t, tc.files))
			if file != tc.file {
				t.Errorf("init went in %s, want %s", file, tc.file)
			}
			rest := body
			for _, w := range tc.want {
				i := strings.Index(rest, w)
				if i < 0 {
					t.Fatalf("missing (in order) %q in:\n%s", w, body)
				}
				rest = rest[i:]
			}
		})
	}
}

func TestRNScreensThroughImports(t *testing.T) {
	app := rnApp(t, map[string]string{
		"tsconfig.json": "{\n  // aliases\n  \"compilerOptions\": {\"baseUrl\": \".\", \"paths\": {\"@/*\": [\"./src/*\"]}},\n}\n",
		"src/nav.tsx": `
import { ScreenName } from '@/const';
import Settings from '@/settings';
import { Tabs } from './tabs';
const Lazy = lazy(() => import('./lazy'));
const Named = React.lazy(() => import('./many').then(m => ({ default: m.Second })));
export const Nav = () => <Stack.Navigator>
  <Stack.Screen name={ScreenName.Settings} component={Settings} />
  <Stack.Screen name="Lazy" component={Lazy} />
  <Stack.Screen name="Named" component={Named} />
  <Stack.Screen name="Lists" getComponent={() => connect(a)(memo(Lists))} />
  <Stack.Screen name="Tabs" component={Tabs} />
  <Stack.Screen name={compute()} component={Odd} />
</Stack.Navigator>;
const Lists = () => <View />;
const Odd = () => <View />;
`,
		"src/const.ts":              "export enum ScreenName { Settings = 'SettingsV2' }\n",
		"src/settings/index.tsx":    "export { default } from './Settings';\n",
		"src/settings/Settings.tsx": "export default function SettingsScreen() { return <View />; }\n",
		"src/other/Settings.tsx":    "export default function Settings() { return <Decoy />; }\n",
		"src/lazy.tsx":              "const Lazy = () => <View />;\nexport default Lazy;\n",
		"src/many.tsx":              "export const First = () => <View />;\nexport const Second = () => <View />;\n",
		"src/tabs.tsx":              "export const Tabs = () => <Tab.Navigator><Tab.Screen name=\"Feed\" component={Feed} /></Tab.Navigator>;\nconst Feed = () => <View />;\n",
		"src/__tests__/nav.tsx":     "const n = <Stack.Screen name=\"Test\" component={T} />;\n",
	})
	want := strings.Join([]string{
		"Feed src/tabs.tsx",
		"Lazy src/lazy.tsx",
		"Lists src/nav.tsx",
		"Named src/many.tsx",
		"Odd src/nav.tsx",
		"SettingsV2 src/settings/Settings.tsx",
	}, "\n")
	if got := rnRows(t, app); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// Odd's name isn't in the source: integrate leaves it out and status says so.
	report, err := buildStatus(app)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range report.Checks {
		switch c.ID {
		case "screen.tracked:Odd":
			if c.Next != "" || !strings.Contains(c.Manual, "screens.names") {
				t.Errorf("Odd: next %q, manual %q", c.Next, c.Manual)
			}
		case "screen.tracked:Feed":
			if !strings.Contains(c.Next, "integrate --suggestion") {
				t.Errorf("Feed has no fix: %+v", c)
			}
		}
	}
}

func TestRNScreensExpoRouter(t *testing.T) { // obytes, mattermost
	app := rnApp(t, map[string]string{
		"package.json":             fmt.Sprintf(expoPkg, "expo-router/entry", `,"expo-router":"4"`),
		"app/_layout.tsx":          "export default function Root() { return <Stack />; }\n",
		"app/(tabs)/index.tsx":     "export default function Feed() { return <View />; }\n",
		"app/(tabs)/settings.tsx":  "export default function Settings() { return <View />; }\n",
		"app/(modal)/settings.tsx": "export default function SettingsModal() { return <View />; }\n",
		"app/feed/[id].tsx":        "export { PostScreen as default } from '../../features/post';\n",
		"app/old.tsx":              "export default function Old() { return <Redirect href=\"/\" />; }\n",
		"app/+not-found.tsx":       "export default function NotFound() { return <View />; }\n",
		"app/helpers.ts":           "export const x = 1;\n",
		"features/post.tsx":        "export function PostScreen() { return <View />; }\n",
	})
	want := strings.Join([]string{
		"/ app/(tabs)/index.tsx",
		"/(modal)/settings app/(modal)/settings.tsx",
		"/(tabs)/settings app/(tabs)/settings.tsx",
		"/feed/[id] features/post.tsx",
	}, "\n")
	if got := rnRows(t, app); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRNScreensFromSpec(t *testing.T) { // eigen's route table
	app := rnApp(t, map[string]string{
		"src/routes.tsx":      "import { About } from './about';\nexport const routeScreens = { Home: { Component: HomeContainer }, About: { Component: About } };\nconst HomeContainer = createFragmentContainer(Home, {});\nconst Home = () => <View />;\nexport const Extra = () => <View />;\n",
		"src/about.tsx":       "export const About = () => <View />;\n",
		".appstorys-cli.yaml": "version: 1\nscreens:\n  route_tables:\n    - {object: routeScreens, component_key: Component}\n  extra: [Extra]\n  names: {Home: Start}\n  ignore: [About, Missing]\n",
	})
	if got, want := rnRows(t, app), "Extra src/routes.tsx\nStart src/routes.tsx"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	rows, unmatched, err := configCheckRows(app)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r[0]] = r[1]
	}
	for entry, n := range map[string]string{
		"screens.route_tables: routeScreens": "2", "screens.extra: Extra": "1", "screens.names: Home": "1",
		"screens.ignore: About": "1", "screens.ignore: Missing": "0 (!)",
	} {
		if got[entry] != n {
			t.Errorf("%s matched %q, want %q", entry, got[entry], n)
		}
	}
	if unmatched != 1 {
		t.Errorf("unmatched = %d, want 1", unmatched)
	}
}

func TestRNIntegrate(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/nav.tsx": `const N = () => <S.Navigator>
  <S.Screen name="A" component={A} />
  <S.Screen name="B" component={B} />
  <S.Screen name="Send" component={Device} />
  <S.Screen name="Receive" component={Device} />
</S.Navigator>;
import { A, B } from './two';
import Device from './device';
`,
		"src/two.tsx":    "export function A() {\n  if (loading) return <Spinner />;\n  return (\n    <View>\n      <Text />\n    </View>\n  );\n}\nexport const B = () => <View />;\n",
		"src/device.tsx": "export default function Device() { return <View />; }\n", // ledger: one screen, many names
	})
	all, err := planIntegrateReactNative(app, rnScan(t, app))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.File != "src/two.tsx" {
			t.Errorf("edits %s: a component under two names can't take one", s.File)
		}
	}

	// One screen alone still brings the import.
	var b []int
	for i, s := range all {
		if s.Anchor == "B" {
			b = append(b, i)
		}
	}
	if len(b) != 2 {
		t.Fatalf("B has %d edits, want 2", len(b))
	}
	picked, _ := filterSuggestions(all, "", 0, all[b[0]].ID)
	if len(picked) != 3 {
		t.Errorf("picking B gives %d edits, want its 2 and the import", len(picked))
	}

	if err := applySuggestions(app.Root, all); err != nil {
		t.Fatal(err)
	}
	body := read(t, app, "src/two.tsx")
	if n := strings.Count(body, "import { AppStorys }"); n != 1 {
		t.Errorf("%d imports, want 1:\n%s", n, body)
	}
	if a, b := strings.Count(body, `<AppStorys.Screen name="A">`), strings.Count(body, `<AppStorys.Screen name="B">`); a != 2 || b != 1 {
		t.Errorf("A wrapped %d times and B %d, want 2 returns and 1:\n%s", a, b, body)
	}
	again, err := planIntegrateReactNative(app, rnScan(t, app))
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Errorf("a second run proposes %+v", again)
	}
}

func TestRNStatusCatchesBrokenUsage(t *testing.T) {
	base := map[string]string{
		"package.json": `{"dependencies":{"react-native":"0.76.0","@appstorys/appstorys-react-native":"5.0.2"}}`,
		"index.js":     "import { AppRegistry } from 'react-native';\nimport App from './App';\nAppRegistry.registerComponent('a', () => App);\n",
	}
	for name, tc := range map[string]struct{ app, id, reason string }{
		"no import":                  {"export default function App() { useEffect(() => { AppStorys.initialize(a.b, a.c); }, []); return <View />; }\n", "sdk.import", "isn't imported"},
		"default import":             {"import AppStorys from '@appstorys/appstorys-react-native';\nexport default function App() { useEffect(() => { AppStorys.initialize('a', 'b'); }, []); return <View />; }\n", "sdk.import", "no default export"},
		"default import, other name": {"import Story from '@appstorys/appstorys-react-native';\nexport default function App() { useEffect(() => { Story.initialize('a', 'b'); }, []); return <View />; }\n", "sdk.import", "no default export"},
		"too few args":               {"import { AppStorys } from '@appstorys/appstorys-react-native';\nexport default function App() { useEffect(() => { AppStorys.initialize('key'); }, []); return <View />; }\n", "init.arguments", "SDK 5.0.2 takes initialize(appId, accountId"},
		"undefined values":           {"import { AppStorys } from '@appstorys/appstorys-react-native';\nexport default function App() { useEffect(() => { AppStorys.initialize(APP, ACCOUNT); }, []); return <View />; }\n", "init.arguments", "APP isn't defined"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"App.tsx": tc.app}
			for k, v := range base {
				files[k] = v
			}
			report, err := buildStatus(rnApp(t, files))
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range buildPushPayload(report, "app", "key", "", PushGit{}).Checks {
				if s := c.ID + c.Title + c.Reason; strings.HasPrefix(c.ID, "sdk.") && strings.Contains(s, "App.tsx") {
					t.Errorf("a push would send the file's name: %+v", c)
				}
			}
			for _, c := range report.Checks {
				if c.ID == tc.id {
					if c.Status != CheckFail || !strings.Contains(c.Reason, tc.reason) {
						t.Errorf("%s = %s, %q; want a failure with %q", c.ID, c.Status, c.Reason, tc.reason)
					}
					return
				}
			}
			t.Errorf("no %s check in %+v", tc.id, report.Checks)
		})
	}
}

func TestRNEventNames(t *testing.T) {
	app := rnApp(t, map[string]string{
		"package.json":              `{"workspaces":["packages/*"],"dependencies":{"react-native":"0.76.0"}}`,
		"packages/uni/package.json": `{"name":"uniswap","main":"src/index.ts"}`,
		"packages/uni/src/names.ts": "export enum WalletEventName { SwapSubmitted = 'Swap Submitted' }\n",
		".appstorys-cli.yaml": `version: 1
wrappers:
  - {name: sendAnalyticsEvent, name_arg: 0, props_arg: 1}
  - {method: track, receivers: [analytics], name_arg: 0}
  - {name: logEvent, name_arg: 0}
  - {name: trackEvent, name_arg: 0.action}
`,
		"src/analytics.ts":                                    "const event = { opened: 'app.opened' } as const;\nexport class Analytics { event = event; track(e) {} }\nexport const analytics = new Analytics();\n",
		"node_modules/@artsy/cohesion/package.json":           `{"main":"dist/index.js"}`,
		"node_modules/@artsy/cohesion/dist/index.js":          "__exportStar(require('./Schema'), exports);\n",
		"node_modules/@artsy/cohesion/dist/index.d.ts":        "export * from './Schema';\n",
		"node_modules/@artsy/cohesion/dist/Schema/index.js":   "exports.ActionType = {};\n",
		"node_modules/@artsy/cohesion/dist/Schema/index.d.ts": "export declare enum ActionType {\n    tappedCV = \"tappedCV\"\n}\n",
		"src/events.js": "export default { ROOM_SEND: 'room_send' };\n",
		"src/a.tsx": `import { WalletEventName } from 'uniswap/src/names';
import { analytics } from './analytics';
import events from './events';
import { ActionType } from '@artsy/cohesion';
sendAnalyticsEvent(WalletEventName.SwapSubmitted, { id: 1 });
analytics.track(analytics.event.opened);
logEvent(events.ROOM_SEND);
logEvent(on ? 'turned_on' : 'turned_off');
trackEvent({ action: 'tapped', slug: 'x' });
trackEvent(tracks.viewed(id));
trackEvent(tracks.cv());
logEvent(whatever());
const tracks = { viewed: (id) => ({ action: 'viewed', id }), cv: () => ({ action: ActionType.tappedCV }) };
`,
	})
	var got []string
	for _, s := range rnScan(t, app) {
		if s.Dynamic {
			got = append(got, "dynamic "+s.NameExpr)
		} else {
			got = append(got, s.Name)
		}
		if s.Name == "tapped" && s.Properties["slug"] == "" {
			t.Errorf("tapped has properties %v, want slug", s.Properties)
		}
	}
	sort.Strings(got)
	want := "Swap Submitted, app.opened, dynamic whatever(), room_send, tapped, tappedCV, turned_off, turned_on, viewed"
	if g := strings.Join(got, ", "); g != want {
		t.Errorf("got  %s\nwant %s", g, want)
	}
}
