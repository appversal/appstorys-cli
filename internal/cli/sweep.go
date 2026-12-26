package cli

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/project"
)

// The kinds of lead, in the order they're listed.
const (
	kindScreenElsewhere    = "screen-elsewhere"
	kindScreenUnregistered = "screen-unregistered"
	kindRegistrationUnread = "registration-unread"
	kindTracker            = "tracker"
	kindEventHelper        = "event-helper"
	kindEventDirect        = "event-direct"
	kindHelperUnread       = "helper-unread"
)

var leadKinds = []string{
	kindScreenElsewhere, kindScreenUnregistered, kindRegistrationUnread,
	kindTracker, kindEventHelper, kindEventDirect, kindHelperUnread,
}

var platformNames = map[project.Platform]string{
	project.Android: "Android", project.Flutter: "Flutter", project.ReactNative: "React Native", project.IOS: "iOS",
}

type LeadEvidence struct {
	File string
	Line int
	Note string `json:",omitempty"`
}

// Lead is a place the integration may have missed, for someone to read.
type Lead struct {
	ID, Kind, Platform, Symbol, File string
	Line                             int
	Reason                           string
	Evidence                         []LeadEvidence
	Check, Fix                       string
	Count                            int
	Dismissed                        string `json:",omitempty"` // the reason; set only with --all
}

// SweepNotLoaded counts the files left out because the app never loads them.
type SweepNotLoaded struct {
	Count   int
	Folders []string
}

type SweepNotChecked struct{ Platform, Reason string }

type SweepReport struct {
	CLIVersion      string
	Open, Dismissed int
	NotLoaded       SweepNotLoaded
	NotChecked      []SweepNotChecked
	Leads           []Lead
	Unmatched       []config.DismissedLead // dismissals that no lead has any more
}

// newLead is a lead at one place; the caller says why, and what to do.
func newLead(kind, symbol, file string, line int) Lead {
	return Lead{
		ID: leadID(kind, file, symbol), Kind: kind, Symbol: symbol, File: file, Line: line,
		Evidence: []LeadEvidence{{File: file, Line: line}}, Count: 1,
	}
}

// leadID leaves the line out, so that edits elsewhere in the file keep the ID.
func leadID(kind, file, symbol string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + file + "\x00" + symbol))
	return hex.EncodeToString(sum[:])[:8]
}

// mergeLeads orders the leads by kind, file and line, and makes those with one
// ID a single lead: a dismissal would hide them all anyway.
func mergeLeads(in []Lead) []Lead {
	in = slices.Clone(in)
	slices.SortStableFunc(in, func(a, b Lead) int {
		return cmp.Or(
			cmp.Compare(slices.Index(leadKinds, a.Kind), slices.Index(leadKinds, b.Kind)),
			cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	out := []Lead{}
	at := map[string]int{}
	for _, l := range in {
		i, ok := at[l.ID]
		if !ok {
			at[l.ID] = len(out)
			out = append(out, l)
			continue
		}
		for _, e := range l.Evidence {
			if !slices.Contains(out[i].Evidence, e) {
				out[i].Evidence = append(out[i].Evidence, e)
			}
		}
	}
	return out
}

// sweepGroupMin is how many leads of one kind it takes to make them one lead.
const sweepGroupMin = 11

// groupLeads makes many leads of one kind a single lead when one question settles
// them: screens that one file mentions, as a route table the CLI couldn't read
// does, or those in one folder. Only a folder with no listed screen in it counts,
// or unrelated leads anywhere under src/ would become one.
func groupLeads(in []Lead, listed []string) []Lead {
	live := map[string]bool{}
	for _, f := range listed {
		for _, folder := range foldersOf(f) {
			live[folder] = true
		}
	}
	in, out := group(in, Lead.mentionedIn)
	in, more := group(in, func(l Lead) string {
		for _, folder := range foldersOf(l.File) {
			if !live[folder] {
				return folder
			}
		}
		return ""
	})
	return mergeLeads(slices.Concat(in, out, more))
}

// group makes one lead of those of one kind that place puts together, if they
// are enough. The rest are returned as they were; "" is no place.
func group(in []Lead, place func(Lead) string) (rest, groups []Lead) {
	together := map[string][]Lead{}
	id := func(l Lead) string { return l.Kind + "\x00" + place(l) }
	for _, l := range in {
		together[id(l)] = append(together[id(l)], l)
	}
	for _, l := range in {
		leads := together[id(l)]
		at := place(l)
		switch {
		case at == "" || len(leads) < sweepGroupMin:
			rest = append(rest, l)
		case l.ID == leads[0].ID:
			for _, deeper := range foldersOf(l.File) {
				if strings.HasPrefix(deeper, at) && !slices.ContainsFunc(leads, func(l Lead) bool { return !strings.HasPrefix(l.File, deeper) }) {
					at = deeper
				}
			}
			groups = append(groups, groupOf(at, leads))
		}
	}
	return rest, groups
}

// mentionedIn is the other file that a screen nothing shows as an element is
// used in, or "".
func (l Lead) mentionedIn() string {
	if l.Kind != kindScreenUnregistered || len(l.Evidence) == 0 || l.Evidence[0].File == l.File {
		return ""
	}
	return l.Evidence[0].File
}

// foldersOf are the folders f is in, the outermost first: a/ and a/b/ for a/b/c.tsx.
func foldersOf(f string) []string {
	var out []string
	for i, c := range f {
		if c == '/' {
			out = append(out, f[:i+1])
		}
	}
	return out
}

// groupOf is one lead for all of leads, which are of one kind and share place, a
// folder or a file that mentions them. It names each of them, since the place
// alone may hide a real one.
func groupOf(place string, leads []Lead) Lead {
	leads = mergeLeads(leads)
	kind := leads[0].Kind
	g := newLead(kind, "", place, 0)
	g.Symbol, g.Platform, g.Count, g.Evidence = place, leads[0].Platform, len(leads), nil
	screens := kind == kindScreenElsewhere || kind == kindScreenUnregistered
	for _, l := range leads {
		note := l.Symbol
		if !screens { // their fixes differ
			note += ": " + l.Fix
		}
		g.Evidence = append(g.Evidence, LeadEvidence{File: l.File, Line: l.Line, Note: note})
	}
	switch {
	case !strings.HasSuffix(place, "/"):
		g.Reason = fmt.Sprintf("stands for %d %s leads, all mentioned in %s, which the CLI may not have read as a list of screens", len(leads), kind, place)
		g.Check = "Does this file register them as screens?"
		g.Fix = "if so, describe how under screens.route_tables or screens.route_helpers in .appstorys-cli.yaml, and run sweep again after adding it: if this question is still there, remove the entry and list the names under screens.extra instead"
		if !slices.ContainsFunc(leads, func(l Lead) bool { return !importsPage.MatchString(l.Evidence[0].Note) }) {
			g.Fix = "if so, list the names under screens.extra in .appstorys-cli.yaml, since the CLI can't follow a table of functions"
		}
	case screens:
		g.Reason = fmt.Sprintf("stands for %d %s leads in %s", len(leads), kind, place)
		g.Check = "Does the app still use this folder, and does anything in it fill the screen where a campaign could target it?"
		g.Fix = "add the real ones under screens.extra in .appstorys-cli.yaml, or describe what shows them under screens.route_helpers or screens.route_tables"
	default:
		g.Reason = fmt.Sprintf("stands for %d %s leads in %s", len(leads), kind, place)
		g.Check = "Does the app still use this folder, and does it hold anything AppStorys should know about?"
		g.Fix = "for each real one, do what its evidence says"
	}
	g.Fix += g.orDismiss()
	return g
}

// importsPage matches a function that only imports a page: () => import('./Page').
var importsPage = regexp.MustCompile(`=>\s*import\(`)

// orDismiss ends a group's Fix.
func (l Lead) orDismiss() string {
	what := "the whole folder"
	if !strings.HasSuffix(l.File, "/") {
		what = "every screen this file mentions"
	}
	return "; if the rest aren't real, run `appstorys-cli sweep dismiss " + l.ID + " --reason \"...\"`, which leaves out " + what + " until it has more"
}

// isGroup reports whether l stands for other leads: only those have no line.
func (l Lead) isGroup() bool { return l.Line == 0 }

// canGrow reports whether l's Count is of things there can be more of later,
// each a question of its own. Its dismissal then covers only as many.
func (l Lead) canGrow() bool { return l.isGroup() || l.Kind == kindEventDirect }

// reopened reports whether l has more than when it was dismissed as d, and says
// so in its Reason. One dismissed without a count covers any number.
func (l *Lead) reopened(d config.DismissedLead) bool {
	more := l.Count - d.Count
	if !l.canGrow() || d.Count <= 0 || more <= 0 {
		return false
	}
	l.Reason += fmt.Sprintf("; %d more than when it was dismissed (%s)", more, strings.Join(strings.Fields(d.Reason), " "))
	return true
}

// uniqueDismissals makes the entries for one ID, as both sides of a merge
// conflict leave them, the one that hides the most: without a count, or with the
// largest. The last reason counts.
func uniqueDismissals(in []config.DismissedLead) []config.DismissedLead {
	var out []config.DismissedLead
	for _, d := range in {
		i := slices.IndexFunc(out, dismissalOf(d.ID))
		if i < 0 {
			out = append(out, d)
			continue
		}
		if was := out[i].Count; was == 0 || d.Count > 0 && d.Count < was {
			d.Count = was
		}
		out[i] = d
	}
	return out
}

// settle groups the leads and marks those that someone decided to leave, on
// their own or as a group. A dismissed group, or lead of direct calls, stays
// dismissed when it shrinks, and is open again when it has more than it had. A dismissal no lead has is
// unmatched only if the sweep looked.
func (r *SweepReport) settle(leads []Lead, listed []string, dismissed []config.DismissedLead, swept bool) {
	dismissed = uniqueDismissals(dismissed)
	saved := map[string]config.DismissedLead{}
	for _, d := range dismissed {
		// Never empty, which would read as open: the entry may be hand-written.
		d.Reason = cmp.Or(d.Reason, "no reason given")
		saved[d.ID] = d
	}
	matched := map[string]bool{}
	var alone, rest, open []Lead
	for _, l := range mergeLeads(leads) {
		d, ok := saved[l.ID]
		if !ok {
			rest = append(rest, l)
			continue
		}
		matched[l.ID] = true
		alone = append(alone, l)
		if l.reopened(d) {
			open = append(open, l)
		} else {
			l.Dismissed = d.Reason
			r.Leads = append(r.Leads, l)
		}
	}
	// regroup takes out the leads of the groups that were dismissed.
	regroup := func(in []Lead, places func(Lead) []string) (rest []Lead) {
		under := map[string][]Lead{} // by the group's ID
		at := map[string]string{}
		for _, l := range in {
			id := ""
			for _, place := range places(l) { // the deepest folder dismissed
				if this := leadID(l.Kind, place, ""); saved[this].ID != "" {
					id, at[this] = this, place
				}
			}
			if id == "" {
				rest = append(rest, l)
			} else {
				under[id] = append(under[id], l)
			}
		}
		for id, leads := range under {
			matched[id] = true
			g, d := groupOf(at[id], leads), saved[id]
			if g.reopened(d) {
				open = append(open, g)
			} else {
				g.Dismissed = d.Reason
				r.Leads = append(r.Leads, g)
			}
		}
		return rest
	}
	// As in groupLeads, a file's leads are a question of their own, which a
	// dismissed folder doesn't answer.
	rest = regroup(rest, func(l Lead) []string { return []string{l.mentionedIn()} })
	rest, files := group(rest, Lead.mentionedIn)
	rest = regroup(rest, func(l Lead) []string { return foldersOf(l.File) })
	open = slices.Concat(open, files, groupLeads(rest, listed))
	pointToUnread(open)

	r.Open, r.Dismissed = len(open), len(r.Leads)
	r.Leads = mergeLeads(append(r.Leads, open...))
	// A lead someone decided on its own still counts for the group it would be in.
	for _, l := range alone {
		file := leadID(l.Kind, l.mentionedIn(), "")
		matched[file] = true
		if slices.ContainsFunc(r.Leads, func(g Lead) bool { return g.ID == file }) {
			continue // not the folder's
		}
		for _, folder := range foldersOf(l.File) {
			matched[leadID(l.Kind, folder, "")] = true
		}
	}
	for _, d := range dismissed {
		if swept && !matched[d.ID] {
			r.Unmatched = append(r.Unmatched, d)
		}
	}
}

// pointToUnread sends whoever reads a file's group to the lead about a
// registration in that file, whose Fix is exact and may settle them all.
func pointToUnread(leads []Lead) {
	for i, g := range leads {
		at := slices.IndexFunc(leads, func(l Lead) bool { return l.Kind == kindRegistrationUnread && l.File == g.File })
		if g.isGroup() && at >= 0 {
			leads[i].Fix = "settle " + leads[at].ID + " first, which is about how this file registers them, and run sweep again: if this question is still there, list the names under screens.extra in .appstorys-cli.yaml" + g.orDismiss()
		}
	}
}

// buildSweep lists the leads of every platform the sweep covers, and names the
// others so that they don't pass for clean.
func buildSweep(app *App) (SweepReport, error) {
	report := SweepReport{CLIVersion: Version, NotLoaded: SweepNotLoaded{Folders: []string{}}, NotChecked: []SweepNotChecked{}, Unmatched: []config.DismissedLead{}}
	supported, err := detectSupported(app, nil)
	if err != nil {
		return report, err
	}
	var leads []Lead
	var listed []string
	swept := false
	for _, info := range supported {
		if info.Platform != project.ReactNative {
			report.NotChecked = append(report.NotChecked, SweepNotChecked{
				Platform: string(info.Platform), Reason: "sweep doesn't cover " + platformNames[info.Platform] + " yet",
			})
			continue
		}
		swept = true
		found, screens, notLoaded, err := sweepReactNative(app, info)
		if err != nil {
			return report, err
		}
		leads = append(leads, found...)
		listed = append(listed, screens...)
		report.NotLoaded.Count += notLoaded.Count
		report.NotLoaded.Folders = append(report.NotLoaded.Folders, notLoaded.Folders...)
	}
	report.settle(leads, listed, app.Config.Sweep.Dismissed, swept)
	return report, nil
}
