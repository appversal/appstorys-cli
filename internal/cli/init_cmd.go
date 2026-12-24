package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/patch"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

func newInitCmd() *cobra.Command {
	var apply, build bool

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Add the AppStorys dependency and init call for the detected platform",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			supported, err := detectSupported(app, nil)
			if err != nil {
				return err
			}

			var suggestions []suggest.Suggestion
			var manualNotes []string
			ios := false
			sdkVersion := ""
			for _, info := range supported {
				switch info.Platform {
				case project.Android:
					sites, err := scanPlatform(app, info)
					if err != nil {
						return err
					}
					classes, err := allKotlinClasses(app)
					if err != nil {
						return err
					}
					s, err := planInitAndroid(app, sites, classes)
					if err != nil {
						return err
					}
					if len(s) > 0 {
						manualNotes = append(manualNotes, "Android: confirm a navigateToScreen lambda is set (an unset one crashes on first deep-link click), and check the Gradle edits landed correctly if any repositories/dependencies/android block wasn't found automatically.")
					}
					suggestions = append(suggestions, s...)
				case project.ReactNative:
					sites, err := scanPlatform(app, info)
					if err != nil {
						return err
					}
					s, err := planInitReactNative(app, sites)
					if err != nil {
						return err
					}
					for _, sg := range s {
						if len(sg.Requires) > 0 {
							manualNotes = append(manualNotes, "React Native: "+strings.Join(sg.Requires, "; ")+".")
						}
					}
					suggestions = append(suggestions, s...)
				case project.Flutter:
					sites, err := scanPlatform(app, info)
					if err != nil {
						return err
					}
					s, err := planInitFlutter(app, sites)
					if err != nil {
						return err
					}
					// The init call carries the steps left to the developer: the
					// dependency when the app lacks it, desugaring, and the
					// values the call reads.
					for _, sg := range s {
						if len(sg.Requires) > 0 {
							manualNotes = append(manualNotes, "Flutter: "+strings.Join(sg.Requires, "; ")+".")
						}
					}
					suggestions = append(suggestions, s...)
				case project.IOS:
					ios = true
					sites, err := scanPlatform(app, info)
					if err != nil {
						return err
					}
					s, err := planInitSwift(app, sites)
					if err != nil {
						return err
					}
					deps, err := planInitSwiftDependency(app)
					if err != nil {
						return err
					}
					config, err := planInitSwiftConfig(app, len(s) > 0)
					if err != nil {
						return err
					}
					sdkVersion = deps.Version
					suggestions = append(suggestions, s...)
					suggestions = append(suggestions, deps.Suggestions...)
					suggestions = append(suggestions, config.Suggestions...)
					if len(s) > 0 || len(deps.Suggestions) > 0 || deps.Manual {
						note := iosManualSteps
						if config.Xcconfig != "" {
							// The CLI wired the build settings; what is left is the
							// key itself, which it never chooses, reads or stores.
							note = fmt.Sprintf(iosPasteKeyStep, config.Xcconfig, iosKeySetting)
						}
						for _, step := range config.Steps {
							note += "; " + step
						}
						if deps.Manual {
							if deps.XcodeProject {
								note += "; " + fmt.Sprintf(iosXcodeManualSteps, appStorysPackageURL, deps.ManualWhy)
							} else {
								note += "; " + fmt.Sprintf(iosSPMManualSteps, appStorysPackageURL, deps.Version)
							}
						}
						if deps.OtherAppTargets > 0 {
							note += "; " + fmt.Sprintf(iosOtherTargetsSteps, deps.OtherAppTargets)
						}
						manualNotes = append(manualNotes, "iOS: "+note+".")
					}
				default:
					return &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(
						"init doesn't support %s yet (android, react-native, flutter and ios are implemented so far)", info.Platform)}
				}
			}

			if len(suggestions) == 0 {
				fmt.Fprintln(app.Out, "An AppStorys init call already exists; nothing to add. Run `doctor` to check it's in the right place.")
				// The CLI may still have work it cannot do for the developer, and
				// saying nothing would leave them with a project that does not
				// build.
				for _, note := range manualNotes {
					fmt.Fprintln(app.Out, "Still needed manually —", note)
				}
				return nil
			}

			if !apply {
				shown := map[string]bool{}
				for _, s := range suggestions {
					original, exists := readTarget(app.Root, s.File)
					// Suggestions sharing an ID are one edit in several places.
					var edits []patch.Edit
					for _, o := range suggestions {
						if s.ID != "" && o.ID == s.ID && o.File == s.File {
							edits = append(edits, toEdit(o, false))
						}
					}
					if exists && len(edits) > 1 {
						if key := s.ID + s.File; !shown[key] {
							shown[key] = true
							fmt.Fprintf(app.Out, "# %s\n%s\n", s.Reason, patch.RenderMany(s.File, edits, original))
						}
						continue
					}
					fmt.Fprintf(app.Out, "# %s\n", s.Reason)
					fmt.Fprint(app.Out, patch.Render(toEdit(s, !exists), original))
					fmt.Fprintln(app.Out)
				}
				// A diff on its own reads as a prompt — a developer answers it,
				// the shell answers back, and nothing is written. Say what to do.
				fmt.Fprintln(app.Out, "Nothing was written. Run `appstorys-cli init --apply` to write this (needs a git repo with a clean tree).")
				for _, note := range manualNotes {
					fmt.Fprintln(app.Out, "Still needed manually —", note)
				}
				return nil
			}

			clean, err := patch.GitClean(app.Root)
			if err != nil {
				return &CLIError{Code: ExitRefused, Err: fmt.Errorf("checking git status: %w", err)}
			}
			if !clean {
				return &CLIError{Code: ExitRefused, Err: fmt.Errorf("git working tree is not clean; commit or stash before --apply")}
			}
			if err := applySuggestions(app.Root, suggestions); err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "Applied %d change(s).\n", len(suggestions))
			if ios {
				// The report lists what is still the developer's.
				return finishApply(app, "init", suggestions, manualNotes, sdkVersion, build)
			}
			for _, note := range manualNotes {
				fmt.Fprintln(app.Out, "Still needed manually —", note)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&apply, "apply", false, "write the changes (requires a clean git tree)")
	cmd.Flags().BoolVar(&build, "build", false, "with --apply on iOS: compile the app for the iOS Simulator afterwards and report the result (needs macOS with Xcode; xcodebuild may download the project's Swift packages)")
	return cmd
}
