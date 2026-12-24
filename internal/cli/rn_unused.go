package cli

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

// findUnused lists the files nothing the app loads refers to, starting from
// root and everything else that can start the app. It errs towards used: a file
// is unused only when no import the CLI can't resolve could mean it either.
func (x *rnIndex) findUnused(files []string, root string) map[string]bool {
	byStem := map[string][]string{}  // "src/home" → its .tsx, .ios.tsx, ... variants
	byLabel := map[string][]string{} // what an import of the file would end in
	byDir := map[string][]string{}
	for _, f := range files {
		stem := rnStem(f)
		byStem[stem] = append(byStem[stem], f)
		label := path.Base(stem)
		if label == "index" {
			label = path.Base(path.Dir(f))
		}
		byLabel[label] = append(byLabel[label], f)
		byDir[path.Dir(f)] = append(byDir[path.Dir(f)], f)
	}

	used := map[string]bool{}
	var next []string
	use := func(f string) {
		if f == "" || strings.Contains(f, "node_modules/") {
			return
		}
		variants := byStem[rnStem(f)]
		if len(variants) == 0 {
			variants = []string{f} // in another package of the workspace
		}
		for _, v := range variants {
			if !used[v] {
				used[v] = true
				next = append(next, v)
			}
		}
	}
	unresolved := map[string]bool{}
	follow := func(from, spec string) {
		if f := x.file(from, spec); f != "" {
			use(f)
			return
		}
		if strings.HasPrefix(spec, ".") { // require.context('./screens')
			dir := path.Join(path.Dir(from), spec)
			for d, in := range byDir {
				if d == dir || strings.HasPrefix(d, dir+"/") {
					for _, f := range in {
						use(f)
					}
				}
			}
		}
		label := strings.TrimLeft(path.Base(rnSourceExt.ReplaceAllString(spec, "")), "@~#$")
		if !unresolved[label] {
			unresolved[label] = true
			for _, f := range byLabel[label] {
				use(f)
			}
		}
	}

	use(root)
	expoDir := x.expoRouterDir(files)
	for _, f := range files {
		if !strings.Contains(f, "/") || expoDir != "" && strings.HasPrefix(f, expoDir+"/") {
			use(f)
		}
	}
	for _, m := range x.modulesWith(files, []string{"AppRegistry", "registerRootComponent"}) {
		use(m.File)
	}
	// Module federation: what this bundle exposes, other bundles load.
	for _, name := range []string{"rspack.config", "webpack.config"} {
		for _, ext := range []string{".js", ".mjs", ".cjs", ".ts", ".mts"} {
			data, err := os.ReadFile(filepath.Join(x.root, name+ext))
			if err != nil {
				continue
			}
			for _, s := range rnRelativeString.FindAllSubmatch(data, -1) {
				if f := x.file(name+ext, string(s[1])); f != "" {
					use(f)
				}
			}
		}
	}

	for len(next) > 0 {
		batch := next
		next = nil
		for i, specs := range x.importsOf(batch) {
			for _, spec := range specs {
				follow(batch[i], spec)
			}
		}
	}

	unused := map[string]bool{}
	for _, f := range files {
		if !used[f] {
			unused[f] = true
		}
	}
	return unused
}

// rnStem is f without its extension and platform or build variant.
func rnStem(f string) string {
	dir, base := path.Split(f)
	if i := strings.Index(base, "."); i > 0 {
		base = base[:i]
	}
	return dir + base
}

var (
	rnImport = regexp.MustCompile(`(?:\bfrom|\bimport|\b(?:import|require(?:\.\w+)?)\s*(?:<[^;]*?>)?\s*\()\s*(?:/\*[\s\S]*?\*/\s*)*['"` + "`" + `]([^'"` + "`" + `\n]+)['"` + "`" + `]`)

	rnRelativeString = regexp.MustCompile(`['"](\.{1,2}/[^'"\n]+)['"]`)
)

// importsOf reads the modules each of files loads. It reads text rather than
// syntax: it has to cover the whole app, and a match in a comment only makes a
// file count as used.
func (x *rnIndex) importsOf(files []string) [][]string {
	out := make([][]string, len(files))
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				data, err := os.ReadFile(filepath.Join(x.root, filepath.FromSlash(files[i])))
				if err != nil {
					continue
				}
				for _, s := range rnImport.FindAllSubmatch(data, -1) {
					out[i] = append(out[i], string(s[1]))
				}
			}
		}()
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	return out
}
