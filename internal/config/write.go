package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// TempSuffix ends the name of the file a write is made in, beside the config.
const TempSuffix = ".appstorys-tmp"

// warnOut is where a write that goes ahead with less safety says so.
var warnOut io.Writer = os.Stderr

// Path returns the repo config path for root, or explicit when set.
func Path(root, explicit string) string {
	if explicit != "" {
		return explicit
	}
	return filepath.Join(root, repoConfigFileName)
}

// WriteLink sets the `link:` section of the config file at path, creating
// the file if needed. Every other key and comment is left as it was.
func WriteLink(path string, link LinkConfig) error {
	return writeSection(path, "link", "Written by `appstorys-cli link`. Commit it: path_key makes everyone's hashed paths agree, and is never sent.", link)
}

// WriteSweep sets the `sweep:` section likewise. An empty s removes it.
func WriteSweep(path string, s SweepConfig) error {
	return UpdateSweep(path, func(saved *SweepConfig) error {
		*saved = s
		return nil
	})
}

// UpdateSweep applies change to the `sweep:` section as the file has it now,
// which may not be as it was loaded: other commands write it too. An error
// from change is returned as it is, and nothing is written.
func UpdateSweep(path string, change func(*SweepConfig) error) error {
	return rewrite(path, func(data []byte) ([]byte, error) {
		var cfg Config
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && err != io.EOF {
			// A top level that isn't keys and values fails here first.
			if _, shape := topLevel(data); shape != nil {
				err = shape
			}
			return nil, &ConfigError{Path: path, Err: err}
		}
		if err := change(&cfg.Sweep); err != nil {
			return nil, err
		}
		var value any
		if len(cfg.Sweep.Dismissed) > 0 {
			value = cfg.Sweep
		}
		out, err := editSection(data, "sweep", "Written by `appstorys-cli sweep dismiss`. Commit it, so nobody has to look at these again. Put notes in reason: comments in here are not kept.", value)
		if err != nil {
			return nil, &ConfigError{Path: path, Err: err}
		}
		return out, nil
	})
}

// CheckEditable says why the section at key couldn't be written, for a command
// to find out before it does anything slow.
func CheckEditable(path, key string) error {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return &ConfigError{Path: path, Err: err}
	}
	if _, err := editSection(data, key, "", map[string]string{"check": "check"}); err != nil {
		return &ConfigError{Path: path, Err: err}
	}
	return nil
}

// writeSection sets the top-level key of the file at path to value, or removes
// it when value is nil.
func writeSection(path, key, comment string, value any) error {
	return rewrite(path, func(data []byte) ([]byte, error) {
		out, err := editSection(data, key, comment, value)
		if err != nil {
			return nil, &ConfigError{Path: path, Err: err}
		}
		return out, nil
	})
}

// rewrite reads the file at path, and replaces it with what edit makes of it,
// while no other process does the same. A nil result leaves the file alone.
func rewrite(path string, edit func([]byte) ([]byte, error)) error {
	fail := func(err error) error { return &ConfigError{Path: path, Err: err} }
	target := resolve(path)
	unlock, err := lock(filepath.Dir(target))
	locked := err == nil
	switch {
	case locked:
		defer unlock()
		_ = os.Remove(target + TempSuffix) // left by a process that was killed
	case errors.Is(err, errCantLock):
		fmt.Fprintf(warnOut, "warning: %v; writing %s without a lock, so don't run two commands that write it at once\n", err, path)
	default:
		return fail(fmt.Errorf("locking the folder: %w", err))
	}
	data, err := os.ReadFile(target)
	if err != nil && !os.IsNotExist(err) {
		return fail(err)
	}
	out, err := edit(data)
	if err != nil || out == nil {
		return err
	}
	if err := replaceFile(target, out, locked); err != nil {
		return fail(err)
	}
	return nil
}

// resolve is the file that path names, through any symlinks, so that writing
// it leaves them links.
func resolve(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	for range 40 { // a link to a file that isn't there yet
		dest, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(path), dest)
		}
		path = dest
	}
	return path
}

// errCantLock is the file system's having no lock for a folder.
var errCantLock = errors.New("this file system can't lock a folder")

// replaceFile writes data beside path and renames it over, so that no reader
// sees half a file. Where that isn't allowed, it writes in place. Without the
// lock, the file beside it has a name no other writer uses.
func replaceFile(path string, data []byte, locked bool) error {
	info, err := os.Stat(path)
	// A read-only file is left to refuse the write, which renaming would not.
	if err == nil && info.Mode().Perm()&0o200 == 0 {
		return os.WriteFile(path, data, 0o644)
	}
	mode := fs.FileMode(0o644)
	if info != nil {
		mode = info.Mode().Perm()
	}
	tmp := path + TempSuffix
	if locked {
		err = nil
	} else {
		tmp, err = uniqueTemp(path)
	}
	if err == nil {
		err = os.WriteFile(tmp, data, 0o644)
	}
	// A new file under the lock keeps what the umask left it.
	if err == nil && (info != nil || !locked) {
		err = os.Chmod(tmp, mode)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		if errors.Is(err, fs.ErrPermission) {
			return os.WriteFile(path, data, 0o644)
		}
	}
	return err
}

// uniqueTemp makes an empty file beside path, under a name of its own.
func uniqueTemp(path string) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*"+TempSuffix)
	if err != nil {
		return "", err
	}
	return f.Name(), f.Close()
}

// topLevel is the top level's keys and values, none in an empty file, if they
// are laid out so that a section's lines can be edited.
func topLevel(data []byte) ([]*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode || top.Style&yaml.FlowStyle != 0 || len(top.Content) > 0 && top.Content[0].Column != 1 {
		return nil, errors.New(`write the top level as "key: value" lines, starting in the first column, then run the command again`)
	}
	return top.Content, nil
}

// editSection is data with the top-level key set to value, or removed when
// value is nil; nil if there is nothing to remove. It edits the section's own
// lines, since re-encoding the file would lose its blank lines, indentation
// and quoting.
func editSection(data []byte, key, comment string, value any) ([]byte, error) {
	root, err := topLevel(data)
	if err != nil {
		return nil, err
	}

	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	start, end := -1, -1 // the section's lines
	for i := 0; i+1 < len(root); i += 2 {
		if root[i].Value != key {
			continue
		}
		next := len(lines)
		if i+2 < len(root) {
			next = root[i+2].Line - 1
		}
		start = root[i].Line - 1
		end = sectionEnd(lines, start, next)
	}

	if start < 0 && value != nil && slices.ContainsFunc(lines, endsDocument) {
		return nil, errors.New(`remove the "..." line at the end, then run the command again`)
	}

	var block string
	if value != nil {
		// The comment goes above a new section; an old one keeps its own.
		head := ""
		if start < 0 {
			head = "# " + comment
		}
		if block, err = encodeSection(key, head, value, eol); err != nil {
			return nil, err
		}
	} else if start < 0 {
		return nil, nil
	} else if start > 0 && strings.TrimRight(lines[start-1], "\r\n") == "# "+comment {
		start--
	}
	if start < 0 {
		start, end = len(lines), len(lines)
	}

	before, after := strings.Join(lines[:start], ""), strings.Join(lines[end:], "")
	// A file without a final newline stays without one.
	if end == len(lines) && len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		block = strings.TrimSuffix(block, eol)
		switch {
		case start == len(lines):
			before += eol
		case block == "":
			before = strings.TrimSuffix(before, eol)
		}
	}
	out := []byte(before + block + after)
	if !onlyChanged(data, out, key, value != nil) {
		return nil, fmt.Errorf(`can't change the %s section without changing the rest of the file: remove any second "---" document, and any YAML alias to something in that section, then run the command again`, key)
	}
	return out, nil
}

func endsDocument(line string) bool {
	rest, ok := strings.CutPrefix(line, "...")
	return ok && (rest == "" || strings.TrimLeft(rest, " \t\r\n") != rest)
}

// sectionEnd is the line after the section starting at start, of those before
// next. Blank lines and comments after it belong to what follows.
func sectionEnd(lines []string, start, next int) int {
	for i := start + 1; i < next; i++ {
		if strings.HasPrefix(lines[i], "---") || endsDocument(lines[i]) {
			next = i
			break
		}
	}
	end := start + 1
	for i := end; i < next; i++ {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "#") {
			end = i + 1
		}
	}
	// A value over several lines may end in some that only look like those.
	whole := fragment(lines[start:next])
	for end < next && !reflect.DeepEqual(fragment(lines[start:end]), whole) {
		end++
	}
	return end
}

// fragment is what lines read as on their own, or why they don't.
func fragment(lines []string) any {
	var v any
	if err := yaml.Unmarshal([]byte(strings.Join(lines, "")), &v); err != nil {
		return err.Error()
	}
	return v
}

func encodeSection(key, comment string, value any, eol string) (string, error) {
	var node yaml.Node
	if err := node.Encode(value); err != nil {
		return "", err
	}
	name := &yaml.Node{Kind: yaml.ScalarNode, Value: key, HeadComment: comment}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{name, &node}}); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return strings.ReplaceAll(buf.String(), "\n", eol), nil
}

// onlyChanged guards the line editing: out must read as data does but for key,
// which it holds only when present.
func onlyChanged(data, out []byte, key string, present bool) bool {
	var was, is map[string]any
	if yaml.Unmarshal(data, &was) != nil || yaml.Unmarshal(out, &is) != nil {
		return false
	}
	_, has := is[key]
	delete(was, key)
	delete(is, key)
	// A file with no keys reads as a nil map.
	return has == present && (len(was) == 0 && len(is) == 0 || reflect.DeepEqual(was, is))
}
