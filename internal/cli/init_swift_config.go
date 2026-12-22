package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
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
// from this value.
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
// of each Xcode project, so pasting the key into one file is all that is left.
// It runs only alongside the init call the CLI writes (callWritten): an
// existing call may read the key some other way, and a custom
// init.token_expr says the developer has their own wiring.
func planInitSwiftConfig(app *App, callWritten bool) (swiftConfigPlan, error) {
	var plan swiftConfigPlan
	if !callWritten || app.Config.Init.TokenExpr != "" {
		return plan, nil
	}
	rels, err := project.XcodeprojRels(app.Root)
	if err != nil || len(rels) == 0 {
		return plan, err
	}
	if keyAlreadyWired(app.Root) {
		return plan, nil
	}

	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(app.Root, rel))
		if err != nil {
			continue
		}
		src := string(data)
		target, ok := project.PBXAppTargetID(src)
		if !ok {
			continue
		}
		configs := project.PBXTargetBuildConfigs(src, target)
		if len(configs) == 0 {
			continue
		}
		s, steps := planXcconfigForProject(app.Root, rel, src, target, configs)
		plan.Suggestions = append(plan.Suggestions, s...)
		plan.Steps = append(plan.Steps, steps...)
		if len(s) > 0 && plan.Xcconfig == "" {
			plan.Xcconfig = path.Join(path.Dir(path.Dir(rel)), iosXcconfigName)
		}
		// One project is enough: the init call lives in one app.
		break
	}
	return plan, nil
}

// keyAlreadyWired reports whether the project already defines the key
// somewhere the CLI can read: an xcconfig, an Info.plist or a project file
// that names the setting or the plist key. Writing a second definition would
// leave the developer two places that disagree.
func keyAlreadyWired(root string) bool {
	found := false
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "Pods", "DerivedData", ".build", "build":
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(d.Name()) {
		case ".xcconfig", ".plist", ".pbxproj":
		default:
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if strings.Contains(string(data), iosKeySetting) || strings.Contains(string(data), iosPlistKey) {
			found = true
		}
		return nil
	})
	return found
}

// planXcconfigForProject writes AppStorys.xcconfig beside the .xcodeproj and
// connects it to the app target's build configurations, plus the
// INFOPLIST_KEY_ setting that turns it into the plist key.
func planXcconfigForProject(root, rel, src, target string, configs []string) ([]suggest.Suggestion, []string) {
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

	// The file itself — unless one is already there, which keyAlreadyWired
	// would have caught if it held the setting; a stray empty file is left be.
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(xcconfig))); err == nil {
		return nil, []string{fmt.Sprintf("%s already exists and does not define %s — add `%s = <your key>` to it", xcconfig, iosKeySetting, iosKeySetting)}
	}
	add(xcconfig, 0, iosXcconfigContent, "Create "+iosXcconfigName+", where the API key goes", "xcconfig-file")

	attached := false
	for _, cfg := range configs {
		name, _ := project.PBXObjectAttr(src, cfg, "name")
		if base, ok := project.PBXObjectAttr(src, cfg, "baseConfigurationReference"); ok && base != "" {
			// The target already has an xcconfig: include ours from it, so
			// both apply. #include? does not fail when the file is missing.
			basePath, ok := project.PBXFilePath(src, rel, base)
			if !ok {
				steps = append(steps, fmt.Sprintf("the %s configuration's xcconfig could not be located — add `#include? \"%s\"` to it", name, iosXcconfigName))
				continue
			}
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(basePath)))
			if err != nil {
				steps = append(steps, fmt.Sprintf("%s (the %s configuration's xcconfig) is not in the repository — add `#include? \"%s\"` to it once it exists", basePath, name, relFrom(path.Dir(basePath), xcconfig)))
				continue
			}
			if strings.Contains(string(data), iosXcconfigName) {
				continue
			}
			snippet := fmt.Sprintf("\n#include? \"%s\"\n", relFrom(path.Dir(basePath), xcconfig))
			if len(data) > 0 && data[len(data)-1] != '\n' {
				snippet = "\n" + snippet
			}
			add(basePath, len(data), snippet, fmt.Sprintf("Include %s from %s", iosXcconfigName, basePath), "xcconfig-include-"+basePath)
		} else if at, ok := project.PBXKeyInsertAt(src, cfg); ok {
			add(rel, at, fmt.Sprintf("\n%sbaseConfigurationReference = %s /* %s */;", project.PBXObjectIndent(src, cfg), fileRefID, iosXcconfigName),
				fmt.Sprintf("Base the app target's %s configuration on %s", name, iosXcconfigName), "xcconfig-base-"+cfg)
			attached = true
		}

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
			steps = append(steps, fmt.Sprintf("add the key %s with the value $(%s) to %s — the CLI never edits an Info.plist you have", iosPlistKey, iosKeySetting, p))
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
		if at, ok := project.PBXSectionObjectInsertAt(src, "PBXFileReference"); ok {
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

// relFrom returns target relative to dir, both root-relative and
// slash-separated.
func relFrom(dir, target string) string {
	r, err := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(target))
	if err != nil {
		return target
	}
	return filepath.ToSlash(r)
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
