package cli

import (
	"bytes"
	"maps"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
)

// legacyAndroid, legacyFlutter, legacyRN and legacyIOS are small apps on some
// version of the SDK whose entry point runs init.
func legacyAndroid(dep, header, init string) map[string]string {
	return map[string]string{
		"settings.gradle.kts":              "include(\":app\")\n",
		"build.gradle.kts":                 "",
		"app/build.gradle.kts":             "plugins { id(\"com.android.application\") }\nandroid {\n    namespace = \"com.app\"\n}\ndependencies {\n    " + dep + "\n}\n",
		"app/src/main/AndroidManifest.xml": `<manifest xmlns:android="http://schemas.android.com/apk/res/android"><application android:name=".App"/></manifest>`,
		"app/src/main/java/com/app/App.kt": "package com.app\n" + header + "class App : android.app.Application() {\n  override fun onCreate() {\n    super.onCreate()\n    " + init + "\n  }\n}\n",
	}
}

const (
	androidDep    = `implementation("com.github.appversal:AppStorys-Android-SDK-Downgraded:5.0.2")`
	androidImport = "import com.appversal.appstorys.AppStorys\n"
)

func legacyFlutter(dep, uri, init string) map[string]string {
	return map[string]string{
		"pubspec.yaml":  "name: shop\ndependencies:\n  flutter:\n    sdk: flutter\n  " + dep + "\nflutter:\n  uses-material-design: true\n",
		"lib/main.dart": "import 'package:flutter/material.dart';\nimport '" + uri + "';\nvoid main() {\n  " + init + "\n  runApp(MaterialApp());\n}\n",
	}
}

const flutterURI = "package:appstorys_sdk_3_0/appstorys.dart"

func legacyRN(deps, header, init string) map[string]string {
	return map[string]string{
		"package.json": `{"main":"index.js","dependencies":{"react":"18.2.0","react-native":"0.76.0"` + deps + `}}`,
		"index.js":     "import {AppRegistry} from 'react-native';\nimport App from './App';\nAppRegistry.registerComponent('a', () => App);\n",
		"App.tsx":      "import React, {useEffect} from 'react';\n" + header + "export default function App() {\n  useEffect(() => {\n    " + init + "\n  }, []);\n  return <View />;\n}\n",
	}
}

const rnSDKImport = "import {AppStorys} from '@appstorys/appstorys-react-native';\n"

func rnDep(version string) string {
	return `,"@appstorys/appstorys-react-native":"` + version + `"`
}

func legacyIOS(version, header, init string) map[string]string {
	dep := ""
	if version != "" {
		dep = `.package(url: "https://github.com/appversal/Appstorys_iOS", from: "` + version + `")`
	}
	return map[string]string{
		"Package.swift":       "import PackageDescription\nlet package = Package(name: \"A\", dependencies: [" + dep + "])\n",
		"Sources/A/App.swift": "import SwiftUI\n" + header + "@main struct A: App {\n  init() {\n    " + init + "\n  }\n  var body: some Scene { WindowGroup { Text(\"x\") } }\n}\n",
	}
}

const iosSDKImport = "import AppStorys_iOS\n"

func legacyCheck(t *testing.T, files map[string]string, id string) *StatusCheck {
	t.Helper()
	report, err := buildStatus(&App{Config: &config.Config{}, Root: writeFiles(t, files)})
	if err != nil {
		t.Fatal(err)
	}
	return findCheck(report, id)
}

func TestInitArgumentsOfAnotherVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		files  map[string]string
		status string
		want   string
	}{
		"android, app and account id": {legacyAndroid(androidDep, androidImport, `AppStorys.initialize(context = this, appId = "a", accountId = "b", userId = "u")`), CheckWarn, "appId"},
		"android, token":              {legacyAndroid(androidDep, androidImport, `AppStorys.initialize(token = BuildConfig.T)`), CheckPass, ""},
		"flutter, ids on a key SDK":   {legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, "AppStorys.initialize('a', 'b', 'u');"), CheckFail, "initialize(apiKey, [userId, onNavigate])"},
		"flutter, named ids":          {legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, "AppStorys.initialize(appId, accountId);"), CheckFail, "initialize(apiKey"},
		"flutter, key on an id SDK":   {legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.initialize(key);"), CheckFail, "initialize(appId, accountId, userId"},
		"flutter, ids":                {legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.initialize('a', 'b', 'u');"), CheckPass, ""},
		"flutter, key":                {legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, "AppStorys.initialize(key, uid, (s, m) {});"), CheckPass, ""},
		"rn, ids on a key SDK":        {legacyRN(rnDep("5.0.4"), rnSDKImport, "AppStorys.initialize('a', 'b', 'u');"), CheckFail, "initialize(apiKey, userId?)"},
		"rn, named ids":               {legacyRN(rnDep("5.0.4"), rnSDKImport, "AppStorys.initialize(Config.APP_ID, Config.ACCOUNT_ID);"), CheckFail, "initialize(apiKey, userId?)"},
		"rn, key":                     {legacyRN(rnDep("5.0.4"), rnSDKImport, "AppStorys.initialize('k', session.accountId);"), CheckPass, ""},
		"ios, ids":                    {legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(accountID: "a", appID: "b", userID: "u")`), CheckFail, "initialize(apiKey:userID:)"},
		"ios, ids, async":             {legacyIOS("5.0.6", iosSDKImport, `Task { await AppStorys.shared.appstorys(accountID: "a", appID: "b", userID: "u") }`), CheckFail, "appstorys(apiKey:userID:)"},
		"ios, ids on an id SDK":       {legacyIOS("5.0.0", iosSDKImport, `AppStorys.initialize(accountID: "a", appID: "b", userID: "u")`), CheckPass, ""},
		"ios, key":                    {legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`), CheckPass, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := legacyCheck(t, tc.files, "init.arguments")
			if c == nil || c.Status != tc.status || !strings.Contains(c.Reason, tc.want) {
				t.Errorf("init.arguments = %+v, want %s %q", c, tc.status, tc.want)
			}
			if c != nil && (strings.Contains(c.Reason, `"a"`) || strings.Contains(c.Reason, "'a'")) {
				t.Errorf("a value is printed: %s", c.Reason)
			}
		})
	}
}

// androidIDCalls are init calls that pass the app and account ids, as an older
// SDK took them, with the status of init.key for each.
var androidIDCalls = map[string]string{
	`AppStorys.initialize(this, BuildConfig.APP_ID, BuildConfig.ACCOUNT_ID)`:                                          CheckUnknown,
	`AppStorys.initialize(this, BuildConfig.ACCOUNT_ID, BuildConfig.APP_ID)`:                                          CheckUnknown,
	`AppStorys.initialize(ACCOUNT_ID, APP_ID)`:                                                                        CheckUnknown,
	`AppStorys.initialize(APP_ID, ACCOUNT_ID, "user")`:                                                                CheckUnknown,
	`AppStorys.initialize(BuildConfig.APPSTORYS_APP_ID, BuildConfig.APPSTORYS_ACCOUNT_ID, session.accountId)`:         CheckUnknown,
	`AppStorys.initialize(applicationContext, Secrets.appId, Secrets.accountId)`:                                      CheckUnknown,
	`AppStorys.initialize(this@App, Secrets.accountID, Secrets.appID)`:                                                CheckUnknown,
	`AppStorys.initialize(context, app_id, account_id, userId)`:                                                       CheckUnknown,
	`AppStorys.initialize(this, userId, APP_ID, ACCOUNT_ID)`:                                                          CheckUnknown,
	`AppStorys.initialize(this, getString(R.string.app_id), getString(R.string.account_id))`:                          CheckUnknown,
	`AppStorys.initialize(this, this.getString(R.string.appstorys_account_id), getString(R.string.appstorys_app_id))`: CheckUnknown,
	`AppStorys.initialize(this, System.getenv("ACCOUNT_ID") ?: "", System.getenv("APP_ID") ?: "")`:                    CheckUnknown,
	`AppStorys.initialize(this, BuildConfig.APP_ID.trim(), requireNotNull(BuildConfig.ACCOUNT_ID))`:                   CheckUnknown,
	`AppStorys.initialize(this, "${BuildConfig.APP_ID}", "$ACCOUNT_ID")`:                                              CheckUnknown,
	`AppStorys.initialize(this, ids["app_id"], ids["account_id"])`:                                                    CheckUnknown,
	`AppStorys.initialize(this, Secrets.getAppId(), Secrets.getAccountId())`:                                          CheckUnknown,
	`AppStorys.initialize(context = this, app = BuildConfig.APP_ID, account = BuildConfig.ACCOUNT_ID)`:                CheckUnknown,
	`AppStorys.initialize(context = this, appId = X, accountId = Y)`:                                                  CheckUnknown,
	`AppStorys.initialize(context = this, account_id = X, app_id = Y)`:                                                CheckUnknown,
	`AppStorys.initialize(context = this, ACCOUNT_ID = X, APP_ID = Y)`:                                                CheckUnknown,
	`AppStorys.initialize(context = this, accountID = "secret-1", appID = X)`:                                         CheckUnknown,
	`AppStorys.initialize(context = this, accountID = "secret-1", appID = "secret-2")`:                                CheckPass,
	`AppStorys.initialize(context = this, account_id = "secret-1", app_id = "")`:                                      CheckFail,
	`AppStorys.initialize(this, appId = X, accountId = "", userId = "u")`:                                             CheckFail,
	`AppStorys.initialize(LocalContext.current, APP_ID, ACCOUNT_ID, prefs.getString(Keys.USER_ID, ""))`:               CheckUnknown,
	`AppStorys.initialize(this as Application, APP_ID as String, ACCOUNT_ID)`:                                         CheckUnknown,
	`AppStorys.initialize(this, "secret-1", accountId = ACCOUNT_ID, appId = APP_ID)`:                                  CheckUnknown,
	`AppStorys.initialize(this, appId = "secret-1")`:                                                                  CheckUnknown,
}

func TestAndroidInitWithIDs(t *testing.T) {
	for call, want := range androidIDCalls {
		t.Run(call, func(t *testing.T) {
			files := legacyAndroid(androidDep, androidImport, call)
			report, _ := runStatusJSON(t, writeFiles(t, files))
			args, key := findCheck(report, "init.arguments"), findCheck(report, "init.key")
			if args == nil || args.Status != CheckWarn || !strings.Contains(args.Reason, "looks like an older SDK's") || !strings.Contains(args.Reason, "a single API key") {
				t.Errorf("init.arguments = %+v", args)
			}
			if key == nil || key.Status != want || !strings.Contains(key.Title, "app and account ids") || strings.Contains(key.Reason+key.Manual, "API key") {
				t.Errorf("init.key = %+v, want %s about the ids", key, want)
			}
			for _, c := range report.Checks {
				if text := c.Title + c.Reason + c.Manual; strings.Contains(text, "secret-") || strings.Contains(text, "Secrets") || strings.Contains(text, "BuildConfig.A") {
					t.Errorf("an init argument is printed: %+v", c)
				}
			}
		})
	}
}

// What the current SDK's own calls may look like. None may be taken for an
// older one's.
func TestAndroidInitWithAKeyIsNotAnOlderOne(t *testing.T) {
	for _, call := range []string{
		`AppStorys.initialize(token = BuildConfig.APPSTORYS_API_TOKEN)`,
		`AppStorys.initialize(BuildConfig.APPSTORYS_API_TOKEN)`,
		`AppStorys.initialize(BuildConfig.APP_ID)`,
		`AppStorys.initialize(this, KEY, session.accountId)`,
		`AppStorys.initialize(this, KEY, accountId, appId)`,
		`AppStorys.initialize(KEY, accountId, appId)`,
		`AppStorys.initialize(this, "secret-1", session.accountId, BuildConfig.FACEBOOK_APP_ID)`,
		`AppStorys.initialize("secret-1", session.accountId, mapOf("app_id" to "x"))`,
		`AppStorys.initialize(token = K, userId = appId)`,
		`AppStorys.initialize(token = BuildConfig.APP_ID, userId = session.accountId)`,
		`AppStorys.initialize(apiKey = BuildConfig.APP_ID, userId = session.accountId)`,
		`AppStorys.initialize(this, KEY, userId = accountId, attributes = mapOf("app_id" to APP_ID))`,
		`AppStorys.initialize(token = K, userId = accountId, attributes = mapOf("app_id" to APP_ID, "account_id" to ACCOUNT_ID))`,
		`AppStorys.initialize(this, KEY, mapOf("account_id" to accountId, "app_id" to appId))`,
		`AppStorys.initialize(this, KEY, BuildConfig.APPLICATION_ID)`,
		`AppStorys.initialize(BuildConfig.APPLICATION_ID, session.accountId)`,
		`AppStorys.initialize(keyFor(appId), session.accountId)`,
		`AppStorys.initialize(Keys.forApp(appId), session.accountId)`,
		`AppStorys.initialize(getApiKey("app_id"), session.accountId)`,
		`AppStorys.initialize(apiKeys["app_id"], session.accountId)`,
		`AppStorys.initialize(config.get(appId).token, session.accountId)`,
		`AppStorys.initialize(this, if (accountId == PARTNER) KEY_A else KEY_B, appId)`,
		`AppStorys.initialize(this, KEY, session.accountId ?: APP_ID)`,
		`AppStorys.initialize(this, KEY) { register(appId, accountId) }`,
		`AppStorys.initialize(this, session.accountId, BuildConfig.APP_ID, BuildConfig.API_KEY)`,
		`AppStorys.initialize(apiKey = K, tenant = session.accountId, app = BuildConfig.APP_ID)`,
		`AppStorys.initialize(this, accountId, "secret-1", appId)`,
	} {
		t.Run(call, func(t *testing.T) {
			report, _ := runStatusJSON(t, writeFiles(t, legacyAndroid(androidDep, androidImport, call)))
			if c := findCheck(report, "init.arguments"); c == nil || c.Status != CheckPass {
				t.Errorf("init.arguments = %+v", c)
			}
			if c := findCheck(report, "init.key"); c == nil || !strings.Contains(c.Title, "API key") || c.Status == CheckFail {
				t.Errorf("init.key = %+v", c)
			}
		})
	}
}

// The names the older calls used, before and after the version that changed them.
func TestIDNamesOnReactNativeAndFlutter(t *testing.T) {
	for _, args := range []string{
		"ACCOUNT_ID, APP_ID", "APP_ID, ACCOUNT_ID", "ACCOUNT_ID, APP_ID, uid", "Config.APP_ID, Config.ACCOUNT_ID, uid",
	} {
		rn := func(v string) map[string]string {
			return legacyRN(rnDep(v), rnSDKImport+"import {ACCOUNT_ID, APP_ID, Config, uid} from './config';\n", "AppStorys.initialize("+args+");")
		}
		flutter := func(v string) map[string]string {
			return legacyFlutter("appstorys_sdk_3_0: ^"+v, flutterURI, "AppStorys.initialize("+args+");")
		}
		type sdk struct {
			name  string
			files map[string]string
			args  string
		}
		for _, tc := range []sdk{
			{"rn, before", rn("5.0.3"), CheckPass},
			{"rn, after", rn("5.0.4"), CheckFail},
			{"flutter, before", flutter("5.0.3"), CheckPass},
			{"flutter, after", flutter("5.0.4"), CheckFail},
		} {
			if strings.Count(args, ",") == 1 && tc.name == "flutter, before" {
				continue // it takes a user id too
			}
			t.Run(tc.name+" "+args, func(t *testing.T) {
				report, _ := runStatusJSON(t, writeFiles(t, tc.files))
				if c := findCheck(report, "init.arguments"); c == nil || c.Status != tc.args || strings.Contains(c.Reason, "ACCOUNT_ID") {
					t.Errorf("init.arguments = %+v, want %s", c, tc.args)
				}
				if c := findCheck(report, "init.key"); tc.args == CheckPass && (c == nil || c.Status != CheckUnknown || !strings.Contains(c.Title, "app and account ids")) {
					t.Errorf("init.key = %+v", c)
				}
			})
		}
	}
}

// init leaves an older call as it is, and adds none beside it.
func TestInitAddsNoCallBesideAnOlderOne(t *testing.T) {
	apps := map[string]map[string]string{
		"flutter":         legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, "AppStorys.initialize(APP_ID, ACCOUNT_ID, uid);"),
		"flutter, before": legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.initialize(APP_ID, ACCOUNT_ID, uid);"),
		"rn":              legacyRN(rnDep("5.0.4"), rnSDKImport, "AppStorys.initialize(Config.ACCOUNT_ID, Config.APP_ID, uid);"),
		"rn, before":      legacyRN(rnDep("5.0.2"), rnSDKImport, "AppStorys.initialize(Config.ACCOUNT_ID, Config.APP_ID, uid);"),
		"ios":             legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(accountID: ACCOUNT_ID, appID: APP_ID, userID: "u")`),
		"ios, before":     legacyIOS("5.0.0", iosSDKImport, `AppStorys.initialize(accountID: ACCOUNT_ID, appID: APP_ID, userID: "u")`),
		"ios, async":      legacyIOS("5.0.6", iosSDKImport, `Task { await AppStorys.shared.appstorys(accountID: ACCOUNT_ID, appID: APP_ID, userID: "u") }`),
	}
	for call := range androidIDCalls {
		apps["android "+call] = legacyAndroid(androidDep, androidImport, call)
	}
	for name, files := range apps {
		t.Run(name, func(t *testing.T) {
			out := runInit(t, files)
			for _, not := range []string{"AppStorys.initialize(", "AppStorys.shared.appstorys(", "secret-", "paste"} {
				for _, line := range strings.Split(out, "\n") {
					if strings.HasPrefix(line, "+") && strings.Contains(line, not) || not != "AppStorys.initialize(" && strings.Contains(line, not) {
						t.Errorf("init prints %q:\n%s", not, out)
					}
				}
			}
		})
	}
}

// An app on a package that isn't this SDK's has an integration init must not
// add a second one beside in silence.
func TestOtherAppStorysPackage(t *testing.T) {
	apps := map[string]map[string]string{
		"com.appversal.sdk.AppStorysSdk": legacyAndroid(`implementation("com.appversal:sdk:2.1")`, "import com.appversal.sdk.AppStorysSdk\n", `AppStorysSdk.initialize(this, "a")`),
		"appstorys_flutter":              legacyFlutter("appstorys_flutter: ^1.0.0", "package:appstorys_flutter/a.dart", "AppStorysFlutter.init('a');"),
		"appstorys-react-native":         legacyRN(`,"appstorys-react-native":"1.0.0"`, "import AppStorys from 'appstorys-react-native';\n", "AppStorys.init('a');"),
		"AppStorysSDK":                   legacyIOS("", "import AppStorysSDK\n", `AppStorysSDK.configure(appId: "a")`),
	}
	for name, files := range apps {
		t.Run(name, func(t *testing.T) {
			c := legacyCheck(t, files, "sdk.other")
			if c == nil || c.Status != CheckWarn || !strings.Contains(c.Reason, name) || c.Line == 0 {
				t.Errorf("sdk.other = %+v", c)
			}
			if out := runInit(t, files); !strings.Contains(out, name) || !strings.Contains(out, "before") {
				t.Errorf("init doesn't mention it:\n%s", out)
			}
		})
	}
}

// The SDK itself, and the app's own code named after it, aren't another package.
func TestNoOtherAppStorysPackage(t *testing.T) {
	android := legacyAndroid(androidDep, androidImport+"import com.appversal.appstorys.ui.Stories\nimport com.app.appstorys.Helper\n", `AppStorys.initialize(token = BuildConfig.T)`)
	maps.Copy(android, map[string]string{"app/src/main/java/com/app/appstorys/Helper.kt": "package com.app.appstorys\nclass Helper\n"})
	flutter := legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.initialize('a', 'b', 'u');")
	flutter["pubspec.yaml"] = strings.Replace(flutter["pubspec.yaml"], "name: shop", "name: appstorys_demo", 1)
	flutter["lib/a.dart"] = "import 'package:appstorys_demo/main.dart';\n"
	rn := legacyRN(rnDep("5.0.2"), rnSDKImport+"import {x} from './appstorys';\nimport {y} from '@/appstorys';\nimport {z} from 'appstorys/z';\n", "AppStorys.initialize('a', 'b');")
	rn["appstorys/z.ts"] = "export const z = 1;\n"
	ios := legacyIOS("5.0.6", iosSDKImport+"import AppStorysKit\n// import AppStorysOld\n", `AppStorys.initialize(apiKey: k, userID: "u")`)
	ios["Sources/AppStorysKit/Kit.swift"] = "struct Kit {}\n"
	for name, files := range map[string]map[string]string{"android": android, "flutter": flutter, "rn": rn, "ios": ios} {
		if c := legacyCheck(t, files, "sdk.other"); c != nil {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

// With no init call the CLI knows, the SDK's other calls are where an older
// version's may be.
func TestInitMissingNamesUnknownCalls(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"AppStorys.getInstance": legacyAndroid(androidDep, androidImport, `val a = AppStorys.getInstance(this, "a", "b")`),
		"AppStorys.setup":       legacyIOS("5.0.6", iosSDKImport, `AppStorys.setup("a")`),
		"AppStorys.init":        legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.init('a');"),
		"AppStorys.start":       legacyRN(rnDep("5.0.2"), rnSDKImport, "AppStorys.start('a');"),
	} {
		c := legacyCheck(t, files, "init.present")
		if c == nil || c.Status != CheckFail || !strings.Contains(c.Reason, name+" (") {
			t.Errorf("%s: %+v", name, c)
		}
		if out := runInit(t, files); !strings.Contains(out, name+" (") {
			t.Errorf("init doesn't mention %s:\n%s", name, out)
		}
	}
}

func TestCommentedDependencyIsNone(t *testing.T) {
	c := legacyCheck(t, legacyAndroid("// "+androidDep, "", ""), "sdk.dependency")
	if c.Status != CheckFail {
		t.Errorf("android: %+v", c)
	}
	files := legacyIOS("5.0.6", "", "")
	files["Package.swift"] = strings.Replace(files["Package.swift"], "[.package", "[\n// .package", 1)
	if c := legacyCheck(t, files, "sdk.dependency"); c.Status != CheckFail {
		t.Errorf("ios: %+v", c)
	}
}

// A body that starts on its brace's line needs a separator after the call.
func TestInitInOneLineBody(t *testing.T) {
	android := legacyAndroid(androidDep, "", "")
	const app = "app/src/main/java/com/app/App.kt"
	android[app] = "package com.app\nclass App : android.app.Application() {\n  override fun onCreate() { super.onCreate() }\n}\n"
	if out := runInit(t, android); !strings.Contains(out, "APPSTORYS_API_TOKEN); super.onCreate()") {
		t.Errorf("android:\n%s", out)
	}
	ios := legacyIOS("5.0.6", "", "")
	ios["Sources/A/App.swift"] = "import SwiftUI\n@main struct A: App {\n  init() { start() }\n  var body: some Scene { WindowGroup { Text(\"x\") } }\n}\n"
	if out := runInit(t, ios); !strings.Contains(out, `userID: ""); start()`) {
		t.Errorf("ios:\n%s", out)
	}
}

func runInit(t *testing.T, files map[string]string) string {
	t.Helper()
	var out bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--root", writeFiles(t, files), "--no-color", "init"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
