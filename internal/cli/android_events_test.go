package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

const (
	ktHead = "package com.app\n"
	ktSDK  = "package com.app\nimport com.appversal.appstorys.AppStorys\n"
)

func TestAndroidSDKByImport(t *testing.T) {
	runNative(t, project.Android, []nativeCase{
		{name: "named", want: "x", src: `fun f() { AppStorys.trackEvents(event = "x") }`},
		{name: "positional", want: "x", src: `fun f() { AppStorys.trackEvents(null, "x") }`},
		{name: "alias", want: "x", files: map[string]string{"A.kt": ktHead + "import com.appversal.appstorys.AppStorys as AS\nfun f() { AS.trackEvents(event = \"x\") }"}},
		{name: "package import", want: "x", files: map[string]string{"A.kt": ktHead + "import com.appversal.appstorys.*\nfun f() { AppStorys.trackEvents(event = \"x\") }"}},
		{name: "full name", want: "x", files: map[string]string{"A.kt": ktHead + `fun f() { com.appversal.appstorys.AppStorys.trackEvents(event = "x") }`}},
		{name: "typealias", want: "x", src: "typealias Story = AppStorys\nfun f() { Story.trackEvents(event = \"x\") }"},
		{name: "getInstance", want: "x", src: `fun f() { AppStorys.getInstance().trackEvents(event = "x") }`},
		{name: "in a variable", want: "x", src: "val sdk = AppStorys\nfun f() { sdk.trackEvents(event = \"x\") }"},
		{name: "in a property of the application", want: "x", src: "class App { companion object { lateinit var stories: AppStorys } }\nfun f() { App.stories.trackEvents(event = \"x\") }"},
		{name: "injected", want: "x", src: "class VM(private val sdk: AppStorys) { fun f() { sdk.trackEvents(event = \"x\") } }"},
		{name: "lazy", want: "x", src: "class VM { private val sdk by lazy { AppStorys.getInstance() }\nfun f() { sdk.trackEvents(event = \"x\") } }"},
		{name: "with", want: "x", src: `fun f() { with(AppStorys) { trackEvents(event = "x") } }`},
		{name: "apply", want: "x", src: `fun f() { AppStorys.apply { trackEvents(event = "x") } }`},
		{name: "let", want: "x", src: `fun f() { AppStorys.let { it.trackEvents(event = "x") } }`},
		{name: "function reference", want: "x", src: "val send: (String?, String, Map<String, Any>?) -> Unit = AppStorys::trackEvents\nfun f() { send(null, \"x\", null) }"},
		{name: "in a lambda", want: "x", src: `fun f() { scope.launch { AppStorys.trackEvents(event = "x") } }`},
		{name: "another AppStorys", want: "", files: map[string]string{
			"other/AppStorys.kt": "package com.other\nobject AppStorys { fun trackEvents(event: String) {} }",
			"A.kt":               ktHead + "import com.other.AppStorys\nfun f() { AppStorys.trackEvents(event = \"no\") }"}},
		{name: "another class's method", want: "", src: "class Other { fun trackEvents(event: String) {} }\nfun f(o: Other) { o.trackEvents(event = \"no\") }"},
		{name: "comment", want: "", src: `// AppStorys.trackEvents(event = "no")`},
	}, rnNames)
}

func TestAndroidEventHelpers(t *testing.T) {
	h := func(helper, use string) map[string]string {
		return map[string]string{"H.kt": ktSDK + helper, "A.kt": ktHead + use}
	}
	iface := "interface Analytics { fun log(event: String, props: Map<String, Any> = emptyMap()) }\nclass AppStorysAnalytics @Inject constructor() : Analytics { override fun log(event: String, props: Map<String, Any>) { AppStorys.trackEvents(event = event, metadata = props) } }\n"
	runNative(t, project.Android, []nativeCase{
		{name: "function", want: "x, y", files: h("fun log(e: String) { AppStorys.trackEvents(event = e) }", "fun f() { log(\"x\"); log(e = \"y\") }")},
		{name: "expression body", want: "x", files: h("fun log(e: String) = AppStorys.trackEvents(event = e)", "fun f() { log(\"x\") }")},
		{name: "in another package", want: "x", files: map[string]string{"h/H.kt": "package com.h\nimport com.appversal.appstorys.AppStorys\nfun log(e: String) = AppStorys.trackEvents(event = e)", "A.kt": ktHead + "import com.h.log\nfun f() { log(\"x\") }"}},
		{name: "imported under another name", want: "x", files: map[string]string{"h/H.kt": "package com.h\nimport com.appversal.appstorys.AppStorys\nfun log(e: String) = AppStorys.trackEvents(event = e)", "A.kt": ktHead + "import com.h.log as send\nfun f() { send(\"x\") }"}},
		{name: "same name in a package that isn't imported", want: "?", files: map[string]string{"h/H.kt": "package com.h\nimport com.appversal.appstorys.AppStorys\nfun log(e: String) = AppStorys.trackEvents(event = e)", "A.kt": ktHead + "import timber.log.log\nfun f() { log(\"no\") }"}},
		{name: "object", want: "x", files: h("object Analytics { fun log(e: String) { AppStorys.trackEvents(event = e) } }", "fun f() { Analytics.log(\"x\") }")},
		{name: "companion", want: "x", files: h("class Analytics { companion object { @JvmStatic fun log(e: String) { AppStorys.trackEvents(event = e) } } }", "fun f() { Analytics.log(\"x\") }")},
		{name: "instance", want: "x", files: h("class Analytics { fun log(e: String) { AppStorys.trackEvents(event = e) } }", "val a = Analytics()\nfun f() { a.log(\"x\") }")},
		{name: "singleton", want: "x", files: h("class Analytics private constructor() { fun log(e: String) { AppStorys.trackEvents(event = e) }\ncompanion object { @Volatile private var instance: Analytics? = null\nfun getInstance(): Analytics { return instance ?: synchronized(this) { instance ?: Analytics().also { instance = it } } } } }", "fun f() { Analytics.getInstance().log(\"x\") }")},
		{name: "subclass", want: "x", files: h("open class Base { fun log(e: String) { AppStorys.trackEvents(event = e) } }\nclass A : Base() { fun g() { log(\"x\") } }", "")},
		{name: "this", want: "x", files: h("class A { private fun log(e: String) { AppStorys.trackEvents(event = e) }\nfun g() { this.log(\"x\") } }", "")},
		{name: "interface, injected", want: "x", files: h(iface, "class VM @Inject constructor(private val analytics: Analytics) : ViewModel() { fun f() { analytics.log(\"x\") } }")},
		{name: "interface, injected in a field", want: "x", files: h(iface, "class A : Activity() { @Inject lateinit var analytics: Analytics\nfun f() { analytics.log(\"x\") } }")},
		{name: "koin delegate", want: "x", files: h(iface, "class A : Activity() { private val analytics: Analytics by inject()\nfun f() { analytics.log(\"x\") } }")},
		{name: "koin type argument", want: "x", files: h(iface, "class A : Activity() { private val analytics by inject<Analytics>()\nfun f() { analytics.log(\"x\") } }")},
		{name: "koin in a composable", want: "x", files: h(iface, "@Composable fun S() { val analytics = koinInject<Analytics>()\nanalytics.log(\"x\") }")},
		{name: "default argument", want: "x", files: h(iface, "@Composable fun S(analytics: Analytics = get()) { Button(onClick = { analytics.log(\"x\") }) { } }")},
		{name: "composition local", want: "x", files: h(iface+"val LocalAnalytics = staticCompositionLocalOf<Analytics> { AppStorysAnalytics() }", "@Composable fun S() { val a = LocalAnalytics.current\na.log(\"x\") }")},
		{name: "several services", want: "x", files: h(iface+"class All(private val list: Set<@JvmSuppressWildcards Analytics>) : Analytics { override fun log(event: String, props: Map<String, Any>) { list.forEach { it.log(event, props) } } }", "class VM(private val a: All) { fun f() { a.log(\"x\") } }")},
		{name: "delegated interface", want: "x", files: h(iface, "class VM(private val a: Analytics) : ViewModel(), Analytics by a { fun f() { log(\"x\") } }")},
		{name: "property of a property", want: "x", files: h(iface+"class Services(val analytics: Analytics)", "class VM(private val s: Services) { fun f() { s.analytics.log(\"x\") } }")},
		{name: "nullable", want: "x, x", files: h(iface, "class VM(private val a: Analytics?) { fun f() { a?.log(\"x\")\n a?.let { it.log(\"x\") } } }")},
		{name: "extension of the interface", want: "x", files: h(iface+"fun Analytics.opened() = log(\"x\")", "class VM(private val a: Analytics) { fun f() { a.opened() } }")},
		{name: "extension of a library type", want: "x", files: h("fun Context.track(e: String) { AppStorys.trackEvents(event = e) }", "class A : Activity() { fun f() { track(\"x\") } }")},
		{name: "extension called on a value", want: "x", files: h("fun Fragment.track(e: String) { AppStorys.trackEvents(event = e) }", "fun f(fragment: Fragment) { fragment.track(\"x\") }")},
		{name: "extension of String", want: "x", files: h("fun String.track() { AppStorys.trackEvents(event = this) }", "fun f() { \"x\".track() }")},
		{name: "two hops", want: "x", files: h("private fun send(e: String) = AppStorys.trackEvents(event = e)\nfun log(e: String) = send(e)", "fun f() { log(\"x\") }")},
		{name: "four hops", want: "x", files: h("fun a(e: String) = AppStorys.trackEvents(event = e)\nfun b(e: String) = a(e)\nfun c(e: String) = b(e)\nfun d(e: String) = c(e)", "fun f() { d(\"x\") }")},
		{name: "a function per event", want: "x", files: h("private fun send(e: String) = AppStorys.trackEvents(event = e)\nfun login() = send(\"x\")", "fun f() { login(); login() }")},
		{name: "prefix", want: "app_x", files: h("fun log(e: String) = AppStorys.trackEvents(event = \"app_$e\")", "fun f() { log(\"x\") }")},
		{name: "default name", want: "tap, x", files: h("fun log(e: String = \"tap\") = AppStorys.trackEvents(event = e)", "fun f() { log(); log(\"x\") }")},
		{name: "overloads", want: "x, y", files: h("fun log(e: String) = AppStorys.trackEvents(event = e)\nfun log(e: String, props: Map<String, Any>) = AppStorys.trackEvents(event = e, metadata = props)", "fun f() { log(\"x\"); log(\"y\", mapOf()) }")},
		{name: "overloads by type", want: "a_x, b", files: h("class Ev(val name: String)\nenum class Stat(val key: String) { APP(\"a_x\") }\nclass T { fun rec(e: Ev) { rec(e.name) }\nfun rec(n: String) { AppStorys.trackEvents(event = n) }\nfun rec(e: Stat) { rec(e.key) } }", "fun f() { T().rec(Stat.APP)\nT().rec(Ev(\"b\")) }")},
		{name: "composable in previews", want: "x", files: h("@Composable fun Track(event: String) { LaunchedEffect(Unit) { AppStorys.trackEvents(event = event) } }", "@Composable fun S() { Track(event = \"x\") }\n@Preview(showBackground = true)\n@Composable private fun P() { Track(event = \"p\") }\n@DayNightPreviews @Composable fun Q() { Track(event = \"q\") }")},
		{name: "composable", want: "x", files: h("@Composable fun Track(event: String) { LaunchedEffect(Unit) { AppStorys.trackEvents(event = event) } }", "@Composable fun S() { Track(event = \"x\") }")},
		{name: "button with an event", want: "x", files: h("@Composable fun TrackedButton(event: String? = null, onClick: () -> Unit) { Button(onClick = { event?.let { AppStorys.trackEvents(event = it) }; onClick() }) { } }", "@Composable fun S() { TrackedButton(event = \"x\") { }\nTrackedButton { } }")},
		{name: "modifier", want: "x", files: h("fun Modifier.trackClick(event: String) = clickable { AppStorys.trackEvents(event = event) }", "@Composable fun S() { Box(Modifier.padding(1.dp).trackClick(\"x\")) }")},
		{name: "callback passed to a composable", want: "x", files: h("@Composable fun S(onEvent: (String) -> Unit) { Button(onClick = { onEvent(\"x\") }) { } }", "@Composable fun Route() { S(onEvent = { AppStorys.trackEvents(event = it) }) }\nimport com.appversal.appstorys.AppStorys")},
		{name: "callback handed down", want: "x", files: h("@Composable fun Leaf(onEvent: (String) -> Unit) { onEvent(\"x\") }\n@Composable fun S(onEvent: (String) -> Unit) { Leaf(onEvent = onEvent) }\n@Composable fun Route() { S { e -> AppStorys.trackEvents(event = e) } }", "")},
		{name: "function reference handed down", want: "x", files: h("class VM { fun log(e: String) { AppStorys.trackEvents(event = e) } }\n@Composable fun S(onEvent: (String) -> Unit) { onEvent(\"x\") }\n@Composable fun Route(vm: VM) { S(onEvent = vm::log) }", "")},
		{name: "function in a property", want: "x", files: h("val log: (String) -> Unit = { AppStorys.trackEvents(event = it) }", "fun f() { log(\"x\") }")},
		{name: "invoke operator", want: "x", files: h("class TrackEvent { operator fun invoke(e: String) = AppStorys.trackEvents(event = e) }", "class VM(private val trackEvent: TrackEvent) { fun f() { trackEvent(\"x\") } }")},
		{name: "through a channel", want: "x", files: h("class T(scope: CoroutineScope) { private val queue = Channel<Pair<Ev, Map<String, Any>>>(BUFFERED)\ninit { scope.launch { queue.consumeEach { (e, p) -> send(e, p) } } }\nfun track(e: Ev, p: Map<String, Any> = emptyMap()) { queue.trySend(Pair(e, p)) }\nprivate fun send(e: Ev, p: Map<String, Any>) { AppStorys.trackEvents(event = e.id, metadata = p) } }\ninterface Ev { val id: String }\nenum class A(override val id: String) : Ev { X(\"x\"), Y(\"y\") }", "class F(val t: T) { fun f() { t.track(A.X) } }")},
		{name: "one of two through a channel", want: "x, y", files: h("class T { private val queue = Channel<Pair<String, Int>>()\nsuspend fun run() { queue.consumeEach { (e, n) -> AppStorys.trackEvents(event = e) } }\nfun f(a: Boolean) { queue.trySend(Pair(if (a) \"x\" else \"y\", 1)) } }", "")},
		{name: "through a flow", want: "x", files: h("class T { private val _events = MutableSharedFlow<String>()\nval events = _events.asSharedFlow()\nfun track(e: String) { scope.launch { _events.emit(e) } } }\nclass S(val t: T) { suspend fun run() { t.events.collect { AppStorys.trackEvents(event = it) } } }", "class F(val t: T) { fun f() { t.track(\"x\") } }")},
		{name: "through a channel's loop", want: "x", files: h("class T { private val queue = Channel<String>()\nsuspend fun run() { for (e in queue) { AppStorys.trackEvents(event = e) } }\nfun track(e: String) { queue.trySend(e) } }", "class F(val t: T) { fun f() { t.track(\"x\") } }")},
		{name: "event object", want: "x", files: h("class Event(val name: String) { fun send() { AppStorys.trackEvents(event = name) } }", "fun f() { Event(\"x\").send() }")},
		{name: "builder", want: "x", files: h("class Event { private var name = \"\"\nfun name(n: String) = apply { name = n }\nfun send() { AppStorys.trackEvents(event = name) } }", "fun f() { Event().name(\"x\").send() }")},
		{name: "extension of an unknown value", want: "x", files: h("class Row : View() { }\nprivate fun Row.onTap(e: String, block: () -> Unit) { setOnClickListener { AppStorys.trackEvents(event = e); block() } }\nclass F { fun f() { binding.row.onTap(\"x\") { go() } } }", "")},
		{name: "overload told by a conversion", want: "x", files: h("fun log(e: String, v: Boolean? = null) { log(e, v = v?.toFloat()) }\nfun log(e: String, a: Int = 0, v: Float? = null) { AppStorys.trackEvents(event = e) }", "fun f() { log(\"x\", true) }")},
		{name: "overload told by the argument's type", want: "?, OPEN", files: h("import com.acme.Trackable\ninterface I { val name: String }\nenum class E : I { OPEN, CLOSE }\nclass W(val t: Trackable) : I { override val name = t.id }\nclass T { fun log(e: I, p: Map<String, Any> = emptyMap()) { AppStorys.trackEvents(event = e.name) }\nfun log(e: Trackable) { log(W(e), e.props) } }", "class A(val t: T) { fun f() { t.log(E.OPEN) } }")},
		{name: "called in a setter", want: "x", files: h("fun log(e: String) = AppStorys.trackEvents(event = e)", "class A { var on: Boolean = false\nset(value) { field = value\nlog(\"x\") } }")},
		{name: "imported from a companion", want: "x", files: map[string]string{"T.kt": "package com.t\nimport com.appversal.appstorys.AppStorys\nclass T { companion object { fun log(e: String) = AppStorys.trackEvents(event = e) } }", "A.kt": ktHead + "import com.t.T.Companion.log\nfun f() { log(\"x\") }"}},
		{name: "extension of an unknown value in with", want: "x", files: h("class Row : View() { }\nclass F { private fun Row.onTap(e: String, block: suspend () -> Unit) { setOnClickListener { AppStorys.trackEvents(event = e) } }\nprivate fun f(a: Any) = with(binding) { if (a is Row) { row.onTap(\"x\") { go() } } } }", "")},
		{name: "called in an object expression", want: "x", files: h("class A { val l = object : L { override fun go(u: String) = send(\"x\", u) }\nprivate fun send(e: String, u: String) { AppStorys.trackEvents(event = e) } }", "")},
		{name: "called in an object expression in a function", want: "x", files: h("class A { fun f() { set(object : L { override fun go(u: String) = send(\"x\", u) }) }\nprivate fun send(e: String, u: String) { AppStorys.trackEvents(event = e) } }", "")},
		{name: "parameter used in an object expression", want: "x", files: h("class A { fun f(e: String) { set(object : L { override fun go(u: String) { AppStorys.trackEvents(event = e) } }) } }", "fun g(a: A) { a.f(\"x\") }")},
		{name: "function in a constructor", want: "x", files: h("class T { fun log(e: String) { AppStorys.trackEvents(event = e) } }", "class A(private val t: () -> T) { fun f() { t().log(\"x\") } }")},
		{name: "generic call", want: "x", files: h("fun <T> log(e: String, v: T) = AppStorys.trackEvents(event = e)", "fun f() { log<Int>(\"x\", 1) }")},
		{name: "a runtime name at one call", want: "?, x", files: h("fun log(e: String) = AppStorys.trackEvents(event = e)", "fun f(i: Intent) { log(\"x\"); log(i.action) }")},
		{name: "recursive", want: "x", files: h("fun log(e: String, n: Int) { if (n > 0) log(e, n - 1)\nAppStorys.trackEvents(event = e) }", "fun f() { log(\"x\", 1) }")},
		{name: "never called", want: "?", files: h("fun log(e: String) = AppStorys.trackEvents(event = e)", "")},
		{name: "another class's method of the same name", want: "x", files: h("object Analytics { fun log(e: String) { AppStorys.trackEvents(event = e) } }\nobject Logger { fun log(e: String) { println(e) } }", "fun f() { Analytics.log(\"x\"); Logger.log(\"no\") }")},
		{name: "called in a unit test", want: "x", files: with(h("fun log(e: String) = AppStorys.trackEvents(event = e)", "fun f() { log(\"x\") }"), map[string]string{"app/src/test/java/com/app/T.kt": ktHead + "class T { fun t() { log(\"no\") } }"})},
		{name: "declared", want: "x", src: "fun f(a: Lib) { a.log(\"x\") }", config: "  - {method: log, receivers: [a], name_arg: 0}\n"},
		{name: "declared, called by another", want: "x", src: "fun tap(n: String) = Lib.log(n)\nfun f() { tap(\"x\") }", config: "  - {name: Lib.log, name_arg: 0}\n"},
		{name: "declared, its body not followed twice", want: "x", files: h("object Analytics { fun log(e: String) { AppStorys.trackEvents(event = e) } }", "fun f() { Analytics.log(\"x\") }"), config: "  - {name: Analytics.log, name_arg: 0}\n"},
		{name: "declared by position, called by name", want: "x", files: h("object Analytics { fun log(e: String) { AppStorys.trackEvents(event = e) } }", "fun f() { Analytics.log(e = \"x\") }"), config: "  - {name: Analytics.log, name_arg: 0}\n"},
		{name: "declared by name, called by position", want: "x", files: h("object Analytics { fun log(e: String) { AppStorys.trackEvents(event = e) } }", "fun f() { Analytics.log(\"x\") }"), config: "  - {name: Analytics.log, name_arg: e}\n"},
		{name: "declared, also called on this", want: "x, y", files: h("class A { fun log(e: String) { AppStorys.trackEvents(event = e) } }\nfun A.tap() = log(\"y\")", "fun f(a: A) { a.log(\"x\"); a.tap() }"), config: "  - {method: log, receivers: [a], name_arg: 0}\n"},
		{name: "declared by position, called by name on an unknown value", want: "x", files: h("interface P { fun fire(e: String, n: Int = 0) }", "fun f() { reg.find().fire(e = \"x\") }"), config: "  - {method: fire, receivers: [reg.find], name_arg: 0}\n"},
		{name: "declared elsewhere, its own name from a when", want: "a, b", src: "import com.acme.Ev\nimport com.acme.T\nclass M : T { override fun log(e: Ev) { AppStorys.trackEvents(event = e.stat()) }\nprivate fun Ev.stat() = when (this) { Ev.A -> \"a\"\nEv.B -> \"b\"\nelse -> \"a\" } }", config: "  - {method: log, receivers: [a], name_arg: 0}\n"},
		{name: "declared, called in an extension of it", want: "x, y", src: "fun Pixel.both(a: String, b: String) { fire(a)\nfire(b) }\nclass V(val pixel: Pixel) { fun g() { pixel.both(\"x\", \"y\") } }", files: map[string]string{"P.kt": "interface Pixel { fun fire(n: String) }"}, config: "  - {method: fire, receivers: [pixel], name_arg: 0}\n"},
		{name: "declared, imported from a companion", want: "x", src: "import com.t.Tr.Companion.track\nimport com.t.Ev\nfun f() { track(Ev.x) }", files: map[string]string{"Tr.kt": "package com.t\nenum class Ev { x }\nclass Tr { companion object { fun track(e: Ev) { sink(e.name) } } }"}, config: "  - {name: Tr.track, name_arg: 0.name}\n"},
		{name: "declared, name in a property", want: "x", src: "enum class E(val key: String) { A(\"x\") }\nfun f() { Lib.log(E.A) }", config: "  - {name: Lib.log, name_arg: 0.key}\n"},
	}, rnNames)
}

func TestAndroidEventSites(t *testing.T) { // where the name is, not the helper
	runNative(t, project.Android, []nativeCase{
		{name: "helper", want: "x A.kt:3", files: map[string]string{"H.kt": ktSDK + "fun log(e: String) = AppStorys.trackEvents(event = e)", "A.kt": ktHead + "fun f() {\n  log(\"x\")\n}"}},
		{name: "method with the class's prefix", want: "home_x A.kt:4", files: map[string]string{"H.kt": ktSDK + "class Tracker(private val prefix: String) { fun log(e: String) = AppStorys.trackEvents(event = \"${prefix}_$e\") }", "A.kt": ktHead + "class VM { private val tracker = Tracker(\"home\")\nfun f() {\n  tracker.log(\"x\") } }"}},
		{name: "event object", want: "x A.kt:3", files: map[string]string{"H.kt": ktSDK + "class Event(val name: String) { fun send() { AppStorys.trackEvents(event = name) } }", "A.kt": ktHead + "fun f() {\n  val e = Event(\"x\")\n  e.send()\n}"}},
		{name: "constant in a block on a parameter", want: "x A.kt:4", src: "const val N = \"x\"\nfun f(v: View) { v.apply { AppStorys.trackEvents(event = N) } }\nfun g(a: View, b: View) { f(a)\nf(b) }"},
	}, eventLines)
	sites := nativeEvents(t, project.Android, nativeApp(t, project.Android, nativeCase{files: map[string]string{
		"H.kt": ktSDK + "object Analytics { fun log(e: String, p: Map<String, Any>) = AppStorys.trackEvents(event = e, metadata = p) }",
		"A.kt": ktHead + "class Cart { fun buy() { Analytics.log(\"Bought\", mapOf(\"sku\" to sku, \"qty\" to 1)) } }"}}))
	if len(sites) != 1 || sites[0].Enclosing != "Cart.buy" || sites[0].ResolvedFrom != "Analytics.log" || eventProps(sites) != "qty:number, sku:dynamic" {
		t.Errorf("got %+v", sites)
	}
}

func TestAndroidEventNameForms(t *testing.T) {
	send := func(expr string) string {
		return "\nfun f(on: Boolean, id: String) { AppStorys.trackEvents(event = " + expr + ") }"
	}
	strs := map[string]string{"app/src/main/res/values/strings.xml": "<resources>\n<string name=\"event_open\">it\\'s open</string>\n</resources>"}
	ev := "sealed class Ev(val name: String, val props: Map<String, Any> = emptyMap()) { object Open : Ev(\"open\")\ndata class Buy(val id: Int) : Ev(\"buy\", mapOf(\"id\" to id)) }\nfun log(e: Ev) = AppStorys.trackEvents(event = e.name, metadata = e.props)\n"
	runNative(t, project.Android, []nativeCase{
		{name: "const val", want: "x", src: "const val N = \"x\"" + send("N")},
		{name: "object constant", want: "x", src: "object Events { const val OPEN = \"x\" }" + send("Events.OPEN")},
		{name: "nested object constant", want: "x", src: "object Events { object Cart { const val OPEN = \"x\" } }" + send("Events.Cart.OPEN")},
		{name: "companion constant", want: "x", src: "class A { companion object { private const val OPEN = \"x\" }\nfun g() { AppStorys.trackEvents(event = OPEN) } }"},
		{name: "companion constant from outside", want: "x", src: "class A { companion object { const val OPEN = \"x\" } }" + send("A.OPEN")},
		{name: "imported constant", want: "x", src: "", files: map[string]string{"e/E.kt": "package com.e\nobject Events { const val OPEN = \"x\" }", "A.kt": ktHead + "import com.appversal.appstorys.AppStorys\nimport com.e.Events.OPEN" + send("OPEN")}},
		{name: "constant of a constant", want: "app_x", src: "const val P = \"app\"\nobject Events { const val OPEN = P + \"_x\" }" + send("Events.OPEN")},
		{name: "java constant", want: "x", src: "import com.app.Names" + send("Names.OPEN"), files: map[string]string{"Names.java": "package com.app;\npublic final class Names {\n  public static final String OPEN = \"x\";\n}"}},
		{name: "enum property", want: "x", src: "enum class E(val key: String) { OPEN(\"x\"), CLOSE(\"y\") }" + send("E.OPEN.key")},
		{name: "enum name", want: "OPEN", src: "enum class E { OPEN }" + send("E.OPEN.name")},
		{name: "enum name in lower case", want: "open_cart", src: "enum class E { OPEN_CART }" + send("E.OPEN_CART.name.lowercase()")},
		{name: "enum name through an interface", want: "OPEN", src: "interface I { val name: String; val key: String }\nenum class E : I { OPEN { override val key = \"no\" } }\nfun log(e: I) = AppStorys.trackEvents(event = e.name)\nfun g() { log(E.OPEN) }"},
		{name: "enum in an enum at runtime", want: "x, y", src: "enum class N(val value: String) { X(\"x\"), Y(\"y\"), Z(\"no\") }\nenum class A(val id: Int, val event: N) { ONE(1, N.X), TWO(2, N.Y) }\nclass V { fun g(a: A) { AppStorys.trackEvents(event = a.event.value) } }"},
		{name: "the app's own generic lookup", want: "x, y", src: "enum class R { A, B }\nval R.ev: String get() = when (this) { R.A -> \"x\"\nR.B -> \"y\" }\ninline fun <reified T : Enum<T>> valueOrNull(v: String?): T? { return try { enumValueOf<T>(v!!) } catch (e: Exception) { null } }\nclass F(val s: String?) { val role: R? get() = valueOrNull<R>(s) }\nclass V { fun g(f: F) { f.role?.let { AppStorys.trackEvents(event = it.ev) } } }"},
		{name: "made with less than the type says", want: "x, y, z", src: "enum class R(val ev: String) { A(\"x\"), B(\"y\") }\nclass F { var s: R? = null }\ndata class U(val f: F, val n: Int)\nclass V { fun g(u: U) { h(u.f.s?.let { it.ev } ?: \"z\") }\nprivate fun h(e: String) { AppStorys.trackEvents(event = e) } }\nclass M { fun make(l: List<Any>) = l.map { U(it.load(), 2) } }"},
		{name: "a null that a library fills in", want: "x, y, z", src: "enum class R(val ev: String) { A(\"x\"), B(\"y\") }\nclass F { @SerialName(\"r\") var s: R? = null }\nclass V { fun g(f: F) { AppStorys.trackEvents(event = f.s?.let { it.ev } ?: \"z\") } }"},
		{name: "a property set from outside", want: "x, y", src: "enum class N(val value: String) { X(\"x\"), Y(\"y\") }\nenum class A(val id: String, val ev: N) { ONE(\"1\", N.X), TWO(\"2\", N.Y) }\nclass C { var a = A.ONE }\nclass S(val c: C) { fun h() { c.a = A.TWO } }\nclass Other { var a = A.ONE }\nclass V { fun g(c: C) { AppStorys.trackEvents(event = c.a.ev.value) } }"},
		{name: "cast in an earlier statement", want: "x, y", src: "enum class N(val value: String) { X(\"x\"), Y(\"y\") }\nenum class A(val id: String, val ev: N) { ONE(\"1\", N.X), TWO(\"2\", N.Y) }\nclass G { private var on: ((Int, Enum<*>?) -> Unit)? = null\nprivate val table = mutableMapOf<Int, Enum<*>>()\nfun tap(i: Int) { on?.invoke(i, table[i]) }\nfun onChecked(l: ((id: Int, e: Enum<*>?) -> Unit)?) { on = l } }\nclass V(val g: G) { init { g.onChecked { _, a -> choose(a as A)\nAppStorys.trackEvents(event = a.ev.value) } } }"},
		{name: "enum of a with's receiver", want: "x, y", src: "enum class N(val value: String) { X(\"x\"), Y(\"y\") }\nenum class A(val id: String, val ev: N) { ONE(\"1\", N.X), TWO(\"2\", N.Y) }\ndata class C(val action: A, val n: Int)\nclass V { val ch = Channel<C>()\nfun go(c: C) = with(c) { log(action = action) }\nfun log(action: A) { AppStorys.trackEvents(event = action.ev.value) }\ninit { ch.consumeEach { go(it) } } }"},
		{name: "early return, then a when, then a let", want: "o, x, y", src: "enum class N(val value: String) { O(\"o\"), X(\"x\"), Y(\"y\") }\nsealed interface T { object A : T\nobject B : T }\nclass V { fun g(t: T, on: Boolean) { name(t, on)?.let { scope.launch { AppStorys.trackEvents(event = it.value) } } }\nprivate fun name(t: T, on: Boolean): N? {\nif (on) return N.O\nreturn when (t) { T.A -> N.X\nT.B -> N.Y\nelse -> null } } }"},
		{name: "prefix that goes with the event", want: "a_x, b_q", src: "interface I { val name: String; val pos: Boolean }\nenum class E : I { X, Y; override val pos = false }\nsealed class W : I { object Q : W() { override val name = \"q\" }\noverride val pos = true }\ninterface P { val ev: I }\nclass P1 : P { override val ev = E.X }\nclass P2 : P { override val ev = W.Q }\nfun log(e: I) { val name = e.name.lowercase()\nval prefix = if (e.pos) \"b_\" else \"a_\"\nAppStorys.trackEvents(event = prefix + name) }\nclass T(val p: P) { fun f() { log(p.ev) } }"},
		{name: "prefix of the object", want: "a_x, b_q", src: "interface I { val name: String; val pos: Boolean }\nenum class E : I { X, Y; override val pos = false }\nsealed class W : I { object Q : W() { override val name = \"q\" }\noverride val pos = true }\ninterface P { val ev: I }\nclass P1 : P { override val ev = E.X }\nclass P2 : P { override val ev = W.Q }\nfun I.send() { AppStorys.trackEvents(event = (if (pos) \"b_\" else \"a_\") + name.lowercase()) }\nclass T(val p: P) { fun f() { p.ev.send() } }"},
		{name: "one of several kinds through a channel", want: "X, q", src: "interface I { val name: String; val pos: Boolean }\nenum class E : I { X, Y; override val pos = false }\nsealed class W : I { object Q : W() { override val name = \"q\" }\noverride val pos = true }\ninterface P { val ev: I }\nclass P1 : P { override val ev = E.X }\nclass P2 : P { override val ev = W.Q }\nclass T(val p: P) { val queue = Channel<Pair<I, Int>>()\nsuspend fun run() { queue.consumeEach { (e, n) -> AppStorys.trackEvents(event = e.name) } }\nfun f() { queue.trySend(Pair(p.ev, 1)) } }"},
		{name: "destructured from a let or a run", want: "x, y, z", src: "enum class R { A, B }\nval R.ev get() = when (this) { R.A -> \"x\"\nR.B -> \"y\" }\ndata class P(var id: Int, var ev: String)\nclass F { var s: String? = null\nval role: R?\nget() = enumValueOfOrNull<R>(s) }\nclass V { fun g(f: F) { val p = f.role?.let { P(1, it.ev) } ?: run { P(2, \"z\") }\nh(p) }\nprivate fun h(p: P) { val (id, ev) = p\nsetOnClickListener { AppStorys.trackEvents(event = ev) } } }"},
		{name: "one implementation has none", want: "x", src: "interface P { val open: String }\nclass P1 : P { override val open: String get() = \"x\" }\nclass P2 : P { override val open: String get() = error(\"unreachable\") }\nclass V(val p: P) { fun g() { AppStorys.trackEvents(event = p.open) } }"},
		{name: "enum constants imported together", want: "x", files: map[string]string{"e/E.kt": "package com.e\nenum class E(val key: String) { OPEN(\"x\") }", "A.kt": ktHead + "import com.appversal.appstorys.AppStorys\nimport com.e.E.*\nfun f() { AppStorys.trackEvents(event = OPEN.key) }"}},
		{name: "Triple", want: "x, y", src: "fun f(a: String) { val (_, _, n) = when (a) { \"1\" -> Triple(1, 2, \"x\")\n\"2\" -> Triple(1, 2, \"y\")\nelse -> null } ?: return\nAppStorys.trackEvents(event = n) }"},
		{name: "more cases than one event has", want: "?", src: "enum class E(val key: String) { " + manyCases + " }\nclass V { fun g(e: E) { AppStorys.trackEvents(event = e.key) } }"},
		{name: "more event classes than one event has", want: "?", src: "sealed class E(val key: String)\n" + manyClasses + "class V { fun g(e: E) { AppStorys.trackEvents(event = e.key) } }"},
		{name: "enum property with a when", want: "a", src: "enum class E { A, B;\nval key: String get() = when (this) { A -> \"a\"; B -> \"b\" } }" + send("E.A.key")},
		{name: "enum through a helper", want: "x, y", src: "enum class E(val key: String) { OPEN(\"x\"), CLOSE(\"y\"), UNUSED(\"z\") }\nfun log(e: E) = AppStorys.trackEvents(event = e.key)\nfun g() { log(E.OPEN); log(E.CLOSE) }"},
		{name: "enum case that overrides", want: "x", src: "enum class E { OPEN { override val key = \"x\" }; abstract val key: String }" + send("E.OPEN.key")},
		{name: "enum value at runtime", want: "x, y", src: "enum class E(val key: String) { OPEN(\"x\"), CLOSE(\"y\") }\nclass V { fun g(e: E) { AppStorys.trackEvents(event = e.key) } }"},
		{name: "sealed class", want: "buy, open", src: ev + "fun g() { log(Ev.Open); log(Ev.Buy(3)) }"},
		{name: "sealed interface", want: "buy, open", src: "sealed interface Ev { val name: String\ndata object Open : Ev { override val name = \"open\" }\ndata class Buy(val id: Int) : Ev { override val name: String get() = \"buy\" } }\nfun log(e: Ev) = AppStorys.trackEvents(event = e.name)\nfun g() { log(Ev.Open); log(Ev.Buy(3)) }"},
		{name: "sealed class at runtime", want: "buy, open", src: ev + "class V { fun g(e: Ev) { log(e) } }"},
		{name: "data class event", want: "x", src: "data class Event(val type: String, val extras: List<String> = emptyList())\nfun log(e: Event) = AppStorys.trackEvents(event = e.type)\nfun g() { log(Event(type = \"x\")) }"},
		{name: "factory", want: "x", src: "data class Event(val type: String)\nobject Events { fun open(id: Int) = Event(\"x\") }\nfun log(e: Event) = AppStorys.trackEvents(event = e.type)\nfun g() { log(Events.open(1)) }"},
		{name: "factory with the name", want: "x", src: "data class Event(val type: String)\nfun mk(n: String) = Event(n)\nfun log(e: Event) = AppStorys.trackEvents(event = e.type)\nfun g() { log(mk(\"x\")) }"},
		{name: "destructured", want: "x", src: "data class Event(val type: String, val n: Int)\nfun log(e: Event) { val (type, n) = e\nAppStorys.trackEvents(event = type) }\nfun g() { log(Event(\"x\", 1)) }"},
		{name: "template", want: "shop_x", src: "const val N = \"x\"" + send("\"shop_$N\"")},
		{name: "template with an expression", want: "shop_x_1", src: "object E { const val N = \"x\" }" + send("\"shop_${E.N}_1\"")},
		{name: "template of a choice", want: "a_on, b_on", src: send("\"${if (on) \"a\" else \"b\"}_on\"")},
		{name: "template of a runtime value", want: "?", src: send("\"tab_$id\"")},
		{name: "joined", want: "shop_x", src: "const val N = \"x\"" + send("\"shop_\" + N")},
		{name: "raw string", want: "x", src: send("\"\"\"x\"\"\"")},
		{name: "escape", want: `a "b" $c`, src: send(`"a \"b\" \$c"`)},
		{name: "format", want: "tab_home", src: send(`"tab_%s".format("home")`)},
		{name: "String.format", want: "tab_home", src: send(`String.format("tab_%s", "home")`)},
		{name: "if", want: "a, b", src: send(`if (on) "a" else "b"`)},
		{name: "when", want: "a, b, c", src: send(`when (id) { "1" -> "a"; "2", "3" -> { "b" } else -> "c" }`)},
		{name: "one side at runtime", want: "?, x", src: send(`if (on) "x" else id`)},
		{name: "elvis", want: "?, x", src: "fun f(i: Intent) { AppStorys.trackEvents(event = i.action ?: \"x\") }"},
		{name: "a condition its caller settles", want: "close, xClose", src: "fun g(id: String? = null) = AppStorys.trackEvents(event = if (id != null) \"${id}Close\" else \"close\")\nfun h() { g(\"x\"); g() }"},
		{name: "local val", want: "x", src: "fun f() { val n = \"x\"\nAppStorys.trackEvents(event = n) }"},
		{name: "var in branches", want: "a, b", src: "fun f(on: Boolean) { val n: String\nif (on) { n = \"a\" } else { n = \"b\" }\nAppStorys.trackEvents(event = n) }"},
		{name: "var reassigned", want: "a, b", src: "fun f(on: Boolean) { var n = \"a\"\nif (on) n = \"b\"\nAppStorys.trackEvents(event = n) }"},
		{name: "function", want: "a, b", src: "fun n(on: Boolean): String { if (on) return \"a\"\nreturn \"b\" }" + send("n(on)")},
		{name: "function its caller settles", want: "a", src: "enum class T { A, B }\nfun n(t: T) = when (t) { T.A -> \"a\"; T.B -> \"b\" }\nfun f() { AppStorys.trackEvents(event = n(T.A)) }"},
		{name: "extension property", want: "a, b", src: "enum class T { A, B }\nval T.event: String get() = when (this) { T.A -> \"a\"; T.B -> \"b\" }\nfun f(t: T) { AppStorys.trackEvents(event = t.event) }"},
		{name: "list", want: "a, b", src: "fun f() { listOf(\"a\", \"b\").forEach { AppStorys.trackEvents(event = it) } }"},
		{name: "for", want: "a, b", src: "fun f() { for (n in listOf(\"a\", \"b\")) { AppStorys.trackEvents(event = n) } }"},
		{name: "list of objects", want: "a, b", src: "data class Tab(val title: Int, val event: String)\nval tabs = listOf(Tab(1, \"a\"), Tab(2, \"b\"))\n@Composable fun S() { tabs.forEach { tab -> Button(onClick = { AppStorys.trackEvents(event = tab.event) }) { } } }"},
		{name: "enum entries", want: "a, b", src: "enum class T(val event: String) { A(\"a\"), B(\"b\") }\n@Composable fun S() { T.entries.forEach { t -> Tab(onClick = { AppStorys.trackEvents(event = t.event) }) } }"},
		{name: "map", want: "a", src: "val M = mapOf(\"p\" to \"a\", \"q\" to \"b\")\nfun f() { AppStorys.trackEvents(event = M[\"p\"]!!) }"},
		{name: "map by a runtime key", want: "a, b", src: "val M = mapOf(\"p\" to \"a\", \"q\" to \"b\")\nfun f(k: String) { AppStorys.trackEvents(event = M.getValue(k)) }"},
		{name: "string resource", want: "it's open", src: "fun f(c: Context) { AppStorys.trackEvents(event = c.getString(R.string.event_open)) }", files: strs},
		{name: "string resource in a composable", want: "it's open", src: "@Composable fun S() { val n = stringResource(R.string.event_open)\nAppStorys.trackEvents(event = n) }", files: strs},
		{name: "let", want: "x", src: "fun f() { \"x\".let { AppStorys.trackEvents(event = it) } }"},
		{name: "abstract property", want: "cart_view, home_view", src: "abstract class Base : Fragment() { abstract val screen: String\nfun onResume() { AppStorys.trackEvents(event = \"${screen}_view\") } }\nclass Home : Base() { override val screen = \"home\" }\nclass Cart : Base() { override val screen = \"cart\" }"},
		{name: "class name", want: "Home", src: "class Home { fun f() { AppStorys.trackEvents(event = Home::class.java.simpleName) } }"},
		{name: "constant hidden by a parameter", want: "?", src: "const val N = \"no\"\nfun f(N: String) { AppStorys.trackEvents(event = N) }"},
	}, rnNames)
}

func TestAndroidEventProperties(t *testing.T) {
	send := func(expr string) string {
		return "\nfun f(on: Boolean, id: String, n: Int, v: Any) { AppStorys.trackEvents(event = \"x\", metadata = " + expr + ") }"
	}
	runNative(t, project.Android, []nativeCase{
		{name: "mapOf", want: "k:number", src: send(`mapOf("k" to 1)`)},
		{name: "third position", want: "k:number", src: `fun f() { AppStorys.trackEvents(null, "x", mapOf("k" to 1)) }`},
		{name: "type arguments", want: "k:number", src: send(`mapOf<String, Any>("k" to 1)`)},
		{name: "mutable and hash maps", want: "a:number, b:number", src: send(`mutableMapOf("a" to 1) + hashMapOf("b" to 1)`)},
		{name: "Pair", want: "k:number", src: send(`mapOf(Pair("k", 1))`)},
		{name: "types", want: "a:string, b:number, c:bool, d:bool, e:string, f:dynamic, g:string, h:number", src: send(`mapOf("a" to "t$v", "b" to -1, "c" to !on, "d" to (n == 1), "e" to if (on) "p" else "q", "f" to v, "g" to id, "h" to n)`)},
		{name: "constant key", want: "id:string", src: "object K { const val ID = \"id\" }" + send(`mapOf(K.ID to "a")`)},
		{name: "key only known at runtime", want: "[id]:number", src: send(`mapOf(id to 1)`)},
		{name: "variable", want: "k:number", src: "fun f() { val p = mapOf(\"k\" to 1)\nAppStorys.trackEvents(event = \"x\", metadata = p) }"},
		{name: "filled in later", want: "a:number, b:string, c:bool, d:number", src: "fun f(on: Boolean) { val p = mutableMapOf<String, Any>(\"a\" to 1)\np[\"b\"] = \"s\"\nif (on) p.put(\"c\", true)\np += \"d\" to 2\nAppStorys.trackEvents(event = \"x\", metadata = p) }"},
		{name: "buildMap", want: "a:number, b:string, c:number", src: send("buildMap { put(\"a\", 1)\nif (on) { this[\"b\"] = \"s\" }\nputAll(mapOf(\"c\" to 1)) }")},
		{name: "HashMap with apply", want: "a:number, b:number", src: send("HashMap<String, Any>().apply { put(\"a\", 1)\nthis[\"b\"] = 2 }")},
		{name: "plus", want: "a:number, b:string", src: "val base = mapOf(\"a\" to 1)" + send(`base + ("b" to "s")`)},
		{name: "choice", want: "a:number", src: send(`if (on) mapOf("a" to 1) else emptyMap()`)},
		{name: "elvis", want: "a:number", src: "fun log(p: Map<String, Any>?) { AppStorys.trackEvents(event = \"x\", metadata = p ?: emptyMap()) }\nfun f() { log(mapOf(\"a\" to 1)) }"},
		{name: "through a helper", want: "k:number, src:string", src: "fun log(e: String, p: Map<String, Any>) { AppStorys.trackEvents(event = e, metadata = p + (\"src\" to \"app\")) }\nfun f() { log(\"x\", mapOf(\"k\" to 1)) }"},
		{name: "vararg pairs", want: "a:number, b:string", src: "fun log(e: String, vararg p: Pair<String, Any>) { AppStorys.trackEvents(event = e, metadata = mapOf(*p)) }\nfun f() { log(\"x\", \"a\" to 1, \"b\" to \"s\") }"},
		{name: "vararg pairs, toMap", want: "a:number", src: "fun log(e: String, vararg p: Pair<String, Any>) { AppStorys.trackEvents(event = e, metadata = p.toMap()) }\nfun f() { log(\"x\", \"a\" to 1) }"},
		{name: "function", want: "a:number", src: "class Item(val id: Int) { fun toMap(): Map<String, Any> = mapOf(\"a\" to id) }\nfun f(i: Item) { AppStorys.trackEvents(event = \"x\", metadata = i.toMap()) }"},
		{name: "of an event object", want: "id:number", src: "sealed class Ev(val name: String, val props: Map<String, Any> = emptyMap()) { data class Buy(val id: Int) : Ev(\"x\", mapOf(\"id\" to id)) }\nfun log(e: Ev) = AppStorys.trackEvents(event = e.name, metadata = e.props)\nfun f() { log(Ev.Buy(3)) }"},
		{name: "list of parameters", want: "id:string", src: "data class Param(val key: String, val value: String)\ndata class Event(val type: String, val extras: List<Param>)\nfun log(e: Event) = AppStorys.trackEvents(event = e.type, metadata = e.extras.associate { it.key to it.value })\nfun f(v: String) { log(Event(\"x\", listOf(Param(\"id\", v)))) }"},
	}, eventProps)
}

func TestAndroidEventWarnings(t *testing.T) {
	lib := "package com.app\nimport com.appversal.appstorys.AppStorys\n"
	runNativeWarnings(t, project.Android, []nativeWarning{
		{"another platform's method", nativeCase{src: `fun f() { AppStorys.trackEvent("x") }`}, []string{"unknown-sdk-method A.kt:3", "trackEvents("}},
		{"iOS's method", nativeCase{src: `fun f() { AppStorys.triggerEvent("x") }`}, []string{"unknown-sdk-method A.kt:3"}},
		{"wrapper without that argument", nativeCase{src: `fun f() { log("x") }`, config: "  - {name: log, name_arg: 2}\n"}, []string{"dynamic-name A.kt:3", "no argument 2", "name_arg"}},
		{"nothing wrong", nativeCase{src: `fun f() { AppStorys.trackEvents("campaign", "x", mapOf("k" to 1)) }`}, nil},
		{"constant in a library", nativeCase{files: map[string]string{"A.kt": lib + "import com.acme.events.Names\nfun f() { AppStorys.trackEvents(event = Names.OPEN) }"}}, []string{"dynamic-name A.kt:4", "com.acme.events.Names", "source isn't in this project"}},
		{"event object of a library", nativeCase{files: map[string]string{"A.kt": lib + "import com.acme.Opened\nimport com.acme.Binding\nclass H(val b: Binding) { fun log(e: Any) = AppStorys.trackEvents(event = e.name)\nfun f() { Binding.make().apply { log(Opened(1)) } } }"}}, []string{"com.acme.Opened, whose source"}},
		{"value of a library isn't a missing name", nativeCase{files: map[string]string{"A.kt": lib + "import com.acme.pick\nfun f() { AppStorys.trackEvents(event = pick(1)) }"}}, []string{"computed at runtime"}},
		{"runtime value near a library's", nativeCase{files: map[string]string{"A.kt": lib + "import com.acme.Dispatchers\nfun f() { val n = run { use(Dispatchers.IO)\nread() }\nAppStorys.trackEvents(event = n) }"}}, []string{"computed at runtime"}},
		{"helper reached through a registry", nativeCase{
			files: map[string]string{
				"H.kt": lib + "class Tracker { fun track(e: String) { AppStorys.trackEvents(event = e) } }",
				"A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\ntracker.track(\"x\") }",
			}}, []string{"dynamic-name H.kt:3", "wrappers: [{method: track, receivers: [tracker], concept: event, name_arg: 0}]"}},
		{"helper with an event object", nativeCase{
			files: map[string]string{
				"H.kt": lib + "enum class E(val key: String) { OPEN(\"x\") }\nclass Tracker { fun track(e: E) { AppStorys.trackEvents(event = e.key) } }",
				"A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\ntracker.track(E.OPEN) }",
			}}, []string{"wrappers: [{method: track, receivers: [tracker], concept: event, name_arg: 0.key}]"}},
		{"helper never called", nativeCase{src: "fun log(e: String) { AppStorys.trackEvents(event = e) }"}, []string{"no call of log was found"}},
		{"call in a Java file", nativeCase{files: map[string]string{"B.java": "package com.app;\nimport com.appversal.appstorys.AppStorys;\nclass B { void f() {\n  AppStorys.INSTANCE.trackEvents(null, \"x\", null);\n} }"}}, []string{"dynamic-name B.java:4", "Java"}},
	})
}

// What a helper's hint says to add makes its events readable.
func TestAndroidUnreadHelperStatus(t *testing.T) {
	tc := nativeCase{files: map[string]string{
		"H.kt": ktSDK + "enum class E(val key: String) { OPEN(\"x\") }\nclass Tracker { fun track(e: E) { AppStorys.trackEvents(event = e.key) } }",
		"A.kt": ktHead + "fun f() { val tracker = Registry.find(\"t\")\ntracker.track(E.OPEN) }",
	}}
	entry := "{method: track, receivers: [tracker], concept: event, name_arg: 0.key}"
	if c := eventsUnread(t, nativeApp(t, project.Android, tc)); c.Status != CheckWarn || !strings.Contains(c.Manual, entry) {
		t.Errorf("check = %+v", c)
	}
	tc.config = "  - " + entry + "\n"
	app := nativeApp(t, project.Android, tc)
	if got := rnNames(nativeEvents(t, project.Android, app)); got != "x" {
		t.Errorf("events = %q", got)
	}
	if c := eventsUnread(t, app); c.Status != CheckPass {
		t.Errorf("check = %+v", c)
	}
}

// More values than an event's name plausibly has.
var manyCases, manyClasses = func() (cases, classes string) {
	for i := range 60 {
		cases += fmt.Sprintf("A%d(\"e%d\"), ", i, i)
		classes += fmt.Sprintf("object A%d : E(\"e%d\")\n", i, i)
	}
	return cases, classes
}()
