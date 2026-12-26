package cli

import (
	"slices"

	"github.com/appversal/appstorys-cli/internal/lang/ts"
)

// asPage decides whether s, whose component renders a navigator, is a screen as
// well. Most aren't: they're a frame around the screens they show. It is one
// when it shows content of its own beside them, or when none of them can be
// tracked, because what they are is only known at runtime. all is every
// registration of the app.
func asPage(s rnScreen, all []rnScreen) (rnScreen, bool) {
	c := *s.Comp
	c.Navigator = false
	s.Comp = &c
	var names []string
	first, last := c.line(), int(c.Node.EndPosition().Row)+1
	inside, settled := false, false
	for _, in := range all {
		if in.File != c.Mod.File || in.Line < first || in.Line > last {
			continue
		}
		inside = true
		if in.Name != "" {
			settled = true
			if !slices.Contains(names, in.Name) {
				names = append(names, in.Name)
			}
		}
	}
	if !inside {
		return s, false
	}
	if !settled {
		return s, true
	}
	s.Inner = names
	return s, ts.ShowsBesideNavigator(c.Node, c.Mod.Src)
}
