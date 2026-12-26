package project

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// IOSOtherPlatforms returns a test for the source files that only apps for
// another platform compile. A project's watch or TV app is an application target
// too, but the SDK is for iOS only: a call written there doesn't compile.
func IOSOtherPlatforms(root string) func(rel string) bool {
	rels, err := XcodeprojRels(root)
	if err != nil {
		return func(string) bool { return false }
	}
	others, ios := TargetMembership{AppFiles: map[string]bool{}, AppDirs: map[string]bool{}}, TargetMembership{AppFiles: map[string]bool{}, AppDirs: map[string]bool{}}
	for _, rel := range rels {
		targets, _, err := readXcodeTargets(root, rel)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		for _, t := range targets {
			if !isApplication(t.ProductType) {
				continue
			}
			in := ios
			if forOtherPlatform(string(data), t) {
				in = others
			}
			for _, f := range t.Sources {
				in.AppFiles[f] = true
			}
			for _, d := range t.SourceDirs {
				in.AppDirs[d] = true
			}
		}
	}
	if len(rels) == 0 {
		for _, t := range xcodeGenTargets(readXcodeGen(root)) {
			if !t.app() || len(t.platforms) == 0 {
				continue
			}
			in := ios
			if !t.onIOS() {
				in = others
			}
			for _, s := range t.sources {
				in.AppFiles[s.path], in.AppDirs[s.path] = true, true
			}
		}
	}
	has := func(m TargetMembership, rel string) bool { return m.AppFiles[rel] || underAny(m.AppDirs, rel) }
	if len(ios.AppFiles) == 0 && len(ios.AppDirs) == 0 {
		return func(string) bool { return false }
	}
	return func(rel string) bool { return has(others, rel) && !has(ios, rel) }
}

func forOtherPlatform(src string, t xcodeTarget) bool {
	if strings.Contains(t.ProductType, ".watch") {
		return true
	}
	for _, config := range PBXTargetBuildConfigs(src, t.ID) {
		if sdk, ok := PBXBuildSetting(src, config, "SDKROOT"); ok && otherSDK.MatchString(sdk) {
			return true
		}
	}
	return false
}

var otherSDK = regexp.MustCompile(`^(?:watch|appletv|macosx|xr)`)
