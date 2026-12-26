package cli

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// rnScanNeedles are texts at least one of which is in any file that has a call
// sm can match: the SDK's name or an alias of it, one of the app's declared
// helpers, or the appstorys= tag attribute. trackEvent is there for a file that
// gets the SDK from another one, under another name.
func rnScanNeedles(sm *symbols.Map, cfg config.Config) []string {
	out := append([]string{"appstorys", "trackEvent"}, sm.Receivers...)
	out = append(out, cfg.Receivers...)
	for _, w := range cfg.Wrappers {
		if w.Method != "" {
			out = append(out, w.Method)
		} else if parts := strings.Split(w.Name, "."); w.Name != "" {
			out = append(out, parts[len(parts)-1])
		}
	}
	for _, t := range cfg.Screens.Trackers {
		out = append(out, t.Widget)
	}
	return out
}

// resolveReactNativeNames settles, from source, the names of screen calls whose
// name argument isn't a literal: a constant, an enum member, or a property of a
// constant object or class instance, in this file, another of the app's, or
// another package of its workspace. A `cond ? 'a' : 'b'` name is two calls.
//
// Anything else stays dynamic, with its source in NameExpr as reports show it. Events are read
// by rnEventReader.
func resolveReactNativeNames(root string, sites []extract.CallSite) ([]extract.CallSite, error) {
	var x *rnIndex
	out := make([]extract.CallSite, 0, len(sites))
	for _, s := range sites {
		if !s.Dynamic || s.NameExpr == "" || s.Kind != "screen" {
			out = append(out, s)
			continue
		}
		if x == nil {
			var err error
			if x, err = newRNIndex(root); err != nil {
				return nil, err
			}
			defer x.close()
		}
		m := x.module(s.File)
		if m == nil {
			out = append(out, s)
			continue
		}
		var names []string
		shown := hiddenText
		if expr := exprIn(callAt(m, s), m, s.NameExpr); expr != nil {
			names = x.stringValues(m, expr, 0)
			shown = shownSource(m, expr, namedBy(expr))
		}
		s.NameExpr = shown
		if len(names) == 0 {
			out = append(out, s)
			continue
		}
		for _, name := range names {
			r := s
			r.Name, r.Dynamic, r.ResolvedFrom = name, false, s.NameExpr
			out = append(out, r)
		}
	}
	return out, nil
}

// exprIn is the argument of call written as text.
func exprIn(call *sitter.Node, m *ts.Module, text string) *sitter.Node {
	var found *sitter.Node
	ts.Walk(call, func(n *sitter.Node) bool {
		if found == nil && n.IsNamed() && n.Kind() != "arguments" && strings.TrimSpace(m.Text(n)) == text && n.Id() != call.Id() {
			found = n
		}
		return found == nil
	})
	return found
}
