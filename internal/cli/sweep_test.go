package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
)

func TestLeadIDIgnoresLines(t *testing.T) {
	nav := "const AppScreen = (props) => <Stack.Screen {...props} />;\n" + rnNav(`<AppScreen name="Home" component={Home} />`) + rnHome
	id := func(file, src string) string {
		t.Helper()
		report, err := buildSweep(rnApp(t, map[string]string{file: src}))
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Leads) != 1 {
			t.Fatalf("leads = %+v", report.Leads)
		}
		return report.Leads[0].ID
	}
	was := id("src/nav.tsx", nav)
	if len(was) != 8 {
		t.Errorf("ID = %q, want 8 characters", was)
	}
	if got := id("src/nav.tsx", "// added\n"+nav); got != was {
		t.Errorf("a line above changed the ID: %s, was %s", got, was)
	}
	if got := id("src/navigation.tsx", nav); got == was {
		t.Errorf("renaming the file kept the ID %s", got)
	}
}

func TestMergeLeads(t *testing.T) {
	lead := func(line int) Lead {
		return newLead(kindHelperUnread, "track", "src/h.ts", line)
	}
	got := mergeLeads([]Lead{lead(9), lead(3)})
	if len(got) != 1 || got[0].Line != 3 || len(got[0].Evidence) != 2 {
		t.Errorf("merged = %+v", got)
	}
}

func TestMergeLeadsOrder(t *testing.T) {
	var in, want []Lead
	for _, kind := range leadKinds {
		want = append(want, newLead(kind, "c", "a.ts", 2), newLead(kind, "b", "a.ts", 10), newLead(kind, "a", "b.ts", 1))
	}
	for _, l := range want {
		in = append([]Lead{l}, in...)
	}
	if got := mergeLeads(in); !reflect.DeepEqual(got, want) {
		t.Errorf("order = %+v\nwant %+v", got, want)
	}
}

func TestSweepJSON(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"package.json": `{"dependencies":{"react-native":"0.76.0"}}`,
		"src/nav.tsx":  rnNav(`<Stack.Screen name="Home" component={Home} />`) + rnHome,
	})
	out, stderr, err := run(t, "--root", dir, "sweep", "--format", "json")
	if err != nil {
		t.Fatalf("sweep: %v\n%s", err, stderr)
	}
	for _, want := range []string{`"Open": 0`, `"Dismissed": 0`, `"Leads": []`, `"NotChecked": []`, `"Folders": []`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in:\n%s", want, out)
		}
	}
}

func TestSweepKindFiltersLeadsOnly(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"package.json": `{"dependencies":{"react-native":"0.76.0"}}`,
		"src/nav.tsx":  "const AppScreen = (props) => <Stack.Screen {...props} />;\n" + rnNav(`<AppScreen name="Home" component={Home} />`) + rnHome,
	})
	for kind, leads := range map[string]int{"registration-unread": 1, "tracker": 0} {
		out, stderr, err := run(t, "--root", dir, "sweep", "--kind", kind, "--format", "json")
		if err != nil {
			t.Fatalf("sweep: %v\n%s", err, stderr)
		}
		var env struct{ Data SweepReport }
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatal(err)
		}
		if env.Data.Open != 1 || len(env.Data.Leads) != leads {
			t.Errorf("--kind %s: open %d, leads %+v", kind, env.Data.Open, env.Data.Leads)
		}
	}
}

func TestSweepNotChecked(t *testing.T) {
	dir := "../../testdata/fixtures/flutter/minimal"
	report, stderr, err := run(t, "--root", dir, "sweep", "--format", "json")
	if err != nil {
		t.Fatalf("sweep: %v\n%s", err, stderr)
	}
	var env struct{ Data SweepReport }
	if err := json.Unmarshal([]byte(report), &env); err != nil {
		t.Fatal(err)
	}
	want := SweepNotChecked{Platform: "flutter", Reason: "sweep doesn't cover Flutter yet"}
	if len(env.Data.NotChecked) != 1 || env.Data.NotChecked[0] != want {
		t.Errorf("NotChecked = %+v", env.Data.NotChecked)
	}
	for _, format := range []string{"table", "md"} {
		out, _, err := run(t, "--root", dir, "sweep", "--format", format)
		if err != nil || !strings.Contains(out, "Not checked: Flutter") {
			t.Errorf("--format %s: %v\n%s", format, err, out)
		}
	}
}

func TestSweepExitCodes(t *testing.T) {
	app := writeFiles(t, map[string]string{"package.json": `{"dependencies":{"react-native":"0.76.0"}}`})
	for _, tc := range []struct {
		args []string
		code int
		says string
	}{
		{[]string{"--root", t.TempDir(), "sweep"}, ExitProjectUnsupported, "no supported platform"},
		{[]string{"--root", app, "sweep", "--kind", "nope"}, ExitUsageOrConfig, "screen-elsewhere, screen-unregistered, registration-unread, tracker, event-helper, event-direct, helper-unread"},
		{[]string{"--root", app, "sweep", "--format", "nope"}, ExitUsageOrConfig, "--format"},
	} {
		_, _, err := run(t, tc.args...)
		var cliErr *CLIError
		if !errors.As(err, &cliErr) || cliErr.Code != tc.code || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%v: err = %v, want code %d saying %q", tc.args, err, tc.code, tc.says)
		}
	}
}

// sweepApp is an app with two leads: two screens registered through a wrapper
// that the CLI can't read.
func sweepApp(t *testing.T) string {
	t.Helper()
	return writeFiles(t, map[string]string{
		"package.json":        `{"dependencies":{"react-native":"0.76.0"}}`,
		"src/nav.tsx":         "const AppScreen = (props) => <Stack.Screen {...props} />;\n" + rnNav(`<AppScreen name="Home" component={Home} />`) + rnHome,
		"src/other.tsx":       "const Wrapped = (props) => <Stack.Screen {...props} />;\nimport { Home } from './nav';\n" + rnNav(`<Wrapped name="Other" component={Home} />`),
		".appstorys-cli.yaml": "# keep this comment\nversion:   1\n",
	})
}

func sweepJSON(t *testing.T, dir string, args ...string) SweepReport {
	t.Helper()
	out, stderr, err := run(t, append([]string{"--root", dir, "sweep", "--format", "json"}, args...)...)
	if err != nil {
		t.Fatalf("sweep: %v\n%s", err, stderr)
	}
	var env struct{ Data SweepReport }
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func sweepRun(t *testing.T, args ...string) {
	t.Helper()
	if _, stderr, err := run(t, args...); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, stderr)
	}
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSweepDismiss(t *testing.T) {
	dir := sweepApp(t)
	was := sweepJSON(t, dir)
	if was.Open != 2 || was.Unmatched == nil {
		t.Fatalf("report = %+v", was)
	}
	lead := was.Leads[0]
	sweepRun(t, "--root", dir, "sweep", "dismiss", lead.ID, "--reason", "splash")

	got := sweepJSON(t, dir)
	if got.Open != 1 || got.Dismissed != 1 || len(got.Leads) != 1 || got.Leads[0].ID == lead.ID || len(got.Unmatched) != 0 {
		t.Errorf("report = %+v", got)
	}
	all := sweepJSON(t, dir, "--all")
	if len(all.Leads) != 2 || all.Leads[0].ID != lead.ID || all.Leads[0].Dismissed != "splash" || all.Leads[1].Dismissed != "" {
		t.Errorf("--all = %+v", all.Leads)
	}
	out, _, err := run(t, "--root", dir, "sweep", "--all")
	if err != nil || !strings.Contains(out, "dismissed: splash") {
		t.Errorf("table: %v\n%s", err, out)
	}
	if other := sweepJSON(t, dir, "--kind", "tracker"); len(other.Unmatched) != 0 || other.Dismissed != 1 {
		t.Errorf("--kind = %+v", other)
	}

	// A new reason replaces the old one, and several IDs share it.
	sweepRun(t, "--root", dir, "sweep", "dismiss", lead.ID, was.Leads[1].ID, "--reason", "again")
	cfg := fileText(t, filepath.Join(dir, ".appstorys-cli.yaml"))
	if !strings.HasPrefix(cfg, "# keep this comment\nversion:   1\n") || strings.Contains(cfg, "splash") ||
		strings.Count(cfg, "reason: again") != 2 || !strings.Contains(cfg, "symbol: "+lead.Symbol) || !strings.Contains(cfg, "kind: "+lead.Kind) {
		t.Errorf("config =\n%s", cfg)
	}
	out, _, err = run(t, "--root", dir, "config", "check")
	if err != nil || !strings.Contains(out, "sweep.dismissed: "+lead.Symbol+" ("+lead.ID+")") {
		t.Errorf("config check: %v\n%s", err, out)
	}
}

func TestSweepDismissRefuses(t *testing.T) {
	dir := sweepApp(t)
	id := sweepJSON(t, dir).Leads[0].ID
	path := filepath.Join(dir, ".appstorys-cli.yaml")
	was := fileText(t, path)
	for _, tc := range []struct {
		args []string
		says string
	}{
		{[]string{id}, "--reason"},
		{[]string{id, "--reason", "  "}, "--reason"},
		{[]string{"ffffffff", "--reason", "r"}, "appstorys-cli sweep"},
		{[]string{id, "ffffffff", "--reason", "r"}, "ffffffff"},
	} {
		_, _, err := run(t, append([]string{"--root", dir, "sweep", "dismiss"}, tc.args...)...)
		wantExit(t, err, ExitUsageOrConfig)
		if !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%v: err = %v, want it to say %q", tc.args, err, tc.says)
		}
		if got := fileText(t, path); got != was {
			t.Errorf("%v changed the file:\n%s", tc.args, got)
		}
	}
}

func TestSweepRestore(t *testing.T) {
	dir := sweepApp(t)
	path := filepath.Join(dir, ".appstorys-cli.yaml")
	was := fileText(t, path)
	id := sweepJSON(t, dir).Leads[0].ID
	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", "splash")

	dismissed := fileText(t, path)
	_, _, err := run(t, "--root", dir, "sweep", "restore", id, "ffffffff")
	wantExit(t, err, ExitUsageOrConfig)
	if got := fileText(t, path); got != dismissed {
		t.Errorf("a refused restore changed the file:\n%s", got)
	}

	sweepRun(t, "--root", dir, "sweep", "restore", id)
	if got := sweepJSON(t, dir); got.Open != 2 || got.Dismissed != 0 {
		t.Errorf("report = %+v", got)
	}
	if got := fileText(t, path); got != was {
		t.Errorf("config = %q, want %q", got, was)
	}
	_, _, err = run(t, "--root", dir, "sweep", "restore", id)
	wantExit(t, err, ExitUsageOrConfig)
}

func TestSweepUnmatched(t *testing.T) {
	dir := sweepApp(t)
	var lead Lead
	for _, l := range sweepJSON(t, dir).Leads {
		if l.File == "src/other.tsx" {
			lead = l
		}
	}
	sweepRun(t, "--root", dir, "sweep", "dismiss", lead.ID, "--reason", "splash")
	if err := os.Remove(filepath.Join(dir, "src/other.tsx")); err != nil {
		t.Fatal(err)
	}

	got := sweepJSON(t, dir)
	want := config.DismissedLead{ID: lead.ID, Kind: lead.Kind, Symbol: lead.Symbol, Reason: "splash"}
	if got.Dismissed != 0 || len(got.Unmatched) != 1 || got.Unmatched[0] != want {
		t.Errorf("report = %+v", got)
	}
	out, _, err := run(t, "--root", dir, "sweep")
	if err != nil || !strings.Contains(out, "Matches nothing") || !strings.Contains(out, lead.ID) {
		t.Errorf("table: %v\n%s", err, out)
	}
	out, _, err = run(t, "--root", dir, "config", "check")
	wantExit(t, err, ExitFindings)
	row := "sweep.dismissed: " + lead.Symbol + " (" + lead.ID + ")"
	if !slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool { return strings.Contains(l, row) && strings.Contains(l, "0 (!)") }) {
		t.Errorf("config check:\n%s", out)
	}
}

func TestDismissedInUncheckedApp(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"pubspec.yaml":        "name: demo\nenvironment:\n  sdk: \">=3.0.0 <4.0.0\"\n  flutter: \">=3.0.0\"\ndependencies:\n  flutter:\n    sdk: flutter\n",
		"lib/main.dart":       "void main() {}\n",
		".appstorys-cli.yaml": "version: 1\nsweep:\n  dismissed:\n    - {id: 3f9a1c7e, kind: tracker, symbol: Page, reason: r}\n",
	})
	if got := sweepJSON(t, dir); len(got.Unmatched) != 0 || got.Dismissed != 0 {
		t.Errorf("report = %+v", got)
	}
	out, _, err := run(t, "--root", dir, "config", "check")
	if err != nil || strings.Contains(out, "sweep.dismissed") {
		t.Errorf("config check: %v\n%s", err, out)
	}
}

func TestSweepDismissUsesConfigFlag(t *testing.T) {
	dir := sweepApp(t)
	path, other := filepath.Join(dir, ".appstorys-cli.yaml"), filepath.Join(dir, "other.yaml")
	if err := os.WriteFile(other, []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	was := fileText(t, path)
	id := sweepJSON(t, dir).Leads[0].ID
	sweepRun(t, "--root", dir, "--config", other, "sweep", "dismiss", id, "--reason", "splash")
	if got := fileText(t, path); got != was {
		t.Errorf("the default config changed:\n%s", got)
	}
	if got := fileText(t, other); !strings.Contains(got, id) {
		t.Errorf("other.yaml =\n%s", got)
	}
}

// Each command reads the config, sweeps, then writes: none may undo another.
func TestSweepDismissInParallel(t *testing.T) {
	files := map[string]string{
		"package.json": `{"dependencies":{"react-native":"0.76.0"}}`,
		"src/home.tsx": rnHome,
	}
	for i := range 8 {
		files[fmt.Sprintf("src/nav%d.tsx", i)] = "const Wrapped = (props) => <Stack.Screen {...props} />;\nimport { Home } from './home';\n" + rnNav(`<Wrapped name="Home" component={Home} />`)
	}
	dir := writeFiles(t, files)
	leads := sweepJSON(t, dir).Leads
	if len(leads) != 8 {
		t.Fatalf("leads = %+v", leads)
	}
	each := func(args ...string) {
		var wg sync.WaitGroup
		for _, l := range leads {
			wg.Go(func() {
				if _, stderr, err := run(t, append([]string{"--root", dir, "sweep", args[0], l.ID}, args[1:]...)...); err != nil {
					t.Errorf("%v\n%s", err, stderr)
				}
			})
		}
		wg.Wait()
	}
	each("dismiss", "--reason", "r")
	if got := sweepJSON(t, dir); got.Dismissed != 8 || got.Open != 0 {
		t.Errorf("after dismiss: %d open, %d dismissed", got.Open, got.Dismissed)
	}
	each("restore")
	if got := sweepJSON(t, dir); got.Dismissed != 0 {
		t.Errorf("after restore: %d dismissed", got.Dismissed)
	}
}

func TestSweepReasonStaysInItsRow(t *testing.T) {
	dir := sweepApp(t)
	id := sweepJSON(t, dir).Leads[0].ID
	const reason = "one\ntwo\t| three"
	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", reason)
	for format, want := range map[string]string{"table": "dismissed: one two | three", "md": `dismissed: one two \| three |`} {
		out, _, err := run(t, "--root", dir, "sweep", "--all", "--format", format)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("--format %s: %v\n%s", format, err, out)
		}
	}
	if got := sweepJSON(t, dir, "--all").Leads[0].Dismissed; got != reason {
		t.Errorf("JSON reason = %q", got)
	}
}

func leadsIn(kind, folder string, n int) []Lead {
	var out []Lead
	for i := range n {
		out = append(out, newLead(kind, fmt.Sprintf("Old%02dScreen", i), fmt.Sprintf("%sOld%02d.tsx", folder, i), 3))
	}
	return out
}

func TestGroupLeads(t *testing.T) {
	listed := []string{"src/Home.tsx"}
	for _, tc := range []struct {
		name string
		in   []Lead
		want string // each lead's symbol and count
	}{
		{"twelve", leadsIn(kindScreenElsewhere, "legacy/", 12), "legacy/ 12"},
		{"the deepest folder", leadsIn(kindScreenElsewhere, "legacy/a/b/", 12), "legacy/a/b/ 12"},
		{"over two folders", append(leadsIn(kindScreenElsewhere, "legacy/a/", 6), leadsIn(kindScreenElsewhere, "legacy/b/", 6)...), "legacy/ 12"},
		{"eleven beside the listed screen", leadsIn(kindScreenElsewhere, "src/old/", 11), "src/old/ 11"},
		{"events", leadsIn(kindEventHelper, "legacy/", 11), "legacy/ 11"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := groupLeads(tc.in, listed)
			if len(got) != 1 || fmt.Sprint(got[0].Symbol, " ", got[0].Count) != tc.want {
				t.Fatalf("groups = %+v, want %s", got, tc.want)
			}
			g := got[0]
			if g.File != g.Symbol || g.ID != leadID(g.Kind, g.File, "") || !strings.Contains(g.Fix, "sweep dismiss "+g.ID) ||
				!strings.Contains(g.Reason, fmt.Sprint(g.Count)) || !strings.Contains(g.Reason, g.File) || g.Check == "" {
				t.Errorf("group = %+v", g)
			}
			// Nothing a group stands for goes unnamed.
			for _, l := range tc.in {
				if !slices.ContainsFunc(g.Evidence, func(e LeadEvidence) bool {
					return e.File == l.File && e.Line == l.Line && strings.HasPrefix(e.Note, l.Symbol)
				}) {
					t.Errorf("%s isn't in the evidence", l.Symbol)
				}
			}
		})
	}

	for name, in := range map[string][]Lead{
		"ten":                      leadsIn(kindScreenElsewhere, "legacy/", 10),
		"beside the listed screen": leadsIn(kindScreenElsewhere, "src/", 12),
		"in the app's own folder":  leadsIn(kindScreenElsewhere, "", 12),
		"two kinds":                append(leadsIn(kindScreenElsewhere, "legacy/", 10), leadsIn(kindScreenUnregistered, "legacy/", 10)...),
		"two folders, one app":     append(leadsIn(kindScreenElsewhere, "a/", 10), leadsIn(kindScreenElsewhere, "b/", 10)...),
	} {
		t.Run(name, func(t *testing.T) {
			if got := groupLeads(in, listed); !reflect.DeepEqual(got, mergeLeads(in)) {
				t.Errorf("groups = %+v", got)
			}
		})
	}

	in := append(leadsIn(kindScreenUnregistered, "legacy/", 12), leadsIn(kindScreenElsewhere, "legacy/", 12)...)
	if got := groupLeads(in, listed); len(got) != 2 || got[0].Kind != kindScreenElsewhere || got[0].Count != 12 || got[1].Count != 12 || got[0].ID == got[1].ID {
		t.Errorf("two kinds = %+v", got)
	}
}

// legacyApp has twelve screens in legacy/ that only the app's root shows, and a
// listed one in src/.
func legacyApp(t *testing.T) string {
	t.Helper()
	files := map[string]string{
		"package.json": `{"main":"index.js","dependencies":{"react-native":"0.76.0"}}`,
		"index.js":     "import { AppRegistry } from 'react-native';\nimport App from './App';\nAppRegistry.registerComponent('demo', () => App);\n",
		"src/nav.tsx":  "import { NavigationContainer } from '@react-navigation/native';\n" + rnNav(`<Stack.Screen name="Home" component={Home} />`) + rnHome,
	}
	imports, shown := "import Nav from './src/nav';\n", ""
	for i := range 12 {
		name := fmt.Sprintf("Old%02dScreen", i)
		files["legacy/"+name+".tsx"] = "export const " + name + " = () => <View />;\n"
		imports += "import { " + name + " } from './legacy/" + name + "';\n"
		shown += "  if (old === " + fmt.Sprint(i) + ") return <" + name + " />;\n"
	}
	files["App.tsx"] = imports + "export default function App({ old }) {\n" + shown + "  return <Nav />;\n}\n"
	return writeFiles(t, files)
}

func TestSweepGroups(t *testing.T) {
	dir := legacyApp(t)
	got := sweepJSON(t, dir)
	if got.Open != 1 || len(got.Leads) != 1 || got.Leads[0].Symbol != "legacy/" || got.Leads[0].Count != 12 || got.Leads[0].Platform != "react-native" {
		t.Fatalf("report = %+v", got)
	}
	for _, format := range []string{"table", "md"} {
		out, _, err := run(t, "--root", dir, "sweep", "--format", format)
		if err != nil || strings.Contains(out, "legacy/:0") || !strings.Contains(out, "legacy/Old00Screen.tsx:1") || !strings.Contains(out, "legacy/Old11Screen.tsx:1") {
			t.Errorf("--format %s: %v\n%s", format, err, out)
		}
	}
}

func TestSweepDismissGroup(t *testing.T) {
	dir := legacyApp(t)
	id := sweepJSON(t, dir).Leads[0].ID
	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", "old app")

	check := func(when string, count int) {
		t.Helper()
		got := sweepJSON(t, dir)
		if got.Open != 0 || got.Dismissed != 1 || len(got.Leads) != 0 || len(got.Unmatched) != 0 {
			t.Errorf("%s: report = %+v", when, got)
		}
		all := sweepJSON(t, dir, "--all").Leads
		if len(all) != 1 || all[0].ID != id || all[0].Dismissed != "old app" || all[0].Count != count {
			t.Errorf("%s: --all = %+v", when, all)
		}
		out, _, err := run(t, "--root", dir, "config", "check")
		if err != nil || !strings.Contains(out, "sweep.dismissed: legacy/ ("+id+")") || !strings.Contains(out, fmt.Sprintf("group it hides, of %d lead(s)", count)) {
			t.Errorf("%s: config check: %v\n%s", when, err, out)
		}
	}
	check("twelve", 12)
	// Fewer than a group now, but still what was dismissed.
	app := fileText(t, filepath.Join(dir, "App.tsx"))
	for _, name := range []string{"Old00Screen", "Old01Screen"} {
		if err := os.Remove(filepath.Join(dir, "legacy", name+".tsx")); err != nil {
			t.Fatal(err)
		}
		app = strings.ReplaceAll(app, "import { "+name+" } from './legacy/"+name+"';\n", "")
		app = strings.ReplaceAll(app, "<"+name+" />", "null")
	}
	if err := os.WriteFile(filepath.Join(dir, "App.tsx"), []byte(app), 0o644); err != nil {
		t.Fatal(err)
	}
	check("ten", 10)

	sweepRun(t, "--root", dir, "sweep", "restore", id)
	leads := sweepJSON(t, dir)
	if leads.Open != 10 {
		t.Fatalf("after restore: %+v", leads)
	}
	// As a group's Fix says: settle the real ones, then dismiss the rest, which
	// may be too few to be listed as a group.
	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", "old app")
	check("the rest", 10)
	sweepRun(t, "--root", dir, "sweep", "restore", id)

	// One dismissed on its own stays apart from its folder's dismissal, and both
	// match something.
	one := leads.Leads[0].ID
	sweepRun(t, "--root", dir, "sweep", "dismiss", one, "--reason", "splash")
	cfg := filepath.Join(dir, ".appstorys-cli.yaml")
	entry := "    - {id: \"" + id + "\", kind: screen-elsewhere, symbol: legacy/, reason: old app}\n"
	if err := os.WriteFile(cfg, []byte("version: 1\nsweep:\n  dismissed:\n    - {id: \""+one+"\", kind: screen-elsewhere, symbol: Old02Screen, reason: splash}\n"+entry), 0o644); err != nil {
		t.Fatal(err)
	}
	got := sweepJSON(t, dir, "--all")
	if got.Open != 0 || got.Dismissed != 2 || len(got.Unmatched) != 0 || len(got.Leads) != 2 || got.Leads[0].Count != 9 {
		t.Errorf("both: %+v", got)
	}
}

// Taking out the leads dismissed on their own can leave too few for a group.
func TestSweepGroupsWhatIsOpen(t *testing.T) {
	leads := leadsIn(kindScreenElsewhere, "legacy/", 12)
	settle := func(n int) SweepReport {
		var dismissed []config.DismissedLead
		for _, l := range leads[:n] {
			dismissed = append(dismissed, config.DismissedLead{ID: l.ID, Reason: "splash"})
		}
		var r SweepReport
		r.settle(leads, nil, dismissed, true)
		return r
	}
	if r := settle(1); r.Open != 1 || r.Dismissed != 1 || len(r.Leads) != 2 || r.Leads[0].Count != 11 {
		t.Errorf("one dismissed: %+v", r)
	}
	if r := settle(2); r.Open != 10 || r.Dismissed != 2 || len(r.Leads) != 12 {
		t.Errorf("two dismissed: %+v", r)
	}
}

// usedIn gives leads the evidence of one file that mentions them, as a route
// table does.
func usedIn(file string, leads []Lead) []Lead {
	for i := range leads {
		leads[i].Evidence = []LeadEvidence{{File: file, Line: i + 1, Note: leads[i].Symbol}}
	}
	return leads
}

// Eigen has 40 such screens in one table and Fleetbase 33, in folders that hold
// listed screens too: one question about the table, not 40.
func TestGroupLeadsByTable(t *testing.T) {
	listed := []string{"src/Home.tsx"}
	in := usedIn("src/routes.ts", leadsIn(kindScreenUnregistered, "src/", 12))
	in = append(in, newLead(kindScreenUnregistered, "TipScreen", "src/Tip.tsx", 1))
	got := groupLeads(in, listed)
	if len(got) != 2 {
		t.Fatalf("groups = %+v", got)
	}
	g := got[1]
	if g.File != "src/routes.ts" || g.Symbol != g.File || g.Count != 12 || len(g.Evidence) != 12 || g.ID != leadID(g.Kind, g.File, "") ||
		g.Evidence[11] != (LeadEvidence{File: "src/Old11.tsx", Line: 3, Note: "Old11Screen"}) ||
		!strings.Contains(g.Reason, "12") || !strings.Contains(g.Reason, g.File) || !strings.Contains(g.Fix, "sweep dismiss "+g.ID) {
		t.Errorf("group = %+v", g)
	}

	for name, in := range map[string][]Lead{
		"ten":               usedIn("src/routes.ts", leadsIn(kindScreenUnregistered, "src/", 10)),
		"shown, not listed": usedIn("src/App.tsx", leadsIn(kindScreenElsewhere, "src/", 12)),
	} {
		if got := groupLeads(in, listed); !reflect.DeepEqual(got, mergeLeads(in)) {
			t.Errorf("%s: groups = %+v", name, got)
		}
	}
}

func TestSweepDismissTable(t *testing.T) {
	leads := usedIn("src/routes.ts", leadsIn(kindScreenUnregistered, "src/", 12))
	dismissed := []config.DismissedLead{{ID: leadID(kindScreenUnregistered, "src/routes.ts", ""), Reason: "demo"}}
	for _, n := range []int{12, 10, 1} {
		var r SweepReport
		r.settle(leads[:n], []string{"src/Home.tsx"}, dismissed, true)
		if r.Open != 0 || r.Dismissed != 1 || len(r.Unmatched) != 0 || len(r.Leads) != 1 || r.Leads[0].Count != n || r.Leads[0].Dismissed != "demo" {
			t.Errorf("%d left: %+v", n, r)
		}
	}
	var r SweepReport
	r.settle(nil, nil, dismissed, true)
	if r.Dismissed != 0 || len(r.Unmatched) != 1 {
		t.Errorf("none left: %+v", r)
	}
}

// addLegacy adds a screen to legacyApp that its root shows.
func addLegacy(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, "App.tsx")
	app := "import { " + name + " } from './legacy/" + name + "';\n" +
		strings.Replace(fileText(t, path), "  return <Nav />;", "  if (old === '"+name+"') return <"+name+" />;\n  return <Nav />;", 1)
	for file, src := range map[string]string{path: app, filepath.Join(dir, "legacy", name+".tsx"): "export const " + name + " = () => <View />;\n"} {
		if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSweepGroupComesBackWhenItGrows(t *testing.T) {
	dir := legacyApp(t)
	cfg := filepath.Join(dir, ".appstorys-cli.yaml")
	id := sweepJSON(t, dir).Leads[0].ID
	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", "old\napp | demo")
	if !strings.Contains(fileText(t, cfg), "count: 12") {
		t.Errorf("config =\n%s", fileText(t, cfg))
	}

	addLegacy(t, dir, "NewScreen")
	got := sweepJSON(t, dir)
	if got.Open != 1 || got.Dismissed != 0 || len(got.Unmatched) != 0 || len(got.Leads) != 1 {
		t.Fatalf("grown: %+v", got)
	}
	g := got.Leads[0]
	if g.ID != id || g.Count != 13 || len(g.Evidence) != 13 || g.Dismissed != "" || !strings.HasSuffix(g.Reason, "; 1 more than when it was dismissed (old app | demo)") ||
		!slices.ContainsFunc(g.Evidence, func(e LeadEvidence) bool { return e.Note == "NewScreen" }) {
		t.Errorf("grown: %+v", g)
	}
	if out, _, err := run(t, "--root", dir, "sweep", "--format", "md"); err != nil || !strings.Contains(out, `(old app \| demo)`) {
		t.Errorf("md: %v\n%s", err, out)
	}
	if all := sweepJSON(t, dir, "--all"); !reflect.DeepEqual(all, got) {
		t.Errorf("--all = %+v", all)
	}
	out, _, err := run(t, "--root", dir, "config", "check")
	if err != nil || !strings.Contains(out, "group of 13 lead(s), open again: it had 12 when dismissed") {
		t.Errorf("config check: %v\n%s", err, out)
	}

	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", "still old")
	if got := sweepJSON(t, dir); got.Open != 0 || got.Dismissed != 1 {
		t.Errorf("dismissed again: %+v", got)
	}
	if text := fileText(t, cfg); !strings.Contains(text, "count: 13") || strings.Contains(text, "count: 12") {
		t.Errorf("config =\n%s", text)
	}

	addLegacy(t, dir, "NewerScreen")
	sweepRun(t, "--root", dir, "sweep", "restore", id)
	if got := sweepJSON(t, dir); got.Open != 1 || got.Leads[0].Count != 14 || strings.Contains(got.Leads[0].Reason, "dismissed") {
		t.Errorf("restored: %+v", got)
	}
}

// More direct calls than the developer saw are a new question, as with a group.
func TestSweepDirectCallsComeBackWhenThereAreMore(t *testing.T) {
	calls := func(n int) string {
		return "import { getAnalytics, logEvent } from '@react-native-firebase/analytics';\n" + strings.Repeat("logEvent(getAnalytics(), 'x');\n", n)
	}
	dir := rnApp(t, map[string]string{"src/a.ts": calls(2)}).Root
	cfg := filepath.Join(dir, ".appstorys-cli.yaml")
	id := sweepJSON(t, dir).Leads[0].ID
	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", "not\nwanted")
	saved := fileText(t, cfg)
	if !strings.Contains(saved, "count: 2") {
		t.Errorf("config =\n%s", saved)
	}
	check := func(n int, file string, open bool, detail string) {
		t.Helper()
		writeFile(t, dir, file, calls(n))
		got := sweepJSON(t, dir)
		if want := b2i(open); got.Open != want || got.Dismissed != 1-want || len(got.Unmatched) != 0 {
			t.Fatalf("%d in %s: %+v", n, file, got)
		}
		all := sweepJSON(t, dir, "--all").Leads
		if len(all) != 1 || all[0].ID != id || (all[0].Dismissed == "") != open {
			t.Errorf("%d in %s: --all = %+v", n, file, all)
		}
		if open && !strings.HasSuffix(all[0].Reason, "; 1 more than when it was dismissed (not wanted)") {
			t.Errorf("reason = %q", all[0].Reason)
		}
		out, _, err := run(t, "--root", dir, "config", "check")
		if err != nil || !strings.Contains(out, detail) {
			t.Errorf("config check: %v\n%s", err, out)
		}
	}
	check(1, "src/a.ts", false, "leads it hides, of 1 direct call(s)")
	check(2, "src/a.ts", false, "leads it hides, of 2 direct call(s)")
	check(1, "src/b.ts", true, "lead of 3 direct call(s), open again: it had 2 when dismissed")

	sweepRun(t, "--root", dir, "sweep", "dismiss", id, "--reason", "still not")
	if text := fileText(t, cfg); !strings.Contains(text, "count: 3") || strings.Contains(text, "count: 2") {
		t.Errorf("config =\n%s", text)
	}
	writeFile(t, dir, "src/b.ts", calls(9))
	sweepRun(t, "--root", dir, "sweep", "restore", id)
	if got := sweepJSON(t, dir); got.Open != 1 || strings.Contains(got.Leads[0].Reason, "dismissed") {
		t.Errorf("restored: %+v", got)
	}
	// An entry saved before counts were still covers everything.
	writeFile(t, dir, ".appstorys-cli.yaml", regexp.MustCompile(`,? *count: \d+|\n +count: \d+`).ReplaceAllString(saved, ""))
	if strings.Contains(fileText(t, cfg), "count") {
		t.Fatalf("config =\n%s", fileText(t, cfg))
	}
	if got := sweepJSON(t, dir); got.Open != 0 || got.Dismissed != 1 {
		t.Errorf("without a count: %+v", got)
	}
}

func TestSweepDismissedGroupSizes(t *testing.T) {
	table := usedIn("src/routes.ts", leadsIn(kindScreenUnregistered, "src/", 13))
	folder := leadsIn(kindScreenElsewhere, "legacy/", 13)
	for name, tc := range map[string]struct {
		leads      []Lead
		place      string
		count      int
		open, left int // leads listed as open and as dismissed
	}{
		"as many":              {folder[:12], "legacy/", 12, 0, 1},
		"fewer":                {folder[:10], "legacy/", 12, 0, 1},
		"more":                 {folder, "legacy/", 12, 1, 0},
		"more, but too few":    {folder[:3], "legacy/", 2, 1, 0},
		"written by hand":      {folder, "legacy/", 0, 0, 1},
		"a table with more":    {table, "src/routes.ts", 12, 1, 0},
		"a table with as many": {table, "src/routes.ts", 13, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			id := leadID(tc.leads[0].Kind, tc.place, "")
			var r SweepReport
			r.settle(tc.leads, []string{"src/Home.tsx"}, []config.DismissedLead{{ID: id, Reason: "old", Count: tc.count}}, true)
			if r.Open != tc.open || r.Dismissed != tc.left || len(r.Unmatched) != 0 || len(r.Leads) != 1 || r.Leads[0].ID != id || r.Leads[0].Count != len(tc.leads) {
				t.Errorf("report = %+v", r)
			}
		})
	}
}

// A table's leads are a question of their own, wherever the table and its
// screens are.
func TestSweepDismissedFolderKeepsTables(t *testing.T) {
	in := func(names string, leads []Lead) []Lead {
		for i := range leads {
			leads[i].Symbol = names + leads[i].Symbol
			leads[i].File = strings.Replace(leads[i].File, "Old", names, 1)
			leads[i].ID = leadID(leads[i].Kind, leads[i].File, leads[i].Symbol)
		}
		return leads
	}
	leads := append(in("Page", usedIn("legacy/routes.ts", leadsIn(kindScreenUnregistered, "legacy/", 11))), leadsIn(kindScreenUnregistered, "legacy/", 12)...)
	folder, table := leadID(kindScreenUnregistered, "legacy/", ""), leadID(kindScreenUnregistered, "legacy/routes.ts", "")
	var r SweepReport
	r.settle(leads, nil, []config.DismissedLead{{ID: folder, Reason: "old", Count: 12}}, true)
	if r.Open != 1 || r.Dismissed != 1 || len(r.Leads) != 2 || r.Leads[0].ID != folder || r.Leads[0].Count != 12 || r.Leads[1].ID != table || r.Leads[1].Count != 11 || r.Leads[1].Dismissed != "" {
		t.Errorf("report = %+v", r)
	}
}

func TestSweepTableFix(t *testing.T) {
	table := func(note string) []Lead {
		leads := usedIn("src/routes.ts", leadsIn(kindScreenUnregistered, "src/", 11))
		for i := range leads {
			leads[i].Evidence[0].Note = note
		}
		return leads
	}
	unread := newLead(kindRegistrationUnread, "routes", "src/routes.ts", 5)
	other := newLead(kindRegistrationUnread, "routes", "src/other.ts", 5)
	for name, tc := range map[string]struct {
		leads       []Lead
		has, hasNot string
	}{
		"a table":               {append(table("Page"), other), "run sweep again after adding it: if this question is still there, remove the entry and list the names under screens.extra instead", other.ID},
		"functions that import": {table("() => import('./Page')"), "screens.extra", "route_tables"},
		"an unread one":         {append(table("Page"), unread), "settle " + unread.ID + " first", "route_tables"},
	} {
		t.Run(name, func(t *testing.T) {
			var r SweepReport
			r.settle(tc.leads, []string{"src/Home.tsx"}, nil, true)
			g := r.Leads[0]
			if !g.isGroup() || !strings.Contains(g.Fix, tc.has) || strings.Contains(g.Fix, tc.hasNot) || !strings.Contains(g.Fix, "screens.extra") ||
				!strings.Contains(g.Fix, "sweep dismiss "+g.ID) || !strings.Contains(g.Fix, "until it has more") {
				t.Errorf("Fix = %s", g.Fix)
			}
		})
	}
}

// Fleetbase: no setting reads a table of functions, so its leads say that's what
// it is. A lazy component is one that a setting does read.
func TestSweepNotesTablesOfFunctions(t *testing.T) {
	report, err := buildSweep(rnApp(t, map[string]string{
		"src/nav.tsx":       rnNav(`<Stack.Screen name="Home" component={Home} />`) + rnHome,
		"src/pages.ts":      "export const pages = { tip: { load: () => import('./TipScreen') }, faq: { screen: lazy(() => import('./FaqScreen')) } };\n",
		"src/TipScreen.tsx": "export default function TipScreen() { return <View />; }\n",
		"src/FaqScreen.tsx": "export default function FaqScreen() { return <View />; }\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	notes := map[string]string{}
	for _, l := range report.Leads {
		notes[l.Symbol] = l.Evidence[0].Note
	}
	if want := map[string]string{"TipScreen": "() => import('./TipScreen')", "FaqScreen": "import('./FaqScreen')"}; !reflect.DeepEqual(notes, want) {
		t.Errorf("notes = %v, want %v", notes, want)
	}
}

// Keeping both sides of a merge conflict leaves two entries for one ID.
func TestSweepDuplicateDismissals(t *testing.T) {
	entry := func(l Lead, reason string, count int) string {
		e := fmt.Sprintf("    - {id: \"%s\", kind: %s, symbol: %s, reason: %s", l.ID, l.Kind, l.Symbol, reason)
		if count > 0 {
			e += fmt.Sprintf(", count: %d", count)
		}
		return e + "}\n"
	}
	for name, tc := range map[string]struct {
		dir    func(*testing.T) string
		counts [2]int
		open   int // before dismissing again
	}{
		"group, larger first":   {legacyApp, [2]int{12, 11}, 0},
		"group, larger last":    {legacyApp, [2]int{11, 12}, 0},
		"group, both too small": {legacyApp, [2]int{11, 10}, 1},
		"group, no count first": {legacyApp, [2]int{0, 11}, 0},
		"group, no count last":  {legacyApp, [2]int{11, 0}, 0},
		"single":                {sweepApp, [2]int{0, 0}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := tc.dir(t)
			cfg := filepath.Join(dir, ".appstorys-cli.yaml")
			lead := sweepJSON(t, dir).Leads[0]
			other := "    - {id: \"ffffffff\", kind: tracker, symbol: Gone, reason: old}\n"
			text := "version: 1\nsweep:\n  dismissed:\n" + entry(lead, "ours", tc.counts[0]) + other + entry(lead, "theirs", tc.counts[1]) + other
			if err := os.WriteFile(cfg, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			got := sweepJSON(t, dir)
			if all := sweepJSON(t, dir, "--all").Leads; got.Open != tc.open || got.Dismissed != len(all)-tc.open || len(got.Unmatched) != 1 {
				t.Errorf("report = %+v", got)
			}
			out, _, _ := run(t, "--root", dir, "config", "check")
			if strings.Count(out, lead.ID) != 1 || strings.Count(out, "ffffffff") != 1 {
				t.Errorf("config check:\n%s", out)
			}

			sweepRun(t, "--root", dir, "sweep", "dismiss", lead.ID, "--reason", "merged")
			if left := sweepJSON(t, dir).Leads; slices.ContainsFunc(left, func(l Lead) bool { return l.ID == lead.ID }) {
				t.Errorf("still open: %+v", left)
			}
			if text := fileText(t, cfg); strings.Count(text, lead.ID) != 1 || !strings.Contains(text, "merged") || strings.Contains(text, "ours") || strings.Contains(text, "theirs") {
				t.Errorf("config =\n%s", text)
			}
		})
	}
}

func TestSweepFolderThatHidesNothing(t *testing.T) {
	kind := kindScreenUnregistered
	table := usedIn("legacy/routes.ts", leadsIn(kind, "legacy/", 12))
	folder := config.DismissedLead{ID: leadID(kind, "legacy/", ""), Kind: kind, Symbol: "legacy/", Reason: "old", Count: 12}
	each := func(leads []Lead) (out []config.DismissedLead) {
		for _, l := range leads {
			out = append(out, config.DismissedLead{ID: l.ID, Reason: "one by one"})
		}
		return out
	}
	for name, tc := range map[string]struct {
		leads     []Lead
		dismissed []config.DismissedLead
		unmatched int
	}{
		"only a table's group":              {table, []config.DismissedLead{folder}, 1},
		"and one of the table's on its own": {table, append(each(table[:1]), folder), 1},
		"a dismissed table":                 {table, []config.DismissedLead{folder, {ID: leadID(kind, "legacy/routes.ts", ""), Reason: "old"}}, 1},
		"all of them on their own":          {leadsIn(kind, "legacy/", 12), append(each(leadsIn(kind, "legacy/", 12)), folder), 0},
		"all of a table's on their own":     {table, append(each(table), config.DismissedLead{ID: leadID(kind, "legacy/routes.ts", ""), Reason: "old"}), 0},
	} {
		t.Run(name, func(t *testing.T) {
			var r SweepReport
			r.settle(tc.leads, nil, tc.dismissed, true)
			if len(r.Unmatched) != tc.unmatched || tc.unmatched == 1 && r.Unmatched[0] != folder {
				t.Errorf("Unmatched = %+v", r.Unmatched)
			}
		})
	}
}

func TestSweepTableOfFunctionsOverLines(t *testing.T) {
	leads := usedIn("src/routes.ts", leadsIn(kindScreenUnregistered, "src/", 11))
	for i := range leads {
		leads[i].Evidence[0].Note = "() =>\n      import('./Page')"
	}
	if fix := groupLeads(leads, []string{"src/Home.tsx"})[0].Fix; strings.Contains(fix, "route_tables") {
		t.Errorf("Fix = %s", fix)
	}
}
