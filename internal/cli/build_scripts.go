package cli

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/project"
)

// The commands of a script build phase that can't add an entry to the app's
// Info.plist. A phase of the app target with any other leaves open whether the
// entry is missing, so a tool that isn't here costs the developer a question,
// and one that wrongly is here fails an app that is set up.
//
// To add one, make sure it never writes an Info.plist, whatever its arguments,
// and put its file name, in lower case, in the list for where it is found. Add a
// case to TestAnEntryTheBuildMayAdd.
var (
	// harmlessBuiltins write no file; a redirection is looked at apart.
	harmlessBuiltins = []string{"[", "[[", "test", ":", "true", "false", "echo", "cd", "exit", "return", "set", "unset", "which", "type", "uname"}
	// harmlessTools are linters, formatters, generators and uploaders: by name
	// alone, in a package manager's bin folder, or in a package.
	harmlessTools = []string{"swiftlint", "swiftformat", "swiftgen", "sourcery", "periphery", "sentry-cli"}
	// harmlessPackageScripts count only in a package, at a path that has the
	// text given.
	harmlessPackageScripts = map[string]string{
		"run":                   "Crashlytics/",
		"upload-symbols":        "Crashlytics/",
		"xcode_backend.sh":      "flutter_tools/",
		"react-native-xcode.sh": "scripts/",
		"with-environment.sh":   "scripts/",
	}
)

var (
	// plistScriptRe is what a script that writes to an Info.plist mentions.
	plistScriptRe = regexp.MustCompile(`PlistBuddy|plutil|defaults\s+write|INFOPLIST|\.plist`)
	// googlePlistRe is Firebase's file, which isn't the app's Info.plist.
	googlePlistRe = regexp.MustCompile(`GoogleService-Info[^/\s"']*?\.plist`)
)

// scriptsMayAddEntry reports whether a build phase of the project may add an
// entry to the Info.plist of target: one of any target that speaks of a plist, or
// one of target's that does anything the CLI doesn't know to be harmless. Input
// paths say nothing: Crashlytics' name the built Info.plist, and it only reads
// that.
func scriptsMayAddEntry(src, target string) bool {
	return slices.ContainsFunc(project.PBXScriptPhases(src), func(p project.PBXScriptPhase) bool {
		if len(p.Script) > maxScript {
			return true
		}
		if plistScriptRe.MatchString(googlePlistRe.ReplaceAllString(p.Script, "")) {
			return true
		}
		for _, o := range p.Outputs {
			if o = googlePlistRe.ReplaceAllString(o, ""); strings.Contains(o, "Info.plist") || strings.Contains(o, "INFOPLIST") {
				return true
			}
		}
		if !slices.Contains(p.Targets, target) || strings.HasPrefix(p.Name, "[CP] ") {
			return false
		}
		return p.Shell != "" && !isShell(p.Shell) || !harmlessScript(p.Script)
	})
}

func isShell(command string) bool {
	return slices.Contains([]string{"", ".", "/bin", "/usr/bin"}, path.Dir(command)) && slices.Contains([]string{"sh", "bash", "zsh", "dash"}, path.Base(command))
}

var (
	shellAssignRe = regexp.MustCompile(`(?s)^(\w+)=(.*)$`)
	shellVarRe    = regexp.MustCompile(`\$(?:\{\w+\}|\w+)`)
	// shellPrefixes stand before a command, or end one.
	shellPrefixes = []string{"if", "then", "else", "elif", "fi", "while", "until", "do", "done", "!", "{", "}", "exec", "time"}
)

// Past these the CLI doesn't follow a script, which may then do anything. A
// script can refer to itself, or double a value on every line.
const (
	maxScript = 100_000 // bytes, of the script and of all those it gives a shell
	maxValue  = 4_000   // bytes, of a word with its variables' values
	maxDepth  = 10      // of commands in commands
)

// ambiguous stands for a value the CLI doesn't follow.
const ambiguous = "$ambiguous"

// scriptReader follows one script.
type scriptReader struct {
	vars map[string]string // the variables set so far
	read int               // bytes
}

// harmlessScript reports whether every command of a shell script is known to be
// harmless.
func harmlessScript(script string) bool {
	return (&scriptReader{vars: map[string]string{}}).harmless(script, 0)
}

func (r *scriptReader) harmless(script string, depth int) bool {
	if r.read += len(script) + 1; r.read > maxScript || depth > maxDepth {
		return false
	}
	commands, ok := shellCommands(script, depth)
	return ok && !slices.ContainsFunc(commands, func(c []shellWord) bool { return !r.harmlessCommand(c, depth) })
}

func (r *scriptReader) expand(s string) string {
	size := len(s)
	s = shellVarRe.ReplaceAllStringFunc(s, func(v string) string {
		if value, ok := r.vars[strings.Trim(v, "${}")]; ok && size <= maxValue {
			size += len(value)
			return value
		}
		return v
	})
	if size > maxValue {
		return ambiguous
	}
	return s
}

func (r *scriptReader) harmlessCommand(words []shellWord, depth int) bool {
	expand, vars := r.expand, r.vars
	// assign notes a variable; one that gets two values has neither.
	assign := func(w shellWord) bool {
		m := shellAssignRe.FindStringSubmatch(w.text)
		if m == nil || w.output {
			return false
		}
		value := expand(m[2])
		if had, ok := vars[m[1]]; ok && had != value {
			value = ambiguous
		}
		vars[m[1]] = value
		return true
	}

	for len(words) > 0 {
		w := words[0]
		words = words[1:]
		if slices.Contains(shellPrefixes, w.text) {
			continue
		}
		if shellAssignRe.MatchString(w.text) {
			if !assign(w) {
				return false
			}
			continue
		}
		if w.output {
			return false
		}

		command := expand(w.text)
		switch {
		case slices.Contains(harmlessBuiltins, command):
			return true
		case command == "command":
			return len(words) > 0 && strings.EqualFold(words[0].text, "-v")
		case command == "export":
			for _, a := range words {
				if strings.Contains(a.text, "=") && !assign(a) {
					return false
				}
			}
			return true
		case isShell(command):
			for len(words) > 0 && strings.HasPrefix(words[0].text, "-") {
				flag := words[0].text
				words = words[1:]
				if strings.HasPrefix(flag, "--") {
					return false
				}
				if strings.HasSuffix(flag, "c") {
					return len(words) > 0 && !words[0].output && r.harmless(expand(words[0].text), depth+1)
				}
			}
			// The script it runs has to be one of the packages'.
			if len(words) == 0 || !harmlessPackageScript(expand(words[0].text)) {
				return false
			}
		case path.Base(command) == "with-environment.sh" && harmlessPackageScript(command):
			// It runs what follows.
		case command == "xcrun" || command == "/usr/bin/xcrun":
			for len(words) > 0 && strings.HasPrefix(words[0].text, "-") {
				if flag := strings.TrimLeft(words[0].text, "-"); flag != "sdk" && flag != "toolchain" || len(words) < 2 {
					return false
				}
				words = words[2:]
			}
			if len(words) == 0 {
				return false
			}
		case path.Base(command) == "mint" && inBinFolder(command):
			if len(words) == 0 || words[0].text != "run" {
				return false
			}
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0].text, "-") {
				words = words[1:]
			}
			if len(words) == 0 || words[0].output {
				return false
			}
			name, _, _ := strings.Cut(path.Base(expand(words[0].text)), "@")
			return slices.Contains(harmlessTools, strings.ToLower(name))
		default:
			return slices.Contains(harmlessTools, strings.ToLower(path.Base(command))) && (inBinFolder(command) || inPackage(command)) ||
				harmlessPackageScript(command)
		}
	}
	return true
}

func harmlessPackageScript(command string) bool {
	in, ok := harmlessPackageScripts[path.Base(command)]
	return ok && strings.Contains(command, in) && inPackage(command)
}

// inBinFolder reports whether a command is a name alone, or in a folder that a
// package manager installs programs in.
func inBinFolder(command string) bool {
	return slices.Contains([]string{".", "/usr/bin", "/usr/local/bin", "/opt/homebrew/bin", "$HOMEBREW_PREFIX/bin", "$HOME/.mint/bin", "~/.mint/bin"}, path.Dir(command)) && !strings.HasPrefix(command, "./")
}

var packageDirRe = regexp.MustCompile(`^\$\{?(?:PODS_ROOT|BUILD_DIR|FLUTTER_ROOT|REACT_NATIVE_PATH)\b|(?:^|/)(?:Pods|node_modules|Carthage|SourcePackages|\.build)/`)

// inPackage reports whether a command is in the folder of a package, and not in
// one reached through it.
func inPackage(command string) bool {
	at := packageDirRe.FindStringIndex(command)
	return at != nil && !slices.Contains(strings.Split(command[at[1]:], "/"), "..")
}

// shellWord is a word of a shell command, without its quotes. output is true
// when a command's output is part of it.
type shellWord struct {
	text   string
	output bool
}

// shellCommands splits a shell script into its commands, those whose output it
// uses included. ok is false for one it can't follow, or that writes to a file.
func shellCommands(s string, depth int) (commands [][]shellWord, ok bool) {
	if depth > maxDepth {
		return nil, false
	}
	var command []shellWord
	var w shellWord
	started, tests := false, false
	target := byte(0) // '<' or '>' when the next word is what that names
	good := true

	endWord := func() {
		if !started {
			return
		}
		switch {
		case target == '>':
			good = good && slices.Contains([]string{"/dev/null", "/dev/stdout", "/dev/stderr"}, w.text)
		case target == 0:
			command = append(command, w)
			if w.text == "[[" {
				// Only as the command: elsewhere it is text.
				tests = !slices.ContainsFunc(command[:len(command)-1], func(w shellWord) bool { return !slices.Contains(shellPrefixes, w.text) })
			} else if w.text == "]]" {
				tests = false
			}
		}
		w, started, target = shellWord{}, false, 0
	}
	endCommand := func() {
		endWord()
		good = good && target == 0 && !tests
		if len(command) > 0 {
			commands = append(commands, command)
			command = nil
		}
	}
	// output reads the command whose output starts at i, up to its end, and
	// returns where that is.
	output := func(i int) int {
		from, end := i+1, -1
		if s[i] == '`' {
			if n := strings.IndexByte(s[from:], '`'); n >= 0 {
				end = from + n
			}
		} else if from++; !strings.HasPrefix(s[from:], "(") {
			end = closingParen(s, from)
		}
		if end < 0 {
			good = false
			return len(s)
		}
		inner, ok := shellCommands(s[from:end], depth+1)
		commands, good = append(commands, inner...), good && ok
		w.output, started = true, true
		return end
	}
	// braces copies the ${...} at i, and returns where it ends.
	braces := func(i int) int {
		n := strings.IndexByte(s[i:], '}')
		if n < 0 || strings.ContainsAny(s[i+2:i+n], "$`{") {
			good = false
			return len(s)
		}
		w.text += s[i : i+n+1]
		started = true
		return i + n
	}

	for i := 0; i < len(s) && good; i++ {
		c, rest := s[i], s[i:]
		switch {
		case c == '\\' && i+1 < len(s):
			if i++; s[i] != '\n' {
				w.text += s[i : i+1]
				started = true
			}
		case c == '\'':
			n := strings.IndexByte(s[i+1:], '\'')
			if n < 0 {
				return nil, false
			}
			w.text += s[i+1 : i+1+n]
			started = true
			i += n + 1
		case c == '"':
			started = true
			for i++; i < len(s) && s[i] != '"'; i++ {
				switch {
				case s[i] == '\\' && i+1 < len(s):
					i++
					w.text += s[i : i+1]
				case s[i] == '`' || strings.HasPrefix(s[i:], "$("):
					i = output(i)
				case strings.HasPrefix(s[i:], "${"):
					i = braces(i)
				default:
					w.text += s[i : i+1]
				}
			}
			good = good && i < len(s)
		case c == '`' || strings.HasPrefix(rest, "$("):
			i = output(i)
		case strings.HasPrefix(rest, "$'"):
			return nil, false
		case strings.HasPrefix(rest, "${"):
			i = braces(i)
		case c == '#' && !started:
			for i+1 < len(s) && s[i+1] != '\n' {
				i++
			}
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		case tests && strings.IndexByte("|&()<>", c) >= 0:
			endWord()
		case c == '<' || c == '>' || strings.HasPrefix(rest, "&>"):
			if strings.Trim(w.text, "0123456789") == "" { // 2>
				w, started = shellWord{}, false
			}
			endWord()
			if c == '&' {
				i++
			}
			target = s[i]
			next := byte(0)
			if i+1 < len(s) {
				next = s[i+1]
			}
			switch {
			case next == '(' || c == '<' && next == '<':
				return nil, false
			case next == '>' || next == '|':
				i++
			case next == '&': // >&2
				if i += 2; i >= len(s) || strings.IndexByte("0123456789-", s[i]) < 0 {
					return nil, false
				}
				target = 0
			}
		case strings.IndexByte("\n;|&()", c) >= 0:
			endCommand()
		default:
			w.text += s[i : i+1]
			started = true
		}
	}
	endCommand()
	return commands, good
}

// closingParen is where the parenthesis opened before from closes, or -1.
func closingParen(s string, from int) int {
	depth, quote := 1, byte(0)
	for i := from; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quote != '\'':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}
