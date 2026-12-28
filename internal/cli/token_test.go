package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// linkedDir links a fixture app against the fake backend, so `token` has
// a login and a linked repo to work with.
func linkedDir(t *testing.T, b *fakeBackend) string {
	t.Helper()
	dir := linkedFixture(t, "flutter/routes-app", b)
	if _, _, err := run(t, "--root", dir, "link"); err != nil {
		t.Fatalf("link: %v", err)
	}
	return dir
}

func TestTokenCreateMintsAndPrintsTheTokenOnce(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)

	stdout, stderr, err := run(t, "--root", dir, "token", "create", "--name", "laptop")
	if err != nil {
		t.Fatalf("token create: %v\n%s", err, stderr)
	}
	if strings.TrimSpace(stdout) != "apstr_live_abcd1234abcd1234_sec-ret" {
		t.Errorf("stdout = %q, want the token alone (pipeable)", stdout)
	}
	if !strings.Contains(stderr, `Created API key "laptop" (#abcd1234abcd1234)`) ||
		!strings.Contains(stderr, "not shown again") {
		t.Errorf("stderr = %q", stderr)
	}
	bodies := b.called("/api/v1/cli/api-keys/")
	if len(bodies) != 1 {
		t.Fatalf("create calls = %d, want 1", len(bodies))
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["name"] != "laptop" {
		t.Errorf("create body = %v, want name laptop", sent)
	}
	if _, ok := sent["scopes"]; ok {
		t.Errorf("create body sent scopes it was not given: %v", sent)
	}
	if _, ok := sent["expires_at"]; ok {
		t.Errorf("create body sent expires_at it was not given: %v", sent)
	}
}

func TestTokenCreateSendsScopesAndExpiry(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)

	_, stderr, err := run(t, "--root", dir, "token", "create",
		"--name", "ci", "--scopes", "read, write", "--expires-at", "2027-01-31T00:00:00Z")
	if err != nil {
		t.Fatalf("token create: %v\n%s", err, stderr)
	}
	var sent struct {
		Name      string   `json:"name"`
		Scopes    []string `json:"scopes"`
		ExpiresAt string   `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(b.called("/api/v1/cli/api-keys/")[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Name != "ci" || strings.Join(sent.Scopes, ",") != "read,write" || sent.ExpiresAt != "2027-01-31T00:00:00Z" {
		t.Errorf("create body = %+v", sent)
	}
}

func TestTokenCreateRequiresAName(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)

	_, _, err := run(t, "--root", dir, "token", "create")
	wantExit(t, err, ExitUsageOrConfig)
	if !strings.Contains(err.Error(), "--name is required") {
		t.Errorf("err = %v", err)
	}
	if calls := b.called("/api/v1/cli/api-keys/"); len(calls) != 0 {
		t.Errorf("minted a key without a name: %v", calls)
	}
}

func TestTokenNeedsALinkedRepo(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedFixture(t, "flutter/routes-app", b) // no `link` run

	_, _, err := run(t, "--root", dir, "token", "list")
	wantExit(t, err, ExitUsageOrConfig)
	if !strings.Contains(err.Error(), "isn't linked") {
		t.Errorf("err = %v", err)
	}
}

func TestTokenListTableAndJSON(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)
	b.apiKeys = []map[string]any{
		{
			"id": "key-uuid-1", "key_id": "abcd1234abcd1234", "name": "laptop",
			"scopes": []string{}, "created_at": "2026-12-28T10:00:00Z",
			"last_used_at": "2026-12-28T10:30:00Z", "is_active": true,
		},
		{
			"id": "key-uuid-2", "key_id": "ef567890ef567890", "name": "ci",
			"scopes": []string{}, "created_at": "2026-12-20T10:00:00Z",
			"revoked_at": "2026-12-21T09:00:00Z", "is_active": false,
		},
	}

	stdout, stderr, err := run(t, "--root", dir, "token", "list")
	if err != nil {
		t.Fatalf("token list: %v\n%s", err, stderr)
	}
	for _, want := range []string{"KEY ID", "abcd1234abcd1234", "laptop", "2026-12-28", "active",
		"ef567890ef567890", "ci", "revoked"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("table missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "apstr_live_") {
		t.Errorf("table printed a token:\n%s", stdout)
	}

	stdout, _, err = run(t, "--root", dir, "token", "list", "--format", "json")
	if err != nil {
		t.Fatalf("token list --format json: %v", err)
	}
	var env struct {
		SchemaVersion int              `json:"schemaVersion"`
		Data          []map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("list json: %v\n%s", err, stdout)
	}
	if env.SchemaVersion != 1 || len(env.Data) != 2 || env.Data[0]["key_id"] != "abcd1234abcd1234" {
		t.Errorf("list json = %+v", env)
	}
	if _, ok := env.Data[0]["token"]; ok {
		t.Errorf("list json carries a token: %v", env.Data[0])
	}
}

func TestTokenRevokeAcceptsKeyIDOrID(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)
	b.apiKeys = []map[string]any{{
		"id": "key-uuid-1", "key_id": "abcd1234abcd1234", "name": "laptop",
		"scopes": []string{}, "created_at": "2026-12-28T10:00:00Z", "is_active": true,
	}}

	stdout, stderr, err := run(t, "--root", dir, "token", "revoke", "abcd1234abcd1234")
	if err != nil {
		t.Fatalf("token revoke: %v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, `Revoked API key "laptop" (#abcd1234abcd1234)`) {
		t.Errorf("stdout = %q", stdout)
	}
	if len(b.called("/api/v1/cli/api-keys/key-uuid-1/revoke/")) != 1 {
		t.Errorf("revoke not called on the key's id")
	}

	// The id works too.
	if _, _, err := run(t, "--root", dir, "token", "revoke", "key-uuid-1"); err != nil {
		t.Errorf("revoke by id: %v", err)
	}
}

func TestTokenRevokeUnknownKey(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)

	_, _, err := run(t, "--root", dir, "token", "revoke", "nope")
	wantExit(t, err, ExitUsageOrConfig)
	if !strings.Contains(err.Error(), `no API key "nope"`) {
		t.Errorf("err = %v", err)
	}
}

func TestTokenCreateIsSentOnceAndReportsABackendError(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)
	b.apiKeyCreateStatus = http.StatusInternalServerError

	_, _, err := run(t, "--root", dir, "token", "create", "--name", "laptop")
	wantExit(t, err, ExitUsageOrConfig)
	if !strings.Contains(err.Error(), "HTTP 500") || !strings.Contains(err.Error(), "token list") {
		t.Errorf("err = %v", err)
	}
	// A mint is not idempotent: a retry could create a second key whose
	// token nobody ever sees.
	if calls := b.called("/api/v1/cli/api-keys/"); len(calls) != 1 {
		t.Errorf("create attempts = %d, want 1 (no retry on a mint)", len(calls))
	}
}

func TestTokenCreateWithoutATokenInTheAnswer(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)
	b.apiKeyNoToken = true

	stdout, _, err := run(t, "--root", dir, "token", "create", "--name", "laptop")
	wantExit(t, err, ExitUsageOrConfig)
	if !strings.Contains(err.Error(), "didn't return a token") {
		t.Errorf("err = %v", err)
	}
	if out := strings.TrimSpace(stdout); out != "" {
		t.Errorf("stdout = %q, want nothing", out)
	}
}

func TestTokenListEmpty(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)

	stdout, stderr, err := run(t, "--root", dir, "token", "list")
	if err != nil {
		t.Fatalf("token list: %v\n%s", err, stderr)
	}
	if want := "ID"; strings.Count(strings.TrimSpace(stdout), "\n") != 0 || !strings.Contains(stdout, want) {
		t.Errorf("empty list should print the header and no rows:\n%s", stdout)
	}

	stdout, _, err = run(t, "--root", dir, "token", "list", "--format", "json")
	if err != nil {
		t.Fatalf("token list --format json: %v", err)
	}
	if !strings.Contains(stdout, `"data": []`) {
		t.Errorf("empty list json should carry an empty array, not null:\n%s", stdout)
	}
}

func TestTokenListBadFormat(t *testing.T) {
	b := newFakeBackend(t)
	dir := linkedDir(t, b)

	_, _, err := run(t, "--root", dir, "token", "list", "--format", "yaml")
	wantExit(t, err, ExitUsageOrConfig)
}
