// Package grammar is the vendored tree-sitter Swift grammar
// (alex-pinkus/tree-sitter-swift 0.7.1, MIT — see LICENSE).
//
// It is vendored rather than imported because no published Go module
// carries both halves: qiyue01/tree-sitter-swift ships the generated
// parser.c but its Go binding omits the external scanner, and the other
// forks that do wire up the scanner are internal packages that cannot be
// imported. Swift needs the scanner (string interpolation, operators),
// so both C sources live here and cgo compiles them.
//
// cgo compiles every .c file in this directory as its own translation
// unit, so this file must NOT #include them as well — doing so defines
// tree_sitter_swift and the scanner symbols twice and the link fails.
// It only declares the entry point.
package grammar

/*
#cgo CFLAGS: -std=c11 -fPIC -I${SRCDIR}
#include <stdlib.h>
#include "tree_sitter/parser.h"
extern const TSLanguage *tree_sitter_swift(void);
*/
import "C"
import "unsafe"

// Language returns the tree-sitter Language for Swift.
func Language() unsafe.Pointer { return unsafe.Pointer(C.tree_sitter_swift()) }
