package cli

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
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

// rnImporters knows which files import which, resolved as findUnused does.
type rnImporters struct {
	x        *rnIndex
	of       map[string][]string // file → the files that import it
	resolved map[string][]string // importer and path → the files it can mean
	varied   map[string]bool     // stems with a file for one platform only
	deps     map[string]string
	byLabel  map[string][]string
	guesses  map[string][]string // path the CLI can't resolve → the files it could mean
	aliases  []rnAlias           // the index's own; see aim
	several  []rnGuess           // the guessed paths that can still mean more than one file
}

// rnGuess is a path that fits several files, and where the index's alias for it is.
type rnGuess struct {
	spec  string
	alias int
	stems []string
}

func newRNImporters(x *rnIndex, files []string, deps map[string]string) *rnImporters {
	r := &rnImporters{
		x: x, deps: deps, aliases: x.aliases,
		of: map[string][]string{}, resolved: map[string][]string{}, varied: map[string]bool{}, byLabel: map[string][]string{}, guesses: map[string][]string{},
	}
	for _, f := range files {
		r.byLabel[fileLabel(f)] = append(r.byLabel[fileLabel(f)], f)
		if len(rnPlatforms(f)) == 1 {
			r.varied[rnStem(f)] = true
		}
	}
	for i, specs := range x.importsOf(files) {
		seen := map[string]bool{}
		for _, spec := range specs {
			for _, f := range r.resolve(files[i], spec) {
				if !seen[f] {
					seen[f] = true
					r.of[f] = append(r.of[f], files[i])
				}
			}
		}
	}
	return r
}

// resolve lists the files spec can mean when imported from from: one for each
// platform, or, when the CLI can't resolve it, those it could be by its end.
func (r *rnImporters) resolve(from, spec string) []string {
	if known, ok := r.guesses[spec]; ok { // not through the index, which reads it as one file
		return known
	}
	key := from + "\x00" + spec
	if known, ok := r.resolved[key]; ok {
		return known
	}
	var out []string
	for _, platform := range rnPlatforms(from) {
		if len(out) > 0 && !r.varied[rnStem(out[0])] {
			break // the same file on both
		}
		r.x.platform = platform
		if f := r.x.file(from, spec); f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		out = r.guess(spec)
	}
	r.resolved[key] = out
	return out
}

// guess lists the app's files that end like spec, such as a path under an alias
// that only Babel's config declares. A relative path or a dependency has none.
func (r *rnImporters) guess(spec string) []string {
	name, _ := splitPackage(spec)
	if _, workspace := r.x.workspace[name]; strings.HasPrefix(spec, ".") || r.deps[name] != "" && !workspace {
		return nil
	}
	parts := strings.Split(strings.TrimSuffix(rnSourceExt.ReplaceAllString(spec, ""), "/index"), "/")
	for i := range parts {
		parts[i] = strings.TrimLeft(parts[i], "@~#$")
	}
	var best []string
	most := 0
	for _, f := range r.byLabel[parts[len(parts)-1]] {
		dirs := strings.Split(strings.TrimSuffix(rnStem(f), "/index"), "/")
		same := 1
		for same < len(parts) && same < len(dirs) && parts[len(parts)-1-same] == dirs[len(dirs)-1-same] {
			same++
		}
		if same > most {
			best, most = nil, same
		}
		if same == most {
			best = append(best, f)
		}
	}
	r.guesses[spec] = best
	return best
}

// aim makes the index read each guessed path as one of the files it could mean,
// from those that lead to what is looked for, if any do. eachReading goes through
// the rest. A nil from leaves the index as it was.
func (r *rnImporters) aim(from map[string]map[string]bool) {
	r.x.aliases, r.several = slices.Clone(r.aliases), nil
	for _, spec := range slices.Sorted(maps.Keys(r.guesses)) {
		files := r.guesses[spec]
		if len(files) == 0 {
			continue
		}
		r.forget(spec)
		if from == nil {
			continue
		}
		var stems []string
		for _, f := range files {
			if stem := rnStem(f); len(from[f]) > 0 && !slices.Contains(stems, stem) {
				stems = append(stems, stem)
			}
		}
		if len(stems) == 0 {
			stems = []string{rnStem(files[0])}
		}
		if len(stems) > 1 {
			r.several = append(r.several, rnGuess{spec, len(r.x.aliases), stems})
		}
		r.x.aliases = append(r.x.aliases, rnAlias{prefix: spec, exact: true, targets: stems[:1]})
	}
}

func (r *rnImporters) forget(spec string) {
	delete(r.x.resolved, "ios\x00"+spec)
	delete(r.x.resolved, "android\x00"+spec)
}

// eachReading calls read once for each platform that loads file and, when read
// comes across paths that fit several files, for each choice of those.
func (r *rnImporters) eachReading(file string, read func()) {
	for _, platform := range rnPlatforms(file) {
		r.x.platform = platform
		r.eachChoice(nil, read)
	}
}

// eachChoice settles one path at a time. Reading again with a path's first file
// is harmless, and finds the paths that come after it.
func (r *rnImporters) eachChoice(settled []string, read func()) {
	for _, g := range r.several {
		if !slices.Contains(settled, g.spec) {
			r.forget(g.spec)
		}
	}
	read()
	for _, g := range r.several {
		if _, met := r.x.resolved[r.x.platform+"\x00"+g.spec]; !met || slices.Contains(settled, g.spec) {
			continue
		}
		for _, stem := range g.stems {
			r.choose(g, stem)
			r.eachChoice(append(settled, g.spec), read)
		}
		r.choose(g, g.stems[0])
		return
	}
}

func (r *rnImporters) choose(g rnGuess, stem string) {
	r.forget(g.spec)
	r.x.aliases[g.alias].targets = []string{stem}
}
