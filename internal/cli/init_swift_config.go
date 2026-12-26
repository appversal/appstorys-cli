package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// The key wiring init writes for iOS. The generated init call reads the
// AppStorysAPIToken Info.plist key. AppStorys.xcconfig defines the
// APPSTORYS_API_TOKEN build setting — empty, for the developer to paste the key
// into — and AppStorys-Info.plist holds only `AppStorysAPIToken =
// $(APPSTORYS_API_TOKEN)`; the app target uses it as its INFOPLIST_FILE, which
// Xcode merges with the Info.plist it generates. (An INFOPLIST_KEY_ build
// setting would be simpler, but Xcode honours those for its own keys only and
// silently drops a custom one.) The CLI never chooses, reads or stores the key,
// and never edits an Info.plist the developer has: a target with its own gets a
// one-line step instead.
const (
	iosKeySetting   = "APPSTORYS_API_TOKEN"
	iosPlistKey     = "AppStorysAPIToken"
	iosXcconfigName = "AppStorys.xcconfig"
	iosPlistName    = "AppStorys-Info.plist"
)

// iosPlistContent is the partial Info.plist init creates beside the .xcodeproj.
const iosPlistContent = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>AppStorysAPIToken</key>
	<string>$(APPSTORYS_API_TOKEN)</string>
</dict>
</plist>
`

// iosXcconfigContent is the file init creates beside the .xcodeproj.
const iosXcconfigContent = `// AppStorys SDK configuration, written by appstorys-cli init.
//
// Paste your AppStorys API key after the = sign. The app's init call reads it
// from the AppStorysAPIToken Info.plist key, which AppStorys-Info.plist fills
// from this value. An app with an Info.plist of its own needs that key added
// there, with the value $(APPSTORYS_API_TOKEN).
// If this repository is public, keep the key out of it: leave this line empty
// here and set APPSTORYS_API_TOKEN in a file you do not commit, or in CI.
APPSTORYS_API_TOKEN =
`

// swiftConfigPlan is what init does about the API key for an iOS project.
type swiftConfigPlan struct {
	Suggestions []suggest.Suggestion
	// Steps are what is left for the developer, beyond pasting the key.
	Steps []string
	// Xcconfig is the root-relative path of the file the key goes in, when the
	// CLI wires one.
	Xcconfig string
}

// planInitSwiftConfig wires the API key's build settings into the app target
// of one Xcode project, so pasting the key into one file is all that is left.
// It runs only alongside the init call the CLI writes (callWritten): an
// existing call may read the key some other way, and a custom
// init.token_expr says the developer has their own wiring.
//
// It reads nothing that may hold the key: only project.pbxproj (on the read
// allowlist), whether files exist, and whether an Info.plist has the key's entry
// (infoPlistEntry). It never opens an xcconfig, and never edits one, or an
// Info.plist, the developer has.
func planInitSwiftConfig(app *App, callWritten bool) (swiftConfigPlan, error) {
	var plan swiftConfigPlan
	if !callWritten || app.Config.Init.TokenExpr != "" || project.IsGenerated(app.Root) {
		return plan, nil
	}
	rels, err := project.XcodeprojRels(app.Root)
	if err != nil || len(rels) == 0 {
		return plan, err
	}
	if keyAlreadyWired(app.Root, rels) {
		return plan, nil
	}

	wired, others, ok := iosPrimaryProject(app.Root)
	if !ok {
		return plan, nil
	}
	data, err := os.ReadFile(filepath.Join(app.Root, wired))
	if err != nil {
		return plan, nil
	}
	src := string(data)
	target, _ := project.PBXAppTargetID(src)
	s, steps := planXcconfigForProject(app.Root, wired, src, project.PBXTargetBuildConfigs(src, target))
	plan.Suggestions = append(plan.Suggestions, s...)
	plan.Steps = append(plan.Steps, steps...)
	if len(s) > 0 {
		plan.Xcconfig = path.Join(path.Dir(path.Dir(wired)), iosXcconfigName)
	}
	if len(others) > 0 {
		// One AppStorys.xcconfig per run — two projects in one folder would
		// both create it — and the rest are named, not left silent.
		plan.Steps = append(plan.Steps, fmt.Sprintf(
			"the key wiring covers %s only — the app targets of %s need %s too if they build the app",
			path.Dir(wired), strings.Join(others, ", "), iosKeySetting))
	}
	return plan, nil
}

// keyAlreadyWired reports whether init has wired the key before, or the
// developer has wired it in the project file. It looks only at what the CLI
// may read: whether AppStorys.xcconfig or AppStorys-Info.plist exists beside
// a .xcodeproj, and project.pbxproj itself. It never opens an xcconfig or an
// Info.plist — they may hold the key, which the CLI never reads.
func keyAlreadyWired(root string, rels []string) bool {
	for _, rel := range rels {
		projectDir := path.Dir(path.Dir(rel))
		for _, name := range []string{iosXcconfigName, iosPlistName} {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(path.Join(projectDir, name)))); err == nil {
				return true
			}
		}
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		src := string(data)
		if strings.Contains(src, iosKeySetting) || strings.Contains(src, iosPlistKey) || strings.Contains(src, iosXcconfigName) {
			return true
		}
	}
	return false
}

// planXcconfigForProject writes AppStorys.xcconfig beside the .xcodeproj and
// makes it the base configuration of the app target's build configurations,
// plus AppStorys-Info.plist, which carries the value into the Info.plist Xcode
// generates.
//
// A configuration that already has a base xcconfig — the developer's, or one
// CocoaPods generates and rewrites on every `pod install` — keeps it: Xcode
// allows one per configuration, and adding an #include to it would mean
// opening and editing a file that may hold secrets, or one that is regenerated
// behind the developer's back. It gets a one-line step instead.
func planXcconfigForProject(root, rel, src string, configs []string) ([]suggest.Suggestion, []string) {
	projectDir := path.Dir(path.Dir(rel))
	xcconfig := path.Join(projectDir, iosXcconfigName)
	fileRefID := pbxPackageID(rel, "xcconfig-fileref")

	var out []suggest.Suggestion
	var steps []string
	add := func(file string, at int, snippet, reason, anchor string) {
		out = append(out, suggest.Suggestion{
			ID:         suggest.StableID("init-config", file, anchor),
			Kind:       "init",
			File:       file,
			InsertAt:   at,
			Snippet:    snippet,
			Anchor:     anchor,
			Reason:     reason,
			Confidence: 0.9,
			Requires:   []string{"paste the AppStorys API key into " + xcconfig},
		})
	}

	// A file reference has to be insertable before any configuration may
	// point at one: a base reference to an id the file never defines is a
	// dangling pointer Xcode drops without a word.
	refAt, refOK := project.PBXSectionObjectInsertAt(src, "PBXFileReference")

	attached := false
	for _, cfg := range configs {
		name, _ := project.PBXObjectAttr(src, cfg, "name")
		if base, ok := project.PBXObjectAttr(src, cfg, "baseConfigurationReference"); ok && base != "" {
			where := "its xcconfig"
			if p, ok := project.PBXFilePath(src, rel, base); ok {
				where = p
			}
			steps = append(steps, ownXcconfigStep(name, where))
			continue
		}
		if !refOK {
			steps = append(steps, fmt.Sprintf("the project file has nowhere the CLI can add %s — set it as the app target's %s base configuration in Xcode", iosXcconfigName, name))
			continue
		}
		if at, ok := project.PBXKeyInsertAt(src, cfg); ok {
			if !attached {
				// The file is created only when a configuration will use it: a
				// key pasted into an xcconfig nothing reads never reaches the
				// app, and the app would still build.
				add(xcconfig, 0, iosXcconfigContent, "Create "+iosXcconfigName+", where the API key goes", "xcconfig-file")
			}
			add(rel, at, fmt.Sprintf("\n%sbaseConfigurationReference = %s /* %s */;", project.PBXObjectIndent(src, cfg), fileRefID, iosXcconfigName),
				fmt.Sprintf("Base the app target's %s configuration on %s", name, iosXcconfigName), "xcconfig-base-"+cfg)
			attached = true
		}
	}

	if !attached {
		// No configuration takes AppStorys.xcconfig, so nothing is created; the
		// steps say where the key has to go. Nothing is written either, so the
		// next run says the same again instead of reading the key as wired.
		return nil, steps
	}

	// The plist key. A target with an Info.plist of its own keeps it as it is
	// and gets a step; one that only generates its Info.plist gets
	// AppStorys-Info.plist as INFOPLIST_FILE, merged into the generated one.
	var ownPlists []string
	generated := true
	for _, cfg := range configs {
		if p, ok := project.PBXBuildSetting(src, cfg, "INFOPLIST_FILE"); ok && p != "" {
			if !containsString(ownPlists, p) {
				ownPlists = append(ownPlists, p)
			}
		}
		if gen, _ := project.PBXBuildSetting(src, cfg, "GENERATE_INFOPLIST_FILE"); gen != "YES" {
			generated = false
		}
	}
	plistWired := false
	switch {
	case len(ownPlists) > 0:
		for _, p := range ownPlists {
			if infoPlistEntry(root, rel, p) != plistHas {
				steps = append(steps, ownPlistStep(p))
			}
		}
	case !generated:
		steps = append(steps, fmt.Sprintf("the app target neither generates an Info.plist nor names one — give it one holding %s = $(%s)", iosPlistKey, iosKeySetting))
	default:
		plistPath := path.Join(projectDir, iosPlistName)
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(plistPath))); err == nil {
			steps = append(steps, fmt.Sprintf("%s already exists — set it as the app target's INFOPLIST_FILE and make sure it holds %s = $(%s)", plistPath, iosPlistKey, iosKeySetting))
			break
		}
		add(plistPath, 0, iosPlistContent, "Create "+iosPlistName+", which carries the key into the generated Info.plist", "plist-file")
		for _, cfg := range configs {
			name, _ := project.PBXObjectAttr(src, cfg, "name")
			if at, ok := project.PBXDictInsertAt(src, cfg, "buildSettings"); ok {
				add(rel, at, fmt.Sprintf("\n%s\tINFOPLIST_FILE = %s;", project.PBXObjectIndent(src, cfg), iosPlistName),
					fmt.Sprintf("Merge %s into the app's generated Info.plist in the %s configuration", iosPlistName, name), "infoplist-file-"+cfg)
			}
		}
		plistWired = true
	}

	listFile := func(id, name, fileType, anchor string) {
		ref := fmt.Sprintf("\t\t%s /* %s */ = {isa = PBXFileReference; lastKnownFileType = %s; path = %s; sourceTree = SOURCE_ROOT; };\n", id, name, fileType, name)
		if refOK {
			at := refAt
			if project.PBXHasSection(src, "PBXFileReference") {
				add(rel, at, ref, "Add "+name+" to the project", anchor)
			} else {
				add(rel, at, "/* Begin PBXFileReference section */\n"+ref+"/* End PBXFileReference section */\n\n", "Add "+name+" to the project", anchor)
			}
		}
		if group, ok := project.PBXMainGroupID(src); ok {
			if at, text, ok := project.PBXAppendToList(src, group, "children", fmt.Sprintf("%s /* %s */", id, name)); ok {
				add(rel, at, text, "List "+name+" in the project navigator", anchor+"-group")
			}
		}
	}
	// The files are listed in the navigator so the developer can find them;
	// neither joins a build phase (a plist copied as a resource would clash
	// with the app's own Info.plist).
	if attached {
		listFile(fileRefID, iosXcconfigName, "text.xcconfig", "xcconfig-fileref")
	}
	if plistWired {
		listFile(pbxPackageID(rel, "plist-fileref"), iosPlistName, "text.plist.xml", "plist-fileref")
	}
	return out, steps
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// iosPrimaryProject picks the Xcode project the CLI wires the key into and
// --build compiles: the first, in sorted order, whose application target has
// build configurations. The other projects with an application target are
// returned too, so a step can name them. Sorting makes the dry run, the
// --apply that follows and the build agree on one project.
func iosPrimaryProject(root string) (primary string, others []string, ok bool) {
	rels, err := project.XcodeprojRels(root)
	if err != nil {
		return "", nil, false
	}
	sort.Strings(rels)
	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		src := string(data)
		target, ok := project.PBXAppTargetID(src)
		if !ok || len(project.PBXTargetBuildConfigs(src, target)) == 0 {
			continue
		}
		if primary == "" {
			primary = rel
		} else {
			others = append(others, rel)
		}
	}
	return primary, others, primary != ""
}

// ownXcconfigStep is the step for a configuration based on an xcconfig that
// isn't the CLI's.
func ownXcconfigStep(configuration, where string) string {
	if strings.HasPrefix(where, "Pods/") || strings.Contains(where, "/Pods/") {
		return fmt.Sprintf("the app target's %s configuration uses %s, which CocoaPods regenerates on every `pod install` — create your own xcconfig that `#include`s it and defines `%s = <your key>`, and make that the base configuration", configuration, where, iosKeySetting)
	}
	return fmt.Sprintf("the app target's %s configuration already uses %s — define `%s = <your key>` there (the CLI does not open or edit an xcconfig you have)", configuration, where, iosKeySetting)
}

func ownPlistStep(plist string) string {
	return fmt.Sprintf("add the key %s with the value $(%s) to %s — the CLI never edits an Info.plist you have", iosPlistKey, iosKeySetting, plist)
}
