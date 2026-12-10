// Package swift is the Swift (SwiftUI + UIKit) language adapter: it
// parses Swift source with tree-sitter and walks the resulting AST to
// produce extract.CallExpr values for internal/extract to match against
// the iOS symbol map (internal/symbols/ios.yaml).
//
// Unlike Kotlin, the iOS SDK is binary-only — there is no Swift source to
// derive symbols from — so ios.yaml is generated from the released
// xcframework's .swiftinterface and the call shapes here are what the
// interface proves, not what the implementation does.
package swift

import (
	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/lang/swift/grammar"
)

// Language returns the tree-sitter Swift grammar.
func Language() *sitter.Language {
	return sitter.NewLanguage(grammar.Language())
}
