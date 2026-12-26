package cli

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
)

// leadList renders open leads as a sorted "kind symbol, kind symbol".
func leadList(t *testing.T, app *App) string {
	t.Helper()
	report, err := buildSweep(app)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range report.Leads {
		if l.Dismissed == "" {
			out = append(out, l.Kind+" "+l.Symbol)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func TestSweepUnreadRegistration(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/nav.tsx": "const AppScreen = (props) => <Stack.Screen {...props} />;\n" + rnNav(`<AppScreen name="Home" component={Home} />`) + rnHome,
	})
	if got := leadList(t, app); got != "registration-unread Stack.Screen" {
		t.Fatalf("leads = %q", got)
	}
	report, err := buildSweep(app)
	if err != nil {
		t.Fatal(err)
	}
	l, u := report.Leads[0], rnUnread{File: "src/nav.tsx", Line: 1, What: "Stack.Screen"}
	if l.Fix != u.fix() || l.Reason != u.problem() || l.File != u.File || l.Line != u.Line || l.Platform != "react-native" {
		t.Errorf("lead = %+v", l)
	}
	if l.Check != "What does it register, and are those screens in the CLI's list?" {
		t.Errorf("check = %q", l.Check)
	}
}

func TestSweepUnreadHelper(t *testing.T) {
	app := rnApp(t, map[string]string{ // Ledger, as in TestRNEventWarnings
		"src/core.ts": "let impl;\nexport const setAnalytics = (i) => { impl = i; };\nexport const track = (e) => registry.get('a').send(e);",
		"src/h.ts":    rnSDK + "import { setAnalytics } from './core';\nsetAnalytics({ track: (e) => AppStorys.trackEvent(e) });",
		"src/a.ts":    "import { track } from './core';\ntrack('x');",
	})
	if got := leadList(t, app); got != "helper-unread track" {
		t.Fatalf("leads = %q", got)
	}
	report, err := buildSweep(app)
	if err != nil {
		t.Fatal(err)
	}
	l := report.Leads[0]
	if !strings.Contains(l.Fix, "{name: track, concept: event, name_arg: 0}") || l.File != "src/h.ts" || l.Line != 3 {
		t.Errorf("lead = %+v", l)
	}
	if l.Check != "Are the calls named here calls of this helper?" {
		t.Errorf("check = %q", l.Check)
	}
}

// A name in a package that isn't installed is status's to report, not a lead.
func TestSweepSkipsUnreadNames(t *testing.T) {
	app := rnApp(t, map[string]string{
		"package.json": `{"dependencies":{"react-native":"0.76.0","@acme/events":"1.0.0"}}`,
		"src/a.ts":     rnSDK + "import { Names } from '@acme/events';\nAppStorys.trackEvent(Names.Open);",
	})
	if got := leadList(t, app); got != "" {
		t.Errorf("leads = %q", got)
	}
}

// sweepNavApp is an app whose index.js shows App, a stack with a listed
// HomeScreen, with files added or put in the place of these.
func sweepNavApp(t *testing.T, files map[string]string) *App {
	t.Helper()
	all := map[string]string{
		"index.js":     "import { AppRegistry } from 'react-native';\nimport { App } from './src/App';\nAppRegistry.registerComponent('demo', () => App);",
		"src/App.tsx":  sweepNav("", ""),
		"src/Home.tsx": "export const HomeScreen = () => <View />;\n",
	}
	for name, body := range files {
		all[name] = body
	}
	return rnApp(t, all)
}

// sweepNav is App's source, with imports and with code before its navigator.
func sweepNav(imports, before string) string {
	return "import { HomeScreen } from './Home';\n" + imports +
		"\nexport const App = () => {\n" + before + "\nreturn <Stack.Navigator><Stack.Screen name=\"Home\" component={HomeScreen} /></Stack.Navigator>;\n};\n"
}

func TestSweepScreens(t *testing.T) {
	const (
		promoPage   = "export const PromoPage = () => <View />;\n"
		promoScreen = "export const PromoScreen = () => <View />;\n"
		forceUpdate = "export const ForceUpdateScreen = () => <View />;\n"
		importPromo = "import { PromoPage } from './Promo';\n"
	)
	guard := sweepNav("import { ForceUpdateScreen } from './Force';", "if (old) return <ForceUpdateScreen />;")
	for _, tc := range []struct {
		name      string
		files     map[string]string
		want      string
		notLoaded int
	}{
		{"shown by the root", map[string]string{ // AtB
			"src/App.tsx": guard, "src/Force.tsx": forceUpdate,
		}, "screen-elsewhere ForceUpdateScreen", 0},
		{"part of a listed screen", map[string]string{
			"src/Home.tsx": importPromo + "export const HomeScreen = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"part of a part of a listed screen", map[string]string{
			"src/Home.tsx": "import { Body } from './Body';\nexport const HomeScreen = () => <View><Body /></View>;",
			"src/Body.tsx": importPromo + "export const Body = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"shown by the root and a listed screen", map[string]string{
			"src/App.tsx":  sweepNav(importPromo, "if (old) return <PromoPage />;"),
			"src/Home.tsx": importPromo + "export const HomeScreen = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"only mentioned", map[string]string{
			"src/App.tsx": sweepNav("import { PromoScreen } from './Promo';\nconst extra = [PromoScreen];", ""), "src/Promo.tsx": promoScreen,
		}, "screen-unregistered PromoScreen", 0},
		{"mentioned under another name", map[string]string{
			"src/App.tsx":   sweepNav("import { Offer as Deal } from './offers';\nconst extra = [Deal];", ""),
			"src/offers.ts": "export { default as Offer } from './Promo';", "src/Promo.tsx": "const PromoScreen = () => <View />;\nexport default PromoScreen;",
		}, "screen-unregistered PromoScreen", 0},
		{"loaded in place", map[string]string{
			"src/App.tsx": sweepNav("addPage(() => require('./Promo').default);", ""), "src/Promo.tsx": "export default function PromoScreen() { return <View />; }",
		}, "screen-unregistered PromoScreen", 0},
		{"its word but not its binding", map[string]string{
			"src/App.tsx":   sweepNav("import './Promo';\nimport { PromoScreen } from './names';\n// PromoScreen\nconst extra = ['PromoScreen', PromoScreen];\ntype P = typeof PromoScreen;", ""),
			"src/names.ts":  "export const PromoScreen = 'promo';",
			"src/Promo.tsx": promoScreen,
		}, "screen-unregistered PromoScreen", 0},
		{"loaded, never used", map[string]string{
			"src/App.tsx": sweepNav("import { price } from './Promo';", ""), "src/Promo.tsx": promoScreen + "export const price = 1;",
		}, "screen-unregistered PromoScreen", 0},
		{"never loaded", map[string]string{"legacy/Promo.tsx": promoScreen}, "", 1},
		{"not screens", map[string]string{
			"src/App.tsx": sweepNav("import { ScreenHeader } from './ScreenHeader';\nimport { useHomeScreen } from './useHomeScreen';\nimport { MainScreen } from './Main';",
				"useHomeScreen();\nif (old) return <ScreenHeader />;\nif (older) return <MainScreen />;"),
			"src/ScreenHeader.tsx":    "export const ScreenHeader = () => <View />;",
			"src/useHomeScreen.ts":    "export const useHomeScreen = () => { const el = <View />; return el; };",
			"src/PromoScreen.web.tsx": promoScreen,
			"src/Main.tsx":            "export const MainScreen = () => <Tab.Navigator><Tab.Screen name=\"Home\" component={() => null} /></Tab.Navigator>;",
		}, "", 0},
		{"ignored", map[string]string{
			"src/App.tsx": guard, "src/Force.tsx": forceUpdate, ".appstorys-cli.yaml": "version: 1\nscreens:\n  ignore: [ForceUpdateScreen]\n",
		}, "", 0},
		{"unnamed, ignored by its file's name", map[string]string{
			"src/App.tsx":       sweepNav("import Offer from './PromoPage';", "if (old) return <Offer />;"),
			"src/PromoPage.tsx": "export default () => <View />;", ".appstorys-cli.yaml": "version: 1\nscreens:\n  ignore: [PromoPage]\n",
		}, "", 0},
		{"unnamed, in a file named like a screen", map[string]string{
			"src/App.tsx":       sweepNav("import Offer from './PromoPage';", "if (old) return <Offer />;"),
			"src/PromoPage.tsx": "export default () => <View />;",
		}, "screen-elsewhere PromoPage", 0},
		{"listed as extra", map[string]string{
			"src/App.tsx": guard, "src/Force.tsx": forceUpdate, ".appstorys-cli.yaml": "version: 1\nscreens:\n  extra: [ForceUpdateScreen]\n",
		}, "", 0},
		{"two that show each other", map[string]string{
			"src/App.tsx": sweepNav("import { APage } from './A';", "if (old) return <APage />;"),
			"src/A.tsx":   "import { BPage } from './B';\nexport const APage = () => <BPage />;",
			"src/B.tsx":   "import { APage } from './A';\nexport const BPage = () => <APage />;",
		}, "screen-elsewhere APage, screen-elsewhere BPage", 0},
		{"wrapped and renamed", map[string]string{
			"src/App.tsx":   sweepNav("import Update from './Force';", "if (old) return <Update />;"),
			"src/Force.tsx": "const ForceUpdateScreen = () => <View />;\nexport default memo(ForceUpdateScreen);",
		}, "screen-elsewhere ForceUpdateScreen", 0},
		{"shown under a barrel's name", map[string]string{
			"src/App.tsx":         sweepNav("import { Blocked } from './gates';", "if (old) return <Blocked />;"),
			"src/gates/index.ts":  "export { default as Blocked } from './Force';",
			"src/gates/Force.tsx": "export default class ForceUpdateScreen extends React.Component { render() { return this.body(); } body() { return <View />; } }",
		}, "screen-elsewhere ForceUpdateScreen", 0},
		{"filed like a screen", map[string]string{ // Bluesky
			"src/App.tsx":                 sweepNav("import { Deactivated } from './screens/Deactivated';\nimport { Row } from './screens/parts/Row';\nimport { Queue } from './screens/Queue';\nimport { tip } from './screens/tip';\nconst extra = [tip];", "if (a) return <Deactivated />;\nif (b) return <Queue />;\nif (c) return <Row />;"),
			"src/screens/Deactivated.tsx": "export const Hint = () => <View />;\nexport function Deactivated() { return <Hint />; }",
			"src/screens/Queue/index.tsx": "export function Queue() { return <View />; }",
			"src/screens/tip.tsx":         "export const tip = () => <View />;",
			"src/screens/parts/Row.tsx":   "export function Row() { return <View />; }",
		}, "screen-elsewhere Deactivated, screen-elsewhere Queue", 0},
		{"filed under a dashed name, beside a helper", map[string]string{
			"src/App.tsx":                  sweepNav("import { ForceUpdate, Row } from './screens/force-update';", "if (old) return <ForceUpdate />;\nif (older) return <Row />;"),
			"src/screens/force-update.tsx": "export const Row = () => <View />;\nexport const ForceUpdate = () => <Row />;",
		}, "screen-elsewhere ForceUpdate", 0},
		{"filed under a name none of its exports has", map[string]string{ // Eigen
			"src/App.tsx":          sweepNav("import { SignIn, SignUp } from './screens/Auth';", "if (old) return <SignIn />;\nif (older) return <SignUp />;"),
			"src/screens/Auth.tsx": "export const SignIn = () => <View />;\nexport const SignUp = () => <View />;\nexport const useAuth = () => 1;\nconst Row = () => <View />;",
		}, "screen-elsewhere SignIn, screen-elsewhere SignUp", 0},
		{"not exported, shown by the root", map[string]string{
			"src/App.tsx": sweepNav("const ForceUpdateScreen = () => <View />;", "if (old) return <ForceUpdateScreen />;"),
		}, "screen-elsewhere ForceUpdateScreen", 0},
		{"not exported, in a folder of screens", map[string]string{
			"src/App.tsx":          sweepNav("import './screens/boot';", ""),
			"src/screens/boot.tsx": "const TipPage = () => <View />;\nconst Row = () => <View />;\nshow(<TipPage />, <Row />);",
		}, "screen-elsewhere TipPage", 0},
		{"not exported, shown by a listed screen", map[string]string{
			"src/Home.tsx": "const PromoPage = () => <View />;\nexport const HomeScreen = () => <PromoPage />;",
		}, "", 0},
		{"not exported, never used", map[string]string{
			"src/Home.tsx": "const PromoPage = () => <View />;\nconst TipPage = () => <TipPage />;\nexport const HomeScreen = () => <View />;",
		}, "", 0},
		{"not exported, only passed on", map[string]string{
			"src/App.tsx": sweepNav("const PromoPage = () => <View />;\nregister({ promo: PromoPage });\nconst extra = [PromoPage];", ""),
		}, "screen-unregistered PromoPage", 0},
		{"not exported, declared in a function", map[string]string{
			"src/App.tsx": sweepNav("", "const PromoPage = () => <View />;\nif (old) return <PromoPage />;"),
		}, "", 0},
		{"not exported, never loaded", map[string]string{"legacy/Promo.tsx": "const PromoPage = () => <View />;"}, "", 0},
		{"exported through memo", map[string]string{
			"src/App.tsx":   sweepNav("import Offer from './Promo';", "if (old) return <Offer />;"),
			"src/Promo.tsx": "const PromoPage = () => <View />;\nexport default memo(PromoPage);\nexport { PromoPage as Offer };\nexport const Tip = connect(state)(PromoPage);",
		}, "screen-elsewhere PromoPage", 0},
		{"exported under a plain name, wrapped under a screen's", map[string]string{
			"src/App.tsx": sweepNav("export const Promo = () => <View />;\nconst PromoPage = memo(Promo);", "if (old) return <PromoPage />;"),
		}, "screen-elsewhere PromoPage", 0},
		{"shown by a listed screen's helper", map[string]string{
			"src/Home.tsx":   "import { renderPromo } from './render';\nexport const HomeScreen = () => <View>{renderPromo()}</View>;",
			"src/render.tsx": importPromo + "export const renderPromo = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"shown by an unnamed part of a listed screen", map[string]string{ // LX Music
			"src/Home.tsx":       "import Body from './body';\nexport const HomeScreen = () => <Body />;",
			"src/body/index.tsx": "import { PromoPage } from '../Promo';\nexport default memo(() => <PromoPage />);", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"shown by the root's helper", map[string]string{
			"src/App.tsx":   sweepNav("import { gates } from './gates';", "if (old) return gates.promo();"),
			"src/gates.tsx": importPromo + "export const gates = { promo: () => <PromoPage /> };", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"shown only by itself", map[string]string{
			"src/App.tsx":   sweepNav("import { PromoPage } from './Promo';\nconst extra = [PromoPage];", ""),
			"src/Promo.tsx": "export const PromoPage = () => <View><PromoPage /></View>;",
		}, "screen-unregistered PromoPage", 0},
		{"wrapped where it's shown, under another name", map[string]string{
			"src/App.tsx":   sweepNav("import Offer from './Promo';\nconst Blocked = memo(Offer);", "if (old) return <Blocked />;"),
			"src/Promo.tsx": "const PromoPage = () => <View />;\nexport default PromoPage;",
		}, "screen-elsewhere PromoPage", 0},
		{"wrapped, from a file with another name", map[string]string{
			"src/App.tsx":          sweepNav("import ForceUpdate from './force-update';\nconst Blocked = observer(ForceUpdate);", "if (old) return <Blocked />;"),
			"src/force-update.tsx": "const ForceUpdateScreen = () => <View />;\nexport default ForceUpdateScreen;",
		}, "screen-elsewhere ForceUpdateScreen", 0},
		{"wrapped in a third file, and in a listed screen", map[string]string{
			"src/App.tsx":   sweepNav("import Gate from './gate';", "if (old) return <Gate />;"),
			"src/gate.ts":   "import Offer from './Promo';\nexport default memo(Offer);",
			"src/Home.tsx":  "import Offer from './Promo';\nexport const HomeScreen = () => <Offer />;",
			"src/Promo.tsx": "const PromoPage = () => <View />;\nexport default PromoPage;",
		}, "screen-elsewhere PromoPage", 0},
		{"shown from an object", map[string]string{
			"src/App.tsx": sweepNav(importPromo+"const Gates = { promo: PromoPage };", "if (old) return <Gates.promo />;"), "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"shown from another file's object, and by a listed screen", map[string]string{
			"src/App.tsx":  sweepNav("import { Gates } from './gates';", "if (old) return <Gates.promo />;"),
			"src/gates.ts": importPromo + "export const Gates = { promo: PromoPage };",
			"src/Home.tsx": importPromo + "export const HomeScreen = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"part of a listed screen's step", map[string]string{
			"src/Home.tsx":  "import { Steps } from './steps';\nexport const HomeScreen = () => <Steps.one />;",
			"src/steps.tsx": importPromo + "const StepOne = () => <PromoPage />;\nexport const Steps = { one: StepOne };", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"given to a listed screen's wrapper", map[string]string{
			"src/Home.tsx": importPromo + "const Home = () => <View />;\nexport const HomeScreen = withHeader(Home, <PromoPage />);", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"given to the root's wrapper", map[string]string{
			"index.js":     "import { AppRegistry } from 'react-native';\nimport { Root } from './src/Root';\nAppRegistry.registerComponent('demo', () => Root);",
			"src/Root.tsx": importPromo + "import { App } from './App';\nexport const Root = withGate(App, <PromoPage />);", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"in a component a listed screen passes on", map[string]string{
			"src/Home.tsx":   "import { Header } from './Header';\nexport const HomeScreen = () => <FlatList ListHeaderComponent={Header} />;",
			"src/Header.tsx": importPromo + "export const Header = () => <PromoPage />;\nregister(Header);", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"in a component the root passes on", map[string]string{
			"src/App.tsx":    sweepNav("import { Header } from './Header';", "if (old) return <FlatList ListHeaderComponent={Header} />;"),
			"src/Header.tsx": importPromo + "export const Header = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"in a component used for its property only", map[string]string{
			"src/Home.tsx":   "import { Header } from './Header';\nexport const HomeScreen = () => <View style={{ height: Header.height }} />;",
			"src/Header.tsx": importPromo + "export const Header = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"in a page only passed on", map[string]string{
			"src/Home.tsx":   "import { HeaderPage } from './Header';\nexport const HomeScreen = () => <FlatList ListHeaderComponent={HeaderPage} />;",
			"src/Header.tsx": importPromo + "export const HeaderPage = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "screen-unregistered HeaderPage", 0},
		{"part of a listed screen, and passed on", map[string]string{
			"src/App.tsx":  sweepNav(importPromo+"const extra = [PromoPage];", ""),
			"src/Home.tsx": importPromo + "export const HomeScreen = () => <PromoPage />;", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"part of a part imported by its folder's index", map[string]string{
			"src/Home.tsx":          "import Body from './b';\nexport const HomeScreen = () => <Body />;",
			"src/b/index.tsx":       "import Inner from './inner/index';\nexport default () => <Inner />;",
			"src/b/inner/index.tsx": "import { PromoPage } from '../../Promo';\nconst Thing = () => <PromoPage />;\nexport default Thing;", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"beside a listed screen in a guard", map[string]string{
			"src/App.tsx":   sweepNav("import Offer from './Promo';\nconst Guarded = withGate(HomeScreen, <Offer />);", "if (old) return <Guarded />;"),
			"src/Promo.tsx": "const PromoPage = () => <View />;\nexport default PromoPage;",
		}, "screen-elsewhere PromoPage", 0},
		{"given to a lazily registered screen's wrapper", map[string]string{
			"src/App.tsx":  "const HomeScreen = lazy(() => import('./Home').then(m => ({ default: m.HomeScreen })));\n" + strings.Replace(sweepNav("", ""), "import { HomeScreen } from './Home';\n", "", 1),
			"src/Home.tsx": importPromo + "const Home = () => <View />;\nexport const HomeScreen = withHeader(Home, <PromoPage />);", "src/Promo.tsx": promoPage,
		}, "", 0},
		{"shown from a nested object in another file", map[string]string{
			"src/App.tsx":  sweepNav("import { Gates } from './gates';", "if (old) return <Gates.a.promo />;"),
			"src/gates.ts": "import Offer from './Promo';\nexport const Gates = { a: { promo: Offer } };",
			"src/Home.tsx": "import Offer from './Promo';\nexport const HomeScreen = () => <Offer />;", "src/Promo.tsx": "const PromoPage = () => <View />;\nexport default PromoPage;",
		}, "screen-elsewhere PromoPage", 0},
		{"shown from a spread object in another file", map[string]string{
			"src/App.tsx":  sweepNav("import { Gates } from './gates';", "if (old) return <Gates.promo />;"),
			"src/gates.ts": importPromo + "const Inner = { promo: PromoPage };\nexport const Gates = { ...Inner };", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"shown from a class in another file", map[string]string{
			"src/App.tsx":  sweepNav("import { Gates } from './gates';", "if (old) return <Gates.promo />;"),
			"src/gates.ts": importPromo + "export class Gates { static promo = PromoPage; }", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"passed on by files that don't name it", map[string]string{
			"src/App.tsx": sweepNav("import { Offers } from './b';", "if (old) return <Offers.PromoPage />;"),
			"src/a.js":    "module.exports = require('./Promo');",
			"src/b.ts":    "export  *  as Offers from './c';", "src/c.ts": "export * from './a';", "src/Promo.tsx": promoPage,
		}, "screen-elsewhere PromoPage", 0},
		{"passed on by a listed screen in its own file", map[string]string{ // Relay's query renderers
			"src/Home.tsx": "export const PromoPage = () => <View />;\nexport const HomeScreen = () => <Query render={load(PromoPage)} />;",
		}, "", 0},
		{"passed on by something unlisted in its own file", map[string]string{ // Eigen
			"src/App.tsx":   sweepNav("import { PromoQuery } from './Promo';\nregister({ promo: PromoQuery });", ""),
			"src/Promo.tsx": "export const PromoPage = () => <View />;\nexport const PromoQuery = () => <Query render={load(PromoPage)} />;",
		}, "screen-unregistered PromoPage", 0},
		{"loaded by its folder", map[string]string{
			"src/App.tsx":           sweepNav("const pages = require.context('./screens');", "if (old) { const Offer = pages('./Promo').default; return <Offer />; }"),
			"src/screens/Promo.tsx": "const PromoPage = () => <View />;\nexport default PromoPage;",
		}, "screen-unregistered PromoPage", 0},
		{"two under aliases the CLI can't read", map[string]string{
			"src/App.tsx":                sweepNav("import A from '@checkout/PromoPage';\nimport B from '@orders/PromoPage';", "if (old) return <A />;\nif (older) return <B />;"),
			"src/checkout/PromoPage.tsx": "export default function PromoPage() { return <View />; }",
			"src/orders/PromoPage.tsx":   "export default function PromoPage() { return <View />; }",
		}, "screen-elsewhere PromoPage, screen-elsewhere PromoPage", 0},
		{"an unread path that fits two files", map[string]string{
			"src/App.tsx":          sweepNav("import { OrderPage } from '@o/Promo';\nconst Gate = memo(OrderPage);", "if (old) return <Gate />;"),
			"src/a/Promo/index.ts": "export { PromoPage as OrderPage } from '~x/Page';", "src/b/Promo/index.ts": "export { OrderPage } from '~x/Page';",
			"src/a/Page.tsx": promoPage, "src/b/Page.tsx": "export const OrderPage = () => <View />;",
			"src/Home.tsx": "import { PromoPage } from './a/Page';\nimport { OrderPage } from './b/Page';\nexport const HomeScreen = () => <View><PromoPage /><OrderPage /></View>;",
		}, "screen-elsewhere OrderPage, screen-elsewhere PromoPage", 0},
		{"one file for each platform", map[string]string{
			"src/App.tsx":           guard,
			"src/Force.ios.tsx":     "export const ForceUpdateScreen = () => <View />;",
			"src/Force.android.tsx": "export const ForceUpdatePage = () => <View />;\nexport { ForceUpdatePage as ForceUpdateScreen };",
		}, "screen-elsewhere ForceUpdatePage, screen-elsewhere ForceUpdateScreen", 0},
		{"Expo Router", map[string]string{
			"package.json":         `{"main":"expo-router/entry","dependencies":{"react-native":"0.76.0","expo-router":"4.0.0"}}`,
			"app/_layout.tsx":      "import { PromoPage } from '../src/Promo';\nexport default function RootPage() { if (old) return <PromoPage />; return <Slot />; }",
			"app/index.tsx":        "export default function Home() { return <View />; }",
			"app/tabs/_layout.tsx": "export default function TabsPage() { return <Slot />; }",
			"src/Promo.tsx":        promoPage,
		}, "screen-elsewhere PromoPage", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := sweepNavApp(t, tc.files)
			if got := leadList(t, app); got != tc.want {
				t.Errorf("leads = %q, want %q", got, tc.want)
			}
			report, err := buildSweep(app)
			if err != nil {
				t.Fatal(err)
			}
			if report.NotLoaded.Count != tc.notLoaded {
				t.Errorf("NotLoaded = %+v, want %d", report.NotLoaded, tc.notLoaded)
			}
		})
	}
}

func TestSweepScreenLead(t *testing.T) {
	report, err := buildSweep(sweepNavApp(t, map[string]string{
		"src/App.tsx": sweepNav("import { ForceUpdateScreen as Update } from './Force';\nimport { PromoScreen } from './Promo';\nconst extra = [PromoScreen];",
			"if (old) return <Update now />;"),
		"src/Force.tsx": "\nexport const ForceUpdateScreen = () => <View />;",
		"src/Promo.tsx": "export const PromoScreen = () => <View />;",
	}))
	if err != nil {
		t.Fatal(err)
	}
	const check = "Does it fill the screen when shown, and could a campaign target it?"
	shown := newLead(kindScreenElsewhere, "ForceUpdateScreen", "src/Force.tsx", 2)
	shown.Reason = "named like a screen, not in the screen list, and shown by App"
	shown.Evidence = []LeadEvidence{{File: "src/App.tsx", Line: 6, Note: "<Update />"}}
	shown.Fix = "if so, add ForceUpdateScreen under screens.extra in .appstorys-cli.yaml, then run status"
	mentioned := newLead(kindScreenUnregistered, "PromoScreen", "src/Promo.tsx", 1)
	mentioned.Reason = "named like a screen, not in the screen list, and used but never shown as an element"
	mentioned.Evidence = []LeadEvidence{{File: "src/App.tsx", Line: 4, Note: "PromoScreen"}}
	mentioned.Fix = "find what shows it: describe that under screens.route_helpers or screens.route_tables in .appstorys-cli.yaml, or add PromoScreen under screens.extra"
	want := []Lead{shown, mentioned}
	for i := range want {
		want[i].Check, want[i].Platform = check, "react-native"
	}
	if !reflect.DeepEqual(report.Leads, want) {
		t.Errorf("leads = %+v\nwant %+v", report.Leads, want)
	}
}

// The page is a default export, brought in under another name by a path that
// doesn't end in its file's name.
func TestSweepScreenImports(t *testing.T) {
	const page = "const PromoPage = () => <View />;\nexport default PromoPage;"
	const gate = "import { Blocked } from './gate/gate';"
	alias := `{"compilerOptions":{"baseUrl":".","paths":{"@offer":["src/Promo"]}}}`
	for _, tc := range []struct {
		name  string
		load  string // declares Offer
		files map[string]string
	}{
		{"dot", "import Offer from '.';", map[string]string{"src/index.tsx": page}},
		{"index", "import Offer from './index';", map[string]string{"src/index.tsx": page}},
		{"folder's index", "import Offer from './offers/index';", map[string]string{"src/offers/index.tsx": page}},
		{"parent folder", "", map[string]string{"src/index.tsx": page}},
		{"exact alias", "import Offer from '@offer';", map[string]string{"src/Promo.tsx": page, "tsconfig.json": alias}},
		{"require", "const Offer = require('.').default;", map[string]string{"src/index.tsx": page}},
		{"lazy", "const Offer = lazy(() => import('.'));", map[string]string{"src/index.tsx": page}},
		// Babel's own aliases aren't read, so only the path's end can tell.
		{"unresolved alias", "import Offer from '~ui/pages/Promo';", map[string]string{"src/lib/pages/Promo.tsx": page, "src/lib/Promo.tsx": "export default () => <View />;"}},
		{"unresolved alias in a barrel", "import { Offer } from './offers';", map[string]string{"src/offers.ts": "export { default as Offer } from '~ui/pages/Promo';", "src/lib/pages/Promo.tsx": page}},
	} {
		for _, wrapped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, wrapped %t", tc.name, wrapped), func(t *testing.T) {
				use, tag := "", "Offer"
				if wrapped {
					use, tag = "\nconst Blocked = memo(Offer);", "Blocked"
				}
				files := map[string]string{"src/App.tsx": sweepNav(tc.load+use, "if (old) return <"+tag+" />;")}
				if tc.load == "" {
					value := "Offer"
					if wrapped {
						value = "memo(Offer)"
					}
					files["src/App.tsx"] = sweepNav(gate, "if (old) return <Blocked />;")
					files["src/gate/gate.ts"] = "import Offer from '..';\nexport const Blocked = " + value + ";"
				}
				maps.Copy(files, tc.files)
				if got := leadList(t, sweepNavApp(t, files)); got != "screen-elsewhere PromoPage" {
					t.Errorf("leads = %q", got)
				}
			})
		}
	}
}

// A file can pass a whole module on without naming anything in it. The listed
// screen's use means a missed one would go unnoticed.
func TestSweepPassedOnWhole(t *testing.T) {
	for _, tc := range []struct{ source, tag string }{
		{"const all = require('./Promo');\nexport { all };", "all.PromoPage"},
		{"exports.all = require('./Promo');", "all.PromoPage"},
		{"export const all = { promo: require('./Promo') };", "all.promo.PromoPage"},
		{"export const all = { ...require('./Promo') };", "all.PromoPage"},
	} {
		app := sweepNavApp(t, map[string]string{
			"src/App.tsx":   sweepNav("import { all } from './all';", "if (old) return <"+tc.tag+" />;"),
			"src/all.js":    tc.source,
			"src/Home.tsx":  "import { PromoPage } from './Promo';\nexport const HomeScreen = () => <PromoPage />;",
			"src/Promo.tsx": "export const PromoPage = () => <View />;",
		})
		if got := leadList(t, app); got != "screen-elsewhere PromoPage" {
			t.Errorf("%s: leads = %q", tc.source, got)
		}
	}
}

// What shows a guard doesn't depend on how the screen beside it is registered.
func TestSweepGuardBesideScreen(t *testing.T) {
	for _, nav := range []string{
		`<Stack.Screen name="Home" getComponent={() => require('./Home').HomeScreen} />`,
		`{[{ name: 'Home', component: HomeScreen }].map(r => <Stack.Screen name={r.name} component={r.component} />)}`,
		`{Object.entries({ Home: HomeScreen }).map(([name, C]) => <Stack.Screen name={name} component={C} />)}`,
	} {
		app := sweepNavApp(t, map[string]string{
			"src/App.tsx": "import { HomeScreen } from './Home';\nimport Offer from './Promo';\nconst Guarded = withGate(HomeScreen, <Offer />);\n" +
				"export const App = () => {\nif (old) return <Guarded />;\nreturn <Stack.Navigator>" + nav + "</Stack.Navigator>;\n};",
			"src/Promo.tsx": "const PromoPage = () => <View />;\nexport default PromoPage;",
		})
		if got := leadList(t, app); got != "screen-elsewhere PromoPage" {
			t.Errorf("%s: leads = %q", nav, got)
		}
	}
}

// Following a Fix has to clear the lead and list the screen.
func TestSweepFixes(t *testing.T) {
	const (
		usual      = "if so, add PromoPage under screens.extra in .appstorys-cli.yaml, then run status"
		undeclared = "if so, declare it as const PromoPage = ... in its file, add PromoPage under screens.extra in .appstorys-cli.yaml, then run status"
		private    = "const PromoPage = () => <View />;\nexport const gates = { promo: () => <PromoPage /> };"
	)
	for _, tc := range []struct{ name, source, fix, fixed string }{
		{"declared", "export const PromoPage = () => <View />;\nexport const gates = { promo: () => <PromoPage /> };", usual, "export const PromoPage = () => <View />;\nexport const gates = { promo: () => <PromoPage /> };"},
		{"not exported", private, usual, private}, // screens.extra finds it all the same
		{"unnamed", "export default () => <View />;", undeclared, "const PromoPage = () => <View />;\nexport default PromoPage;"},
		{"named inside memo", "export default memo(function PromoPage() { return <View />; });", undeclared, "const PromoPage = memo(function PromoPage() { return <View />; });\nexport default PromoPage;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"src/App.tsx":       sweepNav("import Offer, { gates } from './PromoPage';", "if (old) return <Offer />;\nif (older) return gates.promo();"),
				"src/PromoPage.tsx": tc.source,
			}
			report, err := buildSweep(sweepNavApp(t, files))
			if err != nil {
				t.Fatal(err)
			}
			if len(report.Leads) != 1 || report.Leads[0].Fix != tc.fix {
				t.Errorf("leads = %+v", report.Leads)
			}
			files["src/PromoPage.tsx"] = tc.fixed
			files[".appstorys-cli.yaml"] = "version: 1\nscreens:\n  extra: [PromoPage]\n"
			app := sweepNavApp(t, files)
			if got := leadList(t, app); got != "" {
				t.Errorf("leads once fixed = %q", got)
			}
			if out, _, _ := run(t, "--root", app.Root, "status"); !strings.Contains(out, "screen.tracked:PromoPage") {
				t.Errorf("status once fixed:\n%s", out)
			}
		})
	}
}

func TestSweepNoUseFound(t *testing.T) {
	report, err := buildSweep(sweepNavApp(t, map[string]string{
		"src/App.tsx":   sweepNav("import { price } from './Promo';", ""),
		"src/Promo.tsx": "export const price = 1;\nexport const PromoPage = () => <View />;\nPromoPage.title = 'Promo';",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := newLead(kindScreenUnregistered, "PromoPage", "src/Promo.tsx", 2)
	want.Platform = "react-native"
	want.Reason = "exported from a file the app loads, but the CLI found nothing that uses it"
	want.Evidence = []LeadEvidence{{File: "src/Promo.tsx", Line: 2, Note: "PromoPage"}}
	want.Check = "Does it fill the screen when shown, and could a campaign target it?"
	want.Fix = "find what shows it: describe that under screens.route_helpers or screens.route_tables in .appstorys-cli.yaml, or add PromoPage under screens.extra"
	if !reflect.DeepEqual(report.Leads, []Lead{want}) {
		t.Errorf("leads = %+v\nwant %+v", report.Leads, want)
	}
}

// X.tsx is the web's when each platform has a variant to load instead.
func TestSweepWebVariants(t *testing.T) {
	const page = "export const PromoPage = () => <View />;"
	for _, tc := range []struct {
		name      string
		beside    []string
		app, want string
		notLoaded int
	}{
		{"native", []string{".native.tsx"}, "import { price } from './Promo';", "", 0},
		{"both platforms", []string{".ios.js", ".android.tsx"}, "import { price } from './Promo';", "", 0},
		{"one platform", []string{".ios.tsx"}, "import { price } from './Promo';", "screen-unregistered PromoPage", 0},
		{"another kind of file", []string{".data.tsx"}, "import { price } from './Promo';", "screen-unregistered PromoPage", 0},
		{"native, never loaded", []string{".native.tsx"}, "", "", 0},
		{"one platform, never loaded", []string{".android.tsx"}, "", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"src/App.tsx": sweepNav(tc.app, ""), "src/Promo.tsx": page}
			for _, ext := range tc.beside {
				files["src/Promo"+ext] = "export const price = 1;"
			}
			app := sweepNavApp(t, files)
			if got := leadList(t, app); got != tc.want {
				t.Errorf("leads = %q, want %q", got, tc.want)
			}
			if report, err := buildSweep(app); err != nil || report.NotLoaded.Count != tc.notLoaded {
				t.Errorf("NotLoaded = %+v, want %d, %v", report.NotLoaded, tc.notLoaded, err)
			}
		})
	}
}

// Without a root, the CLI can't tell which files the app loads.
func TestSweepNoUseFoundWithoutRoot(t *testing.T) {
	report, err := buildSweep(sweepNavApp(t, map[string]string{
		"index.js":      "export * from './src/Promo';",
		"src/Promo.tsx": "export const PromoPage = () => <View />;",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Leads) != 1 || report.Leads[0].Reason != "exported, but the CLI found nothing that uses it" {
		t.Errorf("leads = %+v", report.Leads)
	}
}

// Pages that only show each other have elements, so the lead mustn't say they don't.
func TestSweepClosedLoop(t *testing.T) {
	report, err := buildSweep(sweepNavApp(t, map[string]string{
		"src/App.tsx":  sweepNav("import './Tree';", ""),
		"src/Tree.tsx": "import { NodePage } from './Node';\nexport const TreePage = () => <NodePage />;",
		"src/Node.tsx": "import { TreePage } from './Tree';\nexport const NodePage = () => <TreePage />;",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Leads) != 2 {
		t.Fatalf("leads = %+v", report.Leads)
	}
	l := report.Leads[1]
	evidence := []LeadEvidence{{File: "src/Node.tsx", Line: 2, Note: "<TreePage />"}}
	if l.Kind != kindScreenUnregistered || l.Symbol != "TreePage" || !reflect.DeepEqual(l.Evidence, evidence) ||
		l.Reason != "named like a screen, not in the screen list, and shown only by components that show each other" {
		t.Errorf("lead = %+v", l)
	}
}

func TestSweepShownByItself(t *testing.T) {
	report, err := buildSweep(sweepNavApp(t, map[string]string{
		"src/App.tsx":   sweepNav("import { PromoPage } from './Promo';\nconst extra = [PromoPage];", ""),
		"src/Promo.tsx": "export const PromoPage = () => <View><PromoPage /></View>;",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Leads) != 1 || report.Leads[0].Reason != "named like a screen, not in the screen list, and shown only by components that show each other" {
		t.Errorf("leads = %+v", report.Leads)
	}
}

func TestSweepNotLoaded(t *testing.T) {
	app := sweepNavApp(t, map[string]string{
		"old/a/Promo.tsx":    "export const PromoScreen = () => <View />;\nexport const PromoPage = () => <View />;",
		"old/screens/Tip.js": "export default () => <View />;",
		"legacy/Offer.tsx":   "export const OfferScreen = () => <View />;",
		"legacy/Row.tsx":     "export const Row = () => <View />;",
	})
	report, err := buildSweep(app)
	if err != nil {
		t.Fatal(err)
	}
	if want := (SweepNotLoaded{Count: 3, Folders: []string{"legacy/", "old/"}}); !reflect.DeepEqual(report.NotLoaded, want) {
		t.Errorf("NotLoaded = %+v, want %+v", report.NotLoaded, want)
	}
	out, _, err := run(t, "--root", app.Root, "sweep")
	if err != nil || !strings.Contains(out, "\nNot loaded: 3 file(s) the app never loads, in legacy/, old/\n") {
		t.Errorf("sweep: %v\n%s", err, out)
	}
}

// A page registered at the top level of its own file is used, exported or not.
func TestSweepRegisteredInItsOwnFile(t *testing.T) {
	for _, tc := range []struct {
		name, use string
		line      int // of the use, 0 for no lead
	}{
		{"passed to a helper", "register('promo', PromoPage);", 2},
		{"registered as a root", "AppRegistry.registerComponent('Promo', () => PromoPage);", 2},
		{"only given properties", "PromoPage.displayName = 'Promo';\nlog(PromoPage.displayName);", 0},
		{"registered beside a property", "PromoPage.displayName = 'Promo';\nregister(PromoPage);", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := sweepNavApp(t, map[string]string{
				"src/App.tsx":   sweepNav("import './Promo';", ""),
				"src/Promo.tsx": "const PromoPage = () => <View />;\n" + tc.use,
			})
			want := ""
			if tc.line > 0 {
				want = "screen-unregistered PromoPage"
			}
			if got := leadList(t, app); got != want {
				t.Fatalf("leads = %q, want %q", got, want)
			}
			if want == "" {
				return
			}
			l := sweepLeads(t, app)[0]
			if e := l.Evidence[0]; e.File != "src/Promo.tsx" || e.Line != tc.line || e.Note != "PromoPage" {
				t.Errorf("evidence = %+v, want line %d", e, tc.line)
			}
			if !strings.HasSuffix(l.Reason, "used but never shown as an element") {
				t.Errorf("reason = %q", l.Reason)
			}
		})
	}
}

func sweepLeads(t *testing.T, app *App) []Lead {
	t.Helper()
	report, err := buildSweep(app)
	if err != nil {
		t.Fatal(err)
	}
	return report.Leads
}

func TestSweepTracker(t *testing.T) {
	const (
		inner   = "<AppStorys.Screen name={name}>{children}</AppStorys.Screen>;"
		tracked = "export const Tracked = ({ name, children }) => " + inner
		home    = "import { Tracked } from './Tracked';\nexport const HomeScreen = () => <Tracked name=\"Home\"><View /></Tracked>;"
		config  = "version: 1\nscreens:\n  trackers:\n    - {widget: Tracked, name_arg: name}\n"
	)
	for _, tc := range []struct{ name, src, config, want, prop string }{
		{"a prop", tracked, "", "tracker Tracked", "name"},
		{"declared", tracked, config, "", ""},
		{"under another name", "export const Tracked = memo(({ name: title, children }) => <AppStorys.Screen name={title}>{children}</AppStorys.Screen>);", "", "tracker Tracked", "name"},
		{"of props", "export function Tracked(props) { return <AppStorys.Screen name={props.title}>{props.children}</AppStorys.Screen>; }", "", "tracker Tracked", "title"},
		{"taken from props", "export const Tracked = (props) => { const { title = 'x' } = props; return <AppStorys.Screen name={title} />; };", "", "tracker Tracked", "title"},
		{"of a class", "export class Tracked extends React.Component { render() { return <AppStorys.Screen name={this.props.title} />; } }", "", "tracker Tracked", "title"},
		{"spread", "export const Tracked = ({ children, ...rest }) => <AppStorys.Screen {...rest}>{children}</AppStorys.Screen>;", "", "tracker Tracked", "name"},
		{"built from a prop", "export const Tracked = ({ route }) => <AppStorys.Screen name={route.params.title} />;", "", "", ""},
		{"a literal", "export const Tracked = ({ children }) => <AppStorys.Screen name=\"Home\">{children}</AppStorys.Screen>;", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"src/Home.tsx": home, "src/Tracked.tsx": rnSDK + tc.src}
			if tc.config != "" {
				files[".appstorys-cli.yaml"] = tc.config
			}
			app := sweepNavApp(t, files)
			if got := leadList(t, app); got != tc.want {
				t.Fatalf("leads = %q, want %q", got, tc.want)
			}
			if tc.want == "" {
				return
			}
			l := sweepLeads(t, app)[0]
			if want := "add to .appstorys-cli.yaml under screens.trackers: {widget: Tracked, name_arg: " + tc.prop + "}"; l.Fix != want {
				t.Errorf("fix = %q, want %q", l.Fix, want)
			}
			if l.File != "src/Tracked.tsx" || l.Line != 2 || len(l.Evidence) != 1 || l.Evidence[0].Line != 2 || l.Check == "" || l.Reason == "" {
				t.Errorf("lead = %+v", l)
			}
		})
	}
}

func TestSweepAnalytics(t *testing.T) {
	const (
		firebase = "import analytics, { getAnalytics, logEvent } from '@react-native-firebase/analytics';\n"
		mixpanel = "import { Mixpanel } from 'mixpanel-react-native';\n"
		segment  = "import { createClient, SegmentClient, useAnalytics } from '@segment/analytics-react-native';\n"
		posthog  = "import PostHog, { usePostHog } from 'posthog-react-native';\n"
		helper   = "import analytics from '@react-native-firebase/analytics';\nexport const logEvent = (n, p) => "
		callers  = "import { logEvent } from './log';\nlogEvent('a');\nlogEvent('b');"
		three    = "import { track } from './log';\ntrack('a');\ntrack('b');\ntrack(`c`);"
		fire     = "event-direct @react-native-firebase/analytics"
	)
	for _, tc := range []struct {
		name     string
		files    map[string]string
		want     string
		count    int // of the first lead
		evidence int
	}{
		{"a helper", map[string]string{"src/log.ts": helper + "analytics().logEvent(n, p);", "src/a.ts": callers}, "event-helper logEvent", 1, 3},
		{"a helper that calls AppStorys", map[string]string{"src/log.ts": rnSDK + helper + "{ analytics().logEvent(n, p); AppStorys.trackEvent(n); };", "src/a.ts": callers}, "", 0, 0},
		{"one that calls a function that does", map[string]string{
			"src/log.ts":  "import { toStorys } from './sdk';\n" + helper + "{ analytics().logEvent(n, p); toStorys(n); };",
			"src/sdk.ts":  rnSDK + "export function toStorys(n) { AppStorys.trackEvent(n); }",
			"src/a.ts":    callers,
			"src/view.ts": "export const x = 1;",
		}, "", 0, 0},
		{"one that calls a declared wrapper", map[string]string{
			"src/log.ts": "import { bridge } from '@acme/bridge';\n" + helper + "{ analytics().logEvent(n, p); bridge.send(n); };", "src/a.ts": callers,
			".appstorys-cli.yaml": "version: 1\nwrappers:\n  - {method: send, receivers: [bridge], concept: event, name_arg: 0}\n",
		}, "", 0, 0},
		{"declared under wrappers", map[string]string{
			"src/log.ts": helper + "analytics().logEvent(n, p);", "src/a.ts": callers,
			".appstorys-cli.yaml": "version: 1\nwrappers:\n  - {name: logEvent, concept: event, name_arg: 0}\n",
		}, "", 0, 0},
		{"a word that isn't a call", map[string]string{"src/log.ts": helper + "{ analytics().logEvent(n, p); /* AppStorys.trackEvent(n) */ log('AppStorys'); };", "src/a.ts": callers}, "event-helper logEvent", 1, 3},
		{"a class that makes its client", map[string]string{ // MindLogger
			"src/log.ts": mixpanel + "export class Tracker {\nconstructor(token) { this.mixpanel = new Mixpanel(token); }\ntrack(e) { this.mixpanel.track(e); }\n}",
		}, "event-helper track", 1, 1},
		{"a class with a typed field", map[string]string{
			"src/log.ts": posthog + "class Tracker {\nclient?: PostHog;\nsend(e: string) { this.queue(() => this.client?.capture(e)); }\n}\nexport const tracker = new Tracker();",
			"src/a.ts":   "import { tracker } from './log';\ntracker.send('a');",
		}, "event-helper send", 1, 2},
		{"a client assigned later", map[string]string{ // Ledger
			"src/log.ts": segment + "let client: SegmentClient | undefined;\nexport const start = async () => { client = make(); };\nexport const send = async (event) => { await client?.track(event); };",
			"src/a.ts":   "import { send } from './log';\nsend('a');",
		}, "event-helper send", 1, 2},
		{"an untyped client assigned later", map[string]string{
			"src/log.ts": segment + "let client;\nexport const start = () => { client = createClient({}); };\nexport const send = (event) => client.track(event);",
		}, "event-helper send", 1, 1},
		{"a client from another file", map[string]string{ // Papillon
			"src/client.ts": posthog + "const client = new PostHog('');\nexport { client as posthog };",
			"src/log.ts":    "import { posthog } from './client';\nexport function send(event) { posthog.capture(event); }",
		}, "event-helper send", 1, 1},
		{"a client from context, in a hook", map[string]string{ // AtB
			"src/log.ts": "import { type PostHog } from 'posthog-react-native';\nconst Context = createContext<PostHog | undefined>(undefined);\nexport const useLog = () => {\nconst client = useContext(Context);\nreturn useMemo(() => ({ send: (area: string, event: string, properties?: {}) => { client?.capture(`${area}: ${event}`, properties); } }), [client]);\n};",
			"src/a.ts":   "import { useLog } from './log';\nexport const useA = () => { const log = useLog(); log.send('Map', 'opened'); };",
		}, "event-helper send", 1, 2},
		{"a name worked out from a parameter", map[string]string{ // Jitsi, Uniswap
			"src/log.ts": segment + "const client = createClient({});\nexport const send = (event) => { const { name } = clean({ event }); client.track(name); };",
		}, "event-helper send", 1, 1},
		{"an event object", map[string]string{
			"src/log.ts": "import * as amplitude from '@amplitude/analytics-react-native';\nexport const send = (name, id) => amplitude.track({ event_type: name, event_properties: { id } });\nexport const open = (id) => amplitude.track({ event_type: 'open', event_properties: { id } });",
		}, "event-direct @amplitude/analytics-react-native, event-helper send", 1, 1},
		{"direct calls in two components", map[string]string{ // AtB
			"src/A.tsx": firebase + "export const A = ({ id }) => <Button onPress={() => logEvent(getAnalytics(), 'x', { id })} />;",
			"src/B.tsx": firebase + "export const B = () => <Button onPress={() => logEvent(getAnalytics(), 'x')} />;",
		}, fire, 2, 2},
		{"direct calls from a hook, a name that depends on state", map[string]string{
			"src/A.tsx": segment + "export const A = () => { const { track } = useAnalytics(); const [on] = useState(); return <Button onPress={() => { track('x'); track(label(on)); track(on ? 'a' : 'b'); }} />; };",
		}, "event-direct @segment/analytics-react-native", 3, 3},
		{"under another name", map[string]string{
			"src/a.ts": "import { logEvent as fire, getAnalytics } from '@react-native-firebase/analytics';\nfire(getAnalytics(), 'x');",
		}, fire, 1, 1},
		{"a method kept in a variable", map[string]string{
			"src/log.ts": segment + "const client = createClient({});\nexport const send = client.track.bind(client);\nexport const fire = client.track;",
			"src/a.ts":   "import { send, fire } from './log';\nsend('x');\nfire('y');",
		}, "event-direct @segment/analytics-react-native", 2, 2},
		{"a name chosen by a parameter", map[string]string{
			"src/a.ts": segment + "const client = createClient({});\nexport const toggle = (on) => client.track(on ? 'on' : 'off');",
		}, "event-direct @segment/analytics-react-native", 1, 1},
		{"a loop over known names, and over a parameter", map[string]string{
			"src/a.ts": segment + "const client = createClient({});\n['a', 'b'].forEach((n) => client.track(n));\nexport const sendAll = (events) => events.forEach((e) => client.track(e.name));",
		}, "event-direct @segment/analytics-react-native, event-helper sendAll", 1, 1},
		{"a callback nothing calls by name", map[string]string{
			"src/a.ts": segment + "const client = createClient({});\nexport function start(bus) { bus.on('event', (e) => client.track(e.name)); }",
		}, "event-direct @segment/analytics-react-native", 1, 1},
		{"direct, with AppStorys beside it", map[string]string{
			"src/A.tsx": rnSDK + firebase + "export const A = () => <Button onPress={() => { logEvent(getAnalytics(), 'x'); AppStorys.trackEvent('x'); }} />;",
		}, "", 0, 0},
		{"a helper of the app's own backend", map[string]string{
			"src/log.ts": "export function track(event) { fetch(url); }", "src/a.ts": three,
		}, "event-helper track", 1, 4},
		{"a helper the config excludes", map[string]string{
			"src/log.ts": "export function track(event) { fetch(url); }", "src/a.ts": three,
			".appstorys-cli.yaml": "version: 1\nexclude: ['src/log.ts']\n",
		}, "", 0, 0},
		{"with two callers", map[string]string{
			"src/log.ts": "export function track(event) { fetch(url); }", "src/a.ts": "import { track } from './log';\ntrack('a');\ntrack('b');\ntrack(count);",
		}, "", 0, 0},
		{"with its callers in tests", map[string]string{
			"src/log.ts": "export function track(event) { fetch(url); }", "src/a.test.ts": three, "src/b.stories.tsx": three, "src/__mocks__/c.ts": three,
		}, "", 0, 0},
		{"over another helper", map[string]string{
			"src/log.ts": helper + "analytics().logEvent(n, p);", "src/top.ts": "import { logEvent } from './log';\nexport const track = (e) => logEvent(`app_${e}`);",
			"src/a.ts": strings.ReplaceAll(three, "./log", "./top"),
		}, "event-helper logEvent", 1, 2},
		{"beside another helper", map[string]string{ // its own events don't go through it
			"src/log.ts": helper + "analytics().logEvent(n, p);", "src/top.ts": "import { logEvent } from './log';\nexport const track = (e) => { fetch(url, e); logEvent('sent'); };",
			"src/a.ts": strings.ReplaceAll(three, "./log", "./top"),
		}, "event-helper logEvent, event-helper track", 1, 2},
		{"calls whose function isn't known", map[string]string{
			"src/a.tsx": "import { useTracker } from '@acme/tracker';\nexport const A = () => { const tracker = useTracker(); tracker.trackEvent('a'); tracker.trackEvent('b'); tracker.trackEvent('c'); };",
		}, "event-helper trackEvent", 1, 3},
		{"not analytics", map[string]string{
			"src/log.ts": firebase + "import crashlytics from '@react-native-firebase/crashlytics';\nexport const trackPosition = (x, y) => move(x, y);\nexport const logError = (e) => fetch(e);\nexport const setUser = (id) => analytics().setUserId(id);\nexport const note = (m) => crashlytics().log(m);",
			"src/a.ts":   "import { trackPosition, logError, setUser, note } from './log';\ntrackPosition('a', 1); trackPosition('b', 1); trackPosition('c', 1);\nlogError('a'); logError('b'); logError('c');\nsetUser('a'); setUser('b'); setUser('c');\nnote('a'); note('b'); note('c');",
		}, "", 0, 0},
		{"in a file the app never loads", map[string]string{
			"index.js":   "import { AppRegistry } from 'react-native';\nimport { App } from './src/App';\nAppRegistry.registerComponent('demo', () => App);",
			"src/App.js": "export const App = () => <View />;",
			"old/log.ts": helper + "analytics().logEvent(n, p);",
		}, "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := rnApp(t, tc.files)
			if got := leadList(t, app); got != tc.want {
				t.Fatalf("leads = %q, want %q", got, tc.want)
			}
			if tc.want == "" {
				return
			}
			l := sweepLeads(t, app)[0]
			if l.Count != tc.count || len(l.Evidence) != tc.evidence {
				t.Errorf("count = %d, want %d; evidence = %+v, want %d", l.Count, tc.count, l.Evidence, tc.evidence)
			}
		})
	}
}

func TestSweepAnalyticsLead(t *testing.T) {
	log := "import analytics from '@react-native-firebase/analytics';\n\nexport const logEvent = (n, p) => analytics().logEvent(n, p);"
	a := "import { logEvent } from './log';\nlogEvent('a');\n"
	app := rnApp(t, map[string]string{
		"src/log.ts": log, "src/a.ts": a + strings.Repeat("logEvent('b');\n", 11),
		"src/b.ts": "import { getAnalytics, logEvent } from '@react-native-firebase/analytics';\n" + strings.Repeat("logEvent(getAnalytics(), 'x');\n", 12),
	})
	leads := sweepLeads(t, app)
	if len(leads) != 2 {
		t.Fatalf("leads = %+v", leads)
	}
	h, d := leads[0], leads[1]
	if h.File != "src/log.ts" || h.Line != 3 || len(h.Evidence) != 11 ||
		h.Evidence[0] != (LeadEvidence{File: "src/log.ts", Line: 3, Note: "analytics().logEvent(n, p)"}) ||
		h.Evidence[1] != (LeadEvidence{File: "src/a.ts", Line: 2, Note: "logEvent('a')"}) {
		t.Errorf("helper = %+v", h)
	}
	if h.Check != "Does every event the app sends go through it, and which of them should AppStorys get?" {
		t.Errorf("check = %q", h.Check)
	}
	if h.Fix != "if AppStorys should get them, add AppStorys.trackEvent(n, undefined, p) inside it; then run sweep again: it says if the CLI needs a wrappers line to list its callers' events" {
		t.Errorf("fix = %q", h.Fix)
	}
	if d.File != "src/b.ts" || d.Line != 2 || d.Count != 12 || len(d.Evidence) != 10 || d.Evidence[0].Note != "logEvent(getAnalytics(), 'x')" {
		t.Errorf("direct = %+v", d)
	}
	if d.Fix != "the developer chooses which of these AppStorys should get; add AppStorys.trackEvent beside each, or move them into one helper" {
		t.Errorf("fix = %q", d.Fix)
	}
}

// A lead that lists only some of the calls says so: the others can hold personal
// data.
func TestSweepSaysWhenCallsAreLeftOut(t *testing.T) {
	log := "import analytics from '@react-native-firebase/analytics';\nexport const logEvent = (n, p) => analytics().logEvent(n, p);\n"
	helper := func(calls int) map[string]string {
		return map[string]string{
			"src/log.ts": log,
			"src/a.ts":   "import { logEvent } from './log';\n" + strings.Repeat("logEvent('b');\n", calls),
		}
	}
	direct := func(calls int) map[string]string {
		return map[string]string{"src/a.ts": "import { getAnalytics, logEvent } from '@react-native-firebase/analytics';\n" + strings.Repeat("logEvent(getAnalytics(), 'x');\n", calls)}
	}
	loose := func(sends string, calls int) map[string]string {
		return map[string]string{
			"src/log.ts": rnSDK + "export const track = (n) => { " + sends + " };",
			"src/a.tsx":  "export const A = ({ track }) => [" + strings.Repeat("() => track('b'),\n", calls) + "];",
		}
	}
	named := map[string]string{
		"src/log.ts": "export const trackEvent = (n) => fetch(n);",
		"src/a.ts":   "import { trackEvent } from './log';\n" + strings.Repeat("trackEvent('b');\n", 12),
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string // none: nothing is left out
	}{
		{"callers", helper(12), []string{"only the first 10 of its 12 calls are listed"}},
		{"all callers", helper(10), nil},
		{"a helper known by its name", named, []string{"only the first 10 of its 12 calls are listed"}},
		{"calls that may reach a helper", loose("AppStorys.trackEvent(n);", 12), []string{"only the first 10 of the 12 calls are listed"}},
		{"calls that reach no known function", loose("", 12), []string{"only the first 10 of the 12 calls are listed"}},
		{"direct calls", direct(12), []string{"only the first 10 of the 12 calls are listed"}},
		{"all direct calls", direct(10), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leads := sweepLeads(t, rnApp(t, tc.files))
			if len(leads) == 0 {
				t.Fatal("no leads")
			}
			for _, w := range tc.want {
				if !strings.Contains(leads[0].Reason, w) {
					t.Errorf("reason = %q, want %q in it", leads[0].Reason, w)
				}
			}
			if tc.want == nil && strings.Contains(leads[0].Reason, "only the first") {
				t.Errorf("reason = %q", leads[0].Reason)
			}
		})
	}
}

// A helper nothing seems to call may still be the one the app uses.
func TestSweepHelperReason(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/log.ts": "import { createClient } from '@segment/analytics-react-native';\nconst client = createClient({});\nregister({ send: (event) => client.track(event) });",
		"src/a.ts":   "export const go = (tracker) => { tracker.send('a'); };",
	})
	l := sweepLeads(t, app)[0]
	if l.Symbol != "send" || !strings.Contains(l.Reason, "can't tell whether 1 call(s) of a send are calls of this one (the first is src/a.ts:1)") {
		t.Errorf("lead = %+v", l)
	}
}

// Uniswap: the helper is in a package beside the app, whose files aren't the app's.
func TestSweepAnalyticsInAnotherPackage(t *testing.T) {
	app := rnApp(t, map[string]string{
		"package.json":                 `{"workspaces":["apps/*","packages/*"]}`,
		"apps/mobile/package.json":     `{"dependencies":{"react-native":"0.76.0"}}`,
		"packages/wallet/package.json": `{"name":"wallet","main":"send.ts"}`,
		"packages/wallet/send.ts":      "import appsFlyer from 'react-native-appsflyer';\nexport async function sendAppEvent(...args) { const [name, props] = args; await appsFlyer.logEvent(name, props); }",
		"apps/mobile/src/a.ts":         "import { sendAppEvent } from 'wallet';\nsendAppEvent('a');",
	})
	root := filepath.Join(app.Root, "apps", "mobile")
	cfg, err := config.Load(config.LoadOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	leads := sweepLeads(t, &App{Config: cfg, Root: root})
	if len(leads) != 1 || leads[0].Symbol != "sendAppEvent" || leads[0].File != "../../packages/wallet/send.ts" || len(leads[0].Evidence) != 2 {
		t.Fatalf("leads = %+v", leads)
	}
	if want := "add AppStorys.trackEvent(name, undefined, props) inside it"; !strings.Contains(leads[0].Fix, want) {
		t.Errorf("fix = %q, want %q", leads[0].Fix, want)
	}
}

// Eigen: each call sends a name of its own, so the Fix can't use one of them,
// and what the helper is given is an object.
func TestSweepHelperSendsTwoNames(t *testing.T) {
	leads := sweepLeads(t, rnApp(t, map[string]string{
		"src/log.ts": "import { createClient } from '@segment/analytics-react-native';\nconst client = createClient({});\nexport const postEvent = (info) => {\nif (info.a) { const { action } = info; client.track(action, info); return; }\nconst { kind, ...rest } = info; client.track(kind, rest);\n};",
	}))
	if len(leads) != 1 || !strings.Contains(leads[0].Fix, "AppStorys.trackEvent(<event name>, undefined, <properties>)") {
		t.Fatalf("leads = %+v", leads)
	}
}

// leadWant is a lead's symbol, and text its Reason or Fix must have, or must not
// after a "!".
type leadWant struct {
	symbol      string
	reason, fix []string
	evidence    int
}

func checkLeads(t *testing.T, files map[string]string, want []leadWant) {
	t.Helper()
	leads := sweepLeads(t, rnApp(t, files))
	if len(leads) != len(want) {
		t.Fatalf("got %d leads, want %d: %+v", len(leads), len(want), leads)
	}
	check := func(what, got string, parts []string) {
		for _, p := range parts {
			if text, not := strings.CutPrefix(p, "!"); strings.Contains(got, text) == not {
				t.Errorf("%s = %q, want %q", what, got, p)
			}
		}
	}
	for i, w := range want {
		l := leads[i]
		if l.Symbol != w.symbol {
			t.Fatalf("lead %d = %+v, want %s", i, l, w.symbol)
		}
		check("reason", l.Reason, w.reason)
		check("fix", l.Fix, w.fix)
		if w.evidence > 0 && len(l.Evidence) != w.evidence {
			t.Errorf("evidence = %+v, want %d", l.Evidence, w.evidence)
		}
	}
}

// Following every Fix must not send an event twice.
func TestSweepSendsOnce(t *testing.T) {
	const (
		mix      = "import { Mixpanel } from 'mixpanel-react-native';\nconst mixpanel = new Mixpanel('t');\nexport const logMixpanel = (n, p) => mixpanel.track(n, p);\n"
		fire     = "import analytics from '@react-native-firebase/analytics';\nexport const logFirebase = (n, p) => analytics().logEvent(n, p);\n"
		both     = "import { logFirebase } from './fire';\nimport { logMixpanel } from './mix';\n"
		provider = "import { Mixpanel } from 'mixpanel-react-native';\nexport class MixpanelAnalytics {\nmixpanel;\nconstructor(token) { this.mixpanel = new Mixpanel(token); }\ntrack(action, payload) { this.mixpanel.track(action, payload); }\n}\n"
		service  = "import { MixpanelAnalytics } from './provider';\nexport class AnalyticsService {\nprovider: MixpanelAnalytics | undefined;\ninit() { this.provider = new MixpanelAnalytics('t'); }\ntrack(action, payload) { STORYS this.provider.track(`[Mobile] ${action}`, payload); }\n}\nexport const service = new AnalyticsService();\n"
		uses     = "import { service } from './service';\nservice.track('a');\nservice.track('b');\n"
		never    = "never to AppStorys"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []leadWant
	}{
		{"MindLogger, its service sends", map[string]string{
			"src/provider.ts": provider, "src/service.ts": rnSDK + strings.Replace(service, "STORYS", "AppStorys.trackEvent(action, undefined, payload);", 1), "src/a.ts": uses,
		}, nil},
		{"MindLogger, nothing sends", map[string]string{
			"src/provider.ts": provider, "src/service.ts": strings.Replace(service, "STORYS", "", 1), "src/a.ts": uses,
		}, []leadWant{{symbol: "track", reason: []string{never}, fix: []string{"trackEvent(action, undefined, payload) inside it"}}}},
		{"MindLogger, followed, with calls the CLI can't settle", map[string]string{
			"src/provider.ts": rnSDK + strings.Replace(provider, "{ this.mixpanel.track", "{ AppStorys.trackEvent(action, undefined, payload); this.mixpanel.track", 1),
			"src/service.ts":  strings.Replace(service, "STORYS", "", 1) + "let instance;\nexport const getService = () => { if (!instance) { instance = new AnalyticsService(); } return instance; };",
			"src/a.ts":        "import { getService } from './service';\ngetService().track('a');\ngetService().track('b');\ngetService().track('c');",
		}, []leadWant{{
			symbol: "track", reason: []string{"3 calls of a track pass it a name, and the CLI can't tell whether they reach track (src/", "which already sends to AppStorys"},
			fix: []string{"no entry under wrappers can name these events", "!name_arg: "}, // the app sends "[Mobile] a"
		}, {symbol: "track", reason: []string{"track takes it from its caller"}}}},
		{"every call has it beside", map[string]string{
			"src/mix.ts": mix, "src/a.ts": rnSDK + "import { logMixpanel } from './mix';\nexport const go = () => { logMixpanel('a'); AppStorys.trackEvent('a'); };\nlogMixpanel('b');\nAppStorys.trackEvent('b');",
		}, nil},
		{"through a function of the app's", map[string]string{
			"src/mix.ts": mix, "src/sdk.ts": rnSDK + "export const toStorys = (n) => AppStorys.trackEvent(n);",
			"src/a.ts": "import { logMixpanel } from './mix';\nimport { toStorys } from './sdk';\nexport const go = () => { logMixpanel('a'); toStorys('a'); };",
		}, nil},
		{"one of two has", map[string]string{
			"src/mix.ts": mix, "src/a.ts": rnSDK + "import { logMixpanel } from './mix';\nexport const go = () => { logMixpanel('a'); AppStorys.trackEvent('a'); };\nexport const stop = () => { logMixpanel('b'); };",
		}, []leadWant{{symbol: "logMixpanel", reason: []string{"!" + never, "go (src/a.ts:3)", "!stop"}, fix: []string{"beside its other calls, not inside it"}}}},
		{"through functions of functions", map[string]string{
			"src/mix.ts": "import { one } from './sdk';\n" + strings.Replace(mix, "=> mixpanel.track(n, p)", "=> { one(n); mixpanel.track(n, p); }", 1),
			"src/sdk.ts": rnSDK + "const three = (n) => AppStorys.trackEvent(n);\nconst two = (n) => three(n);\nexport const one = (n) => two(n);",
			"src/a.ts":   "import { logMixpanel } from './mix';\nlogMixpanel('a');",
		}, nil},
		{"another event beside it", map[string]string{
			"src/mix.ts": mix, "src/a.ts": rnSDK + "import { logMixpanel } from './mix';\nexport const go = () => { logMixpanel('a'); AppStorys.trackEvent('b'); };",
		}, []leadWant{{symbol: "logMixpanel", reason: []string{never}}}},
		{"two that call each other", map[string]string{
			"src/mix.ts": mix, "src/a.ts": rnSDK + "import { logMixpanel } from './mix';\nexport const f = (n) => { logMixpanel(n); g(n); };\nexport const g = (n) => f(n);\nexport const go = () => { f('a'); AppStorys.trackEvent('a'); };",
		}, nil},

		{"fan-out", map[string]string{
			"src/fire.ts": fire, "src/mix.ts": mix, "src/top.ts": both + "export const track = (n, p) => { logFirebase(n, p); logMixpanel(n, p); };",
			"src/a.ts": "import { track } from './top';\ntrack('a');",
		}, []leadWant{{symbol: "track", reason: []string{"@react-native-firebase/analytics and mixpanel-react-native"}, fix: []string{"trackEvent(n, undefined, p) inside it"}, evidence: 3}}},
		{"fan-out that sends", map[string]string{
			"src/fire.ts": fire, "src/mix.ts": mix, "src/top.ts": rnSDK + both + "export const track = (n, p) => { AppStorys.trackEvent(n, undefined, p); logFirebase(n, p); logMixpanel(n, p); };",
			"src/a.ts": "import { track } from './top';\ntrack('a');",
		}, nil},
		{"fan-out, one through another function", map[string]string{
			"src/fire.ts": fire, "src/mix.ts": mix, "src/top.ts": both + "const mixed = (n) => logMixpanel(`x_${n}`);\nexport const track = (n) => { logFirebase(n); mixed(n); };\nexport const page = (n) => track(n);",
			"src/a.ts": "import { page } from './top';\npage('a');",
		}, []leadWant{{symbol: "track"}}},
		{"fan-out with a library call of its own", map[string]string{
			"src/mix.ts": mix, "src/top.ts": "import analytics from '@react-native-firebase/analytics';\nimport { logMixpanel } from './mix';\nexport const track = (n, p) => { analytics().logEvent(n, p); logMixpanel(n, p); };",
			"src/a.ts": "import { track } from './top';\ntrack('a');",
		}, []leadWant{{symbol: "track", reason: []string{"@react-native-firebase/analytics and mixpanel-react-native"}, evidence: 3}}},
		{"fan-out, and another caller of one", map[string]string{
			"src/fire.ts": fire, "src/mix.ts": mix, "src/top.ts": both + "export const track = (n, p) => { logFirebase(n, p); logMixpanel(n, p); };",
			"src/a.ts": "import { track } from './top';\nimport { logMixpanel } from './mix';\ntrack('a');\nlogMixpanel('b');",
		}, []leadWant{
			{symbol: "logMixpanel", reason: []string{"track (src/top.ts:3)", "calls it"}, fix: []string{"beside its other calls, not inside it"}},
			{symbol: "track", reason: []string{never}},
		}},
		{"fan-out of a class", map[string]string{
			"src/log.ts": "import { Mixpanel } from 'mixpanel-react-native';\nimport analytics from '@react-native-firebase/analytics';\nexport class Log {\nmixpanel = new Mixpanel('t');\ntoFirebase(n) { analytics().logEvent(n); }\ntoMixpanel(n) { this.mixpanel.track(n); }\ntrack(n) { this.toFirebase(n); this.toMixpanel(n); }\n}\nexport const log = new Log();",
			"src/a.ts":   "import { log } from './log';\nlog.track('a');",
		}, []leadWant{{symbol: "track", evidence: 3}}},
		{"fan-out over a list", map[string]string{
			"src/log.ts": "import { Mixpanel } from 'mixpanel-react-native';\nimport analytics from '@react-native-firebase/analytics';\nconst mixpanel = new Mixpanel('t');\nconst providers = [{ track: (n, p) => analytics().logEvent(n, p) }, { track: (n, p) => mixpanel.track(n, p) }];\nexport const trackEvent = (n, p) => providers.forEach((t) => t.track(n, p));",
			"src/a.ts":   "import { trackEvent } from './log';\ntrackEvent('a');",
		}, []leadWant{{symbol: "trackEvent", evidence: 3}}},

		{"fan-out over an object's functions", map[string]string{
			"src/log.ts": "import { Mixpanel } from 'mixpanel-react-native';\nimport analytics from '@react-native-firebase/analytics';\nconst mixpanel = new Mixpanel('t');\nconst sinks = { firebase: (n, p) => analytics().logEvent(n, p), mix: (n, p) => mixpanel.track(n, p) };\nexport const track = (n, p) => [sinks.firebase, sinks.mix].forEach((send) => send(n, p));",
			"src/a.ts":   "import { track } from './log';\ntrack('a');",
		}, []leadWant{{symbol: "track", evidence: 3}}},
		{"a call that may be of another helper", map[string]string{ // Ledger
			"src/log.ts":    "import { createClient } from '@segment/analytics-react-native';\nconst client = createClient({});\nregister({ track: (event) => client.track(event) });",
			"src/a.ts":      "import { logDrawerEvent } from './drawer';\nlogDrawerEvent('a'); logDrawerEvent('b'); logDrawerEvent('c');",
			"src/drawer.ts": "import { track } from 'shared';\nexport const logDrawerEvent = (n) => track(n);",
			"package.json":  `{"dependencies":{"react-native":"0.76.0","shared":"workspace:*"}}`,
		}, []leadWant{
			{symbol: "logDrawerEvent", fix: []string{"; add it to only one of logDrawerEvent and track, since logDrawerEvent may call track"}},
			{symbol: "track", fix: []string{"; add it to only one of logDrawerEvent and track, since logDrawerEvent may call track"}},
		}},

		{"a direct call beside a helper's", map[string]string{ // AtB
			"src/mix.ts": mix, "src/a.ts": "import { logEvent, getAnalytics } from '@react-native-firebase/analytics';\nimport { logMixpanel } from './mix';\nexport const go = () => { logEvent(getAnalytics(), 'x'); logMixpanel('X'); };\nexport const stop = () => { logEvent(getAnalytics(), 'y'); };",
		}, []leadWant{
			{symbol: "logMixpanel"},
			{symbol: "@react-native-firebase/analytics", reason: []string{"logMixpanel (src/a.ts:3)"}, fix: []string{"; skip those beside a call to logMixpanel, or the event is sent twice"}},
		}},
		{"a direct call alone", map[string]string{
			"src/mix.ts": mix, "src/a.ts": "import { logEvent, getAnalytics } from '@react-native-firebase/analytics';\nimport { logMixpanel } from './mix';\nlogMixpanel('X');\nexport const stop = () => { logEvent(getAnalytics(), 'y'); };",
		}, []leadWant{
			{symbol: "logMixpanel"}, {symbol: "@react-native-firebase/analytics", reason: []string{"!logMixpanel"}, fix: []string{"!skip"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkLeads(t, tc.files, tc.want) })
	}
}

// The Fix names what the library is sent, and applying it makes scan list it.
func TestSweepHelperFixName(t *testing.T) {
	const client = "import { Mixpanel } from 'mixpanel-react-native';\nconst mixpanel = new Mixpanel('t');\n"
	for _, tc := range []struct{ name, helper, call, fix, scanned string }{
		{"a property", "export const track = (e) => { mixpanel.track(e.name, e.props); };", "track({ name: 'a', props: {} })", "AppStorys.trackEvent(e.name, undefined, e.props)", "a"},
		{"a template", "export const track = (area, event, p) => { mixpanel.track(`${area}: ${event}`, p); };", "track('Map', 'opened')", "AppStorys.trackEvent(`${area}: ${event}`, undefined, p)", "Map: opened"},
		{"two parameters", "export const track = (screen, action) => { mixpanel.track(`${screen}_${action}`); };", "track('home', 'open')", "AppStorys.trackEvent(`${screen}_${action}`, undefined, <properties>)", "home_open"},
		{"a cast", "export const track = (e) => { mixpanel.track(e as string, { a: 1 }); };", "track('a')", "AppStorys.trackEvent(e, undefined, <properties>)", "a"},
		{"too long", "export const track = (event) => { mixpanel.track(`${event}" + strings.Repeat("x", 60) + "`); };", "track('a')", "AppStorys.trackEvent(<event name>, undefined, <properties>)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"src/log.ts": client + tc.helper, "src/a.ts": "import { track } from './log';\n" + tc.call + ";"}
			checkLeads(t, files, []leadWant{{symbol: "track", fix: []string{tc.fix + " inside it"}}})
			if tc.scanned == "" {
				return
			}
			fix := strings.Replace(tc.fix, "<properties>", "{}", 1)
			files["src/log.ts"] = rnSDK + client + strings.Replace(tc.helper, "{ mixpanel", "{ "+fix+"; mixpanel", 1)
			app := rnApp(t, files)
			var names []string
			for _, s := range rnScan(t, app) {
				names = append(names, s.Name)
			}
			if !slices.Equal(names, []string{tc.scanned}) {
				t.Errorf("scan = %q, want %q", names, tc.scanned)
			}
			if got := leadList(t, app); got != "" {
				t.Errorf("leads after the fix = %q", got)
			}
		})
	}
}

func TestSweepNamedHelper(t *testing.T) {
	const client = "import { Mixpanel } from 'mixpanel-react-native';\nimport analytics from '@react-native-firebase/analytics';\n"
	alone := "its name suggests it sends analytics events, and 3 calls pass it a name; the CLI found no analytics library behind it"
	calls := func(args ...string) string {
		out := "import { trackEvent } from './log';\n"
		for _, a := range args {
			out += "trackEvent(" + a + ");\n"
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []leadWant
	}{
		{"by its name alone", map[string]string{
			"src/log.ts": "export const trackEvent = (event) => fetch(event);", "src/a.ts": calls("'a'", "'b'", "'c'"),
		}, []leadWant{{symbol: "trackEvent", reason: []string{alone, "!never"}, fix: []string{"trackEvent(event, undefined, <properties>)"}}}},
		{"given an object", map[string]string{
			"src/log.ts": "export const trackEvent = (info) => fetch(info);", "src/a.ts": calls("{ name: 'a' }", "{ name: 'b', x }", "{ name: 'c' }"),
		}, []leadWant{{symbol: "trackEvent", reason: []string{alone}, fix: []string{"trackEvent(info.name, undefined, <properties>)"}}}},
		{"taking an object apart", map[string]string{
			"src/log.ts": "export const trackEvent = ({ action: what }) => fetch(what);", "src/a.ts": calls("{ action: 'a' }", "{ action: 'b' }", "{ action: 'c' }"),
		}, []leadWant{{symbol: "trackEvent", fix: []string{"trackEvent(what, undefined, <properties>)"}}}},
		{"an object without a name", map[string]string{
			"src/log.ts": "export const trackEvent = (info) => fetch(info);", "src/a.ts": calls("{ id: 'a' }", "{ id: 'b' }", "{ id: 'c' }"),
		}, nil},
		{"that times a task", map[string]string{ // Joplin
			"src/log.ts": "export const trackEvent = (name, task) => task();", "src/a.ts": calls("'a', () => go()", "'b', async () => { await go(); }", "'c', function () {}"),
		}, nil},
		{"with one callback", map[string]string{
			"src/log.ts": "export const trackEvent = (name, done) => fetch(name).then(done);", "src/a.ts": calls("'a', () => go()", "'b'", "'c'"),
		}, []leadWant{{symbol: "trackEvent"}}},
		{"a static client", map[string]string{
			"src/log.ts": client + "export class Log {\nstatic start() { Log.client = new Mixpanel('t'); }\nstatic send(e) { Log.client.track(e); }\n}",
			"src/a.ts":   "import { Log } from './log';\nLog.send('a');",
		}, []leadWant{{symbol: "send", reason: []string{"mixpanel-react-native"}}}},
		{"a static client set outside its class", map[string]string{
			"src/log.ts": client + "export class Log {\nstatic send(e) { this.client.track(e); }\n}\nLog.client = new Mixpanel('t');",
			"src/a.ts":   "import { Log } from './log';\nLog.send('a');",
		}, []leadWant{{symbol: "send", reason: []string{"mixpanel-react-native"}}}},
		{"two of one name in a file", map[string]string{
			"src/log.ts": client + "const mixpanel = new Mixpanel('t');\nexport const a = { send: (n) => analytics().logEvent(n) };\nexport const b = { send: (e) => mixpanel.track(e) };",
			"src/a.ts":   "import { a, b } from './log';\na.send('x');\nb.send('y');",
		}, []leadWant{{symbol: "send", reason: []string{"@react-native-firebase/analytics", "mixpanel-react-native"}, fix: []string{"trackEvent(n,", "trackEvent(e,"}, evidence: 4}}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkLeads(t, tc.files, tc.want) })
	}
}

// A lead goes away only when every event through the helper is known to reach
// AppStorys.
func TestSweepKeepsWhatIsntKnown(t *testing.T) {
	const (
		mix      = "import { Mixpanel } from 'mixpanel-react-native';\nconst mixpanel = new Mixpanel('t');\nexport const logMix = (n, p) => mixpanel.track(n, p);\n"
		use      = "import { logMix } from './mix';\n"
		provider = "import { Mixpanel } from 'mixpanel-react-native';\nexport class Provider {\nmixpanel = new Mixpanel('t');\ntrack(action, payload) { this.mixpanel.track(action, payload); }\n}\n"
		service  = "import { Provider } from './provider';\nexport class Service {\nprovider = new Provider();\ntrack(action, payload) { SEND this.provider.track(`[Mobile] ${action}`, payload); }\nlogout() { this.track('Logout'); BESIDE }\n}\nlet instance;\nexport const getService = () => { if (!instance) { instance = new Service(); } return instance; };\n"
		calls    = "import { getService } from './service';\ngetService().track('a');\ngetService().track('b');\ngetService().track('c');\n"
		unknown  = "and the CLI can't tell whether 3 call(s) of a track reach it"
		cond     = "; AppStorys gets it only under a condition (src/a.ts:3)"
		never    = "never to AppStorys"
	)
	put := func(send, beside string) string {
		return rnSDK + strings.NewReplacer("SEND", send, "BESIDE", beside).Replace(service)
	}
	helper := func(body string) map[string]string {
		return map[string]string{"src/mix.ts": mix, "src/a.ts": rnSDK + use + body}
	}
	kept := func(symbol string, reason ...string) []leadWant { return []leadWant{{symbol: symbol, reason: reason}} }
	wrapper := []leadWant{{symbol: "track", reason: []string{"3 calls of a track pass it a name", "which already sends to AppStorys"}, fix: []string{"{method: track, receivers: [getService, this], concept: event, name_arg: 0, props_arg: 1}"}}}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []leadWant
	}{
		{"one covered call, the rest unsettled", map[string]string{
			"src/provider.ts": provider, "src/service.ts": put("", "AppStorys.trackEvent('Logout');"), "src/a.ts": calls,
		}, []leadWant{{symbol: "track", reason: []string{unknown}, fix: []string{"beside its other calls, not inside it"}}}},
		{"a context", map[string]string{
			"src/ctx.tsx": rnSDK + "import PostHog from 'posthog-react-native';\nconst client = new PostHog('k');\nconst Ctx = createContext(null);\nexport const Root = () => { const track = useCallback((n) => { client.capture(n); }, []); useEffect(() => { track('open'); AppStorys.trackEvent('open'); }, []); return <Ctx.Provider value={make(track)} />; };\nexport const useLog = () => useContext(Ctx);",
			"src/a.tsx":   "import { useLog } from './ctx';\nexport const A = () => { const log = useLog(); return <Button onPress={() => { log.track('x'); log.track('y'); log.track('z'); }} />; };",
		}, kept("track", unknown)},
		{"a lazy singleton, the shared one covered", map[string]string{
			"src/provider.ts": provider + "let made;\nexport const getProvider = () => { if (!made) { made = new Provider(); } return made; };\nexport const shared = new Provider();",
			"src/s.ts":        rnSDK + "import { shared } from './provider';\nexport const both = (e) => { AppStorys.trackEvent(e); shared.track(e); };\nboth('a');",
			"src/a.ts":        "import { getProvider } from './provider';\ngetProvider().track('a'); getProvider().track('b'); getProvider().track('c');",
		}, kept("track", unknown, "both (src/s.ts:3)")},
		{"unsettled calls that send it too", map[string]string{
			"src/provider.ts": provider + "let made;\nexport const getProvider = () => { if (!made) { made = new Provider(); } return made; };\nexport const shared = new Provider();",
			"src/a.ts":        rnSDK + "import { shared, getProvider } from './provider';\nshared.track('a'); AppStorys.trackEvent('a');\nexport const go = (e) => { getProvider().track(e); AppStorys.trackEvent(e); };",
		}, nil},
		{"through one of the same name", map[string]string{
			"src/provider.ts": provider, "src/service.ts": put("", ""), "src/a.ts": calls,
		}, []leadWant{{symbol: "track", reason: []string{unknown, "!" + unknown + ", " + unknown}}}},
		{"unsettled calls of a function on the way", map[string]string{
			"src/mix.ts": mix, "src/a.ts": rnSDK + use + "class Log { send(n) { logMix(n); }\nstart() { this.send('a'); AppStorys.trackEvent('a'); } }\nlet log;\nexport const getLog = () => { if (!log) { log = new Log(); } return log; };",
			"src/b.ts": "import { getLog } from './a';\ngetLog().send('b');",
		}, kept("logMix", "and the CLI can't tell whether 1 call(s) of a send reach it")},

		{"AppStorys in the service", map[string]string{ // MindLogger
			"src/provider.ts": provider, "src/service.ts": put("AppStorys.trackEvent(action, undefined, payload);", ""), "src/a.ts": calls,
		}, wrapper},
		{"AppStorys in the provider", map[string]string{
			"src/provider.ts": rnSDK + strings.Replace(provider, "{ this.mix", "{ AppStorys.trackEvent(action, undefined, payload); this.mix", 1), "src/service.ts": put("", ""), "src/a.ts": calls,
		}, []leadWant{{symbol: "track", fix: []string{"no entry under wrappers can name these events", "!name_arg: "}}}}, // the app sends "[Mobile] a"
		{"AppStorys in the service, declared", map[string]string{
			"src/provider.ts": provider, "src/service.ts": put("AppStorys.trackEvent(action, undefined, payload);", ""), "src/a.ts": calls,
			".appstorys-cli.yaml": "version: 1\nwrappers:\n  - {method: track, receivers: [getService], concept: event, name_arg: 0}\n",
		}, nil},

		{"an unrelated event in the caller", map[string]string{
			"src/mix.ts": mix, "src/a.tsx": rnSDK + use + "export const Item = ({ item }) => { useEffect(() => { AppStorys.trackEvent('seen'); }, []); return <Button onPress={() => logMix(item.event)} />; };\nexport const L = () => <Item item={{ event: 'tap' }} />;",
		}, kept("logMix", never)},
		{"an unrelated event in the helper", helper("export const track = (n) => { logMix(n); };\ntrack('a');\nexport const send = (n) => { AppStorys.trackEvent('seen'); logMix(n); };\nsend('b');"), kept("logMix", never)},

		{"one of two names", helper("export const go = (on) => { logMix(on ? 'a' : 'b'); AppStorys.trackEvent('a'); };"), kept("logMix", never)},
		{"both names", helper("export const go = (on) => { logMix(on ? 'a' : 'b'); AppStorys.trackEvent(on ? 'a' : 'b'); };"), nil},
		{"two helpers that only call each other", map[string]string{
			"src/m.ts": "import { Mixpanel } from 'mixpanel-react-native';\nimport analytics from '@react-native-firebase/analytics';\nconst mixpanel = new Mixpanel('t');\nexport const one = (n) => { analytics().logEvent(n); two(n); };\nexport const two = (n) => { mixpanel.track(n); one(n); };",
		}, []leadWant{{symbol: "one", reason: []string{never, "!lead of its own"}, fix: []string{"inside it", "!beside"}}}},

		{"under a condition, in the caller", helper("export const track = (n, p) => { logMix(n, p); if (p?.campaign) { AppStorys.trackEvent(n); } };\ntrack('a');"), []leadWant{{symbol: "logMix", reason: []string{cond, "!never"}, fix: []string{"if the condition is there on purpose (consent, readiness, a chosen set of events), dismiss this; otherwise move the call out of it", "!add AppStorys"}}}},
		{"under a condition, in the helper", map[string]string{
			"src/a.ts": rnSDK + "import { Mixpanel } from 'mixpanel-react-native';\nexport const track = (n, p) => { new Mixpanel('t').track(n); p?.campaign && AppStorys.trackEvent(n); };\ntrack('a');",
		}, []leadWant{{symbol: "track", reason: []string{cond, "!never"}, fix: []string{"if the condition is there on purpose (consent, readiness, a chosen set of events), dismiss this; otherwise move the call out of it", "!add AppStorys"}}}},
		{"under a condition, beside the call", helper("export const go = (on) => { logMix('a'); if (on) AppStorys.trackEvent('a'); };"), kept("logMix", cond)},
		{"under a condition, one function down", helper("const storys = (n, p) => { if (p) AppStorys.trackEvent(n); }; export const track = (n, p) => { logMix(n); storys(n, p); };\ntrack('a');"), kept("logMix", cond)},
		{"in the other branch", helper("export const track = (n) => { if (fancy) { AppStorys.trackEvent(n); } else { logMix(n); } };\ntrack('a');"), kept("logMix", cond)},
		{"in one condition with the call", helper("export const track = (n, p) => { if (p) { logMix(n); AppStorys.trackEvent(n); } };\ntrack('a');"), nil},
		{"guarded by the name", helper("export const track = (n) => { logMix(n); if (n) AppStorys.trackEvent(n); };\ntrack('a');"), nil},
		{"guarded by AppStorys being ready", helper("export const track = (n) => { logMix(n); if (storysReady && n != null) { AppStorys.trackEvent(n); } };\ntrack('a');"), nil},
		{"only when AppStorys isn't ready", helper("export const track = (n) => { if (storysReady) { logMix(n); } else { AppStorys.trackEvent(n); } };\ntrack('a');"), kept("logMix", cond)},
		{"a condition that only sounds like ready", helper("export const track = (n) => { logMix(n); if (alreadySent) AppStorys.trackEvent(n); };\ntrack('a');"), kept("logMix", cond)},
		{"in every branch", helper("export const track = (n, p) => { logMix(n, p); if (p) AppStorys.trackEvent(n, undefined, p); else AppStorys.trackEvent(n); };\ntrack('a');"), nil},
		{"in every branch of three", helper("export const track = (n, p) => { logMix(n, p); if (p === 1) { AppStorys.trackEvent(n, undefined, p); } else if (p) { AppStorys.trackEvent(n); } else { AppStorys.trackEvent(n); } };\ntrack('a');"), nil},
		{"on both sides of a ternary", helper("export const track = (n, p) => { logMix(n, p); p ? AppStorys.trackEvent(n, undefined, p) : AppStorys.trackEvent(n); };\ntrack('a');"), nil},
		{"in every branch, one function down", helper("const storys = (n, p) => AppStorys.trackEvent(n, undefined, p);\nexport const track = (n, p) => { logMix(n, p); if (p) { storys(n, p); } else { storys(n); } };\ntrack('a');"), nil},
		{"in every branch, beside the call", helper("export const go = (on) => { logMix('a'); if (on) AppStorys.trackEvent('a', undefined, on); else AppStorys.trackEvent('a'); };"), nil},
		{"another name in the other branch", helper("export const track = (n, p) => { logMix(n, p); if (p) AppStorys.trackEvent(n, undefined, p); else AppStorys.trackEvent('none'); };\ntrack('a');"), kept("logMix", cond)},
		{"in the other branch under a condition", helper("export const track = (n, p) => { logMix(n, p); if (p) { AppStorys.trackEvent(n, undefined, p); } else if (allowed) { AppStorys.trackEvent(n); } };\ntrack('a');"), kept("logMix", cond)},

		{"a function that leads to a helper", map[string]string{ // Rocket.Chat
			"src/log.ts": rnSDK + "import analytics from '@react-native-firebase/analytics';\nexport const logEvent = (n, p) => { analytics().logEvent(n, p); AppStorys.trackEvent(n, undefined, p); };",
			"src/a.tsx":  "import { logEvent } from './log';\nexport const A = () => { const navigateToScreen = (screen) => { logEvent(`GO_${screen.toUpperCase()}`); }; return <Button onPress={() => navigateToScreen('Lock')} />; };",
			"src/b.tsx":  "const actions = ({ navigateToScreen }) => [() => navigateToScreen('One'), () => navigateToScreen('Two'), () => navigateToScreen('Three')];\nexport const B = () => { const navigateToScreen = useCallback((s) => nav.navigate(s), []); return actions({ navigateToScreen }); };",
		}, nil},
		{"a handler that sends to AppStorys", map[string]string{
			"src/a.tsx": rnSDK + "export const A = () => { const handlePress = (id) => { AppStorys.trackEvent(id); }; return <Button onPress={() => handlePress('one')} />; };",
			"src/b.tsx": "export const B = ({ handlePress }) => [() => handlePress('x'), () => handlePress('y'), () => handlePress('z')];",
		}, nil},
		{"a sender with a name of its own, beside a library", map[string]string{
			"src/provider.ts": rnSDK + strings.NewReplacer("track(action, payload) {", "record(action, payload) { AppStorys.trackEvent(action);").Replace(provider) + "let made;\nexport const getProvider = () => { if (!made) { made = new Provider(); } return made; };",
			"src/a.ts":        "import { getProvider } from './provider';\ngetProvider().record('a');",
		}, []leadWant{{symbol: "record", fix: []string{"{method: record, receivers: [getProvider], concept: event, name_arg: 0}"}}}},
		{"one function for each event", map[string]string{ // io-app
			"src/mix.ts":    rnSDK + strings.Replace(mix, "=> mixpanel.track(n, p)", "=> { mixpanel.track(n, p); AppStorys.trackEvent(n, undefined, p); }", 1),
			"src/events.ts": use + "export const trackEventDeclined = (flow) => { logMix('PREFERENCE_DECLINED', { flow }); };",
			"src/a.ts":      "import { trackEventDeclined } from './events';\ntrackEventDeclined('first'); trackEventDeclined('second'); trackEventDeclined('third');",
		}, nil},
		{"after an early return", helper("export const track = (n) => { logMix(n); if (!ready) return; AppStorys.trackEvent(n); };\ntrack('a');"), nil},
		{"only some names", helper("export const track = (n) => { logMix(n); if (n === 'x') AppStorys.trackEvent(n); };\ntrack('a');"), kept("logMix", cond)},
		{"a helper that only sends to AppStorys", map[string]string{
			"src/a.ts": rnSDK + "export const trackEvent = (n) => { if (allowed) AppStorys.trackEvent(n); };\ntrackEvent('a'); trackEvent('b'); trackEvent('c');",
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkLeads(t, tc.files, tc.want) })
	}
}

// Declaring a helper stops scan following it, so the line sweep gives has to
// cover the calls that scan lists already.
func TestSweepWrappersLineKeepsEvents(t *testing.T) {
	const (
		service = rnSDK + "export class Service {\ntrack(action, props) { AppStorys.trackEvent(action, undefined, props); }\nlogout() { this.track('out'); }\n}\nlet made;\nexport const getService = () => { if (!made) { made = new Service(); } return made; };\nexport const shared = new Service();\n"
		sender  = rnSDK + "export class Sender {\nNAME(n, p) { AppStorys.trackEvent(n, undefined, p); }\n}\n"
		through = "import { Sender } from './sender';\nexport class Service {\nsender = new Sender();\ntrack(action, props) { this.sender.NAME(`[Mobile] ${action}`, props); }\nlogout() { this.track('out'); }\n}\nlet made;\nexport const getService = () => { if (!made) { made = new Service(); } return made; };\n"
		use     = "import { getService, shared, Service } from './service';\n"
	)
	named := func(s, name string) string { return strings.ReplaceAll(s, "NAME", name) }
	plain := strings.Replace(through, "`[Mobile] ${action}`", "action", 1)
	for _, tc := range []struct {
		name   string
		files  map[string]string
		line   string // "" when an entry can't name what the app sends
		listed int    // places after the line
	}{
		{"another receiver", map[string]string{ // Enatega
			"src/service.ts": strings.Replace(service, "logout() { this.track('out'); }\n", "", 1), "src/a.ts": use + "shared.track('a'); getService().track('b');",
		}, "{method: track, receivers: [getService, shared], concept: event, name_arg: 0, props_arg: 1}", 2},
		{"this", map[string]string{
			"src/service.ts": service, "src/a.ts": use + "getService().track('b');",
		}, "{method: track, receivers: [getService, this], concept: event, name_arg: 0, props_arg: 1}", 2},
		{"two of one name", map[string]string{ // MindLogger
			"src/sender.ts": named(sender, "track"), "src/service.ts": named(through, "track"), "src/a.ts": use + "getService().track('b');",
		}, "", 0},
		{"two of one name, and one event name", map[string]string{
			"src/sender.ts": named(sender, "track"), "src/service.ts": named(plain, "track"), "src/a.ts": use + "getService().track('b');",
		}, "{method: track, receivers: [getService, this], concept: event, name_arg: 0, props_arg: 1}", 2},
		{"followed all the same", map[string]string{ // scan starts at send, which isn't declared
			"src/sender.ts": named(sender, "send"), "src/service.ts": named(through, "send"), "src/a.ts": use + "getService().track('b');",
		}, "", 0},
		{"followed all the same, and one event name", map[string]string{
			"src/sender.ts": named(sender, "send"), "src/service.ts": named(plain, "send"), "src/a.ts": use + "getService().track('b');",
		}, "{method: track, receivers: [getService], concept: event, name_arg: 0, props_arg: 1}", 2},
		{"through another function", map[string]string{
			"src/service.ts": service, "src/a.ts": use + "const opened = (n) => shared.track(n);\nopened('a'); opened('c'); getService().track('b');",
		}, "{method: track, receivers: [getService, shared, this], concept: event, name_arg: 0, props_arg: 1}", 4},
		{"under other names", map[string]string{
			"src/log.ts": rnSDK + "export const track = (n) => { AppStorys.trackEvent(n); };", "src/b.ts": "import send from './c';\nimport { track as log, track } from './log';\nlog('a'); send('d');\nconst local = track; local('e');\nconst svc = { emit: track }; svc.emit('f');",
			"src/c.ts": "import { track } from './log';\nexport default track;", "src/a.tsx": "export const A = ({ track }) => [() => track('b')];",
		}, "{method: emit, receivers: [svc], concept: event, name_arg: 0}, {name: track, concept: event, name_arg: 0}, {name: send, concept: event, name_arg: 0}, {name: local, concept: event, name_arg: 0}", 5},
		{"the second argument", map[string]string{
			"src/service.ts": strings.Replace(service, "track(action, props) {", "track(area, action, props) {", 1), "src/a.ts": use + "shared.track('Map', 'a'); getService().track('Map', 'b');",
		}, "{method: track, receivers: [getService, shared, this], concept: event, name_arg: 1, props_arg: 2}", 2},
		{"in a function of the same name", map[string]string{ // Enatega's Restaurant.js
			"src/service.ts": service, "src/a.ts": use + "const EVENTS = { a: 'a' };\nexport const go = () => { async function track() { await shared.track(EVENTS.a); } track(); };\ngetService().track('b');",
		}, "{name: getService.track, concept: event, name_arg: 0, props_arg: 1}, {name: shared.track, concept: event, name_arg: 0, props_arg: 1}, {name: this.track, concept: event, name_arg: 0, props_arg: 1}", 3},
		{"in a function of the same name, on its own", map[string]string{
			"src/log.ts": rnSDK + "export const track = (n) => { AppStorys.trackEvent(n); };", "src/b.ts": "import { track as log } from './log';\nconst EVENTS = { a: 'a' };\nexport const go = () => { function track() { log(EVENTS.a); } track(); };",
			"src/a.tsx": "export const A = ({ track }) => [() => track('b')];",
		}, "{name: track, concept: event, name_arg: 0}; scan then no longer lists 1 call(s) it can't declare, such as src/b.ts:3", 0},
		{"no receiver to give", map[string]string{
			"src/service.ts": service, "src/a.ts": use + "new Service().track('a'); getService().track('b');",
		}, "{method: track, receivers: [getService, this], concept: event, name_arg: 0, props_arg: 1}; scan then no longer lists 1 call(s) it can't declare, such as src/a.ts:2", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "the second argument" {
				tc.files["src/service.ts"] = strings.Replace(tc.files["src/service.ts"], "this.track('out')", "this.track('Map', 'out')", 1)
				tc.listed++
			}
			app := rnApp(t, tc.files)
			leads := sweepLeads(t, app)
			if tc.line == "" {
				if len(leads) != 1 || !strings.HasSuffix(leads[0].Fix, noEntry) {
					t.Fatalf("leads = %+v, want one without an entry", leads)
				}
				return
			}
			// A list, so the line pastes as YAML.
			entries, rest, hasRest := strings.Cut(tc.line, "; ")
			count := strings.Count(entries, "concept: event")
			line := "[" + entries + "]"
			if hasRest {
				line += "; " + rest
			}
			if strings.Contains(entries, "receivers:") {
				line += "; leave out a receiver whose calls don't reach it"
			}
			if len(leads) != 1 || !strings.HasSuffix(leads[0].Fix, "under wrappers: "+line) {
				t.Fatalf("leads = %+v, want one with %s", leads, line)
			}
			if tc.listed == 0 {
				return
			}
			places := func(app *App) (out []string) {
				for _, s := range rnScan(t, app) {
					out = append(out, fmt.Sprintf("%s:%d:%d", s.File, s.Line, s.Col))
				}
				return out
			}
			before := places(app)
			_, printed, _ := strings.Cut(leads[0].Fix, "under wrappers: ")
			printed, _, _ = strings.Cut(printed, "; ")
			tc.files[".appstorys-cli.yaml"] = "version: 1\nwrappers: " + printed + "\n"
			app = rnApp(t, tc.files)
			if got := len(app.Config.Wrappers); got != count {
				t.Fatalf("%d wrappers in the config, want %d: %s", got, count, printed)
			}
			after := places(app)
			for _, p := range before {
				if !slices.Contains(after, p) {
					t.Errorf("scan no longer lists %s: %q, was %q", p, after, before)
				}
			}
			if one := slices.Compact(slices.Sorted(slices.Values(after))); len(one) != len(after) || len(after) != tc.listed {
				t.Errorf("scan = %q, want %d places, each once", after, tc.listed)
			}
			if got := leadList(t, app); got != "" {
				t.Errorf("leads after the line = %q", got)
			}
		})
	}
}

func TestSweepHelperNameWords(t *testing.T) {
	for name, want := range map[string]bool{
		"trackBiometricActivationDeclined": false, "trackPrevented": false, "sendGeometrics": false, "logBiometric": false, "track_biometric": false,
		"trackEvent": true, "logevent": true, "trackAppMetric": true, "sendGAEventNow": true, "log_event": true, "TRACK_APP_EVENT": true, "reportAnalytics": true, "track": true, "metric": true, "Capture": true,
	} {
		t.Run(name, func(t *testing.T) {
			leads := sweepLeads(t, rnApp(t, map[string]string{
				"src/log.ts": "export const " + name + " = (flow) => fetch(flow);",
				"src/a.ts":   "import { " + name + " } from './log';\n" + strings.Repeat(name+"('a');\n", 3),
			}))
			if got := len(leads) == 1; got != want {
				t.Errorf("leads = %+v, want one: %v", leads, want)
			}
		})
	}
}
