package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/catalog"
	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/output"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
)

// asJSON is v as the commands print it.
func asJSON(t *testing.T, v any) string {
	t.Helper()
	var b bytes.Buffer
	if err := output.WriteJSON(&b, v); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestShownSource(t *testing.T) {
	pool, err := parse.NewPool(ts.Language(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for src, want := range map[string]string{
		`f('a', "b", x)`:                       `f(***, ***, x)`,
		"f(`a${x}b${g('c')}`, `d`, ``, '')":    "f(`***${x}***${g(***)}`, `***`, ``, '')",
		"f(`${a}: ${b}_x`)":                    "f(`${a}: ${b}***`)",
		`f({ key: 'a', 'x-y': b, n: 12345 })`:  `f({ key: ***, 'x-y': b, n: 12345 })`,
		`f(123456, 0xdeadbeef, 1_234_567n, 7)`: `f(***, ***, ***, 7)`,
		`f(/se"cret/gi, x['name'])`:            `f(***, x['name'])`,
		`f(<A b="c" d={e}>text {g} &amp;</A>)`: `f(<A b=*** d={e}>*** {g} ***</A>)`,
		`f(x /* 'a' */, y)`:                    `f(x , y)`,
		`f(() => import('./a'), require("b"))`: `f(() => import('./a'), require("b"))`,
		`f(x as string, y as T["a"])`:          `f(x as string, y as T["a"])`,
		`f(t<'a' | 'b'>())`:                    `f(t<*** | ***>())`,
	} {
		tree, err := pool.Parse(t.Context(), []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		m := ts.NewModule(tree, []byte(src), "a.tsx")
		if got := shownSource(m, m.Tree.RootNode(), nil); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", src, got, want)
		}
	}
	for _, tc := range []struct{ file, src, want string }{
		{"a.dart", `on ? 'a' : r'b$c' + "d${e('f')}g" + n(1234567)`, `on ? *** : r*** + "***${e(***)}***" + n(***)`},
		{"a.kt", `if (on) "a" else "Opened" + 'c' // d`, `if (on) *** else "Opened" + *** `},
		{"a.kt", "\"\"\"a\nb\"\"\"", "***"},
		{"a.swift", `on ? #"a"# : "b\(c("d"))e", /f"g/, "open`, `on ? *** : "***\(c(***))***", ***, ***`},
	} {
		if got := shownText(tc.file, tc.src, []string{"Opened"}); got != tc.want {
			t.Errorf("%s: %s\ngot  %s\nwant %s", tc.file, tc.src, got, tc.want)
		}
	}
}

// What sweep prints of the source holds no literal but the names it's about.
func TestSweepHidesLiterals(t *testing.T) {
	seg := "import { createClient } from '@segment/analytics-react-native';\n"
	mix := "import { Mixpanel } from 'mixpanel-react-native';\nconst mixpanel = new Mixpanel('SECRET1', true);\n"
	callers := func(call string) string { return "import { send } from './h';\n" + strings.Repeat(call+"\n", 3) }
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"a client made in place": {map[string]string{"src/a.ts": seg + "createClient({ writeKey: 'SECRET1' }).track('App Opened', { a: 'SECRET2' });"},
			[]string{"createClient({ writeKey: *** }).track('App Opened', { a: *** })"}},
		"new in place": {map[string]string{"src/a.ts": "import { Mixpanel } from 'mixpanel-react-native';\nnew Mixpanel('SECRET1', true).track('App Opened');"},
			[]string{"new Mixpanel(***, true).track('App Opened')"}},
		"a chosen name": {map[string]string{"src/a.ts": mix + "mixpanel.track(on === 'SECRET2' ? 'On' : `Off`, `SECRET3`);"},
			[]string{"mixpanel.track(on === *** ? 'On' : `Off`, `***`)"}},
		"a name in an object": {map[string]string{"src/a.ts": "import { track } from '@amplitude/analytics-react-native';\ntrack({ event_type: 'Opened', user_id: 'SECRET1' });"},
			[]string{"track({ event_type: 'Opened', user_id: *** })"}},
		"a helper's properties": {map[string]string{"src/h.ts": mix + "export const send = (n, p) => mixpanel.track(n, { key: 'SECRET2', ...p });", "src/a.ts": callers("send('Opened', { b: 'SECRET3' });")},
			[]string{"mixpanel.track(n, { key: ***, ...p })", "send('Opened', { b: *** })", "AppStorys.trackEvent(n, undefined, <properties>)"}},
		"a helper's other argument": {map[string]string{"src/h.ts": mix + "export const send = (k, n, p) => mixpanel.track(n, p);", "src/a.ts": callers("send('SECRET2', 'Opened', p);")},
			[]string{"send(***, 'Opened', p)", "AppStorys.trackEvent(n, undefined, p)"}},
		"a helper's template": {map[string]string{"src/h.ts": mix + "export const send = (n, p) => mixpanel.track(`SECRET2${n}`, p);", "src/a.ts": callers("send('Opened', p);")},
			[]string{"mixpanel.track(`***${n}`, p)", "AppStorys.trackEvent(<event name>, undefined, p)"}},
		"named like a helper": {map[string]string{"src/h.ts": "export const trackEvent = (n, p) => post(n, p);", "src/a.ts": "import { trackEvent } from './h';\n" + strings.Repeat("trackEvent('Opened', 'SECRET1');\n", 3)},
			[]string{"trackEvent('Opened', ***)"}},
		"a tracker": {map[string]string{"src/T.tsx": rnSDK + "export const Track = ({ name, children }) => <AppStorys.Screen name={name ?? 'Home'} apiKey=\"SECRET1\">{children}</AppStorys.Screen>;"},
			[]string{"<AppStorys.Screen name={name ?? 'Home'} apiKey=***>"}},
	} {
		t.Run(name, func(t *testing.T) {
			report, err := buildSweep(rnApp(t, tc.files))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, l := range report.Leads {
				got = append(got, l.Fix)
				for _, e := range l.Evidence {
					got = append(got, e.Note)
				}
			}
			all := strings.Join(got, "\n")
			if s := asJSON(t, report); strings.Contains(s, "SECRET") {
				t.Errorf("a literal is shown:\n%s", s)
			}
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Errorf("no %q in:\n%s", w, all)
				}
			}
		})
	}
}

// Nor does what the other commands print, on any platform.
func TestCommandsHideLiterals(t *testing.T) {
	for name, tc := range map[string]struct {
		p     project.Platform
		files map[string]string
		names string
	}{
		"react native": {project.ReactNative, map[string]string{
			"package.json": `{"dependencies":{"react-native":"0.76.0"}}`,
			"src/a.tsx": rnSDK + `const send = (k, n, p) => AppStorys.trackEvent(n, undefined, p);
send('SECRET1', 'Opened', p);
AppStorys.trackEvent(on === 'SECRET2' ? 'On' : 'Off', undefined, make('SECRET3'));
AppStorys.trackEvent(make('SECRET4', 12345678));
AppStorys.trackEvent('Keyed', undefined, { [make('SECRET5')]: 1 });
export const A = () => <AppStorys.Screen name={make('SECRET6')} />;
export const B = () => <AppStorys.Screen name={on === 'SECRET7' ? 'Left' : 'Right'} />;
export const Nav = () => <Stack.Navigator><Stack.Screen name={make('SECRET8')} component={A} /><Stack.Screen name="Odd" component={make('SECRET9').Odd} /></Stack.Navigator>;
`}, "Keyed Left Off On Opened Right"},
		"flutter": {project.Flutter, map[string]string{
			"pubspec.yaml": "name: a\ndependencies:\n  flutter:\n    sdk: flutter\n  appstorys_sdk_3_0: {git: {url: 'https://SECRET1@example.com/a.git'}}\n",
			"lib/a.dart":   "void f() {\n  AppStorys.trackEvents(event: make('SECRET2'), metadata: make(\"SECRET3\"));\n  AppStorys.trackEvents(event: 'Opened');\n}\n",
		}, "Opened"},
		"android": {project.Android, map[string]string{
			"app/build.gradle.kts":             "plugins { id(\"com.android.application\") }\n",
			"settings.gradle.kts":              "include(\":app\")\n",
			"app/src/main/AndroidManifest.xml": "<manifest package=\"a\"><application/></manifest>",
			"app/src/main/java/a/A.kt": `package a
import com.appversal.appstorys.AppStorys
fun send(k: String, n: String) { AppStorys.trackEvents(event = n) }
fun f() {
  send("SECRET1", "Opened")
  AppStorys.trackEvents(event = make("SECRET2", 12345678), metadata = make("SECRET3"))
  AppStorys.trackEvents(event = "Keyed", metadata = mapOf(make("SECRET4") to 1))
}
`}, "Keyed Opened"},
		"ios": {project.IOS, map[string]string{
			"Package.swift": "// swift-tools-version:5.9\n",
			"Sources/A.swift": `import AppStorys_iOS
func send(_ k: String, _ n: String) { AppStorys.triggerEvent(n) }
func f() {
  send("SECRET1", "Opened")
  AppStorys.triggerEvent(make("SECRET2", 12345678), metadata: make("SECRET3"))
}
`}, "Opened"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for f, body := range tc.files {
				writeFile(t, root, f, body)
			}
			app := &App{Config: &config.Config{}, Root: root}
			info := project.ProjectInfo{Platform: tc.p}
			sites, err := scanPlatform(app, info)
			if err != nil {
				t.Fatal(err)
			}
			checks, _, err := statusPlatform(app, info)
			if err != nil {
				t.Fatal(err)
			}
			doctor, err := doctorPlatform(app, info, sites)
			if err != nil {
				t.Fatal(err)
			}
			c := catalog.Build(sites)
			for what, v := range map[string]any{"scan": sites, "status": checks, "doctor": doctor, "events list": c} {
				if s := asJSON(t, v); strings.Contains(s, "SECRET") || strings.Contains(s, "12345678") {
					t.Errorf("%s shows a literal:\n%s", what, s)
				}
			}
			var names []string
			for _, s := range sites {
				if s.Name != "" && !slices.Contains(names, s.Name) {
					names = append(names, s.Name)
				}
				if s.Dynamic && s.NameExpr != "" && !strings.Contains(s.NameExpr, "make(***") {
					t.Errorf("NameExpr = %q", s.NameExpr)
				}
			}
			slices.Sort(names)
			if got := strings.Join(names, " "); got != tc.names {
				t.Errorf("names = %s, want %s", got, tc.names)
			}
			var b bytes.Buffer
			if err := writeScanSARIF(&b, sites); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(b.String(), "SECRET") {
				t.Errorf("SARIF shows a literal:\n%s", b.String())
			}
		})
	}
}

var printedEntry = regexp.MustCompile(`under wrappers: (\[\{.*?\}\])`)

// The wrappers entry the CLI prints for a helper it can't tie calls to makes
// events list name them.
func TestPrintedEntryNamesTheEvents(t *testing.T) {
	impl := "let impl;\nexport const setImpl = (i) => { impl = i; };\nexport const emitIt = (...a) => registry.get('a').emitIt(...a);\n"
	for name, tc := range map[string]struct{ helper, call, entry string }{
		"a string":        {"emitIt: (n, p) => AppStorys.trackEvent(n, undefined, p)", "emitIt('Opened', { id: 1 })", "name_arg: 0, props_arg: 1"},
		"an object":       {"emitIt: (o) => AppStorys.trackEvent(o.event, undefined, o.props)", "emitIt({ event: 'Opened', props: { id: 1 } })", "name_arg: 0.event, props_arg: 0.props"},
		"a method":        {"emitIt(o) { AppStorys.trackEvent(o.title, undefined, o.props); }", "emitIt({ title: 'Opened', props: { id: 1 } })", "name_arg: 0.title, props_arg: 0.props"},
		"nested":          {"emitIt: (o) => AppStorys.trackEvent(o.meta.title, undefined, o.props)", "emitIt({ meta: { title: 'Opened' }, props: { id: 1 } })", "name_arg: 0.meta.title"},
		"optional":        {"emitIt: (x, o) => AppStorys.trackEvent(o?.title, undefined, o?.props)", "emitIt(1, { title: 'Opened', props: { id: 1 } })", "name_arg: 1.title"},
		"taken apart":     {"emitIt: ({ title, props }) => AppStorys.trackEvent(title, undefined, props)", "emitIt({ title: 'Opened', props: { id: 1 } })", "name_arg: 0.title"},
		"a variable":      {"emitIt: (o) => { const { title, props } = o; AppStorys.trackEvent(title, undefined, props); }", "emitIt({ title: 'Opened', props: { id: 1 } })", "name_arg: 0.title"},
		"through another": {"emitIt: (o) => inner(o.title, o.props)", "emitIt({ title: 'Opened', props: { id: 1 } })", "name_arg: 0.title"},
	} {
		t.Run(name, func(t *testing.T) {
			app := rnApp(t, map[string]string{
				"src/core.ts": impl,
				"src/h.ts":    rnSDK + "import { setImpl } from './core';\nconst inner = (n, p) => AppStorys.trackEvent(n, undefined, p);\nsetImpl({ " + tc.helper + " });",
				"src/a.ts":    "import { emitIt } from './core';\n" + tc.call + ";",
			})
			c := findCheck(StatusReport{Checks: []StatusCheck{eventsUnreadCheck(rnScan(t, app))}}, "events.unread")
			m := printedEntry.FindStringSubmatch(c.Manual)
			if m == nil || !strings.Contains(m[1], tc.entry) {
				t.Fatalf("Manual = %q, want %s", c.Manual, tc.entry)
			}
			writeFile(t, app.Root, ".appstorys-cli.yaml", "version: 1\nwrappers: "+m[1]+"\n")
			cfg, err := config.Load(config.LoadOptions{Root: app.Root})
			if err != nil {
				t.Fatal(err)
			}
			app.Config = cfg
			events := catalog.Build(rnScan(t, app)).Events
			if len(events) != 1 || events[0].Name != "Opened" || events[0].Properties["id"] != extract.PropNumber {
				t.Errorf("with %s, events = %+v", m[1], events)
			}
		})
	}

	// A property the config can't name: no entry, rather than one that loses it.
	app := rnApp(t, map[string]string{
		"src/core.ts": impl,
		"src/h.ts":    rnSDK + "import { setImpl } from './core';\nsetImpl({ emitIt: (o) => AppStorys.trackEvent(o['event-name']) });",
		"src/a.ts":    "import { emitIt } from './core';\nemitIt({ 'event-name': 'Opened' });",
	})
	c := eventsUnreadCheck(rnScan(t, app))
	if c.Status != CheckWarn || printedEntry.MatchString(c.Manual) || !strings.Contains(c.Manual, "can't") {
		t.Errorf("events.unread = %+v", c)
	}
	if got := leadList(t, app); got != "helper-unread emitIt" {
		t.Errorf("leads = %q", got)
	}
}

// sweep's own entry, for calls that may reach a helper, does too.
func TestSweepEntryNamesTheProperty(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/h.ts": rnSDK + "export const trackEvent = (o) => AppStorys.trackEvent(o.title);",
		"src/a.ts": "import { useTracker } from './t';\nconst t = useTracker();\nt.trackEvent({ title: 'Opened' });",
		"src/t.ts": "export const useTracker = () => useContext(Tracker);",
	})
	report, err := buildSweep(app)
	if err != nil {
		t.Fatal(err)
	}
	if s := asJSON(t, report.Leads); strings.Contains(s, "name_arg: 0,") || strings.Contains(s, "name_arg: 0}") {
		t.Errorf("leads = %s", s)
	}
}

// Nothing status --push sends holds the path of a file that's there.
func TestPushNamesNoFile(t *testing.T) {
	check := func(t *testing.T, app *App) {
		report, err := buildStatus(app)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(buildPushPayload(report, "app", "key", "", PushGit{}))
		if err != nil {
			t.Fatal(err)
		}
		sent := string(data)
		err = filepath.WalkDir(app.Root, func(p string, d fs.DirEntry, err error) error {
			rel, _ := filepath.Rel(app.Root, p)
			if rel = filepath.ToSlash(rel); err == nil && rel != "." && (!d.IsDir() || strings.Contains(rel, "/")) && strings.Contains(sent, rel) {
				t.Errorf("the payload has %s:\n%s", rel, sent)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	fixtures := "../../testdata/fixtures"
	for _, p := range []string{"android", "flutter", "ios", "reactnative"} {
		dirs, err := os.ReadDir(filepath.Join(fixtures, p))
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dirs {
			t.Run(p+"/"+d.Name(), func(t *testing.T) {
				check(t, &App{Config: &config.Config{}, Root: filepath.Join(fixtures, p, d.Name())})
			})
		}
	}
	t.Run("a path with spaces", func(t *testing.T) {
		root := ownPlistApp(t, nil, "")
		writeFile(t, root, "Sample/My Views/Help Page.swift", "import SwiftUI\nstruct HelpPage: View { var body: some View { NavigationStack { Text(\"a\") } } }\n")
		check(t, &App{Config: &config.Config{}, Root: root})
	})
	t.Run("expo router", func(t *testing.T) {
		check(t, rnApp(t, map[string]string{
			"package.json":               `{"main":"expo-router/entry","dependencies":{"react-native":"0.76.0","expo-router":"4.0.0","expo":"52.0.0"}}`,
			"app/_layout.tsx":            "export default function L() { return <Stack />; }",
			"app/(tabs)/index.tsx":       "export default function Home() { return <View />; }",
			"app/(tabs)/item/[id].tsx":   "export default function Item() { return <View />; }",
			"src/deep dir/a+b@2x/un.tsx": rnSDK + "AppStorys.initialize('a');\nAppStorys.initialize('b');",
		}))
	})
	// Without the files, a path is told by its extension.
	report := StatusReport{Checks: []StatusCheck{{Reason: "in Sample/My App.swift; not (src/(a)/[b].tsx:3), App.xcodeproj/project.pbxproj or `C.xcconfig`", File: "Sample/My App.swift"}}}
	got := buildPushPayload(report, "app", "key", "", PushGit{}).Checks[0]
	if want := regexp.MustCompile("^in file:" + got.FileHash + "; not \\(file:\\w{16}:3\\), file:\\w{16} or `file:\\w{16}`$"); !want.MatchString(got.Reason) {
		t.Errorf("reason = %q", got.Reason)
	}
	report.Checks[0].Reason = "it references the local package at ../My Packages/Kit, which does not exist"
	if got := buildPushPayload(report, "app", "key", "", PushGit{}).Checks[0].Reason; strings.Contains(got, "Kit") || !strings.Contains(got, ", which does not exist") {
		t.Errorf("reason = %q", got)
	}
}

func TestEventsListSortsProperties(t *testing.T) {
	props := map[string]extract.PropType{}
	for _, k := range strings.Split("hgfedcba", "") {
		props[k] = extract.PropNumber
	}
	for range 5 {
		got := catalogRows([]catalog.Item{{Name: "x", Properties: props}})[0][4]
		if want := "a:number,b:number,c:number,d:number,e:number,f:number,g:number,h:number"; got != want {
			t.Fatalf("properties = %s", got)
		}
	}
}

// entryRound is an app whose helper emitIt the CLI can't tie its calls to: the
// Fix it prints, and with the entry in that, the names events list then has.
func entryRound(t *testing.T, helper, calls string) (fix, names string, after StatusCheck, leads string) {
	t.Helper()
	app := rnApp(t, map[string]string{
		"src/core.ts": "let impl;\nexport const setImpl = (i) => { impl = i; };\nexport const emitIt = (...a) => registry.get('a').emitIt(...a);\n",
		"src/h.ts":    rnSDK + "import { setImpl } from './core';\nconst inner = (n, p) => AppStorys.trackEvent(n, undefined, p);\nclass S { " + helper + " }\nsetImpl(new S());",
		"src/a.ts":    "import { emitIt } from './core';\n" + calls,
	})
	fix = eventsUnreadCheck(rnScan(t, app)).Manual
	m := printedEntry.FindStringSubmatch(fix)
	if m == nil {
		return fix, "", StatusCheck{}, leadList(t, app)
	}
	writeFile(t, app.Root, ".appstorys-cli.yaml", "version: 1\nwrappers: "+m[1]+"\n")
	cfg, err := config.Load(config.LoadOptions{Root: app.Root})
	if err != nil {
		t.Fatal(err)
	}
	app.Config = cfg
	sites := rnScan(t, app)
	var all []string
	for _, e := range catalog.Build(sites).Events {
		all = append(all, e.Name)
	}
	slices.Sort(all)
	return fix, strings.Join(all, ","), eventsUnreadCheck(sites), leadList(t, app)
}

// An entry names what the app sends, or there's none.
func TestPrintedEntryNamesTheWholeName(t *testing.T) {
	obj, str := "emitIt({ event: 'Evt', name: 'No' });", "emitIt('Evt');"
	for name, tc := range map[string]struct{ body, calls, arg string }{ // arg is name_arg, or "" for no entry
		"template of a property": {"(o) { AppStorys.trackEvent(`app_${o.event}`); }", obj, ""},
		"template":               {"(n) { AppStorys.trackEvent(`app_${n}`); }", str, ""},
		"sum":                    {"(n) { AppStorys.trackEvent('app_' + n); }", str, ""},
		"through another":        {"(n) { inner('app_' + n); }", str, ""},
		"lower case":             {"(o) { AppStorys.trackEvent(o.event.toLowerCase()); }", obj, ""},
		"replaced":               {"(n) { AppStorys.trackEvent(n.replace(' ', '_')); }", str, ""},
		"looked up":              {"(n) { AppStorys.trackEvent(NAMES[n]); }", str, ""},
		"trimmed":                {"(n) { AppStorys.trackEvent(n.trim()); }", str, "0"},
		"trimmed property":       {"(o) { AppStorys.trackEvent(o.event.trim()); }", obj, "0.event"},
		"cast":                   {"(n) { AppStorys.trackEvent(n as string); }", str, "0"},
		"cast property":          {"(o) { AppStorys.trackEvent((o as any).event as string); }", obj, "0.event"},
		"variable":               {"(n) { const e = n; AppStorys.trackEvent(e); }", str, "0"},
	} {
		t.Run(name, func(t *testing.T) {
			fix, names, _, leads := entryRound(t, "emitIt"+tc.body, tc.calls)
			if tc.arg == "" {
				if printedEntry.MatchString(fix) || !strings.Contains(fix, "can't") || !strings.Contains(leads, "helper-unread emitIt") {
					t.Errorf("Fix = %q, names %s; leads %s", fix, names, leads)
				}
				return
			}
			if !strings.Contains(fix, "name_arg: "+tc.arg+"}") || names != "Evt" {
				t.Errorf("Fix = %q, names %s", fix, names)
			}
		})
	}
}

// The Fix says how many calls stay without a name once its entry is there, and
// the entry is the one that leaves fewest.
func TestPrintedEntrySaysWhatItLoses(t *testing.T) {
	either, typed := "emitIt(o) { AppStorys.trackEvent(o.event ?? o.name); }", "emitIt(o) { AppStorys.trackEvent(typeof o === 'string' ? o : o.event); }"
	for _, tc := range []struct{ helper, calls, arg, names string }{
		{either, "emitIt({ event: 'A' });\nemitIt({ name: 'B' });", "0.event", "A,"},
		{typed, "emitIt('A');\nemitIt({ event: 'B' });", "0", "A,"},
		{typed, "emitIt('A');\nemitIt({ event: 'B' });\nemitIt({ event: 'C' });", "0.event", "B,C"},
	} {
		fix, names, _, _ := entryRound(t, tc.helper, tc.calls)
		if !strings.Contains(fix, "name_arg: "+tc.arg+"}") || !strings.Contains(fix, "1 call(s)") || strings.Trim(names, ",") != strings.Trim(tc.names, ",") {
			t.Errorf("%s: Fix = %q, names %s", tc.helper, fix, names)
		}
	}
	if fix, _, _, _ := entryRound(t, either, "emitIt({ event: 'A' });"); strings.Contains(fix, "call(s) stay") {
		t.Errorf("Fix = %q", fix)
	}
}

// An entry for one of a helper's events says so when it can't name another.
func TestPrintedEntrySaysWhatItCantName(t *testing.T) {
	fix, names, _, _ := entryRound(t, "emitIt(n) { AppStorys.trackEvent(n); AppStorys.trackEvent('app_' + n); }", "emitIt('Evt');")
	if names != "Evt" || !strings.Contains(fix, "name_arg: 0}]"+unnamedEvent) {
		t.Errorf("Fix = %q, names %s", fix, names)
	}
}

// Adding the entry closes the lead of a helper that leads to another one, for the
// calls the entry covers.
func TestPrintedEntryClosesTheLead(t *testing.T) {
	_, names, after, leads := entryRound(t, "emitIt(n, p) { inner(n, p); }", "emitIt('Evt', { id: 1 });")
	if names != "Evt" || after.Status != CheckPass || leads != "" {
		t.Errorf("names %s, events.unread %+v, leads %q", names, after, leads)
	}

	app := rnApp(t, map[string]string{
		"src/h.ts": rnSDK + "const send = (n, p) => AppStorys.trackEvent(n, undefined, p);\nclass S { go(n, p) { send(n, p); } }",
		"src/a.ts": "const s = useS();\ns.go('One', {});\nconst other = useS();\nother.go('Two', {});",
	})
	app.Config.Wrappers = []config.WrapperConfig{{Method: "go", Receivers: []string{"s"}, Concept: "event", NameArg: config.ArgSpec{Position: new(int)}}}
	c := eventsUnreadCheck(rnScan(t, app))
	if c.Status != CheckWarn || !strings.Contains(c.Reason, "1 call(s) of a go") || !strings.Contains(c.Manual, "receivers: [other]") {
		t.Errorf("events.unread = %+v", c)
	}
}

// sweep's own entries follow the same rule.
func TestSweepEntryNamesTheWholeName(t *testing.T) {
	app := rnApp(t, map[string]string{
		"src/h.ts": rnSDK + "export const trackEvent = (n) => AppStorys.trackEvent(`app_${n}`);",
		"src/a.ts": "import { useTracker } from './t';\nconst t = useTracker();\nt.trackEvent('Opened');",
		"src/t.ts": "export const useTracker = () => useContext(Tracker);",
	})
	report, err := buildSweep(app)
	if err != nil {
		t.Fatal(err)
	}
	if s := asJSON(t, report.Leads); strings.Contains(s, "name_arg: 0") || !strings.Contains(s, "no entry under wrappers") {
		t.Errorf("leads = %s", s)
	}
}

func TestPushShowsInfoPlist(t *testing.T) {
	hash := func(string) string { return "H" }
	isFile := func(p string) bool { return p == "Info.plist" || p == "My Info.plist" }
	for reason, want := range map[string]string{
		"the app's Info.plist, which has no such entry": "the app's Info.plist, which has no such entry",
		"in Sample/Info.plist or (Info.plist)":          "in H or (Info.plist)",
		"in My Info.plist":                              "in H",
		"in AppInfo.plist":                              "in H",
	} {
		if got := hidePaths(reason, isFile, hash); got != want {
			t.Errorf("%q: got %q, want %q", reason, got, want)
		}
	}
}
