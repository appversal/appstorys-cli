package project

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// errNoPBXObjects means the project file was read but no object table could be
// extracted from it — a shape this scanner does not follow.
var errNoPBXObjects = errors.New("no objects found in project.pbxproj")

// appProductTypePrefix is the product type prefix of an iOS application
// target. App clips (`…application.onDemandInstallCapableApplication`) and
// watch apps (`…application.watchapp2`) are applications too: they hold code
// the app ships, so their files are app code, not another target's.
const appProductTypePrefix = "com.apple.product-type.application"

// isApplication reports whether a product type is an application.
func isApplication(productType string) bool {
	return strings.HasPrefix(productType, appProductTypePrefix)
}

// TargetMembership says which Swift files an Xcode project's targets compile.
//
// The CLI lists a project's source files by walking --root, which is blind to
// Xcode targets: a file that belongs to an app extension (or a framework, or a
// unit-test bundle) looks exactly like one of the app's. It is not the app's —
// an extension cannot import the SDK, so a tracking or overlay call suggested
// there does not compile — which is why screen discovery and the integrate
// suggestions have to skip those files.
type TargetMembership struct {
	// Resolved is true when a project was read and at least one application
	// target was found. When it is false the caller must not filter
	// anything: a project the CLI cannot understand keeps today's behaviour
	// rather than silently hiding screens.
	Resolved bool
	// AppFiles are the source files compiled by an application target.
	AppFiles map[string]bool
	// OtherFiles are the source files compiled only by other targets
	// (extensions, frameworks, test bundles).
	OtherFiles map[string]bool
	// AppDirs and OtherDirs are the same thing for Xcode 16 projects, which
	// synchronise a folder into a target instead of listing its files: every
	// file under one of these directories belongs to that target.
	AppDirs   map[string]bool
	OtherDirs map[string]bool
}

// ReadTargetMembership reads the given Xcode projects (root-relative paths to
// *.xcodeproj/project.pbxproj) and reports which Swift files belong to an
// application target. A file compiled by an app target counts as app code even
// when another target compiles it too; a file no target lists is left alone
// (the caller keeps it), because an unresolvable file must not be dropped.
func ReadTargetMembership(root string, pbxprojRels []string) TargetMembership {
	m := TargetMembership{
		AppFiles:   map[string]bool{},
		OtherFiles: map[string]bool{},
		AppDirs:    map[string]bool{},
		OtherDirs:  map[string]bool{},
	}

	for _, rel := range pbxprojRels {
		targets, claimed, err := readXcodeTargets(root, rel)
		if err != nil {
			// A project we cannot read is not a reason to hide files.
			continue
		}

		// Nothing is filtered unless the project actually builds an app.
		hasApp := false
		for _, t := range targets {
			if isApplication(t.ProductType) {
				hasApp = true
				break
			}
		}
		if !hasApp {
			continue
		}

		for _, p := range claimed {
			// A synchronised-folder exception names a file without saying
			// whether it is added to or removed from a target, so keeping it
			// means an exception we misread can only over-check, never hide a
			// screen.
			m.AppFiles[p] = true
		}
		for _, t := range targets {
			app := isApplication(t.ProductType)
			if t.ProductType == "" {
				continue
			}
			for _, src := range t.Sources {
				if app {
					m.AppFiles[src] = true
				} else {
					m.OtherFiles[src] = true
				}
			}
			for _, dir := range t.SourceDirs {
				if app {
					m.AppDirs[dir] = true
				} else {
					m.OtherDirs[dir] = true
				}
			}
		}
	}
	for f := range m.AppFiles {
		delete(m.OtherFiles, f)
	}
	m.Resolved = len(m.AppFiles) > 0 || len(m.AppDirs) > 0
	return m
}

// Keeps reports whether a root-relative Swift file should be treated as app
// code. An unresolved project, or a file no target claims, keeps the file: the
// filter only ever drops what a project says belongs elsewhere. An app target
// wins over another target that also claims the file or the directory holding
// it.
func (m TargetMembership) Keeps(rel string) bool {
	if !m.Resolved {
		return true
	}
	if m.AppFiles[rel] || underAny(m.AppDirs, rel) {
		return true
	}
	if m.OtherFiles[rel] || underAny(m.OtherDirs, rel) {
		return false
	}
	return true
}

// underAny reports whether rel is inside one of the directories.
func underAny(dirs map[string]bool, rel string) bool {
	for dir := range dirs {
		if dir != "" && strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return false
}

// xcodeTarget is one PBXNativeTarget with the sources it compiles: the files
// listed in its sources build phases, and the directories an Xcode 16 project
// synchronises into it (where every file inside belongs to the target).
type xcodeTarget struct {
	Name        string
	ProductType string
	Sources     []string // root-relative, slash-separated
	SourceDirs  []string // root-relative directories, slash-separated
}

// readXcodeTargets reads one project.pbxproj and returns its native targets,
// plus the file paths a synchronised-folder exception set names.
func readXcodeTargets(root, rel string) ([]xcodeTarget, []string, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, nil, err
	}
	objs := parsePBXObjects(string(data))
	if len(objs) == 0 {
		return nil, nil, errNoPBXObjects
	}

	// Paths inside the project are relative to the directory holding the
	// .xcodeproj, which is not always --root.
	projectDir := path.Dir(path.Dir(rel))

	groupDir, parentOf := resolveGroupDirs(objs)

	// fileRef id -> path on disk, relative to the project directory.
	filePaths := map[string]string{}
	for id, o := range objs {
		if o.isa != "PBXFileReference" {
			continue
		}
		name := o.attrs["path"]
		if name == "" {
			name = o.attrs["name"]
		}
		if name == "" {
			continue
		}
		switch o.attrs["sourceTree"] {
		case "", "<group>":
			filePaths[id] = joinRel(groupDir[parentOf[id]], name)
		case "SOURCE_ROOT", "SOURCE_ROOT/":
			filePaths[id] = joinRel("", name)
		default:
			// BUILT_PRODUCTS_DIR, SDKROOT, <absolute>: not source files
			// we can place on disk.
		}
	}

	var targets []xcodeTarget
	for _, o := range objs {
		if o.isa != "PBXNativeTarget" {
			continue
		}
		t := xcodeTarget{
			Name:        o.attrs["name"],
			ProductType: o.attrs["productType"],
		}
		for _, phaseID := range o.lists["buildPhases"] {
			phase, ok := objs[phaseID]
			if !ok || phase.isa != "PBXSourcesBuildPhase" {
				continue
			}
			for _, buildFileID := range phase.lists["files"] {
				ref := objs[buildFileID].attrs["fileRef"]
				p, ok := filePaths[ref]
				if !ok {
					continue
				}
				t.Sources = append(t.Sources, joinRel(projectDir, p))
			}
		}
		// Xcode 16 projects synchronise folders into a target instead of
		// listing their files; everything inside belongs to that target.
		for _, syncID := range o.lists["fileSystemSynchronizedGroups"] {
			if d := groupDir[syncID]; d != "" {
				t.SourceDirs = append(t.SourceDirs, joinRel(projectDir, d))
			}
		}
		targets = append(targets, t)
	}

	// A PBXFileSystemSynchronizedBuildFileExceptionSet names individual files
	// inside a synchronised folder. Its membershipExceptions list does not say
	// whether those files are added to or removed from the target, so the
	// caller keeps whatever it names.
	exceptionDir := map[string]string{}
	for id, o := range objs {
		if o.isa != "PBXFileSystemSynchronizedRootGroup" {
			continue
		}
		for _, exceptionID := range o.lists["exceptions"] {
			exceptionDir[exceptionID] = groupDir[id]
		}
	}
	var claimed []string
	for id, o := range objs {
		if o.isa != "PBXFileSystemSynchronizedBuildFileExceptionSet" {
			continue
		}
		dir := exceptionDir[id]
		for _, name := range o.lists["membershipExceptions"] {
			claimed = append(claimed, joinRel(joinRel(projectDir, dir), name))
		}
	}
	return targets, claimed, nil
}

// resolveGroupDirs walks the project's group tree and returns each object's
// directory (groups and files alike, keyed by id) plus a child -> parent map.
// A group contributes its path only when it is on disk: Xcode groups with a
// name but no path are virtual, and contribute nothing.
func resolveGroupDirs(objs map[string]pbxObject) (dir map[string]string, parentOf map[string]string) {
	dir = map[string]string{}
	parentOf = map[string]string{}

	mainGroup := ""
	for _, o := range objs {
		if o.isa == "PBXProject" {
			mainGroup = o.attrs["mainGroup"]
			break
		}
	}
	if mainGroup == "" {
		return dir, parentOf
	}

	queue := []string{mainGroup}
	seen := map[string]bool{mainGroup: true}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		o, ok := objs[id]
		if !ok {
			continue
		}
		base := dir[id]
		if isPBXDirectory(o.isa) {
			switch o.attrs["sourceTree"] {
			case "", "<group>":
				base = joinRel(base, o.attrs["path"])
			case "SOURCE_ROOT", "SOURCE_ROOT/":
				base = joinRel("", o.attrs["path"])
			}
			// The group's own directory is what its children resolve
			// against, so record it before descending.
			dir[id] = base
		}
		for _, child := range o.lists["children"] {
			if seen[child] {
				continue
			}
			seen[child] = true
			dir[child] = base
			parentOf[child] = id
			if c, ok := objs[child]; ok && isPBXDirectory(c.isa) {
				queue = append(queue, child)
			}
		}
	}
	return dir, parentOf
}

// isPBXDirectory reports whether an object is a directory in the project
// navigator that maps to a folder on disk: a normal group, a variant group, or
// an Xcode 16 folder synchronised into a target.
func isPBXDirectory(isa string) bool {
	switch isa {
	case "PBXGroup", "PBXVariantGroup", "PBXFileSystemSynchronizedRootGroup":
		return true
	}
	return false
}

// joinRel joins path elements, ignoring empty ones, and normalises the
// result to a slash-separated relative path.
func joinRel(base, elem string) string {
	parts := make([]string, 0, 2)
	for _, p := range []string{base, elem} {
		if p == "" || p == "." {
			continue
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return ""
	}
	return path.Clean(path.Join(parts...))
}

// pbxObject is one entry of the project's objects dictionary, reduced to the
// fields this package needs.
type pbxObject struct {
	isa   string
	attrs map[string]string   // single values
	lists map[string][]string // ( ... ) lists, as their leading ids
	body  string              // the raw object body, for nested dictionaries
}

// parsePBXObjects extracts the objects dictionary of an Xcode project file.
//
// project.pbxproj is an OpenStep property list. Only the object table is
// read, and only the shapes it uses: `id = { key = value; key = (a, b); };`.
// Nested dictionaries (attributes, buildSettings) are skipped. A file this
// scanner cannot follow yields no objects, which the caller treats as "cannot
// resolve" rather than as an empty project.
func parsePBXObjects(src string) map[string]pbxObject {
	objects := map[string]pbxObject{}

	start := strings.Index(src, "objects = {")
	if start < 0 {
		return objects
	}
	i := start + len("objects = {")

	for i < len(src) {
		i = skipPBXSpace(src, i)
		if i >= len(src) || src[i] == '}' {
			break
		}

		idStart := i
		for i < len(src) && src[i] != '=' && src[i] != ';' && src[i] != '}' {
			i++
		}
		id := strings.TrimSpace(stripPBXComment(src[idStart:i]))
		i = skipPBXSpace(src, i)
		if i >= len(src) || src[i] != '=' {
			// Out of step with the file: skip to the next statement.
			i = skipToPBX(src, i, ';')
			continue
		}
		i = skipPBXSpace(src, i+1)
		if i >= len(src) || src[i] != '{' {
			i = skipToPBX(src, i, ';')
			continue
		}

		body, next := readPBXBraces(src, i)
		if id != "" {
			obj := parsePBXBody(body)
			obj.body = body
			objects[id] = obj
		}
		i = skipPBXSpace(src, next)
		if i < len(src) && src[i] == ';' {
			i++
		}
	}
	return objects
}

// parsePBXBody reads the `key = value;` pairs of one object body.
func parsePBXBody(body string) pbxObject {
	o := pbxObject{attrs: map[string]string{}, lists: map[string][]string{}}

	i := 0
	for i < len(body) {
		i = skipPBXSpace(body, i)
		if i >= len(body) {
			break
		}

		key := ""
		if body[i] == '"' {
			key, i = readPBXQuoted(body, i)
		} else {
			start := i
			for i < len(body) && body[i] != '=' && body[i] != ';' && body[i] != '(' && body[i] != '}' {
				i++
			}
			key = strings.TrimSpace(stripPBXComment(body[start:i]))
		}
		i = skipPBXSpace(body, i)
		if i >= len(body) || body[i] != '=' {
			i = skipToPBX(body, i, ';')
			continue
		}
		i = skipPBXSpace(body, i+1)
		if i >= len(body) {
			break
		}

		switch body[i] {
		case '"':
			var val string
			val, i = readPBXQuoted(body, i)
			o.attrs[key] = val
		case '(':
			var inner string
			inner, i = readPBXParens(body, i)
			o.lists[key] = pbxListIDs(inner)
		case '{':
			// A nested dictionary we don't need (attributes, buildSettings).
			_, i = readPBXBraces(body, i)
		default:
			start := i
			for i < len(body) && body[i] != ';' && body[i] != '}' {
				i++
			}
			o.attrs[key] = strings.TrimSpace(stripPBXComment(body[start:i]))
		}

		i = skipPBXSpace(body, i)
		if i < len(body) && body[i] == ';' {
			i++
		}
	}

	o.isa = o.attrs["isa"]
	return o
}

// pbxListIDs returns the identifier or path of each element of a ( ... ) list,
// dropping the `/* comment */` Xcode appends to every entry. Elements may be
// quoted, which is how a path with spaces is written.
func pbxListIDs(inner string) []string {
	var ids []string
	for _, elem := range strings.Split(inner, ",") {
		elem = strings.TrimSpace(stripPBXComment(elem))
		if elem == "" {
			continue
		}
		if elem[0] == '"' {
			quoted, _ := readPBXQuoted(elem, 0)
			if quoted != "" {
				ids = append(ids, quoted)
			}
			continue
		}
		if i := strings.IndexAny(elem, " 	\n"); i >= 0 {
			elem = elem[:i]
		}
		if elem != "" {
			ids = append(ids, elem)
		}
	}
	return ids
}

// readPBXBraces returns the body of the {...} block starting at i and the
// index just past its closing brace.
func readPBXBraces(src string, i int) (string, int) {
	depth := 0
	start := i
	for i < len(src) {
		switch src[i] {
		case '"':
			_, i = readPBXQuoted(src, i)
			continue
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[start+1 : i], i + 1
			}
		}
		i++
	}
	return src[start:], len(src)
}

// readPBXParens returns the body of the (...) list starting at i and the index
// just past its closing paren.
func readPBXParens(src string, i int) (string, int) {
	depth := 0
	start := i
	for i < len(src) {
		switch src[i] {
		case '"':
			_, i = readPBXQuoted(src, i)
			continue
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return src[start+1 : i], i + 1
			}
		}
		i++
	}
	return src[start:], len(src)
}

// readPBXQuoted returns the contents of the quoted string starting at i and
// the index just past the closing quote.
func readPBXQuoted(src string, i int) (string, int) {
	var b strings.Builder
	i++ // opening quote
	for i < len(src) {
		switch src[i] {
		case '\\':
			if i+1 < len(src) {
				b.WriteByte(src[i+1])
				i += 2
				continue
			}
		case '"':
			return b.String(), i + 1
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String(), len(src)
}

// skipPBXSpace advances past whitespace and /* comments */.
func skipPBXSpace(src string, i int) int {
	for i < len(src) {
		switch {
		case src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r':
			i++
		case strings.HasPrefix(src[i:], "/*"):
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return len(src)
			}
			i += 2 + end + 2
		default:
			return i
		}
	}
	return i
}

// stripPBXComment removes a trailing /* comment */ from a value.
func stripPBXComment(s string) string {
	if i := strings.Index(s, "/*"); i >= 0 {
		return s[:i]
	}
	return s
}

// skipToPBX advances to just past the next occurrence of c.
func skipToPBX(src string, i int, c byte) int {
	j := strings.IndexByte(src[i:], c)
	if j < 0 {
		return len(src)
	}
	return i + j + 1
}
