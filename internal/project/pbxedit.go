package project

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Editing a project.pbxproj means inserting text: the patch layer is
// insertion-only (internal/patch), so every helper here answers one question —
// at which byte offset does this piece go? Offsets are computed against the
// ORIGINAL text and the caller applies them highest-first (applySuggestions
// already sorts that way), so an earlier insertion never invalidates a later
// offset.
//
// The helpers only locate text. What to write, and the decision to write it at
// all, belongs to the caller.

// pbxStatement is one `id = { ... };` entry of the objects dictionary.
type pbxStatement struct {
	id        string
	bodyStart int // index of the byte after '{'
	bodyEnd   int // index of the closing '}'
}

// pbxStatements walks the objects dictionary and returns each entry's id and
// body offsets, in file order.
func pbxStatements(src string) []pbxStatement {
	var out []pbxStatement
	start := strings.Index(src, "objects = {")
	if start < 0 {
		return nil
	}
	body, _ := readPBXBraces(src, start+len("objects = {")-1)
	bodyStart := start + len("objects = {")

	i := 0
	for i < len(body) {
		i = skipPBXSpace(body, i)
		if i >= len(body) || body[i] == '}' {
			break
		}

		idStart := i
		for i < len(body) && body[i] != '=' && body[i] != ';' && body[i] != '}' {
			i++
		}
		id := strings.TrimSpace(stripPBXComment(body[idStart:i]))
		i = skipPBXSpace(body, i)
		if i >= len(body) || body[i] != '=' {
			i = skipToPBX(body, i, ';')
			continue
		}
		i = skipPBXSpace(body, i+1)
		if i >= len(body) || body[i] != '{' {
			i = skipToPBX(body, i, ';')
			continue
		}

		inner, next := readPBXBraces(body, i)
		_ = inner
		if id != "" {
			out = append(out, pbxStatement{id: id, bodyStart: bodyStart + i + 1, bodyEnd: bodyStart + next - 1})
		}
		i = skipPBXSpace(body, next)
		if i < len(body) && body[i] == ';' {
			i++
		}
	}
	return out
}

// pbxObjectSpan returns the body offsets of the object with the given id.
func pbxObjectSpan(src, id string) (bodyStart, bodyEnd int, ok bool) {
	for _, st := range pbxStatements(src) {
		if st.id == id {
			return st.bodyStart, st.bodyEnd, true
		}
	}
	return 0, 0, false
}

// pbxEntry is one `key = value;` pair of an object body.
type pbxEntry struct {
	key       string
	valStart  int // first byte of the value
	valEnd    int // index of the byte after the value (before any ';')
	isList    bool
	listInner int // for a list, the offset of the byte after '('
}

// pbxBodyEntries walks one object body, returning each key with the offsets of
// its value. Nested dictionaries are stepped over, not returned.
func pbxBodyEntries(body string) []pbxEntry {
	var out []pbxEntry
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

		e := pbxEntry{key: key, valStart: i}
		switch body[i] {
		case '"':
			_, next := readPBXQuoted(body, i)
			e.valEnd = next
		case '(':
			_, next := readPBXParens(body, i)
			e.isList = true
			e.listInner = i + 1
			e.valEnd = next - 1
			i = next - 1
		case '{':
			_, next := readPBXBraces(body, i)
			e.valEnd = next - 1
			i = next - 1
		default:
			for i < len(body) && body[i] != ';' && body[i] != '}' {
				i++
			}
			e.valEnd = i
		}
		out = append(out, e)

		i = skipPBXSpace(body, i)
		if i < len(body) && body[i] == ';' {
			i++
		}
	}
	return out
}

// pbxEntryIn returns the entry for key inside the object with the given id.
func pbxEntryIn(src, objectID, key string) (pbxEntry, bool) {
	bodyStart, bodyEnd, ok := pbxObjectSpan(src, objectID)
	if !ok {
		return pbxEntry{}, false
	}
	for _, e := range pbxBodyEntries(src[bodyStart:bodyEnd]) {
		if e.key == key {
			return e, true
		}
	}
	return pbxEntry{}, false
}

// PBXObjectsInsertAt is where a new object — or a whole new section block —
// goes: immediately before the objects dictionary closes.
func PBXObjectsInsertAt(src string) (int, bool) {
	start := strings.Index(src, "objects = {")
	if start < 0 {
		return 0, false
	}
	_, next := readPBXBraces(src, start+len("objects = {")-1)
	if next <= 0 {
		return 0, false
	}
	// The closing brace is the last thing on its own indented line; insert at
	// the start of that line so an inserted object is a line of its own and the
	// brace keeps its indentation.
	at := next - 1
	for at > 0 && (src[at-1] == '\t' || src[at-1] == ' ') {
		at--
	}
	return at, true
}

// PBXHasSection reports whether the file already has a `/* Begin X section */`
// block, which decides whether a new object joins it or brings its own.
func PBXHasSection(src, section string) bool {
	return strings.Contains(src, "/* Begin "+section+" section */")
}

// PBXSectionInsertAt is where a new `/* Begin X section */` block goes: before
// the first section that sorts after it, so the file keeps the order Xcode
// writes, and at the end of the object table when nothing sorts after it.
func PBXSectionInsertAt(src, section string) (int, bool) {
	fallback, ok := PBXObjectsInsertAt(src)
	if !ok {
		return 0, false
	}
	best := fallback
	for _, marker := range []string{"/* Begin "} {
		from := 0
		for {
			at := strings.Index(src[from:], marker)
			if at < 0 {
				break
			}
			at += from
			rest := src[at+len(marker):]
			end := strings.Index(rest, " section */")
			if end < 0 {
				break
			}
			name := rest[:end]
			if name > section && at < best {
				best = at
			}
			from = at + len(marker)
		}
	}
	return best, true
}

// PBXSectionObjectInsertAt is where a new object for the given section goes:
// inside the section when the file already has one, otherwise the offset for a
// whole new section block (which the caller writes with the Begin/End markers).
func PBXSectionObjectInsertAt(src, section string) (int, bool) {
	marker := "/* Begin " + section + " section */"
	if at := strings.Index(src, marker); at >= 0 {
		if nl := strings.Index(src[at:], "\n"); nl >= 0 {
			return at + nl + 1, true
		}
	}
	return PBXSectionInsertAt(src, section)
}

// PBXAppendToList returns the text to insert, and where, to add entry as the
// last item of objectID's key list. entry is the bare item text.
//
// It builds the text rather than handing back an offset because a list can put
// its closing paren on the same line as its last entry (`key = (a);`), where an
// inserted item needs a separator comma the caller cannot see. Without it
// CoreFoundation's plist parser — what Xcode reads project.pbxproj with — stops
// at the missing comma and reports "Expected terminating ')' for array", and the
// project no longer opens. A list whose last entry has no trailing comma is the
// same trap in the other shape, so the separator is decided from the text.
func PBXAppendToList(src, objectID, key, entry string) (at int, text string, ok bool) {
	bodyStart, _, ok := pbxObjectSpan(src, objectID)
	if !ok {
		return 0, "", false
	}
	e, ok := pbxEntryIn(src, objectID, key)
	if !ok || !e.isList {
		return 0, "", false
	}

	inner := src[bodyStart+e.listInner : bodyStart+e.valEnd]
	trimmed := strings.TrimRight(inner, " \t\r\n")
	lastLine := inner[strings.LastIndex(inner, "\n")+1:]
	parenOnOwnLine := strings.Contains(inner, "\n") && strings.TrimSpace(lastLine) == ""

	sep := ""
	if trimmed != "" && !strings.HasSuffix(trimmed, ",") {
		sep = ","
	}

	text = sep + "\n\t\t\t\t" + entry + ",\n"
	if !parenOnOwnLine {
		// The closing paren shares the last entry's line: give it its own.
		text += "\t\t\t"
	}
	// Insert at the end of the last entry (or just inside the paren of an empty
	// list), so the item becomes a line of its own and the paren keeps its
	// indentation.
	return bodyStart + e.listInner + len(trimmed), text, true
}

// PBXListIDs returns the ids listed under key in the object with the given id,
// for a caller that needs to check what it wrote.
func PBXListIDs(src, objectID, key string) ([]string, bool) {
	bodyStart, _, ok := pbxObjectSpan(src, objectID)
	if !ok {
		return nil, false
	}
	e, ok := pbxEntryIn(src, objectID, key)
	if !ok || !e.isList {
		return nil, false
	}
	return pbxListIDs(src[bodyStart+e.listInner : bodyStart+e.valEnd]), true
}

// PBXKeyInsertAt is where a new `key = ...;` pair goes in objectID: after its
// `isa` line, so the pair reads as part of the object.
func PBXKeyInsertAt(src, objectID string) (int, bool) {
	bodyStart, bodyEnd, ok := pbxObjectSpan(src, objectID)
	if !ok {
		return 0, false
	}
	body := src[bodyStart:bodyEnd]
	for _, e := range pbxBodyEntries(body) {
		if e.key != "isa" {
			continue
		}
		at := e.valEnd
		for at < len(body) && body[at] != ';' {
			at++
		}
		if at >= len(body) {
			return 0, false
		}
		return bodyStart + at + 1, true
	}
	return 0, false
}

// PBXObjectIndent is the indentation of the object with the given id, so an
// inserted key lines up with the keys already there.
func PBXObjectIndent(src, objectID string) string {
	_, bodyEnd, ok := pbxObjectSpan(src, objectID)
	if !ok {
		return "\t\t\t"
	}
	lineStart := strings.LastIndex(src[:bodyEnd], "\n")
	if lineStart < 0 {
		return "\t\t\t"
	}
	line := src[lineStart+1 : bodyEnd]
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	if indent == "" {
		return "\t\t\t"
	}
	return indent + "\t"
}

// PBXProjectObjectID returns the id of the project object.
func PBXProjectObjectID(src string) (string, bool) {
	for id, o := range parsePBXObjects(src) {
		if o.isa == "PBXProject" {
			return id, true
		}
	}
	return "", false
}

// PBXAppTargetIDs returns the ids of the project's application targets, in id
// order so the answer does not depend on map iteration.
func PBXAppTargetIDs(src string) []string {
	var ids []string
	for id, o := range parsePBXObjects(src) {
		if o.isa == "PBXNativeTarget" && isApplication(o.attrs["productType"]) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// PBXAppTargetID returns the id of the application target the SDK goes into: the
// first that is an iOS app of its own, or the first there is.
func PBXAppTargetID(src string) (string, bool) {
	ids := PBXAppTargetIDs(src)
	for _, id := range ids {
		if PBXIsMainApp(src, id) {
			return id, true
		}
	}
	if len(ids) == 0 {
		return "", false
	}
	return ids[0], true
}

// PBXIsMainApp reports whether an application target is an iOS app of its own:
// not an App Clip, nor an app for a watch or another platform.
func PBXIsMainApp(src, targetID string) bool {
	productType, _ := PBXObjectAttr(src, targetID, "productType")
	return productType == appProductTypePrefix && !forOtherPlatform(src, xcodeTarget{ID: targetID, ProductType: productType})
}

// PBXFrameworksPhaseID returns the id of targetID's frameworks build phase.
func PBXFrameworksPhaseID(src, targetID string) (string, bool) {
	objs := parsePBXObjects(src)
	t, ok := objs[targetID]
	if !ok {
		return "", false
	}
	for _, phaseID := range t.lists["buildPhases"] {
		if objs[phaseID].isa == "PBXFrameworksBuildPhase" {
			return phaseID, true
		}
	}
	return "", false
}

// PBXObjectAttr returns one single-value attribute of an object, e.g. a product
// dependency's `package` pointer.
func PBXObjectAttr(src, objectID, key string) (string, bool) {
	bodyStart, bodyEnd, ok := pbxObjectSpan(src, objectID)
	if !ok {
		return "", false
	}
	for _, e := range pbxBodyEntries(src[bodyStart:bodyEnd]) {
		if e.key == key {
			// The value carries the comment Xcode writes after it, e.g.
			// `R1 /* XCRemoteSwiftPackageReference "x" */`, and may be quoted:
			// strip both, so a caller comparing ids compares ids.
			val := strings.TrimSpace(stripPBXComment(src[bodyStart+e.valStart : bodyStart+e.valEnd]))
			return strings.Trim(val, `"`), true
		}
	}
	return "", false
}

// PBXObjectDefined reports whether the object table declares this id, so a caller
// can tell a live pointer from a dangling one.
func PBXObjectDefined(src, objectID string) bool {
	_, _, ok := pbxObjectSpan(src, objectID)
	return ok
}

// PBXRemoteReferenceIDFor returns the id of the remote package reference whose
// repository URL names this package, so an object added later can point at the
// reference the project already has instead of at a new one.
//
// A local reference is never matched here, by its folder name or otherwise: a
// folder called after the SDK can be missing (a fresh clone without the vendored
// copy) or hold a package that does not declare the product, and trusting the
// name would point the app at something it cannot resolve. A local reference is
// identified by reading the manifest it points at, which needs the file system
// and so is the caller's job.
func PBXRemoteReferenceIDFor(src, packageName string) (string, bool) {
	// A second remote reference naming the same package (a mirror or a fork) is
	// possible, and the object table is a map: sort before choosing, because the
	// dry run and the --apply that follows are separate planning runs and the
	// developer approves what the first one showed.
	var remote []string
	for id, o := range parsePBXObjects(src) {
		if o.isa == "XCRemoteSwiftPackageReference" &&
			strings.EqualFold(packageNameFromURL(o.attrs["repositoryURL"]), packageName) {
			remote = append(remote, id)
		}
	}
	if len(remote) == 0 {
		return "", false
	}
	sort.Strings(remote)
	return remote[0], true
}

// PBXProductDependencyIDs returns the ids of the product-dependency objects with
// this product name, whether or not a target links them.
func PBXProductDependencyIDs(src, productName string) []string {
	var out []string
	for id, o := range parsePBXObjects(src) {
		if o.isa == "XCSwiftPackageProductDependency" && strings.EqualFold(o.attrs["productName"], productName) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// PBXLocalReference is a local Swift package reference: the object id and the
// path it points at.
type PBXLocalReference struct {
	ID   string
	Path string
}

// PBXLocalReferences returns the project's local package references, in id order.
func PBXLocalReferences(src string) []PBXLocalReference {
	var out []PBXLocalReference
	for id, o := range parsePBXObjects(src) {
		if o.isa == "XCLocalSwiftPackageReference" {
			out = append(out, PBXLocalReference{ID: id, Path: o.attrs["relativePath"]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// PBXTargetProduct is one product object with a given name that a target uses,
// and the evidence of how far it is wired.
type PBXTargetProduct struct {
	// ProductID is the XCSwiftPackageProductDependency object.
	ProductID string
	// Listed is true when the target names it in packageProductDependencies.
	Listed bool
	// BuildFile is the id of a PBXBuildFile for it in one of the target's
	// frameworks phases — what actually links it — or "" when there is none.
	BuildFile string
	// Package is the product's `package` pointer, "" when it has none.
	Package string
	// PackageDefined is true when Package names an object the file defines.
	PackageDefined bool
	// LocalPath is the relativePath of the reference when Package is an
	// XCLocalSwiftPackageReference, so a caller can check it exists on disk.
	LocalPath string
	// Local is true when Package is an XCLocalSwiftPackageReference.
	Local bool
}

// PBXTargetProducts returns the product objects called productName that a
// target uses, either by listing them as package product dependencies or by
// linking a build file for them in a frameworks phase, in product-id order.
func PBXTargetProducts(src, targetID, productName string) []PBXTargetProduct {
	objs := parsePBXObjects(src)
	t, ok := objs[targetID]
	if !ok {
		return nil
	}
	byID := map[string]*PBXTargetProduct{}
	get := func(productID string) *PBXTargetProduct {
		p, ok := objs[productID]
		if !ok || p.isa != "XCSwiftPackageProductDependency" || !strings.EqualFold(p.attrs["productName"], productName) {
			return nil
		}
		if tp, ok := byID[productID]; ok {
			return tp
		}
		tp := &PBXTargetProduct{ProductID: productID, Package: p.attrs["package"]}
		if ref, ok := objs[tp.Package]; ok && tp.Package != "" {
			tp.PackageDefined = true
			if ref.isa == "XCLocalSwiftPackageReference" {
				tp.Local = true
				tp.LocalPath = ref.attrs["relativePath"]
			}
		}
		byID[productID] = tp
		return tp
	}
	for _, productID := range t.lists["packageProductDependencies"] {
		if tp := get(productID); tp != nil {
			tp.Listed = true
		}
	}
	for _, phaseID := range t.lists["buildPhases"] {
		if objs[phaseID].isa != "PBXFrameworksBuildPhase" {
			continue
		}
		for _, fileID := range objs[phaseID].lists["files"] {
			f := objs[fileID]
			if f.isa != "PBXBuildFile" {
				continue
			}
			if tp := get(f.attrs["productRef"]); tp != nil && tp.BuildFile == "" {
				tp.BuildFile = fileID
			}
		}
	}
	out := make([]PBXTargetProduct, 0, len(byID))
	for _, tp := range byID {
		out = append(out, *tp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProductID < out[j].ProductID })
	return out
}

// Linked reports whether the file alone shows this product linked into the
// target: listed as a dependency, a build file for it in a frameworks phase, and
// a package pointer that resolves. A product with no pointer at all is the
// format older Xcode versions wrote for a local package added as a folder, and
// is judged by the other two. Whether a local package's folder exists is a
// file-system question the caller still has to ask.
func (p PBXTargetProduct) Linked() bool {
	return p.Listed && p.BuildFile != "" && (p.Package == "" || p.PackageDefined)
}

// PBXTargetsLinkingProduct returns the ids of the targets that link a product
// with this name. It is what distinguishes "the SDK is wired into this target"
// from "something in the project mentions it": a target links a product only
// when it lists it, a build file for it sits in the target's frameworks phase,
// and the product's package pointer resolves. A product named in
// packageProductDependencies with no build file is referenced but never linked,
// and a product linked only by an app extension does not make the app able to
// import the SDK.
func PBXTargetsLinkingProduct(src, productName string) []string {
	var out []string
	for id, o := range parsePBXObjects(src) {
		if o.isa != "PBXNativeTarget" {
			continue
		}
		for _, p := range PBXTargetProducts(src, id, productName) {
			if p.Linked() {
				out = append(out, id)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// PBXPackageNames returns the package names one Xcode project depends on: the
// name each reference carries (from its URL, or its path for a local package)
// and the product name each linked product declares.
//
// It answers "does THIS project file already depend on X", which is a different
// question from what the project resolves to: a resolved pin is written to the
// workspace, so a reader that reports versions cannot say which project file the
// dependency came from.
func PBXPackageNames(src string) []string {
	var out []string
	for _, o := range parsePBXObjects(src) {
		switch o.isa {
		case "XCRemoteSwiftPackageReference":
			if u := o.attrs["repositoryURL"]; u != "" {
				out = append(out, packageNameFromURL(u))
			}
		case "XCLocalSwiftPackageReference":
			if p := o.attrs["relativePath"]; p != "" {
				out = append(out, filepath.Base(p))
			}
		case "XCSwiftPackageProductDependency":
			if n := o.attrs["productName"]; n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// PBXTargetBuildConfigs returns the ids of a target's build configurations
// (Debug, Release, ...), in the order its configuration list names them.
func PBXTargetBuildConfigs(src, targetID string) []string {
	listID, ok := PBXObjectAttr(src, targetID, "buildConfigurationList")
	if !ok {
		return nil
	}
	ids, _ := PBXListIDs(src, listID, "buildConfigurations")
	return ids
}

// PBXDictInsertAt is where a new `key = value;` goes inside the nested
// dictionary objectID holds under dictKey (a build configuration's
// buildSettings): just after its opening brace.
func PBXDictInsertAt(src, objectID, dictKey string) (int, bool) {
	bodyStart, _, ok := pbxObjectSpan(src, objectID)
	if !ok {
		return 0, false
	}
	e, ok := pbxEntryIn(src, objectID, dictKey)
	if !ok || src[bodyStart+e.valStart] != '{' {
		return 0, false
	}
	return bodyStart + e.valStart + 1, true
}

// PBXBuildSetting returns one build setting of a build configuration as
// written, unquoted, e.g. GENERATE_INFOPLIST_FILE -> YES.
func PBXBuildSetting(src, configID, name string) (string, bool) {
	bodyStart, _, ok := pbxObjectSpan(src, configID)
	if !ok {
		return "", false
	}
	e, ok := pbxEntryIn(src, configID, "buildSettings")
	if !ok {
		return "", false
	}
	dict := src[bodyStart+e.valStart : bodyStart+e.valEnd]
	re := regexp.MustCompile(`(?m)^\s*"?` + regexp.QuoteMeta(name) + `"?\s*=\s*(.*?);\s*$`)
	m := re.FindStringSubmatch(dict)
	if m == nil {
		return "", false
	}
	return strings.Trim(strings.TrimSpace(m[1]), `"`), true
}

// PBXMainGroupID returns the project's main group, where a file the CLI adds is
// listed so it shows in Xcode's navigator.
func PBXMainGroupID(src string) (string, bool) {
	projectID, ok := PBXProjectObjectID(src)
	if !ok {
		return "", false
	}
	return PBXObjectAttr(src, projectID, "mainGroup")
}
