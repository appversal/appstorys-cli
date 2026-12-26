package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// swiftScreen is one screen of an iOS app, as doctor, status and integrate all
// see it: a view controller, or a SwiftUI view that the app shows as a screen
// (swift.Presented) or that makes itself one (swift.ClassInfo.ScreenBy).
type swiftScreen struct {
	Class swift.ClassInfo
	UIKit bool
	By    string // why it's a screen
	// Package is true for a view of a framework or local package: it can't see
	// the SDK, so it is tracked where the app target shows it.
	Package bool
	Shown   []swift.Presented // where app code shows it
	// Tracked is the call that tracks it, nil without one. Missing are the
	// places that show it without a call when others have one.
	Tracked *extract.CallSite
	Missing []swift.Presented
	// Name is the name to track it as, From where the name is from when that
	// isn't its type, and Similar the names it is easy to mix up with.
	Name, From string
	Similar    []string
}

type swiftFile struct {
	tree *sitter.Tree
	src  []byte
	rel  string
}

// swiftAppCode is the parsed Swift code of an app.
type swiftAppCode struct {
	Classes  []swift.ClassInfo // the app targets' types
	Packages []swift.ClassInfo // the types of its frameworks and local packages
	// Shown and PackageShown are the views each presents.
	Shown, PackageShown []swift.Presented
}

// uikitWrappers are SwiftUI wrappers of UIKit and AppKit views: a share sheet, a
// camera, a web page. They aren't the app's screens.
var uikitWrappers = map[string]bool{
	"UIViewControllerRepresentable": true, "UIViewRepresentable": true,
	"NSViewControllerRepresentable": true, "NSViewRepresentable": true,
}

func readSwiftApp(app *App) (swiftAppCode, error) {
	var code swiftAppCode
	files, err := sourceFiles(app, project.IOS)
	if err != nil {
		return code, err
	}
	files = slices.DeleteFunc(files, project.IOSOtherPlatforms(app.Root))
	packages, err := project.IOSModuleFiles(app.Root)
	if err != nil {
		return code, fmt.Errorf("listing files: %w", err)
	}

	pool, err := parse.NewPool(swift.Language(), 0)
	if err != nil {
		return code, fmt.Errorf("starting parser pool: %w", err)
	}
	defer pool.Close()

	each := func(files []string, visit func(p swiftFile)) error {
		for _, rel := range files {
			if filepath.Ext(rel) != ".swift" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(app.Root, rel))
			if err != nil {
				return fmt.Errorf("reading %s: %w", rel, err)
			}
			tree, err := pool.Parse(context.Background(), data)
			if err != nil {
				return fmt.Errorf("parsing %s: %w", rel, err)
			}
			visit(swiftFile{tree, data, rel})
			tree.Close()
		}
		return nil
	}
	// The wrappers have to be known before what is shown through them.
	wrappers := map[string]bool{}
	collect := func(into *[]swift.ClassInfo) func(swiftFile) {
		return func(f swiftFile) {
			for _, c := range swift.Classes(f.tree, f.src, f.rel) {
				if c.Wrapper && slices.Contains(c.Supertypes, "View") {
					wrappers[c.Name] = true
				}
				*into = append(*into, c)
			}
		}
	}
	shown := func(into *[]swift.Presented) func(swiftFile) {
		return func(f swiftFile) {
			*into = append(*into, swift.Presentations(f.tree, f.src, f.rel, wrappers)...)
		}
	}
	for _, step := range []struct {
		files []string
		visit func(swiftFile)
	}{
		{files, collect(&code.Classes)}, {packages, collect(&code.Packages)},
		{files, shown(&code.Shown)}, {packages, shown(&code.PackageShown)},
	} {
		if err := each(step.files, step.visit); err != nil {
			return code, err
		}
	}
	return code, nil
}

// findView returns the index in classes of the view that shown names, -1 when there
// is none or it can't be told which.
func findView(classes []swift.ClassInfo, shown swift.Presented) int {
	var found []int
	for i, c := range classes {
		if c.Name == shown.Type && slices.Contains(c.Supertypes, "View") {
			found = append(found, i)
		}
	}
	outer := shown.Outer[strings.LastIndex(shown.Outer, ".")+1:]
	for _, same := range []func(c swift.ClassInfo) bool{
		func(c swift.ClassInfo) bool { return outer != "" && c.Outer == outer },
		func(c swift.ClassInfo) bool { return outer == "" && c.Outer == shown.In },
		func(c swift.ClassInfo) bool { return c.File == shown.File },
	} {
		if len(found) < 2 {
			break
		}
		if m := slices.DeleteFunc(slices.Clone(found), func(i int) bool { return !same(classes[i]) }); len(m) > 0 {
			found = m
		}
	}
	if len(found) != 1 {
		return -1
	}
	return found[0]
}

// swiftScreens returns the app's screens, and the local packages' views that only
// the packages' own code shows as screens.
func swiftScreens(app *App, sites []extract.CallSite) (screens []swiftScreen, hidden []string, err error) {
	code, err := readSwiftApp(app)
	if err != nil {
		return nil, nil, err
	}

	shownApp := map[int][]swift.Presented{}
	shownPackage := map[int][]swift.Presented{}
	presents := map[string]bool{} // file and type of code that shows the app's own views
	for _, p := range code.Shown {
		if i := findView(code.Classes, p); i >= 0 {
			shownApp[i] = append(shownApp[i], p)
		} else if i := findView(code.Packages, p); i >= 0 {
			shownPackage[i] = append(shownPackage[i], p)
		} else {
			continue
		}
		presents[p.File+"\x00"+p.In] = true
	}
	previews := map[string]bool{}
	for _, c := range code.Classes {
		if slices.Contains(c.Supertypes, "PreviewProvider") {
			previews[c.Name] = true
		}
	}
	for i, c := range code.Classes {
		s := swiftScreen{Class: c, UIKit: isViewController(c, code.Classes), Shown: shownApp[i]}
		wraps := slices.ContainsFunc(c.Supertypes, func(t string) bool { return uikitWrappers[t] })
		switch {
		case previews[c.Outer]:
			continue
		case s.UIKit:
			s.By = "it is a UIViewController subclass"
		case c.Wrapper, wraps:
			// Its content is the screen.
			continue
		case c.ScreenBy != "" && !(c.ScreenByPresented && presents[c.File+"\x00"+c.Name]):
			s.By = c.ScreenBy
		case len(s.Shown) > 0:
			s.By = shownBy(s.Shown[0])
		default:
			continue
		}
		screens = append(screens, s)
	}

	importsSDK := map[string]bool{}
	usesSDK := func(file string) bool {
		if uses, ok := importsSDK[file]; ok {
			return uses
		}
		data, _ := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(file)))
		importsSDK[file] = swiftSDKImport.Match(data)
		return importsSDK[file]
	}
	packageShown := map[int]bool{}
	for _, p := range code.PackageShown {
		if i := findView(code.Packages, p); i >= 0 {
			packageShown[i] = true
		}
	}
	for i, c := range code.Packages {
		wraps := slices.ContainsFunc(c.Supertypes, func(t string) bool { return uikitWrappers[t] })
		if wraps || c.Wrapper || usesSDK(c.File) {
			continue
		}
		if shown := shownPackage[i]; len(shown) > 0 {
			screens = append(screens, swiftScreen{Class: c, Package: true, Shown: shown, By: shownBy(shown[0])})
		} else if packageShown[i] {
			hidden = append(hidden, c.Name)
		}
	}
	slices.Sort(hidden)

	if err := attributeTracking(app.Root, screens, sites); err != nil {
		return nil, nil, err
	}
	nameSwiftScreens(screens, sites)
	return screens, slices.Compact(hidden), nil
}

func shownBy(p swift.Presented) string {
	at := fmt.Sprintf(" (%s:%d)", p.File, p.Line)
	switch p.By {
	case "NavigationLink":
		return "it's a NavigationLink's destination" + at
	case "TabView":
		return "it's a TabView's tab" + at
	}
	return "it's shown by ." + p.By + at
}

// attributeTracking finds the call that tracks each screen. A call on, or in, an
// expression that shows a screen is that screen's; any other is that of the type
// it is written in, and of the view its modifier chain starts from. One that is
// no screen's (a helper's, a free function's) counts for the screens of its file
// that have none.
func attributeTracking(root string, screens []swiftScreen, sites []extract.CallSite) error {
	tracked := make([]map[int]bool, len(screens)) // the places that show it with a call
	itself := make([]bool, len(screens))
	spare := map[string]*extract.CallSite{}
	for i := range sites {
		site := &sites[i]
		if site.Kind != "screen" || strings.HasSuffix(site.Via, ".untrackAppStorysScreen") {
			continue
		}
		at := swift.Pos{Line: site.Line, Col: site.Col}
		var in *swift.Presented // the innermost expression that holds the call
		for _, s := range screens {
			for j, p := range s.Shown {
				if p.File == site.File && !at.Before(p.From) && at.Before(p.To) && (in == nil || in.From.Before(p.From)) {
					in = &s.Shown[j]
				}
			}
		}
		claimed := false
		for k := range screens {
			s := &screens[k]
			for j, p := range s.Shown {
				on := in != nil && p.File == in.File && p.From == in.From
				around := in == nil && p.File == site.File && slices.Contains(p.Within, at)
				if !on && !around {
					continue
				}
				claimed = true
				if tracked[k] == nil {
					tracked[k] = map[int]bool{}
				}
				tracked[k][j] = true
				if s.Tracked == nil {
					s.Tracked = site
				}
			}
		}
		if claimed {
			continue
		}
		typeName := enclosingType(site.Enclosing)
		if site.EnclosingIsType {
			typeName = site.Enclosing
		}
		base, err := viewAt(root, site)
		if err != nil {
			return err
		}
		for k := range screens {
			s := &screens[k]
			if s.Class.Name == typeName && (s.Class.File == site.File || s.UIKit) || base != "" && s.Class.Name == base {
				claimed = true
				if !itself[k] {
					s.Tracked, itself[k] = site, true
				}
			}
		}
		if !claimed && spare[site.File] == nil {
			spare[site.File] = site
		}
	}
	for k := range screens {
		s := &screens[k]
		switch {
		case s.Tracked == nil && !s.Package:
			s.Tracked = spare[s.Class.File]
		case itself[k] || tracked[k] == nil || s.Tracked.Dynamic:
		default:
			for j, p := range s.Shown {
				if !tracked[k][j] {
					s.Missing = append(s.Missing, p)
				}
			}
		}
	}
	return nil
}

// viewAt is the view that a modifier's chain starts from, "" for another call.
func viewAt(root string, site *extract.CallSite) (string, error) {
	if !strings.HasPrefix(site.Via, "*.") {
		return "", nil
	}
	tree, data, closeFn, err := parseSwiftFile(root, site.File)
	if err != nil {
		return "", err
	}
	defer closeFn()
	return swift.ViewAt(tree, data, swift.Pos{Line: site.Line, Col: site.Col}), nil
}

// nameSwiftScreens proposes a name for each screen: the one it is tracked as
// somewhere, its literal navigation title, its tab's literal label, or its type's
// name. A title that two screens would share is dropped for both.
func nameSwiftScreens(screens []swiftScreen, sites []extract.CallSite) {
	taken := map[string]bool{} // names in use, which no other screen should get
	for _, s := range sites {
		if s.Kind == "screen" && s.Name != "" {
			taken[s.Name] = true
		}
	}
	typeNamed := func(s *swiftScreen) {
		s.From = ""
		if s.UIKit {
			s.Name = uikitScreenName(s.Class.Name)
		} else {
			s.Name = swiftUIScreenName(s.Class.Name)
		}
	}
	var fresh []*swiftScreen
	for i := range screens {
		s := &screens[i]
		if s.Tracked != nil {
			s.Name = s.Tracked.Name
			continue
		}
		fresh = append(fresh, s)
		typeNamed(s)
		if s.UIKit {
			continue
		}
		titles, labels := []string{s.Class.Title}, []string(nil)
		for _, p := range s.Shown {
			titles, labels = append(titles, p.Title), append(labels, p.Label)
		}
		if t := onlyTitle(titles); t != "" {
			s.Name, s.From = t, "its navigation title"
		} else if t := onlyTitle(labels); t != "" {
			s.Name, s.From = t, "its tab's label"
		}
	}
	clash := func() map[string]int {
		n := map[string]int{}
		for _, s := range fresh {
			n[plainName(s.Name)]++
		}
		for name := range taken {
			n[plainName(name)]++
		}
		return n
	}
	for used := clash(); ; used = clash() {
		changed := false
		for _, s := range fresh {
			if s.From != "" && used[plainName(s.Name)] > 1 {
				typeNamed(s)
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	// Types' names can still be the same: Login.Main and Signup.Main, or
	// TimelineTab and TimelineView without their suffix.
	for _, longer := range []func(c swift.ClassInfo, name string) string{
		func(c swift.ClassInfo, name string) string {
			return strings.TrimSpace(deriveScreenName(c.Outer) + " " + name)
		},
		func(c swift.ClassInfo, _ string) string { return deriveScreenName(c.Name) },
	} {
		used := clash()
		for _, s := range fresh {
			if !s.UIKit && used[plainName(s.Name)] > 1 {
				s.Name = longer(s.Class, s.Name)
			}
		}
	}
	for _, s := range fresh {
		seen := map[string]bool{}
		add := func(name string) {
			if similarNames(s.Name, name) && !seen[name] {
				seen[name] = true
				s.Similar = append(s.Similar, name)
			}
		}
		for _, o := range fresh {
			if o != s {
				add(o.Name)
			}
		}
		for name := range taken {
			add(name)
		}
		slices.Sort(s.Similar)
	}
}

// onlyTitle is the one name among titles, "" when there is none, several, or it
// reads as a localisation key or a format rather than as words.
func onlyTitle(titles []string) string {
	title := ""
	for _, t := range titles {
		if t = strings.TrimSpace(t); t == "" || t == title {
			continue
		}
		if title != "" {
			return ""
		}
		title = t
	}
	if title == "" || strings.ContainsAny(title, "\\%\n\"") {
		return ""
	}
	if !strings.Contains(title, " ") && (strings.ContainsAny(title, "._") || title[0] >= 'a' && title[0] <= 'z') {
		return ""
	}
	return title
}

// plainName is a name without case, spaces and punctuation.
func plainName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

// similarNames reports whether two screen names are easy to mix up: the same but
// for case, spaces and punctuation, one the plural of the other, or longer ones a
// letter apart.
func similarNames(a, b string) bool {
	x, y := []rune(plainName(a)), []rune(plainName(b))
	if len(x) > len(y) {
		x, y = y, x
	}
	switch short, long := string(x), string(y); {
	case short == "":
		return false
	case short == long, short+"s" == long, short+"es" == long:
		return true
	case len(x) < 5 || len(y)-len(x) > 1:
		return false
	}
	i := 0
	for i < len(x) && x[i] == y[i] {
		i++
	}
	if len(x) == len(y) {
		return !unicode.IsDigit(x[i]) && !unicode.IsDigit(y[i]) && slices.Equal(x[i+1:], y[i+1:])
	}
	return !unicode.IsDigit(y[i]) && slices.Equal(x[i:], y[i+1:])
}

// swiftTrackingSuggestions are the edits that track a screen, none when it is
// tracked or there is no safe place. They share an ID.
func swiftTrackingSuggestions(root string, s swiftScreen) ([]suggest.Suggestion, error) {
	places := s.Missing
	if s.Tracked == nil {
		switch {
		case s.UIKit:
			one, err := swiftScreenTrackingSuggestion(root, s)
			if one == nil || err != nil {
				return nil, err
			}
			return []suggest.Suggestion{*one}, nil
		case !s.Package && s.Class.BodyEnd >= 0:
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(s.Class.File)))
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", s.Class.File, err)
			}
			return []suggest.Suggestion{s.modifier(data, s.Class.File, s.Class.BodyEnd, "swiftui-body-", 0.55)}, nil
		}
		places = s.Shown
	}
	var out []suggest.Suggestion
	for _, p := range places {
		if p.End < 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p.File)))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", p.File, err)
		}
		out = append(out, s.modifier(data, p.File, p.End, "swiftui-shown-", 0.5))
	}
	return out, nil
}

// modifier is the edit that puts .trackAppStorysScreen at an offset of file.
func (s swiftScreen) modifier(data []byte, file string, at int, anchor string, confidence float64) suggest.Suggestion {
	typeName := s.Class.Name
	if s.Class.Outer != "" {
		typeName = s.Class.Outer + "." + typeName
	}
	reason := fmt.Sprintf("Track SwiftUI view %s as screen %q", s.Class.Name, s.Name)
	if s.From != "" {
		reason += ", " + s.From
	}
	// On its own line, unless more of the line follows: { Help() }.
	snippet := fmt.Sprintf("\n%s.trackAppStorysScreen(%q)", swift.ModifierIndent(data, at), s.Name)
	rest, _, _ := strings.Cut(string(data[at:]), "\n")
	if strings.TrimSpace(rest) != "" && !strings.HasPrefix(strings.TrimSpace(rest), "//") {
		snippet = strings.TrimSpace(snippet)
	}
	return suggest.Suggestion{
		ID:         suggest.StableID("screen", s.Class.File, anchor+typeName),
		Kind:       "screen",
		File:       file,
		InsertAt:   at,
		Snippet:    snippet,
		Anchor:     s.Class.Name,
		Reason:     reason,
		Confidence: confidence,
		Requires:   []string{"confirm screen name"},
	}
}
