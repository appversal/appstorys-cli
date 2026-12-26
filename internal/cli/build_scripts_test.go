package cli

import (
	"strings"
	"testing"
	"time"
)

// A script the CLI can't read to its end may do anything.
func TestAScriptThatRefersToItself(t *testing.T) {
	for name, script := range map[string]string{
		"once":           "X='sh -c \"$X\"'\nsh -c \"$X\"",
		"many times":     "X='" + strings.Repeat("sh -c \"$X\"; ", 50) + "'\nsh -c \"$X\"",
		"nested outputs": strings.Repeat("echo $(", 5000) + "true" + strings.Repeat(")", 5000),
		"growing values": "A=" + strings.Repeat("x", 100) + "\n" + growing(60) + "echo done",
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			harmless := harmlessScript(script)
			if harmless != (name == "growing values") {
				t.Errorf("harmless = %v", harmless)
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("took %v", d)
			}
		})
	}
	if !harmlessScript("sh -c 'sh -c \"swiftlint; echo $A\"'\necho $(echo $(uname))") {
		t.Error("a script a few levels deep isn't read")
	}
}

// growing sets n variables, each twice as long as the one before.
func growing(n int) string {
	var b strings.Builder
	last := "A"
	for i := 0; i < n; i++ {
		next := "A" + strings.Repeat("B", i+1)
		b.WriteString(next + "=\"$" + last + "$" + last + "\"\n")
		last = next
	}
	return b.String()
}

func TestAHugeScriptIsNotRead(t *testing.T) {
	phase := func(script string) string {
		return "objects = {\nP = {isa = PBXShellScriptBuildPhase; shellPath = /bin/sh; shellScript = \"" + script + "\"; };\nT = {isa = PBXNativeTarget; buildPhases = (P, ); };\n};"
	}
	if scriptsMayAddEntry(phase("echo hi"), "T") {
		t.Fatal("a harmless phase isn't seen as one")
	}
	start := time.Now()
	if !scriptsMayAddEntry(phase("echo "+strings.Repeat("x", 1<<20)), "T") {
		t.Error("a script of 1 MB is called harmless")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

// A line the preprocessor reads can bring the entry in, and whether it runs may
// be set in an xcconfig, which the CLI doesn't open.
func TestAPlistForThePreprocessor(t *testing.T) {
	for name, tc := range map[string]struct {
		plist string
		want  plistEntry
	}{
		"an include":        {strings.Replace(plistEmpty, "<dict>", "<dict>\n#include \"Keys.h\"\n", 1), plistUnread},
		"an indented one":   {strings.Replace(plistEmpty, "<dict>", "<dict>\n\t#include \"Keys.h\"\n", 1), plistUnread},
		"the entry as well": {strings.Replace(plistFilled, "<dict>", "<dict>\n#include \"Keys.h\"\n", 1), plistHas},
		"a # in a value":    {strings.Replace(plistEmpty, ">x<", ">a #1<", 1), plistMissing},
	} {
		root := writeFiles(t, map[string]string{"Info.plist": tc.plist})
		if got := infoPlistEntry(root, "A.xcodeproj/project.pbxproj", "Info.plist"); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
