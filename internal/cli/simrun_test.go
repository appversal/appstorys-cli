package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeXcode puts stand-ins for xcodebuild and xcrun first on PATH. They act on
// files in the folder it returns: log.txt is what the app's SDK logs, a line
// each, `fail-<step>` makes a step fail, and calls.txt is what was run.
func fakeXcode(t *testing.T, log ...string) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("--run is for macOS")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"bin/xcodebuild": `#!/bin/bash
cd "$FAKE"; echo "xcodebuild $*" >> calls.txt
case "$*" in *-list*) echo '{"project":{"schemes":["Sample"]}}'; exit;; esac
[ -e fail-build ] && { echo "/x/A.swift:1:1: error: no such thing"; echo "** BUILD FAILED **"; exit 65; }
while [ $# -gt 0 ]; do [ "$1" = -derivedDataPath ] && D="$2"; shift; done
P="$D/Build/Products/Debug-iphonesimulator"; mkdir -p "$P/Sample.app"
[ -e fail-sdk ] || mkdir -p "$P/AppStorys_iOS.framework"
echo "export APPSTORYS_API_TOKEN\\=FAKEKEY"; echo "** BUILD SUCCEEDED **"
`,
		"bin/xcrun": `#!/bin/bash
cd "$FAKE"; echo "xcrun $*" >> calls.txt
if [ "$1" != simctl ]; then
  case "$*" in *--show-sdk-path*) echo /sdk;; *swiftc*) [ -e fail-helper ] && exit 1;; esac
  while [ $# -gt 0 ]; do [ "$1" = -o ] && touch "$2"; shift; done; exit 0
fi
[ -e "fail-$2" ] && { echo "$2 went wrong" >&2; exit 1; }
case "$2" in
list) cat devices.json;;
listapps) echo '{'; [ -e installed ] && echo "\"com.example.Sample\" = { Path = \"/c/new$(cat installed)/Sample.app\"; };"; echo '"com.other" = { Path = "/c/1/Sample.app"; }; }';;
install) echo $$ > installed;;
spawn) [ -e fail-reader ] && exit 1
  rm -f pid; echo 'Filtering the log data using "x"'
  while [ ! -e pid ]; do sleep 0.02; done
  echo '{"processID":1,"eventMessage":"Authentication successful - from another app"}'
  while IFS= read -r l; do echo "{\"processID\":$(cat pid),\"eventMessage\":\"$l\"}"; done < log.txt
  exec sleep 30;;
launch) echo "$SIMCTL_CHILD_DYLD_INSERT_LIBRARIES" > env.txt
  if [ -e app-stops ]; then sleep 0 >/dev/null 2>&1 & else sleep 20 >/dev/null 2>&1 & fi
  echo $! > pid.tmp; mv pid.tmp pid; echo "$5: $(cat pid)";;
terminate) kill "$(cat pid)" 2>/dev/null;;
esac
exit 0
`,
		"devices.json": `{"devices":{
"com.apple.CoreSimulator.SimRuntime.iOS-9-3":[{"name":"iPhone 5","udid":"OLD","state":"Shutdown","isAvailable":true}],
"com.apple.CoreSimulator.SimRuntime.iOS-26-3":[{"name":"iPad","udid":"PAD","state":"Booted","isAvailable":true},{"name":"iPhone 17","udid":"P17","state":"Booted","isAvailable":true},{"name":"iPhone 16e","udid":"P16","state":"Shutdown","isAvailable":true}]}}`,
		"log.txt": strings.Join(log, "\n") + "\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if len(log) == 0 {
		writeFile(t, dir, "log.txt", "")
	}
	t.Setenv("FAKE", dir)
	t.Setenv("HOME", filepath.Join(dir, "home")) // the cache folder
	t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	oldLimit, oldSettle := runLimit, runSettle
	runLimit, runSettle = 1500*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { runLimit, runSettle = oldLimit, oldSettle })
	return dir
}

func iosFixture(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	gitInitCommit(t, root)
	return root
}

func runForCode(t *testing.T, root string, args ...string) (string, int) {
	t.Helper()
	var out strings.Builder
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--root", root, "--no-color"}, args...))
	err := cmd.Execute()
	var c *CLIError
	switch {
	case err == nil:
		return out.String(), 0
	case errors.As(err, &c):
		return out.String() + err.Error(), c.Code
	}
	return out.String() + err.Error(), -1
}

func TestRunOnTheSimulator(t *testing.T) {
	for name, tc := range map[string]struct {
		log  []string
		file string // a stand-in's switch
		args []string
		code int
		want []string
	}{
		"works":                 {log: []string{logAuthing, logAuthOK, "Tracking screen (V2): Home"}, code: 0, want: []string{"Run          passed", "iPhone 17", `"Home"`}},
		"fails":                 {log: []string{logAuthing, logFailed}, code: 1, want: []string{"Run          FAILED", "KeychainError"}},
		"says nothing":          {code: 1, want: []string{"could not tell", "wrote nothing"}},
		"the app stops":         {file: "app-stops", code: 1, want: []string{"Run          FAILED", "stopped"}},
		"the build fails":       {file: "fail-build", code: 1, want: []string{"Build        FAILED", "Run          not run"}},
		"no log reader":         {log: []string{logAuthOK}, file: "fail-reader", code: 1, want: []string{"could not tell", "log"}},
		"no helper":             {log: []string{logAuthOK}, file: "fail-helper", code: 1, want: []string{"could not tell"}},
		"the SDK isn't in it":   {log: []string{logAuthOK}, file: "fail-sdk", code: 1, want: []string{"could not tell", "AppStorys_iOS"}},
		"it doesn't install":    {log: []string{logAuthOK}, file: "fail-install", code: 1, want: []string{"could not tell", "install went wrong"}},
		"another simulator":     {log: []string{logAuthOK}, args: []string{"--simulator", "iPhone 16e"}, code: 0, want: []string{"iPhone 16e", "started the simulator"}},
		"a simulator not there": {args: []string{"--simulator", "iPhone 99"}, code: 1, want: []string{"could not tell", "iPhone 99"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := fakeXcode(t, tc.log...)
			if tc.file != "" {
				writeFile(t, dir, tc.file, "")
			}
			root := iosFixture(t)
			out, code := runForCode(t, root, append([]string{"init", "--apply", "--run"}, tc.args...)...)
			if code != tc.code {
				t.Errorf("exit %d, want %d", code, tc.code)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("no %q", w)
				}
			}
			if strings.Contains(out, "FAKEKEY") {
				t.Error("the key is shown")
			}
			logs, _ := filepath.Glob(filepath.Join(dir, "home/Library/Caches/appstorys-cli/DerivedData/*/*.log"))
			for _, l := range logs {
				if data, _ := os.ReadFile(l); strings.Contains(string(data), "FAKEKEY") {
					t.Errorf("the key is in %s", l)
				}
			}
			if t.Failed() {
				t.Log(out)
			}
			if name != "works" {
				return
			}
			calls := readRootFile(t, dir, "calls.txt")
			if !strings.Contains(calls, "launch --terminate-running-process P17 com.example.Sample") || !strings.Contains(calls, "terminate P17 com.example.Sample") {
				t.Errorf("calls:\n%s", calls)
			}
			if env := readRootFile(t, dir, "env.txt"); !strings.Contains(env, ".dylib") {
				t.Errorf("launched with %q", env)
			}
			// Nothing for the run is left in the app or its config.
			if data, _ := os.ReadFile(filepath.Join(root, ".appstorys-cli.yaml")); strings.Contains(string(data), "key_confirmed") {
				t.Error("the run confirmed the key")
			}
			for _, s := range []string{"logLevel", "dylib"} {
				if strings.Contains(readRootFile(t, root, "Sample.xcodeproj/project.pbxproj"), s) {
					t.Errorf("%s in the project", s)
				}
			}
		})
	}
}

// With nothing left to write, --run still answers.
func TestRunWithNothingToApply(t *testing.T) {
	fakeXcode(t, logFailed)
	root := iosFixture(t)
	runRootCmd(t, root, "init", "--apply")
	for _, args := range [][]string{{"init", "--apply", "--run"}, {"doctor", "--run"}} {
		if out, code := runForCode(t, root, args...); code != 1 || !strings.Contains(out, "KeychainError") {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
	}
	out, _ := runForCode(t, root, "doctor", "--run", "--format", "json")
	if !strings.Contains(out, `"Check": "run"`) && !strings.Contains(out, `"Check":"run"`) {
		t.Errorf("no run row:\n%s", out)
	}
}

func TestRunNeedsApplyAndIOS(t *testing.T) {
	root := iosFixture(t)
	for _, c := range []string{"init", "integrate"} {
		if out, code := runForCode(t, root, c, "--run"); code != ExitUsageOrConfig || !strings.Contains(out, "doctor --run") {
			t.Errorf("%s: exit %d\n%s", c, code, out)
		}
	}
	flutter := filepath.Join(t.TempDir(), "app")
	copyDir(t, "../../testdata/fixtures/flutter/events-app", flutter)
	before := readRootFile(t, flutter, "lib/main.dart")
	gitInitCommit(t, flutter)
	if out, code := runForCode(t, flutter, "init", "--apply", "--run"); code != ExitUsageOrConfig || !strings.Contains(out, "iOS") {
		t.Errorf("flutter: exit %d\n%s", code, out)
	}
	if data := readRootFile(t, flutter, "lib/main.dart"); data != before {
		t.Error("it wrote before saying so")
	}
}
