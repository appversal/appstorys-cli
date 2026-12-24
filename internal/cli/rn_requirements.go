package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// rnRequirements are the SDK's own peer dependencies on the platform.
var rnRequirements = []struct {
	pkg, title   string
	major, minor int
}{
	{"react-native", "React Native", 0, 70},
	{"react", "React", 18, 0},
}

// reactNativeRequirements checks that the app's React Native and React are ones
// the SDK supports. A version it can't read is a warning, never a pass.
func reactNativeRequirements(root string) StatusCheck {
	c := StatusCheck{ID: "sdk.requirements", Title: "React Native and React are recent enough for the SDK", Status: CheckPass}
	var old, unread []string
	for _, r := range rnRequirements {
		version, declared := packageVersion(root, r.pkg)
		major, minor, ok := majorMinor(version)
		switch {
		case !declared:
			// Only react can be missing here, when the workspace's root has it.
		case !ok:
			unread = append(unread, r.title)
		case major < r.major || major == r.major && minor < r.minor:
			old = append(old, r.title+" "+version)
		}
	}
	switch {
	case len(old) > 0:
		c.Status = CheckFail
		c.Reason = "the SDK needs React Native 0.70 or newer and React 18 or newer, but the app uses " + strings.Join(old, " and ")
		c.Manual = "upgrade before integrating: the SDK isn't built for this version"
	case len(unread) > 0:
		c.Status = CheckWarn
		c.Reason = fmt.Sprintf("the app's %s version couldn't be read (a range, a git dependency, or packages that aren't installed)", strings.Join(unread, " and "))
		c.Manual = "confirm the app is on React Native 0.70 or newer and React 18 or newer"
	}
	return c
}

// packageVersion is the version of pkg the app uses: the installed one, else
// what package.json pins it to. version is "" when that can't be told.
func packageVersion(root, pkg string) (version string, declared bool) {
	p := rnPackageJSON(root)
	spec := p.Dependencies[pkg]
	if spec == "" {
		spec = p.DevDependencies[pkg]
	}
	if spec == "" {
		return "", false
	}
	if v := installedPackageVersion(root, pkg); v != "" {
		return v, true
	}
	if name, ok := strings.CutPrefix(spec, "catalog:"); ok {
		spec = catalogVersion(root, name, pkg)
	}
	return pinnedVersion(spec), true
}

var rnPinned = regexp.MustCompile(`^[\^~=v]*(\d+(?:\.\w+)*(?:-[\w.-]+)?)$`)

// pinnedVersion is the version a package.json entry holds the app to: `0.76.0`,
// `^0.76.0`, or one behind `npm:fork@` or `patch:react-native@npm%3A`. "" for an
// open range, which says nothing about what's installed, and for a git or path
// dependency.
func pinnedVersion(spec string) string {
	if rest, ok := strings.CutPrefix(spec, "patch:"); ok {
		rest, _, _ = strings.Cut(rest, "#")
		if un, err := url.PathUnescape(rest); err == nil {
			rest = un
		}
		spec = strings.TrimPrefix(rest[strings.LastIndex(rest, "@")+1:], "npm:")
	} else if rest, ok := strings.CutPrefix(spec, "npm:"); ok {
		spec = rest[strings.LastIndex(rest, "@")+1:]
	}
	if m := rnPinned.FindStringSubmatch(strings.TrimSpace(spec)); m != nil {
		return m[1]
	}
	return ""
}

func majorMinor(version string) (major, minor int, ok bool) {
	parts := strings.SplitN(version, ".", 3)
	major, err := strconv.Atoi(strings.SplitN(parts[0], "-", 2)[0])
	if err != nil {
		return 0, 0, false
	}
	if len(parts) > 1 {
		if minor, err = strconv.Atoi(strings.SplitN(parts[1], "-", 2)[0]); err != nil {
			return major, 0, major > 0 // `18.x`
		}
	}
	return major, minor, len(parts) > 1 || major > 0
}

// upwards calls visit with root and each directory above it, to the top of the
// repository, until visit returns true.
func upwards(root string, visit func(dir string) bool) {
	dir, err := filepath.Abs(root)
	if err != nil {
		return
	}
	for !visit(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil || filepath.Dir(dir) == dir {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func installedPackageVersion(root, pkg string) (version string) {
	upwards(root, func(dir string) bool {
		data, err := os.ReadFile(filepath.Join(dir, "node_modules", filepath.FromSlash(pkg), "package.json"))
		if err != nil {
			return false
		}
		var p struct{ Version string }
		_ = json.Unmarshal(data, &p)
		version = p.Version
		return true
	})
	return version
}

// catalogVersion looks pkg up in the workspace's shared versions: pnpm's and
// Yarn's catalogs, or Bun's in package.json. name is "" for the default one.
func catalogVersion(root, name, pkg string) (version string) {
	type catalogs struct {
		Catalog  map[string]string
		Catalogs map[string]map[string]string
	}
	pick := func(c catalogs) bool {
		if name == "" || name == "default" {
			version = c.Catalog[pkg]
		}
		if version == "" {
			version = c.Catalogs[name][pkg]
		}
		return version != ""
	}
	upwards(root, func(dir string) bool {
		for _, f := range []string{"pnpm-workspace.yaml", ".yarnrc.yml"} {
			var c catalogs
			if data, err := os.ReadFile(filepath.Join(dir, f)); err == nil && yaml.Unmarshal(data, &c) == nil && pick(c) {
				return true
			}
		}
		var p struct {
			catalogs
			Workspaces json.RawMessage
		}
		data, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil || json.Unmarshal(data, &p) != nil {
			return false
		}
		var ws catalogs
		_ = json.Unmarshal(p.Workspaces, &ws) // an array when there's no catalog in it
		return pick(p.catalogs) || pick(ws)
	})
	return version
}
