package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/rules"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

const rnSDK = "import { AppStorys } from '@appstorys/appstorys-react-native';\n"

func rnEvents(t *testing.T, app *App) []extract.CallSite {
	t.Helper()
	var out []extract.CallSite
	for _, s := range rnScan(t, app) {
		if s.Kind == "event" {
			out = append(out, s)
		}
	}
	return out
}

// rnNames renders events as a sorted "a, b"; ? is one the CLI can't name.
func rnNames(sites []extract.CallSite) string {
	var out []string
	for _, s := range sites {
		n := s.Name
		if s.Dynamic {
			n = "?"
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func eventProps(sites []extract.CallSite) string {
	var out []string
	for _, s := range sites {
		for _, k := range slices.Sorted(maps.Keys(s.Properties)) {
			out = append(out, k+":"+string(s.Properties[k]))
		}
	}
	return strings.Join(out, ", ")
}

type eventCase struct {
	name, want string
	src        string // src/a.tsx, after the SDK import
	files      map[string]string
	config     string
}

func runEventCases(t *testing.T, cases []eventCase, render func([]extract.CallSite) string) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			if tc.src != "" {
				files["src/a.tsx"] = rnSDK + tc.src
			}
			maps.Copy(files, tc.files)
			if tc.config != "" {
				files[".appstorys-cli.yaml"] = "version: 1\nwrappers:\n" + tc.config
			}
			if got := render(rnEvents(t, rnApp(t, files))); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRNSDKByImport(t *testing.T) {
	pkg := "'@appstorys/appstorys-react-native'"
	runEventCases(t, []eventCase{
		{name: "alias", want: "x", files: map[string]string{"src/a.ts": "import { AppStorys as AS } from " + pkg + ";\nAS.trackEvent('x');"}},
		{name: "namespace", want: "x", files: map[string]string{"src/a.ts": "import * as SDK from " + pkg + ";\nSDK.AppStorys.trackEvent('x');"}},
		{name: "default", want: "x", files: map[string]string{"src/a.ts": "import Story from " + pkg + ";\nStory.trackEvent('x');"}},
		{name: "require", want: "x", files: map[string]string{"src/a.js": "const { AppStorys: A } = require(" + pkg + ");\nA.trackEvent('x');"}},
		{name: "dynamic import", want: "x", files: map[string]string{"src/a.ts": "async function f() { const { AppStorys: A } = await import(" + pkg + "); A.trackEvent('x'); }"}},
		{name: "re-export", want: "x", files: map[string]string{
			"src/sdk.ts": "export { AppStorys as Tracker } from " + pkg + ";",
			"src/a.ts":   "import { Tracker } from './sdk';\nTracker.trackEvent('x');"}},
		{name: "mjs", want: "x", files: map[string]string{"src/a.mjs": rnSDK + "AppStorys.trackEvent('x');"}},
		{name: "destructured", want: "x", src: "const { trackEvent } = AppStorys;\ntrackEvent('x');"},
		{name: "method in a variable", want: "x", src: "const t = AppStorys.trackEvent;\nt('x');"},
		{name: "bound", want: "x", src: "const t = AppStorys.trackEvent.bind(AppStorys);\nt('x');"},
		{name: "instance in a variable", want: "x", src: "const sdk = AppStorys;\nsdk.trackEvent('x');"},
		{name: "cast", want: "x", src: "(AppStorys as any).trackEvent('x');"},
		{name: "non-null", want: "x", src: "AppStorys!.trackEvent('x');"},
		{name: "optional", want: "x", src: "AppStorys?.trackEvent?.('x');"},
		{name: "computed", want: "x", src: "AppStorys['trackEvent']('x');"},
		{name: "bound with its name", want: "x", src: "const b = <Button onPress={AppStorys.trackEvent.bind(null, 'x')} />;"},
		{name: "call", want: "x", src: "AppStorys.trackEvent.call(AppStorys, 'x');"},
		{name: "from a hook", want: "x", src: "const useSdk = () => AppStorys;\nfunction C() { const s = useSdk(); s.trackEvent('x'); }"},
		{name: "not imported", want: "x", files: map[string]string{"src/a.ts": "AppStorys.trackEvent('x');"}},
		{name: "another AppStorys", want: "", files: map[string]string{
			"src/other.ts": "export const AppStorys = { trackEvent(e) {} };",
			"src/a.ts":     "import { AppStorys } from './other';\nAppStorys.trackEvent('x');"}},
		{name: "comment", want: "", src: "// AppStorys.trackEvent('x');"},
	}, rnNames)
}

// The SDK's other calls are found the same way.
func TestRNSDKByImportOtherCalls(t *testing.T) {
	app := rnApp(t, map[string]string{"src/a.tsx": "import { AppStorys as AS, Screen } from '@appstorys/appstorys-react-native';\nAS.initialize('k');\nAS.trackScreen('Home');\nconst C = () => <Screen name=\"Cart\"><View /></Screen>;"})
	var got []string
	for _, s := range rnScan(t, app) {
		got = append(got, s.Kind+" "+s.Name)
	}
	slices.Sort(got)
	if g := strings.Join(got, ", "); g != "init , overlay-host , screen Cart, screen Home" {
		t.Errorf("got %q", g)
	}
}

func TestRNEventHelpers(t *testing.T) {
	h := func(helper, use string) map[string]string {
		return map[string]string{"src/h.tsx": rnSDK + helper, "src/a.tsx": use}
	}
	runEventCases(t, []eventCase{
		{name: "function", want: "x, y", files: h("export function log(e, p) { AppStorys.trackEvent(e, undefined, p); }", "import { log } from './h';\nlog('x', { k: 1 });\nlog('y');")},
		{name: "renamed import", want: "x", files: h("export const log = (e) => AppStorys.trackEvent(e);", "import { log as l } from './h';\nl('x');")},
		{name: "namespace import", want: "x", files: h("export const log = (e) => AppStorys.trackEvent(e);", "import * as H from './h';\nH.log('x');")},
		{name: "default export", want: "x", files: h("export default (e) => AppStorys.trackEvent(e);", "import send from './h';\nsend('x');")},
		{name: "object", want: "x", files: h("export const Analytics = { log(e) { AppStorys.trackEvent(e); } };", "import { Analytics } from './h';\nAnalytics.log('x');")},
		{name: "instance", want: "x", files: h("class A { log(e) { AppStorys.trackEvent(e); } }\nexport default new A();", "import a from './h';\na.log('x');")},
		{name: "singleton", want: "x", files: h("export class A { private static instance: A; static getInstance(): A { if (!A.instance) { A.instance = new A(); } return A.instance; } log(e) { AppStorys.trackEvent(e); } }", "import { A } from './h';\nA.getInstance().log('x');")},
		{name: "subclass", want: "x", files: h("class Base { log(e) { AppStorys.trackEvent(e); } }\nclass A extends Base {}\nexport const a = new A();", "import { a } from './h';\na.log('x');")},
		{name: "typed parameter", want: "x", files: h("export class A { log(e: string) { AppStorys.trackEvent(e); } }", "import { A } from './h';\nfunction buy(a: A) { a.log('x'); }")},
		{name: "static", want: "x", files: h("export class A { static log(e) { AppStorys.trackEvent(e); } }", "import { A } from './h';\nA.log('x');")},
		{name: "this", want: "x", files: h("class A { log(e) { AppStorys.trackEvent(e); } login() { this.log('x'); } }", "")},
		{name: "hook", want: "x", files: h("export const useAnalytics = () => { const track = (e) => AppStorys.trackEvent(e); return { track }; };", "import { useAnalytics } from './h';\nfunction C() { const { track } = useAnalytics(); track('x'); }")},
		{name: "hook called in place", want: "x", files: h("export const useAnalytics = () => useMemo(() => ({ track: (e) => AppStorys.trackEvent(e) }), []);", "import { useAnalytics } from './h';\nfunction C() { useAnalytics().track('x'); }")},
		{name: "useCallback", want: "x", files: h("export const useTrack = () => useCallback((e) => AppStorys.trackEvent(e), []);", "import { useTrack } from './h';\nfunction C() { const track = useTrack(); track('x'); }")},
		{name: "object parameter", want: "x", files: h("export const log = ({ name, ...p }) => AppStorys.trackEvent(name, undefined, p);", "import { log } from './h';\nlog({ name: 'x', k: 1 });")},
		{name: "two hops", want: "x", files: h("const send = (e) => AppStorys.trackEvent(e);\nexport const log = (e) => send(e);", "import { log } from './h';\nlog('x');")},
		{name: "rest arguments", want: "x", files: h("const send = (e, p) => AppStorys.trackEvent(e);\nexport const log = (...args) => send(...args);", "import { log } from './h';\nlog('x', {});")},
		{name: "a function per event", want: "x", files: h("const send = (e) => AppStorys.trackEvent(e);\nexport const trackLogin = () => send('x');", "import { trackLogin } from './h';\ntrackLogin();\ntrackLogin();")},
		{name: "prefix", want: "app_x", files: h("export const log = (e) => AppStorys.trackEvent(`app_${e}`);", "import { log } from './h';\nlog('x');")},
		{name: "default name", want: "tap, x", files: h("export const log = (e = 'tap') => AppStorys.trackEvent(e);", "import { log } from './h';\nlog();\nlog('x');")},
		{name: "component", want: "x", files: h("export const Track = ({ event }) => { useEffect(() => { AppStorys.trackEvent(event); }, []); return null; };", "import { Track } from './h';\nconst C = () => <Track event=\"x\" />;")},
		{name: "prop", want: "x, y", files: h("export const Btn = memo((props) => <P onPress={() => { if (props.event) AppStorys.trackEvent(props.event); }} />);", "import { Btn } from './h';\nconst C = () => <><Btn event=\"x\" /><Btn event={'y'} /><Btn title=\"none\" /></>;")},
		{name: "empty prop", want: "", files: h("export const Btn = ({ event }) => <P onPress={() => { if (event) AppStorys.trackEvent(event); }} />;", "import { Btn } from './h';\nconst C = () => <Btn event=\"\" />;")},
		{name: "prop of a class", want: "x", files: h("export class Btn extends React.Component { tap = () => { const { event } = this.props; AppStorys.trackEvent(event); }; render() { return <P />; } }", "import { Btn } from './h';\nconst C = () => <Btn event=\"x\" />;")},
		{name: "props passed down", want: "x", files: h("export const Btn = ({ event }) => <P onPress={() => AppStorys.trackEvent(event)} />;\nexport const Big = (props) => <Btn {...props} />;\nexport const Other = ({ event, ...rest }) => <Btn {...rest} />;", "import { Big, Other } from './h';\nconst C = () => <><Big event=\"x\" /><Other event=\"no\" /></>;")},
		{name: "several SDKs", want: "x", files: h("const providers = [{ track: (e, p) => AppStorys.trackEvent(e, undefined, p) }];\nexport const log = (e, p) => providers.forEach((q) => q.track(e, p));", "import { log } from './h';\nlog('x');")},
		{name: "a runtime name at one call", want: "?, x", files: h("export const log = (e) => AppStorys.trackEvent(e);", "import { log } from './h';\nlog('x');\nlog(route.params.name);")},
		{name: "recursive", want: "x", files: h("export const log = (e, n) => { if (n) log(e, n - 1); AppStorys.trackEvent(e); };", "import { log } from './h';\nlog('x', 1);")},
		{name: "never called", want: "?", files: h("export const log = (e) => AppStorys.trackEvent(e);", "")},
		{name: "another function of the same name", want: "x", files: h("export const log = (e) => AppStorys.trackEvent(e);", "import { log } from './h';\nlog('x');\nconst C = () => { const log = (m) => console.log(m); log('no'); };")},
		{name: "declared and called by another", want: "x", src: "const tap = (n) => log(n);\ntap('x');", config: "  - {name: log, name_arg: 0}\n"},
		{name: "declared, its body not followed twice", want: "x", files: h("export const log = (e) => AppStorys.trackEvent(e);", "import { log } from './h';\nlog('x');"), config: "  - {name: log, name_arg: 0}\n"},
		{name: "declared, renamed import", want: "x", files: map[string]string{"src/h.ts": "export function log(e) {}", "src/a.ts": "import { log as l } from './h';\nl('x');"}, config: "  - {name: log, name_arg: 0}\n"},
		{name: "declared, namespace import", want: "x", files: map[string]string{"src/h.ts": "export function log(e) {}", "src/a.ts": "import * as A from './h';\nA.log('x');"}, config: "  - {name: log, name_arg: 0}\n"},
		{name: "declared on this", want: "x", files: map[string]string{"src/a.ts": "class C { m() { this.analytics.track('x'); } }"}, config: "  - {method: track, receivers: [this.analytics], name_arg: 0}\n"},
	}, rnNames)
}

func TestRNEventHelperSites(t *testing.T) { // where the name is, not the helper
	app := rnApp(t, map[string]string{
		"src/h.ts":  rnSDK + "export const log = (e, p) => AppStorys.trackEvent(e, undefined, p);\n",
		"src/a.tsx": "import { log } from './h';\nfunction buy() {\n  log('Bought', { sku, qty: 1 });\n}\n",
	})
	got := rnEvents(t, app)
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	s := got[0]
	if s.File != "src/a.tsx" || s.Line != 3 || s.Enclosing != "buy" || s.ResolvedFrom != "log" || eventProps(got) != "qty:number, sku:dynamic" {
		t.Errorf("got %+v", s)
	}
}

func TestRNEventNameForms(t *testing.T) {
	one := "  - {name: log, name_arg: 0.event}\n"
	runEventCases(t, []eventCase{
		{name: "escape", want: "it's", src: `AppStorys.trackEvent('it\'s');`},
		{name: "template", want: "shop_x", src: "const N = 'x';\nAppStorys.trackEvent(`shop_${N}`);"},
		{name: "template of a choice", want: "a_on, b_on", src: "AppStorys.trackEvent(`${on ? 'a' : 'b'}_on`);"},
		{name: "joined", want: "shop_x", src: "const N = 'x';\nAppStorys.trackEvent('shop_' + N);"},
		{name: "template of a runtime value", want: "?", src: "AppStorys.trackEvent(`tab_${id}`);"},
		{name: "fallback", want: "?, x", src: "AppStorys.trackEvent(route.name ?? 'x');"},
		{name: "one side at runtime", want: "?, x", src: "AppStorys.trackEvent(on ? 'x' : route.name);"},
		{name: "itself or a default", want: "box, x", src: "const f = (id) => AppStorys.trackEvent(id ? id : 'box');\nf('x');\nf();"},
		{name: "a condition its caller settles", want: "close, xClose", src: "const f = (id) => AppStorys.trackEvent(id ? `${id}Close` : 'close');\nf('x');\nf();"}, // AtB
		{name: "and", want: "x", src: "AppStorys.trackEvent(on && 'x');"},
		{name: "map", want: "a, b", src: "const M = { p: 'a', q: 'b' };\nfunction f() { AppStorys.trackEvent(M[route.key]); }"},
		{name: "map by its caller's key", want: "a", src: "const M = { p: 'a', q: 'b' };\nfunction f(k) { AppStorys.trackEvent(M[k]); }\nf('p');"},
		{name: "part of a key", want: "a, b", src: "const M = { NP_A: 'a', NP_B: 'b', OTHER: 'c' };\nfunction f() { AppStorys.trackEvent(M[`NP_${route.key}`]); }"},
		{name: "let in branches", want: "a, b", src: "function f(on) { let n; if (on) n = 'a'; else n = 'b'; AppStorys.trackEvent(n); }"},
		{name: "let reassigned", want: "a, b", src: "function f(on) { let n = 'a'; if (on) { n = 'b'; } AppStorys.trackEvent(n); }"},
		{name: "function", want: "x", src: "const n = () => 'x';\nAppStorys.trackEvent(n());"},
		{name: "function with a switch", want: "a, b", src: "function n(k) { switch (k) { case 1: return 'a'; default: return 'b'; } }\nAppStorys.trackEvent(n(z));"},
		{name: "list", want: "a, b", src: "['a', 'b'].forEach((n) => AppStorys.trackEvent(n));"},
		{name: "list of objects", want: "a, b", src: "const T = [{ e: 'a' }, { e: 'b' }];\nconst C = () => T.map((t) => <Button onPress={() => AppStorys.trackEvent(t.e)} />);"},
		{name: "for of", want: "a, b", src: "for (const n of ['a', 'b']) { AppStorys.trackEvent(n); }"},
		{name: "union type", want: "a, b", src: "function f(n: 'a' | 'b') { AppStorys.trackEvent(n); }"},
		{name: "map through a helper", want: "a, b", src: "const M = { p: 'a', q: 'b' };\nconst log = (e) => AppStorys.trackEvent(e);\nfunction f() { log(M[route.key]); }"},
		{name: "switch through a helper", want: "a", src: "const log = (e) => AppStorys.trackEvent(e);\nfunction f(action) { switch (action.type) { case 'a': log(action.type); } }"},
		{name: "case", want: "x", src: "AppStorys.trackEvent('X'.toLowerCase());"},
		{name: "replaced", want: "GO_HOME", src: "const f = (r) => AppStorys.trackEvent(`GO_${r.replace('View', '').toUpperCase()}`);\nf('HomeView');"}, // Rocket.Chat
		{name: "useMemo", want: "a, b", src: "function C() { const n = useMemo(() => (on ? 'a' : 'b'), [on]); AppStorys.trackEvent(n); }"},
		{name: "json", want: "x", src: "import E from './e.json';\nAppStorys.trackEvent(E.A);", files: map[string]string{"src/e.json": `{"A":"x"}`}},
		{name: "object from a function", want: "x", src: "const analytics = () => { const events = { A: 'x' }; return { events }; };\nfunction C() { const a = analytics(); AppStorys.trackEvent(a.events.A); }"}, // Enatega
		{name: "switch on the name", want: "a, b, c", src: "function f(action) { switch (action.type) { case 'a': case 'b': AppStorys.trackEvent(action.type); break; case C: AppStorys.trackEvent(action.type); } }\nconst C = 'c';"},
		{name: "typesafe-actions", want: "ADD_REQ, OPEN", src: "const add = createAsyncAction('ADD_REQ', 'ADD_OK', 'ADD_NO')<void, void, Error>();\nconst open = createStandardAction('OPEN')<void>();\nfunction f(action) { switch (action.type) { case getType(add.request): case getType(open): AppStorys.trackEvent(action.type); } }"}, // IO
		{name: "nested path", want: "x", src: "log({ meta: { event: 'x' } });", config: "  - {name: log, name_arg: 0.meta.event}\n"},
		{name: "path in a choice", want: "a, b", src: "log(on ? { event: 'a' } : { event: 'b' });", config: one},
		{name: "path in a builder with two returns", want: "a, b", src: "const mk = (k) => { if (k) return { event: 'a' }; return { event: 'b' }; };\nlog(mk(1));", config: one},
		{name: "path in a builder's parameter", want: "x, y", src: "const mk = (event, p = {}) => ({ event, p });\nlog(mk('x', {}));\nlog(mk('y'));", config: one},       // Jitsi
		{name: "either of two paths", want: "x, y", src: "log({ event: 'x' });\nlog({ action_name: 'y' });", config: one + "  - {name: log, name_arg: 0.action_name}\n"}, // Eigen
	}, rnNames)
}

func TestRNEventProperties(t *testing.T) {
	runEventCases(t, []eventCase{
		{name: "shorthand", want: "id:dynamic, n:number", src: "const n = 1;\nAppStorys.trackEvent('x', undefined, { id, n });"},
		{name: "spread", want: "j:string, k:number", src: "const b = { k: 1 };\nAppStorys.trackEvent('x', undefined, { ...b, j: 'a' });"},
		{name: "conditional spread", want: "k:number", src: "AppStorys.trackEvent('x', undefined, { ...(on ? { k: 1 } : {}) });"},
		{name: "and spread", want: "k:number", src: "AppStorys.trackEvent('x', undefined, { ...(on && { k: 1 }) });"},
		{name: "computed key", want: "[other]:number, id:string", src: "const K = { ID: 'id' };\nAppStorys.trackEvent('x', undefined, { [K.ID]: 'a', [other]: 1 });"}, // MindLogger
		{name: "variable", want: "k:number", src: "const b = { k: 1 };\nAppStorys.trackEvent('x', undefined, b);"},
		{name: "cast", want: "k:number", src: "AppStorys.trackEvent('x', undefined, { k: 1 } as P);"},
		{name: "types", want: "a:string, b:number, c:bool, d:bool, e:string, f:dynamic", src: "AppStorys.trackEvent('x', undefined, { a: `t${v}`, b: -1, c: !v, d: v === 1, e: on ? 'p' : 'q', f: v });"},
		{name: "through a helper", want: "k:number, src:string", src: "const log = (e, p) => AppStorys.trackEvent(e, undefined, { ...p, src: 'app' });\nlog('x', { k: 1 });"},
		{name: "of an object event", want: "k:number", src: "log({ event: 'x', k: 1 });", config: "  - {name: log, name_arg: 0.event}\n"},
	}, eventProps)
}

func rnLint(t *testing.T, app *App) string {
	t.Helper()
	fs, err := lintProject(app, []project.Platform{project.ReactNative})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range fs {
		if f.RuleID != "init-missing" {
			out = append(out, fmt.Sprintf("%s %s:%d %s", f.RuleID, f.Site.File, f.Site.Line, f.Message))
		}
	}
	return strings.Join(out, "\n")
}

func TestRNEventWarnings(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string // each in lint's output; none means no findings
	}{
		{"another platform's method", map[string]string{"src/a.ts": rnSDK + "AppStorys.trackEvents('x');"}, []string{"unknown-sdk-method src/a.ts:2", "trackEvent"}},
		{"properties as the campaign id", map[string]string{"src/a.ts": rnSDK + "AppStorys.trackEvent('x', { k: 1 });"}, []string{"event-properties-position src/a.ts:2", "third"}},
		{"a campaign id", map[string]string{"src/a.ts": rnSDK + "AppStorys.trackEvent('x', id, { k: 1 });\nAppStorys.trackEvent('x', undefined, { k: other });\nAppStorys.trackEvent('x', null);"}, nil},
		{"package not installed", map[string]string{"package.json": `{"dependencies":{"react-native":"0.76.0","@acme/events":"1.0.0"}}`, "src/a.ts": rnSDK + "import { Names } from '@acme/events';\nAppStorys.trackEvent(Names.Open);"}, []string{"dynamic-name src/a.ts:3", "@acme/events", "install"}},
		{"a library's result isn't a missing name", map[string]string{"package.json": `{"dependencies":{"react-native":"0.76.0","lib":"1.0.0"}}`, "src/a.ts": rnSDK + "import { pick } from 'lib';\nAppStorys.trackEvent(pick(a));"}, []string{"computed at runtime"}},
		{"unread helper on a context", map[string]string{
			"src/h.tsx": rnSDK + "const Ctx = createContext(null);\nexport const Provider = () => { const track = (e) => AppStorys.trackEvent(e); return <Ctx.Provider value={{ track }} />; };\nexport const useAnalytics = () => useContext(Ctx);",
			"src/a.tsx": "import { useAnalytics } from './h';\nfunction C() { const ax = useAnalytics(); ax.track('x'); console.track('no'); }",
		}, []string{"dynamic-name src/h.tsx:3", "wrappers: [{method: track, receivers: [ax], concept: event, name_arg: 0}]"}},
		{"helper handed to a registry", map[string]string{ // Ledger
			"src/core.ts": "let impl;\nexport const setAnalytics = (i) => { impl = i; };\nexport const track = (e) => registry.get('a').send(e);",
			"src/h.ts":    rnSDK + "import { setAnalytics } from './core';\nsetAnalytics({ track: (e) => AppStorys.trackEvent(e) });",
			"src/a.ts":    "import { track } from './core';\ntrack('x');",
		}, []string{"dynamic-name src/h.ts:3", "{name: track, concept: event, name_arg: 0}"}},
		{"helper called through a workspace package", map[string]string{ // Ledger
			"package.json": `{"dependencies":{"react-native":"0.76.0","@appstorys/appstorys-react-native":"5.0.2","@shared/analytics":"workspace:*"}}`,
			"src/h.ts":     rnSDK + "import { setAnalytics } from '@shared/analytics';\nsetAnalytics({ track: (e) => AppStorys.trackEvent(e) });",
			"src/a.ts":     "import { track } from '@shared/analytics';\ntrack('x');",
			"src/b.ts":     "export const f = (c) => { c.track(); };", // another track, which can't be it
		}, []string{"dynamic-name src/h.ts:3", "{name: track, concept: event, name_arg: 0}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := rnLint(t, rnApp(t, tc.files))
			if len(tc.want) == 0 && got != "" {
				t.Errorf("got %s", got)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("no %q in:\n%s", w, got)
				}
			}
		})
	}
}

// What a helper's hint says to add makes its events readable.
func TestRNUnreadHelperStatus(t *testing.T) {
	files := map[string]string{
		"src/h.tsx": rnSDK + "const Ctx = createContext(null);\nexport const Provider = () => { const track = (e) => AppStorys.trackEvent(e); return <Ctx.Provider value={{ track }} />; };\nexport const useAnalytics = () => useContext(Ctx);",
		"src/a.tsx": "import { useAnalytics } from './h';\nfunction C() { const ax = useAnalytics(); ax.track('x'); }",
	}
	find := func(app *App) StatusCheck {
		t.Helper()
		report, err := buildStatus(app)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range report.Checks {
			if c.ID == "events.unread" {
				return c
			}
		}
		t.Fatal("no events.unread check")
		return StatusCheck{}
	}
	c := find(rnApp(t, maps.Clone(files)))
	if c.Status != CheckWarn || !strings.Contains(c.Manual, "{method: track, receivers: [ax], concept: event, name_arg: 0}") {
		t.Errorf("check = %+v", c)
	}
	files[".appstorys-cli.yaml"] = "version: 1\nwrappers:\n  - {method: track, receivers: [ax], concept: event, name_arg: 0}\n"
	app := rnApp(t, files)
	if got := rnNames(rnEvents(t, app)); got != "x" {
		t.Errorf("events = %q", got)
	}
	if c := find(app); c.Status != CheckPass {
		t.Errorf("check = %+v", c)
	}
}

func TestWrapperArgumentPathIsChecked(t *testing.T) {
	root := rnApp(t, map[string]string{"src/a.ts": ""}).Root
	for _, bad := range []string{"0.", "0.a-b", "0..a", "0[1]"} {
		writeFile(t, root, ".appstorys-cli.yaml", "version: 1\nwrappers:\n  - {name: log, name_arg: "+fmt.Sprintf("%q", bad)+"}\n")
		if _, err := config.Load(config.LoadOptions{Root: root}); err == nil {
			t.Errorf("name_arg %q was accepted", bad)
		}
	}
}

func TestWrapperThatCanMatchNothingIsRefused(t *testing.T) {
	root := rnApp(t, map[string]string{"src/a.ts": ""}).Root
	for bad, want := range map[string]string{
		"{method: track, name_arg: 0}":      "receivers",
		"{receivers: [a], name_arg: 0}":     "method",
		"{concept: event, name_arg: event}": "name",
	} {
		writeFile(t, root, ".appstorys-cli.yaml", "version: 1\nwrappers:\n  - "+bad+"\n")
		_, err := config.Load(config.LoadOptions{Root: root})
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "entry 1") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestWrapperWithoutThatArgumentSaysSo(t *testing.T) {
	entry := func(arg string) string {
		return "version: 1\nwrappers:\n  - {name: logIt, concept: event" + arg + "}\n"
	}
	rn := rnApp(t, map[string]string{"src/a.ts": "logIt('x');\n", ".appstorys-cli.yaml": entry(", name_arg: 2")})
	fl, flInfo := realApp(t, map[string]string{"lib/a.dart": "void f() { logIt('x'); }\n"}, entry(", name_arg: event"))
	for _, tc := range []struct {
		app  *App
		p    project.Platform
		want string
	}{{rn, project.ReactNative, "no argument 2"}, {fl, flInfo.Platform, "no argument event"}} {
		sites, err := scanPlatform(tc.app, project.ProjectInfo{Platform: tc.p, Root: tc.app.Root})
		if err != nil {
			t.Fatal(err)
		}
		ok := false
		for _, s := range sites {
			ok = ok || s.Dynamic && strings.Contains(s.Unread, tc.want) && strings.Contains(s.Fix, "name_arg")
		}
		if !ok {
			t.Errorf("%s: %+v", tc.p, sites)
		}
	}
}

func TestUnknownTypeIsNoConflict(t *testing.T) {
	sites := []extract.CallSite{
		{Kind: "event", Name: "x", Properties: map[string]extract.PropType{"k": extract.PropDynamic}},
		{Kind: "event", Name: "x", Properties: map[string]extract.PropType{"k": extract.PropString}},
	}
	for _, f := range rules.Run(sites, rnSymbols(t), nil) {
		if f.RuleID == "property-type-conflict" {
			t.Errorf("finding = %+v", f)
		}
	}
}

func rnSymbols(t *testing.T) *symbols.Map {
	t.Helper()
	m, err := symbols.LoadPlatform("react-native")
	if err != nil {
		t.Fatal(err)
	}
	return m
}
