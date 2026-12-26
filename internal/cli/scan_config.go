package cli

import (
	"slices"
	"strconv"
	"strings"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// withConfigSymbols returns m with the symbols .appstorys-cli.yaml declares
// added: the app's event (or screen) helpers under `wrappers`, and its own
// screen-tracking widgets under `screens.trackers`. Each is matched like the
// SDK call it stands for, so scan, lint, status and events list all see the
// names at the helper's call sites. m itself is not changed.
func withConfigSymbols(m *symbols.Map, cfg config.Config) *symbols.Map {
	if len(cfg.Wrappers) == 0 && len(cfg.Screens.Trackers) == 0 {
		return m
	}
	out := *m
	out.Symbols = append([]symbols.Symbol{}, m.Symbols...)
	for _, w := range cfg.Wrappers {
		concept := w.Concept
		if concept == "" {
			concept = "event"
		}
		var calls []string
		if w.Name != "" {
			calls = append(calls, w.Name)
		}
		for _, r := range w.Receivers {
			if w.Method != "" {
				calls = append(calls, strings.TrimSpace(r)+"."+w.Method)
			}
		}
		for _, call := range calls {
			sym := symbols.Symbol{Concept: concept, Call: call, NameArg: argRef(w.NameArg)}
			if w.PropsArg != nil {
				sym.PropsArg = argRef(*w.PropsArg)
			}
			out.Symbols = append(out.Symbols, sym)
		}
	}
	for _, t := range cfg.Screens.Trackers {
		out.Symbols = append(out.Symbols,
			symbols.Symbol{Concept: "screen", Constructor: t.Widget, NameArg: argRef(t.NameArg)},
			symbols.Symbol{Concept: "overlay-host", Constructor: t.Widget},
		)
	}
	return &out
}

func argRef(a config.ArgSpec) *symbols.ArgRef {
	if !a.IsSet() {
		return nil
	}
	return &symbols.ArgRef{Positional: a.Position, Named: a.Named, Path: a.Path}
}

// configHelperEnclosings are the Enclosing names of the declared wrappers'
// own bodies (`Analytics.log`, or any `X.track` for an instance method), whose
// SDK call forwards a parameter: those calls are the helper, not events.
func isConfigHelperBody(cfg config.Config, s extract.CallSite) bool {
	for _, w := range cfg.Wrappers {
		if w.Name != "" && s.Enclosing == w.Name {
			return true
		}
		if w.Method != "" && (s.Enclosing == w.Method || strings.HasSuffix(s.Enclosing, "."+w.Method)) {
			return true
		}
	}
	return false
}

// explainWrappers says why a declared helper's call has no name when its entry
// points at an argument the call doesn't have.
func explainWrappers(sites []extract.CallSite, cfg config.Config) {
	for i := range sites {
		s := &sites[i]
		if !s.Dynamic || s.NameExpr != "" || s.Unread != "" {
			continue
		}
		for _, w := range cfg.Wrappers {
			if s.Via != w.Name && !slices.ContainsFunc(w.Receivers, func(r string) bool { return s.Via == strings.TrimSpace(r)+"."+w.Method }) {
				continue
			}
			s.Fix = "correct name_arg of its wrappers entry in .appstorys-cli.yaml"
			switch {
			case !w.NameArg.IsSet():
				s.Unread, s.Fix = "its wrappers entry in .appstorys-cli.yaml has no name_arg", "add it, the event name's position (0) or parameter name (event)"
			case w.NameArg.Position != nil:
				s.Unread = "no argument " + strconv.Itoa(*w.NameArg.Position) + " was found in the call"
			default:
				s.Unread = "no argument " + w.NameArg.Named + " was found in the call"
			}
			break
		}
	}
}
