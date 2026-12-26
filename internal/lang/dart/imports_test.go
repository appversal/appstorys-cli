package dart

import "testing"

// An import that doesn't bring AppStorys in under that name isn't enough for the
// calls the CLI writes.
func TestLocateImportNeedsTheNameItself(t *testing.T) {
	const uri = "package:sdk/sdk.dart"
	for src, want := range map[string]bool{
		"import 'package:sdk/sdk.dart';\n":                          true,
		"import \"package:sdk/sdk.dart\" show AppStorys, Other;\n":  true,
		"import 'package:sdk/sdk.dart' hide Other;\n":               true,
		"import 'package:sdk/sdk.dart' as sdk;\n":                   false,
		"import 'package:sdk/sdk.dart' deferred as sdk;\n":          false,
		"import 'package:sdk/sdk.dart' show Other;\n":               false,
		"import 'package:sdk/sdk.dart' hide AppStorys;\n":           false,
		"import 'package:sdk/sdk.dart' as s show AppStorys;\n":      false,
		"export 'package:sdk/sdk.dart';\n":                          false,
		"// import 'package:sdk/sdk.dart';\nimport 'other.dart';\n": false,
	} {
		tree := parse(t, src)
		if _, _, got := LocateImport(tree, []byte(src), uri, "AppStorys"); got != want {
			t.Errorf("present = %v, want %v, for %s", got, want, src)
		}
		tree.Close()
	}
}
