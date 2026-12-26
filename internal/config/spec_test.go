package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The spec is edited by hand: a misspelled key must fail loudly, naming it.
func TestLoadRejectsUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, "version: 1\nscreens:\n  route_helper:\n    - call: buildScreenRoute\n")
	_, err := Load(LoadOptions{Root: dir})
	if err == nil || !strings.Contains(err.Error(), "route_helper") {
		t.Fatalf("Load() error = %v, want it to name the unknown key", err)
	}
}

func TestLoadSpec(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, `version: 1
init:
  entry: bootstrap
  after: "await Firebase.initializeApp("
  token_expr: Env.key
  user_id_expr: session.userId
screens:
  route_helpers:
    - call: buildScreenRoute
      widget_arg: screen
    - call: push
      widget_arg: 0
  trackers:
    - widget: TrackedPage
      name_arg: title
  names:
    HomePage: Home
wrappers:
  - method: track
    receivers: [analyticsRepository]
    concept: event
    name_arg: 0
    props_arg: properties
events:
  classes:
    - base: AnalyticsEvent
      name_arg: 0
`)
	cfg, err := Load(LoadOptions{Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Init.Entry != "bootstrap" || cfg.Init.After == "" || cfg.Init.UserIDExpr != "session.userId" {
		t.Errorf("init = %+v", cfg.Init)
	}
	h := cfg.Screens.RouteHelpers
	if len(h) != 2 || h[0].WidgetArg.Named != "screen" || h[1].WidgetArg.Position == nil || *h[1].WidgetArg.Position != 0 {
		t.Errorf("route_helpers = %+v", h)
	}
	if cfg.Screens.Names["HomePage"] != "Home" || cfg.Screens.Trackers[0].NameArg.Named != "title" {
		t.Errorf("screens = %+v", cfg.Screens)
	}
	w := cfg.Wrappers[0]
	if w.Method != "track" || w.Receivers[0] != "analyticsRepository" || w.PropsArg.Named != "properties" {
		t.Errorf("wrappers = %+v", cfg.Wrappers)
	}
	if cfg.Events.Classes[0].Base != "AnalyticsEvent" {
		t.Errorf("events = %+v", cfg.Events)
	}
}

// `config init` writes the template: it must load, and change nothing until
// the developer uncomments something.
func TestTemplateIsANoOp(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("templates", "default.appstorys-cli.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeRepoConfig(t, dir, string(data))
	cfg, err := Load(LoadOptions{Root: dir})
	if err != nil {
		t.Fatalf("the template doesn't load: %v", err)
	}
	def := Default()
	if len(cfg.Platforms) != len(def.Platforms) || len(cfg.Wrappers) != 0 || cfg.Init.TokenExpr != "" || len(cfg.Screens.RouteHelpers) != 0 {
		t.Errorf("the template sets values: %+v", cfg)
	}
}

// React Native entries: a property of an object argument, and route tables.
func TestLoadReactNativeSpec(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, `version: 1
screens:
  route_helpers:
    - {call: addScreen, widget_arg: 0.component, name_arg: 0.name}
  route_tables:
    - {object: routeScreens, component_key: Component}
wrappers:
  - {name: trackEvent, name_arg: 0.action}
`)
	cfg, err := Load(LoadOptions{Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	w := cfg.Wrappers[0].NameArg
	if w.Position == nil || *w.Position != 0 || w.Path != "action" {
		t.Errorf("name_arg = %+v, want position 0, path action", w)
	}
	if out, err := w.MarshalYAML(); err != nil || out != "0.action" {
		t.Errorf("MarshalYAML() = %v, %v, want 0.action back", out, err)
	}
	if h := cfg.Screens.RouteHelpers[0]; h.WidgetArg.Path != "component" || h.NameArg == nil || h.NameArg.Path != "name" {
		t.Errorf("route_helpers = %+v", h)
	}
	if tb := cfg.Screens.RouteTables; len(tb) != 1 || tb[0].Object != "routeScreens" || tb[0].ComponentKey != "Component" {
		t.Errorf("route_tables = %+v", tb)
	}
}

// A named argument can hold the name in one of its properties, as a position can.
func TestArgSpecNamedPath(t *testing.T) {
	var a ArgSpec
	if err := yaml.Unmarshal([]byte("event.meta.name"), &a); err != nil {
		t.Fatal(err)
	}
	if a.Named != "event" || a.Path != "meta.name" || a.Position != nil {
		t.Errorf("got %+v", a)
	}
	out, err := yaml.Marshal(a)
	if err != nil || strings.TrimSpace(string(out)) != "event.meta.name" {
		t.Errorf("got %q, %v", out, err)
	}
}

// Saving decisions edits one section: the rest of a hand-written file stays as
// it was, to the byte.
func TestWriteSweepKeepsTheRest(t *testing.T) {
	before := "# my spec\nversion:   1\n\nrules:\n    dynamic-name: 'off'   # ours\n\n\n# the link\nlink:\n    app_id: \"a1\"\n"
	after := "\n# what we name things\nnaming: {events: snake_case}\n"
	one := SweepConfig{Dismissed: []DismissedLead{{ID: "3f9a1c7e", Kind: "tracker", Symbol: "Page", Reason: "splash"}}}
	two := SweepConfig{Dismissed: append(one.Dismissed, DismissedLead{ID: "0badcafe", Kind: "tracker", Symbol: "Other", Reason: "two\n# lines"})}
	written := "# Written by `appstorys-cli sweep dismiss`. Commit it, so nobody has to look at these again. Put notes in reason: comments in here are not kept.\nsweep:\n"
	lf := func(s string) string { return s }
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	cut := func(s string) string { return strings.TrimSuffix(s, "\n") }
	for _, tc := range []struct {
		name  string
		shape func(string) string
	}{
		{"LF", lf}, {"CRLF", crlf}, {"no final newline", cut},
		{"CRLF, no final newline", func(s string) string { return strings.TrimSuffix(crlf(s), "\r\n") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".appstorys-cli.yaml")
			read := func() string {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			write := func(s SweepConfig) {
				t.Helper()
				if err := WriteSweep(path, s); err != nil {
					t.Fatal(err)
				}
				cfg, err := Load(LoadOptions{ExplicitPath: path})
				if err != nil {
					t.Fatalf("%v:\n%s", err, read())
				}
				if !reflect.DeepEqual(cfg.Sweep, s) {
					t.Errorf("sweep = %+v, want %+v in:\n%q", cfg.Sweep, s, read())
				}
			}
			orig := tc.shape(before + after)
			if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
				t.Fatal(err)
			}

			// Appended, changed and removed again.
			write(one)
			if got := read(); !strings.HasPrefix(got, orig) || !strings.Contains(strings.ReplaceAll(got, "\r\n", "\n"), written) {
				t.Errorf("appending changed what was there:\n%q", got)
			}
			if strings.Contains(orig, "\r\n") && strings.Count(read(), "\n") != strings.Count(read(), "\r\n") {
				t.Errorf("mixed line ends:\n%q", read())
			}
			if strings.HasSuffix(read(), "\n") != strings.HasSuffix(orig, "\n") {
				t.Errorf("final newline changed:\n%q", read())
			}
			write(two)
			write(SweepConfig{})
			if got := read(); got != orig {
				t.Errorf("removing left:\n%q\nwant\n%q", got, orig)
			}

			// In the middle of the file.
			if err := os.WriteFile(path, []byte(tc.shape(before+"sweep:\n  dismissed:\n    - {id: x, kind: tracker, symbol: A, reason: r}\n"+after)), 0o644); err != nil {
				t.Fatal(err)
			}
			write(two)
			head, tail, _ := strings.Cut(tc.shape(before+"sweep:\n\x00"+after), "\x00")
			if got := read(); !strings.HasPrefix(got, head) || !strings.HasSuffix(got, tail) {
				t.Errorf("replacing changed the rest:\n%q", got)
			}
			write(SweepConfig{})
			if got := read(); got != orig {
				t.Errorf("removing from the middle left:\n%q\nwant\n%q", got, orig)
			}

			// link shares the writer.
			if err := WriteLink(path, LinkConfig{AppID: "a2"}); err != nil {
				t.Fatal(err)
			}
			want := strings.Replace(orig, `app_id: "a1"`, "app_id: a2", 1)
			want = strings.Replace(want, "    app_id: a2", "  app_id: a2", 1)
			if got := read(); got != want {
				t.Errorf("WriteLink left:\n%q\nwant\n%q", got, want)
			}
		})
	}
}

// A file the section can't be cut out of is left alone.
func TestWriteSweepRefuses(t *testing.T) {
	for _, orig := range []string{"{version: 1}\n", "version: 1\n...\n", "- a\n"} {
		path := filepath.Join(t.TempDir(), ".appstorys-cli.yaml")
		if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
		err := WriteSweep(path, SweepConfig{Dismissed: []DismissedLead{{ID: "a"}}})
		data, _ := os.ReadFile(path)
		if err == nil || string(data) != orig {
			t.Errorf("%q: err = %v, file = %q", orig, err, data)
		}
	}
}

// IDs are hex, so some look like numbers: they stay the same text.
func TestDismissedIDsStayText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".appstorys-cli.yaml")
	var want SweepConfig
	for _, id := range []string{"12345678", "00000001", "1234e567"} {
		want.Dismissed = append(want.Dismissed, DismissedLead{ID: id, Kind: "tracker", Symbol: "A", Reason: "r"})
	}
	if err := WriteSweep(path, want); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(LoadOptions{Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Sweep, want) {
		t.Errorf("sweep = %+v, want %+v", cfg.Sweep, want)
	}
}
