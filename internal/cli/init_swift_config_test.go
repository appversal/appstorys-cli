package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// The minimal SwiftUI app that builds in Xcode as it is: one application
// target, a generated Info.plist, no xcconfig.
const xcodeprojBuildable = "../../testdata/fixtures/ios/xcodeproj-buildable"

// The same app after `init --apply` of version 1.0.1, which wired the key
// through AppStorys.xcconfig and AppStorys-Info.plist. It is what that version
// wrote, so don't edit it.
const xcodeprojKeyFile = "../../testdata/fixtures/ios/xcodeproj-keyfile-v1.0.1"

// keyFileApp is a repository with xcodeprojKeyFile in it.
func keyFileApp(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojKeyFile, root)
	gitInitCommit(t, root)
	return root
}

// An app an earlier version wired keeps working as it is: nothing is proposed,
// and the steps are still those of its key file.
func TestInitLeavesAnEarlierKeyFileAlone(t *testing.T) {
	root := keyFileApp(t)
	out := runRootCmd(t, root, "init", "--apply")
	inOrder(t, out, "nothing to add", "AppStorys.xcconfig", "init.key_confirmed: true")
	if strings.Contains(out, "YOUR_API_KEY") {
		t.Errorf("speaks of a placeholder the app doesn't have:\n%s", out)
	}
	if changed := changedFiles(t, root); changed != "" {
		t.Errorf("changed:\n%s", changed)
	}
}
