package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/lang/kotlin"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
)

func TestPlanIntegrateAndroidApplyStaysValidKotlin(t *testing.T) {
	src := "../../testdata/fixtures/android/integrate-navhost"
	dst := t.TempDir()
	copyDir(t, src, dst)

	app := testApp(t, dst)
	info, ok := mustDetect(t, app, project.Android)
	if !ok {
		t.Fatal("android not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}
	suggestions, err := planIntegrateAndroid(app, sites)
	if err != nil {
		t.Fatalf("planIntegrateAndroid() error = %v", err)
	}
	if len(suggestions) == 0 {
		t.Fatal("no suggestions produced")
	}

	touched := map[string]bool{}
	for _, s := range suggestions {
		touched[s.File] = true
	}
	if err := applySuggestions(dst, suggestions); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}

	pool, err := parse.NewPool(kotlin.Language(), 1)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	defer pool.Close()

	for file := range touched {
		data, err := os.ReadFile(filepath.Join(dst, file))
		if err != nil {
			t.Fatalf("reading applied %s: %v", file, err)
		}
		tree, err := pool.Parse(context.Background(), data)
		if err != nil {
			t.Fatalf("parsing applied %s: %v", file, err)
		}
		if hasSyntaxError(tree.RootNode()) {
			t.Errorf("applied %s has a syntax error:\n%s", file, data)
		}
		tree.Close()
	}

	// Re-scanning should now find the inserted calls, and re-planning
	// should have nothing left to propose.
	sitesAfter, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() after apply error = %v", err)
	}
	again, err := planIntegrateAndroid(app, sitesAfter)
	if err != nil {
		t.Fatalf("planIntegrateAndroid() after apply error = %v", err)
	}
	if len(again) != 0 {
		t.Errorf("planIntegrateAndroid() after apply = %+v, want none (idempotent)", again)
	}
}

const configChanged = ".appstorys-cli.yaml has uncommitted changes"

// dismissApp is a committed app with a lead to dismiss and screens integrate
// has yet to track. It returns the lead's ID.
func dismissApp(t *testing.T) (root, id string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "app")
	copyDir(t, "../../testdata/fixtures/reactnative/navigator-app", root)
	writeFile(t, root, "src/more.tsx", "import HomeScreen from './screens/HomeScreen';\nconst Wrapped = (props) => <Stack.Screen {...props} />;\n"+rnNav(`<Wrapped name="Other" component={HomeScreen} />`))
	writeFile(t, root, "src/App.tsx", "import './more';\n"+fileText(t, filepath.Join(root, "src/App.tsx")))
	gitInitCommit(t, root)
	leads := sweepJSON(t, root).Leads
	if len(leads) == 0 {
		t.Fatal("no lead to dismiss")
	}
	return root, leads[0].ID
}

func TestApplyAfterDismiss(t *testing.T) {
	for _, command := range []string{"integrate", "setup"} {
		root, id := dismissApp(t)
		sweepRun(t, "--root", root, "sweep", "dismiss", id, "--reason", "r")
		_, stderr, err := run(t, "--root", root, command, "--apply")
		if err != nil {
			t.Fatalf("%s: %v\n%s", command, err, stderr)
		}
		if n := strings.Count(stderr, configChanged); n != 1 {
			t.Errorf("%s: the notice %d times in\n%s", command, n, stderr)
		}
		if !strings.Contains(fileText(t, filepath.Join(root, ".appstorys-cli.yaml")), id) {
			t.Errorf("%s: the decision is gone", command)
		}
	}
}

func TestInitApplyAfterTheConfigChanged(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, "../../testdata/fixtures/reactnative/init-no-useeffect", root)
	gitInitCommit(t, root)
	writeFile(t, root, ".appstorys-cli.yaml", "version: 1\n")
	_, stderr, err := run(t, "--root", root, "init", "--apply")
	if err != nil || strings.Count(stderr, configChanged) != 1 {
		t.Errorf("err = %v, stderr =\n%s", err, stderr)
	}
}

func TestIntegratePlacementApplyAfterTheConfigChanged(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, "../../testdata/fixtures/reactnative/navigator-app", root)
	gitInitCommit(t, root)
	writeFile(t, root, ".appstorys-cli.yaml", "version: 1\n")
	_, stderr, err := run(t, "--root", root, "integrate", "placement", "--at", "src/screens/SettingsScreen.tsx:7", "--kind", "widget", "--position", "widget_two", "--apply")
	if err != nil || strings.Count(stderr, configChanged) != 1 {
		t.Errorf("err = %v, stderr =\n%s", err, stderr)
	}
}

// Nothing is said of a config that isn't changed, and a killed write's leftover
// is neither a change nor the config.
func TestApplyNoticeOnlyWhenTheConfigChanged(t *testing.T) {
	for _, leftover := range []bool{false, true} {
		root, _ := dismissApp(t)
		if leftover {
			writeFile(t, root, ".appstorys-cli.yaml.appstorys-tmp", "half")
		}
		_, stderr, err := run(t, "--root", root, "integrate", "--apply")
		if err != nil || strings.Contains(stderr, "uncommitted") {
			t.Errorf("leftover %v: err = %v, stderr =\n%s", leftover, err, stderr)
		}
	}
}

func TestApplyStillRefusesSourceChanges(t *testing.T) {
	root, id := dismissApp(t)
	sweepRun(t, "--root", root, "sweep", "dismiss", id, "--reason", "r")
	writeFile(t, root, "index.js", "// mine\n")
	_, stderr, err := run(t, "--root", root, "integrate", "--apply")
	wantExit(t, err, ExitRefused)
	if strings.Contains(stderr, configChanged) {
		t.Errorf("said it was going ahead:\n%s", stderr)
	}
}

// With --config, the decision is in that file, and it is the one let through.
func TestApplyAfterDismissToAnotherConfig(t *testing.T) {
	root, id := dismissApp(t)
	writeFile(t, root, "conf/other é.yaml", "version: 1\n")
	commitAll(t, root)
	t.Chdir(filepath.Dir(root)) // --config is from the current folder, not --root
	other := filepath.Join("app", "conf", "other é.yaml")
	sweepRun(t, "--root", root, "--config", other, "sweep", "dismiss", id, "--reason", "r")
	_, stderr, err := run(t, "--root", root, "integrate", "--apply")
	wantExit(t, err, ExitRefused) // not the config this run uses
	_, stderr, err = run(t, "--root", root, "--config", other, "integrate", "--apply")
	if err != nil || !strings.Contains(stderr, "conf/other é.yaml has uncommitted changes") {
		t.Errorf("err = %v, stderr =\n%s", err, stderr)
	}
}

func TestPushReportsConfigChanges(t *testing.T) {
	root, id := dismissApp(t)
	sweepRun(t, "--root", root, "sweep", "dismiss", id, "--reason", "r")
	if !gitState(root).Dirty {
		t.Error("a changed config isn't reported")
	}
}

// Undoing what setup wrote must not undo the decisions too.
func TestUndoStepsLeaveTheConfig(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "app/App.tsx", "a\n")
	writeFile(t, root, "app/.appstorys-cli.yaml", "version: 1\n")
	gitInitCommit(t, root)
	writeFile(t, root, "app/App.tsx", "b\n")
	writeFile(t, root, "app/.appstorys-cli.yaml", "version: 1\n# decided\n")
	writeFile(t, root, "app/.appstorys-cli.yaml.appstorys-tmp", "half")
	got := undoSteps(filepath.Join(root, "app"), ".appstorys-cli.yaml", ".appstorys-cli.yaml.appstorys-tmp")
	if want := []string{"git restore " + shellQuote("App.tsx")}; !slices.Equal(got, want) {
		t.Errorf("undo = %q, want %q", got, want)
	}
}

func TestSetupUndoLeavesTheConfig(t *testing.T) {
	dir := fakeXcode(t)
	writeFile(t, dir, "fail-build", "")
	root := setupApp(t)
	writeFile(t, root, ".appstorys-cli.yaml", "version: 1\n")
	out, code := runForCode(t, root, "setup", "--apply")
	if code != ExitFindings {
		t.Fatalf("exit %d\n%s", code, out)
	}
	_, undo, ok := strings.Cut(out, "To undo")
	undo, _, _ = strings.Cut(undo, "error")
	if !ok || strings.Contains(undo, "appstorys-cli.yaml") {
		t.Errorf("undo:\n%s", undo)
	}
}

// The refusal says what is in the way and what to do. Stashing would put away
// the config's settings, which --apply needs.
func TestApplyRefusalNamesTheFile(t *testing.T) {
	root, id := dismissApp(t)
	sweepRun(t, "--root", root, "sweep", "dismiss", id, "--reason", "r")
	writeFile(t, root, ".DS_Store", "x")
	writeFile(t, root, "src/new é.ts", "export {};\n")
	writeFile(t, root, "src/newer.ts", "export {};\n")
	_, _, err := run(t, "--root", root, "integrate", "--apply")
	wantExit(t, err, ExitRefused)
	for _, want := range []string{"src/new é.ts has uncommitted changes", "commit first", "a changed .appstorys-cli.yaml is fine"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q isn't in: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "stash") {
		t.Errorf("err = %v", err)
	}
	// In a folder of a repo, the file can be outside it, and can be a renamed one.
	root = filepath.Join(filepath.Dir(root), "repo")
	copyDir(t, "../../testdata/fixtures/reactnative/navigator-app", filepath.Join(root, "app"))
	writeFile(t, root, "notes.md", "one\ntwo\nthree\n")
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	commitAll(t, root)
	if err := os.Rename(filepath.Join(root, "notes.md"), filepath.Join(root, "other.md")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	_, _, err = run(t, "--root", filepath.Join(root, "app"), "integrate", "--apply")
	if wantExit(t, err, ExitRefused); !strings.Contains(err.Error(), "../other.md has uncommitted changes") {
		t.Errorf("err = %v", err)
	}
}
