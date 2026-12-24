package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const eventsFixture = "../../testdata/fixtures/flutter/events-app"

type catalogItemJSON struct {
	Name       string
	Kind       string
	CallSites  int
	Properties map[string]string
	Reserved   bool
	Resolved   []string
	Unresolved bool
	At         []string
}

func eventsListJSON(t *testing.T, root string) []catalogItemJSON {
	t.Helper()
	out := runRootCmd(t, root, "events", "list", "--only", "events", "--format", "json")
	var env struct{ Data []catalogItemJSON }
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("events list JSON: %v\n%s", err, out)
	}
	return env.Data
}

// The catalog lists every event name the source determines: literals,
// constants, and names passed through a one-hop analytics helper.
func TestEventsListResolvesConstantsAndHelpers(t *testing.T) {
	items := eventsListJSON(t, eventsFixture)
	byName := map[string]catalogItemJSON{}
	for _, it := range items {
		if !it.Unresolved {
			byName[it.Name] = it
		}
	}
	for _, want := range []string{"add_to_cart", "checkout_started", "clicked", "login", "logout", "shared_cart"} {
		if _, ok := byName[want]; !ok {
			t.Errorf("events list lacks %q; got %+v", want, items)
		}
	}
	if it := byName["checkout_started"]; !strings.Contains(strings.Join(it.Resolved, ","), "ShopEvents.checkout") || it.Properties["total"] == "" {
		t.Errorf("checkout_started = %+v, want it resolved from ShopEvents.checkout with its properties", it)
	}
	if it := byName["login"]; !strings.Contains(strings.Join(it.Resolved, ","), "Analytics.log") || it.Properties["method"] != "string" {
		t.Errorf("login = %+v, want it found through Analytics.log with method:string", it)
	}
	if it := byName["shared_cart"]; it.Properties["via"] != "string" {
		t.Errorf("shared_cart = %+v, want it found through Analytics.named(event:, data:) with via:string", it)
	}
	if it := byName["add_to_cart"]; it.CallSites != 2 || it.Properties["price"] != "number|string" {
		t.Errorf("add_to_cart = %+v, want 2 call sites and price number|string", it)
	}
	if it := byName["clicked"]; !it.Reserved {
		t.Errorf("clicked = %+v, want Reserved", it)
	}
}

// What the source can't determine is listed, with where it is, so the catalog
// never reads as complete when it isn't. A helper whose callers were all read
// is not itself unresolved.
func TestEventsListStatesWhatItCouldNotRead(t *testing.T) {
	items := eventsListJSON(t, eventsFixture)
	var unresolved *catalogItemJSON
	for i := range items {
		if items[i].Unresolved {
			unresolved = &items[i]
		}
	}
	if unresolved == nil || unresolved.Name != "" || unresolved.CallSites != 2 {
		t.Fatalf("unresolved = %+v, want one entry, no name, 2 call sites (the interpolated name and Analytics.log(screen)); items = %+v", unresolved, items)
	}
	at := strings.Join(unresolved.At, " ")
	if !strings.Contains(at, "lib/screens/cart.dart:7") || !strings.Contains(at, "lib/screens/cart.dart:17") || strings.Contains(at, "analytics.dart") {
		t.Errorf("unresolved At = %v, want cart.dart:7 and :17 and not the helpers", unresolved.At)
	}

	table := runRootCmd(t, eventsFixture, "events", "list", "--only", "events")
	if !strings.Contains(table, "(unresolved)") || !strings.Contains(table, "lib/screens/cart.dart:7") {
		t.Errorf("table doesn't show what it couldn't read:\n%s", table)
	}
	if !strings.Contains(table, "clicked (reserved)") {
		t.Errorf("table doesn't mark the reserved name:\n%s", table)
	}
}

// lint follows the same resolution: the helpers' own calls aren't dynamic
// names, and the reserved-name message says what actually happens.
func TestLintAfterNameResolution(t *testing.T) {
	out := runRootCmdAllowFail(t, eventsFixture, "lint")
	if strings.Contains(out, "analytics.dart") {
		t.Errorf("lint reports the helpers' own calls:\n%s", out)
	}
	if strings.Contains(out, "cannot be used as a custom event") || !strings.Contains(out, "clicked") {
		t.Errorf("reserved-event-name message not updated:\n%s", out)
	}
	if !strings.Contains(out, "property \"price\" on event \"add_to_cart\"") {
		t.Errorf("type conflict through the helper not reported:\n%s", out)
	}
}
