package cli

import (
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
)

// This file hides the values in the source that reports show: a literal may be a
// key. Each becomes ***, but for the event's or screen's name that is reported,
// property names and import paths.

// shownSource is n's source without the values in it. keep, which may be nil,
// says which strings are the name that is reported.
func shownSource(m *ts.Module, n *sitter.Node, keep func(*sitter.Node) bool) string {
	var out strings.Builder
	at := n.StartByte()
	put := func(n *sitter.Node, text string) {
		out.Write(m.Src[at:n.StartByte()])
		out.WriteString(text)
		at = n.EndByte()
	}
	text := func(to uint) { // of a template; ": " between two names holds nothing
		if t := string(m.Src[at:to]); hasWord.MatchString(t) {
			out.WriteString(hiddenText)
		} else {
			out.WriteString(t)
		}
		at = to
	}
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if n.ChildCount() == 0 && !n.IsNamed() {
			return // a word or a sign, and the type string
		}
		switch kind := n.Kind(); kind {
		case "comment":
			put(n, "")
			return
		case "string", "template_string":
			switch {
			case n.EndByte()-n.StartByte() <= 2 || isPropertyName(n) || isImportPath(m, n) || keep != nil && keep(n):
				return
			case kind == "string" || n.NamedChildCount() == 0 || !hasSubstitution(n):
				if kind == "string" {
					put(n, hiddenText)
				} else {
					put(n, "`"+hiddenText+"`")
				}
				return
			}
			out.Write(m.Src[at : n.StartByte()+1])
			at = n.StartByte() + 1
			for _, c := range ts.Children(n) {
				if c.Kind() == "template_substitution" {
					text(c.StartByte())
					walk(c)
					out.Write(m.Src[at:c.EndByte()])
					at = c.EndByte()
				}
			}
			text(n.EndByte() - 1)
			return
		case "regex", "string_fragment", "escape_sequence", "html_character_reference":
			put(n, hiddenText)
			return
		case "number":
			if isLongNumber(m.Text(n)) {
				put(n, hiddenText)
			}
			return
		case "jsx_text":
			if text := m.Text(n); strings.TrimSpace(text) != "" {
				trimmed := strings.TrimLeft(text, " \t\r\n")
				lead := text[:len(text)-len(trimmed)]
				put(n, lead+hiddenText+trimmed[len(strings.TrimRight(trimmed, " \t\r\n")):])
			}
			return
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(n)
	out.Write(m.Src[at:n.EndByte()])
	return out.String()
}

var hasWord = regexp.MustCompile(`[\p{L}\p{N}]`)

func hasSubstitution(n *sitter.Node) bool {
	return slices.ContainsFunc(ts.Children(n), func(c *sitter.Node) bool { return c.Kind() == "template_substitution" })
}

// isPropertyName reports whether the string n is a property's name: { 'a-b': x },
// x['a-b'], or T['a-b'] of a type.
func isPropertyName(n *sitter.Node) bool {
	p := n.Parent()
	if p == nil {
		return false
	}
	for _, field := range []string{"key", "index", "name"} {
		if f := p.ChildByFieldName(field); f != nil && f.Id() == n.Id() {
			return true
		}
	}
	return p.Kind() == "literal_type" && p.Parent() != nil && p.Parent().Kind() == "lookup_type"
}

func isImportPath(m *ts.Module, n *sitter.Node) bool {
	p := n.Parent()
	if p == nil {
		return false
	}
	if p.Kind() == "arguments" && p.Parent() != nil {
		f := p.Parent().ChildByFieldName("function")
		return f != nil && (f.Kind() == "import" || m.Text(f) == "require" || strings.HasPrefix(m.Text(f), "require."))
	}
	return p.Kind() == "import_statement" || p.Kind() == "export_statement"
}

// isLongNumber reports whether a number is long enough to identify something.
func isLongNumber(text string) bool {
	digits := `0123456789`
	if hex := strings.ToLower(text); strings.HasPrefix(hex, "0x") {
		text, digits = hex[2:], digits+"abcdef"
	}
	n := 0
	for _, c := range text {
		if strings.ContainsRune(digits, c) {
			n++
		}
	}
	return n >= 6
}

// namedBy keeps the strings that the expression name, which may be nil, can be:
// both of on ? 'a' : 'b', and neither of f('a') and 'a' + b.
func namedBy(name *sitter.Node) func(*sitter.Node) bool {
	var is []uintptr
	var add func(n *sitter.Node)
	add = func(n *sitter.Node) {
		n = ts.Unwrap(n)
		if n == nil {
			return
		}
		switch n.Kind() {
		case "string":
			is = append(is, n.Id())
		case "template_string":
			if !hasSubstitution(n) {
				is = append(is, n.Id())
			}
		case "ternary_expression":
			add(n.ChildByFieldName("consequence"))
			add(n.ChildByFieldName("alternative"))
		case "binary_expression": // on && 'a', x ?? 'a'
			if op := n.ChildByFieldName("operator"); op != nil && slices.Contains([]string{"&&", "||", "??"}, op.Kind()) {
				add(n.ChildByFieldName("left"))
				add(n.ChildByFieldName("right"))
			}
		}
	}
	add(name)
	return func(n *sitter.Node) bool { return slices.Contains(is, n.Id()) }
}

// valued keeps the strings that are one of names.
func valued(m *ts.Module, names []string) func(*sitter.Node) bool {
	return func(n *sitter.Node) bool {
		return !hasSubstitution(n) && slices.Contains(names, unescaped(m, n))
	}
}

// oneLine is text on one line, cut short.
func oneLine(text string) string {
	r := []rune(strings.Join(strings.Fields(text), " "))
	if len(r) > 80 {
		return string(r[:77]) + "..."
	}
	return string(r)
}

var (
	textNumber = regexp.MustCompile(`\b\d\w*(?:\.\.\.$)?`)
	textRegex  = regexp.MustCompile(`(^|[(,:=\[?])(\s*)#*/[^/*\s](?:\\.|[^/\\\n])*/#*`) // Swift's
)

// shownText is shownSource for a piece of a file the CLI has no syntax tree of
// at hand. names are the ones that are reported.
func shownText(file, src string, names []string) string {
	if strings.HasSuffix(file, ".swift") {
		src = textRegex.ReplaceAllString(src, "$1$2"+hiddenText)
	}
	spans := textSpans(file, src)
	slices.SortStableFunc(spans, func(a, b textSpan) int { return a.from - b.from })
	var out strings.Builder
	numbers := func(code string) string {
		return textNumber.ReplaceAllStringFunc(code, func(n string) string {
			if isLongNumber(n) || strings.HasSuffix(n, "...") { // cut short
				return hiddenText
			}
			return n
		})
	}
	at := 0
	for _, s := range spans {
		if s.from < at {
			continue // the rest of one that isn't closed
		}
		from, to, text := s.from, s.to, hiddenText
		opens, closes := quotesBefore(src, from), quotesAfter(src, to)
		switch {
		case s.comment:
			text = ""
		case s.open:
		case opens > 0 && closes > 0:
			if slices.Contains(names, src[from:to]) {
				text = src[from-opens : to+closes]
			}
			from, to = from-opens, to+closes
		case opens > 0 && to == len(src):
			from -= opens
		}
		out.WriteString(numbers(src[at:from]) + text)
		at = to
	}
	out.WriteString(numbers(src[at:]))
	return out.String()
}

// quotesBefore is how many bytes of src before i open a string.
func quotesBefore(src string, i int) int {
	n := i
	for n > 0 && strings.IndexByte("\"'`", src[n-1]) >= 0 {
		n--
	}
	if n < i {
		for n > 0 && src[n-1] == '#' {
			n--
		}
	}
	return i - n
}

// quotesAfter is how many bytes of src from i close one.
func quotesAfter(src string, i int) int {
	n := i
	for n < len(src) && strings.IndexByte("\"'`", src[n]) >= 0 {
		n++
	}
	if n > i {
		for n < len(src) && src[n] == '#' {
			n++
		}
	}
	return n - i
}

// hideValues hides the values in the source that sites show, other than React
// Native's, whose reader does it from the syntax tree.
func hideValues(sites []extract.CallSite) {
	type place struct {
		file      string
		line, col int
	}
	names := map[place][]string{} // a call can have several
	for _, s := range sites {
		at := place{s.File, s.Line, s.Col}
		names[at] = append(names[at], s.Name)
	}
	for i := range sites {
		s := &sites[i]
		for _, text := range []*string{&s.NameExpr, &s.PropsExpr, &s.ResolvedFrom} {
			if *text != "" {
				*text = shownText(s.File, *text, names[place{s.File, s.Line, s.Col}])
			}
		}
	}
}
