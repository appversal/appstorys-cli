package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/output"
	"github.com/appversal/appstorys-cli/internal/project"
)

// newConfigCheckCmd shows what each entry of .appstorys-cli.yaml matched in
// the code, so a developer editing the spec sees a declaration that does
// nothing (a misspelled helper, a class that was renamed) instead of a
// silently shorter list. Loading the file already rejects unknown keys.
func newConfigCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Show what each .appstorys-cli.yaml entry matches in the code",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())
			rows, unmatched, err := configCheckRows(app)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				fmt.Fprintln(app.Out, "No entries to check: .appstorys-cli.yaml declares no init, screen or event settings.")
				return nil
			}
			if err := output.WriteTable(app.Out, []string{"entry", "matches", "detail"}, rows); err != nil {
				return err
			}
			if unmatched > 0 {
				what := fmt.Sprintf("%d entries match", unmatched)
				if unmatched == 1 {
					what = "1 entry matches"
				}
				return &CLIError{Code: ExitFindings, Err: fmt.Errorf("%s nothing in the code: check the names", what)}
			}
			return nil
		},
	}
}

func configCheckRows(app *App) (rows [][]string, unmatched int, err error) {
	cfg := *app.Config
	sites, _, err := scanProject(app, nil)
	if err != nil {
		return nil, 0, err
	}
	add := func(entry string, n int, detail string) {
		m := fmt.Sprint(n)
		if n == 0 {
			unmatched++
			m = "0 (!)"
		}
		rows = append(rows, []string{entry, m, detail})
	}
	countVia := func(kind, via string) int {
		n := 0
		for _, s := range sites {
			if s.Kind == kind && s.Via == via {
				n++
			}
		}
		return n
	}

	for _, w := range cfg.Wrappers {
		concept := w.Concept
		if concept == "" {
			concept = "event"
		}
		if w.Name != "" {
			add("wrappers: "+w.Name, countVia(concept, w.Name), concept+" calls through it")
		}
		for _, r := range w.Receivers {
			call := strings.TrimSpace(r) + "." + w.Method
			add("wrappers: "+call, countVia(concept, call), concept+" calls through it")
		}
	}
	for _, t := range cfg.Screens.Trackers {
		add("screens.trackers: "+t.Widget, countVia("screen", t.Widget), "screens it tracks")
	}
	for _, c := range cfg.Events.Classes {
		add("events.classes: "+c.Base, countVia("event", c.Base), "event classes found")
	}

	infos, err := project.Detect(app.Root, nil)
	if err != nil {
		return nil, 0, err
	}
	flutter := false
	for _, info := range infos {
		flutter = flutter || info.Platform == project.Flutter
	}
	if !flutter {
		return rows, unmatched, nil
	}
	inv, err := flutterInventoryFor(app)
	if err != nil {
		return nil, 0, err
	}
	if cfg.Init.Entry != "" || cfg.Init.After != "" || len(inv.Mains) > 1 {
		file, key, err := inv.initEntry(cfg.Init)
		if err != nil {
			add("init.entry: "+cfg.Init.Entry, 0, err.Error())
		} else {
			how := "chosen: the one function every entry file calls"
			switch {
			case cfg.Init.Entry != "":
				how = "from init.entry"
			case key == "main":
				how = "chosen: main()"
			}
			add("init: "+key+"()", 1, file+" ("+how+")")
			if cfg.Init.After != "" {
				data, _ := os.ReadFile(filepath.Join(app.Root, file))
				n := strings.Count(string(data), cfg.Init.After)
				add("init.after: "+cfg.Init.After, n, "in "+file+"; with no match, init goes first in "+key+"()")
			}
		}
	}
	for _, h := range cfg.Screens.RouteHelpers {
		helper := []dart.RouteHelper{{Call: h.Call, Pos: h.WidgetArg.Position, Name: h.WidgetArg.Named}}
		n := 0
		for _, rel := range inv.Files {
			tree, data, closeFn, err := parseDartFile(app.Root, rel)
			if err != nil {
				return nil, 0, err
			}
			for _, r := range dart.PageRoutes(tree, data, helper) {
				if len(r.Chain) > 0 && !strings.HasSuffix(r.Chain[0].Name, "PageRoute") {
					n++
				}
			}
			closeFn()
		}
		add("screens.route_helpers: "+h.Call, n, "calls whose screen widget was read")
	}
	classExists := func(name string) int {
		if inv.isProjectWidget(name) {
			return 1
		}
		return 0
	}
	for _, name := range cfg.Screens.Extra {
		add("screens.extra: "+name, classExists(name), "widget class in lib/")
	}
	for _, name := range cfg.Screens.Ignore {
		add("screens.ignore: "+name, classExists(name), "widget class in lib/")
	}
	for widget, name := range cfg.Screens.Names {
		add("screens.names: "+widget, classExists(widget), "tracked as \""+name+"\"")
	}
	return rows, unmatched, nil
}
