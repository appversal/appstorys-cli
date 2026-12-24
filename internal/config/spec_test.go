package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
