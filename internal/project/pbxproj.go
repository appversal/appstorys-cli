package project

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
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
	// AppExcluded are files inside an application target's synchronised
	// folder that an exception set takes out of that target.
	AppExcluded map[string]bool
	// ModuleFiles and ModuleDirs are those of OtherFiles and OtherDirs that
	// a framework or library target compiles: code the app can call.
	ModuleFiles map[string]bool
	ModuleDirs  map[string]bool

	// root is where Keeps looks for local Swift packages.
	root string
	// packageDirs caches, per directory, whether it is a local Swift
	// package's root (a nested Package.swift).
	packageDirs map[string]bool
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

		AppExcluded: map[string]bool{},
		ModuleFiles: map[string]bool{},
		ModuleDirs:  map[string]bool{},
		root:        root,
		packageDirs: map[string]bool{},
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

		appTarget := map[string]bool{}
		for _, t := range targets {
			appTarget[t.ID] = isApplication(t.ProductType)
		}
		out := map[string]map[string]bool{} // file -> the app targets it's taken out of
		for _, e := range claimed {
			// Xcode's rule for a synchronised-folder exception set: when the
			// set's target synchronises the folder, the files it names are
			// taken out of that target; when it does not, they are added to it.
			app := appTarget[e.TargetID]
			switch {
			case e.Added && app:
				m.AppFiles[e.Path] = true
			case e.Added:
				m.OtherFiles[e.Path] = true
			case app:
				if out[e.Path] == nil {
					out[e.Path] = map[string]bool{}
				}
				out[e.Path][e.TargetID] = true
			}
		}
		for file, from := range out {
			m.AppExcluded[file] = !slices.ContainsFunc(targets, func(t xcodeTarget) bool {
				return appTarget[t.ID] && !from[t.ID] && slices.ContainsFunc(t.SourceDirs, func(dir string) bool { return strings.HasPrefix(file, dir+"/") })
			})
		}
		for _, t := range targets {
			app := isApplication(t.ProductType)
			if t.ProductType == "" {
				continue
			}
			module := strings.Contains(t.ProductType, ".framework") || strings.Contains(t.ProductType, ".library")
			for _, src := range t.Sources {
				m.ModuleFiles[src] = m.ModuleFiles[src] || module
			}
			for _, dir := range t.SourceDirs {
				m.ModuleDirs[dir] = m.ModuleDirs[dir] || module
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
		delete(m.AppExcluded, f)
	}
	m.Resolved = len(m.AppFiles) > 0 || len(m.AppDirs) > 0
	return m
}

// Keeps reports whether a root-relative Swift file should be treated as app
// code. An unresolved project keeps every file. A file no target claims is kept
// too — unless it is a local Swift package's source: a package is its own
// module, compiled by no Xcode target directly, and it cannot see the SDK unless
// its own manifest depends on it, so a call written there does not compile. An
// app target wins over another target that also claims the file or the
// directory holding it, and an exception set that takes a file out of the app
// target's folder takes it out of the app.
func (m TargetMembership) Keeps(rel string) bool {
	if !m.Resolved {
		return true
	}
	if m.AppFiles[rel] {
		return true
	}
	if underAny(m.AppDirs, rel) && !m.AppExcluded[rel] {
		return true
	}
	if m.OtherFiles[rel] || underAny(m.OtherDirs, rel) || m.AppExcluded[rel] {
		return false
	}
	return !m.inLocalPackage(rel)
}

// Module reports whether rel is code of the app's own modules that Keeps drops:
// a framework's, or a local Swift package's. An app extension's or a test
// bundle's isn't.
func (m TargetMembership) Module(rel string) bool {
	if m.Keeps(rel) {
		return false
	}
	if m.ModuleFiles[rel] {
		return true
	}
	for dir, is := range m.ModuleDirs {
		if is && strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return !m.OtherFiles[rel] && !underAny(m.OtherDirs, rel) && m.inLocalPackage(rel)
}

// inLocalPackage reports whether rel sits under a directory, below the root,
// that holds a Package.swift.
func (m TargetMembership) inLocalPackage(rel string) bool {
	if m.root == "" {
		return false
	}
	for dir := path.Dir(rel); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
		isPkg, seen := m.packageDirs[dir]
		if !seen {
			_, err := os.Stat(filepath.Join(m.root, filepath.FromSlash(dir), "Package.swift"))
			isPkg = err == nil
			if m.packageDirs != nil {
				m.packageDirs[dir] = isPkg
			}
		}
		if isPkg {
			return true
		}
	}
	return false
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
	ID          string
	Name        string
	ProductType string
	Sources     []string // root-relative, slash-separated
	SourceDirs  []string // root-relative directories, slash-separated
}

// exceptionFile is one file a synchronised-folder exception set names: Added
// is true when the set adds it to TargetID (the target does not synchronise
// the folder), false when it takes it out (the target does).
type exceptionFile struct {
	Path     string
	TargetID string
	Added    bool
}

// readXcodeTargets reads one project.pbxproj and returns its native targets,
// plus the files a synchronised-folder exception set names.
func readXcodeTargets(root, rel string) ([]xcodeTarget, []exceptionFile, error) {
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
	for id, o := range objs {
		if o.isa != "PBXNativeTarget" {
			continue
		}
		t := xcodeTarget{
			ID:          id,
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
	// inside a synchronised folder for one target. Xcode reads it by whether
	// that target synchronises the folder: if it does, the files are taken out
	// of the target; if it does not, they are added to it (how a shared folder
	// lends one file to an extension).
	exceptionGroup := map[string]string{}
	for id, o := range objs {
		if o.isa != "PBXFileSystemSynchronizedRootGroup" {
			continue
		}
		for _, exceptionID := range o.lists["exceptions"] {
			exceptionGroup[exceptionID] = id
		}
	}
	syncs := map[string]map[string]bool{} // target id -> group ids
	for id, o := range objs {
		if o.isa != "PBXNativeTarget" {
			continue
		}
		syncs[id] = map[string]bool{}
		for _, g := range o.lists["fileSystemSynchronizedGroups"] {
			syncs[id][g] = true
		}
	}
	var claimed []exceptionFile
	for id, o := range objs {
		if o.isa != "PBXFileSystemSynchronizedBuildFileExceptionSet" {
			continue
		}
		group := exceptionGroup[id]
		target := o.attrs["target"]
		for _, name := range o.lists["membershipExceptions"] {
			claimed = append(claimed, exceptionFile{
				Path:     joinRel(joinRel(projectDir, groupDir[group]), name),
				TargetID: target,
				Added:    !syncs[target][group],
			})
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

// PBXFilePath returns the root-relative path of a file reference in the
// project file at rel (root-relative, slash-separated), or false when the
// reference does not name a file on disk the CLI can place.
func PBXFilePath(src, rel, fileRefID string) (string, bool) {
	objs := parsePBXObjects(src)
	o, ok := objs[fileRefID]
	if !ok || o.isa != "PBXFileReference" {
		return "", false
	}
	name := o.attrs["path"]
	if name == "" {
		name = o.attrs["name"]
	}
	if name == "" {
		return "", false
	}
	projectDir := path.Dir(path.Dir(rel))
	groupDir, parentOf := resolveGroupDirs(objs)
	switch o.attrs["sourceTree"] {
	case "", "<group>":
		return joinRel(projectDir, joinRel(groupDir[parentOf[fileRefID]], name)), true
	case "SOURCE_ROOT", "SOURCE_ROOT/":
		return joinRel(projectDir, name), true
	}
	return "", false
}

// PBXAppTargetsCompiling returns the ids of the application targets of the
// project at rel that compile any of files, all root-relative, in id order.
func PBXAppTargetsCompiling(root, rel string, files ...string) []string {
	targets, exceptions, err := readXcodeTargets(root, rel)
	if err != nil {
		return nil
	}
	var ids []string
	for _, t := range targets {
		if !isApplication(t.ProductType) {
			continue
		}
		if slices.ContainsFunc(files, func(file string) bool {
			within := func(dir string) bool {
				return dir == "" || dir == "." || file == dir || strings.HasPrefix(file, dir+"/")
			}
			compiles := slices.Contains(t.Sources, file) || slices.ContainsFunc(t.SourceDirs, within)
			for _, e := range exceptions {
				if e.TargetID == t.ID && within(e.Path) {
					compiles = e.Added
				}
			}
			return compiles
		}) {
			ids = append(ids, t.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// PBXScriptPhase is a build phase that runs a script.
type PBXScriptPhase struct {
	Name    string
	Shell   string // the program that runs Script
	Script  string
	Outputs []string // the paths it says it writes
	Targets []string // ids of the targets that have it
}

var (
	pbxShellScriptRe = regexp.MustCompile(`shellScript\s*=\s*"((?:[^"\\]|\\(?s:.))*)"`)
	pbxUnescape      = strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\"`, `"`, `\\`, `\`)
)

// PBXScriptPhases returns the project's script build phases, in id order.
func PBXScriptPhases(src string) []PBXScriptPhase {
	objs := parsePBXObjects(src)
	var ids []string
	for id, o := range objs {
		if o.isa == "PBXShellScriptBuildPhase" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var out []PBXScriptPhase
	for _, id := range ids {
		p := PBXScriptPhase{Name: objs[id].attrs["name"], Shell: objs[id].attrs["shellPath"], Script: objs[id].attrs["shellScript"], Outputs: objs[id].lists["outputPaths"]}
		// The parsed value has lost its line breaks.
		if m := pbxShellScriptRe.FindStringSubmatch(objs[id].body); m != nil {
			p.Script = pbxUnescape.Replace(m[1])
		}
		for t, o := range objs {
			if slices.Contains(o.lists["buildPhases"], id) {
				p.Targets = append(p.Targets, t)
			}
		}
		sort.Strings(p.Targets)
		out = append(out, p)
	}
	return out
}
