// Package patch turns a Suggestion into a file change: rendering it as
// a diff, or writing it to disk. Every edit is a pure insertion, or the
// replacement of a whole file the CLI wrote itself, so Render builds a
// unified-diff hunk directly from the insertion point rather than
// running a general diff algorithm.
package patch

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Edit is one proposed change to a single file.
type Edit struct {
	File     string // root-relative path
	NewFile  bool   // true if File doesn't exist yet; Snippet is the whole new content
	Replace  bool   // Snippet replaces the whole content of an existing File
	InsertAt int    // byte offset into the current file content; ignored if NewFile or Replace
	Snippet  string
	Reason   string // human-readable summary, shown above the diff
}

// Insert returns original with snippet inserted at byte offset at.
func Insert(original []byte, at int, snippet string) []byte {
	at = max(0, min(at, len(original)))
	out := make([]byte, 0, len(original)+len(snippet))
	out = append(out, original[:at]...)
	out = append(out, snippet...)
	out = append(out, original[at:]...)
	return out
}

// Render produces a unified-diff-style hunk for edit. original is the
// file's current content; pass nil for a NewFile edit.
//
// An insertion doesn't have to land at a line boundary (the manifest
// android:name attribute and an init call inserted after a function's
// "{" both land mid-line), so the line containing InsertAt is rendered
// as changed — its old text removed, its new (prefix+snippet+suffix)
// text added — rather than assumed to already sit on its own line.
func Render(edit Edit, original []byte) string {
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n", edit.File)
	fmt.Fprintf(&b, "+++ b/%s\n", edit.File)

	if edit.NewFile {
		lines := strings.Split(strings.TrimRight(edit.Snippet, "\n"), "\n")
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
		for _, l := range lines {
			fmt.Fprintf(&b, "+%s\n", l)
		}
		return b.String()
	}

	if edit.Replace {
		old := strings.Split(strings.TrimRight(string(original), "\n"), "\n")
		lines := strings.Split(strings.TrimRight(edit.Snippet, "\n"), "\n")
		fmt.Fprintf(&b, "@@ -1,%d +1,%d @@\n", len(old), len(lines))
		for _, l := range old {
			fmt.Fprintf(&b, "-%s\n", l)
		}
		for _, l := range lines {
			fmt.Fprintf(&b, "+%s\n", l)
		}
		return b.String()
	}

	at := max(0, min(edit.InsertAt, len(original)))

	lineStart := bytes.LastIndexByte(original[:at], '\n') + 1 // 0 if no preceding newline
	lineEnd := len(original)
	if rel := bytes.IndexByte(original[at:], '\n'); rel != -1 {
		lineEnd = at + rel
	}
	prefix := string(original[lineStart:at])
	suffix := string(original[at:lineEnd])
	originalLine := string(original[lineStart:lineEnd])
	lineNo := 1 + bytes.Count(original[:lineStart], []byte("\n"))

	snippetLines := strings.Split(edit.Snippet, "\n")
	newLines := make([]string, 0, len(snippetLines))
	if len(snippetLines) == 1 {
		newLines = append(newLines, prefix+snippetLines[0]+suffix)
	} else {
		newLines = append(newLines, prefix+snippetLines[0])
		newLines = append(newLines, snippetLines[1:len(snippetLines)-1]...)
		newLines = append(newLines, snippetLines[len(snippetLines)-1]+suffix)
	}
	// A snippet ending in "\n" (the common case) leaves a wholly-empty
	// trailing element once suffix is empty too; drop it.
	if len(newLines) > 1 && newLines[len(newLines)-1] == "" {
		newLines = newLines[:len(newLines)-1]
	}

	const context = 2
	origLines := strings.Split(string(original), "\n")
	idx := lineNo - 1
	startCtx := max(0, idx-context)
	endCtx := min(len(origLines), idx+1+context)
	origCount := endCtx - startCtx
	newCount := origCount - 1 + len(newLines)

	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", startCtx+1, origCount, startCtx+1, newCount)
	for i := startCtx; i < idx; i++ {
		fmt.Fprintf(&b, " %s\n", origLines[i])
	}
	fmt.Fprintf(&b, "-%s\n", originalLine)
	for _, l := range newLines {
		fmt.Fprintf(&b, "+%s\n", l)
	}
	for i := idx + 1; i < endCtx; i++ {
		fmt.Fprintf(&b, " %s\n", origLines[i])
	}
	return b.String()
}

// RenderMany renders several insertions into the same existing file as one diff:
// a hunk for each place they touch, before and after all of them are applied. It
// is for insertions that only make sense together, such as the two halves of a
// wrap, which rendered one at a time each show a line that does not parse.
func RenderMany(file string, edits []Edit, original []byte) string {
	if len(edits) == 1 {
		return Render(edits[0], original)
	}
	origLines := strings.Split(string(original), "\n")
	starts := make([]int, len(origLines))
	for i := 1; i < len(origLines); i++ {
		starts[i] = starts[i-1] + len(origLines[i-1]) + 1
	}
	byLine := map[int][]Edit{}
	var touched []int
	for _, e := range edits {
		at := max(0, min(e.InsertAt, len(original)))
		l := bytes.Count(original[:at], []byte("\n"))
		if len(byLine[l]) == 0 {
			touched = append(touched, l)
		}
		e.InsertAt = at - starts[l]
		byLine[l] = append(byLine[l], e)
	}
	sort.Ints(touched)

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", file, file)
	const context = 2
	added := 0
	for i := 0; i < len(touched); {
		j := i // lines whose context overlaps share a hunk
		for j+1 < len(touched) && touched[j+1]-touched[j] <= 2*context {
			j++
		}
		from, to := max(0, touched[i]-context), min(len(origLines), touched[j]+1+context)
		var body strings.Builder
		n := 0
		for l := from; l < to; l++ {
			group := byLine[l]
			if len(group) == 0 {
				fmt.Fprintf(&body, " %s\n", origLines[l])
				n++
				continue
			}
			line := []byte(origLines[l])
			sort.SliceStable(group, func(a, c int) bool { return group[a].InsertAt > group[c].InsertAt })
			for _, e := range group {
				line = Insert(line, e.InsertAt, e.Snippet)
			}
			// Text added before or after a whole line leaves that line as it was.
			after := strings.Split(string(line), "\n")
			same := slices.Index(after, origLines[l])
			if same < 0 {
				fmt.Fprintf(&body, "-%s\n", origLines[l])
			}
			for i, nl := range after {
				mark := "+"
				if i == same {
					mark = " "
				}
				fmt.Fprintf(&body, "%s%s\n", mark, nl)
				n++
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n%s", from+1, to-from, from+1+added, n, body.String())
		added += n - (to - from)
		i = j + 1
	}
	return b.String()
}

// Apply writes edit's result to root/edit.File.
func Apply(root string, edit Edit) error {
	path := filepath.Join(root, edit.File)
	if edit.NewFile {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("patch: creating %s: %w", filepath.Dir(edit.File), err)
		}
		if err := os.WriteFile(path, []byte(edit.Snippet), 0o644); err != nil {
			return fmt.Errorf("patch: writing %s: %w", edit.File, err)
		}
		return nil
	}

	original, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("patch: reading %s: %w", edit.File, err)
	}
	updated := []byte(edit.Snippet)
	if !edit.Replace {
		updated = Insert(original, edit.InsertAt, edit.Snippet)
	}
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		return fmt.Errorf("patch: writing %s: %w", edit.File, err)
	}
	return nil
}

// GitClean reports whether root's git working tree has no uncommitted
// changes. --apply requires this so a bad suggestion is always
// trivially revertable with git. ignore names files, as slash-separated paths
// from root, whose changes don't count; a rename from or to one still does.
func GitClean(root string, ignore ...string) (bool, error) {
	// -z gives names as they are: git quotes some otherwise.
	out, err := git(root, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		// A directory that is not a git repository at all is a different
		// situation from a dirty one, and git's own exit status says nothing
		// useful to the developer reading it: name it.
		if exit, ok := err.(*exec.ExitError); ok && strings.Contains(string(exit.Stderr), "not a git repository") {
			return false, fmt.Errorf("%s is not a git repository: --apply needs one so the change can be reviewed and reverted", root)
		}
		return false, fmt.Errorf("patch: git status: %w", err)
	}
	// Status names files from the top of the repo, which may be above root.
	prefix, err := git(root, "rev-parse", "--show-prefix")
	if err != nil {
		return false, fmt.Errorf("patch: git rev-parse: %w", err)
	}
	ignored := map[string]bool{}
	for _, p := range ignore {
		ignored[path.Join(strings.TrimSuffix(string(prefix), "\n"), p)] = true
	}
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		if len(entries[i]) < 4 {
			continue
		}
		state, file := entries[i][:2], entries[i][3:]
		moved := strings.ContainsAny(state, "RC")
		if moved {
			i++ // the next entry is where it came from
		}
		if (moved || !ignored[file]) && !toolChurn(file) {
			return false, nil
		}
	}
	return true, nil
}

func git(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return cmd.Output()
}

// toolChurn reports whether a changed path is one IDEs and Finder rewrite on
// their own, which says nothing about the developer's work and which the CLI
// never edits: Xcode pins a newly added package in Package.resolved the first
// time it opens the project (so after `init --apply`, the next `--apply` would
// otherwise be refused), and keeps per-user window state in xcuserdata. Counting
// them as dirt makes the developer commit files they never touched.
func toolChurn(path string) bool {
	base := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		base = path[i+1:]
	}
	switch {
	case base == ".DS_Store":
		return true
	case base == "Package.resolved":
		// Only the pin file Xcode keeps inside a project or workspace bundle.
		// A SwiftPM package's own Package.resolved is the developer's lock file,
		// and a change to it is deliberate work --apply must not mix with its own.
		dirs := strings.Split(path, "/")
		for _, d := range dirs[:len(dirs)-1] {
			if strings.HasSuffix(d, ".xcodeproj") || strings.HasSuffix(d, ".xcworkspace") {
				return true
			}
		}
		return false
	case strings.HasSuffix(base, ".xcuserstate"):
		return true
	case strings.Contains("/"+path, "/xcuserdata/"):
		return true
	}
	return false
}
