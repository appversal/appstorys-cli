package kotlin

import (
	"testing"

	"github.com/appversal/appstorys-cli/internal/patch"
)

func TestLocateImport(t *testing.T) {
	const want = "import com.sdk.AppStorys"
	for _, tt := range []struct{ name, src, want string }{ // want "" means it's there
		{"by name", "package a\nimport com.sdk.AppStorys\n", ""},
		{"its package", "package a\nimport com.sdk.*\n", ""},
		{"in the package", "package com.sdk\nfun f() {}\n", ""},
		{"under another name", "package a\nimport com.sdk.AppStorys as AS\nfun f() {}\n", "package a\nimport com.sdk.AppStorys as AS\n" + want + "\nfun f() {}\n"},
		{"after the last import", "package a\n\nimport x.Y // why\nimport x.Z\n\nfun f() {}\n", "package a\n\nimport x.Y // why\nimport x.Z\n" + want + "\n\nfun f() {}\n"},
		{"after the package", "// c\npackage a\n\nfun f() {}\n", "// c\npackage a\n\n" + want + "\n\nfun f() {}\n"},
		{"neither", "// c\nfun f() {}\n", "// c\n" + want + "\n\nfun f() {}\n"},
	} {
		tree := parse(t, tt.src)
		at, snippet, present := LocateImport(tree, []byte(tt.src), "com.sdk.AppStorys")
		tree.Close()
		got := ""
		if !present {
			got = string(patch.Insert([]byte(tt.src), at, snippet))
		}
		if got != tt.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.name, got, tt.want)
		}
	}
}
