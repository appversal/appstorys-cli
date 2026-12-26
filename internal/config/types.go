// Package config resolves .appstorys-cli.yaml, environment variables and
// CLI flags into one Config, following the precedence flags -> env ->
// repo config -> defaults.
package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"gopkg.in/yaml.v3"
)

// Config is the parsed shape of .appstorys-cli.yaml.
type Config struct {
	Version   int               `yaml:"version"`
	Platforms []string          `yaml:"platforms,omitempty"`
	Include   []string          `yaml:"include,omitempty"`
	Exclude   []string          `yaml:"exclude,omitempty"`
	Receivers []string          `yaml:"receivers,omitempty"`
	Wrappers  []WrapperConfig   `yaml:"wrappers,omitempty"`
	Naming    NamingConfig      `yaml:"naming,omitempty"`
	Rules     map[string]string `yaml:"rules,omitempty"`
	Screens   ScreensConfig     `yaml:"screens,omitempty"`
	Events    EventsConfig      `yaml:"events,omitempty"`
	Init      InitConfig        `yaml:"init,omitempty"`
	Integrate IntegrateConfig   `yaml:"integrate,omitempty"`
	API       APIConfig         `yaml:"api,omitempty"`
	Link      LinkConfig        `yaml:"link,omitempty"`
	Sweep     SweepConfig       `yaml:"sweep,omitempty"`
}

// APIConfig overrides where the AppStorys backend is (for staging). The
// built-in defaults are used when these are empty.
type APIConfig struct {
	URL      string `yaml:"url,omitempty"`
	AuthURL  string `yaml:"auth_url,omitempty"`
	ClientID string `yaml:"client_id,omitempty"`
}

// LinkConfig is written by `appstorys-cli link`. AppID guards against
// pushing this repo's report into a different account's app. PathKey is
// the HMAC key used to hash file paths and branch names before they're
// sent; it's generated locally and never sent, so the backend can't
// reverse the hashes. It's meant to be committed, so every developer's
// hashes agree.
type LinkConfig struct {
	AppID   string `yaml:"app_id,omitempty"`
	AppName string `yaml:"app_name,omitempty"`
	PathKey string `yaml:"path_key,omitempty"`
}

// SweepConfig is written by `appstorys-cli sweep dismiss`.
type SweepConfig struct {
	Dismissed []DismissedLead `yaml:"dismissed,omitempty"`
}

// DismissedLead is a sweep lead someone read and decided to leave. Only ID is
// matched; Kind and Symbol are for people reading the diff. Count is set for a
// group: how many leads it stood for, so that it comes back when there are more.
type DismissedLead struct {
	ID     string `yaml:"id"`
	Kind   string `yaml:"kind"`
	Symbol string `yaml:"symbol"`
	Reason string `yaml:"reason"`
	Count  int    `yaml:"count,omitempty"`
}

// WrapperConfig describes one of the app's own helpers around an SDK call,
// so scans read the names at its call sites as if it were the SDK call:
//
//   - name: a top-level function (`logEvent`) or a static method
//     (`Analytics.log`), matched exactly at the call.
//   - method + receivers: an instance method, matched by the method name on
//     one of the listed receiver expressions (`analyticsRepository`,
//     `_analytics`), since a call doesn't say its receiver's class.
//
// name_arg and props_arg point at the helper's arguments by position (0) or
// by name (event).
type WrapperConfig struct {
	Name      string   `yaml:"name,omitempty"`
	Method    string   `yaml:"method,omitempty"`
	Receivers []string `yaml:"receivers,omitempty"`
	Concept   string   `yaml:"concept"`
	NameArg   ArgSpec  `yaml:"name_arg"`
	PropsArg  *ArgSpec `yaml:"props_arg,omitempty"`
}

// check rejects an entry that no call could match.
func (w WrapperConfig) check() error {
	switch {
	case w.Method != "" && len(w.Receivers) == 0:
		return fmt.Errorf("method %s needs receivers, the names it's called on: {method: %s, receivers: [analytics], ...}. A function, a static method, or one called on self or this goes in name instead", w.Method, w.Method)
	case w.Method == "" && len(w.Receivers) > 0:
		return errors.New("receivers need a method")
	case w.Method == "" && w.Name == "":
		return errors.New("it needs a name, or a method and its receivers")
	}
	return nil
}

// ArgSpec points at a call argument: a YAML integer is a position, a string
// is a parameter name. `0.action` is the `action` property of the object passed
// at that position, `0.meta.action` a nested one, and `event.action` that of the
// object passed by name. Flutter reads no properties.
type ArgSpec struct {
	Position *int
	Named    string
	Path     string
}

var argPathRe = regexp.MustCompile(`^(\d+|[A-Za-z_$][\w$]*)((?:\.[A-Za-z_$][\w$]*)+)$`)

// UnmarshalYAML accepts `0`, `event`, `0.action` or `event.action`.
func (a *ArgSpec) UnmarshalYAML(n *yaml.Node) error {
	var i int
	if err := n.Decode(&i); err == nil {
		a.Position = &i
		return nil
	}
	var s string
	if err := n.Decode(&s); err != nil || s == "" {
		return fmt.Errorf("line %d: an argument is a position (0) or a parameter name (event)", n.Line)
	}
	if m := argPathRe.FindStringSubmatch(s); m != nil {
		a.Path = m[2][1:]
		if m[1][0] > '9' || m[1][0] < '0' {
			a.Named = m[1]
			return nil
		}
		pos, err := strconv.Atoi(m[1])
		if err != nil {
			return fmt.Errorf("line %d: %w", n.Line, err)
		}
		a.Position = &pos
		return nil
	}
	if s[0] >= '0' && s[0] <= '9' {
		return fmt.Errorf("line %d: %q: an argument's property is written 0.event or 0.meta.event", n.Line, s)
	}
	a.Named = s
	return nil
}

// MarshalYAML writes the form UnmarshalYAML reads.
func (a ArgSpec) MarshalYAML() (any, error) {
	if a.Position != nil {
		if a.Path != "" {
			return fmt.Sprintf("%d.%s", *a.Position, a.Path), nil
		}
		return *a.Position, nil
	}
	if a.Path != "" {
		return a.Named + "." + a.Path, nil
	}
	return a.Named, nil
}

// IsSet reports whether the spec points at an argument.
func (a ArgSpec) IsSet() bool { return a.Position != nil || a.Named != "" }

// NamingConfig holds naming-convention preferences used by lint rules.
type NamingConfig struct {
	Events string `yaml:"events,omitempty"`
}

// ScreensConfig tells screen discovery what it can't infer.
type ScreensConfig struct {
	// Ignore lists widget classes (or screen names) that are never screens.
	Ignore []string `yaml:"ignore,omitempty"`
	// Extra lists widget classes that are screens even though no route the
	// CLI reads shows them.
	Extra []string `yaml:"extra,omitempty"`
	// Names maps a widget class to the screen name to track it as, instead of
	// the name derived from the class.
	Names map[string]string `yaml:"names,omitempty"`
	// RouteHelpers are the app's own calls that take the screen widget and
	// build its route (`buildScreenRoute(screen: X())`).
	RouteHelpers []RouteHelperConfig `yaml:"route_helpers,omitempty"`
	// RouteTables are objects that map a screen's name to its component
	// (`{ Home: { Component: HomeScreen } }`). React Native only.
	RouteTables []RouteTableConfig `yaml:"route_tables,omitempty"`
	// Trackers are the app's own widgets that already track a screen and host
	// its overlays, the way AppStorysScreen does.
	Trackers []TrackerConfig `yaml:"trackers,omitempty"`
}

// RouteHelperConfig is a call whose widget_arg argument is the screen. On React
// Native it's a function or a JSX element, widget_arg is the component (a
// position, a prop, or a property of an object argument), and name_arg is the
// screen's name.
type RouteHelperConfig struct {
	Call      string   `yaml:"call"`
	WidgetArg ArgSpec  `yaml:"widget_arg"`
	NameArg   *ArgSpec `yaml:"name_arg,omitempty"`
}

// RouteTableConfig is a top-level object whose keys are screen names. Its values
// are the components, or objects holding the component under component_key.
type RouteTableConfig struct {
	Object       string `yaml:"object"`
	ComponentKey string `yaml:"component_key,omitempty"`
}

// TrackerConfig is a widget constructor that tracks the screen named by
// name_arg and hosts its overlays.
type TrackerConfig struct {
	Widget  string  `yaml:"widget"`
	NameArg ArgSpec `yaml:"name_arg"`
}

// EventsConfig tells event discovery what it can't infer.
type EventsConfig struct {
	// Classes are event objects: every subclass of Base whose constructor
	// passes a literal name to the base constructor is an event.
	Classes []EventClassConfig `yaml:"classes,omitempty"`
}

// EventClassConfig names an event base class and which argument of its
// constructor holds the event name (and properties).
type EventClassConfig struct {
	Base     string   `yaml:"base"`
	NameArg  ArgSpec  `yaml:"name_arg"`
	PropsArg *ArgSpec `yaml:"props_arg,omitempty"`
}

// InitConfig tells init where the call goes and what it passes.
type InitConfig struct {
	// TokenExpr is the API key expression (SDK 5.0.4+), e.g. `Env.appstorysKey`.
	TokenExpr string `yaml:"token_expr,omitempty"`
	// AppIDExpr and AccountIDExpr replace the --dart-define reads (SDK before
	// 5.0.4).
	AppIDExpr     string `yaml:"app_id_expr,omitempty"`
	AccountIDExpr string `yaml:"account_id_expr,omitempty"`
	// UserIDExpr is the signed-in user's id, when it's known where init runs.
	UserIDExpr string `yaml:"user_id_expr,omitempty"`
	// KeyConfirmed is the developer's word that the API key is set where the
	// init call reads it. The CLI doesn't read the environment or the files that
	// hold it, so status can't call the integration complete without it.
	KeyConfirmed bool `yaml:"key_confirmed,omitempty"`
	// Entry is the function the call goes in (`main`, `bootstrap`,
	// `AppBootstrap.run`), when the CLI's choice is wrong.
	Entry string `yaml:"entry,omitempty"`
	// After puts the call after the first statement in Entry containing this
	// text, e.g. `await Firebase.initializeApp(`.
	After string `yaml:"after,omitempty"`
}

// IntegrateConfig holds defaults for the `integrate` command.
type IntegrateConfig struct {
	MinConfidence float64  `yaml:"min_confidence,omitempty"`
	Flows         []string `yaml:"flows,omitempty"`
}
