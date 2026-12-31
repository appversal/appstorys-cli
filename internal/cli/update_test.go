package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/update"
)

// releaseServer makes this build version current, and the published one latest.
func releaseServer(t *testing.T, current, latest string) *int {
	t.Helper()
	hits := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "/releases/tag/v"+latest, http.StatusFound)
	}))
	t.Cleanup(s.Close)
	oldVersion, oldURL, oldCache := Version, update.URL, update.CacheDir
	dir := t.TempDir()
	Version, update.URL, update.CacheDir = current, s.URL, func() (string, error) { return dir, nil }
	t.Cleanup(func() { Version, update.URL, update.CacheDir = oldVersion, oldURL, oldCache })
	for _, k := range []string{"CI", "APPSTORYS_CLI_NO_UPDATE_CHECK"} {
		t.Setenv(k, "")
	}
	return &hits
}

func execute(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = executeArgs(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestAnUpdateIsAnnounced(t *testing.T) {
	releaseServer(t, "1.0.3", "1.0.4")
	dir := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", "5.0.5")

	// People and agents read stderr; stdout stays what it was. A command that
	// ends with findings says it too.
	code, out, errOut := execute(t, "--root", dir, "status")
	if code != ExitFindings || strings.Contains(out, "1.0.4") {
		t.Errorf("status exited %d, want %d, and stdout without the notice:\n%s", code, ExitFindings, out)
	}
	for _, want := range []string{"Update available", "1.0.3", "1.0.4"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}

	// An agent may only read the JSON.
	_, out, _ = execute(t, "--root", dir, "status", "--format", "json")
	var report struct{ Data StatusReport }
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("status --format json isn't JSON: %v\n%s", err, out)
	}
	if !strings.Contains(report.Data.Update, "1.0.4") {
		t.Errorf("the JSON report doesn't name the update:\n%s", out)
	}

	// version is the first command the skill has an agent run.
	if _, out, _ := execute(t, "version"); !strings.Contains(out, "Update available") {
		t.Errorf("version doesn't name the update:\n%s", out)
	}
}

func TestNoUpdateNoNotice(t *testing.T) {
	releaseServer(t, "1.0.4", "1.0.4")
	if _, out, errOut := execute(t, "version"); strings.Contains(out+errOut, "Update available") {
		t.Errorf("the latest version announces an update:\n%s%s", out, errOut)
	}
}

func TestTheUpdateCheckCanBeOff(t *testing.T) {
	for name, tc := range map[string]struct {
		version string
		env     string
		args    []string
	}{
		"opted out":           {"1.0.3", "APPSTORYS_CLI_NO_UPDATE_CHECK", []string{"version"}},
		"in CI":               {"1.0.3", "CI", []string{"version"}},
		"quiet":               {"1.0.3", "", []string{"version", "--quiet"}},
		"a build from source": {"dev", "", []string{"version"}},
	} {
		t.Run(name, func(t *testing.T) {
			hits := releaseServer(t, tc.version, "1.0.4")
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			if _, out, errOut := execute(t, tc.args...); *hits != 0 || strings.Contains(out+errOut, "Update available") {
				t.Errorf("%d requests, output:\n%s%s", *hits, out, errOut)
			}
		})
	}
}
