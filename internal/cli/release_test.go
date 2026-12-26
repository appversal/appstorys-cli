package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

const oldIOSInit = `AppStorys.initialize(accountID: "a", appID: "b", userID: "u")`

// An app target with an Info.plist of its own needs an entry there as well as
// the key: without it the key never reaches the app, and nothing fails.
func TestStatusNamesTheInfoPlistStep(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	const rel = "Sample.xcodeproj/project.pbxproj"
	writeFile(t, root, rel, strings.ReplaceAll(readRootFile(t, root, rel), "GENERATE_INFOPLIST_FILE = YES;", "INFOPLIST_FILE = Sample/Info.plist;"))
	gitInitCommit(t, root)
	runRootCmd(t, root, "init", "--apply")

	r, _ := runStatusJSON(t, root)
	c := wantStatus(t, r, "init.key", CheckUnknown)
	inOrder(t, c.Manual, "AppStorys.xcconfig", "add the key AppStorysAPIToken with the value $(APPSTORYS_API_TOKEN) to Sample/Info.plist", "init.key_confirmed: true")
	if r.Complete {
		t.Error("Complete before the key is confirmed")
	}
}

// The entry's name is all that is read of an Info.plist, and only for an init
// call that takes the key from it.
func TestStatusChecksTheInfoPlistEntry(t *testing.T) {
	const (
		head  = `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict>`
		tail  = `</dict></plist>`
		other = `<key>Other</key><string>SECRET_VALUE</string>`
		entry = `<key>AppStorysAPIToken</key><string>SECRET_VALUE</string>`
		step  = "add the key AppStorysAPIToken"
	)
	for name, tc := range map[string]struct {
		plist, setting, init, config, extra string
		status                              string
		step                                bool
	}{
		"missing":                   {plist: head + other + tail, status: CheckFail, step: true},
		"missing, though confirmed": {plist: head + other + tail, config: keyConfirmed, status: CheckFail, step: true},
		"there":                     {plist: head + other + entry + tail, status: CheckUnknown},
		"there, confirmed":          {plist: head + entry + tail, config: keyConfirmed, status: CheckPass},
		"only in a nested dict":     {plist: head + "<key>Other</key><dict>" + entry + "</dict>" + tail, status: CheckFail, step: true},
		"only as a value":           {plist: head + "<key>Other</key><string>AppStorysAPIToken</string>" + tail, status: CheckFail, step: true},
		"an absolute setting":       {plist: head + other + tail, setting: "$(SRCROOT)/Sample/Info.plist", status: CheckFail, step: true},
		"a setting it can't follow": {plist: head + other + tail, setting: "$(PLISTS)/Info.plist", status: CheckUnknown, step: true},
		"a binary file":             {plist: "bplist00\x00\x01", status: CheckUnknown, step: true},
		"a broken file":             {plist: head + other, status: CheckUnknown, step: true},
		"no file":                   {status: CheckUnknown, step: true},
		"a build script adds it":    {plist: head + other + tail, extra: "/* PlistBuddy AppStorysAPIToken */\n", status: CheckUnknown, step: true},
		"the app's own key":         {plist: head + other + tail, init: `Secrets.key`, status: CheckUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "app")
			copyDir(t, xcodeprojBuildable, root)
			const rel = "Sample.xcodeproj/project.pbxproj"
			setting := tc.setting
			if setting == "" {
				setting = "Sample/Info.plist"
			}
			writeFile(t, root, rel, strings.ReplaceAll(readRootFile(t, root, rel), "GENERATE_INFOPLIST_FILE = YES;", `INFOPLIST_FILE = "`+setting+`";`))
			if tc.plist != "" {
				writeFile(t, root, "Sample/Info.plist", tc.plist)
			}
			gitInitCommit(t, root)
			runRootCmd(t, root, "init", "--apply")
			if tc.extra != "" {
				writeFile(t, root, rel, readRootFile(t, root, rel)+tc.extra)
			}
			if tc.init != "" {
				const app = "Sample/SampleApp.swift"
				src := readRootFile(t, root, app)
				i := strings.Index(src, "(Bundle.main.object")
				j := strings.Index(src, `?? ""`) + len(`?? ""`)
				writeFile(t, root, app, src[:i]+tc.init+src[j:])
			}
			if tc.config != "" {
				writeFile(t, root, ".appstorys-cli.yaml", tc.config)
			}

			r, _ := runStatusJSON(t, root)
			c := wantStatus(t, r, "init.key", tc.status)
			if strings.Contains(c.Manual, step) != tc.step {
				t.Errorf("init.key = %+v, names the step: want %v", c, tc.step)
			}
			out, _ := runForCode(t, root, "init")
			if tc.config == "" && strings.Contains(out, step) != tc.step {
				t.Errorf("init names the step: want %v, in\n%s", tc.step, out)
			}
			if strings.Contains(c.Reason+c.Manual+out, "SECRET_VALUE") {
				t.Error("a value from the Info.plist is printed")
			}
		})
	}
}

// init doesn't change the version of a package that is there, so status must
// not send the developer to it for that.
func TestStatusSaysHowToLeaveAnOldIOSSDK(t *testing.T) {
	old := legacyCheck(t, legacyIOS("5.0.0", iosSDKImport, oldIOSInit), "sdk.dependency")
	if old.Status != CheckWarn || strings.Contains(old.Manual, "writes it into project.pbxproj") {
		t.Errorf("sdk.dependency = %+v, still says init installs the version", old)
	}
	inOrder(t, old.Manual, "5.0.6", "remove the old init call", "appstorys-cli init")

	// From 5.0.2 on the call is the same, so only the version changes.
	if c := legacyCheck(t, legacyIOS("5.0.4", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`), "sdk.dependency"); !strings.Contains(c.Manual, "5.0.6") || strings.Contains(c.Manual, "remove") {
		t.Errorf("sdk.dependency = %+v, want the version change only", c)
	}
	// Without the package, init does install it.
	if c := legacyCheck(t, legacyIOS("", iosSDKImport, ""), "sdk.dependency"); !strings.Contains(c.Manual, "`appstorys-cli init` writes it") {
		t.Errorf("sdk.dependency = %+v, want init named", c)
	}
}

func TestAnUnsupportedSDKVersionIsNotComplete(t *testing.T) {
	for _, tc := range []struct {
		platform project.Platform
		version  string
		want     bool
	}{
		{project.IOS, "5.0.0", false},
		{project.IOS, "5.0.6", true},
		{project.Flutter, "4.0.0", false},
		{project.ReactNative, "4.0.0", false},
		// The SDK's own version strings disagree, so which one is right isn't known.
		{project.Android, "3.7.2", true},
		// A newer one, or a range that can bring a supported one, isn't known to be old.
		{project.IOS, "5.0.7", true},
		{project.IOS, "5.0.99", true},
		{project.Flutter, "5.0.4", true},
		{project.Flutter, "5.0.1", false},
		{project.Flutter, ">=5.0.0 <6.0.0", true},
		{project.ReactNative, "^5.0.0", true},
		{project.ReactNative, "~5.0.0", true},
		{project.ReactNative, "5.x", true},
		{project.ReactNative, "^4.1.0", false},
	} {
		sm, err := symbols.LoadPlatform(string(tc.platform))
		if err != nil {
			t.Fatal(err)
		}
		c := dependencyCheck(tc.platform, sdkDependency{Found: true, Version: tc.version}, sm.SDKVersion, sm.AlsoSupported...)
		c.Platform = string(tc.platform)
		r := StatusReport{Checks: []StatusCheck{c, {ID: "lint", Status: CheckPass}, {ID: "init.location", Status: CheckWarn}}}
		summarize(&r)
		if r.Complete != tc.want {
			t.Errorf("%s SDK %s: Complete = %v, want %v", tc.platform, tc.version, r.Complete, tc.want)
		}
	}
}

// init asks for the package from the supported version on, so Swift Package
// Manager brings the newest release: what status says of it has to be right.
func TestStatusKnowsTheIOSReleaseThatInitInstalls(t *testing.T) {
	for version, want := range map[string]string{"5.0.6": CheckPass, "5.0.7": CheckPass, "5.0.99": CheckWarn} {
		c := legacyCheck(t, legacyIOS(version, iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`), "sdk.dependency")
		if c.Status != want {
			t.Errorf("SDK %s: sdk.dependency = %+v, want %s", version, c, want)
		}
	}
}

// status, init and doctor say the same of an app on an old SDK.
func TestInitAndDoctorNameTheOldSDKToo(t *testing.T) {
	root := writeFiles(t, legacyIOS("5.0.0", iosSDKImport, oldIOSInit))
	for _, command := range []string{"status", "init", "doctor"} {
		out, code := runForCode(t, root, command)
		if command == "init" && code != 0 || strings.Contains(out, "fail: the app depends on") {
			t.Errorf("%s exits %d: an old SDK is a warning, in\n%s", command, code, out)
		}
		if !strings.Contains(out, "this CLI only knows 5.0.6") || !strings.Contains(out, "remove the old init call") {
			t.Errorf("%s doesn't say how to leave the old SDK:\n%s", command, out)
		}
	}
	supported := writeFiles(t, legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`))
	for _, command := range []string{"init", "doctor"} {
		if out, _ := runForCode(t, supported, command); strings.Contains(out, "only knows") {
			t.Errorf("%s warns about a supported SDK:\n%s", command, out)
		}
	}
}

func TestStatusEndsWithWhatItCannotSee(t *testing.T) {
	last := func(checks ...StatusCheck) string {
		var out strings.Builder
		app := &App{Out: &out}
		r := StatusReport{Checks: checks}
		summarize(&r)
		if err := writeStatus(app, "table", r); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		return lines[len(lines)-1]
	}
	if s := last(StatusCheck{ID: "lint", Status: CheckPass}); !strings.Contains(s, "complete") || !strings.Contains(s, "may have missed") {
		t.Errorf("a complete report ends with %q, want a word on missed screens", s)
	}
	if s := last(StatusCheck{ID: "sdk.dependency", Status: CheckWarn, outdated: true}); !strings.Contains(s, "not complete") || !strings.Contains(s, "SDK version") {
		t.Errorf("an unsupported SDK ends with %q, want the version named", s)
	}
}

// --build is a request to compile the app, whether or not there was anything to
// write first.
func TestBuildRunsWithNothingToApply(t *testing.T) {
	for _, command := range []string{"init", "integrate"} {
		t.Run(command, func(t *testing.T) {
			root := setupApp(t)
			runRootCmd(t, root, "setup", "--apply", "--build=false")
			gitCommitNew(t, root)
			fakeXcode(t, "")
			out, code := runForCode(t, root, command, "--apply", "--build")
			if code != 0 || !strings.Contains(out, "Build        passed") {
				t.Errorf("exit %d, no build in\n%s", code, out)
			}
			// A preview never builds.
			if out, _ := runForCode(t, root, command, "--build"); strings.Contains(out, "Build        ") {
				t.Errorf("built without --apply:\n%s", out)
			}
		})
	}
}
