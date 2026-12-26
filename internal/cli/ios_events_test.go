package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/project"
)

const swSDK = "import AppStorys_iOS\n"

func TestIOSSDKByImport(t *testing.T) {
	runNative(t, project.IOS, []nativeCase{
		{name: "static", want: "x", src: `func f() { AppStorys.triggerEvent("x") }`},
		{name: "async", want: "x", src: `func f() async { await AppStorys.triggerEventAsync("x") }`},
		{name: "shared", want: "x", src: `func f() { AppStorys.shared.triggerEvent("x", metadata: ["k": 1]) }`},
		{name: "trackEvents", want: "x", src: `func f() async { try? await AppStorys.shared.trackEvents(eventType: "x", campaignId: "c", metadata: nil) }`},
		{name: "module name", want: "x", src: `func f() { AppStorys_iOS.AppStorys.triggerEvent("x") }`},
		{name: "typealias", want: "x", src: "typealias Tracker = AppStorys\nfunc f() { Tracker.triggerEvent(\"x\") }"},
		{name: "constant", want: "x", src: "let sdk = AppStorys.shared\nfunc f() { sdk.triggerEvent(\"x\") }"},
		{name: "property", want: "x", src: "class V { private let sdk: AppStorys\ninit(sdk: AppStorys = .shared) { self.sdk = sdk }\nfunc f() { sdk.triggerEvent(\"x\") } }"},
		{name: "local", want: "x", src: "func f() { let sdk = AppStorys.shared\nsdk.triggerEvent(\"x\") }"},
		{name: "optional chain", want: "x", src: "class V { var sdk: AppStorys?\nfunc f() { sdk?.triggerEvent(\"x\") } }"},
		{name: "method reference", want: "x", src: "let track: (String) -> Void = { AppStorys.triggerEvent($0) }\nfunc f() { track(\"x\") }"},
		{name: "another class of that name", want: "", files: map[string]string{"A.swift": "enum AppStorys { static func triggerEvent(_ e: String) {} }\nfunc f() { AppStorys.triggerEvent(\"x\") }"}},
		{name: "another object's triggerEvent", want: "", src: "func f(b: Bus) { b.triggerEvent(\"x\") }"},
		{name: "in a type without a scene", want: "x", src: "#if DEBUG\n#else\nfunc f() { AppStorys.triggerEvent(\"x\") }\n#endif"},
	}, rnNames)
}

func TestIOSEventHelpers(t *testing.T) {
	h := func(helper, use string) map[string]string {
		return map[string]string{"H.swift": swSDK + helper, "A.swift": use}
	}
	proto := "protocol Analytics { func log(_ event: String, _ props: [String: Any]) }\nfinal class AppStorysAnalytics: Analytics { func log(_ event: String, _ props: [String: Any]) { AppStorys.triggerEvent(event, metadata: props) } }\n"
	runNative(t, project.IOS, []nativeCase{
		{name: "function", want: "x, y", files: h("func log(_ e: String) { AppStorys.triggerEvent(e) }", "func f() { log(\"x\"); log(\"y\") }")},
		{name: "labelled", want: "x", files: h("func log(event name: String, times: Int = 1) { AppStorys.triggerEvent(name) }", "func f() { log(event: \"x\") }")},
		{name: "static method", want: "x", files: h("enum Analytics { static func log(_ e: String) { AppStorys.triggerEvent(e) } }", "func f() { Analytics.log(\"x\") }")},
		{name: "singleton", want: "x", files: h("final class Analytics { static let shared = Analytics()\nprivate init() {}\nfunc log(_ e: String) { AppStorys.triggerEvent(e) } }", "func f() { Analytics.shared.log(\"x\") }")},
		{name: "singleton in a constant", want: "x", files: h("final class Analytics { static let shared = Analytics()\nfunc log(_ e: String) { AppStorys.triggerEvent(e) } }", "class V { let a = Analytics.shared\nfunc f() { a.log(\"x\") } }")},
		{name: "protocol", want: "x", files: h(proto, "class V { let analytics: Analytics\ninit(analytics: Analytics) { self.analytics = analytics }\nfunc f() { analytics.log(\"x\", [:]) } }")},
		{name: "any protocol, optional", want: "x", files: h(proto, "class V { weak var analytics: (any Analytics)?\nfunc f() { analytics?.log(\"x\", [:]) } }")},
		{name: "generic over a protocol", want: "x", files: h(proto, "class V<A: Analytics> { let a: A\ninit(a: A) { self.a = a }\nfunc f() { a.log(\"x\", [:]) } }")},
		{name: "protocol extension with a default", want: "x", files: h(proto+"extension Analytics { func log(_ event: String) { log(event, [:]) } }", "class V { let analytics: Analytics\ninit(a: Analytics) { analytics = a }\nfunc f() { analytics.log(\"x\") } }")},
		{name: "injected with a key path", want: "x", files: h(proto+"extension Container { var analytics: Factory<Analytics> { self { AppStorysAnalytics() } } }", "class V { @Injected(\\.analytics) private var analytics\nfunc f() { analytics.log(\"x\", [:]) } }")},
		{name: "injected with a type", want: "x", files: h(proto, "class V { @Injected private var analytics: Analytics\nfunc f() { analytics.log(\"x\", [:]) } }")},
		{name: "swift-dependencies client", want: "x", files: h("struct AnalyticsClient { var log: (String) -> Void }\nextension AnalyticsClient: DependencyKey { static let liveValue = AnalyticsClient(log: { AppStorys.triggerEvent($0) }) }\nextension DependencyValues { var analytics: AnalyticsClient { get { self[AnalyticsClient.self] } set { self[AnalyticsClient.self] = newValue } } }", "class V { @Dependency(\\.analytics) var analytics\nfunc f() { analytics.log(\"x\") } }")},
		{name: "environment value", want: "x", files: h(proto+"struct AKey: EnvironmentKey { static let defaultValue: Analytics = AppStorysAnalytics() }\nextension EnvironmentValues { var analytics: Analytics { get { self[AKey.self] } set { self[AKey.self] = newValue } } }", "struct V: View { @Environment(\\.analytics) private var analytics\nvar body: some View { Button(\"b\") { analytics.log(\"x\", [:]) } } }")},
		{name: "environment object", want: "x", files: h("final class Tracker: ObservableObject { func log(_ e: String) { AppStorys.triggerEvent(e) } }", "struct V: View { @EnvironmentObject var tracker: Tracker\nvar body: some View { Text(\"a\").onAppear { tracker.log(\"x\") } } }")},
		{name: "observable environment", want: "x", files: h("@Observable final class Tracker { func log(_ e: String) { AppStorys.triggerEvent(e) } }", "struct V: View { @Environment(Tracker.self) var tracker\nvar body: some View { Text(\"a\").onAppear { tracker.log(\"x\") } } }")},
		{name: "through a subject", want: "x", files: h("class T { private let events = PassthroughSubject<String, Never>()\ninit() { events.receive(on: queue).sink { e in AppStorys.triggerEvent(e) }.store(in: &bag) }\nfunc track(_ e: String) { events.send(e) } }", "class F { let t: T\nfunc f() { t.track(\"x\") } }")},
		{name: "extension of a type", want: "x", files: h("extension UIViewController { func log(_ e: String) { AppStorys.triggerEvent(e) } }", "class V: UIViewController { override func viewDidLoad() { log(\"x\") } }")},
		{name: "extension of String", want: "x", files: h("extension String { func send() { AppStorys.triggerEvent(self) } }", "func f() { \"x\".send() }")},
		{name: "view modifier", want: "x", files: h("extension View { func trackTap(_ e: String) -> some View { onTapGesture { AppStorys.triggerEvent(e) } } }", "struct V: View { var body: some View { Text(\"a\").padding().trackTap(\"x\") } }")},
		{name: "ViewModifier struct", want: "x", files: h("struct Track: ViewModifier { let event: String\nfunc body(content: Content) -> some View { content.onAppear { AppStorys.triggerEvent(event) } } }\nextension View { func track(_ e: String) -> some View { modifier(Track(event: e)) } }", "struct V: View { var body: some View { Text(\"a\").track(\"x\") } }")},
		{name: "component taking a name", want: "x, y", files: h("struct TrackedButton: View { let title: String; let event: String; var props: [String: Any] = [:]\nvar body: some View { Button(title) { AppStorys.triggerEvent(event, metadata: props) } } }", "struct V: View { var body: some View { VStack { TrackedButton(title: \"a\", event: \"x\"); TrackedButton(title: \"b\", event: \"y\", props: [\"k\": 1]) } } }")},
		{name: "component in previews", want: "x", files: h("struct B: View { let event: String\nvar body: some View { Button(\"a\") { AppStorys.triggerEvent(event) } } }", "struct V: View { var body: some View { B(event: \"x\") } }\n#Preview { B(event: \"p\") }\nstruct B_Previews: PreviewProvider { static var previews: some View { B(event: \"q\") } }")},
		{name: "component with a closure", want: "x", files: h("struct Row: View { let onTap: (String) -> Void\nvar body: some View { Button(\"a\") { onTap(\"x\") } } }", "import AppStorys_iOS\nstruct V: View { var body: some View { Row { AppStorys.triggerEvent($0) } } }")},
		{name: "superclass", want: "x", files: h("class Base { func log(_ e: String) { AppStorys.triggerEvent(e) } }", "class V: Base { func f() { log(\"x\") }\n}")},
		{name: "abstract screen name", want: "cart, home", files: h("class Base: UIViewController { var screen: String { fatalError() }\noverride func viewDidAppear(_ a: Bool) { AppStorys.triggerEvent(screen) } }", "class Home: Base { override var screen: String { \"home\" } }\nclass Cart: Base { override var screen: String { \"cart\" } }")},
		{name: "protocol with a name", want: "cart, home", files: h("protocol Screen { var name: String { get } }\nextension Screen { func seen() { AppStorys.triggerEvent(name) } }", "struct Home: Screen { let name = \"home\"\nfunc f() { seen() } }\nstruct Cart: Screen { var name: String { \"cart\" }\nfunc f() { seen() } }")},
		{name: "protocol method with defaults in an extension", want: "x", src: "enum Ev: String { case x }\nprotocol P { func track(_ e: Ev, properties: [String: Any]?) }\nextension P { func track(_ e: Ev, properties: [String: Any]? = nil) { AppStorys.triggerEvent(e.rawValue, metadata: properties) } }\nclass VC: UIViewController { func f() { track(.x) } }\nextension VC: Other, P {}"},
		{name: "in an annotated local function", want: "x", src: "class C { func f(r: R) { r.go { switch $0 {\ncase .ok:\nif a { dismiss() }\n@MainActor func dismiss() { v.go(completion: { [weak self] in\nAppStorys.triggerEvent(\"x\")\nself?.h() }) }\ncase .no: break } } } }"},
		{name: "several hops", want: "x", files: h("func a(_ e: String) { AppStorys.triggerEvent(e) }\nfunc b(_ e: String) { a(e) }\nclass C { func c(name: String) { b(name) } }", "func f() { C().c(name: \"x\") }")},
		{name: "enum with a send method", want: "app_open, buy", files: h("enum Event: String { case open = \"app_open\", buy\nfunc send() { AppStorys.triggerEvent(rawValue) } }", "func f() { Event.open.send(); let e: Event = .buy; e.send() }")},
		{name: "event struct", want: "x", files: h("struct Event { let name: String; var props: [String: Any] = [:] }\nfunc log(_ e: Event) { AppStorys.triggerEvent(e.name, metadata: e.props) }", "func f() { log(Event(name: \"x\")); }")},
		{name: "event struct with static values", want: "x, y", files: h("struct Event { let name: String\nstatic let open = Event(name: \"x\")\nstatic func buy(_ id: Int) -> Event { .init(name: \"y\") } }\nfunc log(_ e: Event) { AppStorys.triggerEvent(e.name) }", "func f() { log(.open); log(.buy(1)) }")},
		{name: "event protocol", want: "x, y", files: h("protocol Event { var name: String { get }\nvar props: [String: Any] { get } }\nextension Event { var props: [String: Any] { [:] } }\nfunc log(_ e: Event) { AppStorys.triggerEvent(e.name, metadata: e.props) }", "struct Open: Event { let name = \"x\" }\nstruct Buy: Event { let id: Int; var name: String { \"y\" }\nvar props: [String: Any] { [\"id\": id] } }\nfunc f() { log(Open()); log(Buy(id: 1)) }")},
		{name: "enum with associated values", want: "open, tab", files: h("enum Event { case open, tab(String)\nvar name: String { switch self { case .open: return \"open\"\ncase .tab: return \"tab\" } }\nvar props: [String: Any] { switch self { case .open: [:]\ncase .tab(let t): [\"t\": t] } } }\nfinal class Tracker { static let shared = Tracker()\nfunc log(_ e: Event) { AppStorys.triggerEvent(e.name, metadata: e.props) } }", "func f() { Tracker.shared.log(.tab(\"a\")); Tracker.shared.log(.open) }")},
		{name: "list of providers", want: "x", files: h("protocol Provider { func log(_ e: String) }\nstruct AS: Provider { func log(_ e: String) { AppStorys.triggerEvent(e) } }\nstruct FB: Provider { func log(_ e: String) { Firebase.log(e) } }\nfinal class Analytics { let ps: [Provider] = [AS(), FB()]\nfunc log(_ e: String) { ps.forEach { $0.log(e) } } }", "func f(a: Analytics) { a.log(\"x\") }")},
		{name: "loop over providers", want: "x", files: h("protocol Provider { func log(_ e: String) }\nstruct AS: Provider { func log(_ e: String) { AppStorys.triggerEvent(e) } }\nfinal class Analytics { private var ps: [Provider] = []\nfunc log(_ e: String) { for p in ps { p.log(e) } } }", "class V { let a: Analytics\ninit(a: Analytics) { self.a = a }\nfunc f() { a.log(\"x\") } }")},
		{name: "in a Task", want: "x", files: h("actor Tracker { static let shared = Tracker()\nfunc log(_ e: String) async { await AppStorys.triggerEventAsync(e) } }", "func f() { Task { [weak self] in await Tracker.shared.log(\"x\") } }")},
		{name: "main queue", want: "x", files: h("func log(_ e: String) { DispatchQueue.main.async { AppStorys.triggerEvent(e) } }", "func f() { log(\"x\") }")},
		{name: "nested function", want: "x", files: h("func a() {}", "import AppStorys_iOS\nfunc f() { func log(_ e: String) { AppStorys.triggerEvent(e) }\nlog(\"x\") }")},
		{name: "closure variable", want: "x", files: h("func a() {}", "import AppStorys_iOS\nclass V { var onEvent: ((String) -> Void)?\ninit() { onEvent = { e in AppStorys.triggerEvent(e) } }\nfunc f() { onEvent?(\"x\") } }")},
		{name: "delegate", want: "x", files: h("protocol D: AnyObject { func tapped(_ e: String) }\nclass V: D { func tapped(_ e: String) { AppStorys.triggerEvent(e) } }", "class Cell { weak var delegate: D?\nfunc tap() { delegate?.tapped(\"x\") } }")},
		{name: "overload by label", want: "x, y", files: h("class T { func log(_ e: String) { log(name: e) }\nfunc log(name: String) { AppStorys.triggerEvent(name) } }", "func f(t: T) { t.log(\"x\"); t.log(name: \"y\") }")},
		{name: "computed setter", want: "x", files: h("func log(_ e: String) { AppStorys.triggerEvent(e) }", "class V { var on = false { didSet { log(\"x\") } } }")},
		{name: "default argument", want: "x, y", files: h("func log(_ e: String = \"x\") { AppStorys.triggerEvent(e) }", "func f() { log(); log(\"y\") }")},
		{name: "test isn't an event", want: "x", files: map[string]string{"Sources/App/H.swift": swSDK + "func log(_ e: String) { AppStorys.triggerEvent(e) }\nfunc f() { log(\"x\") }", "Tests/AppTests/A.swift": "func testIt() { log(\"no\") }"}},
		{name: "listed in the config", want: "x", files: h("enum L { static func go(_ e: String) { AppStorys.triggerEvent(e) } }", "func f() { L.go(\"x\") }"), config: "  - {name: L.go, name_arg: 0}\n"},
		{name: "declared, on an instance", want: "x", files: h("class T {}", "class V { let tracker = Reg.find()\nfunc f() { tracker.track(\"x\") } }"), config: "  - {method: track, receivers: [tracker], name_arg: 0}\n"},
		{name: "declared, name in a property", want: "x", files: h("struct Ev { let name: String }", "class V { let tracker = Reg.find()\nfunc f() { tracker.track(event: Ev(name: \"x\")) } }"), config: "  - {method: track, receivers: [tracker], name_arg: event.name}\n"},
		{name: "declared, a case's raw value", want: "a_b", files: h("enum Ev: String { case open = \"a_b\" }", "class V { let tracker = Reg.find()\nfunc f() { tracker.track(Ev.open.rawValue) } }"), config: "  - {method: track, receivers: [tracker], name_arg: 0}\n"},
	}, rnNames)
}

func TestIOSEventSites(t *testing.T) {
	runNative(t, project.IOS, []nativeCase{
		{name: "helper", want: "x A.swift:3", files: map[string]string{"H.swift": swSDK + "func log(_ e: String) { AppStorys.triggerEvent(e) }", "A.swift": "\nfunc f() {\n  log(\"x\")\n}"}},
		{name: "method with the class's prefix", want: "home_x A.swift:4", files: map[string]string{"H.swift": swSDK + "class Tracker { private let prefix: String\ninit(prefix: String) { self.prefix = prefix }\nfunc log(_ e: String) { AppStorys.triggerEvent(\"\\(prefix)_\\(e)\") } }", "A.swift": "\nclass VM { let tracker = Tracker(prefix: \"home\")\nfunc f() {\n  tracker.log(\"x\") } }"}},
		{name: "overload for a library's events", want: "a_x A.swift:3, m H.swift:7, n H.swift:7", files: map[string]string{"H.swift": swSDK + "enum Ev: String { case x = \"a_x\" }\nenum T {\nstatic func track(_ e: Ev, properties: [String: String] = [:]) { AppStorys.triggerEvent(e.rawValue) }\nstatic func track(_ e: LibEvent) {\nlet n = name(e)\nAppStorys.triggerEvent(n) }\nstatic func name(_ e: LibEvent) -> String { switch e { case .m: \"m\"\ndefault: \"n\" } } }", "A.swift": "\nfunc f() {\n  T.track(.x)\n}"}},
		{name: "event object", want: "x A.swift:2", files: map[string]string{"H.swift": swSDK + "struct Event { let name: String\nfunc send() { AppStorys.triggerEvent(name) } }", "A.swift": "func f() {\n  let e = Event(name: \"x\")\n  e.send()\n}"}},
	}, eventLines)
	sites := nativeEvents(t, project.IOS, nativeApp(t, project.IOS, nativeCase{files: map[string]string{
		"H.swift": swSDK + "enum Analytics { static func log(_ e: String, _ p: [String: Any]) { AppStorys.triggerEvent(e, metadata: p) } }",
		"A.swift": "class Cart { func buy() { Analytics.log(\"Bought\", [\"sku\": sku, \"qty\": 1]) } }"}}))
	if len(sites) != 1 || sites[0].Enclosing != "Cart.buy" || sites[0].ResolvedFrom != "Analytics.log" || eventProps(sites) != "qty:number, sku:dynamic" {
		t.Errorf("got %+v", sites)
	}
}

func TestIOSEventNameForms(t *testing.T) {
	send := func(expr string) string {
		return "\nfunc f(on: Bool, id: String, n: Int) { AppStorys.triggerEvent(" + expr + ") }"
	}
	runNative(t, project.IOS, []nativeCase{
		{name: "declared, a case in a property", want: "a_x", src: "enum E: String { case open = \"a_x\" }\nstruct Ev { let event: E }\nfunc f() { T.rec(analytic: Ev(event: .open)) }", config: "  - {name: T.rec, name_arg: analytic.event}\n"},
		{name: "declared twice for its two forms", want: "a, b", src: "struct Ev { let name: String }\nfunc f() { T.rec(\"a\"); T.rec(event: Ev(name: \"b\")) }", config: "  - {name: T.rec, name_arg: 0}\n  - {name: T.rec, name_arg: event.name}\n"},
		{name: "closure called at once", want: "a_x, a_y", src: "enum O: String { case app }\nenum E: String { case app = \"a_x\", y = \"a_y\" }\nfunc rec(_ e: E) { AppStorys.triggerEvent(e.rawValue) }\nfunc f(on: Bool) { let e: E = { if on { return .app }\nreturn .y }()\nrec(e) }"},
		{name: "overloads told apart by the case", want: "a_x, b", src: "enum O: String { case app }\nstruct Ev { let name: String }\nenum Stat: String { case app = \"a_x\" }\nprotocol T {}\nextension T { func rec(_ e: Ev) { rec(e.name) }\nfunc rec(_ n: String) { AppStorys.triggerEvent(n) }\nfunc rec(_ e: Stat) { rec(e.rawValue) } }\nstruct R: T {}\nfunc f() { R().rec(.app)\nR().rec(Ev(name: \"b\")) }"},
		{name: "overload of a library's type", want: "a_x", src: "enum O: String { case app }\nenum E: String { case app = \"a_x\" }\nstruct R { func rec(_ e: LibEvent) {}\nfunc rec(_ e: E) { AppStorys.triggerEvent(e.rawValue) } }\nfunc f() { R().rec(.app) }"},
		{name: "type with its module", want: "a_x", src: "import Core\nenum O: String { case app }\nenum E: String { case app = \"a_x\" }\nstruct Ev { let e: Core.E }\nfunc f() { let ev = Ev(e: .app)\nAppStorys.triggerEvent(ev.e.rawValue) }"},
		{name: "types that extend each other", want: "a", src: "protocol P: Q { func log(_ e: String) }\nprotocol Q: P {}\nclass R: P { func log(_ e: String) { AppStorys.triggerEvent(e) } }\nfunc f(p: P) { p.log(\"a\") }"},
		{name: "overload in a parent class", want: "a_x, b", src: "enum Stat: String { case app = \"a_x\" }\nclass P { func rec(_ n: String) { AppStorys.triggerEvent(n) } }\nclass R: P { func rec(_ e: Stat) { rec(e.rawValue) } }\nfunc f() { R().rec(.app)\nR().rec(\"b\") }"},
		{name: "same nested name in two files", want: "x", files: map[string]string{"A0.swift": "private extension Ev { struct Orders { static func other() -> Ev { Ev(name: \"o\") } } }", "B.swift": "extension Ev { enum Orders { static func open() -> Ev { Ev(name: \"x\") } } }", "H.swift": swSDK + "struct Ev { let name: String }\nfunc log(_ e: Ev) { AppStorys.triggerEvent(e.name) }", "S.swift": "func f() { log(.Orders.open()) }"}},
		{name: "alias in an extension", want: "x", src: "enum N { static let a = \"x\" }\nclass V {}\nextension V { private typealias Event = N\nfunc g() { AppStorys.triggerEvent(Event.a) } }"},
		{name: "same alias in two files", want: "x", files: map[string]string{"A0.swift": "private typealias Event = Other", "B.swift": "enum Names { static let a = \"x\" }\nenum Other {}", "S.swift": swSDK + "private typealias Event = Names\nfunc f() { AppStorys.triggerEvent(Event.a) }"}},
		{name: "value with its module", want: "x", src: "import Core\nenum E { static let a = \"x\" }" + send("Core.E.a")},
		{name: "declared, another helper of the same name", want: "a, b", src: "struct An { let event: String }\nclass C { func log(analytic: An) {}\nfunc f() { log(analytic: An(event: \"a\")) } }\nclass D { func log(event: String) { AppStorys.triggerEvent(event) }\nfunc f() { log(event: \"b\") } }", config: "  - {name: log, name_arg: analytic.event}\n"},
		{name: "switch over a pair", want: "a_x, b_x", src: "enum Ev: String { case a = \"a_x\", b = \"b_x\" }\nenum K { case p, q\nfunc ev(_ o: O) -> Ev { switch (o, self) {\ncase (.m, .p): return .a\ncase (.m, .q): return Ev.b } } }\nenum O { case m }\nfunc f(k: K) { AppStorys.triggerEvent(k.ev(.m).rawValue) }"},
		{name: "case with a where", want: "a, b", src: "enum K { case p, q\nfunc ev(on: Bool) -> String { switch self {\ncase .p where on: return \"a\"\ncase .p: return \"b\"\ncase .q: return \"c\" } } }\nfunc f(on: Bool) { AppStorys.triggerEvent(K.p.ev(on: on)) }"},
		{name: "value taken from a pair", want: "z", src: "enum K { case p(Int, String), q\nfunc ev(_ o: K) -> String { switch (o, self) {\ncase (.q, _): return \"n\"\ncase (.p(_, let s), .q): return s\ndefault: return \"c\" } } }\nfunc f() { AppStorys.triggerEvent(K.q.ev(.p(1, \"z\"))) }"},
		{name: "pair from a closure", want: "a_x, b_x", src: "enum O: String { case a }\nenum Ev: String { case a = \"a_x\", b = \"b_x\" }\nfunc f(on: Bool) { let (event, l): (Ev?, String?) = { if on { return (.a, nil) } else if z { return (.b, u) }\nreturn (nil, nil) }()\nguard let event else { return }\nAppStorys.triggerEvent(event.rawValue) }"},
		{name: "case several enums have, optional argument", want: "a_x", src: "enum O: String { case app }\nenum P: String { case app }\nclass T { enum Obj: String { case app = \"a_x\" }\nstatic func rec(_ o: Obj, _ v: Int? = nil) {} }\nfunc f() { T.rec(.app) }", config: "  - {name: T.rec, name_arg: 0}\n"},
		{name: "global constant", want: "x", src: "let kOpen = \"x\"" + send("kOpen")},
		{name: "enum namespace", want: "x", src: "enum E { static let open = \"x\" }" + send("E.open")},
		{name: "nested namespace", want: "x", src: "struct K { enum E { static let open: String = \"x\" } }" + send("K.E.open")},
		{name: "prefix that goes with the event", want: "a_x, b_y", src: "enum E: String { case x, y\nvar prefix: String { switch self { case .x: return \"a_\"\ncase .y: return \"b_\" } } }\nfunc log(_ e: E) { AppStorys.triggerEvent(e.prefix + e.rawValue) }\nfunc f(a: Bool) { log(a ? .x : .y) }"},
		{name: "wrapper by position, a labelled argument", want: "x", src: "func f() { log(name: \"x\", info: [:]) }", config: "  - {name: log, name_arg: 0}\n"},
		{name: "wrapper by position, after a labelled one", want: "x", src: "func f() { log(\"a\", name: \"x\") }", config: "  - {name: log, name_arg: 1}\n"},
		{name: "rawValue with an extension of Array", want: "x", src: "enum E: String { case a = \"x\", b }\nextension E { var name: String { rawValue } }\nextension Array where Element: RawRepresentable<String> { var rawValue: String { map(\\.rawValue).joined() } }" + send("E.a.name")},
		{name: "extension constant", want: "x", src: "enum E {}\nextension E { static let open = \"x\" }" + send("E.open")},
		{name: "extension of String", want: "x", src: "extension String { static let open = \"x\" }" + send(".open")},
		{name: "class's own", want: "x", src: "class V { private let e = \"x\"\nprivate static let g = \"y\"\nfunc f() { AppStorys.triggerEvent(e) } }"},
		{name: "Self and static", want: "x, y", src: "class V { static let g = \"x\"; static let h = \"y\"\nfunc f() { AppStorys.triggerEvent(Self.g); AppStorys.triggerEvent(V.h) } }"},
		{name: "another file's", want: "x", files: map[string]string{"C.swift": "enum E { static let open = \"x\" }", "A.swift": swSDK + "func f() { AppStorys.triggerEvent(E.open) }"}},
		{name: "raw value given", want: "a_b", src: "enum E: String { case open = \"a_b\" }" + send("E.open.rawValue")},
		{name: "raw value implied", want: "open", src: "enum E: String { case open, close }" + send("E.open.rawValue")},
		{name: "raw value through a variable", want: "close", src: "enum E: String { case open, close }\nfunc f() { let e = E.close\nAppStorys.triggerEvent(e.rawValue) }"},
		{name: "raw value of a parameter", want: "a, b", src: "enum E: String { case a, b }" + "\nfunc f(e: E) { AppStorys.triggerEvent(e.rawValue) }"},
		{name: "computed property with a switch", want: "a, b", src: "enum E { case one, two\nvar name: String { switch self { case .one: \"a\"\ncase .two: \"b\" } } }\nfunc f(e: E) { AppStorys.triggerEvent(e.name) }"},
		{name: "one case of the switch", want: "b", src: "enum E { case one, two\nvar name: String { switch self { case .one: return \"a\"\ncase .two: return \"b\" } } }" + send("E.two.name")},
		{name: "description", want: "a", src: "enum E: CustomStringConvertible { case one\nvar description: String { \"a\" } }" + send("E.one.description")},
		{name: "described in a string", want: "ev_a", src: "enum E: CustomStringConvertible { case one\nvar description: String { \"a\" } }" + send("\"ev_\\(E.one)\"")},
		{name: "case name in a string", want: "ev_one", src: "enum E { case one }" + send("\"ev_\\(E.one)\"")},
		{name: "String(describing:)", want: "one", src: "enum E { case one }" + send("String(describing: E.one)")},
		{name: "type's name", want: "Home", src: "struct Home {}" + send("String(describing: Home.self)")},
		{name: "associated value in the name", want: "tab_home", src: "enum E { case tab(String)\nvar name: String { switch self { case .tab(let t): return \"tab_\\(t)\" } } }" + send("E.tab(\"home\").name")},
		{name: "case let before the case", want: "tab_home", src: "enum E { case tab(name: String), open\nvar name: String { switch self { case let .tab(t): return \"tab_\\(t)\"\ncase .open: return \"o\" } } }" + send("E.tab(name: \"home\").name")},
		{name: "nested enum", want: "a_x", src: "enum S: String { case x }\nenum E { case a(S)\nvar name: String { switch self { case .a(let s): return \"a_\" + s.rawValue } } }" + send("E.a(.x).name")},
		{name: "ternary", want: "a, b", src: send(`on ? "a" : "b"`)[1:]},
		{name: "nil coalescing", want: "a, b", src: "let table: [Int: String] = [1: \"a\"]" + send("table[n] ?? \"b\"")},
		{name: "if expression", want: "a, b", src: "func f(on: Bool) { let n = if on { \"a\" } else { \"b\" }\nAppStorys.triggerEvent(n) }"},
		{name: "switch expression", want: "a, b", src: "func f(n: Int) { let e = switch n { case 1: \"a\"\ndefault: \"b\" }\nAppStorys.triggerEvent(e) }"},
		{name: "assigned in branches", want: "a, b", src: "func f(on: Bool) { let e: String\nif on { e = \"a\" } else { e = \"b\" }\nAppStorys.triggerEvent(e) }"},
		{name: "assigned in a switch", want: "a, b", src: "func f(n: Int) { var e = \"\"\nswitch n { case 1: e = \"a\"\ndefault: e = \"b\" }\nAppStorys.triggerEvent(e) }"},
		{name: "function with returns", want: "a, b", src: "func pick(_ on: Bool) -> String { if on { return \"a\" }\nreturn \"b\" }" + send("pick(on)")},
		{name: "guard let", want: "a", src: "func n() -> String? { \"a\" }\nfunc f() { guard let e = n() else { return }\nAppStorys.triggerEvent(e) }"},
		{name: "if let", want: "a", src: "func n() -> String? { \"a\" }\nfunc f() { if let e = n() { AppStorys.triggerEvent(e) } }"},
		{name: "if let shorthand", want: "a", src: "func f() { let e: String? = \"a\"\nif let e { AppStorys.triggerEvent(e) } }"},
		{name: "interpolation", want: "a_b", src: "let p = \"a\"" + send(`"\(p)_b"`)},
		{name: "interpolation of a runtime value", want: "?", src: send(`"a_\(id)"`)[1:]},
		{name: "plus", want: "a_b", src: "let p = \"a\"" + send(`p + "_b"`)},
		{name: "multi-line string", want: "a", src: "func f() { AppStorys.triggerEvent(\"\"\"\n  a\n  \"\"\") }"},
		{name: "raw string", want: "a", src: send(`#"a"#`)[1:]},
		{name: "string functions", want: "open_app", src: send(`"Open App".lowercased().replacingOccurrences(of: " ", with: "_")`)[1:]},
		{name: "String(format:)", want: "a_b", src: send(`String(format: "%@_b", "a")`)[1:]},
		{name: "joined", want: "a_b", src: send(`["a", "b"].joined(separator: "_")`)[1:]},
		{name: "loop over a list", want: "a, b", src: "func f() { for e in [\"a\", \"b\"] { AppStorys.triggerEvent(e) } }"},
		{name: "forEach", want: "a, b", src: "func f() { [\"a\", \"b\"].forEach { AppStorys.triggerEvent($0) } }"},
		{name: "allCases", want: "a, b", src: "enum E: String, CaseIterable { case a, b }\nfunc f() { E.allCases.forEach { AppStorys.triggerEvent($0.rawValue) } }"},
		{name: "ForEach view", want: "a, b", src: "struct V: View { let tabs = [\"a\", \"b\"]\nvar body: some View { ForEach(tabs, id: \\.self) { t in Button(t) { AppStorys.triggerEvent(t) } } } }"},
		{name: "dictionary", want: "a", src: "let names = [\"o\": \"a\", \"c\": \"b\"]" + send(`names["o"]!`)},
		{name: "tuple", want: "a", src: "func f() { let e = (name: \"a\", n: 1)\nAppStorys.triggerEvent(e.name) }"},
		{name: "destructured tuple", want: "a", src: "func f() { let (e, n) = (\"a\", 1)\nAppStorys.triggerEvent(e) }"},
		{name: "lazy", want: "a", src: "class V { lazy var e: String = { \"a\" }()\nfunc f() { AppStorys.triggerEvent(e) } }"},
		{name: "RawRepresentable struct", want: "a", src: "struct Name: RawRepresentable { let rawValue: String\nstatic let open = Name(rawValue: \"a\") }" + send("Name.open.rawValue")},
		{name: "literal struct", want: "a", src: "struct Name: ExpressibleByStringLiteral { let value: String\ninit(stringLiteral v: String) { value = v }\nstatic let open: Name = \"a\" }" + send("Name.open.value")},
		{name: "map over an optional", want: "ev_a", src: "func f() { let s: String? = \"a\"\nif let e = s.map({ \"ev_\\($0)\" }) { AppStorys.triggerEvent(e) } }"},
		{name: "key path", want: "a, b", src: "struct T { let n: String }\nlet all = [T(n: \"a\"), T(n: \"b\")]\nfunc f() { all.map(\\.n).forEach { AppStorys.triggerEvent($0) } }"},
		{name: "try and await", want: "a", src: "func n() async throws -> String { \"a\" }\nfunc f() async { if let e = try? await n() { AppStorys.triggerEvent(e) } }"},
		{name: "in a type with an #if", want: "x", src: "final class T { static var p: P = Q()\nprivate let s: Int\n#if DEBUG\n#endif\nstatic var n: String { \"x\" }\nfunc g() {} }" + send("T.n")},
		{name: "in a type with nonisolated(unsafe)", want: "x", src: "final class T { private nonisolated(unsafe) var p: P?\nstatic var n: String { \"x\" } }" + send("T.n")},
		{name: "in a type with a closure taking self", want: "x", src: "final class T { func g() { reg([A.self]) { (self: Self, _) in\nself.h() } }\nfunc g2() { reg(ts) { (self: T, _: B) in\n} }\nstatic var n: String { \"x\" } }" + send("T.n")},
		{name: "in a type with isolated parameters", want: "x", src: "final class T { func g(_ r: R, i: isolated (any Actor)? = #isolation) async throws { let q = V(r) }\nstatic var n: String { \"x\" } }" + send("T.n")},
		{name: "both sides of #if", want: "a, b", src: "#if DEBUG\nlet e = \"a\"\n#else\nlet e = \"b\"\n#endif" + send("e")},
		{name: "property set from outside", want: "a, b", src: "class C { var e = \"a\" }\nclass S { let c: C\ninit(c: C) { self.c = c }\nfunc h() { c.e = \"b\" } }\nfunc f(c: C) { AppStorys.triggerEvent(c.e) }"},
		{name: "known only at runtime", want: "?", src: send("id")[1:]},
	}, rnNames)
}

func TestIOSEventProperties(t *testing.T) {
	send := func(expr string) string {
		return "\nfunc f(on: Bool, id: String, n: Int, v: Any) { AppStorys.triggerEvent(\"x\", metadata: " + expr + ") }"
	}
	runNative(t, project.IOS, []nativeCase{
		{name: "literal", want: "k:number", src: send(`["k": 1]`)},
		{name: "types", want: "a:string, b:number, c:bool, d:bool, e:string, f:dynamic, g:string, h:number", src: send(`["a": "t\(v)", "b": -1.5, "c": !on, "d": n == 1, "e": on ? "p" : "q", "f": v, "g": id, "h": n]`)},
		{name: "constant key", want: "id:string", src: "enum K { static let id = \"id\" }" + send(`[K.id: "a"]`)},
		{name: "raw value key", want: "id:string", src: "enum K: String { case id }" + send(`[K.id.rawValue: "a"]`)},
		{name: "key only known at runtime", want: "[id]:number", src: send(`[id: 1]`)},
		{name: "constant", want: "k:number", src: "func f() { let p: [String: Any] = [\"k\": 1]\nAppStorys.triggerEvent(\"x\", metadata: p) }"},
		{name: "filled in later", want: "a:number, b:string, c:bool", src: "func f(on: Bool) { var p: [String: Any] = [\"a\": 1]\np[\"b\"] = \"s\"\nif on { p.updateValue(true, forKey: \"c\") }\nAppStorys.triggerEvent(\"x\", metadata: p) }"},
		{name: "empty, filled in", want: "a:number", src: "func f() { var p = [String: Any]()\np[\"a\"] = 1\nAppStorys.triggerEvent(\"x\", metadata: p) }"},
		{name: "merging", want: "a:number, b:string", src: "let base: [String: Any] = [\"a\": 1]" + send(`base.merging(["b": "s"]) { $1 }`)},
		{name: "merge in place", want: "a:number, b:string", src: "func f() { var p: [String: Any] = [\"a\": 1]\np.merge([\"b\": \"s\"]) { _, new in new }\nAppStorys.triggerEvent(\"x\", metadata: p) }"},
		{name: "choice", want: "a:number", src: send(`on ? ["a": 1] : [:]`)},
		{name: "nil coalescing", want: "a:number", src: "func log(_ p: [String: Any]?) { AppStorys.triggerEvent(\"x\", metadata: p ?? [:]) }\nfunc f() { log([\"a\": 1]) }"},
		{name: "through a helper", want: "k:number, src:string", src: "func log(_ e: String, _ p: [String: Any]) { var q = p\nq[\"src\"] = \"app\"\nAppStorys.triggerEvent(e, metadata: q) }\nfunc f() { log(\"x\", [\"k\": 1]) }"},
		{name: "function", want: "a:number", src: "struct Item { let id: Int\nfunc props() -> [String: Any] { [\"a\": id] } }\nfunc f(i: Item) { AppStorys.triggerEvent(\"x\", metadata: i.props()) }"},
		{name: "compactMapValues", want: "a:number", src: send(`["a": 1].compactMapValues { $0 }`)},
		{name: "mapKeys of an enum", want: "id:number", src: "enum K: String { case id }\nfunc log(_ p: [K: Any]) { AppStorys.triggerEvent(\"x\", metadata: Dictionary(uniqueKeysWithValues: p.map { ($0.key.rawValue, $0.value) })) }\nfunc f() { log([.id: 1]) }"},
		{name: "associated values", want: "id:number", src: "enum E { case buy(id: Int)\nvar props: [String: Any] { switch self { case .buy(let id): return [\"id\": id] } } }" + "\nfunc f() { AppStorys.triggerEvent(\"x\", metadata: E.buy(id: 1).props) }"},
		{name: "cast", want: "a:number", src: send(`["a": 1] as [String: Any]`)},
	}, eventProps)
}

func TestIOSEventWarnings(t *testing.T) {
	runNativeWarnings(t, project.IOS, []nativeWarning{
		{"React Native's method", nativeCase{src: `func f() { AppStorys.trackEvent("x") }`}, []string{"unknown-sdk-method A.swift:2", "triggerEvent("}},
		{"nothing wrong", nativeCase{src: `func f() { AppStorys.triggerEvent("x", metadata: ["k": 1]) }`}, nil},
		{"helper reached through a registry", nativeCase{files: map[string]string{
			"H.swift": swSDK + "class Tracker { func track(_ e: String) { AppStorys.triggerEvent(e) } }",
			"A.swift": "func f() { let tracker = Registry.find(\"t\")\ntracker.track(\"x\") }",
		}}, []string{"dynamic-name H.swift:2", "wrappers: [{method: track, receivers: [tracker], concept: event, name_arg: 0}]"}},
		{"helper with an event object", nativeCase{files: map[string]string{
			"H.swift": swSDK + "struct E { let key: String\nstatic let open = E(key: \"x\") }\nclass Tracker { func track(_ e: E) { AppStorys.triggerEvent(e.key) } }",
			"A.swift": "func f() { let tracker = Registry.find(\"t\")\ntracker.track(E.open) }",
		}}, []string{"wrappers: [{method: track, receivers: [tracker], concept: event, name_arg: 0.key}]"}},
		{"helper with a labelled argument first", nativeCase{files: map[string]string{
			"H.swift": swSDK + "class Tracker { func track(area: String, _ e: String) { AppStorys.triggerEvent(e) } }",
			"A.swift": "func f() { let tracker = Registry.find(\"t\")\ntracker.track(area: \"map\", \"x\") }",
		}}, []string{"wrappers: [{method: track, receivers: [tracker], concept: event, name_arg: 1}]"}},
		{"helper never called", nativeCase{src: "func log(_ e: String) { AppStorys.triggerEvent(e) }"}, []string{"no call of log was found"}},
		{"wrapper without that argument", nativeCase{src: "func f() { log(name: \"x\") }", config: "  - {name: log, name_arg: title}\n"}, []string{"dynamic-name A.swift:2", "no argument title", "name_arg"}},
		{"runtime value", nativeCase{src: "func f() { AppStorys.triggerEvent(Store.shared.read()) }"}, []string{"computed at runtime"}},
	})
}

func TestIOSUnreadHelperStatus(t *testing.T) {
	tc := nativeCase{files: map[string]string{
		"H.swift": swSDK + "struct E { let key: String\nstatic let open = E(key: \"x\") }\nclass Tracker { func track(_ e: E) { AppStorys.triggerEvent(e.key) } }",
		"A.swift": "func f() { let tracker = Registry.find(\"t\")\ntracker.track(E.open) }",
	}}
	entry := "{method: track, receivers: [tracker], concept: event, name_arg: 0.key}"
	if c := eventsUnread(t, nativeApp(t, project.IOS, tc)); c.Status != CheckWarn || !strings.Contains(c.Manual, entry) {
		t.Errorf("check = %+v", c)
	}
	tc.config = "  - " + entry + "\n"
	app := nativeApp(t, project.IOS, tc)
	if got := rnNames(nativeEvents(t, project.IOS, app)); got != "x" {
		t.Errorf("events = %q", got)
	}
	if c := eventsUnread(t, app); c.Status != CheckPass {
		t.Errorf("check = %+v", c)
	}
}

// An Xcode project's local package can be next to it, outside --root.
func TestIOSPackageOutsideRoot(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"App/App.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	objects = {
		T1 = { isa = PBXNativeTarget; name = App; productType = "com.apple.product-type.application"; buildPhases = ( S1 ); };
		S1 = { isa = PBXSourcesBuildPhase; files = ( B1 ); };
		B1 = { isa = PBXBuildFile; fileRef = F1; };
		F1 = { isa = PBXFileReference; path = A.swift; sourceTree = SOURCE_ROOT; };
		P1 = { isa = XCLocalSwiftPackageReference; relativePath = ../Modules; };
	};
}
`,
		"App/A.swift":                        "import Events\nfunc f() { Tracker.log(.open) }",
		"Modules/Package.swift":              "// swift-tools-version:5.9",
		"Modules/Sources/Events/E.swift":     "public enum Event: String { case open = \"app_open\" }",
		"Modules/Sources/Tracker/T.swift":    "import AppStorys_iOS\npublic enum Tracker { public static func log(_ e: Event) { AppStorys.triggerEvent(e.rawValue) } }",
		"Modules/Tests/EventsTests/ET.swift": "func t() { Tracker.log(.open) }",
	} {
		writeFile(t, dir, filepath.FromSlash(name), text)
	}
	root := filepath.Join(dir, "App")
	cfg, err := config.Load(config.LoadOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if got := eventLines(nativeEvents(t, project.IOS, &App{Root: root, Config: cfg})); got != "app_open A.swift:2" {
		t.Errorf("got %q", got)
	}
}
