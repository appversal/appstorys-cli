package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// planIntegrateReactNative proposes wrapping what each untracked screen returns
// in <AppStorys.Screen name="...">, which both tracks the screen and hosts its
// overlays, and importing the SDK where a wrapped file lacks it.
//
// One wrap is several insertions (an opening and closing tag for each return),
// sharing one ID so they're shown and applied together. The import has its own
// ID, since two screens in a file share it; withWrapperSetup adds it when only
// one screen is applied. A screen that can't be wrapped safely is left to
// doctor, which says why (wrapProblem).
func planIntegrateReactNative(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	inv, err := reactNativeInventory(app)
	if err != nil {
		return nil, err
	}
	defer inv.close()

	names := inv.namesByComponent()
	planned := map[string]bool{}
	imported := map[string]bool{}
	var suggestions []suggest.Suggestion
	for _, s := range inv.Screens {
		if wrapProblem(s, names) != "" || planned[s.compKey()] || len(inv.Index.screenSites(sites, *s.Comp, "screen")) > 0 {
			continue
		}
		planned[s.compKey()] = true
		m := s.Comp.Mod
		if !imported[m.File] {
			imported[m.File] = true
			if ins, present := m.NamedImport(reactNativePackage, "AppStorys"); !present {
				suggestions = append(suggestions, suggest.Suggestion{
					ID: suggest.StableID("screen", m.File, rnImportAnchor), Kind: "screen", File: m.File,
					InsertAt: ins.At, Snippet: ins.Text, Anchor: rnImportAnchor,
					Reason: "Import the AppStorys SDK, which the screen wrapper needs", Confidence: 0.9,
				})
			}
		}
		comp := s.Comp.Name
		if comp == "" {
			comp = s.Name
		}
		id := suggest.StableID("screen", m.File, "wrap-screen-"+comp+"-"+s.Name)
		reason := fmt.Sprintf("Wrap what %s returns in <AppStorys.Screen name=%q>, which also tracks the screen", comp, s.Name)
		for _, e := range ts.WrapReturns(ts.RenderFunc(s.Comp.Node, m.Src), m.Src, "<AppStorys.Screen name="+jsxString(s.Name)+">", "</AppStorys.Screen>") {
			suggestions = append(suggestions, suggest.Suggestion{
				ID: id, Kind: "screen", File: m.File, Line: s.Comp.line(), InsertAt: e.At, Snippet: e.Text,
				Anchor: comp, Reason: reason, Confidence: 0.9, Requires: []string{"confirm screen name"},
			})
		}
	}
	return suggestions, nil
}

const rnImportAnchor = "import-" + reactNativePackage

// jsxString is s as a JSX attribute value.
func jsxString(s string) string {
	if !strings.ContainsAny(s, "\"&\\\n") {
		return `"` + s + `"`
	}
	b, _ := json.Marshal(s)
	return "{" + string(b) + "}"
}
