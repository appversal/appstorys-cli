package cli

import (
	"slices"
	"testing"
)

// An unsigned app has no application identifier, so the SDK's keychain calls
// fail when it launches: the build must be signed ad hoc, which needs no
// certificate, team or profile.
func TestSimulatorBuildIsSignedAdHoc(t *testing.T) {
	args := simulatorBuildArgs([]string{"-project", "A.xcodeproj"}, "A", "/derived")
	// A team or profile set in the project can't be used with it.
	for _, want := range []string{"CODE_SIGN_IDENTITY=-", "CODE_SIGN_STYLE=Manual", "DEVELOPMENT_TEAM=", "PROVISIONING_PROFILE_SPECIFIER="} {
		if !slices.Contains(args, want) {
			t.Errorf("the build isn't signed ad hoc, no %s: %v", want, args)
		}
	}
	for _, not := range []string{"CODE_SIGNING_ALLOWED=NO", "CODE_SIGNING_REQUIRED=NO"} {
		if slices.Contains(args, not) {
			t.Errorf("%s turns signing off: %v", not, args)
		}
	}
	for _, want := range []string{"generic/platform=iOS Simulator", "A.xcodeproj", "/derived", "build"} {
		if !slices.Contains(args, want) {
			t.Errorf("no %q in %v", want, args)
		}
	}
}
