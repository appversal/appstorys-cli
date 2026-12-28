package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/project"
)

const (
	samplePbx   = "Sample.xcodeproj/project.pbxproj"
	sampleSwift = "Sample/SampleApp.swift"
	plistEmpty  = `<plist version="1.0"><dict><key>Other</key><string>x</string></dict></plist>`
	plistFilled = `<plist version="1.0"><dict><key>AppStorysAPIToken</key><string>$(APPSTORYS_API_TOKEN)</string></dict></plist>`
	addsEntry   = "add the key AppStorysAPIToken"
)

// ownPlistApp is an app init has wired, whose target has an Info.plist of its
// own without the entry. edit changes its project file, call its init's key.
func ownPlistApp(t *testing.T, edit func(string) string, call string) string {
	t.Helper()
	root := keyFileOwnPlist(t, "Sample/My Info.plist")
	writeFile(t, root, "Sample/My Info.plist", plistEmpty)
	gitInitCommit(t, root)
	if edit != nil {
		writeFile(t, root, samplePbx, edit(readRootFile(t, root, samplePbx)))
	}
	if call != "" {
		src := readRootFile(t, root, sampleSwift)
		i, j := strings.Index(src, "(Bundle.main.object"), strings.Index(src, `?? ""`)+len(`?? ""`)
		writeFile(t, root, sampleSwift, src[:i]+call+src[j:])
	}
	return root
}

// keyFileOwnPlist is xcodeprojKeyFile for a target with an Info.plist of its own,
// named by setting.
func keyFileOwnPlist(t *testing.T, setting string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojKeyFile, root)
	if err := os.Remove(filepath.Join(root, iosPlistName)); err != nil { // 1.0.1 wrote none for such a target
		t.Fatal(err)
	}
	src := strings.ReplaceAll(readRootFile(t, root, samplePbx), "GENERATE_INFOPLIST_FILE = YES;", "")
	writeFile(t, root, samplePbx, strings.ReplaceAll(src, "INFOPLIST_FILE = "+iosPlistName+";", `INFOPLIST_FILE = "`+setting+`";`))
	return root
}

func swapped(old, with string) func(string) string {
	return func(s string) string { return strings.ReplaceAll(s, old, with) }
}

// Only a key that comes from the Info.plist and nowhere else can be called
// missing: an app that has another source for it is set up.
func TestTheEntryIsNeededOnlyWhenNothingElseHasTheKey(t *testing.T) {
	const read = `Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String`
	for name, tc := range map[string]struct {
		call, rest, member string
		status             string
	}{
		"the generated call":         {status: CheckFail},
		"infoDictionary":             {call: `Bundle.main.infoDictionary?["AppStorysAPIToken"] as? String ?? ""`, status: CheckFail},
		"over lines":                 {call: "(Bundle.main\n  .object(forInfoDictionaryKey: \"AppStorysAPIToken\") as? String) // the key\n  ?? \"\"", status: CheckFail},
		"a constant of the type":     {call: `Self.key`, member: `private static let key: String = (` + read + `) ?? ""`, status: CheckFail},
		"a constant of the file":     {call: `key`, rest: `let key = ` + read + ` ?? ""`, status: CheckFail},
		"a constant of another type": {call: `Keys.key`, rest: `enum Keys { static let key = ` + read + ` ?? "" }`, status: CheckFail},
		"a computed property":        {call: `Keys.key`, rest: `enum Keys { static var key: String { ` + read + ` ?? "" } }`, status: CheckFail},

		"a comment names it":         {call: `Secrets.key`, rest: `// not AppStorysAPIToken any more`, status: CheckUnknown},
		"another fallback":           {call: read + ` ?? Secrets.key`, status: CheckUnknown},
		"the environment":            {call: `ProcessInfo.processInfo.environment["AppStorysAPIToken"] ?? ""`, status: CheckUnknown},
		"a plist of its own":         {call: `secrets["AppStorysAPIToken"] as? String ?? ""`, status: CheckUnknown},
		"a nested dictionary":        {call: `(Bundle.main.infoDictionary?["Config"] as? [String: String])?["AppStorysAPIToken"] ?? ""`, status: CheckUnknown},
		"another bundle":             {call: `Bundle(for: X.self).object(forInfoDictionaryKey: "AppStorysAPIToken") as? String ?? ""`, status: CheckUnknown},
		"a constant that falls back": {call: `key`, rest: `let key = ` + read + ` ?? Secrets.key`, status: CheckUnknown},
		"a variable":                 {call: `key`, rest: `var key = ` + read + ` ?? ""`, status: CheckUnknown},
		"a parameter of that name":   {call: `{ key in key }(Secrets.key)`, rest: `let key = ` + read + ` ?? ""`, status: CheckUnknown},
		"one for each build":         {call: `key`, rest: "#if DEBUG\nlet key = " + read + " ?? \"\"\n#else\nlet key = Secrets.key\n#endif", status: CheckUnknown},
		"another type's constant":    {call: `Other.key`, rest: `enum Keys { static let key = ` + read + ` ?? "" }`, status: CheckUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			root := ownPlistApp(t, nil, tc.call)
			src := readRootFile(t, root, sampleSwift)
			src = strings.Replace(src, "struct SampleApp: App {", "struct SampleApp: App {\n    "+tc.member, 1)
			writeFile(t, root, sampleSwift, src+"\n"+tc.rest+"\n")
			r, _ := runStatusJSON(t, root)
			c := wantStatus(t, r, "init.key", tc.status)
			if strings.Contains(c.Manual, addsEntry) != (tc.status == CheckFail) {
				t.Errorf("init.key = %+v: names an entry the call may not need, or not one it does", c)
			}
		})
	}
}

// A call in a function whose parameter has the constant's name takes the
// parameter's value.
func TestAParameterHidesTheConstant(t *testing.T) {
	root := ownPlistApp(t, nil, "key")
	src := readRootFile(t, root, sampleSwift)
	i := strings.Index(src, "init() {")
	if i < 0 {
		t.Fatalf("no init in\n%s", src)
	}
	src = src[:i] + "init() { start(key: Secrets.key) }\n    func start(key: String) {" + src[i+len("init() {"):]
	writeFile(t, root, sampleSwift, src+"\nlet key = Bundle.main.object(forInfoDictionaryKey: \"AppStorysAPIToken\") as? String ?? \"\"\n")
	r, _ := runStatusJSON(t, root)
	wantStatus(t, r, "init.key", CheckUnknown)
}

// secondTarget adds an application target before the app's own, with an
// Info.plist of its own and the folder it compiles.
func secondTarget(plist, folder string) func(string) string {
	return func(s string) string {
		s = strings.Replace(s, "/* Begin PBXNativeTarget section */\n", `/* Begin PBXNativeTarget section */
		A00000000000000000000001 /* Clip */ = {
			isa = PBXNativeTarget;
			buildConfigurationList = A00000000000000000000002;
			buildPhases = (
			);
			fileSystemSynchronizedGroups = (
				`+folder+`,
			);
			name = Clip;
			productType = "com.apple.product-type.application.on-demand-install-capable";
		};
`, 1)
		s = strings.Replace(s, "/* Begin PBXFileSystemSynchronizedRootGroup section */\n", `/* Begin PBXFileSystemSynchronizedRootGroup section */
		A00000000000000000000004 /* Clip */ = {
			isa = PBXFileSystemSynchronizedRootGroup;
			path = Clip;
			sourceTree = "<group>";
		};
`, 1)
		s = strings.Replace(s, "				A10000000000000000000002 /* Sample */,\n				A10000000000000000000004", "				A00000000000000000000004 /* Clip */,\n				A10000000000000000000002 /* Sample */,\n				A10000000000000000000004", 1)
		s = strings.Replace(s, "/* Begin XCBuildConfiguration section */\n", `/* Begin XCBuildConfiguration section */
		A00000000000000000000003 /* Debug */ = {
			isa = XCBuildConfiguration;
			buildSettings = {
				INFOPLIST_FILE = `+plist+`;
			};
			name = Debug;
		};
`, 1)
		return strings.Replace(s, "/* Begin XCConfigurationList section */\n", `/* Begin XCConfigurationList section */
		A00000000000000000000002 = {
			isa = XCConfigurationList;
			buildConfigurations = (
				A00000000000000000000003 /* Debug */,
			);
			defaultConfigurationName = Debug;
		};
`, 1)
	}
}

// The Info.plist that counts is that of the target that compiles the init call.
func TestTheEntryIsLookedForInTheInitCallsTarget(t *testing.T) {
	const own, sample = "A00000000000000000000004", "A10000000000000000000002"
	for name, tc := range map[string]struct {
		clip, app, folder string
		status, names     string
	}{
		"the clip lacks it":          {plistEmpty, plistFilled, own, CheckUnknown, ""},
		"the app lacks it":           {plistFilled, plistEmpty, own, CheckFail, "Sample/My Info.plist"},
		"both compile it, one lacks": {plistEmpty, plistFilled, sample, CheckUnknown, ""},
		"both compile it, both lack": {plistEmpty, plistEmpty, sample, CheckUnknown, ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := ownPlistApp(t, secondTarget("Clip/Info.plist", tc.folder), "")
			writeFile(t, root, "Clip/Info.plist", tc.clip)
			writeFile(t, root, "Sample/My Info.plist", tc.app)
			r, _ := runStatusJSON(t, root)
			c := wantStatus(t, r, "init.key", tc.status)
			if tc.names != "" && (!strings.Contains(c.Manual, tc.names) || strings.Contains(c.Manual, "Clip/")) {
				t.Errorf("init.key = %+v, want only %s named", c, tc.names)
			}
		})
	}

	// A file no application target compiles says nothing of any Info.plist.
	root := ownPlistApp(t, swapped("				A10000000000000000000002 /* Sample */,\n			);\n			name = Sample;", "			);\n			name = Sample;"), "")
	r, _ := runStatusJSON(t, root)
	wantStatus(t, r, "init.key", CheckUnknown)
}

// scriptPhase adds a build phase that runs script, a shell script, to the target
// with id target, with more keys of its own.
func scriptPhase(target, script, more string) func(string) string {
	const id = "A1000000000000000000000D"
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(script)
	return func(s string) string {
		s = strings.Replace(s, "/* Begin PBXSourcesBuildPhase section */\n", `/* Begin PBXShellScriptBuildPhase section */
		`+id+` /* Script */ = {
			isa = PBXShellScriptBuildPhase;
			`+more+`
			shellPath = /bin/sh;
			shellScript = "`+escaped+`";
		};
/* End PBXShellScriptBuildPhase section */

/* Begin PBXSourcesBuildPhase section */
`, 1)
		at := strings.Index(s, "\t\t"+target+" /*")
		const phases = "buildPhases = (\n"
		i := at + strings.Index(s[at:], phases) + len(phases)
		return s[:i] + "\t\t\t\t" + id + " /* Script */,\n" + s[i:]
	}
}

const (
	sampleTarget = "A10000000000000000000005"
	clipTarget   = "A00000000000000000000001"
)

// What the build itself may add can't be called missing; confirming the key
// settles that, but not an entry that is certainly missing.
func TestAnEntryTheBuildMayAdd(t *testing.T) {
	inClip := func(script, more string) func(string) string {
		return func(s string) string {
			return scriptPhase(clipTarget, script, more)(secondTarget("Clip/Info.plist", "A00000000000000000000004")(s))
		}
	}
	in := func(script string) func(string) string { return scriptPhase(sampleTarget, script, "") }
	const crashlyticsInputs = "inputPaths = (\n\"$(TARGET_BUILD_DIR)/$(INFOPLIST_PATH)\",\n\"$(BUILT_PRODUCTS_DIR)/$(INFOPLIST_PATH)\",\n);"
	may := map[string]func(string) string{
		"a preprocessed plist":           swapped("INFOPLIST_FILE =", "INFOPLIST_PREPROCESS = YES;\n				INFOPLIST_FILE ="),
		"another file on devices":        swapped("INFOPLIST_FILE =", "\"INFOPLIST_FILE[sdk=iphoneos*]\" = Sample/Device.plist;\n				INFOPLIST_FILE ="),
		"a project script":               in("\"$SRCROOT/scripts/keys.sh\"\n"),
		"with braces":                    in("set -e\n\"${PROJECT_DIR}/scripts/set keys\" release\n"),
		"by a relative path":             in("echo hi\n./keys\n"),
		"by an interpreter":              in("if [ \"$CONFIGURATION\" = Release ]; then /usr/bin/ruby -W0 scripts/keys.rb; fi"),
		"by a shell's -c":                in("/bin/sh -c \"scripts/keys arg\""),
		"by a variable":                  in("DIR=\"${SRCROOT}/scripts\"\nexport RUN=\"$DIR/keys\"\n\"$RUN\""),
		"PlistBuddy":                     in("/usr/libexec/PlistBuddy -c \"Add :K string x\" \"$F\""),
		"PlistBuddy in another target":   inClip("/usr/libexec/PlistBuddy -c \"Add :K string x\" \"$F\"", ""),
		"plutil in another target":       inClip("plutil -insert K -string x \"$F\"", ""),
		"defaults in another target":     inClip("defaults write \"$F\" K x", ""),
		"a plist named in another":       inClip("cp a.plist \"$F\"", ""),
		"an output in another target":    inClip("fastlane keys", "outputPaths = (\n\"$(TARGET_BUILD_DIR)/$(INFOPLIST_PATH)\",\n);"),
		"an output that is the source's": inClip("fastlane keys", "outputPaths = (\n\"$(SRCROOT)/Sample/My Info.plist\",\n);"),
	}
	for name, script := range map[string]string{
		"a script beside the caller":   `"$PWD/bin/keys.sh"`,
		"a folder from a setting":      `"$SRCROOT/$TARGET_NAME/keys.sh"`,
		"a Swift script":               `xcrun --sdk macosx swift Scripts/keys.swift`,
		"a path git gives":             `"$(git rev-parse --show-toplevel)/scripts/keys.sh"`,
		"make":                         `make keys`,
		"fastlane":                     `bundle exec fastlane keys`,
		"an unknown program":           `keytool-x`,
		"after a known one":            "swiftlint\nkeytool-x",
		"on a known one's line":        `swiftlint && keytool-x`,
		"in a test":                    `if keytool-x; then echo ok; fi`,
		"in a string's command":        `echo "$(keytool-x)"`,
		"in backquotes":                "echo `keytool-x`",
		"a tool of the project's":      `"$SRCROOT/bin/swiftlint"`,
		"out of the packages' folder":  `"${PODS_ROOT}/../bin/swiftlint"`,
		"a run of the project's":       `"$SRCROOT/Crashlytics/run"`,
		"echo to a file":               `echo x >> "$F"`,
		"a known one to a file":        `swiftlint &> "$F"`,
		"a value from a command":       `F=$(uname -m)`,
		"a here-document":              "cat <<X\nx\nX",
		"a loop":                       `for f in a b; do echo $f; done`,
		"after brackets that are text": `echo [[ | keytool-x ]]`,
		"after an open test":           "[[ a\nkeytool-x\n[ b ]]",
		"one of two values":            "T=./keys\nif [ -n \"$A\" ]; then T=swiftlint; fi\n$T",
		"a quote that doesn't end":     `echo "x`,
		"a tool from a package":        "cd BuildTools\nswift run -c release swiftformat \"$SRCROOT\"",
		"a copy of Google's plist":     `cp a/GoogleService-Info.plist "$F"`,
	} {
		may[name] = in(script)
	}
	may["a script that isn't a shell's"] = func(s string) string {
		return strings.Replace(in("echo 1")(s), "shellPath = /bin/sh;", "shellPath = /usr/bin/ruby;", 1)
	}
	may["Google's plist and the app's"] = inClip(`cp GoogleService-Info.plist "$D/Info.plist"`, "")
	may["CocoaPods' own user phase"] = scriptPhase(sampleTarget, "keytool-x", "name = \"[CP-User] Keys\";")

	cannot := map[string]func(string) string{
		"SwiftLint, tested for":                in("if test -d \"/opt/homebrew/bin/\"; then\n  PATH=\"/opt/homebrew/bin/:${PATH}\"\nfi\nexport PATH\nif command -v swiftlint >/dev/null 2>&1; then\n  swiftlint\nelse\n  echo \"warning: none\" >&2\n  exit 0\nfi\n"),
		"SwiftLint, on conditions":             in("if [[ -z \"$CI\" && ( \"$CONFIGURATION\" == Debug || $A > 1 ) ]]; then /opt/homebrew/bin/swiftlint lint --quiet || true; fi"),
		"other tools":                          in("xcrun --sdk macosx swiftformat .\nmint run --silent realm/SwiftLint@0.50.0 lint\n(cd Sources; swiftgen config run)\nsourcery; periphery scan\n\"${PODS_ROOT}/Sentry/sentry-cli\" upload-dif x"),
		"Crashlytics' symbols":                 in("\"${PODS_ROOT}/FirebaseCrashlytics/upload-symbols\" -gsp \"${PROJECT_DIR}/GoogleService-Info.plist\" -p ios \"$DSYM\""),
		"Google's plist in another target":     inClip("cp GoogleService-Info-Prod.plist \"$D\"", "outputPaths = (\n\"$(TARGET_BUILD_DIR)/GoogleService-Info.plist\",\n);"),
		"an unknown program in another target": inClip("make keys", ""),
		"React Native's packages":              in("/bin/sh -c \"$REACT_NATIVE_PATH/scripts/xcode/with-environment.sh $REACT_NATIVE_PATH/scripts/react-native-xcode.sh\""),
		"nothing":                              nil,
		"SwiftLint":                            in("if [[ \"$(uname -m)\" == arm64 ]]; then\n    export PATH=\"/opt/homebrew/bin:$PATH\"\nfi\n\nif which swiftlint > /dev/null; then\n  swiftlint --config \"${SRCROOT}/.swiftlint.yml\" # see scripts/lint.sh\nelse\n  echo \"warning: SwiftLint not installed, see ./docs/lint\"\nfi\n"),
		"SwiftLint from Pods":                  in("\"${PODS_ROOT}/SwiftLint/swiftlint\"\n${SRCROOT}/Pods/SwiftFormat/swiftformat ."),
		"Crashlytics from Pods":                scriptPhase(sampleTarget, "\"${PODS_ROOT}/FirebaseCrashlytics/run\"\n", crashlyticsInputs),
		"Crashlytics from a package":           scriptPhase(sampleTarget, "\"${BUILD_DIR%/Build/*}/SourcePackages/checkouts/firebase-ios-sdk/Crashlytics/run\"\n", crashlyticsInputs),
		"Flutter":                              in("/bin/sh \"$FLUTTER_ROOT/packages/flutter_tools/bin/xcode_backend.sh\" build"),
		"React Native":                         in("set -e\nWITH_ENVIRONMENT=\"../node_modules/react-native/scripts/xcode/with-environment.sh\"\nREACT_NATIVE_XCODE=\"../node_modules/react-native/scripts/react-native-xcode.sh\"\n/bin/sh -c \"$WITH_ENVIRONMENT $REACT_NATIVE_XCODE\"\n"),
		"CocoaPods' own":                       scriptPhase(sampleTarget, "\"${PODS_ROOT}/Target Support Files/Pods-A/Pods-A-frameworks.sh\"\n", "name = \"[CP] Embed Pods Frameworks\";"),
		"a script of another target":           inClip("\"$SRCROOT/scripts/keys.sh\"", ""),
	}
	try := func(edit func(string) string, status, confirmed string) func(*testing.T) {
		return func(t *testing.T) {
			root := ownPlistApp(t, edit, "")
			r, _ := runStatusJSON(t, root)
			wantStatus(t, r, "init.key", status)
			writeFile(t, root, ".appstorys-cli.yaml", keyConfirmed)
			r, _ = runStatusJSON(t, root)
			wantStatus(t, r, "init.key", confirmed)
			if out, _ := runForCode(t, root, "init"); strings.Contains(out, addsEntry) != (confirmed == CheckFail) {
				t.Errorf("init, the key confirmed: names the entry: want %v, in\n%s", confirmed == CheckFail, out)
			}
		}
	}
	for name, edit := range may {
		t.Run(name, try(edit, CheckUnknown, CheckPass))
	}
	for name, edit := range cannot {
		t.Run(name, try(edit, CheckFail, CheckFail))
	}
}

// When it isn't clear whose init call it is, no one target's Info.plist is named
// as the one.
func TestEveryTargetsPlistIsNamedWhenTheTargetIsUnclear(t *testing.T) {
	const both = "A10000000000000000000002"
	for name, tc := range map[string]struct {
		clip, app string
		names     []string
	}{
		"both lack it":     {plistEmpty, plistEmpty, []string{"Clip/Info.plist", "Sample/My Info.plist"}},
		"the app lacks it": {plistFilled, plistEmpty, []string{"Sample/My Info.plist"}},
		"neither":          {plistFilled, plistFilled, nil},
	} {
		t.Run(name, func(t *testing.T) {
			root := ownPlistApp(t, secondTarget("Clip/Info.plist", both), "")
			writeFile(t, root, "Clip/Info.plist", tc.clip)
			writeFile(t, root, "Sample/My Info.plist", tc.app)
			r, _ := runStatusJSON(t, root)
			c := wantStatus(t, r, "init.key", CheckUnknown)
			out, _ := runForCode(t, root, "init")
			for _, text := range []string{c.Manual, out} {
				if strings.Count(text, addsEntry) != len(tc.names) {
					t.Errorf("want the steps for %v, in\n%s", tc.names, text)
				}
				for _, n := range tc.names {
					if !strings.Contains(text, n) {
						t.Errorf("%s isn't named in\n%s", n, text)
					}
				}
			}
		})
	}
}

// Of two constants with one name, or a type whose own members are elsewhere, the
// CLI can't say which the call means.
func TestAConstantThatMayBeAnother(t *testing.T) {
	const global = "let key = Bundle.main.object(forInfoDictionaryKey: \"AppStorysAPIToken\") as? String ?? \"\"\n"
	for name, src := range map[string]string{
		"the type has its own":  "struct S { let key = Secrets.k }\nextension S {\n  func start() { AppStorys.initialize(apiKey: key, userID: \"u\") }\n}\n",
		"the type is elsewhere": "extension S {\n  func start() { AppStorys.initialize(apiKey: key, userID: \"u\") }\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := ownPlistApp(t, nil, "")
			writeFile(t, root, sampleSwift, "import SwiftUI\nimport AppStorys_iOS\n"+global+src)
			r, _ := runStatusJSON(t, root)
			wantStatus(t, r, "init.key", CheckUnknown)
		})
	}
}

// Nothing status --push sends names a file of the app's.
func TestPushDoesNotNameTheInfoPlist(t *testing.T) {
	root := ownPlistApp(t, nil, "")
	report, err := buildStatus(&App{Config: &config.Config{}, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(report, "init.key")
	if c.Status != CheckFail || !strings.Contains(c.Manual, "Sample/My Info.plist") {
		t.Fatalf("init.key = %+v, want a failure that names the file in Manual", c)
	}
	sent, err := json.Marshal(buildPushPayload(report, "app", "key", "", PushGit{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"My Info", "Sample"} {
		if strings.Contains(string(sent), name) {
			t.Errorf("the payload has %q:\n%s", name, sent)
		}
	}
}

// secondConfiguration adds a Release configuration with an Info.plist of its own.
func secondConfiguration(plist string) func(string) string {
	return func(s string) string {
		s = strings.Replace(s, "				A1000000000000000000000C /* Debug */,\n", "				A1000000000000000000000C /* Debug */,\n				A1000000000000000000000E /* Release */,\n", 1)
		return strings.Replace(s, "/* End XCBuildConfiguration section */", `		A1000000000000000000000E /* Release */ = {
			isa = XCBuildConfiguration;
			buildSettings = {
				INFOPLIST_FILE = `+plist+`;
			};
			name = Release;
		};
/* End XCBuildConfiguration section */`, 1)
	}
}

func TestTheConfigurationWithoutTheEntryIsNamed(t *testing.T) {
	root := ownPlistApp(t, secondConfiguration("Sample/Release.plist"), "")
	writeFile(t, root, "Sample/My Info.plist", plistFilled)
	writeFile(t, root, "Sample/Release.plist", plistEmpty)
	r, _ := runStatusJSON(t, root)
	c := wantStatus(t, r, "init.key", CheckFail)
	if !strings.Contains(c.Manual, "Sample/Release.plist, the Release configuration's") || strings.Contains(c.Manual, "My Info") {
		t.Errorf("Manual = %q, want only Release's file, with its configuration", c.Manual)
	}

	// Both the same file: the configuration says nothing.
	root = ownPlistApp(t, secondConfiguration(`"Sample/My Info.plist"`), "")
	r, _ = runStatusJSON(t, root)
	c = wantStatus(t, r, "init.key", CheckFail)
	if strings.Contains(c.Manual, "configuration's") || strings.Count(c.Manual, addsEntry) != 1 {
		t.Errorf("Manual = %q, want one step and no configuration", c.Manual)
	}
}

// A path the CLI can't place inside the project is left alone, and the plist
// init writes is known to have the entry.
func TestInfoPlistEntryGuards(t *testing.T) {
	root := writeFiles(t, map[string]string{"App/Info.plist": plistEmpty, "Info.plist": plistEmpty})
	for setting, want := range map[string]plistEntry{
		"Info.plist":                plistMissing,
		"${SRCROOT}/Info.plist":     plistMissing,
		"$(PROJECT_DIR)/Info.plist": plistMissing,
		"$(TARGET_NAME)/Info.plist": plistUnread,
		"../Info.plist":             plistMissing, // beside the project's folder, still in the app's
		"../../Info.plist":          plistUnread,
		"/Info.plist":               plistUnread,
	} {
		if got := infoPlistEntry(root, "App/A.xcodeproj/project.pbxproj", setting); got != want {
			t.Errorf("%s: %v, want %v", setting, got, want)
		}
	}

	r, _ := runStatusJSON(t, ownPlistApp(t, swapped(`"Sample/My Info.plist"`, iosPlistName), ""))
	if c := wantStatus(t, r, "init.key", CheckUnknown); strings.Contains(c.Manual, addsEntry) {
		t.Errorf("Manual = %q, want no step for the plist init writes", c.Manual)
	}
}

// init speaks of the key as status does.
func TestInitSaysWhatStatusSaysOfTheKey(t *testing.T) {
	root := ownPlistApp(t, nil, "")
	out, _ := runForCode(t, root, "init")
	if !strings.Contains(out, addsEntry) || strings.Contains(out, "can't tell") || !strings.Contains(out, "AppStorys.xcconfig") {
		t.Errorf("init on a missing entry:\n%s", out)
	}
	writeFile(t, root, ".appstorys-cli.yaml", keyConfirmed)
	out, _ = runForCode(t, root, "init")
	if !strings.Contains(out, addsEntry) || strings.Contains(out, "key_confirmed") || strings.Contains(out, "isn't repeated") || strings.Contains(out, "paste your") {
		t.Errorf("init on a missing entry, the key confirmed:\n%s", out)
	}
	writeFile(t, root, "Sample/My Info.plist", plistFilled)
	if out, _ = runForCode(t, root, "init"); strings.Contains(out, "API key") {
		t.Errorf("init repeats a step that is done:\n%s", out)
	}
}

// The first run asks for no entry: the call it writes doesn't read one.
func TestFirstInitAsksForNoEntry(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	writeFile(t, root, samplePbx, strings.ReplaceAll(readRootFile(t, root, samplePbx), "GENERATE_INFOPLIST_FILE = YES;", "INFOPLIST_FILE = Sample/Info.plist;"))
	writeFile(t, root, "Sample/Info.plist", plistEmpty)
	if out, _ := runForCode(t, root, "init"); strings.Contains(out, addsEntry) || !strings.Contains(out, "YOUR_API_KEY") {
		t.Errorf("asks for the entry, or not for the key, in\n%s", out)
	}
}

// XcodeGen and Tuist apps declare the version elsewhere, and their old init call
// has to go as well.
func TestAnOldSDKInAGeneratedProject(t *testing.T) {
	app := "import AppStorys_iOS\nimport SwiftUI\n@main struct A: App {\n  init() { " + oldIOSInit + " }\n  var body: some Scene { WindowGroup { Text(\"x\") } }\n}\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"XcodeGen": {map[string]string{"project.yml": "name: A\npackages:\n  AppStorys_iOS:\n    url: https://github.com/appversal/Appstorys_iOS\n    exactVersion: 5.0.0\ntargets:\n  A:\n    type: application\n    platform: iOS\n    sources: [A]\n    dependencies:\n      - package: AppStorys_iOS\n"}, []string{"5.0.7", "project.yml", "xcodegen generate"}},
		"Tuist": {map[string]string{
			"Tuist.swift":         "import ProjectDescription\nlet tuist = Tuist()\n",
			"Tuist/Package.swift": "import PackageDescription\nlet package = Package(name: \"A\", dependencies: [.package(url: \"https://github.com/appversal/Appstorys_iOS\", exact: \"5.0.0\")])\n",
			"Project.swift":       "import ProjectDescription\nlet project = Project(name: \"A\", targets: [.target(name: \"A\", destinations: .iOS, product: .app, bundleId: \"a\", sources: [\"A/**\"], dependencies: [.external(name: \"AppStorys_iOS\")])])\n",
		}, []string{"5.0.7", "tuist install", "tuist generate"}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.files["A/App.swift"] = app
			report, err := buildStatus(&App{Config: &config.Config{}, Root: writeFiles(t, tc.files)})
			if err != nil {
				t.Fatal(err)
			}
			c := findCheck(report, "sdk.dependency")
			if c.Status != CheckWarn {
				t.Fatalf("sdk.dependency = %+v", c)
			}
			inOrder(t, c.Manual, append(tc.want, "remove the old init call", "appstorys-cli init")...)
			if strings.Contains(c.Manual, "add ") || !unsupportedSDK(report) {
				t.Errorf("Manual = %q, outdated = %v: the package is there, at an old version", c.Manual, unsupportedSDK(report))
			}
		})
	}
}

// A minimum the project declares isn't the version it resolves.
func TestADeclaredIOSMinimumIsNotAKnownVersion(t *testing.T) {
	root := setupApp(t)
	runRootCmd(t, root, "init", "--apply")
	src := readRootFile(t, root, samplePbx)
	old := strings.Replace(src, "minimumVersion = 5.0.7", "minimumVersion = 5.0.4", 1)
	if old == src {
		t.Fatalf("no minimumVersion in\n%s", src)
	}
	writeFile(t, root, samplePbx, old)
	check := func(want bool) {
		t.Helper()
		report, err := buildStatus(&App{Config: &config.Config{}, Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if c := findCheck(report, "sdk.dependency"); c.Status != CheckWarn || unsupportedSDK(report) != want {
			t.Errorf("sdk.dependency = %+v, known to be old: %v, want %v", c, unsupportedSDK(report), want)
		}
	}
	check(false)
	writeFile(t, root, "Sample.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved",
		`{"pins":[{"identity":"appstorys_ios","kind":"remoteSourceControl","location":"https://github.com/appversal/Appstorys_iOS","state":{"revision":"x","version":"5.0.4"}}],"version":2}`)
	check(true)
}

// --build says so where it can't do anything, and fails when the app does.
func TestBuildWithNothingToApplyFailsAndSaysWhere(t *testing.T) {
	android := filepath.Join(t.TempDir(), "app")
	copyDir(t, filepath.Join("..", "..", "testdata", "fixtures", "android", "sample-app"), android)
	gitInitCommit(t, android)
	out, code := runForCode(t, android, "init", "--apply", "--build")
	if code != 0 || strings.Count(out, "--build is for iOS apps") != 1 {
		t.Errorf("Android: exit %d, want one line that nothing was built, in\n%s", code, out)
	}
	if out, _ := runForCode(t, android, "init", "--apply"); strings.Contains(out, "--build") {
		t.Errorf("Android, no --build:\n%s", out)
	}

	for _, command := range []string{"init", "integrate"} {
		root := setupApp(t)
		runRootCmd(t, root, "setup", "--apply", "--build=false")
		gitCommitNew(t, root)
		writeFile(t, fakeXcode(t, ""), "fail-build", "")
		if out, code := runForCode(t, root, command, "--apply", "--build"); code != 1 || !strings.Contains(out, "FAILED") {
			t.Errorf("%s: exit %d, want the failed build, in\n%s", command, code, out)
		}
	}
}

func TestPBXAppTargetsCompiling(t *testing.T) {
	root := ownPlistApp(t, secondTarget("Clip/Info.plist", "A00000000000000000000004"), "")
	for file, want := range map[string]string{
		sampleSwift:         "A10000000000000000000005",
		"Clip/Clip.swift":   "A00000000000000000000001",
		"Samples/App.swift": "",
	} {
		if got := strings.Join(project.PBXAppTargetsCompiling(root, samplePbx, file), " "); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
}
