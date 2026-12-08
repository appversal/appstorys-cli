package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// verifyFixture is the Android sample app (screens "Home Screen" and
// "Settings Screen") with the SDK dependency added, linked to the fake
// backend.
func verifyFixture(t *testing.T, b *fakeBackend) string {
	t.Helper()
	verifyPollInterval = 5 * time.Millisecond
	sessDir := t.TempDir()
	verifySessionDir = func() string { return sessDir }
	dir := linkedFixture(t, "android/sample-app", b)
	gradle := "dependencies {\n    implementation(\"com.github.appversal:AppStorys-Android-SDK-Downgraded:5.0.2\")\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "app", "build.gradle.kts"), []byte(gradle), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := run(t, "--root", dir, "link"); err != nil {
		t.Fatalf("link: %v\n%s", err, stderr)
	}
	return dir
}

func screen(name, image string) map[string]any {
	return map[string]any{"screen_id": 1, "screen_name": name, "image": image}
}

func checkByID(t *testing.T, r StatusReport, id string) StatusCheck {
	t.Helper()
	c := findCheck(r, id)
	if c == nil {
		t.Fatalf("no %s check; have %+v", id, r.Checks)
	}
	return *c
}

func TestVerifyComparesCapturesWithCode(t *testing.T) {
	b := newFakeBackend(t)
	b.testUsers = []map[string]any{{"id": "u1", "name": "Dev", "screen_capture_enabled": false}}
	b.screens = func(n int) []map[string]any {
		// Captured before verify started; Android matches names case-insensitively.
		list := []map[string]any{screen("home screen", "https://img/home-old.png")}
		if n >= 2 { // the developer taps Capture screen on two screens
			list = append(list, screen("Settings Screen", "https://img/settings-1.png"), screen("Checkout", "https://img/checkout-1.png"))
		}
		return list
	}
	dir := verifyFixture(t, b)

	stdout, stderr, err := run(t, "--root", dir, "verify", "--wait", "300ms", "--format", "json")
	wantExit(t, err, ExitFindings) // "Checkout" isn't in the code

	var env struct{ Data StatusReport }
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	r := env.Data
	if c := checkByID(t, r, "runtime.screen.captured:Home Screen"); c.Status != CheckPass || !strings.Contains(c.Reason, "before this verify session") {
		t.Errorf("Home Screen = %+v, want pass, captured earlier", c)
	}
	if c := checkByID(t, r, "runtime.screen.captured:Settings Screen"); c.Status != CheckPass || c.Reason != "captured during this verify session" {
		t.Errorf("Settings Screen = %+v, want pass this run", c)
	}
	if c := checkByID(t, r, "runtime.screen.unexpected:Checkout"); c.Status != CheckFail {
		t.Errorf("Checkout = %+v, want fail", c)
	}
	if findCheck(r, "init.present") == nil {
		t.Error("verify's report dropped the code checks")
	}

	if got := b.called("/api/v1/users/enable-screen-capture/"); len(got) != 1 || !strings.Contains(got[0], `"u1"`) {
		t.Errorf("enable calls = %v", got)
	}
	if got := b.called("/api/v1/users/disable-screen-capture/"); len(got) != 1 {
		t.Errorf("screen capture wasn't turned off again: %v\n%s", got, stderr)
	}
	if !strings.Contains(stderr, "✓ Settings Screen captured") || !strings.Contains(stderr, "✗ Checkout captured") {
		t.Errorf("progress not shown:\n%s", stderr)
	}
}

func TestVerifySnapshotLeavesEnabledCaptureAlone(t *testing.T) {
	b := newFakeBackend(t)
	b.testUsers = []map[string]any{{"id": 42, "name": "Dev", "screen_capture_enabled": true}} // numeric id
	dir := verifyFixture(t, b)

	stdout, _, err := run(t, "--root", dir, "verify", "--format", "json")
	wantExit(t, err, ExitOK) // nothing captured is unknown, not a failure
	var env struct{ Data StatusReport }
	_ = json.Unmarshal([]byte(stdout), &env)
	if c := checkByID(t, env.Data, "runtime.screen.captured:Settings Screen"); c.Status != CheckUnknown {
		t.Errorf("uncaptured screen = %+v, want unknown", c)
	}
	if env.Data.Complete {
		t.Error("Complete with uncaptured screens")
	}
	if len(b.called("/api/v1/users/enable-screen-capture/"))+len(b.called("/api/v1/users/disable-screen-capture/")) != 0 {
		t.Error("verify changed screen capture for a user that already had it on")
	}
}

func TestVerifyTestUserSelection(t *testing.T) {
	b := newFakeBackend(t)
	b.testUsers = []map[string]any{{"id": "a"}, {"id": "b"}}
	dir := verifyFixture(t, b)

	_, _, err := run(t, "--root", dir, "verify", "--format", "json")
	wantExit(t, err, ExitUsageOrConfig)
	if !strings.Contains(err.Error(), "a, b") {
		t.Errorf("error doesn't list the test users: %v", err)
	}
	if len(b.called("/api/v1/users/enable-screen-capture/")) != 0 {
		t.Error("guessed a test user")
	}

	_, stderr, err := run(t, "--root", dir, "verify", "--format", "json", "--user", "new-dev")
	wantExit(t, err, ExitOK)
	if got := b.called("/api/v1/users/add-test-users/"); len(got) != 1 || !strings.Contains(got[0], `"new-dev"`) {
		t.Errorf("add calls = %v\n%s", got, stderr)
	}
}

func TestVerifyStopsOnCodeFailures(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "android/sample-app", b) // no SDK dependency
	if _, _, err := run(t, "--root", dir, "link"); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(t, "--root", dir, "verify")
	wantExit(t, err, ExitFindings)
	if !strings.Contains(err.Error(), "sdk.dependency") {
		t.Errorf("err = %v", err)
	}
	if len(b.called("/api/v1/users/enable-screen-capture/")) != 0 {
		t.Error("turned on capture although the code isn't ready")
	}
}

// An agent's flow: one-shot snapshots across separate calls, sharing one
// baseline, with capture left on until it's explicitly finished.
func TestVerifySnapshotsShareASession(t *testing.T) {
	b := newFakeBackend(t)
	b.testUsers = []map[string]any{{"id": "u1", "screen_capture_enabled": false}}
	captured := false
	b.screens = func(int) []map[string]any {
		if !captured {
			return nil
		}
		return []map[string]any{screen("Settings Screen", "https://img/s1.png"), screen("Checkout", "https://img/c1.png")}
	}
	dir := verifyFixture(t, b)

	_, stderr, err := run(t, "--root", dir, "verify", "--format", "json")
	wantExit(t, err, ExitOK)
	if len(b.called("/api/v1/users/enable-screen-capture/")) != 1 || len(b.called("/api/v1/users/disable-screen-capture/")) != 0 {
		t.Fatalf("first snapshot should turn capture on and leave it on:\n%s", stderr)
	}

	// The developer captures; the agent checks again. The user now has
	// capture on, as the backend would report.
	captured = true
	b.testUsers[0]["screen_capture_enabled"] = true
	stdout, _, err := run(t, "--root", dir, "verify", "--format", "json")
	wantExit(t, err, ExitFindings)
	var env struct{ Data StatusReport }
	_ = json.Unmarshal([]byte(stdout), &env)
	if c := checkByID(t, env.Data, "runtime.screen.unexpected:Checkout"); c.Status != CheckFail {
		t.Errorf("Checkout = %+v; the second call must judge against the first call's baseline", c)
	}

	_, _, _ = run(t, "--root", dir, "verify", "--format", "json", "--keep-capture=false")
	if len(b.called("/api/v1/users/disable-screen-capture/")) != 1 {
		t.Error("--keep-capture=false didn't turn capture off")
	}
	if _, err := os.Stat(verifySessionPath("app-123")); !os.IsNotExist(err) {
		t.Error("the session wasn't removed when capture was turned off")
	}
}

func TestVerifyReportsCaptureNotEnabled(t *testing.T) {
	b := newFakeBackend(t)
	b.testUsers = []map[string]any{{"id": "u1", "screen_capture_enabled": false}}
	b.captureRefused = true // 207: nobody updated
	dir := verifyFixture(t, b)

	_, _, err := run(t, "--root", dir, "verify", "--format", "json")
	if err == nil || !strings.Contains(err.Error(), "didn't update test user u1") {
		t.Fatalf("err = %v, want the 207 reported", err)
	}
	if len(b.called("/api/v1/users/disable-screen-capture/")) != 0 {
		t.Error("turned capture off after failing to turn it on")
	}
}
