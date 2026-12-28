package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/appversal/appstorys-cli/internal/project"
)

// The key wiring init wrote for iOS up to version 1.0.1, which status and init
// still have to speak of in the apps that have it. The init call reads the
// AppStorysAPIToken Info.plist key; AppStorys.xcconfig, the base configuration of
// the app target, defines the APPSTORYS_API_TOKEN build setting; and
// AppStorys-Info.plist, its INFOPLIST_FILE, carries the one to the other. The CLI
// never opens those files, but for whether an Info.plist has the entry.
const (
	iosKeySetting   = "APPSTORYS_API_TOKEN"
	iosPlistKey     = "AppStorysAPIToken"
	iosXcconfigName = "AppStorys.xcconfig"
	iosPlistName    = "AppStorys-Info.plist"
)

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// iosPrimaryProject picks the Xcode project the CLI adds the package to and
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
