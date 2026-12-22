package project

import (
	"path/filepath"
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

// PBXAppTargetID returns the id of the first application target.
func PBXAppTargetID(src string) (string, bool) {
	ids := PBXAppTargetIDs(src)
	if len(ids) == 0 {
		return "", false
	}
	return ids[0], true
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

// PBXReferenceIDFor returns the id of the package reference whose name matches,
// so an object added later can point at the reference the project already has
// instead of at a new one.
func PBXReferenceIDFor(src, packageName string) (string, bool) {
	// A project can hold both a remote reference and a local one naming the same
	// package. Which is reused has to be the same on every run — the dry run and
	// the --apply that follows are separate planning runs, and the developer
	// approves what the first one showed. The remote reference wins: it is the
	// published package, and the local one is usually a workaround copy.
	// Both lists are sorted before one is chosen: the object table is a map, and a
	// second remote reference naming the same package (a mirror or a fork) makes
	// the answer otherwise depend on iteration order.
	var remote, local []string
	for id, o := range parsePBXObjects(src) {
		switch o.isa {
		case "XCRemoteSwiftPackageReference":
			if strings.EqualFold(packageNameFromURL(o.attrs["repositoryURL"]), packageName) {
				remote = append(remote, id)
			}
		case "XCLocalSwiftPackageReference":
			if strings.EqualFold(filepath.Base(o.attrs["relativePath"]), packageName) {
				local = append(local, id)
			}
		}
	}
	sort.Strings(remote)
	if len(remote) > 0 {
		return remote[0], true
	}
	sort.Strings(local)
	if len(local) > 0 {
		return local[0], true
	}
	return "", false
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

// PBXTargetsLinkingProduct returns the ids of the targets that link a product
// with this name. It is what distinguishes "the SDK is wired into this target"
// from "something in the project mentions it": a product linked only by an app
// extension does not make the app able to import the SDK, and the extension
// cannot import it either.
func PBXTargetsLinkingProduct(src, productName string) []string {
	objs := parsePBXObjects(src)
	var out []string
	for id, o := range objs {
		if o.isa != "PBXNativeTarget" {
			continue
		}
		for _, productID := range o.lists["packageProductDependencies"] {
			p, ok := objs[productID]
			if !ok || p.isa != "XCSwiftPackageProductDependency" {
				continue
			}
			if strings.EqualFold(p.attrs["productName"], productName) {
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
