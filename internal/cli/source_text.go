package cli

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// This file reads source as text: where its comments and strings are, in any of
// the languages the CLI meets. It is for what the parsed calls don't cover: code
// the CLI has no parser for, or can't read, and the lines a diff shows.

// textSpan is a comment, or a run of a string's own text: without its quotes and
// what is interpolated.
type textSpan struct {
	from, to int
	comment  bool
	open     bool // a string that isn't closed on its line
	name     bool // a string that names a setting: getenv("APP_ID")
}

type textReader struct {
	src   string
	ext   string
	spans []textSpan
}

// code reads from i to the bracket that closes the one before it, which it
// returns, or to the end.
func (r *textReader) code(i int) int {
	depth := 0
	for i < len(r.src) {
		rest := r.src[i:]
		switch c := rest[0]; {
		case strings.HasPrefix(rest, "//"):
			end := i + lineLen(rest)
			r.spans = append(r.spans, textSpan{from: i, to: end, comment: true})
			i = end
		case strings.HasPrefix(rest, "/*"):
			end := i + r.blockComment(rest)
			r.spans = append(r.spans, textSpan{from: i, to: end, comment: true})
			i = end
		case c == '"' || c == '\'' && r.ext != ".swift" || c == '`' && r.js() || c == '#' && r.ext == ".swift" && swiftRawQuote.MatchString(rest):
			i = r.str(i)
		case strings.IndexByte("([{", c) >= 0:
			depth++
			i++
		case strings.IndexByte(")]}", c) >= 0:
			if depth == 0 {
				return i
			}
			depth--
			i++
		default:
			i++
		}
	}
	return len(r.src)
}

var swiftRawQuote = regexp.MustCompile(`^#+"`)

func (r *textReader) js() bool {
	return slices.Contains([]string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}, r.ext)
}

func lineLen(s string) int {
	if n := strings.IndexByte(s, '\n'); n >= 0 {
		return n
	}
	return len(s)
}

// blockComment is the length of the comment s starts with. They nest, except in
// Java and JavaScript.
func (r *textReader) blockComment(s string) int {
	depth := 0
	for i := 0; i+1 < len(s); i++ {
		switch s[i : i+2] {
		case "/*":
			if depth == 0 || r.ext != ".java" && !r.js() {
				depth++
			}
			i++
		case "*/":
			depth--
			i++
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

// str reads the string at i, and returns where it ends.
func (r *textReader) str(i int) int {
	open := i
	hashes := 0
	for r.src[i] == '#' {
		hashes, i = hashes+1, i+1
	}
	quote := r.src[i : i+1]
	long := quote == "`"
	if triple := strings.Repeat(quote, 3); quote != "`" && !r.js() && strings.HasPrefix(r.src[i:], triple) {
		quote, long = triple, true
	}
	raw := long && (r.ext == ".kt" || r.ext == ".kts") || r.ext == ".dart" && i > 0 && r.src[i-1] == 'r' && (i == 1 || !isWord(r.src[i-2]))
	i += len(quote)
	end := quote + strings.Repeat("#", hashes)
	escape := `\` + strings.Repeat("#", hashes)

	first, from := len(r.spans), i
	text := func(to int) {
		if to > from {
			r.spans = append(r.spans, textSpan{from: from, to: to})
		}
	}
	whole := true
	for i < len(r.src) {
		rest := r.src[i:]
		hole := 0
		switch {
		case strings.HasPrefix(rest, end):
			text(i)
			if whole && len(r.spans) == first+1 && settingName.MatchString(r.src[from:i]) {
				r.spans[first].name = readsSetting(r.src[max(0, open-80):open])
			}
			return i + len(end)
		case rest[0] == '\n' && !long:
			text(i)
			r.spans = append(r.spans, textSpan{from: open, to: i, open: true})
			return i
		case r.ext == ".swift" && strings.HasPrefix(rest, escape+"("):
			hole = len(escape) + 1
		case r.ext != ".swift" && r.ext != ".java" && (!r.js() || quote == "`") && !(raw && r.ext == ".dart") && strings.HasPrefix(rest, "${"):
			hole = 2
		case (r.ext == ".kt" || r.ext == ".kts" || r.ext == ".dart" && !raw) && len(rest) > 1 && rest[0] == '$' && isWord(rest[1]) && (rest[1] < '0' || rest[1] > '9'):
			whole = false
			text(i)
			for i++; i < len(r.src) && isWord(r.src[i]); i++ {
			}
			from = i
			continue
		case !raw && strings.HasPrefix(rest, escape) && len(rest) > len(escape):
			i += len(escape) + 1
			continue
		}
		if hole == 0 {
			i++
			continue
		}
		whole = false
		text(i)
		i = min(r.code(i+hole)+1, len(r.src))
		from = i
	}
	text(len(r.src))
	return len(r.src)
}

func isWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= utf8.RuneSelf
}

var (
	settingName = regexp.MustCompile(`^[A-Za-z_][\w.-]*$`)
	settingRead = regexp.MustCompile(`(?:[\w)\]][?!]*\.?\[|\b(?:getenv|fromEnvironment|env|get|getString|getProperty|getValue|object|string)(?:<[\w?, ]+>)?\((?:\s*\w+\s*:)?)\s*$`)
)

// readsSetting reports whether a string after the code before is the name of
// something to read: the first argument of such a call, or an index.
func readsSetting(before string) bool { return settingRead.MatchString(before) }

// textSpans are the comments and strings of a whole file.
func textSpans(file, src string) []textSpan {
	r := textReader{src: src, ext: path.Ext(file)}
	for i := 0; i < len(src); i++ { // past a bracket too many
		i = r.code(i)
	}
	return r.spans
}

// codeOnly is src with spaces for its comments and its strings' text.
func codeOnly(file, src string) string {
	out := []byte(src)
	for _, s := range textSpans(file, src) {
		for i := s.from; i < s.to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	return string(out)
}
