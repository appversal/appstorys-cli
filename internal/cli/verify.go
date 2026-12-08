package cli

import (
	"sort"
	"strings"

	"github.com/appversal/appstorys-cli/internal/api"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
)

// codeScreens is the set of literal screen names the code tracks, as the
// SDK will send them.
type codeScreens struct {
	platform project.Platform
	names    []string // sorted, deduplicated
	dynamic  bool     // some screen call uses a non-literal name
	fold     bool     // the SDK matches names case-insensitively (Android)
}

func screensInCode(sitesBy map[project.Platform][]extract.CallSite) codeScreens {
	var cs codeScreens
	seen := map[string]bool{}
	// Deterministic platform order, so a mixed repo reports stably.
	platforms := make([]string, 0, len(sitesBy))
	for p := range sitesBy {
		platforms = append(platforms, string(p))
	}
	sort.Strings(platforms)
	for _, p := range platforms {
		if cs.platform == "" {
			cs.platform = project.Platform(p)
		}
		if project.Platform(p) == project.Android {
			cs.fold = true
		}
		for _, s := range sitesBy[project.Platform(p)] {
			if s.Kind != "screen" {
				continue
			}
			if s.Dynamic || s.Name == "" {
				cs.dynamic = cs.dynamic || s.Dynamic
				continue
			}
			if !seen[s.Name] {
				seen[s.Name] = true
				cs.names = append(cs.names, s.Name)
			}
		}
	}
	sort.Strings(cs.names)
	return cs
}

func (cs codeScreens) key(name string) string {
	if cs.fold {
		return strings.ToLower(name)
	}
	return name
}

// snapshot maps a screen name (keyed per codeScreens.key) to its image.
type snapshot map[string]api.Screen

func (cs codeScreens) snapshot(screens []api.Screen) snapshot {
	s := snapshot{}
	for _, sc := range screens {
		s[cs.key(sc.Name)] = sc
	}
	return s
}

// capturedSince reports whether name was captured after baseline: it's
// new, or its image changed (the backend has no timestamps, and every
// capture stores a new image URL).
func capturedSince(name string, now, baseline snapshot) bool {
	cur, ok := now[name]
	if !ok || cur.Image == "" {
		return false
	}
	before, existed := baseline[name]
	return !existed || before.Image != cur.Image
}

// allCapturedThisRun reports whether every code screen was captured after
// baseline.
func (cs codeScreens) allCapturedThisRun(now, baseline snapshot) bool {
	for _, n := range cs.names {
		if !capturedSince(cs.key(n), now, baseline) {
			return false
		}
	}
	return len(cs.names) > 0
}

// runtimeChecks compares the code's screen names with what the app
// captured. A capture proves the SDK initialized, tracking ran, and the
// name the app sends at runtime.
func runtimeChecks(cs codeScreens, now, baseline snapshot) []StatusCheck {
	var checks []StatusCheck
	inCode := map[string]bool{}
	for _, name := range cs.names {
		k := cs.key(name)
		inCode[k] = true
		c := StatusCheck{ID: "runtime.screen.captured:" + name, Platform: string(cs.platform), Title: "Screen " + name + " was captured from the running app"}
		cur, ok := now[k]
		switch {
		case !ok || cur.Image == "":
			c.Status = CheckUnknown
			c.Reason = "not captured yet"
			c.Manual = "open this screen in the app as the test user and tap Capture screen"
		case capturedSince(k, now, baseline):
			c.Status, c.Reason = CheckPass, "captured during this verify session"
		default:
			c.Status, c.Reason = CheckPass, "captured before this verify session; capture it again to confirm the current build"
		}
		checks = append(checks, c)
	}

	// Names the app just sent that the code doesn't track: a renamed screen,
	// a dynamic name, or a screen the CLI couldn't discover. Campaigns
	// targeting the code's name would silently miss these.
	var unexpected []string
	for k, sc := range now {
		if !inCode[k] && capturedSince(k, now, baseline) {
			unexpected = append(unexpected, sc.Name)
		}
	}
	sort.Strings(unexpected)
	for _, name := range unexpected {
		c := StatusCheck{
			ID: "runtime.screen.unexpected:" + name, Platform: string(cs.platform),
			Title:  "Captured screen " + name + " matches a name in the code",
			Status: CheckFail,
			Reason: "the app sent the screen name " + quote(name) + ", which no screen call in the code uses",
			Manual: "make the screen call's name match what the dashboard should target, or add this screen's tracking call",
		}
		if cs.dynamic {
			c.Status = CheckWarn
			c.Reason += "; it may come from one of the code's non-literal screen names"
		}
		checks = append(checks, c)
	}
	return checks
}

func quote(s string) string { return "\"" + s + "\"" }
