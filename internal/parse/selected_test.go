package parse

import "testing"

func TestSelected(t *testing.T) {
	for _, tc := range []struct {
		name, file       string
		include, exclude []string
		want             bool
	}{
		{"nothing set", "a/B.kt", nil, nil, true},
		{"in an included folder", "app/src/a/B.kt", []string{"app/src"}, nil, true},
		{"beside it", "app/test/B.kt", []string{"app/src"}, nil, false},
		{"a folder that only starts the same", "app/srcs/B.kt", []string{"app/src"}, nil, false},
		{"a trailing slash", "app/src/B.kt", []string{"./app/src/"}, nil, true},
		{"a glob", "app/src/a/B.kt", []string{"app/src/**/*.kt"}, nil, true},
		{"an excluded folder by name", "app/legacy/a/B.kt", nil, []string{"legacy"}, false},
		{"an excluded folder's contents", "app/legacy/a/B.kt", nil, []string{"**/legacy/**"}, false},
		{"an excluded path", "lib/old/a.dart", nil, []string{"lib/old"}, false},
		{"the same name elsewhere", "app/lib/old/a.dart", nil, []string{"lib/old"}, true},
		{"only at the root", "a/lib/b.dart", nil, []string{"/lib"}, true},
		{"by extension", "lib/a.g.dart", nil, []string{"*.g.dart"}, false},
		{"exclude wins", "app/src/old/B.kt", []string{"app/src"}, []string{"app/src/old"}, false},
		{"beside the app", "../Modules/Sources/A.swift", nil, []string{"**/Modules"}, false},
	} {
		if got := Selected(tc.file, tc.include, tc.exclude); got != tc.want {
			t.Errorf("%s: Selected(%q, %q, %q) = %v", tc.name, tc.file, tc.include, tc.exclude, got)
		}
	}
}
