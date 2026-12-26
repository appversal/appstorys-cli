package cli

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/appversal/appstorys-cli/internal/project"
)

// plistEntry says whether an Info.plist has the entry that carries the API key.
type plistEntry int

const (
	plistUnread  plistEntry = iota // the file can't be found or read
	plistMissing                   // it has no such entry
	plistHas
)

// preprocessedRe is a line for the preprocessor, which a build can run on an
// Info.plist.
var preprocessedRe = regexp.MustCompile(`(?m)^[ \t]*#`)

// infoPlistEntry looks for the AppStorysAPIToken entry in the Info.plist that
// setting, an INFOPLIST_FILE of the project at rel, names. The entry's name is
// all it takes from the file: values may hold secrets, so none is looked at,
// kept or returned.
func infoPlistEntry(root, rel, setting string) plistEntry {
	for _, dir := range []string{"$(SRCROOT)/", "${SRCROOT}/", "$(PROJECT_DIR)/", "${PROJECT_DIR}/"} {
		setting = strings.TrimPrefix(setting, dir)
	}
	file := path.Join(path.Dir(path.Dir(rel)), setting)
	if strings.Contains(setting, "$") || path.IsAbs(setting) || !filepath.IsLocal(filepath.FromSlash(file)) {
		return plistUnread
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		return plistUnread
	}

	found, dicts := false, 0
	var open []string // the elements around the current one
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil { // a binary plist, or not a whole one
			return plistUnread
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			open = append(open, tok.Name.Local)
			if strings.Join(open, "/") == "plist/dict" {
				dicts++
			}
		case xml.EndElement:
			open = open[:len(open)-1]
		case xml.CharData:
			if strings.Join(open, "/") == "plist/dict/key" && strings.TrimSpace(string(tok)) == iosPlistKey {
				found = true
			}
		}
	}
	switch {
	case found:
		return plistHas
	case preprocessedRe.Match(data): // an #include may bring it
		return plistUnread
	case dicts == 1:
		return plistMissing
	default:
		return plistUnread
	}
}

// iosInitTarget is the application target that compiles file, which has the init
// call, and the project it is in. It is false unless there is exactly one.
func iosInitTarget(root, file string) (rel, target string, ok bool) {
	rels, err := project.XcodeprojRels(root)
	if err != nil || project.IsGenerated(root) {
		return "", "", false
	}
	n := 0
	for _, r := range rels {
		for _, t := range project.PBXAppTargetsCompiling(root, r, file) {
			rel, target = r, t
			n++
		}
	}
	return rel, target, n == 1
}

// iosEntryMissing are the steps that give the target that compiles file the
// Info.plist entry its init call reads, when it certainly has none. What a build
// may add to an Info.plist leaves that open: then there are none.
func iosEntryMissing(root, file string) []string {
	rel, target, ok := iosInitTarget(root, file)
	if !ok {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	src := string(data)
	for _, sign := range []string{iosPlistKey, "INFOPLIST_PREPROCESS", "INFOPLIST_FILE["} {
		if strings.Contains(src, sign) {
			return nil
		}
	}
	if scriptsMayAddEntry(src, target) {
		return nil
	}
	return ownPlistSteps(root, rel, src, target, func(e plistEntry) bool { return e == plistMissing })
}

// ownPlistSteps say to add the entry to each Info.plist of the developer's that
// target uses and wants holds for, naming the configurations when not all use it.
func ownPlistSteps(root, rel, src, target string, wants func(plistEntry) bool) []string {
	configs := project.PBXTargetBuildConfigs(src, target)
	var files []string
	users := map[string][]string{}
	for _, cfg := range configs {
		p, ok := project.PBXBuildSetting(src, cfg, "INFOPLIST_FILE")
		if !ok || p == "" || path.Base(p) == iosPlistName || !wants(infoPlistEntry(root, rel, p)) {
			continue
		}
		if users[p] == nil {
			files = append(files, p)
		}
		name, _ := project.PBXObjectAttr(src, cfg, "name")
		users[p] = append(users[p], name)
	}
	var steps []string
	for _, p := range files {
		if n := len(users[p]); n < len(configs) {
			p += ", the " + strings.Join(users[p], " and ") + " configuration's"
		}
		steps = append(steps, ownPlistStep(p))
	}
	return steps
}
