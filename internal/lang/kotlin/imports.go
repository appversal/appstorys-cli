package kotlin

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Import is one import line of a file.
type Import struct {
	Path  string // com.app.Events, or com.app of `import com.app.*`
	Alias string // what `as` names it
	Star  bool
}

// Imports are the file's imports and the package it is in.
func Imports(tree *sitter.Tree, src []byte) (pkg string, imports []Import) {
	for _, c := range namedChildren(tree.RootNode()) {
		switch c.Kind() {
		case "package_header":
			if q := findChildKind(c, "qualified_identifier"); q != nil {
				pkg = squeeze(q.Utf8Text(src))
			}
		case "import":
			im := Import{Star: strings.HasSuffix(strings.TrimSpace(c.Utf8Text(src)), "*")}
			for _, k := range kids(c) {
				if k.Kind() == "qualified_identifier" {
					im.Path = squeeze(k.Utf8Text(src))
				} else {
					im.Alias = strings.Trim(k.Utf8Text(src), "`")
				}
			}
			imports = append(imports, im)
		}
	}
	return pkg, imports
}

// LocateImport reports where a new import of path (com.app.Events) goes, and
// whether the file has it already: by name, through its package, or by being in
// that package. The insert point is after the last import, else after the
// package line, else the start of the file, below any file annotation.
func LocateImport(tree *sitter.Tree, src []byte, path string) (at int, snippet string, present bool) {
	in := path[:max(0, strings.LastIndexByte(path, '.'))]
	pkg, imports := Imports(tree, src)
	if pkg == in {
		return 0, "", true
	}
	for _, im := range imports {
		if im.Path == path && im.Alias == "" || im.Star && im.Path == in {
			return 0, "", true
		}
	}
	line := "import " + path
	last, header, first := -1, -1, -1
	for _, c := range namedChildren(tree.RootNode()) {
		switch c.Kind() {
		case "import":
			last = lineEnd(src, int(c.StartByte()))
		case "package_header":
			header = lineEnd(src, int(c.StartByte()))
		case "line_comment", "block_comment", "file_annotation":
		default:
			if first < 0 {
				first = int(c.StartByte())
			}
		}
	}
	switch {
	case last >= 0:
		return last, "\n" + line, false
	case header >= 0:
		return header, "\n\n" + line, false
	case first >= 0:
		return first, line + "\n\n", false
	}
	return len(src), line + "\n", false
}

// lineEnd is where the line holding offset ends. (The grammar's import and
// package nodes can run on past it.)
func lineEnd(src []byte, offset int) int {
	if i := strings.IndexByte(string(src[offset:]), '\n'); i >= 0 {
		end := offset + i
		if end > offset && src[end-1] == '\r' {
			end--
		}
		return end
	}
	return len(src)
}
