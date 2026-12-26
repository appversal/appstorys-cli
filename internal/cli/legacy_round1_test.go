package cli

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/patch"
	"github.com/appversal/appstorys-cli/internal/rules"
)

func rnCall504(call string) map[string]string {
	return legacyRN(rnDep("5.0.4"), rnSDKImport+"import {ACCOUNT_ID, APP_ID, APP_ID_PROD, ACCOUNT_ID_PROD, DEV_APP_ID, Config, Keys, KEY, K, uid, user, appId, accountId, keyFor, keys, getApiKey, getEnvVars, dev} from './config';\n", call)
}

func flutterCall504(call string) map[string]string {
	return legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, call)
}

// A key that is looked up by an app id is a key.
func TestKeyByAppIDIsNotAnOlderCall(t *testing.T) {
	both := []string{
		`Config.keyFor(appId), user.accountId`,
		`getApiKey(appId), user.accountId`,
		`keys[appId], user.accountId`,
		`keyFor(APP_ID), accountId`,
		`keyFor(lower(appId), 1), accountId`,
		`appId == 'x' ? KEY : K, user.accountId`,
		`user.accountId == null ? KEY : K, appId`,
		`getApiKey('app_id'), user.accountId`,
		`keys[appId].value, user.accountId`,
		`KEY /* not the appId */, accountId`,
		`Config.keyFor(appId) ?? KEY, user.accountId`,
		`appId.key, user.accountId`,
		`resolve('prod', appId), user.accountId`,
		`resolve(pick(appId), 'prod'), user.accountId`,
	}
	calls := map[string]map[string]string{}
	for _, a := range both {
		calls["rn "+a] = rnCall504("AppStorys.initialize(" + a + ");")
		calls["flutter "+a] = flutterCall504("AppStorys.initialize(" + a + ");")
	}
	for _, a := range []string{"keys?.[appId], user.accountId", "process.env[`KEY_${appId}`], user.accountId", "keyFor<string>(appId), user.accountId", "resolve({appId, env: 'prod'}), user.accountId", "appId === 'x' ? KEY : K, user.accountId"} {
		calls["rn "+a] = rnCall504("AppStorys.initialize(" + a + ");")
	}
	calls["flutter interpolated"] = flutterCall504("AppStorys.initialize(env['KEY_$appId'], user.accountId);")
	for name, files := range calls {
		t.Run(name, func(t *testing.T) {
			report, _ := runStatusJSON(t, writeFiles(t, files))
			if c := findCheck(report, "init.arguments"); c == nil || c.Status != CheckPass {
				t.Errorf("init.arguments = %+v", c)
			}
			if c := findCheck(report, "init.key"); c == nil || !strings.Contains(c.Title, "API key") {
				t.Errorf("init.key = %+v", c)
			}
		})
	}
}

// Ids stay ids however they are read. The call fails, and init.key adds nothing.
func TestIDsHoweverReadAreAnOlderCall(t *testing.T) {
	calls := map[string]map[string]string{}
	for _, a := range []string{
		"APP_ID, ACCOUNT_ID",
		"Config.get('APP_ID'), Config.get('ACCOUNT_ID')",
		"process.env['APP_ID']!, process.env['ACCOUNT_ID']!",
		"process.env.APP_ID ?? '', process.env.ACCOUNT_ID ?? ''",
		"String(APP_ID), String(ACCOUNT_ID)",
		"`${APP_ID}`, `${ACCOUNT_ID}`",
		"Keys.APP_ID, Keys.ACCOUNT_ID",
		"getEnvVars().appId, getEnvVars().accountId",
		"Config.APP_ID_PROD, Config.ACCOUNT_ID_PROD",
		"Config.APP_ID_STAGING.trim(), Config.ACCOUNT_ID_STAGING.trim()",
		"dev ? DEV_APP_ID : APP_ID, ACCOUNT_ID",
		"String(Config.get('APP_ID', 'x')), String(ACCOUNT_ID)",
		"Config.get<string>('APP_ID'), Config.get<string>('ACCOUNT_ID')",
		"'secret-1', 'secret-2', uid",
	} {
		calls["rn "+a] = rnCall504("AppStorys.initialize(" + a + ");")
	}
	for _, a := range []string{
		"APP_ID, ACCOUNT_ID, uid",
		"const String.fromEnvironment('APP_ID'), const String.fromEnvironment('ACCOUNT_ID'), uid",
		"dotenv.env['APP_ID']!, dotenv.env['ACCOUNT_ID']!, uid",
		"'$APP_ID', '${Env.ACCOUNT_ID}', uid",
		"kDebugMode ? devAppId : appId, accountId, uid",
		"Env.appIdProd, Env.accountIdProd, uid",
		"Env.APP_ID_PROD, Env.ACCOUNT_ID_PROD, uid",
		"'secret-1', 'secret-2', 'u'",
	} {
		calls["flutter "+a] = flutterCall504("AppStorys.initialize(" + a + ");")
	}
	for name, files := range calls {
		t.Run(name, func(t *testing.T) {
			report, _ := runStatusJSON(t, writeFiles(t, files))
			if c := findCheck(report, "init.arguments"); c == nil || c.Status != CheckFail || strings.Contains(c.Reason, "secret-") {
				t.Errorf("init.arguments = %+v", c)
			}
			if c := findCheck(report, "init.key"); c != nil {
				t.Errorf("init.key = %+v beside a failed older call", c)
			}
		})
	}
}

// More ways Android apps read the ids, and the same shapes around a key.
func TestAndroidIDReads(t *testing.T) {
	for call, want := range map[string]string{
		`this, if (BuildConfig.DEBUG) DEV_APP_ID else APP_ID, ACCOUNT_ID`:                                CheckWarn,
		`this, if (isDev()) { DEV_APP_ID } else { APP_ID }, if (isDev()) DEV_ACCOUNT_ID else ACCOUNT_ID`: CheckWarn,
		`this, BuildConfig.APP_ID_PROD, BuildConfig.ACCOUNT_ID_STAGING`:                                  CheckWarn,
		`this, BuildConfig.APP_ID.ifEmpty { error("x") }, BuildConfig.ACCOUNT_ID.trim().lowercase()`:     CheckWarn,
		`this, Config.get<String>("app_id"), Config.get<String>("account_id")`:                           CheckWarn,
		`this, if (BuildConfig.DEBUG) DEV else PROD, accountId, appId`:                                   CheckPass,
		`this, if (accountId == PARTNER) KEY_A else KEY_B, appId`:                                        CheckPass,
		`this, if (BuildConfig.DEBUG) DEV_KEY else APP_ID, session.accountId`:                            CheckPass,
		`this, BuildConfig.APP_ID_KEY, session.accountId`:                                                CheckPass,
		`this, BuildConfig.X.also { check(appId) }, accountId`:                                           CheckPass,
		`customer = session.accountId, credential = BuildConfig.APP_ID`:                                  CheckPass,
		`user = session.accountId, credential = BuildConfig.APP_ID`:                                      CheckPass,
	} {
		t.Run(call, func(t *testing.T) {
			c := legacyCheck(t, legacyAndroid(androidDep, androidImport, "AppStorys.initialize("+call+")"), "init.arguments")
			if c == nil || c.Status != want {
				t.Errorf("init.arguments = %+v, want %s", c, want)
			}
		})
	}
}

const javaApp = "package com.app;\nimport com.appversal.appstorys.AppStorys;\npublic class App extends android.app.Application {\n  public void onCreate() {\n    super.onCreate();\n    // AppStorys.INSTANCE.initialize(this, \"commented\");\n    INIT\n  }\n}\n"

func legacyJava(init string) map[string]string {
	files := legacyAndroid(androidDep, "", "")
	delete(files, "app/src/main/java/com/app/App.kt")
	files["app/src/main/java/com/app/App.java"] = strings.Replace(javaApp, "INIT", init, 1)
	return files
}

// addedInit are the lines of a preview that add an init call.
func addedInit(out string) (lines []string) {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "+") && (strings.Contains(l, "AppStorys.initialize(") || strings.Contains(l, ".appstorys(")) {
			lines = append(lines, l)
		}
	}
	return lines
}

// An init call that the scanner can't read is still one: nothing adds a second,
// and the place is named.
func TestInitCallTheScannerMisses(t *testing.T) {
	ios := legacyIOS("5.0.6", iosSDKImport, `AppStorys.current.initialize(apiKey: k, userID: "u")`)
	flutter := legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, "AppStorys().initialize(KEY, uid);")
	rn := legacyRN(rnDep("5.0.4"), rnSDKImport, "require('./sdk').default.AppStorys.initialize(KEY, uid);")
	for name, tc := range map[string]struct {
		files map[string]string
		place string
	}{
		"java":              {legacyJava("AppStorys.INSTANCE.initialize(this, KEY);"), "app/src/main/java/com/app/App.java:7"},
		"java, over lines":  {legacyJava("AppStorys.INSTANCE\n      .initialize(\n        KEY);"), "app/src/main/java/com/app/App.java:7"},
		"kotlin, in run":    {legacyAndroid(androidDep, androidImport, `run { AppStorys.sdk().run { initialize(KEY) } }`), "app/src/main/java/com/app/App.kt:6"},
		"flutter, instance": {flutter, "lib/main.dart:4"},
		"rn, instance":      {rn, "App.tsx:5"},
		"ios, in with":      {ios, "Sources/A/App.swift:5"},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeFiles(t, tc.files)
			for _, cmd := range []string{"init", "setup"} {
				out := runRootCmd(t, root, cmd)
				if added := addedInit(out); len(added) > 0 || !strings.Contains(out, tc.place) {
					t.Errorf("%s adds %q, or doesn't name %s:\n%s", cmd, added, tc.place, out)
				}
			}
			report, _ := runStatusJSON(t, root)
			if c := findCheck(report, "init.present"); c == nil || c.Status != CheckUnknown || !strings.Contains(c.Reason, tc.place) || c.Next != "" {
				t.Errorf("init.present = %+v, want unknown, naming %s", c, tc.place)
			}
		})
	}
}

// Text that only looks like a call isn't one.
func TestNoInitCallInCommentsStringsOrOtherSDKs(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"java comment":    legacyJava(""),
		"kotlin comment":  legacyAndroid(androidDep, androidImport, "/* AppStorys().initialize(K) /* nested */ AppStorys().initialize(K) */"),
		"kotlin string":   legacyAndroid(androidDep, androidImport, `log("AppStorys().initialize(K)")`),
		"another SDK":     legacyAndroid(androidDep, androidImport, "AppStorys.trackScreen(\"x\")\n    Other.initialize(this)"),
		"flutter comment": legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, "// AppStorys().initialize(K);"),
		"flutter string":  legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, "print('''\nAppStorys().initialize(K);''');"),
		"rn comment":      legacyRN(rnDep("5.0.4"), rnSDKImport, "// AppStorys.getInstance().initialize(K);"),
		"ios string":      legacyIOS("5.0.6", iosSDKImport, `print(#"AppStorys.current.initialize(K)"#)`),
	} {
		t.Run(name, func(t *testing.T) {
			if c := legacyCheck(t, files, "init.present"); c == nil || c.Status != CheckFail || strings.Contains(c.Reason, "looks like one") {
				t.Errorf("init.present = %+v", c)
			}
			if out := runInit(t, files); name != "java comment" && len(addedInit(out)) == 0 {
				t.Errorf("init adds no call:\n%s", out)
			}
		})
	}
}

func TestFlutterInitThroughAnImportPrefix(t *testing.T) {
	prefixed := func(call string) map[string]string {
		files := legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, call)
		files["lib/main.dart"] = strings.Replace(files["lib/main.dart"], flutterURI+"';", flutterURI+"' as sdk;", 1)
		return files
	}
	files := prefixed("await sdk.AppStorys.initialize(KEY, uid);")
	report, _ := runStatusJSON(t, writeFiles(t, files))
	for _, id := range []string{"init.present", "init.single", "init.arguments", "sdk.import"} {
		wantStatus(t, report, id, CheckPass)
	}
	if out := runInit(t, files); len(addedInit(out)) > 0 {
		t.Errorf("init adds a second call:\n%s", out)
	}
	if c := legacyCheck(t, prefixed("sdk.AppStorys.initialize(APP_ID, ACCOUNT_ID, uid);"), "init.arguments"); c.Status != CheckFail {
		t.Errorf("init.arguments = %+v", c)
	}
}

// An application element has one name.
func TestAndroidManifestNameIsNeverAddedTwice(t *testing.T) {
	library := legacyAndroid(androidDep, "", "")
	delete(library, "app/src/main/java/com/app/App.kt")
	library["app/src/main/AndroidManifest.xml"] = strings.Replace(library["app/src/main/AndroidManifest.xml"], ".App", "androidx.multidex.MultiDexApplication", 1)
	base := legacyAndroid(androidDep, "", "")
	base["app/src/main/java/com/app/App.kt"] = "package com.app\nclass App : BaseApp() {\n}\n"
	other := legacyAndroid(androidDep, "", "")
	other["app/src/main/AndroidManifest.xml"] = strings.Replace(other["app/src/main/AndroidManifest.xml"], ".App", ".Shop", 1)
	other["app/src/main/java/com/app/Shop.java"] = "package com.app;\npublic class Shop extends android.app.Application {}\n"
	elsewhere := legacyAndroid(androidDep, "", "")
	elsewhere["app/src/main/java/com/app/App.kt"] = "package com.app\n" + androidImport + "class Main : Activity() { override fun onCreate() { AppStorys.initialize(token = K) } }\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"java":                      {legacyJava(""), "app/src/main/java/com/app/App.java"},
		"a library's class":         {library, "androidx.multidex.MultiDexApplication"},
		"a base class of the app's": {base, "app/src/main/java/com/app/App.kt"},
		"beside another class":      {other, "app/src/main/java/com/app/Shop.java"},
		"a call elsewhere":          {elsewhere, ""},
	} {
		t.Run(name, func(t *testing.T) {
			out := runInit(t, tc.files)
			if strings.Contains(out, "+++ b/app/src/main/AndroidManifest.xml") || strings.Contains(out, "App.kt\n@@ -0,0") {
				t.Errorf("init edits the manifest, or adds a class:\n%s", out)
			}
			if tc.want != "" && (!strings.Contains(out, tc.want) || !strings.Contains(out, "AppStorys.initialize(token = ") || strings.Contains(out, "already exists")) {
				t.Errorf("init doesn't say to add the call to %s:\n%s", tc.want, out)
			}
		})
	}
}

// Beside an older call, init says so, and leaves out what would only feed the
// call that is still to be written.
func TestAndroidInitBesideAnOlderCall(t *testing.T) {
	gradle := "plugins { id(\"com.android.application\") }\nandroid {\n    namespace = \"com.app\"\n    defaultConfig {\n    }\n}\ndependencies {\n    " + androidDep + "\n}\n"
	kotlin := func(call string) map[string]string {
		files := legacyAndroid(androidDep, androidImport, call)
		files["app/build.gradle.kts"] = gradle
		return files
	}
	java := legacyJava("AppStorys.INSTANCE.initialize(this, BuildConfig.APP_ID, BuildConfig.ACCOUNT_ID);")
	java["app/build.gradle.kts"] = gradle
	for name, files := range map[string]map[string]string{
		"kotlin":   kotlin("AppStorys.initialize(this, APP_ID, ACCOUNT_ID)"),
		"labelled": kotlin(`AppStorys.initialize(this, appId = "secret-1", accountId = "secret-2")`),
		"java":     java,
	} {
		for _, cmd := range []string{"init", "setup"} {
			out := runRootCmd(t, writeFiles(t, files), cmd)
			if n := strings.Count(out, "looks like an older SDK's"); n != 1 || !strings.Contains(out, "a single API key") || strings.Contains(out, "secret-") {
				t.Errorf("%s, %s: %d lines about the call:\n%s", name, cmd, n, out)
			}
			if strings.Contains(out, "APPSTORYS_API_TOKEN\\\"") || strings.Contains(out, "+        buildConfigField") || strings.Contains(out, "buildConfig = true") {
				t.Errorf("%s, %s: the key is wired beside it:\n%s", name, cmd, out)
			}
		}
	}
	if out := runInit(t, kotlin("AppStorys.initialize(token = K)")); strings.Contains(out, "older SDK") || !strings.Contains(out, "+        buildConfigField") {
		t.Errorf("a current call:\n%s", out)
	}
}

// The preview shows the lines around an edit, and an init call there may have the
// key or the ids in it.
func TestPreviewHidesInitLiterals(t *testing.T) {
	const at = "\n// here\n"
	for name, tc := range map[string]struct{ file, src, want string }{
		"kotlin":              {"A.kt", `AppStorys.initialize(this, appId = "secret-1", accountId = "secret-2")`, `AppStorys.initialize(this, appId = "***", accountId = "***")`},
		"kotlin, default":     {"A.kt", `AppStorys.initialize(token = BuildConfig.K ?: "secret-1")`, `AppStorys.initialize(token = BuildConfig.K ?: "***")`},
		"kotlin, over lines":  {"A.kt", "AppStorys\n  .initialize(\n    \"secret-1\", // \"secret-2\"\n    \"\"\"secret-3\nsecret-4\"\"\",\n  )", "AppStorys\n  .initialize(\n    \"***\", // \"***\"\n    \"\"\"***\n***\"\"\",\n  )"},
		"kotlin, brackets":    {"A.kt", `AppStorys.initialize("secret-1)", f("secret-2("), "secret-3"); log("x")`, `AppStorys.initialize("***", f("***"), "***"); log("x")`},
		"kotlin, escapes":     {"A.kt", `AppStorys.initialize("a\"secret-1", K); log("x")`, `AppStorys.initialize("***", K); log("x")`},
		"kotlin, template":    {"A.kt", `AppStorys.initialize("secret-1$x-secret-2${y("secret-3")}", K)`, `AppStorys.initialize("***$x***${y("***")}", K)`},
		"kotlin, names":       {"A.kt", `AppStorys.initialize(getString(R.string.app_id), System.getenv("APP_ID") ?: "", prefs.getString("account_id", "secret-1"))`, `AppStorys.initialize(getString(R.string.app_id), System.getenv("APP_ID") ?: "", prefs.getString("account_id", "***"))`},
		"kotlin, alias":       {"A.kt", "import com.appversal.appstorys.AppStorys as Sdk\nSdk.initialize(\"secret-1\")", "import com.appversal.appstorys.AppStorys as Sdk\nSdk.initialize(\"***\")"},
		"kotlin, a variable":  {"A.kt", "val sdk = AppStorys.getInstance()\nsdk.initialize(\"secret-1\")", "val sdk = AppStorys.getInstance()\nsdk.initialize(\"***\")"},
		"kotlin, in apply":    {"A.kt", `AppStorys.apply { initialize("secret-1") }`, `AppStorys.apply { initialize("***") }`},
		"kotlin, older name":  {"A.kt", `AppStorys.getInstance("secret-0").setup(this, "secret-1")`, `AppStorys.getInstance("***").setup(this, "***")`},
		"kotlin, unfinished":  {"A.kt", `AppStorys.initialize(this, appId = "secret-1, accountId = "secret-2")`, ""},
		"other calls":         {"A.kt", `AppStorys.trackScreen("Home"); Other.initialize("x")`, `AppStorys.trackScreen("Home"); Other.initialize("x")`},
		"java":                {"A.java", `AppStorys.INSTANCE.initialize(this, "secret-1", 'c');`, `AppStorys.INSTANCE.initialize(this, "***", '***');`},
		"flutter":             {"a.dart", "sdk.AppStorys.initialize('secret-1', r'secret-2', '''secret-3\nsecret-4''', \"\");", "sdk.AppStorys.initialize('***', r'***', '''***\n***''', \"\");"},
		"flutter, names":      {"a.dart", "AppStorys.initialize(const String.fromEnvironment('APP_ID', defaultValue: 'secret-1'), dotenv.env['ACCOUNT_ID']!, '$uid');", "AppStorys.initialize(const String.fromEnvironment('APP_ID', defaultValue: '***'), dotenv.env['ACCOUNT_ID']!, '$uid');"},
		"rn":                  {"a.tsx", "<Text>Don't</Text>\nAppStorys.initialize('secret-1', `secret-2${x}`, {id: \"secret-3\"});", "<Text>Don't</Text>\nAppStorys.initialize('***', `***${x}`, {id: \"***\"});"},
		"rn, names":           {"a.tsx", "AppStorys.initialize(process.env['APP_ID'] ?? 'secret-1', Config.get('ACCOUNT_ID'), ['secret-2']);", "AppStorys.initialize(process.env['APP_ID'] ?? '***', Config.get('ACCOUNT_ID'), ['***']);"},
		"rn, a key looked up": {"a.tsx", "AppStorys.initialize(decrypt('secret-1'));", "AppStorys.initialize(decrypt('***'));"},
		"ios":                 {"a.swift", `AppStorys.initialize(accountID: "secret-1", appID: #"secret-2"#, userID: "")`, `AppStorys.initialize(accountID: "***", appID: #"***"#, userID: "")`},
		"ios, async":          {"a.swift", `await AppStorys.shared.appstorys(accountID: "secret-1", appID: "secret-2\(x)", userID: u)`, `await AppStorys.shared.appstorys(accountID: "***", appID: "***\(x)", userID: u)`},
		"ios, over lines":     {"a.swift", "AppStorys.initialize(accountID: \"\"\"\n  secret-1\n  \"\"\", appID: B)", "AppStorys.initialize(accountID: \"\"\"\n***\n  \"\"\", appID: B)"},
		"ios, names":          {"a.swift", `AppStorys.initialize(apiKey: (Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String) ?? "secret-1", userID: u)`, `AppStorys.initialize(apiKey: (Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String) ?? "***", userID: u)`},
	} {
		t.Run(name, func(t *testing.T) {
			src := []byte("a\n" + tc.src + at + "z\n")
			snippet := "\n  AppStorys.initialize(\"added\")"
			insert := strings.Index(string(src), "// here") + len("// here")
			// One edit before the call, too: positions after it still fit.
			out := renderDiff(testApp(t, ""), tc.file, []patch.Edit{
				{File: tc.file, InsertAt: 0, Snippet: "first\n"}, {File: tc.file, InsertAt: insert, Snippet: snippet},
			}, src)
			if strings.Contains(out, "secret-") {
				t.Errorf("a literal is shown:\n%s", out)
			}
			for _, want := range []string{"+first\n", " // here\n+  AppStorys.initialize(\"added\")\n z\n"} {
				if !strings.Contains(out, want) {
					t.Errorf("no %q in:\n%s", want, out)
				}
			}
			if tc.want == "" {
				return
			}
			shown := strings.ReplaceAll(tc.want, "\n", "\n ")
			for _, l := range strings.Split(shown, "\n") {
				if strings.Count(tc.want, "\n") < 4 && !strings.Contains(out, l) {
					t.Errorf("no %q in:\n%s", l, out)
				}
			}
		})
	}
}

// Every command that prints a diff hides them, and what --apply writes is what
// it always wrote.
func TestCommandsHideInitLiterals(t *testing.T) {
	ios := legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: "secret-1", userID: "secret-2")`)
	unknown := legacyAndroid(androidDep, androidImport, `AppStorys.setup(this, "secret-1", "secret-2")`)
	for name, tc := range map[string]struct {
		files map[string]string
		cmd   []string
		file  string
	}{
		"setup, ios":         {ios, []string{"setup"}, "Sources/A/App.swift"},
		"integrate, ios":     {ios, []string{"integrate", "--diff"}, "Sources/A/App.swift"},
		"init, android":      {unknown, []string{"init"}, "app/src/main/java/com/app/App.kt"},
		"placement, flutter": {flutterCall504("AppStorys.initialize('secret-1', uid);\n  final a = [\n  ];"), []string{"integrate", "placement", "--kind", "stories", "--at", "lib/main.dart:6"}, "lib/main.dart"},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeFiles(t, tc.files)
			out := runRootCmd(t, root, tc.cmd...)
			if strings.Contains(out, "secret-") || !strings.Contains(out, `"***"`) && !strings.Contains(out, "'***'") {
				t.Errorf("the preview:\n%s", out)
			}
			gitInitCommit(t, root)
			args := append([]string{}, tc.cmd...)
			if args[len(args)-1] == "--diff" {
				args = args[:len(args)-1]
			}
			if tc.cmd[0] == "setup" {
				args = append(args, "--build=false")
			}
			runRootCmd(t, root, append(args, "--apply")...)
			data, err := os.ReadFile(filepath.Join(root, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			before := strings.Split(tc.files[tc.file], "\n")
			after := string(data)
			if strings.Contains(after, "***") || after == tc.files[tc.file] {
				t.Errorf("written:\n%s", after)
			}
			for _, l := range before {
				if strings.Contains(l, "secret-") && !strings.Contains(after, l) {
					t.Errorf("the line %q changed:\n%s", l, after)
				}
			}
		})
	}
}

// The entry a sweep lead prints has one name_arg too.
func TestSweepEntrySaysItLeavesAnEventOut(t *testing.T) {
	service := func(track string) map[string]string {
		return map[string]string{
			"src/service.ts": rnSDK + "export class Service {\n" + track + "\n}\nlet made;\nexport const getService = () => { if (!made) { made = new Service(); } return made; };\nexport const shared = new Service();\n",
			"src/a.ts":       "import { getService, shared } from './service';\nshared.track('a', 'b'); getService().track('c', 'd');",
		}
	}
	for name, tc := range map[string]struct {
		track string
		want  bool
	}{
		"two arguments":            {"track(e, g) { AppStorys.trackEvent(e); AppStorys.trackEvent(g); }", true},
		"with properties":          {"track(e, g, p) { AppStorys.trackEvent(e, undefined, p); AppStorys.trackEvent(g, undefined, p); }", true},
		"two properties of one":    {"track(o) { AppStorys.trackEvent(o.event); AppStorys.trackEvent(o.other); }", true},
		"one argument":             {"track(e, g) { AppStorys.trackEvent(e); AppStorys.trackEvent(e, undefined, { g }); }", false},
		"one argument, by another": {"track(e, g) { const n = e; AppStorys.trackEvent(n); AppStorys.trackEvent(e); }", false},
	} {
		t.Run(name, func(t *testing.T) {
			files := service(tc.track)
			if name == "two properties of one" {
				files["src/a.ts"] = "import { getService, shared } from './service';\nshared.track({ event: 'a', other: 'b' }); getService().track({ event: 'c', other: 'd' });"
			}
			leads := sweepLeads(t, rnApp(t, files))
			if len(leads) != 1 {
				t.Fatalf("leads = %+v", leads)
			}
			if got := strings.Contains(leads[0].Fix, "the helper also sends an event named by another argument"); got != tc.want {
				t.Errorf("says it = %v, want %v: %s", got, tc.want, leads[0].Fix)
			}
		})
	}
}

func TestRunErrorsHideIDs(t *testing.T) {
	for _, said := range []string{
		`no account with account id: made-up`, `accountId=made-up is unknown`, `bad app_id "made-up"`, `{"appId":"made-up"}`, `APPSTORYS_APP_ID = made-up`, `account ID 'made-up' not found`,
	} {
		if got := hideSecrets(said); strings.Contains(got, "made-up") || !strings.Contains(got, "<hidden>") {
			t.Errorf("%s -> %s", said, got)
		}
	}
	const plain = "the app id is missing, or the account id was revoked"
	if got := hideSecrets(plain); got != plain {
		t.Errorf("%s", got)
	}
}

// What the older call's ids are said to need is about ids, on Android and after
// a run on iOS.
func TestOlderCallWording(t *testing.T) {
	c := legacyCheck(t, legacyAndroid(androidDep, androidImport, "AppStorys.initialize(this, APP_ID, ACCOUNT_ID)"), "init.key")
	if c == nil || !strings.Contains(c.Manual, "sets the ids the init call reads") || strings.Contains(c.Manual, "APPSTORYS_API_TOKEN") {
		t.Errorf("init.key = %+v", c)
	}
	var b strings.Builder
	runResult{State: runOK}.write(&b)
	if !strings.Contains(b.String(), "whether every configuration has what the init call reads is yours to confirm") {
		t.Errorf("%s", b.String())
	}
}

// The xcconfig that init wires holds a key, not ids, whatever the file with the
// older call says.
func TestIOSIDsAreNotTheWiredKey(t *testing.T) {
	files := legacyIOS("5.0.0", iosSDKImport, `AppStorys.initialize(accountID: Secrets.ACCOUNT_ID, appID: Secrets.APP_ID, userID: u)`)
	files["Sources/A/App.swift"] += "// " + iosPlistKey + "\n"
	files["A.xcodeproj/project.pbxproj"] = "// !$*UTF8*$!\n{\n}\n"
	files[iosXcconfigName] = ""
	root := writeFiles(t, files)
	if iosWiredXcconfig(root) == "" {
		t.Fatal("the xcconfig isn't seen")
	}
	c := findCheck(mustStatus(t, root), "init.key")
	if c == nil || strings.Contains(c.Manual, "xcconfig") || !strings.Contains(c.Manual, "the ids") {
		t.Errorf("init.key = %+v", c)
	}
	maps.Copy(files, map[string]string{"Sources/A/App.swift": strings.Replace(legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: u)`)["Sources/A/App.swift"], "@main", "// "+iosPlistKey+"\n@main", 1)})
	files["Package.swift"] = legacyIOS("5.0.6", "", "")["Package.swift"]
	if c := findCheck(mustStatus(t, writeFiles(t, files)), "init.key"); c == nil || !strings.Contains(c.Manual, "xcconfig") {
		t.Errorf("with a key, init.key = %+v", c)
	}
}

func mustStatus(t *testing.T, root string) StatusReport {
	t.Helper()
	report, _ := runStatusJSON(t, root)
	return report
}

// The Kotlin parser misses some classes: the step still names the file.
func TestApplicationClassStepNamesAFileTheParserMissed(t *testing.T) {
	files := legacyAndroid(androidDep, "", "")
	files["app/src/main/java/com/app/App.kt"] = "package com.app\n// class App\nopen class App : Application()\n"
	files["app/src/main/java/com/app/Other.java"] = "class AppOther {}\n"
	got, err := applicationClassStep(testApp(t, writeFiles(t, files)), ".App", nil, "K")
	if err != nil || !strings.Contains(got, "app/src/main/java/com/app/App.kt:3") {
		t.Errorf("%s, %v", got, err)
	}
}

// lint and validate say what status says of a call the CLI can't read.
func TestLintAndAnInitCallTheScannerMisses(t *testing.T) {
	java := legacyJava("AppStorys.INSTANCE.initialize(KEY);")
	const place = "app/src/main/java/com/app/App.java"
	rule := func(severity string) map[string]string {
		files := maps.Clone(java)
		files[".appstorys-cli.yaml"] = "rules:\n  init-missing: " + severity + "\n"
		return files
	}
	for name, tc := range map[string]struct {
		files    map[string]string
		severity rules.Severity
	}{
		"java":       {java, rules.SeverityWarning},
		"flutter":    {flutterCall504("AppStorys().initialize(KEY, uid);"), rules.SeverityWarning},
		"no call":    {legacyJava(""), rules.SeverityError},
		"off":        {rule("off"), ""},
		"set to err": {rule("error"), rules.SeverityError},
		"info":       {rule("info"), rules.SeverityInfo},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeFiles(t, tc.files)
			run := func(args ...string) error {
				cmd := NewRootCmd()
				cmd.SetOut(io.Discard)
				cmd.SetErr(io.Discard)
				cmd.SetArgs(append(args, "--root", root))
				return cmd.Execute()
			}
			if err := run("validate"); (err != nil) != (tc.severity == rules.SeverityError) {
				t.Errorf("validate = %v", err)
			}
			if err := run("validate", "--fail-on", "warning"); (err != nil) != (tc.severity == rules.SeverityError || tc.severity == rules.SeverityWarning) {
				t.Errorf("validate --fail-on warning = %v", err)
			}
			out := lintJSON(t, root)
			if tc.severity == "" {
				if strings.Contains(out, "init-missing") {
					t.Errorf("%s", out)
				}
				return
			}
			if !strings.Contains(out, "init-missing") {
				t.Fatalf("no init-missing: %s", out)
			}
			if name != "no call" && name != "flutter" && (!strings.Contains(out, "can't read the init call at "+place+":7") || strings.Contains(out, "no AppStorys init call was found")) {
				t.Errorf("%s", out)
			}
			if name == "no call" && !strings.Contains(out, "no AppStorys init call was found") {
				t.Errorf("%s", out)
			}
		})
	}
}

func lintJSON(t *testing.T, root string) string {
	t.Helper()
	cmd := NewRootCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"lint", "--format", "json", "--root", root})
	_ = cmd.Execute() // it exits 1 on an error
	return strings.ReplaceAll(out.String(), `\u0026`, "&")
}

// Only the tests' own source sets are left out of the search.
func TestInitSearchLeavesOutTests(t *testing.T) {
	for set, app := range map[string]bool{
		"test": false, "testDebug": false, "androidTest": false, "androidTestDebug": false, "sharedTest": false, "testFixtures": false,
		"tester": true, "debug": true, "contest": true,
	} {
		files := legacyJava("")
		files["app/src/"+set+"/java/com/app/Fake.java"] = strings.Replace(javaApp, "INIT", "AppStorys.INSTANCE.initialize(KEY);", 1)
		c := legacyCheck(t, files, "init.present")
		if found := c != nil && c.Status == CheckUnknown; found != app {
			t.Errorf("%s: %+v", set, c)
		}
	}
	// A package of the app's own can be called test.
	files := legacyJava("")
	files["app/src/main/java/com/app/test/Start.java"] = strings.Replace(javaApp, "INIT", "AppStorys.INSTANCE.initialize(KEY);", 1)
	if c := legacyCheck(t, files, "init.present"); c == nil || c.Status != CheckUnknown || !strings.Contains(c.Reason, "`exclude` in .appstorys-cli.yaml") {
		t.Errorf("a package called test: %+v", c)
	}
	if out := runInit(t, files); !strings.Contains(out, "`exclude` in .appstorys-cli.yaml") {
		t.Errorf("init:\n%s", out)
	}
}

func TestApplicationNameFromGradle(t *testing.T) {
	files := legacyAndroid(androidDep, "", "")
	files["app/src/main/AndroidManifest.xml"] = strings.Replace(files["app/src/main/AndroidManifest.xml"], ".App", "${applicationName}", 1)
	out := runInit(t, files)
	if !strings.Contains(out, "manifestPlaceholders") || strings.Contains(out, "doesn't find it") || strings.Contains(out, "a subclass of it") || len(addedInit(out)) > 0 {
		t.Errorf("%s", out)
	}
}
