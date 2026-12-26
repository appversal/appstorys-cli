package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
)

// propsCase is a helper whose calls the source doesn't settle, and the props_arg
// that the printed wrappers entry should have for it. want "" is none, and note
// that the entry says it doesn't show the properties.
type propsCase struct {
	name  string
	files map[string]string
	want  string
	note  bool
	props string // what the calls outside the helper are listed with after the entry
}

// checkPropsEntry adds the entry printed in fix to the app, as it's printed.
func checkPropsEntry(t *testing.T, fix string, tc propsCase, config func(entry string)) bool {
	t.Helper()
	_, printed, ok := strings.Cut(fix, "under wrappers: ")
	if !ok {
		t.Fatalf("no entry in %q", fix)
	}
	if got := strings.HasSuffix(printed, hiddenProps); got != tc.note {
		t.Errorf("says the properties aren't shown = %v, want %v: %s", got, tc.note, printed)
	}
	if strings.Contains(printed, "under wrappers: ") {
		t.Errorf("more than one entry: %s", printed)
	}
	printed, _, _ = strings.Cut(printed, "; ")
	want := ", props_arg: " + tc.want + "}"
	if n := strings.Count(printed, "props_arg"); tc.want == "" && n > 0 || tc.want != "" && (n == 0 || n != strings.Count(printed, want)) {
		t.Errorf("entry = %s, want props_arg %q", printed, tc.want)
		return false
	}
	if !strings.HasPrefix(printed, "[{") || !strings.HasSuffix(printed, "}]") {
		t.Errorf("not a list, which wrappers takes: %s", printed)
	}
	config("version: 1\nwrappers: " + printed + "\n")
	return true
}

// piiSites are the places of the personal data warnings.
func piiSites(t *testing.T, app *App, p project.Platform) string {
	t.Helper()
	fs, err := lintProject(app, []project.Platform{p})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range fs {
		if f.RuleID == "pii-property" {
			out = append(out, fmt.Sprintf("%s:%d %s", f.Site.File, f.Site.Line, f.Message))
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

func propsOutside(sites []extract.CallSite, helper string) string {
	return eventProps(slices.DeleteFunc(slices.Clone(sites), func(s extract.CallSite) bool { return s.Kind != "event" || strings.HasSuffix(s.File, helper) }))
}

// The entry a sweep lead prints takes the place of the helper's own reading, so
// it has to show the same properties.
func TestSweepWrappersEntryShowsProperties(t *testing.T) {
	service := func(track string) string {
		return rnSDK + "export class Service {\n" + track + "\n}\nlet made;\nexport const getService = () => { if (!made) { made = new Service(); } return made; };\nexport const shared = new Service();\n"
	}
	use := "import { getService, shared } from './service';\n"
	calls := use + "shared.track('a', { email: 'x' }); getService().track('b', { phone: 'y', n: 1 });"
	objects := use + "shared.track({ event: 'a', data: { email: 'x' } }); getService().track({ event: 'b', data: { phone: 'y' } });"
	for _, tc := range []propsCase{
		{"a parameter", map[string]string{"src/service.ts": service("track(n, p) { AppStorys.trackEvent(n, undefined, p); }"), "src/a.ts": calls}, "1", false, "email:string, n:number, phone:string"},
		{"through a variable, with a default", map[string]string{"src/service.ts": service("track(n, p = {}) { const all = p ?? {}; AppStorys.trackEvent(n, undefined, all); }"), "src/a.ts": calls}, "1", false, "email:string, n:number, phone:string"},
		{"nothing passed yet", map[string]string{"src/service.ts": service("track(n, p) { AppStorys.trackEvent(n, undefined, p); }"), "src/a.ts": use + "shared.track('a'); getService().track('b');"}, "1", false, ""},
		{"through another helper", map[string]string{
			"src/send.ts":    rnSDK + "export const send = (id, n, p) => { AppStorys.trackEvent(n, undefined, p); };",
			"src/service.ts": "import { send } from './send';\n" + strings.TrimPrefix(service("track(n, p) { send(1, n, p); }"), rnSDK), "src/a.ts": calls,
		}, "1", false, "email:string, n:number, phone:string"},
		{"a property of an object", map[string]string{"src/service.ts": service("track({ event, data }) { AppStorys.trackEvent(event, undefined, data); }"), "src/a.ts": objects}, "0.data", false, "email:string, phone:string"},
		{"the rest of the object", map[string]string{
			"src/service.ts": service("track({ event, ...rest }) { AppStorys.trackEvent(event, undefined, rest); }"),
			"src/a.ts":       use + "shared.track({ event: 'a', email: 'x' }); getService().track({ event: 'b', phone: 'y' });",
		}, "", true, "email:string, phone:string"},
		{"merged with others", map[string]string{"src/service.ts": service("track(n, p) { AppStorys.trackEvent(n, undefined, { ...p, app: 'x' }); }"), "src/a.ts": calls}, "", true, ""},
		{"merged, nothing passed yet", map[string]string{"src/service.ts": service("track(n, p) { AppStorys.trackEvent(n, undefined, { ...p, app: 'x' }); }"), "src/a.ts": use + "shared.track('a'); getService().track('b');"}, "", true, ""},
		{"built inside", map[string]string{"src/service.ts": service("track(n, email) { AppStorys.trackEvent(n, undefined, { email }); }"), "src/a.ts": use + "shared.track('a', 'x'); getService().track('b', 'y');"}, "", true, ""},
		{"from a function", map[string]string{"src/service.ts": service("track(n) { AppStorys.trackEvent(n, undefined, this.common()); }"), "src/a.ts": use + "shared.track('a'); getService().track('b');"}, "", true, ""},
		{"none", map[string]string{"src/service.ts": service("track(n) { AppStorys.trackEvent(n); }"), "src/a.ts": calls}, "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := rnApp(t, maps.Clone(tc.files))
			leads := sweepLeads(t, app)
			if len(leads) != 1 {
				t.Fatalf("leads = %+v", leads)
			}
			before := piiSites(t, app, project.ReactNative)
			files := maps.Clone(tc.files)
			if !checkPropsEntry(t, leads[0].Fix, tc, func(c string) { files[".appstorys-cli.yaml"] = c }) {
				return
			}
			app = rnApp(t, files)
			if got := propsOutside(rnEvents(t, app), "service.ts"); got != tc.props {
				t.Errorf("properties = %q, want %q", got, tc.props)
			}
			// Before the entry, the call the sweep asks about has no warning yet.
			if after := piiSites(t, app, project.ReactNative); !tc.note {
				for _, w := range strings.Split(before, "\n") {
					if !strings.Contains(after, w) {
						t.Errorf("warning lost: %s\nleft: %s", w, after)
					}
				}
			}
		})
	}
}

// The same for the entry that scan, lint and status print.
func TestRNUnreadHelperEntryShowsProperties(t *testing.T) {
	provider := func(track string) string {
		return rnSDK + "const Ctx = createContext(null);\nexport const Provider = () => { const track = " + track + "; return <Ctx.Provider value={{ track }} />; };\nexport const useAnalytics = () => useContext(Ctx);"
	}
	use := func(call string) string {
		return "import { useAnalytics } from './h';\nfunction C() { const ax = useAnalytics(); " + call + " }\nfunction D({ track }) { track('y', { phone: 'p' }); }"
	}
	calls := use("ax.track('x', { email: 'e' });")
	for _, tc := range []propsCase{
		{"a parameter", map[string]string{"src/h.tsx": provider("(e, p) => AppStorys.trackEvent(e, undefined, p)"), "src/a.tsx": calls}, "1", false, "email:string, phone:string"},
		{"a property of an object", map[string]string{
			"src/h.tsx": provider("({ event, data }) => AppStorys.trackEvent(event, undefined, data)"),
			"src/a.tsx": "import { useAnalytics } from './h';\nfunction C() { const ax = useAnalytics(); ax.track({ event: 'x', data: { email: 'e' } }); }",
		}, "0.data", false, "email:string"},
		{"merged with others", map[string]string{"src/h.tsx": provider("(e, p) => AppStorys.trackEvent(e, undefined, { ...p, app: 'x' })"), "src/a.tsx": calls}, "", true, ""},
		{"none", map[string]string{"src/h.tsx": provider("(e) => AppStorys.trackEvent(e)"), "src/a.tsx": calls}, "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fix := eventsUnread(t, rnApp(t, maps.Clone(tc.files))).Manual
			files := maps.Clone(tc.files)
			if !checkPropsEntry(t, fix, tc, func(c string) { files[".appstorys-cli.yaml"] = c }) {
				return
			}
			app := rnApp(t, files)
			if got := propsOutside(rnEvents(t, app), "h.tsx"); got != tc.props {
				t.Errorf("properties = %q, want %q", got, tc.props)
			}
			if got := piiSites(t, app, project.ReactNative); strings.Contains(got, "email") != strings.Contains(tc.props, "email") {
				t.Errorf("warnings = %q", got)
			}
		})
	}
}

func TestNativeUnreadHelperEntryShowsProperties(t *testing.T) {
	kt := func(helper, call string) map[string]string {
		return map[string]string{"H.kt": ktSDK + helper, "A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\n" + call + " }"}
	}
	swift := func(helper, call string) map[string]string {
		return map[string]string{"H.swift": swSDK + helper, "A.swift": "func f() { let tracker = Registry.find(\"t\")\n" + call + " }"}
	}
	for _, tc := range []struct {
		platform project.Platform
		propsCase
	}{
		{project.Android, propsCase{"a parameter", kt("class Tracker { fun track(e: String, p: Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = p) } }", "tracker.track(\"x\", mapOf(\"email\" to \"e\"))"), "1", false, "email:string"}},
		{project.Android, propsCase{"can be null", kt("class Tracker { fun track(e: String, p: Map<String, Any>? = null) { val q = p ?: emptyMap()\nAppStorys.trackEvents(event = e, metadata = q) } }", "tracker.track(\"x\", p = mapOf(\"email\" to \"e\"))"), "1", false, "email:string"}},
		{project.Android, propsCase{"of an event object", kt("class E(val key: String, val data: Map<String, Any>)\nclass Tracker { fun track(e: E) { AppStorys.trackEvents(event = e.key, metadata = e.data) } }", "tracker.track(E(\"x\", mapOf(\"email\" to \"e\")))"), "0.data", false, "email:string"}},
		{project.Android, propsCase{"merged with others", kt("class Tracker { fun track(e: String, p: Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = p + (\"src\" to \"app\")) } }", "tracker.track(\"x\", mapOf(\"email\" to \"e\"))"), "", true, ""}},
		{project.Android, propsCase{"none", kt("class Tracker { fun track(e: String) { AppStorys.trackEvents(event = e) } }", "tracker.track(\"x\")"), "", false, ""}},
		{project.IOS, propsCase{"a label", swift("class Tracker { func track(_ e: String, params: [String: Any]) { AppStorys.triggerEvent(e, metadata: params) } }", "tracker.track(\"x\", params: [\"email\": \"e\"])"), "params", false, "email:string"}},
		{project.IOS, propsCase{"no label", swift("class Tracker { func track(_ e: String, _ p: [String: Any]?) { AppStorys.triggerEvent(e, metadata: p ?? [:]) } }", "tracker.track(\"x\", [\"email\": \"e\"])"), "1", false, "email:string"}},
		{project.IOS, propsCase{"no label, after one", swift("class Tracker { func track(event: String, _ p: [String: Any]) { AppStorys.triggerEvent(event, metadata: p) } }", "tracker.track(event: \"x\", [\"email\": \"e\"])"), "1", false, "email:string"}},
		{project.IOS, propsCase{"merged with others", swift("class Tracker { func track(_ e: String, _ p: [String: Any]) { var q = p\nq[\"src\"] = \"app\"\nAppStorys.triggerEvent(e, metadata: q) } }", "tracker.track(\"x\", [\"email\": \"e\"])"), "", true, ""}},
		{project.IOS, propsCase{"none", swift("class Tracker { func track(_ e: String) { AppStorys.triggerEvent(e) } }", "tracker.track(\"x\")"), "", false, ""}},
	} {
		t.Run(string(tc.platform)+" "+tc.name, func(t *testing.T) {
			fix := eventsUnread(t, nativeApp(t, tc.platform, nativeCase{files: tc.files})).Manual
			nc := nativeCase{files: maps.Clone(tc.files)}
			if !checkPropsEntry(t, fix, tc.propsCase, func(c string) { nc.files["./.appstorys-cli.yaml"] = c }) {
				return
			}
			app := nativeApp(t, tc.platform, nc)
			sites := nativeEvents(t, tc.platform, app)
			if got := propsOutside(sites, "H.none"); got != tc.props {
				t.Errorf("properties = %q, want %q", got, tc.props)
			}
			if got := rnNames(sites); got != "x" {
				t.Errorf("events = %q", got)
			}
			if got := piiSites(t, app, tc.platform); strings.Contains(got, "email") != strings.Contains(tc.props, "email") {
				t.Errorf("warnings = %q", got)
			}
		})
	}
}

// propsShape is a helper that hands its event's properties on in some way. The
// entry printed for it has the props_arg want, or if that's "", says that it
// doesn't show them: never neither.
type propsShape struct {
	name     string
	platform project.Platform
	files    map[string]string
	want     string
}

func propsShapes() []propsShape {
	service := func(track string) string {
		return rnSDK + "export class Service {\n" + track + "\n}\nlet made;\nexport const getService = () => { if (!made) { made = new Service(); } return made; };\nexport const shared = new Service();\n"
	}
	provider := func(track string) string {
		return rnSDK + "const Ctx = createContext(null);\nexport const Provider = () => { const track = " + track + "; return <Ctx.Provider value={{ track }} />; };\nexport const useAnalytics = () => useContext(Ctx);"
	}
	const (
		sweep, status = "sweep: ", "status: "
		use           = "import { getService, shared } from './service';\n"
		flat          = "shared.track('a', { email: 'x' }); getService().track('b', { phone: 'y' });"
		data          = "shared.track('a', { data: { email: 'x' } }); getService().track('b', { data: { phone: 'y' } });"
		object        = "shared.track({ event: 'a', data: { email: 'x' } }); getService().track({ event: 'b', data: { phone: 'y' } });"
		deep          = "shared.track({ event: 'a', meta: { data: { email: 'x' } } }); getService().track({ event: 'b', meta: { data: { phone: 'y' } } });"
	)
	var out []propsShape
	rn := func(name, track, calls, want string) {
		out = append(out, propsShape{sweep + name, project.ReactNative, map[string]string{"src/service.ts": service(track), "src/a.ts": use + calls}, want})
	}
	rn("body destructuring, object", "track(o) { const { event, data } = o; AppStorys.trackEvent(event, undefined, data); }", object, "0.data")
	rn("body destructuring", "track(n, o) { const { data } = o; AppStorys.trackEvent(n, undefined, data); }", data, "1.data")
	rn("deep path", "track(o) { AppStorys.trackEvent(o.event, undefined, o.meta.data); }", deep, "0.meta.data")
	rn("deep parameter", "track({ event, meta: { data } }) { AppStorys.trackEvent(event, undefined, data); }", deep, "0.meta.data")
	rn("subscript", "track(n, o) { AppStorys.trackEvent(n, undefined, o['data']); }", data, "1.data")
	rn("optional chain", "track(n, o) { AppStorys.trackEvent(n, undefined, o?.data); }", data, "1.data")
	rn("one key left out", "track(n, p) { const { email, ...safe } = p; AppStorys.trackEvent(n, undefined, safe); }", flat, "")
	rn("a key filled in", "track(n, p) { p.email = 'q'; AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("a key put over it", "track(n, p) { if (p.app) { ready(); } AppStorys.trackEvent(n, undefined, { ...p, app: {} }); }", flat, "")
	rn("one or the other", "track(n, p, q) { AppStorys.trackEvent(n, undefined, p ?? q); }", flat, "")
	rn("a default", "track(n, p = { email: 1 }) { AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("rest parameter", "track(...args) { AppStorys.trackEvent(args[0], undefined, args[1]); }", flat, "")
	rn("rest passed on", "track(n, ...rest) { AppStorys.trackEvent(n, ...rest); }", "shared.track('a', undefined, { email: 'x' }); getService().track('b', undefined, { phone: 'y' });", "")
	rn("two events", "track(n, p, q) { AppStorys.trackEvent(n, undefined, p); AppStorys.trackEvent(n, undefined, q); }", flat, "")
	rn("one of two events", "track(n, o) { if (o.simple) { AppStorys.trackEvent(n); } else { const { data } = o; AppStorys.trackEvent(n, undefined, data); } }", data, "1.data")
	// A parameter that is assigned isn't what the caller passed, except where the
	// assignment only stands in for a missing one.
	rn("assigned", "track(n, p) { p = { ...p, email: this.user.email }; AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("assigned in one case", "track(n, p) { if (this.user) p = { ...p, email: this.user.email }; AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("assigned, taken from an object", "track({ event, data }) { data = { ...data, email: this.user.email }; AppStorys.trackEvent(event, undefined, data); }", object, "")
	rn("assigned by a function", "track(n, p) { p = strip(p); AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("assigned in a pattern", "track(n, p) { ({ p } = this.wrap(p)); AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("emptied", "track(n, p) { if (this.off) p = {}; AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("a missing one with something", "track(n, p) { if (!p) p = { email: this.email }; AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("else emptied", "track(n, p) { if (!p) { ready(); } else { p = {}; } AppStorys.trackEvent(n, undefined, p); }", flat, "")
	rn("a missing one", "track(n, p) { if (!p) p = {}; AppStorys.trackEvent(n, undefined, p); }", flat, "1")
	rn("a missing one, in a block", "track(n, p) { if (p == null) { p = {}; } AppStorys.trackEvent(n, undefined, p); }", flat, "1")
	rn("a missing one, by or", "track(n, p) { p = p || {}; AppStorys.trackEvent(n, undefined, p); }", flat, "1")
	rn("a missing one, by ??=", "track(n, p) { p ??= {}; AppStorys.trackEvent(n, undefined, p); }", flat, "1")
	rn("copied through JSON", "track(n, p) { AppStorys.trackEvent(n, undefined, JSON.parse(JSON.stringify(p))); }", flat, "")
	send := rnSDK + "export const send = (o) => { AppStorys.trackEvent(o.event, undefined, o.data); };"
	through := func(name, track, calls, want string) {
		out = append(out, propsShape{sweep + name, project.ReactNative, map[string]string{
			"src/send.ts": send, "src/service.ts": "import { send } from './send';\n" + strings.TrimPrefix(service(track), rnSDK), "src/a.ts": use + calls,
		}, want})
	}
	through("passed on whole", "track(o) { send(o); }", object, "0.data")
	through("passed on in an object", "track(event, data) { send({ event, data }); }", flat, "1")
	hook := func(name, track, call, want string) {
		out = append(out, propsShape{status + name, project.ReactNative, map[string]string{
			"src/h.tsx": provider(track), "src/a.tsx": "import { useAnalytics } from './h';\nfunction C() { const ax = useAnalytics(); " + call + " }",
		}, want})
	}
	hook("body destructuring", "(e, o) => { const { data } = o; AppStorys.trackEvent(e, undefined, data); }", "ax.track('x', { data: { email: 'e' } });", "1.data")
	hook("deep path", "(e, o) => AppStorys.trackEvent(e, undefined, o.meta.data)", "ax.track('x', { meta: { data: { email: 'e' } } });", "1.meta.data")
	hook("deep parameter", "(e, { meta: { data } }) => AppStorys.trackEvent(e, undefined, data)", "ax.track('x', { meta: { data: { email: 'e' } } });", "1.meta.data")
	hook("a key left out", "(e, p) => { const { email, ...safe } = p; AppStorys.trackEvent(e, undefined, safe); }", "ax.track('x', { email: 'e' });", "")

	const passed = "ax.track('x', { email: 'e' });"
	hook("assigned", "(e, p) => { p = { ...p, phone: user.phone }; AppStorys.trackEvent(e, undefined, p); }", passed, "")
	hook("a missing one", "(e, p) => { if (!p) p = {}; AppStorys.trackEvent(e, undefined, p); }", passed, "1")
	hook("with and without", "(e, p) => { if (p) { AppStorys.trackEvent(e, undefined, p); } else { AppStorys.trackEvent(e); } }", passed, "1")
	hook("without, early", "(e, p) => { if (!p) { AppStorys.trackEvent(e); return; } AppStorys.trackEvent(e, undefined, p); }", passed, "1")
	hook("two that differ", "(e, p) => { if (user.vip) { AppStorys.trackEvent(e, undefined, p); } else { AppStorys.trackEvent(e, undefined, { ...p, phone: 1 }); } }", passed, "")
	hook("two names", "(e, p, f) => { AppStorys.trackEvent(e, undefined, p); AppStorys.trackEvent(f, undefined, p); }", "ax.track('x', { email: 'e' }, 'y');", "")

	kt := func(name, helper, call, want string) {
		out = append(out, propsShape{status + name, project.Android, map[string]string{"H.kt": ktSDK + helper, "A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\n" + call + " }"}, want})
	}
	const classE = "class E(val key: String, val data: Map<String, Any>)\n"
	kt("a map's key", "class Tracker { fun track(e: String, o: Map<String, Map<String, Any>>) { AppStorys.trackEvents(event = e, metadata = o[\"data\"]) } }", "tracker.track(\"x\", mapOf(\"data\" to mapOf(\"email\" to 1)))", "")
	kt("a local", classE+"class Tracker { fun track(o: E) { val d = o.data\nAppStorys.trackEvents(event = o.key, metadata = d) } }", "tracker.track(E(\"x\", mapOf(\"email\" to 1)))", "0.data")
	kt("passed on whole", classE+"fun send(o: E) { AppStorys.trackEvents(event = o.key, metadata = o.data) }\nclass Tracker { fun track(o: E) { send(o) } }", "tracker.track(E(\"x\", mapOf(\"email\" to 1)))", "0.data")
	kt("one or the other", "class Tracker { fun track(e: String, p: Map<String, Any>? = null, q: Map<String, Any>? = null) { AppStorys.trackEvents(event = e, metadata = p ?: q) } }", "tracker.track(\"x\", mapOf(\"email\" to 1))", "")
	kt("a lambda's", "class Tracker { fun track(e: String, b: () -> Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = b()) } }", "tracker.track(\"x\") { mapOf(\"email\" to 1) }", "")

	kt("an object that makes a map", "data class U(val email: String)\nclass Tracker { fun track(e: String, u: U) { AppStorys.trackEvents(event = e, metadata = u.toMap()) } }", "tracker.track(\"x\", U(\"q\"))", "")
	kt("one key taken out", "class Tracker { fun track(e: String, p: Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = p - \"email\") } }", "tracker.track(\"x\", mapOf(\"email\" to 1))", "")
	kt("filtered", "class Tracker { fun track(e: String, p: Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = p.filterKeys { it != \"email\" }) } }", "tracker.track(\"x\", mapOf(\"email\" to 1))", "")
	kt("a default", "class Tracker { fun track(e: String, p: Map<String, Any> = mapOf(\"email\" to 1)) { AppStorys.trackEvents(event = e, metadata = p) } }", "tracker.track(\"x\")", "")
	kt("read again", "class Tracker { fun track(e: String, p: Map<String, Any>) { val p = clean(p)\nAppStorys.trackEvents(event = e, metadata = p) } }", "tracker.track(\"x\", mapOf(\"email\" to 1))", "")
	kt("filled in", "class Tracker { fun track(e: String, p: MutableMap<String, Any>) { p[\"email\"] = read()\nAppStorys.trackEvents(event = e, metadata = p) } }", "tracker.track(\"x\", mutableMapOf(\"n\" to 1))", "")
	const mapped = "tracker.track(\"x\", mapOf(\"email\" to 1))"
	kt("with and without", "class Tracker { fun track(e: String, p: Map<String, Any>?) { if (p == null) { AppStorys.trackEvents(event = e) } else { AppStorys.trackEvents(event = e, metadata = p) } } }", mapped, "1")
	kt("two that differ", "class Tracker(val u: User) { fun track(e: String, p: Map<String, Any>) { if (u.vip) { AppStorys.trackEvents(event = e, metadata = p) } else { AppStorys.trackEvents(event = e, metadata = p + mapOf(\"phone\" to u.phone)) } } }", mapped, "")
	kt("a copy assigned", "class Tracker { fun track(e: String, p: Map<String, Any>) { var m = p\nm = strip(m)\nAppStorys.trackEvents(event = e, metadata = m) } }", mapped, "")
	kt("a copy added to", "class Tracker { fun track(e: String, p: Map<String, Any>) { var m = p\nm += mapOf(\"phone\" to 1)\nAppStorys.trackEvents(event = e, metadata = m) } }", mapped, "")
	kt("filled in by its other name", "class Tracker { fun track(e: String, p: MutableMap<String, Any>) { val m = p\nm[\"phone\"] = 1\nAppStorys.trackEvents(event = e, metadata = p) } }", mapped, "")
	kt("filled in inside with", "class Tracker { fun track(e: String, p: MutableMap<String, Any>) { with(p) { put(\"phone\", 1) }\nAppStorys.trackEvents(event = e, metadata = p) } }", mapped, "")
	sw := func(name, helper, call, want string) {
		out = append(out, propsShape{status + name, project.IOS, map[string]string{"H.swift": swSDK + helper, "A.swift": "func f() { let tracker = Registry.find(\"t\")\n" + call + " }"}, want})
	}
	sw("a map's key", "class Tracker { func track(_ e: String, _ o: [String: [String: Any]]) { AppStorys.triggerEvent(e, metadata: o[\"data\"]) } }", "tracker.track(\"x\", [\"data\": [\"email\": 1]])", "")
	sw("a local", "struct E { let key: String\nlet data: [String: Any] }\nclass Tracker { func track(_ o: E) { let d = o.data\nAppStorys.triggerEvent(o.key, metadata: d) } }", "tracker.track(E(key: \"x\", data: [\"email\": 1]))", "0.data")
	sw("a trailing closure's", "class Tracker { func track(_ e: String, props: () -> [String: Any]) { AppStorys.triggerEvent(e, metadata: props()) } }", "tracker.track(\"x\") { [\"email\": 1] }", "")
	sw("unwrapped", "class Tracker { func track(_ e: String, _ p: [String: Any]?) { guard let p = p else { return }\nAppStorys.triggerEvent(e, metadata: p) } }", "tracker.track(\"x\", [\"email\": 1])", "1")
	sw("filled in", "class Tracker { func track(_ e: String, _ p: [String: Any]) { var q = p\nq[\"email\"] = 1\nAppStorys.triggerEvent(e, metadata: q) } }", "tracker.track(\"x\", [\"n\": 1])", "")
	const labelled = "tracker.track(\"x\", params: [\"email\": 1])"
	sw("without, early", "class Tracker { func track(_ e: String, params: [String: Any]?) { guard let params = params else { AppStorys.triggerEvent(e); return }\nAppStorys.triggerEvent(e, metadata: params) } }", labelled, "params")
	sw("two that differ", "class Tracker { func track(_ e: String, params: [String: Any]) { if vip { AppStorys.triggerEvent(e, metadata: params) } else { AppStorys.triggerEvent(e, metadata: params.merging([\"phone\": 1]) { $1 }) } } }", labelled, "")
	sw("a copy assigned", "class Tracker { func track(_ e: String, params: [String: Any]) { var q = params\nq = strip(q)\nAppStorys.triggerEvent(e, metadata: q) } }", labelled, "")
	sw("changed by a function", "class Tracker { func track(_ e: String, params: inout [String: Any]) { decorate(&params)\nAppStorys.triggerEvent(e, metadata: params) } }", "tracker.track(\"x\", params: &d)", "")
	sw("filtered", "class Tracker { func track(_ e: String, _ p: [String: Any]) { AppStorys.triggerEvent(e, metadata: p.filter { $0.key != \"email\" }) } }", "tracker.track(\"x\", [\"email\": 1])", "")
	return out
}

func TestWrappersEntryShowsPropertiesOrSaysNot(t *testing.T) {
	for _, tc := range propsShapes() {
		t.Run(string(tc.platform)+" "+tc.name, func(t *testing.T) {
			build := func(files map[string]string) *App {
				if tc.platform == project.ReactNative {
					return rnApp(t, files)
				}
				return nativeApp(t, tc.platform, nativeCase{files: files})
			}
			app := build(maps.Clone(tc.files))
			fix := ""
			if strings.HasPrefix(tc.name, "sweep") {
				for _, l := range sweepLeads(t, app) {
					if strings.Contains(l.Fix, "under wrappers: ") {
						fix = l.Fix
					}
				}
			} else {
				fix = eventsUnread(t, app).Manual
			}
			before := piiSites(t, app, tc.platform)
			files, name := maps.Clone(tc.files), ".appstorys-cli.yaml"
			if tc.platform != project.ReactNative {
				name = "./" + name
			}
			if !checkPropsEntry(t, fix, propsCase{want: tc.want, note: tc.want == ""}, func(c string) { files[name] = c }) || tc.want == "" {
				return
			}
			after := piiSites(t, build(files), tc.platform)
			for _, w := range strings.Split(before, "\n") {
				if _, what, _ := strings.Cut(w, " "); !strings.Contains(after, what) { // the place becomes the call's
					t.Errorf("warning lost: %s\nleft: %s", w, after)
				}
			}
			if !strings.Contains(after, "email") {
				t.Errorf("no warning about email: %s", after)
			}
		})
	}
}

// An entry has one name_arg, so the Fix for a helper that sends events named by
// different arguments says that it leaves one out: once the entry is there,
// nothing else does.
func TestWrappersEntrySaysItLeavesAnEventOut(t *testing.T) {
	rn := func(track, call string) map[string]string {
		return map[string]string{
			"src/h.tsx": rnSDK + "const Ctx = createContext(null);\nexport const Provider = () => { const track = " + track + "; return <Ctx.Provider value={{ track }} />; };\nexport const useAnalytics = () => useContext(Ctx);",
			"src/a.tsx": "import { useAnalytics } from './h';\nfunction C() { const ax = useAnalytics(); " + call + " }",
		}
	}
	kt := func(track, call string) map[string]string {
		return map[string]string{"H.kt": ktSDK + "class Tracker { " + track + " }", "A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\n" + call + " }"}
	}
	swift := func(track, call string) map[string]string {
		return map[string]string{"H.swift": swSDK + "class Tracker { " + track + " }", "A.swift": "func f() { let tracker = Registry.find(\"t\")\n" + call + " }"}
	}
	for _, tc := range []struct {
		name     string
		platform project.Platform
		files    map[string]string
		says     bool
		props    bool // and that it doesn't show the properties
	}{
		{"properties", project.ReactNative, rn("(e, g, p) => { AppStorys.trackEvent(e, undefined, p); AppStorys.trackEvent(g, undefined, p); }", "ax.track('x', 'y', { email: 'e' });"), true, true},
		{"none", project.ReactNative, rn("(e, g) => { AppStorys.trackEvent(e); AppStorys.trackEvent(g); }", "ax.track('x', 'y');"), true, false},
		{"one argument", project.ReactNative, rn("(e, p) => { AppStorys.trackEvent(e); AppStorys.trackEvent(e, undefined, p); }", "ax.track('x', { email: 'e' });"), false, false},
		{"properties", project.Android, kt("fun track(e: String, g: String, p: Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = p)\nAppStorys.trackEvents(event = g, metadata = p) }", "tracker.track(\"x\", \"y\", mapOf(\"email\" to 1))"), true, true},
		{"none", project.Android, kt("fun track(e: String, g: String) { AppStorys.trackEvents(event = e)\nAppStorys.trackEvents(event = g) }", "tracker.track(\"x\", \"y\")"), true, false},
		{"one argument", project.Android, kt("fun track(e: String, g: String) { AppStorys.trackEvents(event = e)\nAppStorys.trackEvents(event = e) }", "tracker.track(\"x\", \"y\")"), false, false},
		{"one argument, passed on whole", project.Android, map[string]string{
			"H.kt": ktSDK + "class E(val key: String)\nfun send(o: E) { AppStorys.trackEvents(event = o.key) }\nclass Tracker { fun track(o: E) { send(o)\nAppStorys.trackEvents(event = o.key) } }",
			"A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\ntracker.track(E(\"x\")) }",
		}, false, false},
		{"two properties of one", project.Android, map[string]string{
			"H.kt": ktSDK + "class E(val key: String, val other: String)\nclass Tracker { fun track(o: E) { AppStorys.trackEvents(event = o.key)\nAppStorys.trackEvents(event = o.other) } }",
			"A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\ntracker.track(E(\"x\", \"y\")) }",
		}, true, false},
		{"properties", project.IOS, swift("func track(_ e: String, also g: String, params: [String: Any]) { AppStorys.triggerEvent(e, metadata: params)\nAppStorys.triggerEvent(g, metadata: params) }", "tracker.track(\"x\", also: \"y\", params: [\"email\": 1])"), true, true},
		{"none", project.IOS, swift("func track(_ e: String, also g: String) { AppStorys.triggerEvent(e)\nAppStorys.triggerEvent(g) }", "tracker.track(\"x\", also: \"y\")"), true, false},
		{"one argument", project.IOS, swift("func track(_ e: String, also g: String) { AppStorys.triggerEvent(e)\nAppStorys.triggerEvent(e) }", "tracker.track(\"x\", also: \"y\")"), false, false},
	} {
		t.Run(string(tc.platform)+" "+tc.name, func(t *testing.T) {
			var app *App
			if tc.platform == project.ReactNative {
				app = rnApp(t, tc.files)
			} else {
				app = nativeApp(t, tc.platform, nativeCase{files: tc.files})
			}
			fix := eventsUnread(t, app).Manual
			_, notes, ok := strings.Cut(fix, "}]")
			if !ok || strings.Contains(notes, "under wrappers: ") {
				t.Fatalf("fix = %q, want one entry", fix)
			}
			want := ""
			if tc.says {
				want = "; the helper also sends an event named by another argument, which the entry doesn't list"
			}
			if tc.props {
				want += hiddenProps
			}
			if notes != want {
				t.Errorf("after the entry: %q, want %q", notes, want)
			}
		})
	}
}

// What an entry that developers may already have means doesn't change.
func TestIOSWrapperPositionsKeepTheirMeaning(t *testing.T) {
	app := nativeApp(t, project.IOS, nativeCase{
		files: map[string]string{
			"H.swift": swSDK + "class Tracker { func track(area: String, _ e: String, _ label: String, props: [String: Any]) { AppStorys.triggerEvent(e, metadata: props) } }",
			"A.swift": "func f() { let tracker = Registry.find(\"t\")\ntracker.track(area: \"home\", \"x\", \"btn\", props: [\"email\": 1]) }",
		},
		config: "  - {method: track, receivers: [tracker], concept: event, name_arg: 1, props_arg: 3}\n",
	})
	sites := nativeEvents(t, project.IOS, app)
	if got := rnNames(sites) + " " + propsOutside(sites, "H.none"); got != "x email:number" {
		t.Errorf("events = %q", got)
	}
}

// The position printed for a Swift parameter reads the calls there are, or the
// Fix says that it doesn't.
func TestIOSPrintedPositionReadsTheCalls(t *testing.T) {
	const helper = "class Tracker { func track(area: String = \"\", _ e: String, _ p: [String: Any] = [:]) { AppStorys.triggerEvent(e, metadata: p) } }"
	for _, tc := range []struct{ name, calls, entry, note, events string }{
		{"left out", "tracker.track(\"x\", [\"email\": 1])\ntracker.track(\"z\")", "name_arg: 0, props_arg: 1}]", "", "x, z"},
		{"given", "tracker.track(area: \"home\", \"x\", [\"email\": 1])", "name_arg: 1, props_arg: 2}]", "", "x"},
		{"both", "tracker.track(\"x\", [\"email\": 1])\ntracker.track(\"z\")\ntracker.track(area: \"home\", \"y\", [\"phone\": 1])", "name_arg: 0, props_arg: 1}]", "", "x, y, z"},
		{"both, by another name", "tracker.track(\"x\", [\"email\": 1])\ntracker.track(\"z\", [\"email\": 1])\ntracker.track(on: \"home\", \"y\", [\"phone\": 1])", "name_arg: 0}]", "; name_arg doesn't fit 1 of these 3 call(s), such as Sources/App/A.swift:4", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			helper := helper
			if strings.Contains(tc.calls, "on:") {
				helper = strings.Replace(helper, "area:", "on area:", 1)
			}
			files := map[string]string{"H.swift": swSDK + helper, "A.swift": "func f() { let tracker = Registry.find(\"t\")\n" + tc.calls + " }"}
			fix := eventsUnread(t, nativeApp(t, project.IOS, nativeCase{files: files})).Manual
			if !strings.Contains(fix, tc.entry) || !strings.Contains(fix, tc.note) || tc.note == "" && strings.Contains(fix, "doesn't fit") {
				t.Fatalf("fix = %s", fix)
			}
			if tc.events == "" {
				if !strings.HasSuffix(fix, hiddenProps) {
					t.Errorf("fix = %s", fix)
				}
				return
			}
			_, entry, _ := strings.Cut(fix, "under wrappers: [")
			entry, _, _ = strings.Cut(entry, "]; ")
			sites := nativeEvents(t, project.IOS, nativeApp(t, project.IOS, nativeCase{files: files, config: "  - " + strings.TrimSuffix(entry, "]") + "\n"}))
			if got := rnNames(sites); got != tc.events {
				t.Errorf("events = %q, want %q", got, tc.events)
			}
		})
	}
}

// With a path in props_arg, a call lists what is there. One whose argument
// doesn't have it lists the argument's own properties, which may be what is sent.
func TestWrapperPropsPath(t *testing.T) {
	rn := func(args string) map[string]string {
		return map[string]string{
			"src/h.ts": rnSDK + "export function track(n, o) { AppStorys.trackEvent(n, undefined, o.data ?? o); }",
			"src/a.ts": "import { track } from './h';\nexport const go = (more) => { track('x', " + args + "); };",
		}
	}
	kt := func(arg string) map[string]string {
		return map[string]string{
			"H.kt": ktSDK + "class E(val key: String, val data: Map<String, Any>)\nclass Tracker { fun track(e: String, o: Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = o[\"data\"] ?: o) } }",
			"A.kt": ktHead + "fun f(more: Map<String, Any>) { val tracker = Registry.find(\"t\")\ntracker.track(\"x\", " + arg + ") }",
		}
	}
	swift := func(arg string) map[string]string {
		return map[string]string{
			"H.swift": swSDK + "struct E { let key: String\nlet data: [String: Any] }\nclass Tracker { func track(_ e: String, _ o: [String: Any]) { AppStorys.triggerEvent(e, metadata: o[\"data\"] ?? o) } }",
			"A.swift": "func f(more: [String: Any]) { let tracker = Registry.find(\"t\")\ntracker.track(\"x\", " + arg + ") }",
		}
	}
	for _, tc := range []struct {
		name     string
		platform project.Platform
		files    map[string]string
		path     string
		want     string
		unread   bool
	}{
		{"there", project.ReactNative, rn("{ data: { email: 'e' }, other: 1 }"), "data", "email:string", false},
		{"not there", project.ReactNative, rn("{ email: 'e' }"), "data", "email:string", false},
		{"null", project.ReactNative, rn("{ data: null, email: 'e' }"), "data", "data:dynamic, email:string", false},
		{"undefined", project.ReactNative, rn("{ data: undefined, email: 'e' }"), "data", "data:dynamic, email:string", false},
		{"empty", project.ReactNative, rn("{ data: {}, other: 1 }"), "data", "", false},
		{"unknown", project.ReactNative, rn("{ data: more, other: 1 }"), "data", "", true},
		{"may be in more", project.ReactNative, rn("{ email: 'e', ...more }"), "data", "email:string", true},
		{"deep, there", project.ReactNative, rn("{ meta: { data: { email: 'e' } } }"), "meta.data", "email:string", false},
		{"deep, not there", project.ReactNative, rn("{ email: 'e' }"), "meta.data", "email:string", false},
		{"one of two", project.ReactNative, rn("more ? { data: { email: 'e' } } : { phone: 'p' }"), "data", "email:string, phone:string", false},
		{"map, there", project.Android, kt("mapOf(\"data\" to mapOf(\"email\" to \"e\"), \"other\" to 1)"), "data", "email:string", false},
		{"map, not there", project.Android, kt("mapOf(\"email\" to \"e\")"), "data", "email:string", false},
		{"map, null", project.Android, kt("mapOf(\"data\" to null, \"email\" to \"e\")"), "data", "data:dynamic, email:string", false},
		{"map, unknown", project.Android, kt("mapOf(\"data\" to more, \"other\" to 1)"), "data", "", true},
		{"map, may be in more", project.Android, kt("mapOf(\"email\" to \"e\") + more"), "data", "email:string", true},
		{"map, deep", project.Android, kt("mapOf(\"meta\" to mapOf(\"data\" to mapOf(\"email\" to \"e\")))"), "meta.data", "email:string", false},
		{"object, there", project.Android, kt("E(\"k\", mapOf(\"email\" to \"e\"))"), "data", "email:string", false},
		{"map, there", project.IOS, swift("[\"data\": [\"email\": \"e\"], \"other\": 1]"), "data", "email:string", false},
		{"map, not there", project.IOS, swift("[\"email\": \"e\"]"), "data", "email:string", false},
		{"map, unknown", project.IOS, swift("[\"data\": more, \"other\": 1]"), "data", "", true},
		{"map, deep, not there", project.IOS, swift("[\"email\": \"e\"]"), "meta.data", "email:string", false},
		{"object, there", project.IOS, swift("E(key: \"k\", data: [\"email\": \"e\"])"), "data", "email:string", false},
	} {
		t.Run(string(tc.platform)+" "+tc.name, func(t *testing.T) {
			var sites []extract.CallSite
			if tc.platform == project.ReactNative {
				tc.files[".appstorys-cli.yaml"] = "version: 1\nwrappers: [{name: track, concept: event, name_arg: 0, props_arg: 1." + tc.path + "}]\n"
				sites = rnEvents(t, rnApp(t, tc.files))
			} else {
				sites = nativeEvents(t, tc.platform, nativeApp(t, tc.platform, nativeCase{files: tc.files, config: "  - {method: track, receivers: [tracker], concept: event, name_arg: 0, props_arg: 1." + tc.path + "}\n"}))
			}
			if len(sites) != 1 || sites[0].Name != "x" || eventProps(sites) != tc.want || (sites[0].PropsExpr != "") != tc.unread {
				t.Errorf("events = %+v, want x with %q, unread %v", sites, tc.want, tc.unread)
			}
		})
	}
}
