package cli

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/project"
)

// rnUnread is a registration, or an object that looks like the app's own route
// table, that the CLI saw but couldn't read screens from. Reporting it keeps a
// short list of screens from passing for the whole app.
type rnUnread struct {
	File string
	Line int
	What string // the element, call or object
	// Set for a table: how many components it holds that aren't known screens,
	// and the property holding each one, "" when the values are the components.
	Components int
	Key        string
}

func (u rnUnread) problem() string {
	if u.Components > 0 {
		return fmt.Sprintf("%s looks like a route table with %d components the CLI doesn't list as screens", u.What, u.Components)
	}
	return "couldn't read which screens " + u.What + " registers here"
}

func (u rnUnread) fix() string {
	if u.Components > 0 {
		table := "{object: " + u.What
		if u.Key != "" {
			table += ", component_key: " + u.Key
		}
		return "if they are screens, add to .appstorys-cli.yaml under screens.route_tables: " + table + "}"
	}
	return "describe the call or element the app registers screens with under screens.route_helpers in .appstorys-cli.yaml, or list the components under screens.extra"
}

// unreadCheck is status's check for what doctor couldn't read.
func unreadCheck(doctor []DoctorResult) StatusCheck {
	c := StatusCheck{ID: "screens.unread", Title: "Every place that registers screens could be read", Status: CheckPass}
	var problems, fixes []string
	for _, r := range doctor {
		if r.Check != rnUnreadCheck {
			continue
		}
		if c.File == "" {
			c.File, c.Line = r.File, r.Line
		}
		problems = append(problems, fmt.Sprintf("%s:%d: %s", r.File, r.Line, strings.TrimPrefix(r.Status, "warn: ")))
		if !slices.Contains(fixes, r.Note) {
			fixes = append(fixes, r.Note)
		}
	}
	if len(problems) == 0 {
		return c
	}
	c.Status = CheckWarn
	c.Reason = "some screens may be missing from this report: " + strings.Join(problems[:min(5, len(problems))], "; ")
	if n := len(problems) - 5; n > 0 {
		c.Reason += fmt.Sprintf("; and %d more (doctor lists them)", n)
	}
	c.Manual = strings.Join(fixes[:min(5, len(fixes))], "; ")
	return c
}

// cantRead records that r's screens are unknown. It leaves out what only looks
// like a registration, and Expo Router's elements, which set a route's options.
func (x *rnIndex) cantRead(m *ts.Module, r ts.Route) {
	root, _, _ := strings.Cut(r.Via, ".")
	spec := m.Imports[root].Spec
	if r.Guess || x.unused[m.File] || spec == "expo-router" || strings.HasPrefix(spec, "expo-router/") {
		return
	}
	u := rnUnread{File: m.File, Line: r.Line, What: r.Via}
	if !slices.Contains(x.unread, u) {
		x.unread = append(x.unread, u)
	}
}

var (
	rnTableName  = regexp.MustCompile(`(?i)navigat|route|screen|scene|page`)
	rnScreenName = regexp.MustCompile(`(?i)screen|scene|page|view`)
	rnNotATable  = regexp.MustCompile(`(?i)stor(y|ies)\b|story_?book|playground|fixture`)
)

// rnTableMin is how many unlisted components make an object worth reporting.
const rnTableMin = 5

// unreadTables finds the top-level objects that map names to components, or to
// objects holding one, where both the object and its components are named like
// screens and most of those aren't screens the CLI lists.
func (x *rnIndex) unreadTables(files []string, screens []rnScreen, configured []ts.RouteTable) []rnUnread {
	known := map[string]bool{}
	for _, s := range screens {
		if s.Comp != nil {
			known[s.compKey()] = true
		}
	}
	x.platform = "ios"
	var out []rnUnread
	for _, m := range x.modulesWith(files, []string{"omponent:", "screen:", "Screen", "Page"}) {
		if x.unused[m.File] || rnNotATable.MatchString(m.File) {
			continue
		}
		for name, decl := range m.Decls {
			obj := ts.Unwrap(decl)
			if obj == nil || obj.Kind() != "object" || !rnTableName.MatchString(name+" "+path.Base(m.File)) ||
				slices.ContainsFunc(configured, func(t ts.RouteTable) bool { return t.Object == name }) {
				continue
			}
			for _, key := range []string{"", "component", "Component", "getComponent", "screen"} {
				if n := x.unlisted(m, obj, key, known); n >= rnTableMin {
					out = append(out, rnUnread{File: m.File, Line: int(decl.StartPosition().Row) + 1, What: name, Components: n, Key: key})
					break
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b rnUnread) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	return out
}

// unlisted counts the different components of obj that aren't in known, or 0
// when obj isn't a map of screens.
func (x *rnIndex) unlisted(m *ts.Module, obj *sitter.Node, key string, known map[string]bool) int {
	entries := ts.ObjectEntries(obj, m.Src)
	if len(entries) < rnTableMin {
		return 0
	}
	found, named := 0, 0
	missing := map[string]bool{}
	for _, e := range entries {
		v := ts.Unwrap(e.Value)
		if key != "" {
			p, ok := ts.Property(v, m.Src, key)
			if !ok {
				continue
			}
			v = ts.Unwrap(p)
		}
		if ts.IsFunction(v) && !ts.LoadsModule(v, m.Src) {
			continue // written in place: a renderer, not a screen of its own
		}
		c, ok := x.component(m, ts.LazyValue(v, m.Src), 0)
		if !ok || !project.IsReactNativeAppFile(c.Mod.File) {
			continue
		}
		found++
		if rnScreenName.MatchString(c.Name + " " + c.Mod.File) {
			named++
		}
		if k := (rnScreen{Comp: &c}).compKey(); !c.Navigator && !known[k] {
			missing[k] = true
		}
	}
	if found*5 < len(entries)*4 || named*2 < found || len(missing)*2 < found {
		return 0
	}
	return len(missing)
}
