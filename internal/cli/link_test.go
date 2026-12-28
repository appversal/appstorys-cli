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
	"regexp"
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

	// verify: screens returns the screen list for the nth list-screens
	// call (0-based); calls records every request body by path.
	screens   func(n int) []map[string]any
	testUsers []map[string]any
	listCalls int
	calls     map[string][]string
	// captureRefused makes enable/disable answer 207 with nothing updated.
	captureRefused bool
	// apiKeys is what GET /api/v1/cli/api-keys/ returns; apiKeyCreateStatus
	// makes POST create fail with that status; apiKeyNoToken makes the
	// create answer omit the one-time token.
	apiKeys            []map[string]any
	apiKeyCreateStatus int
	apiKeyNoToken      bool
}

func (b *fakeBackend) called(path string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls[path]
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
	record := func(r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		if b.calls == nil {
			b.calls = map[string][]string{}
		}
		b.calls[r.URL.Path] = append(b.calls[r.URL.Path], string(body))
		b.mu.Unlock()
	}
	mux.HandleFunc("/api/v1/appinfo/list-screens/", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		n := b.listCalls
		b.listCalls++
		b.mu.Unlock()
		var list []map[string]any
		if b.screens != nil {
			list = b.screens(n)
		}
		writeJSON(w, map[string]any{"screenList": list})
	})
	mux.HandleFunc("/api/v1/users/list-test-users/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"test_users": b.testUsers})
	})
	apiKeysPath := "/api/v1/cli/api-keys/"
	mux.HandleFunc(apiKeysPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == apiKeysPath && r.Method == http.MethodGet:
			list := b.apiKeys
			if list == nil {
				list = []map[string]any{}
			}
			writeJSON(w, list)
		case r.URL.Path == apiKeysPath && r.Method == http.MethodPost:
			record(r)
			if b.apiKeyCreateStatus != 0 {
				http.Error(w, "nope", b.apiKeyCreateStatus)
				return
			}
			created := map[string]any{
				"id": "key-uuid-1", "key_id": "abcd1234abcd1234", "name": "laptop",
				"scopes": []string{}, "created_at": "2026-12-28T10:00:00Z",
				"is_active": true, "token": "apstr_live_abcd1234abcd1234_sec-ret",
			}
			if b.apiKeyNoToken {
				delete(created, "token")
			}
			writeJSON(w, created)
		case strings.HasSuffix(r.URL.Path, "/revoke/"):
			record(r)
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, apiKeysPath), "/revoke/")
			for _, k := range b.apiKeys {
				if k["id"] == id {
					revoked := map[string]any{}
					for key, v := range k {
						revoked[key] = v
					}
					revoked["revoked_at"] = "2026-12-28T11:00:00Z"
					revoked["is_active"] = false
					writeJSON(w, revoked)
					return
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	for _, p := range []string{"/api/v1/users/add-test-users/", "/api/v1/users/enable-screen-capture/", "/api/v1/users/disable-screen-capture/"} {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			record(r)
			if b.captureRefused && strings.Contains(r.URL.Path, "screen-capture") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusMultiStatus)
				_ = json.NewEncoder(w).Encode(map[string]any{"warning": "Screen capture enabled for some users, but not all.", "updated": 0, "expected": 1})
				return
			}
			writeJSON(w, map[string]any{"success": "ok"})
		})
	}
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
	if h.Get("Authorization") != "Bearer tok-1" || !uuidRE.MatchString(h.Get("Idempotency-Key")) {
		t.Errorf("headers = %v", h)
	}
}

// A config link can't edit is found before the login, not after it.
func TestLinkChecksTheConfigFirst(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "flutter/routes-app", b)
	cfg := "{api: {url: " + b.URL + ", auth_url: " + b.URL + ", client_id: cli-client}}\n"
	if err := os.WriteFile(filepath.Join(dir, ".appstorys-cli.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := run(t, "--root", dir, "link")
	wantExit(t, err, ExitUsageOrConfig)
	if strings.Contains(stderr, "ABCD-EFGH") || !strings.Contains(err.Error(), "run the command again") {
		t.Errorf("err = %v, stderr:\n%s", err, stderr)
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

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestEndpointsNotConfigured(t *testing.T) {
	// With no defaults (a build pointed nowhere) and no config, link
	// refuses instead of guessing.
	for _, d := range []*string{&api.DefaultAPIURL, &api.DefaultAuthURL, &api.DefaultClientID} {
		old := *d
		*d = ""
		t.Cleanup(func() { *d = old })
	}
	dir := t.TempDir()
	_, _, err := run(t, "--root", dir, "link")
	wantExit(t, err, ExitUsageOrConfig)
}
