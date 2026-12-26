package cli

import (
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

var (
	// plistReadRe is an expression, without its spaces, that is the entry's value
	// in the app's Info.plist, or an empty string or nil when it isn't there.
	plistReadRe = regexp.MustCompile(`^` + plistRead + `$`)
	plistRead   = `\(*Bundle\.main\.(?:object\(forInfoDictionaryKey:"` + iosPlistKey + `"\)|infoDictionary[?!]\["` + iosPlistKey + `"\])\)*(?:as[?!]String)?\)*(?:\?\?"")?\)*`

	swiftNameRe    = regexp.MustCompile(`^(?:(\w+)\.)?(\w+)$`)
	swiftCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)
)

// readsOnlyInfoPlist reports whether text, what the init call at call passes, is
// the Info.plist's entry and has no other source: the read itself, or a constant
// of the same file that is one. When in doubt it is false.
func readsOnlyInfoPlist(call *sitter.Node, text string, src []byte) bool {
	text = packed(text)
	if plistReadRe.MatchString(text) {
		return true
	}
	m := swiftNameRe.FindStringSubmatch(text)
	if m == nil {
		return false
	}
	decl := swiftDeclaration(call, m[1], m[2], src)
	if decl == nil {
		return false
	}
	name := regexp.QuoteMeta(m[2])
	constant := regexp.MustCompile(`let` + name + `(?::String\??)?=` + plistRead + `$`)
	computed := regexp.MustCompile(`var` + name + `:String\??\{(?:return)?` + plistRead + `\}$`)
	body := packed(decl.Utf8Text(src))
	return constant.MatchString(body) || computed.MatchString(body)
}

// packed is Swift source without its comments and spaces.
func packed(s string) string {
	return strings.Join(strings.Fields(swiftCommentRe.ReplaceAllString(s, " ")), "")
}

// swiftDeclaration finds the one property of the file that owner.name, or a plain
// name, means at call. It is nil when there is none, or more than one candidate.
func swiftDeclaration(call *sitter.Node, owner, name string, src []byte) *sitter.Node {
	declares := regexp.MustCompile(`\b(?:let|var)\s+` + regexp.QuoteMeta(name) + `\b`)
	if len(declares.FindAllIndex(swiftCommentRe.ReplaceAll(src, []byte(" ")), 2)) > 1 {
		return nil // a type's own, or one of another scope, may be meant
	}
	mentions := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	in := func(scope *sitter.Node) (found []*sitter.Node) {
		for i := uint(0); i < scope.ChildCount(); i++ {
			if c := scope.Child(i); c.Kind() == "property_declaration" && declares.MatchString(c.Utf8Text(src)) {
				found = append(found, c)
			}
		}
		return found
	}
	one := func(found []*sitter.Node) *sitter.Node {
		if len(found) != 1 {
			return nil
		}
		return found[0]
	}

	if owner != "" {
		root, enclosing := call, ""
		for p := call.Parent(); p != nil; p = p.Parent() {
			if root = p; enclosing == "" {
				enclosing = swiftTypeName(p, src)
			}
		}
		if owner == "self" || owner == "Self" {
			owner = enclosing
		}
		var found []*sitter.Node
		var walk func(n *sitter.Node)
		walk = func(n *sitter.Node) {
			if owner != "" && swiftTypeName(n, src) == owner {
				if body := n.ChildByFieldName("body"); body != nil {
					found = append(found, in(body)...)
				}
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				walk(n.NamedChild(i))
			}
		}
		walk(root)
		return one(found)
	}

	// From the call outwards. Anything else on the way that has the name, such
	// as a parameter, may be what the call means.
	for at, scope := call, call.Parent(); scope != nil; at, scope = scope, scope.Parent() {
		if found := in(scope); len(found) > 0 {
			return one(found)
		}
		// An extension's type has members in other places.
		if scope.Kind() == "class_declaration" && scope.ChildByFieldName("declaration_kind") != nil && scope.ChildByFieldName("declaration_kind").Utf8Text(src) == "extension" {
			return nil
		}
		if slices.Contains([]string{"class_body", "enum_class_body", "source_file"}, scope.Kind()) {
			continue
		}
		for i := uint(0); i < scope.ChildCount(); i++ {
			if c := scope.Child(i); c.Id() != at.Id() && mentions.MatchString(c.Utf8Text(src)) {
				return nil
			}
		}
	}
	return nil
}

// swiftTypeName is the name of the type n declares or extends, or "".
func swiftTypeName(n *sitter.Node, src []byte) string {
	if n.Kind() != "class_declaration" {
		return ""
	}
	if name := n.ChildByFieldName("name"); name != nil {
		return name.Utf8Text(src)
	}
	return ""
}
