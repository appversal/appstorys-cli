package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"gopkg.in/yaml.v3"

	"github.com/appversal/appstorys-cli/internal/api"
	"github.com/appversal/appstorys-cli/internal/config"
)

// fakeBackend implements the contract the CLI expects: device-code login,
// whoami and report upload.
type fakeBackend struct {
	*httptest.Server
	appID      string
	pushStatus int

	mu      sync.Mutex
	pushes  [][]byte
	headers []http.Header
}

func newFakeBackend(t *testing.T) *fakeBackend {
	t.Helper()
	b := &fakeBackend{appID: "app-123", pushStatus: http.StatusCreated}
	mux := http.NewServeMux()
	mux.HandleFunc("/o/device-authorization/", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") != "cli-client" || r.Form.Get("scope") != "cli" {
			http.Error(w, "bad client or scope", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{
			"device_code": "dev-code", "user_code": "ABCD-EFGH",
			"verification_uri": b.URL + "/device", "expires_in": 60, "interval": 1,
		})
	})
	mux.HandleFunc("/o/token/", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("device_code") != "dev-code" {
			http.Error(w, "bad device code", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"access_token": "tok-1", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "ref-1"})
	})
	mux.HandleFunc("/api/v1/cli/whoami/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		writeJSON(w, map[string]any{"app_id": b.appID, "app_name": "Sample"})
	})
	mux.HandleFunc("/api/v1/cli/integration-reports/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		b.pushes = append(b.pushes, body)
		b.headers = append(b.headers, r.Header.Clone())
		b.mu.Unlock()
		w.WriteHeader(b.pushStatus)
		if b.pushStatus < 300 {
			writeJSON(w, map[string]any{"id": "r1", "dashboard_url": "https://dash.example/r1"})
		}
	})
	b.Server = httptest.NewServer(mux)
	t.Cleanup(b.Close)
	return b
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// linkedFixture copies a fixture app into a temp dir with an
// .appstorys-cli.yaml pointing at the fake backend.
func linkedFixture(t *testing.T, fixture string, b *fakeBackend) string {
	t.Helper()
	keyring.MockInit()
	api.DefaultRetryWait = time.Millisecond

	dir := t.TempDir()
	src := filepath.Join("../../testdata/fixtures", fixture)
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dir, rel), 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := "# keep this comment\nrules:\n  dynamic-name: off\napi:\n  url: " + b.URL + "\n  auth_url: " + b.URL + "\n  client_id: cli-client\n"
	if err := os.WriteFile(filepath.Join(dir, ".appstorys-cli.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func run(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := NewRootCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func readLink(t *testing.T, dir string) config.LinkConfig {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".appstorys-cli.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var c config.Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# keep this comment") || c.Rules["dynamic-name"] != "off" {
		t.Errorf("link rewrote the rest of the config:\n%s", data)
	}
	return c.Link
}

func TestLinkThenPush(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "flutter/routes-app", b)

	_, stderr, err := run(t, "--root", dir, "link")
	if err != nil {
		t.Fatalf("link: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "ABCD-EFGH") {
		t.Errorf("link didn't show the user code:\n%s", stderr)
	}
	link := readLink(t, dir)
	if link.AppID != "app-123" || link.AppName != "Sample" || len(link.PathKey) != 64 {
		t.Fatalf("link section = %+v", link)
	}

	// Re-linking keeps the path key, so hashes stay stable.
	if _, _, err := run(t, "--root", dir, "link"); err != nil {
		t.Fatal(err)
	}
	if readLink(t, dir).PathKey != link.PathKey {
		t.Error("re-linking the same app changed the path key")
	}

	_, stderr, err = run(t, "--root", dir, "status", "--push", "--actor", "agent")
	wantExit(t, err, ExitFindings) // routes-app has a failing screen; pushing doesn't hide that
	if !strings.Contains(stderr, "https://dash.example/r1") {
		t.Errorf("push result not shown:\n%s", stderr)
	}

	if len(b.pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(b.pushes))
	}
	body := string(b.pushes[0])
	for _, leak := range []string{"lib/settings_screen.dart", "lib/home_screen.dart", "pubspec.yaml", dir, "--root"} {
		if strings.Contains(body, leak) {
			t.Errorf("payload leaks %q:\n%s", leak, body)
		}
	}
	var p PushPayload
	if err := json.Unmarshal(b.pushes[0], &p); err != nil {
		t.Fatal(err)
	}
	if p.AppID != "app-123" || p.Actor != "agent" || p.SchemaVersion != 1 {
		t.Errorf("payload header = %+v", p)
	}
	var settings *PushCheck
	for i := range p.Checks {
		if p.Checks[i].ID == "screen.tracked:SettingsScreen" {
			settings = &p.Checks[i]
		}
	}
	if settings == nil || settings.Status != CheckFail || len(settings.FileHash) != 16 || !settings.HasFix {
		t.Errorf("SettingsScreen check = %+v", settings)
	}
	h := b.headers[0]
	if h.Get("Authorization") != "Bearer tok-1" || len(h.Get("Idempotency-Key")) != 64 {
		t.Errorf("headers = %v", h)
	}
}

func TestPushRefusesAnotherAccountsApp(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "flutter/routes-app", b)
	if _, _, err := run(t, "--root", dir, "link"); err != nil {
		t.Fatal(err)
	}

	b.appID = "someone-else"
	_, _, err := run(t, "--root", dir, "status", "--push")
	wantExit(t, err, ExitRefused)
	if len(b.pushes) != 0 {
		t.Error("pushed a report into a different account's app")
	}

	_, _, err = run(t, "--root", dir, "link")
	wantExit(t, err, ExitRefused)
}

func TestPushBackendErrorKeepsStatusExitCode(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "flutter/routes-app", b)
	if _, _, err := run(t, "--root", dir, "link"); err != nil {
		t.Fatal(err)
	}

	b.pushStatus = http.StatusBadGateway
	_, stderr, err := run(t, "--root", dir, "status", "--push")
	wantExit(t, err, ExitFindings)
	if !strings.Contains(stderr, "warning: couldn't push") {
		t.Errorf("no warning for a failed push:\n%s", stderr)
	}
	if len(b.pushes) != 3 {
		t.Errorf("attempts = %d, want 3 (one try plus two retries)", len(b.pushes))
	}
	keys := map[string]bool{}
	for _, h := range b.headers {
		keys[h.Get("Idempotency-Key")] = true
	}
	if len(keys) != 1 {
		t.Errorf("retries used %d different idempotency keys, want 1", len(keys))
	}
}

func TestPushNotLinked(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "flutter/routes-app", b)
	_, _, err := run(t, "--root", dir, "status", "--push")
	wantExit(t, err, ExitUsageOrConfig)
}

func TestPushDryRunSendsNothing(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "flutter/routes-app", b)

	stdout, _, err := run(t, "--root", dir, "status", "--push", "--dry-run")
	wantExit(t, err, ExitFindings)
	if len(b.pushes) != 0 {
		t.Error("--dry-run sent a report")
	}
	var p PushPayload
	if err := json.Unmarshal([]byte(stdout), &p); err != nil {
		t.Fatalf("dry run didn't print the payload: %v\n%s", err, stdout)
	}
	if len(p.Checks) == 0 || strings.Contains(stdout, "lib/settings_screen.dart") {
		t.Errorf("dry-run payload = %s", stdout)
	}
}

func TestEndpointsNotConfigured(t *testing.T) {
	dir := t.TempDir()
	_, _, err := run(t, "--root", dir, "link")
	wantExit(t, err, ExitUsageOrConfig)
}
