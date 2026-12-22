package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// SwiftPackage is a Swift package an Xcode project depends on — a remote
// reference, or a product a target links — with the version it resolves to when
// that can be read.
type SwiftPackage struct {
	Name    string // repository name, or the product's name for a local package
	URL     string // repositoryURL, as written in project.pbxproj
	Version string // the resolved pin's version, else the declared minimum
	File    string // root-relative file the answer came from
	Line    int
}

// SwiftPackages returns the Swift packages the Xcode projects one level below
// root depend on: the products their targets link, the remote references in
// their project.pbxproj, and — for a project whose project.pbxproj cannot be
// read or understood — the versions its workspace pinned, because Xcode records
// those separately and a project we cannot make sense of is not a reason to
// report no dependency at all.
//
// A project that adds the SDK through Xcode (File > Add Packages) has no
// Package.swift at the repository root: the reference lives in
// project.pbxproj, and the version Xcode resolved is pinned in the project's
// workspace (project.xcworkspace/xcshareddata/swiftpm/Package.resolved).
// Reading only the SwiftPM files at the root reports "no dependency" on a
// project that is in fact wired up.
//
// Two things count, because they are the two ways a package can arrive: a
// remote reference (Xcode writes one when a developer adds the package), and a
// product a target links (the only trace a package added as a local path
// leaves). A reference does not need its product hop checked as well — that
// would add a second shape to misread and put the missing-dependency report
// back — but a product object does have to be linked by a target: Xcode can
// leave one behind when a package is removed, and a package nothing links is
// not a dependency. A package this scanner cannot place yields an empty version
// rather than a wrong one.
func SwiftPackages(root string) ([]SwiftPackage, error) {
	rels, err := XcodeprojRels(root)
	if err != nil {
		return nil, err
	}
	var pkgs []SwiftPackage
	understood := map[string]bool{}
	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		src := string(data)
		objs := parsePBXObjects(src)
		// An object table we could not find is a project we cannot contradict:
		// its workspace pins are all we have, and reporting no dependency from
		// an unreadable file is the failure this reader exists to avoid.
		understood[rel] = len(objs) > 0
		linked := linkedProducts(objs)
		var refs []SwiftPackage
		names := map[string]bool{}
		for _, obj := range objs {
			if obj.isa != "XCRemoteSwiftPackageReference" {
				continue
			}
			url := obj.attrs["repositoryURL"]
			if url == "" {
				// A local package reference carries relativePath instead.
				continue
			}
			p := SwiftPackage{
				Name:    packageNameFromURL(url),
				URL:     url,
				Version: pbxRequirementMinimum(obj.body),
				File:    filepath.ToSlash(rel),
				Line:    lineOfText(src, url),
			}
			if v, file, line, ok := resolvedPin(root, rel, p.Name); ok {
				p.Version, p.File, p.Line = v, file, line
			}
			names[strings.ToLower(p.Name)] = true
			refs = append(refs, p)
		}
		// The products targets link. A package added as a local path leaves no
		// repository URL and no resolved pin — this is the only evidence it is
		// there, and without it a wired-up project reads as unwired.
		products := map[string]string{}
		for id, obj := range objs {
			if obj.isa != "XCSwiftPackageProductDependency" || !linked[id] {
				continue
			}
			name := obj.attrs["productName"]
			// The repository name and the product name differ only in case
			// ("Appstorys_iOS" from the URL, "AppStorys_iOS" as the product), so
			// they are the same package and must not be reported twice. The same
			// product listed by several targets keeps one spelling, chosen
			// rather than left to map order.
			key := strings.ToLower(name)
			if name == "" || names[key] {
				continue
			}
			if prev, ok := products[key]; !ok || name < prev {
				products[key] = name
			}
		}
		var names2 []string
		for _, name := range products {
			names2 = append(names2, name)
		}
		sort.Strings(names2)
		for _, name := range names2 {
			refs = append(refs, SwiftPackage{
				Name: name,
				File: filepath.ToSlash(rel),
				Line: productLine(src, name),
			})
		}
		// The object table is a map, so its iteration order is random. Order by
		// version, highest first — a project that names the same package twice
		// is bound by its strongest requirement — and then by name, so the same
		// project always gets the same verdict. Xcode's own position in the
		// file is not available here, and it dedupes in practice, so this only
		// settles a pathological case.
		sort.Slice(refs, func(i, j int) bool {
			if c := compareVersions(refs[i].Version, refs[j].Version); c != 0 {
				return c > 0
			}
			return refs[i].Name < refs[j].Name
		})
		pkgs = append(pkgs, refs...)
	}
	for _, rel := range rels {
		if understood[rel] {
			continue
		}
		pkgs = append(pkgs, workspacePins(root, rel)...)
	}
	return pkgs, nil
}

// compareVersions orders dotted versions the way a developer reads them
// ("5.0.9" < "5.0.10"), which a string comparison gets wrong, and it is a total
// order so a sort over it is deterministic. Each dotted component is a number
// (compared numerically) or a tag (compared as a string, and before any number,
// so a prerelease "5.0.3-beta" is older than "5.0.3"); a missing component
// counts as 0.
// Comparing the whole strings instead would cycle: "5.0.10" is above "5.0.9"
// numerically but below "5.0.3-beta" as a string.
func compareVersions(a, b string) int {
	as, bs := versionParts(a), versionParts(b)
	for i := 0; i < len(as) || i < len(bs); i++ {
		ap, bp := versionPart{num: 0, isNum: true}, versionPart{num: 0, isNum: true}
		if i < len(as) {
			ap = as[i]
		}
		if i < len(bs) {
			bp = bs[i]
		}
		switch {
		case ap.isNum && bp.isNum:
			if ap.num != bp.num {
				if ap.num < bp.num {
					return -1
				}
				return 1
			}
		case ap.isNum != bp.isNum:
			// A tag sorts before a number, so a prerelease ("5.0.3-beta") is
			// older than the release it belongs to ("5.0.3").
			if ap.isNum {
				return 1
			}
			return -1
		default:
			if c := strings.Compare(ap.tag, bp.tag); c != 0 {
				return c
			}
		}
	}
	return 0
}

// versionPart is one dotted component of a version: a number, or a tag such as
// a prerelease suffix.
type versionPart struct {
	num   int
	tag   string
	isNum bool
}

func versionParts(v string) []versionPart {
	parts := strings.Split(v, ".")
	out := make([]versionPart, 0, len(parts))
	for _, p := range parts {
		if n, err := strconv.Atoi(p); err == nil {
			out = append(out, versionPart{num: n, isNum: true})
			continue
		}
		out = append(out, versionPart{tag: p})
	}
	return out
}

// workspacePins reads the versions a project's workspace pinned, as packages
// in their own right: the reference is unreadable, the pin is not.
func workspacePins(root, pbxprojRel string) []SwiftPackage {
	rel := filepath.Join(filepath.Dir(pbxprojRel), xcodeResolvedFile)
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return nil
	}
	var pkgs []SwiftPackage
	for _, p := range ReadPackageResolved(data) {
		if p.Identity == "" && p.Location == "" {
			continue
		}
		name := p.Identity
		if name == "" {
			name = packageNameFromURL(p.Location)
		}
		pkgs = append(pkgs, SwiftPackage{
			Name:    name,
			URL:     p.Location,
			Version: p.Version,
			File:    filepath.ToSlash(rel),
			Line:    p.Line,
		})
	}
	return pkgs
}

// linkedProducts returns the ids of the products the project's targets link. A
// product object left behind by a removed package is not a dependency: only what
// a target lists in its packageProductDependencies counts.
func linkedProducts(objs map[string]pbxObject) map[string]bool {
	linked := map[string]bool{}
	for _, obj := range objs {
		if obj.isa != "PBXNativeTarget" {
			continue
		}
		for _, id := range obj.lists["packageProductDependencies"] {
			linked[id] = true
		}
	}
	return linked
}

// productLine finds the line of a product dependency's productName, quoted or
// not, for the "where did we see this" hint.
func productLine(src, name string) int {
	if line := lineOfText(src, `productName = "`+name+`"`); line != 0 {
		return line
	}
	return lineOfText(src, "productName = "+name)
}

// XcodeprojRels returns the root-relative project.pbxproj of every Xcode
// project one level below root. globOneLevelDown looks inside each immediate
// subdirectory, so only the matches that came from a *.xcodeproj directory
// count.
func XcodeprojRels(root string) ([]string, error) {
	matches, err := globOneLevelDown(root, "project.pbxproj")
	if err != nil {
		return nil, err
	}
	var rels []string
	for _, m := range matches {
		dir := m[:len(m)-len("/project.pbxproj")]
		if hasSuffixDotXcodeproj(dir) {
			rels = append(rels, m)
		}
	}
	return rels, nil
}

// xcodeResolvedFile is where Xcode writes the versions it resolved, relative to
// the .xcodeproj directory.
const xcodeResolvedFile = "project.xcworkspace/xcshareddata/swiftpm/Package.resolved"

// ResolvedPin is one entry of a Package.resolved lock file — SwiftPM's, or the
// one Xcode writes into a project's workspace.
type ResolvedPin struct {
	Identity string // SwiftPM's lowercased package identity, e.g. appstorys_ios
	Location string // the repository URL
	Version  string
	Line     int
}

// ReadPackageResolved parses a Package.resolved. A file this scanner cannot
// read yields no pins.
func ReadPackageResolved(data []byte) []ResolvedPin {
	var resolved struct {
		Pins []struct {
			Identity string `json:"identity"`
			Location string `json:"location"`
			State    struct {
				Version string `json:"version"`
			} `json:"state"`
		} `json:"pins"`
	}
	if json.Unmarshal(data, &resolved) != nil {
		return nil
	}
	src := string(data)
	var pins []ResolvedPin
	for _, p := range resolved.Pins {
		pins = append(pins, ResolvedPin{
			Identity: p.Identity,
			Location: p.Location,
			Version:  p.State.Version,
			Line:     lineOfText(src, p.Identity),
		})
	}
	return pins
}

// resolvedPin reads the version a project's workspace pins for the package with
// the given repository name. A pin that matches but carries no version (a
// branch or revision pin) is not an answer.
func resolvedPin(root, pbxprojRel, name string) (version, file string, line int, ok bool) {
	rel := filepath.Join(filepath.Dir(pbxprojRel), xcodeResolvedFile)
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return "", "", 0, false
	}
	for _, p := range ReadPackageResolved(data) {
		if !strings.EqualFold(p.Identity, name) &&
			!strings.Contains(strings.ToLower(p.Location), strings.ToLower(name)) {
			continue
		}
		if p.Version == "" {
			continue
		}
		return p.Version, filepath.ToSlash(rel), p.Line, true
	}
	return "", "", 0, false
}

// pbxRequirementMinimum reads the declared minimum version out of a package
// reference's requirement dictionary, e.g.
//
//	requirement = { kind = upToNextMajorVersion; minimumVersion = 5.0.3; };
//
// Nested dictionaries are not parsed as objects, so the raw body is searched —
// with its comments removed first, so a commented-out line is not read as the
// requirement. A reference pinned to a branch or revision has no minimum and
// yields "".
var (
	pbxRequirementMinimumRe = regexp.MustCompile(`minimumVersion\s*=\s*"?([0-9][^";\s]*)"?\s*;`)
	pbxCommentRe            = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

func pbxRequirementMinimum(body string) string {
	if m := pbxRequirementMinimumRe.FindStringSubmatch(pbxCommentRe.ReplaceAllString(body, " ")); m != nil {
		return m[1]
	}
	return ""
}

// packageNameFromURL derives the name Xcode records for a package from its
// repository URL: https://github.com/appversal/Appstorys_iOS.git → Appstorys_iOS.
func packageNameFromURL(url string) string {
	u := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(url), "/"), ".git")
	if i := strings.LastIndex(u, "/"); i >= 0 {
		u = u[i+1:]
	}
	return u
}

// lineOfText returns the 1-based line of needle's first occurrence, or 0.
func lineOfText(src, needle string) int {
	i := strings.Index(src, needle)
	if i < 0 {
		return 0
	}
	return strings.Count(src[:i], "\n") + 1
}
