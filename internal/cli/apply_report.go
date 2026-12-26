package cli

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// applyReport is what `--apply` prints once it has written the changes: what
// was installed and configured, every file changed, the screens it tracks and
// under which names, what is still the developer's, and whether the app
// compiled. The developer reviews this and `git diff`, and approves.
type applyReport struct {
	Command string // "init" or "integrate"
	Changes []suggest.Suggestion
	Manual  []string
	Build   *buildResult // nil when no build was asked for
	Run     *runResult   // nil when no run was asked for
	// Elsewhere is true for an app the CLI can't build.
	Elsewhere bool
	// Steps is how far setup got, Failed whether what it wrote isn't whole or
	// doesn't build, and Undo how to take that back.
	Steps  []setupStep
	Failed bool
	Undo   []string
	// Version is the SDK version a package install pins, for the summary.
	Version string
}

var (
	screenNameInSnippet = regexp.MustCompile(`trackAppStorysScreen\("([^"]*)"\)`)
)

// write prints the report.
func (r applyReport) write(w io.Writer) {
	fmt.Fprintf(w, "\nIntegration report — %s --apply\n", r.Command)
	r.writeSteps(w)

	where := "linked into the app target"
	var installed, configured, initCall bool
	overlay := ""
	var configFile string
	type screen struct {
		name, file, similar string
		more                int
	}
	var screens []*screen
	byID := map[string]*screen{}
	files := map[string]int{}
	newFiles := map[string]bool{}
	for _, s := range r.Changes {
		files[s.File] += strings.Count(s.Snippet, "\n")
		switch s.Anchor {
		case "xcconfig-file":
			newFiles[s.File] = true
			configFile = s.File
		case "plist-file":
			newFiles[s.File] = true
		}
		switch {
		case s.Anchor == xcodeGenAnchor:
			installed, where = true, "added to "+project.XcodeGenSpec
		case s.Anchor == "package-reference" || s.Anchor == "package-build-file" || s.Anchor == "frameworks-files":
			installed = true
		case strings.HasPrefix(s.Anchor, "xcconfig") || strings.HasPrefix(s.Anchor, "plist") || strings.HasPrefix(s.Anchor, "infoplist"):
			configured = true
		}
		if strings.Contains(s.Snippet, "AppStorys.initialize(") {
			initCall = true
		}
		if s.Kind == "overlay-host" {
			overlay = "root view"
			if s.Anchor == uikitOverlayAnchor {
				overlay = "app's window"
			}
		}
		for _, m := range screenNameInSnippet.FindAllStringSubmatch(s.Snippet, -1) {
			if sc := byID[s.ID]; sc != nil && s.ID != "" {
				sc.more++
				continue
			}
			sc := &screen{name: m[1], file: s.File}
			if _, similar, ok := strings.Cut(s.Reason, "; similar to "); ok {
				sc.similar = " (similar to " + strings.ReplaceAll(similar, "; similar to ", ", ") + ")"
			}
			byID[s.ID] = sc
			screens = append(screens, sc)
		}
	}

	if installed {
		v := ""
		if r.Version != "" {
			v = " " + r.Version
		}
		fmt.Fprintf(w, "  Installed    AppStorys_iOS%s Swift package, %s\n", v, where)
	}
	if configured {
		if configFile != "" {
			fmt.Fprintf(w, "  Configured   API key build settings; the key itself goes in %s\n", configFile)
		} else {
			fmt.Fprintln(w, "  Configured   API key build settings")
		}
	}
	if initCall {
		fmt.Fprintln(w, "  Init call    added at the app's entry point")
	}
	if overlay != "" {
		fmt.Fprintln(w, "  Overlays     host added to the "+overlay)
	}
	if len(screens) > 0 {
		fmt.Fprintf(w, "  Screens      %d tracked — the names are campaign-targeting keys, confirm each matches the dashboard:\n", len(screens))
		for _, s := range screens {
			more := ""
			if s.more > 0 {
				more = fmt.Sprintf(" and %d more place(s)", s.more)
			}
			fmt.Fprintf(w, "                 %-24q %s%s%s\n", s.name, s.file, more, s.similar)
		}
	}

	names := make([]string, 0, len(files))
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	fmt.Fprintf(w, "  Files        %d changed (review with `git diff`):\n", len(names))
	for _, f := range names {
		tag := fmt.Sprintf("+%d", files[f])
		switch {
		case newFiles[f]:
			tag = "new"
		case files[f] == 0:
			tag = "edit" // within a line
		}
		fmt.Fprintf(w, "                 %-5s %s\n", tag, f)
	}

	if len(r.Manual) > 0 {
		fmt.Fprintln(w, "  Still yours:")
		for _, m := range r.Manual {
			fmt.Fprintf(w, "                 - %s\n", m)
		}
	}

	if !r.Elsewhere {
		r.writeChecks(w)
	}
}

// writeChecks prints how the build and the run went.
func (r applyReport) writeChecks(w io.Writer) {
	switch {
	case r.Build == nil:
		fmt.Fprintln(w, "  Build        not run — add --build to compile the app for the iOS Simulator")
	case r.Build.Skipped != "":
		fmt.Fprintf(w, "  Build        not run: %s\n", r.Build.Skipped)
	case r.Build.OK:
		fmt.Fprintf(w, "  Build        passed (%s, iOS Simulator)\n", r.Build.Scheme)
	default:
		fmt.Fprintf(w, "  Build        FAILED (%s, iOS Simulator) — fix these before approving:\n", r.Build.Scheme)
		for _, e := range r.Build.Errors {
			fmt.Fprintf(w, "                 %s\n", e)
		}
		if r.Build.Log != "" {
			fmt.Fprintf(w, "                 full log: %s\n", r.Build.Log)
		}
	}
	if r.Run != nil {
		r.Run.write(w)
	}
}

// check is what is done with the app after an --apply.
type check struct {
	Build, Run bool
	Simulator  string
}

// do builds and runs the app as asked, saying so on w. A run needs a build.
func (c check) do(root string, w io.Writer) (*buildResult, *runResult) {
	if !c.Build && !c.Run {
		return nil, nil
	}
	fmt.Fprintln(w, "Building the app for the iOS Simulator with xcodebuild (this can take a few minutes on a large app; Xcode may download the project's Swift packages)...")
	build := buildIOSApp(root)
	if !c.Run {
		return &build, nil
	}
	if build.OK {
		fmt.Fprintln(w, "Running it on the simulator and reading the SDK's log (up to a minute)...")
	}
	run := runIOSApp(root, c.Simulator, build)
	return &build, &run
}

func (c *check) flags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&c.Build, "build", c.Build, "with --apply on iOS: compile the app for the iOS Simulator afterwards and report the result (needs macOS with Xcode; xcodebuild may download the project's Swift packages)")
	cmd.Flags().BoolVar(&c.Run, "run", false, "with --apply on iOS: also run the app on a simulator and report whether AppStorys started, from the SDK's log")
	c.simulatorFlag(cmd)
}

func (c *check) simulatorFlag(cmd *cobra.Command) {
	cmd.Flags().StringVar(&c.Simulator, "simulator", "", "with --run: the simulator's name or UDID (default: an iPhone that is on, or the first of the newest iOS)")
}

// usable refuses a run that couldn't happen, before anything is written.
func (c check) usable(command string, apply, ios bool) error {
	switch {
	case c.Run && !ios:
		return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("--run is for iOS apps, and this project has none")}
	case c.Run && !apply:
		return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("--run goes with %s --apply; to run the app as it is, use `appstorys-cli doctor --run`", command)}
	}
	return nil
}

// withoutChanges builds and runs the app as asked when there was nothing to
// write. Only an --apply on an iOS app does either.
func (c check) withoutChanges(app *App, apply, ios bool) error {
	if !apply || !c.Build && !c.Run {
		return nil
	}
	if !ios {
		fmt.Fprintln(app.Out, "Nothing was built: --build is for iOS apps.")
		return nil
	}
	r := applyReport{}
	r.Build, r.Run = c.do(app.Root, app.Out)
	r.writeChecks(app.Out)
	return checksErr(r, "the app does not build")
}

func checksErr(r applyReport, notBuilt string) error {
	if r.Build != nil && r.Build.Skipped == "" && !r.Build.OK {
		return &CLIError{Code: ExitFindings, Err: fmt.Errorf("%s", notBuilt)}
	}
	if r.Run != nil {
		return r.Run.err()
	}
	return nil
}

// check builds and runs the app as asked. A changed XcodeGen spec has to be
// generated from first.
func (r *applyReport) check(app *App, c check) {
	regenerate := slices.ContainsFunc(r.Changes, func(s suggest.Suggestion) bool { return s.File == project.XcodeGenSpec })
	if (c.Build || c.Run) && regenerate {
		r.Build = &buildResult{Skipped: project.XcodeGenSpec + " changed, so " + xcodeGenGenerate + ", then build"}
		if c.Run {
			run := runIOSApp(app.Root, c.Simulator, *r.Build)
			r.Run = &run
		}
	} else {
		r.Build, r.Run = c.do(app.Root, app.Out)
	}
}

// finishApply prints the report after an iOS --apply, building the app first
// when asked. A failed build is a non-zero exit: what was written does not
// compile, and an agent driving the CLI must not move on as if it did.
func finishApply(app *App, command string, changes []suggest.Suggestion, manual []string, version string, c check) error {
	r := applyReport{Command: command, Changes: changes, Manual: manual, Version: version}
	r.check(app, c)
	r.write(app.Out)
	return checksErr(r, fmt.Sprintf("the app does not build after %s --apply; the changes are written — review them with `git diff`, fix or revert", command))
}
