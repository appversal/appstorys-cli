package cli

import (
	"errors"
	"strings"
	"testing"
)

// Shapes found in the round 3 survey; each test names the app it was cut from.

func rnIndexJS(app string) string {
	return "import { AppRegistry } from 'react-native';\nimport App from '" + app + "';\nAppRegistry.registerComponent('a', () => App);\n"
}

func assertRows(t *testing.T, app *App, want ...string) {
	t.Helper()
	if got := rnRows(t, app); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

func integrateFiles(t *testing.T, app *App) string {
	t.Helper()
	s, err := planIntegrateReactNative(app, rnScan(t, app))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range s {
		if len(out) == 0 || out[len(out)-1] != x.File {
			out = append(out, x.File)
		}
	}
	return strings.Join(out, " ")
}

func TestRNWebFilesAreNotScreens(t *testing.T) { // Expensify
	app := rnApp(t, map[string]string{
		"src/nav.tsx":             "import W from './login/index.web';\nimport L from './login';\nconst N = () => <S.Navigator><S.Screen name=\"Web\" component={W} /><S.Screen name=\"Login\" component={L} /></S.Navigator>;\n",
		"src/login/index.tsx":     "export default function Login() { return <View />; }\n",
		"src/login/index.web.tsx": "export default function Login() { return <View />; }\n",
	})
	assertRows(t, app, "Login src/login/index.tsx")
	if got := integrateFiles(t, app); got != "src/login/index.tsx" {
		t.Errorf("integrate edits %q", got)
	}
}

func TestRNTestFoldersAreNotTheApp(t *testing.T) { // Expensify, iNaturalist, Zulip
	screen := func(n string) string {
		return "const " + n + " = () => <View />;\nconst N = () => <S.Navigator><S.Screen name=\"" + n + "\" component={" + n + "} /></S.Navigator>;\n"
	}
	app := rnApp(t, map[string]string{
		"src/nav.tsx":                    screen("Home"),
		"src/screens/test/nav.tsx":       screen("TakeTest"), // a quiz app's own feature
		"tests/ui/nav.tsx":               screen("A"),
		"test/nav.tsx":                   screen("B"),
		"src/__flow-tests__/nav-test.js": screen("C"),
	})
	assertRows(t, app, "Home src/nav.tsx", "TakeTest src/screens/test/nav.tsx")
}

func TestRNGetComponentForms(t *testing.T) { // Notesnook, Expensify
	app := rnApp(t, map[string]string{
		"src/nav.tsx": `
let Notes: any = null;
let Tags;
const loadProfile = () => require<Mod>('./profile').default;
function loadAbout() { return require('./about').default; }
const Direct = () => cond ? <View /> : <Text />;
const N = () => <S.Navigator>
  <S.Screen name="Notes" getComponent={() => { Notes = Notes || require('./notes').default; return Notes; }} />
  <S.Screen name="Tags" getComponent={() => { if (!Tags) { Tags = require('./tags').default; } return Tags; }} />
  <S.Screen name="Profile" getComponent={loadProfile} />
  <S.Screen name="About" getComponent={loadAbout} />
  <S.Screen name="Direct" getComponent={() => Direct} />
</S.Navigator>;
`,
		"src/notes.tsx":   "export default function NotesScreen() { return <View />; }\n",
		"src/tags.tsx":    "export default function TagsScreen() { return <View />; }\n",
		"src/profile.tsx": "export default function ProfileScreen() { return <View />; }\n",
		"src/about.tsx":   "const About = () => <View />;\nexport default About;\n",
	})
	assertRows(t, app, "About src/about.tsx", "Direct src/nav.tsx", "Notes src/notes.tsx", "Profile src/profile.tsx", "Tags src/tags.tsx")
}

func TestRNStaticEntriesInOtherFiles(t *testing.T) { // Fleetbase
	app := rnApp(t, map[string]string{
		"src/nav.tsx": `import { Boot, Chat } from './core';
import { orderScreens } from './orders';
import * as Account from './account';
const Root = createNativeStackNavigator({ screens: { Boot, Chat, Profile: Account.Profile, ...orderScreens } });
`,
		"src/core.tsx":    "import BootScreen from './boot';\nexport const Boot = { screen: BootScreen, options: { headerShown: false } };\nexport const Chat = createNativeStackScreen({ screen: ChatScreen });\nconst ChatScreen = () => <View />;\n",
		"src/boot.tsx":    "export default function BootScreen() { return <View />; }\n",
		"src/orders.tsx":  "const Order = () => <View />;\nexport const orderScreens = { Order: { screen: Order } };\n",
		"src/account.tsx": "const P = () => <View />;\nexport const Profile = { screen: P };\n",
	})
	assertRows(t, app, "Boot src/boot.tsx", "Chat src/core.tsx", "Order src/orders.tsx", "Profile src/account.tsx")
}

func TestRNUnusedCodeIsLeftOut(t *testing.T) { // Fleetbase's legacy/
	files := func() map[string]string {
		return map[string]string{
			"index.js":           rnIndexJS("./App"),
			"App.tsx":            "import Nav from './src/nav';\nexport default function App() { return <Nav />; }\n",
			"src/nav.tsx":        "import Home from './home';\nexport default () => <S.Navigator><S.Screen name=\"Home\" component={Home} /></S.Navigator>;\n",
			"src/home.tsx":       "export default function Home() { return <View />; }\n",
			"legacy/nav.js":      "import Old from './old';\nexport const N = () => <S.Navigator><S.Screen name=\"Old\" component={Old} /></S.Navigator>;\n",
			"legacy/old.js":      "export default function Old() { return <View />; }\n",
			"legacy/__tests__/a": "",
		}
	}
	t.Run("left out and reported", func(t *testing.T) {
		app := rnApp(t, files())
		assertRows(t, app, "Home src/home.tsx")
		if got := integrateFiles(t, app); got != "src/home.tsx" {
			t.Errorf("integrate edits %q", got)
		}
		report, err := buildStatus(app)
		if err != nil {
			t.Fatal(err)
		}
		c := statusCheck(t, report, "screens.discovered")
		if c.Status != CheckPass || !strings.Contains(c.Reason, "1 screen(s) in files the app never loads were left out (legacy/nav.js)") {
			t.Errorf("screens.discovered = %+v", c)
		}
	})
	t.Run("screens.extra brings one back", func(t *testing.T) {
		f := files()
		f[".appstorys-cli.yaml"] = "version: 1\nscreens:\n  extra: [Old]\n"
		assertRows(t, rnApp(t, f), "Home src/home.tsx", "Old legacy/old.js")
	})
	t.Run("an import the CLI can't resolve might load it", func(t *testing.T) {
		f := files()
		f["App.tsx"] = "import Nav from './src/nav';\nimport { N } from '~old/nav';\nexport default function App() { return <Nav />; }\n"
		assertRows(t, rnApp(t, f), "Home src/home.tsx", "Old legacy/old.js")
	})
	t.Run("module federation exposes it", func(t *testing.T) { // Callstack's super app
		f := files()
		f["rspack.config.mjs"] = "export default { exposes: { './Old': './legacy/nav' } };\n"
		assertRows(t, rnApp(t, f), "Home src/home.tsx", "Old legacy/old.js")
	})
	t.Run("another platform's file loads it", func(t *testing.T) {
		f := files()
		f["src/home.android.tsx"] = "import { N } from '../legacy/nav';\nexport default function Home() { return <View><N /></View>; }\n"
		assertRows(t, rnApp(t, f), "Home src/home.android.tsx", "Home src/home.tsx", "Old legacy/old.js")
	})
	t.Run("no known entry point", func(t *testing.T) {
		f := files()
		delete(f, "index.js")
		assertRows(t, rnApp(t, f), "Home src/home.tsx", "Old legacy/old.js")
	})
}

func statusCheck(t *testing.T, r StatusReport, id string) StatusCheck {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no %s check in %+v", id, r.Checks)
	return StatusCheck{}
}

func TestRNSupportedVersions(t *testing.T) { // Magento, Zulip, Streamyfin, MetaMask, IO
	for name, tc := range map[string]struct {
		pkg, status, reason string
		files               map[string]string
	}{
		"old React Native": {`"react":"18.0.0","react-native":"0.64.2"`, CheckFail, "React Native 0.64.2", nil},
		"old React":        {`"react":"17.0.2","react-native":"zulip/react-native#b7b2f6c22"`, CheckFail, "React 17.0.2", nil},
		"supported":        {`"react":"18.2.0","react-native":"^0.70.1"`, CheckPass, "", nil},
		"aliased fork":     {`"react":"19.3.0","react-native":"npm:react-native-tvos@0.88.1-0"`, CheckPass, "", nil},
		"old aliased fork": {`"react":"18.0.0","react-native":"npm:react-native-tvos@0.64.2-1"`, CheckFail, "0.64.2", nil},
		"yarn patch":       {`"react":"19.2.3","react-native":"patch:react-native@npm%3A0.86.3#~/.yarn/patches/x.patch"`, CheckPass, "", nil},
		"catalog":          {`"react":"catalog:","react-native":"catalog:"`, CheckFail, "React Native 0.68.1", map[string]string{"pnpm-workspace.yaml": "packages:\n  - .\ncatalog:\n  react: 18.2.0\n  \"react-native\": ^0.68.1\n"}},
		"installed wins":   {`"react":"18.2.0","react-native":">=0.60.0"`, CheckPass, "", map[string]string{"node_modules/react-native/package.json": `{"version":"0.76.0"}`}},
		"open range":       {`"react":"18.2.0","react-native":">=0.60.0"`, CheckWarn, "couldn't be read", nil},
		"unreadable":       {`"react":"18.2.0","react-native":"github:me/react-native"`, CheckWarn, "couldn't be read", nil},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{
				"package.json": `{"dependencies":{` + tc.pkg + `}}`,
				"index.js":     rnIndexJS("./App"),
				"App.tsx":      "export default function App() { return <View />; }\n",
			}
			for k, v := range tc.files {
				files[k] = v
			}
			app := rnApp(t, files)
			report, err := buildStatus(app)
			if err != nil {
				t.Fatal(err)
			}
			c := statusCheck(t, report, "sdk.requirements")
			if c.Status != tc.status || !strings.Contains(c.Reason, tc.reason) {
				t.Errorf("sdk.requirements = %s %q, want %s %q", c.Status, c.Reason, tc.status, tc.reason)
			}
			s, err := planInitReactNative(app, nil)
			if err != nil {
				t.Fatal(err)
			}
			requires := ""
			for _, x := range s {
				requires += strings.Join(x.Requires, ";")
			}
			if warned := strings.Contains(requires, "needs React"); warned != (tc.status == CheckFail) {
				t.Errorf("init's manual steps: %q", requires)
			}
		})
	}
}

func TestMonorepoRootNamesTheApp(t *testing.T) { // IO
	app := rnApp(t, map[string]string{
		"package.json":                      `{"private":true,"workspaces":["apps/*","libs/*"]}`,
		"apps/main/package.json":            `{"dependencies":{"react-native":"0.76.0"}}`,
		"apps/server/package.json":          `{"dependencies":{"express":"5"}}`,
		"libs/ui/package.json":              `{"devDependencies":{"react-native":"0.76.0"}}`,
		"node_modules/x/package.json":       `{"dependencies":{"react-native":"0.76.0"}}`,
		"apps/main/android/settings.gradle": "",
	})
	_, err := detectSupported(app, nil)
	if err == nil {
		t.Fatal("no error")
	}
	if got := err.Error(); !strings.Contains(got, "no supported platform detected") || !strings.Contains(got, "apps/main (react-native)") ||
		!strings.Contains(got, "--root") || strings.Contains(got, "libs/ui") || strings.Contains(got, "server") || strings.Contains(got, "node_modules") {
		t.Errorf("error = %q", got)
	}
	var cliErr *CLIError
	if !errors.As(err, &cliErr) || cliErr.Code != ExitProjectUnsupported {
		t.Errorf("error %v isn't exit code %d", err, ExitProjectUnsupported)
	}

	empty := rnApp(t, map[string]string{"package.json": `{}`})
	if _, err := detectSupported(empty, nil); err == nil || strings.Contains(err.Error(), "--root") {
		t.Errorf("error = %v", err)
	}
}

func TestRNReactNavigation4(t *testing.T) { // Magento
	app := rnApp(t, map[string]string{
		"package.json":  `{"dependencies":{"react-native":"0.76.0","react-navigation":"^4.4.4"}}`,
		"src/routes.js": "export const routes = { HOME: 'HomeScreen', LAZY: 'LazyScreen' };\n",
		"src/nav.js": `import { routes } from './routes';
import Home from './home';
const HomeStack = createStackNavigator({ [routes.HOME]: Home, [routes.LAZY]: { getScreen: () => require('./lazy').default } }, { initialRouteName: routes.HOME });
const Tabs = createBottomTabNavigator({ HomeTab: { screen: HomeStack, navigationOptions: {} }, Cart: { screen: Cart } });
const Cart = () => <View />;
export default createAppContainer(createSwitchNavigator({ Tabs, Missing: Gone }));
`,
		"src/home.js": "class Home extends React.Component { render() { return <View />; } }\nexport default connect(a)(Home);\n",
		"src/lazy.js": "export default function Lazy() { return <View />; }\n",
	})
	assertRows(t, app, "Cart src/nav.js", "HomeScreen src/home.js", "LazyScreen src/lazy.js", "Missing -")
}

func TestRNLazyRouteMaps(t *testing.T) { // Expensify's createModalStackNavigator
	app := rnApp(t, map[string]string{
		"src/nav.tsx": `const Modals = createModalStackNavigator<P>({ [SCREENS.EDIT]: () => require<M>('./edit').default });
const SCREENS = { EDIT: 'Edit_Root' };
const other = createCustomNavigator({ state, theme: Theme, size: 3 });
`,
		"src/edit.tsx": "export default function EditPage() { return <View />; }\n",
	})
	assertRows(t, app, "Edit_Root src/edit.tsx")
}

func TestRNOwnRouterScreenMap(t *testing.T) { // Joplin
	app := rnApp(t, map[string]string{
		"src/root.tsx": `import NotesScreen from './notes';
class Root extends React.Component { render() {
  const appNavInit = { Notes: { screen: NotesScreen }, Log: { screen: LogScreen } };
  return <AppNav screens={appNavInit} />;
} }
const LogScreen = () => <View />;
const sizes = { small: { screen: 320 }, big: { screen: 1024 } };
const links = { Tab: { screen: 'Home' }, Other: { screen: 'Away' } };
`,
		"src/notes.tsx": "export default function Notes() { return <View />; }\n",
	})
	assertRows(t, app, "Log src/root.tsx", "Notes src/notes.tsx")
}

func TestRNNoScreensSaysWhatToConfigure(t *testing.T) {
	app := rnApp(t, map[string]string{"index.js": rnIndexJS("./App"), "App.tsx": "export default function App() { return <View />; }\n"})
	report, err := buildStatus(app)
	if err != nil {
		t.Fatal(err)
	}
	c := statusCheck(t, report, "screens.discovered")
	if c.Status != CheckUnknown || !strings.Contains(c.Manual, "screens.route_tables") {
		t.Errorf("screens.discovered = %+v", c)
	}
}

func TestRNWrappedLoaders(t *testing.T) { // Expensify's withAgentAccessDenied, Fleetbase's optional screens
	app := rnApp(t, map[string]string{
		"src/nav.tsx": `const Modals = createModalStackNavigator({ Pronouns: withAccess(() => require<M>('./pronouns').default) });
const Root = createNativeStackNavigator({ screens: { ...(TRUCKS ? { Trucks: { screen: Trucks } } : {}), Slot: { screen: slot('x') } } });
const Trucks = () => <View />;
`,
		"src/pronouns.tsx": "function PronounsPage() { return <View />; }\nexport default withUser(PronounsPage);\n",
	})
	assertRows(t, app, "Pronouns src/pronouns.tsx", "Slot -", "Trucks src/nav.tsx")
}

func TestRNPlainClassIsNotAScreen(t *testing.T) { // Joplin's SsoLoginScreen(new SamlShared())
	app := rnApp(t, map[string]string{
		"src/nav.tsx": `import Saml from './saml';
const Log = () => <View />;
const routes = { Log: { screen: Log }, Sso: { screen: SsoLogin(new Saml()) } };
`,
		"src/saml.ts": "export default class Saml implements Shared { open() { return 1; } }\n",
	})
	assertRows(t, app, "Log src/nav.tsx", "Sso -")
}
