package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

const keyConfirmed = "version: 1\ninit:\n  key_confirmed: true\n"

// The CLI never opens the files the iOS key is in, so it can't call an app
// complete until the developer says the key is set; and then it can.
func TestIOSKeyIsConfirmedNotAssumed(t *testing.T) {
	const plist = `AppStorys.initialize(apiKey: (Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String) ?? "", userID: u)`
	for name, tc := range map[string]struct {
		init, config, status, want string
	}{
		"the generated call":            {plist, "", CheckUnknown, "init.key_confirmed: true"},
		"the generated call, confirmed": {plist, keyConfirmed, CheckPass, ""},
		"the app's own expression":      {`AppStorys.initialize(apiKey: Secrets.key, userID: u)`, "", CheckUnknown, "init.key_confirmed: true"},
		"its own, confirmed":            {`AppStorys.initialize(apiKey: Secrets.key, userID: u)`, keyConfirmed, CheckPass, ""},
		"an async call":                 {`Task { await AppStorys.shared.appstorys(apiKey: Secrets.key, userID: u) }`, "", CheckUnknown, "init.key_confirmed: true"},
		"an empty literal":              {`AppStorys.initialize(apiKey: "", userID: u)`, keyConfirmed, CheckFail, "empty"},
		"a literal":                     {`AppStorys.initialize(apiKey: "pk_live_1", userID: u)`, "", CheckPass, ""},
	} {
		t.Run(name, func(t *testing.T) {
			files := legacyIOS("5.0.6", iosSDKImport, tc.init)
			if tc.config != "" {
				files[".appstorys-cli.yaml"] = tc.config
			}
			report, _ := runStatusJSON(t, writeFiles(t, files))
			c := wantStatus(t, report, "init.key", tc.status)
			if c == nil {
				return
			}
			if !strings.Contains(c.Reason+c.Manual, tc.want) {
				t.Errorf("init.key = %+v, want %q", c, tc.want)
			}
			if text := c.Reason + c.Manual; strings.Contains(text, "pk_live_1") || strings.Contains(text, "Secrets") {
				t.Errorf("an init argument is printed: %+v", c)
			}
			if tc.status == CheckUnknown && report.Complete {
				t.Error("the report says complete while the key isn't known to be set")
			}
		})
	}

	// An SDK before 5.0.2 takes ids, which are checked the same way; a later one
	// fails the call in init.arguments, and init.key adds nothing.
	const both = "app and account ids"
	for name, tc := range map[string]struct {
		version, init, status, want string
	}{
		"ids, literal":             {"5.0.0", `AppStorys.initialize(accountID: "id-1", appID: "id-2", userID: u)`, CheckPass, ""},
		"ids, from constants":      {"5.0.0", `AppStorys.initialize(accountID: Secrets.ACCOUNT_ID, appID: Secrets.APP_ID, userID: u)`, CheckUnknown, both},
		"ids, async":               {"5.0.1", `Task { await AppStorys.shared.appstorys(accountID: Secrets.ACCOUNT_ID, appID: Secrets.APP_ID, userID: u) }`, CheckUnknown, both},
		"ids, one a literal":       {"5.0.0", `AppStorys.initialize(accountID: "id-1", appID: Secrets.APP_ID, userID: u)`, CheckUnknown, both},
		"ids, the first empty":     {"5.0.0", `AppStorys.initialize(accountID: "", appID: Secrets.APP_ID, userID: u)`, CheckFail, "empty app or account id"},
		"ids, the second empty":    {"5.0.0", `AppStorys.initialize(accountID: "id-1", appID: "", userID: u)`, CheckFail, "empty app or account id"},
		"ids, in the other order":  {"5.0.0", `AppStorys.initialize(appID: "", accountID: "id-1", userID: "")`, CheckFail, "empty app or account id"},
		"ids, only the user empty": {"5.0.0", `AppStorys.initialize(accountID: "id-1", appID: "id-2", userID: "")`, CheckPass, ""},
		"ids, one not passed":      {"5.0.0", `AppStorys.initialize(appID: "id-2", userID: u)`, CheckUnknown, both},
		"ids on a key SDK":         {"5.0.2", `AppStorys.initialize(accountID: "", appID: Secrets.APP_ID, userID: u)`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			files := legacyIOS(tc.version, iosSDKImport, tc.init)
			// The key's Info.plist entry elsewhere in the file isn't where ids go.
			files["Sources/A/App.swift"] += "// " + iosPlistKey + "\n"
			report, _ := runStatusJSON(t, writeFiles(t, files))
			c := findCheck(report, "init.key")
			if tc.status == "" {
				if c != nil {
					t.Errorf("init.key = %+v beside init.arguments = %+v", c, findCheck(report, "init.arguments"))
				}
				return
			}
			if c == nil || c.Status != tc.status || !strings.Contains(c.Reason, tc.want) {
				t.Fatalf("init.key = %+v, want %s %q", c, tc.status, tc.want)
			}
			if text := c.Reason + c.Manual; !strings.Contains(c.Title, both) || strings.Contains(text, "API key") || strings.Contains(text, "id-1") || strings.Contains(text, "id-2") || strings.Contains(text, "Secrets") {
				t.Errorf("init.key = %+v", c)
			}
			files[".appstorys-cli.yaml"] = keyConfirmed
			report, _ = runStatusJSON(t, writeFiles(t, files))
			if want := map[bool]string{true: CheckFail, false: CheckPass}[tc.status == CheckFail]; findCheck(report, "init.key").Status != want {
				t.Errorf("confirmed: init.key = %+v, want %s", findCheck(report, "init.key"), want)
			}
		})
	}
}

// The other platforms' keys come from the build or the environment, which the
// CLI doesn't read either; an unset one is an empty string, and no error.
func TestKeyIsConfirmedOnEveryPlatform(t *testing.T) {
	android := func(init string) map[string]string { return legacyAndroid(androidDep, androidImport, init) }
	flutter := func(v, init string) map[string]string {
		return legacyFlutter("appstorys_sdk_3_0: ^"+v, flutterURI, init)
	}
	rn := func(v, init string) map[string]string { return legacyRN(rnDep(v), rnSDKImport, init) }
	for name, tc := range map[string]struct {
		files        map[string]string
		status, want string
	}{
		"android, build config":     {android(`AppStorys.initialize(token = BuildConfig.SECRET_NAME)`), CheckUnknown, "APPSTORYS_API_TOKEN"},
		"android, positional":       {android(`AppStorys.initialize(BuildConfig.SECRET_NAME)`), CheckUnknown, "init.key_confirmed: true"},
		"android, empty":            {android(`AppStorys.initialize(token = "")`), CheckFail, "empty"},
		"android, literal":          {android(`AppStorys.initialize(token = "pk_live_1")`), CheckPass, ""},
		"android, template":         {android(`AppStorys.initialize(token = "$SECRET_NAME")`), CheckUnknown, "init.key_confirmed: true"},
		"android, older ids":        {android(`AppStorys.initialize(context = this, appId = "", accountId = "b")`), CheckFail, "empty"},
		"flutter, dart-define":      {flutter("5.0.4", `AppStorys.initialize(const String.fromEnvironment('SECRET_NAME'), uid);`), CheckUnknown, "--dart-define"},
		"flutter, empty":            {flutter("5.0.4", `AppStorys.initialize('', uid);`), CheckFail, "empty"},
		"flutter, literal, no user": {flutter("5.0.4", `AppStorys.initialize('pk_live_1', '');`), CheckPass, ""},
		"flutter, ids":              {flutter("5.0.2", `AppStorys.initialize(const String.fromEnvironment('SECRET_NAME'), 'pk_live_1', '');`), CheckUnknown, "app and account ids"},
		"flutter, literal ids":      {flutter("5.0.2", `AppStorys.initialize('a', 'pk_live_1', '');`), CheckPass, ""},
		"flutter, one id empty":     {flutter("5.0.2", `AppStorys.initialize('a', "", 'u');`), CheckFail, "empty"},
		"rn, environment":           {rn("5.0.4", `AppStorys.initialize(process.env.SECRET_NAME ?? '', 'u');`), CheckUnknown, "environment"},
		"rn, empty":                 {rn("5.0.4", `AppStorys.initialize('', 'u');`), CheckFail, "empty"},
		"flutter, joined":           {flutter("5.0.4", `AppStorys.initialize('' + SECRET_NAME, uid);`), CheckUnknown, "init.key_confirmed: true"},
		"android, joined":           {android(`AppStorys.initialize(token = "" + SECRET_NAME)`), CheckUnknown, "init.key_confirmed: true"},
		"rn, joined":                {rn("5.0.4", `AppStorys.initialize('' || SECRET_NAME);`), CheckUnknown, "init.key_confirmed: true"},
		"rn, under another name":    {legacyRN(rnDep("5.0.4"), "import {AppStorys as Sdk} from '@appstorys/appstorys-react-native';\n", `Sdk.initialize(process.env.SECRET_NAME ?? '');`), CheckUnknown, "init.key_confirmed: true"},
		"rn, literal":               {rn("5.0.4", `AppStorys.initialize('pk_live_1');`), CheckPass, ""},
		"rn, template":              {rn("5.0.4", "AppStorys.initialize(`${SECRET_NAME}`);"), CheckUnknown, "init.key_confirmed: true"},
		"rn, ids":                   {rn("5.0.2", `AppStorys.initialize('a', process.env.SECRET_NAME ?? '', 'u');`), CheckUnknown, "app and account ids"},
		"rn, a key on an id SDK":    {rn("5.0.2", `AppStorys.initialize('pk_live_1');`), CheckPass, ""}, // init.arguments fails it
		"rn, literal ids":           {rn("5.0.2", `AppStorys.initialize('a', 'pk_live_1', 'u');`), CheckPass, ""},
	} {
		t.Run(name, func(t *testing.T) {
			report, _ := runStatusJSON(t, writeFiles(t, tc.files))
			c := wantStatus(t, report, "init.key", tc.status)
			text := c.Reason + c.Manual
			if !strings.Contains(text, tc.want) {
				t.Errorf("init.key = %+v, want %q", c, tc.want)
			}
			if strings.Contains(text, "pk_live_1") || strings.Contains(text, "SECRET_NAME") {
				t.Errorf("an init argument is printed: %+v", c)
			}
			if report.Complete && tc.status != CheckPass {
				t.Error("the report says complete")
			}
			// The developer's word settles what the CLI can't see, not what it can.
			tc.files[".appstorys-cli.yaml"] = keyConfirmed
			report, _ = runStatusJSON(t, writeFiles(t, tc.files))
			if want := map[bool]string{true: CheckFail, false: CheckPass}[tc.status == CheckFail]; findCheck(report, "init.key").Status != want {
				t.Errorf("confirmed: init.key = %+v, want %s", findCheck(report, "init.key"), want)
			}
		})
	}

	// No init call: nothing to say about its key yet.
	if c := legacyCheck(t, legacyFlutter("appstorys_sdk_3_0: ^5.0.4", flutterURI, ""), "init.key"); c != nil {
		t.Errorf("init.key = %+v without an init call", c)
	}
}

// Running init again must still say where the key goes: the first run's report
// is the only other place that does.
func TestInitRepeatsTheKeyStep(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	gitInitCommit(t, root)
	runRootCmd(t, root, "init", "--apply")
	gitCommitNew(t, root)

	for range 2 {
		out := runRootCmd(t, root, "init")
		for _, want := range []string{"nothing to add", "AppStorys.xcconfig", "APPSTORYS_API_TOKEN", "init.key_confirmed: true"} {
			if !strings.Contains(out, want) {
				t.Errorf("a later init doesn't mention %q:\n%s", want, out)
			}
		}
	}
	report, _ := runStatusJSON(t, root)
	if c := findCheck(report, "init.key"); c == nil || !strings.Contains(c.Manual, "AppStorys.xcconfig") || report.Complete {
		t.Errorf("status after init --apply: init.key = %+v, Complete = %v", c, report.Complete)
	}

	writeFile(t, root, ".appstorys-cli.yaml", keyConfirmed)
	if out := runRootCmd(t, root, "init"); strings.Contains(out, "API key") {
		t.Errorf("the key step is repeated after it was confirmed:\n%s", out)
	}
}

// An app target with an Info.plist of its own has a second manual step, which a
// later run repeats too.
func TestInitRepeatsTheInfoPlistStep(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	const rel = "Sample.xcodeproj/project.pbxproj"
	pbx := readRootFile(t, root, rel)
	writeFile(t, root, rel, strings.ReplaceAll(pbx, "GENERATE_INFOPLIST_FILE = YES;", "INFOPLIST_FILE = Sample/Info.plist;"))
	gitInitCommit(t, root)
	const step = "add the key AppStorysAPIToken with the value $(APPSTORYS_API_TOKEN) to Sample/Info.plist"
	if out := runRootCmd(t, root, "init", "--apply"); !strings.Contains(out, step) {
		t.Fatalf("no Info.plist step in the first run:\n%s", out)
	}
	if out := runRootCmd(t, root, "init"); !strings.Contains(out, step) {
		t.Errorf("no Info.plist step in the second:\n%s", out)
	}
}

// An app that reads its key its own way has no build setting to map.
func TestInitLeavesAHandWiredKeyAlone(t *testing.T) {
	for name, call := range map[string]string{
		"its own expression": `AppStorys.initialize(apiKey: Secrets.key, userID: "u")`,
		"a literal":          `AppStorys.initialize(apiKey: "k", userID: "u")`,
	} {
		t.Run(name, func(t *testing.T) {
			out := runInit(t, legacyIOS("", iosSDKImport, call)) // the package is missing: init has a step to print
			if !strings.Contains(out, "add the AppStorys_iOS package") {
				t.Fatalf("no package step:\n%s", out)
			}
			for _, not := range []string{"xcconfig", "Info.plist"} {
				if strings.Contains(out, not) {
					t.Errorf("the output mentions %q:\n%s", not, out)
				}
			}
		})
	}
}
