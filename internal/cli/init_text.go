package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/patch"
	"github.com/appversal/appstorys-cli/internal/project"
)

// This file finds init calls in source read as text: one the scanner can't read,
// so that no second is added beside it, and those in the lines a diff shows,
// whose literals may be the account's key or ids.

const (
	callChain = `(?:\s*\([^()]*\))?(?:[\s?!]*\.{1,2}\s*\w+(?:\s*\([^()]*\))?)*?`
	inBlock   = `\s*\{(?:[^{}]*[^\w.{}])??(?:it\s*\.\s*)?`
)

// initOn matches the start of a call of one of methods on receiver, up to its
// opening bracket: AppStorys.getInstance().initialize(, AppStorys.apply { initialize(.
func initOn(receiver, methods string) *regexp.Regexp {
	return regexp.MustCompile(`(?:\bwith\s*\(\s*` + receiver + `\s*\)` + inBlock + `|` + receiver + callChain +
		`(?:[\s?!]*\.{1,2}\s*(?:(?:apply|run|let|also)` + inBlock + `)?))(` + methods + `)\s*\(`)
}

// Tests can init the SDK with a fake. On Android they are in source sets of their
// own, each build variant's too: src/test, src/androidTestDebug.
var (
	testSource        = regexp.MustCompile(`(?:^|/)(?:test|tests|__tests__|integration_test|\w+Tests)/`)
	androidTestSource = regexp.MustCompile(`(?:^|/)src/(?:(?:test|androidTest)(?:[A-Z]\w*)?|sharedTest)/`)
)

// foundInit is an init call seen in the source's text.
type foundInit struct {
	File string
	Line int
	Args []extract.Arg
}

func (f foundInit) site() extract.CallSite {
	return extract.CallSite{Kind: "init", File: f.File, Line: f.Line}
}

func (f foundInit) place() string { return fmt.Sprintf("%s:%d", f.File, f.Line) }

// unchecked is what doctor, status and lint say of the call.
func (f foundInit) unchecked() string {
	return "the CLI can't read the init call at " + f.place() + ", so it isn't checked (" + notTheApps + ")"
}

const notTheApps = "if that file isn't the app's own, add it to `exclude` in .appstorys-cli.yaml"

// unreadInit is an init call that the scanner, which found none, can't read: in a
// Java file, or on something it doesn't follow. It is nil when there is none.
func unreadInit(app *App, p project.Platform, sites []extract.CallSite) (*foundInit, error) {
	if slices.ContainsFunc(sites, func(s extract.CallSite) bool { return s.Kind == "init" }) {
		return nil, nil
	}
	files, err := sourceFiles(app, p)
	if err != nil {
		return nil, err
	}
	if p == project.Android {
		java, err := parse.Walk(app.Root, parse.WalkOptions{Include: []string{"*.java"}})
		if err != nil {
			return nil, fmt.Errorf("listing files: %w", err)
		}
		files = append(files, slices.DeleteFunc(java, func(f string) bool { return !selected(app, f) })...)
	}
	methods := `initialize`
	if p == project.IOS { // Swift's async form has a name of its own
		methods = `initialize|appstorys`
	}
	tests := testSource
	if p == project.Android {
		tests = androidTestSource
	}
	re := initOn(`\bAppStorys\b`, methods)
	for _, f := range files {
		if tests.MatchString(f) || path.Ext(f) == ".xml" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(f)))
		if err != nil || !strings.Contains(string(data), "AppStorys") {
			continue
		}
		src := string(data)
		code := codeOnly(f, src)
		re := re
		if names := aliases(code); len(names) > 0 {
			re = initOn(`(?:\bAppStorys\b|`+strings.Join(names, "|")+`)`, methods)
		}
		at := re.FindStringIndex(code)
		if at == nil {
			continue
		}
		return &foundInit{File: f, Line: strings.Count(code[:at[0]], "\n") + 1, Args: textArgs(f, src, at[1])}, nil
	}
	return nil, nil
}

var textLabel = regexp.MustCompile(`^\s*(\w+)\s*=[^=]`)

// textArgs are the arguments of the call whose bracket opens before from.
func textArgs(file, src string, from int) []extract.Arg {
	r := textReader{src: src, ext: path.Ext(file)}
	end := r.code(from)
	code := codeOnly(file, src)
	var args []extract.Arg
	depth, start := 0, from
	add := func(to int) {
		if strings.TrimSpace(code[start:to]) == "" {
			return
		}
		a := extract.Arg{Text: strings.TrimSpace(src[start:to])}
		if m := textLabel.FindStringSubmatchIndex(code[start:to]); m != nil {
			a.Name, a.Text = code[start+m[2]:start+m[3]], strings.TrimSpace(src[start+m[1]-1:to])
		}
		args = append(args, a)
	}
	for i := from; i < end; i++ {
		switch code[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				add(i)
				start = i + 1
			}
		}
	}
	add(end)
	return args
}

// initNames are the methods whose arguments a diff hides the literals of: the
// SDK's, and those an older version's or another AppStorys package's init may be.
const initNames = `initialize|appstorys|init|setup|configure|start|getInstance`

var (
	sdkAlias    = regexp.MustCompile(`\bAppStorys\s+as\s+(\w+)|\b(\w+)\s*(?::\s*[\w<>?.]+\s*)?=\s*(?:await\s+|new\s+)?AppStorys\b`)
	nextInit    = regexp.MustCompile(`^\)[\s?!]*\.{1,2}\s*(?:` + initNames + `)\s*\(`)
	quotedWords = regexp.MustCompile("\"[^\"\\n]+\"|'[^'\\n]+'|`[^`\\n]+`")
)

// aliases match the other names src gives AppStorys: an import's, a variable's.
func aliases(src string) (names []string) {
	for _, m := range sdkAlias.FindAllStringSubmatch(src, -1) {
		if n := `\b` + m[1] + m[2] + `\b`; !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

const hiddenText = "***"

// hiddenIn are the parts of src to hide in a diff: the text of the strings in the
// arguments of its init calls, except names of settings.
func hiddenIn(app *App, file, src string) [][2]int {
	if !strings.Contains(strings.ToLower(src), "appstorys") {
		return nil
	}
	receivers := append([]string{`\b\w*(?i:appstorys)\w*\b`}, aliases(src)...)
	for _, r := range app.Config.Receivers {
		receivers = append(receivers, `\b`+regexp.QuoteMeta(r)+`\b`)
	}
	re := initOn(`(?:`+strings.Join(receivers, "|")+`)`, initNames)

	var out [][2]int
	add := func(from, to int) {
		for from < to { // by line: a diff has as many as the file
			end := min(from+lineLen(src[from:]), to)
			if strings.TrimSpace(src[from:end]) != "" {
				out = append(out, [2]int{from, end})
			}
			from = end + 1
		}
	}
	for at := 0; ; {
		m := re.FindStringIndex(src[at:])
		if m == nil {
			break
		}
		from := at + m[1]
		for {
			r := textReader{src: src, ext: path.Ext(file)}
			end := r.code(from)
			for i, s := range r.spans {
				switch {
				case s.open:
					// Not all of the line's quotes pair up, so any of it may be
					// in one: hide it from the first.
					line := strings.LastIndexByte(src[:s.from], '\n') + 1
					first := s.from + 1
					for _, o := range r.spans[:i] {
						if !o.comment && o.from >= line {
							first = min(first, o.from)
						}
					}
					out = slices.DeleteFunc(out, func(h [2]int) bool { return h[0] >= first })
					add(first, s.to)
				case s.comment:
					for _, q := range quotedWords.FindAllStringIndex(src[s.from:s.to], -1) {
						add(s.from+q[0]+1, s.from+q[1]-1)
					}
				case !s.name:
					add(s.from, s.to)
				}
			}
			at = end
			next := nextInit.FindString(src[end:])
			if next == "" {
				break
			}
			from = end + len(next)
		}
	}
	return out
}

// renderDiff is edits to original, which are all in file, as a diff to read. What
// hiddenIn finds in the file's own lines is hidden: the files are written from
// the edits, never from this.
func renderDiff(app *App, file string, edits []patch.Edit, original []byte) string {
	hidden := hiddenIn(app, file, string(original))
	if len(hidden) == 0 {
		return patch.RenderMany(file, edits, original)
	}
	var shown []byte
	last := 0
	for _, h := range hidden {
		shown = append(append(shown, original[last:h[0]]...), hiddenText...)
		last = h[1]
	}
	shown = append(shown, original[last:]...)
	moved := slices.Clone(edits)
	for i, e := range moved {
		at := e.InsertAt
		for _, h := range hidden {
			if h[1] <= e.InsertAt {
				at += len(hiddenText) - (h[1] - h[0])
			} else if h[0] < e.InsertAt {
				at -= e.InsertAt - h[0] // inside it
			}
		}
		moved[i].InsertAt = at
	}
	return patch.RenderMany(file, moved, shown)
}
