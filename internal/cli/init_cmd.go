package cli

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/patch"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

func newInitCmd() *cobra.Command {
	var apply bool
	var after check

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

			ios := slices.ContainsFunc(supported, func(i project.ProjectInfo) bool { return i.Platform == project.IOS })
			if err := after.usable("init", apply, ios); err != nil {
				return err
			}

			plan, err := planInit(app, supported)
			if err != nil {
				return err
			}
			suggestions, manualNotes := plan.Changes, plan.Notes

			if len(suggestions) == 0 {
				if plan.ByHand {
					fmt.Fprintln(app.Out, "Nothing was added: the CLI can't write the init call here.")
				} else {
					fmt.Fprintln(app.Out, "An AppStorys init call already exists; nothing to add. Run `doctor` to check it's in the right place.")
				}
				// The CLI may still have work it cannot do for the developer, and
				// saying nothing would leave them with a project that does not
				// build.
				for _, note := range manualNotes {
					fmt.Fprintln(app.Out, "Still needed manually —", note)
				}
				return after.withoutChanges(app, apply, ios)
			}

			if !apply {
				writeInitDiff(app, suggestions)
				// A diff on its own reads as a prompt — a developer answers it,
				// the shell answers back, and nothing is written. Say what to do.
				fmt.Fprintln(app.Out, "Nothing was written. Run `appstorys-cli init --apply` to write this (needs a git repo with a clean tree).")
				for _, note := range manualNotes {
					fmt.Fprintln(app.Out, "Still needed manually —", note)
				}
				return nil
			}

			if err := checkCleanTree(app); err != nil {
				return err
			}
			if err := applySuggestions(app.Root, suggestions); err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "Applied %d change(s).\n", len(suggestions))
			if plan.IOS {
				// The report lists what is still the developer's.
				return finishApply(app, "init", suggestions, manualNotes, plan.Version, after)
			}
			for _, note := range manualNotes {
				fmt.Fprintln(app.Out, "Still needed manually —", note)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&apply, "apply", false, "write the changes (requires a clean git tree)")
	after.flags(cmd)
	return cmd
}

// configFiles are the config file this run uses, and the temporary that a
// killed write of it can leave beside it, as paths from app.Root.
func configFiles(app *App) (cfg, temp string) {
	rel, err := filepath.Rel(realPath(app.Root), realPath(config.Path(app.Root, app.ConfigPath)))
	if err != nil {
		return "", "" // on another drive, so not in the repo
	}
	cfg = filepath.ToSlash(rel)
	return cfg, cfg + config.TempSuffix
}

// realPath is path made absolute and through any symlinks, as git sees it. Its
// last part need not exist.
func realPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(dir, filepath.Base(abs))
	}
	return abs
}

// checkCleanTree refuses --apply over uncommitted work. A changed config, such
// as a saved sweep decision, isn't any: --apply never writes that file.
func checkCleanTree(app *App) error {
	cfg, temp := configFiles(app)
	clean, err := patch.GitClean(app.Root, cfg, temp)
	if err != nil {
		return &CLIError{Code: ExitRefused, Err: fmt.Errorf("checking git status: %w", err)}
	}
	if !clean {
		what := "the git working tree"
		if file := fileInTheWay(app.Root, cfg, temp); file != "" {
			what = file
		}
		fine := ""
		if cfg != "" {
			fine = " (a changed " + cfg + " is fine)"
		}
		return &CLIError{Code: ExitRefused, Err: fmt.Errorf("%s has uncommitted changes: commit first, then run --apply again%s", what, fine)}
	}
	// Dirty without the config let through means the config changed.
	if clean, err := patch.GitClean(app.Root, temp); err == nil && !clean {
		fmt.Fprintf(app.ErrOut, "%s has uncommitted changes\n", cfg)
	}
	return nil
}

// fileInTheWay is the first file, from root, that keeps patch.GitClean from
// finding root clean with ignore let through, or "" if git can't say.
func fileInTheWay(root string, ignore ...string) string {
	git := func(args ...string) string {
		out, _ := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
		return string(out)
	}
	prefix := "/" + strings.TrimSpace(git("rev-parse", "--show-prefix"))
	entries := strings.Split(git("status", "--porcelain", "-z", "--untracked-files=all"), "\x00")
	var files []string
	for i := 0; i < len(entries); i++ {
		if len(entries[i]) < 4 {
			continue
		}
		// Status names files from the top of the repo, which may be above root.
		file, err := filepath.Rel(prefix, "/"+entries[i][3:])
		if err != nil {
			return ""
		}
		file = filepath.ToSlash(file)
		if strings.ContainsAny(entries[i][:2], "RC") {
			return file // moved: ignoring it wouldn't help
		}
		if !slices.Contains(ignore, file) {
			files = append(files, file)
		}
	}
	for i, file := range files { // the first is it, unless it's one that never counts
		others := slices.Concat(ignore, files[:i], files[i+1:])
		if clean, err := patch.GitClean(root, others...); err == nil && !clean {
			return file
		}
	}
	return ""
}

// initPlan is what init would do to a project.
type initPlan struct {
	Changes []suggest.Suggestion
	Notes   []string // what is left to the developer
	IOS     bool
	Version string // the iOS SDK's
	ByHand  bool   // the init call is missing, and the developer's to write
}

// planInit plans init for every platform the project has. It's shared by `init`
// and `setup`.
func planInit(app *App, supported []project.ProjectInfo) (initPlan, error) {
	var suggestions []suggest.Suggestion
	var manualNotes []string
	ios := false
	sdkVersion := ""
	byHand := false
	for _, info := range supported {
		before := len(suggestions)
		read, err := scanPlatform(app, info)
		if err != nil {
			return initPlan{}, err
		}
		// A call the CLI can't read is one all the same: no second is added.
		unread, err := unreadInit(app, info.Platform, read)
		if err != nil {
			return initPlan{}, err
		}
		sites := read
		if unread != nil {
			sites = append(slices.Clone(read), unread.site())
		}
		older, step := "", ""
		switch info.Platform {
		case project.Android:
			classes, err := allKotlinClasses(app)
			if err != nil {
				return initPlan{}, err
			}
			if older, err = olderAndroidInit(app, read, unread); err != nil {
				return initPlan{}, err
			}
			var s []suggest.Suggestion
			if s, step, err = planInitAndroid(app, sites, classes, older != ""); err != nil {
				return initPlan{}, err
			}
			if older != "" {
				manualNotes = append(manualNotes, "Android: the init call at "+older+" "+olderAndroidCall+": pass it a single API key instead, as in `AppStorys.initialize(token = ...)`, then run init again.")
			}
			if step != "" {
				byHand = true
				manualNotes = append(manualNotes, step+".")
			}
			if len(s) > 0 {
				manualNotes = append(manualNotes, "Android: confirm a navigateToScreen lambda is set (an unset one crashes on first deep-link click), and check the Gradle edits landed correctly if any repositories/dependencies/android block wasn't found automatically.")
			}
			if step != "" || slices.ContainsFunc(s, func(s suggest.Suggestion) bool { return strings.Contains(s.Snippet, "AppStorys.initialize(") }) {
				manualNotes = append(manualNotes, androidUserIDNote(app.Config.Init))
			}
			suggestions = append(suggestions, s...)
		case project.ReactNative:
			s, err := planInitReactNative(app, sites)
			if err != nil {
				return initPlan{}, err
			}
			for _, sg := range s {
				if len(sg.Requires) > 0 {
					manualNotes = append(manualNotes, "React Native: "+strings.Join(sg.Requires, "; ")+".")
				}
			}
			suggestions = append(suggestions, s...)
		case project.Flutter:
			s, err := planInitFlutter(app, sites)
			if err != nil {
				return initPlan{}, err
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
			s, err := planInitSwift(app, sites)
			if err != nil {
				return initPlan{}, err
			}
			deps, err := planInitSwiftDependency(app)
			if err != nil {
				return initPlan{}, err
			}
			sm, err := symbols.LoadPlatform(string(project.IOS))
			if err != nil {
				return initPlan{}, err
			}
			dep, err := sdkDependencyCheck(app, project.IOS, sm)
			if err != nil {
				return initPlan{}, err
			}
			if dep.Status == CheckWarn {
				manualNotes = append(manualNotes, "iOS: "+dep.Reason+": "+dep.Manual+".")
			}
			config, err := planInitSwiftConfig(app, len(s) > 0)
			if err != nil {
				return initPlan{}, err
			}
			sdkVersion = deps.Version
			suggestions = append(suggestions, s...)
			suggestions = append(suggestions, deps.Suggestions...)
			suggestions = append(suggestions, config.Suggestions...)
			// The key comes first: without it the app builds and does
			// nothing. Every run says so until the developer confirms it.
			var steps []string
			switch {
			case len(s) == 0:
				key, err := iosKeyReminder(app, read)
				if err != nil {
					return initPlan{}, err
				}
				if key != "" {
					steps = append(steps, key)
				}
			case config.Xcconfig != "":
				// The CLI wired the build settings; what is left is the
				// key itself, which it never chooses, reads or stores.
				steps = append(steps, fmt.Sprintf(iosPasteKeyStep, config.Xcconfig, iosKeySetting))
			case app.Config.Init.TokenExpr != "":
				steps = append(steps, iosTokenExprStep)
			case deps.XcodeGen:
				steps = append(steps, xcodeGenKeyStep)
			default:
				steps = append(steps, iosManualSteps)
			}
			if len(s) > 0 && app.Config.Init.UserIDExpr == "" {
				steps = append(steps, iosUserIDStep)
			}
			steps = append(steps, config.Steps...)
			if deps.Manual {
				switch {
				case deps.Tuist:
					steps = append(steps, tuistSteps(deps.Version))
				case deps.XcodeGen:
					steps = append(steps, xcodeGenSteps(deps.Version)+" (the CLI left the file alone: "+deps.ManualWhy+")")
				case deps.XcodeProject:
					steps = append(steps, fmt.Sprintf(iosXcodeManualSteps, appStorysPackageURL, deps.ManualWhy))
				default:
					steps = append(steps, fmt.Sprintf(iosSPMManualSteps, appStorysPackageURL, deps.Version))
				}
			}
			if deps.XcodeGen && len(deps.Suggestions) > 0 {
				steps = append(steps, xcodeGenGenerate)
			}
			if deps.OtherAppTargets > 0 && (len(s) > 0 || len(deps.Suggestions) > 0 || deps.Manual) {
				steps = append(steps, fmt.Sprintf(iosOtherTargetsSteps, deps.OtherAppTargets))
			}
			if len(steps) > 0 {
				manualNotes = append(manualNotes, "iOS: "+strings.Join(steps, "; ")+".")
			}
		default:
			return initPlan{}, &CLIError{Code: ExitProjectUnsupported, Err: fmt.Errorf(
				"init doesn't support %s yet (android, react-native, flutter and ios are implemented so far)", info.Platform)}
		}
		if unread != nil && older == "" {
			manualNotes = append(manualNotes, "the app has an init call that the CLI can't read, at "+unread.place()+", so none is added: check that it is the only one, and that its arguments fit the SDK's version ("+notTheApps+").")
		}
		adding := step != "" || slices.ContainsFunc(suggestions[before:], func(s suggest.Suggestion) bool { return strings.Contains(s.Snippet, "AppStorys.initialize(") })
		notes, err := legacyNotes(app, info.Platform, adding)
		if err != nil {
			return initPlan{}, err
		}
		manualNotes = append(manualNotes, notes...)
	}
	return initPlan{Changes: suggestions, Notes: manualNotes, IOS: ios, Version: sdkVersion, ByHand: byHand}, nil
}

func writeInitDiff(app *App, suggestions []suggest.Suggestion) {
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
				fmt.Fprintf(app.Out, "# %s\n%s\n", s.Reason, renderDiff(app, s.File, edits, original))
			}
			continue
		}
		fmt.Fprintf(app.Out, "# %s\n", s.Reason)
		fmt.Fprint(app.Out, renderDiff(app, s.File, []patch.Edit{toEdit(s, !exists)}, original))
		fmt.Fprintln(app.Out)
	}
}
