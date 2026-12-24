package project

import (
	"io/fs"
	"path/filepath"
	"strings"
)

// findAppsDepth covers apps/mobile and packages/apps/mobile.
const findAppsDepth = 3

// FindApps looks for projects in root's subdirectories, for a command run at the
// top of a monorepo. Each result's Root is relative to root. A React Native
// library only develops against react-native, so those are left out when a
// package that ships it is there too.
func FindApps(root string, restrictTo []Platform) []ProjectInfo {
	var apps, libraries []ProjectInfo
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if !d.IsDir() || relErr != nil || rel == "." {
			return nil
		}
		switch d.Name() {
		case "node_modules", "Pods", "build", "vendor":
			return filepath.SkipDir
		case "android", "ios": // the native half of a React Native or Flutter package
			parent := filepath.Dir(path)
			if fileExists(parent, "package.json") || fileExists(parent, "pubspec.yaml") {
				return filepath.SkipDir
			}
		}
		if strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		infos, err := Detect(path, restrictTo)
		if err == nil && len(infos) > 0 {
			for _, info := range infos {
				info.Root = filepath.ToSlash(rel)
				if info.Platform == ReactNative && !shipsReactNative(path) {
					libraries = append(libraries, info)
				} else {
					apps = append(apps, info)
				}
			}
			return filepath.SkipDir
		}
		if strings.Count(filepath.ToSlash(rel), "/")+1 >= findAppsDepth {
			return filepath.SkipDir
		}
		return nil
	})
	if len(apps) == 0 {
		return libraries
	}
	return apps
}

func shipsReactNative(dir string) bool {
	doc, err := readPackageJSON(dir)
	return err == nil && doc.Dependencies["react-native"] != ""
}
