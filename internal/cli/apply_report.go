package cli

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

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
	// Version is the SDK version a package install pins, for the summary.
	Version string
}

var (
	screenNameInSnippet = regexp.MustCompile(`trackAppStorysScreen\("([^"]*)"\)`)
)

// write prints the report.
func (r applyReport) write(w io.Writer) {
	fmt.Fprintf(w, "\nIntegration report — %s --apply\n", r.Command)

	var installed, configured, initCall, overlay bool
	var configFile string
	type screen struct{ name, file string }
	var screens []screen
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
		case s.Anchor == "package-reference" || s.Anchor == "package-build-file" || s.Anchor == "frameworks-files":
			installed = true
		case strings.HasPrefix(s.Anchor, "xcconfig") || strings.HasPrefix(s.Anchor, "plist") || strings.HasPrefix(s.Anchor, "infoplist"):
			configured = true
		}
		if strings.Contains(s.Snippet, "AppStorys.initialize(") {
			initCall = true
		}
		if s.Kind == "overlay-host" {
			overlay = true
		}
		for _, m := range screenNameInSnippet.FindAllStringSubmatch(s.Snippet, -1) {
			screens = append(screens, screen{m[1], s.File})
		}
	}

	if installed {
		v := ""
		if r.Version != "" {
			v = " " + r.Version
		}
		fmt.Fprintf(w, "  Installed    AppStorys_iOS%s Swift package, linked into the app target\n", v)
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
	if overlay {
		fmt.Fprintln(w, "  Overlays     host added to the root view")
	}
	if len(screens) > 0 {
		fmt.Fprintf(w, "  Screens      %d tracked — the names are campaign-targeting keys, confirm each matches the dashboard:\n", len(screens))
		for _, s := range screens {
			fmt.Fprintf(w, "                 %-24q %s\n", s.name, s.file)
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
		if newFiles[f] {
			tag = "new"
		}
		fmt.Fprintf(w, "                 %-5s %s\n", tag, f)
	}

	if len(r.Manual) > 0 {
		fmt.Fprintln(w, "  Still yours:")
		for _, m := range r.Manual {
			fmt.Fprintf(w, "                 - %s\n", m)
		}
	}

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
}

// finishApply prints the report after an iOS --apply, building the app first
// when asked. A failed build is a non-zero exit: what was written does not
// compile, and an agent driving the CLI must not move on as if it did.
func finishApply(app *App, command string, changes []suggest.Suggestion, manual []string, version string, build bool) error {
	r := applyReport{Command: command, Changes: changes, Manual: manual, Version: version}
	if build {
		fmt.Fprintln(app.Out, "Building the app for the iOS Simulator with xcodebuild (this can take a few minutes on a large app; Xcode may download the project's Swift packages)...")
		res := buildIOSApp(app.Root)
		r.Build = &res
	}
	r.write(app.Out)
	if r.Build != nil && r.Build.Skipped == "" && !r.Build.OK {
		return &CLIError{Code: ExitFindings, Err: fmt.Errorf("the app does not build after %s --apply; the changes are written — review them with `git diff`, fix or revert", command)}
	}
	return nil
}
