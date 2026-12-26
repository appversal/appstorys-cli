package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/catalog"
	"github.com/appversal/appstorys-cli/internal/output"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

func newEventsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "events",
		Short: "Work with the deduplicated events/screens/positions catalog",
	}
	cmd.AddCommand(newEventsListCmd())
	return cmd
}

func newEventsListCmd() *cobra.Command {
	var (
		format string
		only   string
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "Deduplicated catalog of events, screens and widget positions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			switch only {
			case "", "events", "screens", "positions":
			default:
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("--only must be events, screens or positions, got %q", only)}
			}

			sites, _, err := scanProject(app, nil)
			if err != nil {
				return err
			}
			c := catalog.Build(sites)
			reserved := map[project.Platform]map[string]bool{}
			for _, s := range sites {
				if _, ok := reserved[s.Platform]; ok {
					continue
				}
				reserved[s.Platform] = map[string]bool{}
				if m, err := symbols.LoadPlatform(string(s.Platform)); err == nil {
					for _, r := range m.ReservedEvents {
						reserved[s.Platform][r] = true
					}
				}
			}
			c.MarkReserved(func(name string, platforms []project.Platform) bool {
				for _, p := range platforms {
					if reserved[p][name] {
						return true
					}
				}
				return false
			})

			switch format {
			case "json":
				return output.WriteJSON(app.Out, selectCatalog(c, only))
			case "md":
				return writeCatalogTable(app.Out, c, only, output.WriteMarkdownTable)
			case "table", "":
				return writeCatalogTable(app.Out, c, only, output.WriteTable)
			default:
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("unknown --format %q", format)}
			}
		},
	}

	cmd.Flags().StringVar(&format, "format", "table", "output format: table|json|md")
	cmd.Flags().StringVar(&only, "only", "", "restrict to events|screens|positions (default: all)")
	return cmd
}

// selectCatalog is the JSON for --only. Events and screens end with an
// Unresolved entry (no name; its At lists the call sites) when some call
// sites' names aren't determined by the source: skip it to read names only.
func selectCatalog(c catalog.Catalog, only string) any {
	withUnresolved := func(items []catalog.Item, kind string) []catalog.Item {
		if u, ok := c.Unresolved(kind); ok {
			return append(append([]catalog.Item{}, items...), u)
		}
		return items
	}
	switch only {
	case "events":
		return withUnresolved(c.Events, "event")
	case "screens":
		return withUnresolved(c.Screens, "screen")
	case "positions":
		return c.Positions
	default:
		return c
	}
}

var catalogHeaders = []string{"kind", "name", "platforms", "call-sites", "properties"}

func catalogRows(items []catalog.Item) [][]string {
	rows := make([][]string, 0, len(items))
	for _, it := range items {
		platforms := make([]string, len(it.Platforms))
		for i, p := range it.Platforms {
			platforms[i] = string(p)
		}
		props := "-"
		if len(it.Properties) > 0 {
			keys := make([]string, 0, len(it.Properties))
			for k := range it.Properties {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			propParts := make([]string, 0, len(keys))
			for _, k := range keys {
				propParts = append(propParts, fmt.Sprintf("%s:%s", k, it.Properties[k]))
			}
			props = strings.Join(propParts, ",")
		}
		name := it.Name
		switch {
		case it.Unresolved:
			name = "(unresolved)"
			props = "at " + strings.Join(it.At, ", ")
		case it.Reserved:
			name += " (reserved)"
		}
		rows = append(rows, []string{it.Kind, name, strings.Join(platforms, ","), fmt.Sprintf("%d", it.CallSites), props})
	}
	return rows
}

func writeCatalogTable(w io.Writer, c catalog.Catalog, only string, writer func(w io.Writer, headers []string, rows [][]string) error) error {
	var rows [][]string
	events := c.Events
	if u, ok := c.Unresolved("event"); ok {
		events = append(append([]catalog.Item{}, events...), u)
	}
	screens := c.Screens
	if u, ok := c.Unresolved("screen"); ok {
		screens = append(append([]catalog.Item{}, screens...), u)
	}
	switch only {
	case "events":
		rows = catalogRows(events)
	case "screens":
		rows = catalogRows(screens)
	case "positions":
		rows = catalogRows(c.Positions)
	default:
		rows = append(rows, catalogRows(events)...)
		rows = append(rows, catalogRows(screens)...)
		rows = append(rows, catalogRows(c.Positions)...)
	}
	return writer(w, catalogHeaders, rows)
}
