// Package catalog builds the deduplicated events/screens/positions
// catalog `events list` shows, from a set of extracted CallSites. The
// register/approval flow itself (F3's core backend-facing feature) is
// Phase 2 work — this phase only builds the catalog that flow will show.
package catalog

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
)

// Item is one deduplicated catalog entry.
type Item struct {
	Name       string
	Kind       string // event | screen | position
	Platforms  []project.Platform
	CallSites  int
	Properties map[string]extract.PropType
	// Resolved lists how non-literal call sites' names were determined
	// (`ShopEvents.checkout`, `Analytics.log`); empty when every call
	// site is a literal.
	Resolved []string `json:",omitempty"`
	// Reserved marks a name the SDK uses for its own events: a custom event
	// with it is sent, but counted together with the SDK's own.
	Reserved bool `json:",omitempty"`
	// Unresolved marks the entry for call sites whose name the source
	// doesn't determine (Name is empty); At lists them as file:line.
	Unresolved bool     `json:",omitempty"`
	At         []string `json:",omitempty"`
}

// Catalog is the built events/screens/positions catalog.
type Catalog struct {
	Events    []Item
	Screens   []Item
	Positions []Item
	// Dynamic holds call sites whose name isn't a literal, listed
	// separately since they can't be registered (spec F3: "Dynamic
	// names are listed as unregistrable, with their call sites.").
	Dynamic []extract.CallSite
}

// Build deduplicates sites into a Catalog.
//
// Positions are collected from both screen calls' positions_arg and
// placement calls' position_arg, but aren't associated back to the
// screen they belong to (the request payload's {screen, position}
// pairing) — that needs static screen/nav discovery, which is `doctor`
// territory (Phase 2), not available from a flat CallSite list yet.
func Build(sites []extract.CallSite) Catalog {
	events := map[string]*Item{}
	screens := map[string]*Item{}
	positions := map[string]*Item{}
	var dynamic []extract.CallSite

	addPlatform := func(it *Item, p project.Platform) {
		if !slices.Contains(it.Platforms, p) {
			it.Platforms = append(it.Platforms, p)
		}
	}
	mergeProps := func(it *Item, props map[string]extract.PropType) {
		if len(props) == 0 {
			return
		}
		if it.Properties == nil {
			it.Properties = map[string]extract.PropType{}
		}
		for k, v := range props {
			old, ok := it.Properties[k]
			if !ok {
				it.Properties[k] = v
				continue
			}
			// The same property sent with different types: keep every type,
			// so the conflict lint reports shows in the catalog too.
			types := strings.Split(string(old), "|")
			if !slices.Contains(types, string(v)) {
				types = append(types, string(v))
				slices.Sort(types)
				it.Properties[k] = extract.PropType(strings.Join(types, "|"))
			}
		}
	}
	upsertPosition := func(name string, p project.Platform) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		it, ok := positions[name]
		if !ok {
			it = &Item{Name: name, Kind: "position"}
			positions[name] = it
		}
		it.CallSites++
		addPlatform(it, p)
	}

	for _, s := range sites {
		switch s.Kind {
		case "event":
			if s.Dynamic || s.Name == "" {
				dynamic = append(dynamic, s)
				continue
			}
			it, ok := events[s.Name]
			if !ok {
				it = &Item{Name: s.Name, Kind: "event"}
				events[s.Name] = it
			}
			it.CallSites++
			addPlatform(it, s.Platform)
			mergeProps(it, s.Properties)
			if s.ResolvedFrom != "" && !slices.Contains(it.Resolved, s.ResolvedFrom) {
				it.Resolved = append(it.Resolved, s.ResolvedFrom)
			}

		case "screen":
			if s.Dynamic || s.Name == "" {
				dynamic = append(dynamic, s)
				continue
			}
			it, ok := screens[s.Name]
			if !ok {
				it = &Item{Name: s.Name, Kind: "screen"}
				screens[s.Name] = it
			}
			it.CallSites++
			addPlatform(it, s.Platform)
			for pos := range strings.SplitSeq(s.Position, ",") {
				upsertPosition(pos, s.Platform)
			}

		case "placement":
			upsertPosition(s.Position, s.Platform)
		}
	}

	return Catalog{
		Events:    sortedValues(events),
		Screens:   sortedValues(screens),
		Positions: sortedValues(positions),
		Dynamic:   dynamic,
	}
}

func sortedValues(m map[string]*Item) []Item {
	out := make([]Item, 0, len(m))
	for _, v := range m {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// MarkReserved flags events whose name the SDK reserves for its own events.
func (c *Catalog) MarkReserved(reserved func(name string, platforms []project.Platform) bool) {
	for i := range c.Events {
		c.Events[i].Reserved = reserved(c.Events[i].Name, c.Events[i].Platforms)
	}
}

// Unresolved returns one entry per kind ("event", "screen") for the call
// sites whose name the source doesn't determine, so a catalog never reads as
// complete when it isn't. ok is false when there are none of that kind.
func (c Catalog) Unresolved(kind string) (Item, bool) {
	it := Item{Kind: kind, Unresolved: true}
	for _, s := range c.Dynamic {
		if s.Kind != kind {
			continue
		}
		it.CallSites++
		if !slices.Contains(it.Platforms, s.Platform) {
			it.Platforms = append(it.Platforms, s.Platform)
		}
		it.At = append(it.At, fmt.Sprintf("%s:%d", s.File, s.Line))
	}
	return it, it.CallSites > 0
}
