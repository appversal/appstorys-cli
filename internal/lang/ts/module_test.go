package ts

import "testing"

func module(t *testing.T, src string) *Module {
	t.Helper()
	tree := parse(t, src)
	t.Cleanup(tree.Close)
	return NewModule(tree, []byte(src), "src/App.tsx")
}

func TestModuleImportsAndExports(t *testing.T) {
	m := module(t, `
import React, { useEffect as onMount, type FC } from 'react';
import * as Geo from '#/geolocation';
import type { Props } from './types';
const Legacy = require('./legacy');
export { HomeScreen as Home } from './home';
export * from './events';
export const NAME = 'x';
export default function App() { return null; }
`)
	for local, want := range map[string]ImportRef{
		"React":   {Spec: "react", Name: "default"},
		"onMount": {Spec: "react", Name: "useEffect"},
		"FC":      {Spec: "react", Name: "FC", Type: true},
		"Geo":     {Spec: "#/geolocation", Name: "*"},
		"Props":   {Spec: "./types", Name: "Props", Type: true},
	} {
		if got := m.Imports[local]; got != want {
			t.Errorf("import %s = %+v, want %+v", local, got, want)
		}
	}
	if e := m.Exports["Home"]; e.From == nil || e.From.Spec != "./home" || e.From.Name != "HomeScreen" {
		t.Errorf("Home export = %+v, want HomeScreen from ./home", e)
	}
	if len(m.StarExports) != 1 || m.StarExports[0] != "./events" {
		t.Errorf("star exports = %v, want ./events", m.StarExports)
	}
	for _, name := range []string{"NAME", "default"} {
		if _, ok := m.Exports[name]; !ok {
			t.Errorf("%s isn't exported", name)
		}
	}
}

func apply(src string, edits ...Insertion) string {
	for len(edits) > 0 { // last position first; at one position, the later edit goes after
		i := 0
		for j := range edits {
			if edits[j].At >= edits[i].At {
				i = j
			}
		}
		src = src[:edits[i].At] + edits[i].Text + src[edits[i].At:]
		edits = append(edits[:i:i], edits[i+1:]...)
	}
	return src
}

func TestNamedImport(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"merges":         {"import { a } from 'pkg';\n", "import { a, X } from 'pkg';\n"},
		"after the last": {"import a from \"a\"\nimport b from \"b\"\n\nrun()\n", "import a from \"a\"\nimport b from \"b\"\nimport { X } from \"pkg\"\n\nrun()\n"},
		"not into types": {"import type { a } from 'pkg';\n", "import type { a } from 'pkg';\nimport { X } from 'pkg';\n"},
	} {
		t.Run(name, func(t *testing.T) {
			ins, present := module(t, tc.src).NamedImport("pkg", "X")
			if present {
				t.Fatal("reported as already imported")
			}
			if got := apply(tc.src, ins); got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
	if _, present := module(t, "import { X } from 'pkg';").NamedImport("pkg", "X"); !present {
		t.Error("an existing import wasn't seen")
	}
}
