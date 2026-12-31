package cli

import (
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// The real user id goes in when the config has it, and the developer is told
// about it when not.
func TestInitUserID(t *testing.T) {
	ios := map[string]string{
		"new init": legacyIOS("5.0.6", "", "")["Package.swift"],
	}
	app := "import SwiftUI\n@main struct A: App {\n  var body: some Scene { WindowGroup { Text(\"x\") } }\n}\n"
	withInit := "import SwiftUI\n@main struct A: App {\n  init() {\n    setup()\n  }\n  var body: some Scene { WindowGroup { Text(\"x\") } }\n}\n"
	for name, src := range map[string]string{"no init yet": app, "an init": withInit} {
		t.Run("ios, "+name, func(t *testing.T) {
			files := map[string]string{"Package.swift": ios["new init"], "Sources/A/App.swift": src}
			out, err := cliRun(t, writeFiles(t, files), "init")
			if err != nil || !strings.Contains(out, `userID: "YOUR_USER_ID"`) || !strings.Contains(out, "init.user_id_expr") {
				t.Errorf("init doesn't ask for the user id (%v):\n%s", err, out)
			}
			files[".appstorys-cli.yaml"] = "init:\n  user_id_expr: Session.current.id\n"
			out, err = cliRun(t, writeFiles(t, files), "init")
			if err != nil || !strings.Contains(out, "userID: Session.current.id\n") || strings.Contains(out, "init.user_id_expr") {
				t.Errorf("init doesn't pass init.user_id_expr (%v):\n%s", err, out)
			}
		})
	}

	// The Android SDK's parameter for it isn't known, so it isn't guessed.
	files := legacyAndroid(androidDep, "", "")
	for _, cfg := range []string{"", "init:\n  user_id_expr: Session.id\n"} {
		files[".appstorys-cli.yaml"] = "version: 1\n" + cfg
		out, err := cliRun(t, writeFiles(t, files), "init")
		if err != nil || !strings.Contains(out, "signed-in user's id") {
			t.Errorf("android init doesn't mention the user id (%v):\n%s", err, out)
		}
		if strings.Contains(out, "Session.id") || (cfg != "") != strings.Contains(out, "init.user_id_expr") {
			t.Errorf("android init with %q:\n%s", cfg, out)
		}
	}
}

// Following the advice must not end in the same warning: a caret lets pub pick
// any later release, which the CLI may not know.
func TestFlutterVersionAdvice(t *testing.T) {
	sm, err := symbols.LoadPlatform(string(project.Flutter))
	if err != nil {
		t.Fatal(err)
	}
	check := func(d sdkDependency) StatusCheck {
		return dependencyCheck(project.Flutter, d, sm.SDKVersion, sm.AlsoSupported...)
	}
	for _, d := range []sdkDependency{{}, {Found: true, Version: "5.0.9"}} {
		c := check(d)
		if !strings.Contains(c.Manual, "`appstorys_sdk_3_0: 5.0.5`") || strings.Contains(c.Manual, "^") {
			t.Errorf("%+v: Manual = %q, want the exact version", d, c.Manual)
		}
	}
	if c := check(sdkDependency{Found: true, Version: "5.0.5"}); c.Status != CheckPass || c.Reason != "" {
		t.Errorf("5.0.5: %+v, want a plain pass", c)
	}
	// The older ones still work, but status says there is a newer one.
	for _, v := range []string{"5.0.2", "5.0.3"} {
		if c := check(sdkDependency{Found: true, Version: v}); c.Status != CheckPass || !strings.Contains(c.Reason, "update available") || !strings.Contains(c.Reason, "5.0.5") {
			t.Errorf("%s: %+v, want a pass that names 5.0.5", v, c)
		}
	}
	if c := check(sdkDependency{Found: true, Version: "5.0.4-dev.3"}); c.Status != CheckWarn || !strings.Contains(c.Reason, "5.0.3") {
		t.Errorf("5.0.4-dev.3: %+v, want a warning that names what is known", c)
	}
}
