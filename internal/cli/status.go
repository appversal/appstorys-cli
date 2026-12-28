package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/rules"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// Check statuses. "unknown" means the CLI could not tell, and is never
// counted as a pass; "skip" means the check doesn't apply until an
// earlier one passes (for example init placement when there's no init).
const (
	CheckPass    = "pass"
	CheckFail    = "fail"
	CheckWarn    = "warn"
	CheckUnknown = "unknown"
	CheckSkip    = "skip"
)

// StatusCheck is one item of the integration checklist. ID is stable
// across runs and CLI versions, so a check can be tracked over time:
// "sdk.dependency", "init.present", "init.single", "init.location",
// "sdk.requirements" and "screens.unread" (React Native), "sdk.import", "sdk.other",
// "init.arguments", "init.key", "events.unread" (not Flutter), "screen.wrapper"
// (Flutter), "screen.tracked:<screen>", "screen.overlay:<screen>", "lint" and
// "lint.<rule>[:<name>]".
type StatusCheck struct {
	ID       string
	Platform string
	Status   string
	Title    string
	Reason   string
	File     string
	Line     int
	Next     string
	Manual   string

	// outdated is true for an sdk.dependency known to be older than any version
	// this CLI knows.
	outdated bool
}

// StatusSummary counts checks by status.
type StatusSummary struct {
	Pass    int
	Fail    int
	Warn    int
	Unknown int
	Skip    int
}

// StatusReport is the whole checklist `status` writes.
type StatusReport struct {
	CLIVersion string
	Platforms  []string
	Complete   bool
	Summary    StatusSummary
	Checks     []StatusCheck

	root string // the app's, to tell which words of a reason are a path
}

// buildStatus scans every detected, supported platform once and turns
// doctor, lint, integrate and the dependency check into one checklist.
func buildStatus(app *App) (StatusReport, error) {
	report, _, err := buildStatusWithSites(app)
	return report, err
}

// buildStatusWithSites is buildStatus that also returns each platform's
// call sites, for commands (verify) that need them too.
func buildStatusWithSites(app *App) (StatusReport, map[project.Platform][]extract.CallSite, error) {
	supported, err := detectSupported(app, nil)
	if err != nil {
		return StatusReport{}, nil, err
	}

	report := StatusReport{CLIVersion: Version, root: app.Root}
	sitesBy := map[project.Platform][]extract.CallSite{}
	for _, info := range supported {
		checks, sites, err := statusPlatform(app, info)
		if err != nil {
			return StatusReport{}, nil, err
		}
		sitesBy[info.Platform] = sites
		report.Platforms = append(report.Platforms, string(info.Platform))
		report.Checks = append(report.Checks, checks...)
	}
	report.Checks = uniqueCheckIDs(report.Checks)
	summarize(&report)
	return report, sitesBy, nil
}

// summarize recomputes Summary and Complete from Checks.
func summarize(report *StatusReport) {
	report.Summary = StatusSummary{}
	for _, c := range report.Checks {
		switch c.Status {
		case CheckPass:
			report.Summary.Pass++
		case CheckFail:
			report.Summary.Fail++
		case CheckWarn:
			report.Summary.Warn++
		case CheckUnknown:
			report.Summary.Unknown++
		case CheckSkip:
			report.Summary.Skip++
		}
	}
	report.Complete = report.Summary.Fail == 0 && report.Summary.Unknown == 0 && report.Summary.Skip == 0 && !unsupportedSDK(*report)
}

// unsupportedSDK reports whether an app is on an SDK older than this CLI knows,
// which makes its other checks a guess: the report can't be complete.
func unsupportedSDK(report StatusReport) bool {
	return slices.ContainsFunc(report.Checks, func(c StatusCheck) bool { return c.outdated })
}

func statusPlatform(app *App, info project.ProjectInfo) ([]StatusCheck, []extract.CallSite, error) {
	platform := string(info.Platform)
	sites, err := scanPlatform(app, info)
	if err != nil {
		return nil, nil, err
	}
	sm, err := symbols.LoadPlatform(platform)
	if err != nil {
		return nil, nil, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("loading %s symbol map: %w", platform, err)}
	}
	doctor, err := doctorPlatform(app, info, sites)
	if err != nil {
		return nil, nil, err
	}
	suggestions, err := integratePlatform(app, info, sites)
	if err != nil {
		return nil, nil, err
	}
	depCheck, err := sdkDependencyCheck(app, info.Platform, sm)
	if err != nil {
		return nil, nil, err
	}

	cmd := cliCommand(app.Root)
	var checks []StatusCheck
	checks = append(checks, depCheck)
	if info.Platform == project.ReactNative {
		checks = append(checks, reactNativeRequirements(app.Root))
	}
	others, err := otherPackageChecks(app, info.Platform)
	if err != nil {
		return nil, nil, err
	}
	checks = append(checks, others...)
	inits := initChecks(sites, doctor, cmd)
	if inits[0].Status == CheckFail {
		hint, err := olderInitHint(app, info.Platform)
		if err != nil {
			return nil, nil, err
		}
		if hint != "" {
			inits[0].Reason += "; " + hint
		}
	}
	checks = append(checks, inits...)
	checks = append(checks, usageChecks(info.Platform, sites, doctor)...)
	key, err := keyCheck(app, info.Platform, sites)
	if err != nil {
		return nil, nil, err
	}
	checks = append(checks, key...)
	checks = append(checks, screenChecks(info.Platform, doctor, suggestions, cmd, skippedNote(app, info))...)
	if info.Platform == project.Flutter {
		if wrapper := flutterWrapperCheck(app, sites, cmd); wrapper != nil {
			checks = append(checks, *wrapper)
		}
	}
	if info.Platform != project.Flutter {
		checks = append(checks, eventsUnreadCheck(sites))
	}
	checks = append(checks, lintChecks(rules.Run(sites, sm, app.Config.Rules))...)
	for i := range checks {
		checks[i].Platform = platform
	}
	return checks, sites, nil
}

// sdkDependencyCheck is the SDK dependency's check: there, at a version the CLI
// knows and, on iOS, linked into the app.
func sdkDependencyCheck(app *App, p project.Platform, sm *symbols.Map) (StatusCheck, error) {
	dep, err := detectSDKDependency(app.Root, p)
	if err != nil {
		return StatusCheck{}, err
	}
	c := dependencyCheck(p, dep, sm.SDKVersion, sm.AlsoSupported...)
	switch {
	case p == project.IOS && project.TuistManifest(app.Root) != "":
		switch c.Status {
		case CheckPass:
		case CheckWarn:
			c.Manual = iosVersionHowTo(dep.Version, sm.SDKVersion, "in the manifest that declares it, then run `tuist install` and `tuist generate`")
		default:
			c.Manual = tuistSteps(sm.SDKVersion)
		}
		if dep.Found && !tuistLinksSDK(app.Root) {
			c.Status = CheckFail
			c.Reason = "the SDK package is declared but no target in the Tuist manifests uses it, so the import does not resolve"
			c.Manual = tuistSteps(sm.SDKVersion)
		}
	case p == project.IOS && project.XcodeGenManifest(app.Root) != "":
		var plan swiftDepsPlan
		if plan, err = planInitSwiftDependency(app); err != nil {
			return c, err
		}
		spec, declared := project.ReadXcodeGenDependency(app.Root, appStorysPackageURL)
		if declared && !spec.Linked {
			c.Status = CheckFail
			c.Reason = "the SDK package is declared but no application target in " + project.XcodeGenSpec + " depends on it, so the import does not resolve"
		}
		if c.Status == CheckWarn {
			c.Manual = iosVersionHowTo(dep.Version, sm.SDKVersion, "in "+project.XcodeGenSpec+", then "+xcodeGenGenerate)
		} else if c.Status != CheckPass {
			c.Next, c.Manual = "", xcodeGenSteps(sm.SDKVersion)
			if len(plan.Suggestions) > 0 && (!declared || !spec.Linked) {
				c.Next, c.Manual = cliCommand(app.Root)("init"), "review the change, run it again with --apply, then "+xcodeGenGenerate
			}
		}
	case p == project.IOS && dep.Found:
		err = iosLinkCheck(app, &c, cliCommand(app.Root))
	}
	return c, err
}

// cliCommand returns a function that renders a CLI invocation the
// developer or agent can run as-is from the current directory.
func cliCommand(root string) func(args string) string {
	return func(args string) string {
		s := "appstorys-cli " + args
		if root != "" && root != "." {
			s += " --root " + shellQuote(root)
		}
		return s
	}
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '.' || r == '-' || r == '_' || r == '~' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func dependencyCheck(p project.Platform, dep sdkDependency, supported string, also ...string) StatusCheck {
	known := strings.Join(append([]string{supported}, also...), ", ")
	c := StatusCheck{ID: "sdk.dependency", Title: "AppStorys SDK dependency at the supported version", File: dep.File, Line: dep.Line}
	switch {
	case !dep.Found:
		c.Status = CheckFail
		c.Reason = "no AppStorys SDK dependency found"
		c.Manual = dependencyHowTo(p, supported)
	case dep.Version == "":
		c.Status = CheckUnknown
		c.Reason = "the SDK dependency was found but its version couldn't be read statically (a git, path or unresolved catalog reference)"
		c.Manual = fmt.Sprintf("confirm the app uses an SDK version this CLI knows (%s)", known)
	case normalizeVersion(dep.Version) == normalizeVersion(supported) || slices.Contains(also, normalizeVersion(dep.Version)):
		c.Status = CheckPass
	default:
		c.Status = CheckWarn
		c.Reason = fmt.Sprintf("the app depends on %s but this CLI only knows %s, so its other checks may be wrong", dep.Version, known)
		c.Manual = dependencyHowTo(p, supported)
		if p == project.IOS {
			c.Manual = iosVersionHowTo(dep.Version, supported, "where the project declares it (in Xcode: the project's Package Dependencies tab)")
		}
		// Android's supported version isn't confirmed (see symbols/android.yaml),
		// so there another one may well be right.
		c.outdated = p != project.Android && dep.olderThan(supported)
	}
	return c
}

// iosLinkCheck asks the same planner `init` uses whether the package the
// project references is actually linked into the app and resolvable. Finding a
// reference is not enough: a product with no build file links nothing, and a
// local package whose folder is missing cannot be resolved — Xcode fails before
// compiling, while a version-only check would report the dependency as found.
func iosLinkCheck(app *App, c *StatusCheck, cmd func(string) string) error {
	plan, err := planInitSwiftDependency(app)
	if err != nil {
		return err
	}
	if !plan.XcodeProject {
		return nil
	}
	switch {
	case plan.Manual:
		c.Status = CheckFail
		c.Reason = "the app cannot use the SDK package yet: " + plan.ManualWhy
		c.Next = ""
		c.Manual = "fix the package in Xcode as the reason says, then re-run status"
	case len(plan.Suggestions) > 0:
		c.Status = CheckFail
		c.Reason = "the SDK package is referenced but no application target links it (no build file in its frameworks phase), so the import does not resolve"
		c.Next = cmd("init")
		c.Manual = ""
	}
	return nil
}

// iosVersionHowTo is how an app that has the package gets to the supported
// version. init is no help: it leaves a package that is there, and an init call,
// as they are.
func iosVersionHowTo(current, supported, where string) string {
	s := fmt.Sprintf("set the AppStorys_iOS package to version %s %s", supported, where)
	if !atLeast(current, [3]int{5, 0, 2}) {
		s += "; that SDK's init call takes an API key, not the app and account ids, so also remove the old init call, if it is still there, and run `appstorys-cli init` to write the new one"
	}
	return s
}

func dependencyHowTo(p project.Platform, v string) string {
	switch p {
	case project.Android:
		return fmt.Sprintf("depend on com.github.appversal:AppStorys-Android-SDK-Downgraded:%s from JitPack (`appstorys-cli init` adds it to build.gradle.kts when it also adds the init call)", v)
	case project.Flutter:
		return fmt.Sprintf("put `appstorys_sdk_3_0: %s` under dependencies in pubspec.yaml, the exact version, then run `flutter pub get` (a range can bring a later release this CLI doesn't know)", v)
	case project.ReactNative:
		return fmt.Sprintf("run `npm install @appstorys/appstorys-react-native@%s` (or the yarn/pnpm equivalent)", v)
	case project.IOS:
		return fmt.Sprintf("add the AppStorys_iOS package, version %s (`appstorys-cli init` writes it into project.pbxproj), or add it in Xcode (File > Add Packages > https://github.com/appversal/Appstorys_iOS) and set it to Embed & Sign", v)
	default:
		return fmt.Sprintf("depend on AppStorys SDK %s", v)
	}
}

// initChecks splits init into presence, uniqueness and placement, so a
// dashboard or agent can see which of the three is the problem. Placement
// comes from doctor's init row, the only thing that knows each platform's
// entry point.
func initChecks(sites []extract.CallSite, doctor []DoctorResult, cmd func(string) string) []StatusCheck {
	var inits []extract.CallSite
	for _, s := range sites {
		if s.Kind == "init" {
			inits = append(inits, s)
		}
	}

	present := StatusCheck{ID: "init.present", Title: "SDK init call exists"}
	single := StatusCheck{ID: "init.single", Title: "Exactly one init call"}
	location := StatusCheck{ID: "init.location", Title: "Init runs at the app's entry point"}

	if len(inits) == 0 {
		for _, r := range doctor {
			if reason, ok := strings.CutPrefix(r.Status, "warn: "); ok && r.Check == "init" {
				present.Status, present.File, present.Line = CheckUnknown, r.File, r.Line
				present.Reason = reason
				present.Manual = "check by hand that this is the app's one init call, at its entry point and with the arguments its SDK version takes"
				single.Status, single.Reason = CheckSkip, "needs init.present"
				location.Status, location.Reason = CheckSkip, "needs init.present"
				return []StatusCheck{present, single, location}
			}
		}
		present.Status = CheckFail
		present.Reason = "no AppStorys init call found"
		present.Next = cmd("init")
		present.Manual = "review the diff, then run the same command with --apply"
		single.Status, single.Reason = CheckSkip, "needs init.present"
		location.Status, location.Reason = CheckSkip, "needs init.present"
		return []StatusCheck{present, single, location}
	}

	present.Status = CheckPass
	present.File, present.Line = inits[0].File, inits[0].Line

	if len(inits) > 1 {
		single.Status = CheckFail
		single.Reason = fmt.Sprintf("%d init calls found: %s", len(inits), siteList(inits))
		single.Manual = "keep the one at the app's entry point and remove the others"
		location.Status, location.Reason = CheckSkip, "needs init.single"
		return []StatusCheck{present, single, location}
	}
	single.Status = CheckPass
	single.File, single.Line = inits[0].File, inits[0].Line

	location.File, location.Line = inits[0].File, inits[0].Line
	var row *DoctorResult
	for i := range doctor {
		if doctor[i].Check == "init" {
			row = &doctor[i]
			break
		}
	}
	switch {
	case row == nil:
		location.Status, location.Reason = CheckUnknown, "doctor produced no init result"
	case row.Status == "pass":
		location.Status = CheckPass
	case strings.HasPrefix(row.Status, "fail:"):
		location.Status = CheckFail
		location.Reason = strings.TrimSpace(strings.TrimPrefix(row.Status, "fail:"))
		location.Manual = "move the init call to the entry point named in the reason; the CLI never moves existing code"
	default:
		location.Status = CheckWarn
		location.Reason = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(row.Status, "warn:"), " heuristic:"))
		location.Manual = "confirm by hand that init runs at the app's entry point"
	}
	return []StatusCheck{present, single, location}
}

// usageChecks reports what doctor found that would stop the app compiling or the
// SDK starting: an AppStorys call without a working import, or init arguments
// that don't fit the SDK version.
func usageChecks(p project.Platform, sites []extract.CallSite, doctor []DoctorResult) []StatusCheck {
	hasInit := slices.ContainsFunc(sites, func(s extract.CallSite) bool { return s.Kind == "init" })
	if len(sites) == 0 {
		return nil
	}
	// Composables and layout views (Android) have packages of their own, which
	// the symbol map doesn't know.
	importChecked := p == project.ReactNative || slices.ContainsFunc(sites, func(s extract.CallSite) bool {
		return strings.HasPrefix(s.Via, "AppStorys.") || strings.HasPrefix(s.Via, "*.")
	})
	note := ""
	var out []StatusCheck
	badImport, badArgs := false, false
	for _, r := range doctor {
		c := StatusCheck{Status: CheckFail, File: r.File, Line: r.Line, Reason: strings.TrimSpace(strings.TrimPrefix(r.Status, "fail:"))}
		if reason, ok := strings.CutPrefix(r.Status, "warn:"); ok {
			c.Status, c.Reason = CheckWarn, strings.TrimSpace(reason)
		}
		switch r.Check {
		case "sdk-import":
			if info, ok := strings.CutPrefix(r.Status, "info: "); ok {
				note = info
				continue
			}
			badImport = true
			// One per file, numbered by uniqueCheckIDs: a push sends the ID
			// and title as they are, so neither may hold a path.
			c.ID, c.Title = "sdk.import", sdkImportTitle
			c.Manual = "add `" + sdkImportLine(p) + "` to the file"
			if p == project.Flutter {
				c.Manual += ", or to its library if it is a part"
			}
		case "init-arguments":
			badArgs = true
			c.ID, c.Title = "init.arguments", initArgumentsTitle
			c.Manual = "pass the values from the AppStorys dashboard, read from the app's environment"
		default:
			continue
		}
		out = append(out, c)
	}
	if !badImport && importChecked {
		out = append(out, StatusCheck{ID: "sdk.import", Status: CheckPass, Title: sdkImportTitle, Reason: note})
	}
	if !badArgs && (hasInit || p == project.ReactNative) {
		c := StatusCheck{ID: "init.arguments", Status: CheckPass, Title: initArgumentsTitle}
		if !hasInit {
			c.Status, c.Reason = CheckSkip, "needs init.present"
		}
		out = append(out, c)
	}
	return out
}

const (
	sdkImportTitle     = "AppStorys is imported wherever it's used"
	initArgumentsTitle = "Init passes what the SDK version takes"
)

func siteList(sites []extract.CallSite) string {
	parts := make([]string, len(sites))
	for i, s := range sites {
		parts[i] = s.File + ":" + strconv.Itoa(s.Line)
	}
	return strings.Join(parts, ", ")
}

// skippedNonAppFiles counts the Swift files that screen discovery skipped
// because they belong to another Xcode target (an app extension, a framework,
// a test bundle). Reported so the developer can see why a file was not
// checked; zero for platforms that do not have this notion.
func skippedNonAppFiles(app *App, info project.ProjectInfo) int {
	if info.Platform != project.IOS {
		return 0
	}
	return project.SkippedNonAppSwiftFiles(app.Root)
}

// skippedNote says which files status didn't check, for its screens check.
func skippedNote(app *App, info project.ProjectInfo) string {
	note := ""
	if all, err := allSourceFiles(app, info.Platform); err == nil {
		n := len(slices.DeleteFunc(all, func(f string) bool { return selected(app, f) }))
		if n > 0 {
			note += fmt.Sprintf("; %d source file(s) were left out by include or exclude in .appstorys-cli.yaml", n)
		}
	}
	unparsed, skippedNonAppFiles := unparsedFiles(app, info), skippedNonAppFiles(app, info)
	if unparsed > 0 {
		note += fmt.Sprintf("; %d Dart file(s) use syntax the CLI's parser can't read yet (a syntax error, or a language feature newer than Dart 3.13), so screens and calls in them may be missing: wrap those screens in AppStorysScreen by hand (copy lib/appstorys_screen.dart from an integrate run), which doctor and status count wherever it is", unparsed)
	}
	if skippedNonAppFiles > 0 {
		note += fmt.Sprintf("; %d Swift file(s) outside the app target (extensions, frameworks, test bundles, local Swift packages) weren't checked — calls written there would not compile", skippedNonAppFiles)
	}
	return note
}

// screenChecks turns each doctor screen row into two checks, tracking and
// overlay host, and points each failure at the integrate suggestion that
// fixes it when there is one. Suggestions are matched to screens by file,
// the same granularity doctor and integrate use.
func screenChecks(p project.Platform, doctor []DoctorResult, suggestions []suggest.Suggestion, cmd func(string) string, skippedNote string) []StatusCheck {
	discovered := StatusCheck{ID: "screens.discovered", Title: "Screens found to check"}
	n := 0
	for _, r := range doctor {
		if r.Check == "screen" {
			n++
		}
	}
	for _, r := range doctor {
		if r.Check == rnUnusedCheck || r.Check == packageScreensCheck {
			skippedNote += "; " + strings.TrimPrefix(r.Status, "info: ")
		}
	}
	if n == 0 {
		// Zero screens must not read as "every screen passes".
		discovered.Status = CheckUnknown
		discovered.Reason = "no screens were discovered, so screen tracking and overlay hosts weren't checked" + skippedNote
		discovered.Manual = "check each screen by hand; doctor discovers " + screenDiscoveryScope(p)
		if p == project.ReactNative {
			discovered.Manual = "if the app has its own router, describe it in .appstorys-cli.yaml: screens.route_tables for an object that maps names to screens, screens.route_helpers for a call or JSX element that registers one, or screens.extra for single components; doctor discovers " + screenDiscoveryScope(p)
		}
	} else {
		discovered.Status = CheckPass
		discovered.Reason = fmt.Sprintf("%d screen(s) discovered from %s; screens declared other ways aren't checked", n, screenDiscoveryScope(p)) + skippedNote
	}
	checks := []StatusCheck{discovered}
	if p == project.ReactNative {
		checks = append(checks, unreadCheck(doctor))
	}
	for _, r := range doctor {
		if r.Check != "screen" {
			continue
		}
		file := r.File
		if file == "-" {
			file = ""
		}
		tracked := StatusCheck{ID: "screen.tracked:" + r.Screen, Title: "Screen " + r.Screen + " is tracked", File: file, Line: r.Line}
		overlay := StatusCheck{ID: "screen.overlay:" + r.Screen, Title: "Screen " + r.Screen + " hosts AppStorys overlays", File: file, Line: r.Line}

		if file == "" {
			reason := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(r.Status, "warn:"), " heuristic:"))
			for _, c := range []*StatusCheck{&tracked, &overlay} {
				c.Status, c.Reason = CheckUnknown, reason
				c.Manual = "find this screen's source and check it by hand"
			}
			checks = append(checks, tracked, overlay)
			continue
		}

		candidates := suggestions
		if p == project.ReactNative {
			// One file can hold several screens: match the component's line too.
			candidates = nil
			for _, s := range suggestions {
				if s.File == file && s.Line == r.Line {
					candidates = append(candidates, s)
				}
			}
		}
		if p == project.IOS {
			// The edit can be in the file that shows the screen, and one file
			// can have edits for several.
			candidates = nil
			for _, s := range suggestions {
				if s.Kind == "screen" && s.Anchor != r.Screen {
					continue
				}
				if s.Kind == "screen" {
					s.File = file
				}
				candidates = append(candidates, s)
			}
		}
		fix := func(kinds []string) (next, manual string) {
			if r.Note != "" {
				return "", r.Note
			}
			if p == project.IOS && kinds[0] == "overlay-host" {
				// One host serves the whole app, wherever it is.
				for _, s := range suggestions {
					if s.Kind == "overlay-host" {
						return fixFor([]suggest.Suggestion{s}, s.File, kinds, cmd)
					}
				}
				for _, d := range doctor {
					if d.Check == "overlay-host" && d.Note != "" {
						return "", d.Note
					}
				}
			}
			return fixFor(candidates, file, kinds, cmd, r.Screen)
		}

		switch r.TrackedAs {
		case "", "-":
			tracked.Status = CheckFail
			tracked.Reason = "no screen-tracking call in " + file
			if r.ScreenBy != "" {
				tracked.Reason += "; it counts as a screen because " + r.ScreenBy
			}
			if r.Overlay == rnInnerOverlay {
				tracked.Status = CheckWarn // optional: the screens inside are checked on their own
			}
			tracked.Next, tracked.Manual = fix([]string{"screen"})
		case "<dynamic>":
			tracked.Status = CheckWarn
			tracked.Reason = "tracked with a non-literal name; campaigns target exact names, so confirm the runtime value matches the dashboard"
		default:
			tracked.Status = CheckPass
			if missing, ok := strings.CutPrefix(r.Status, "fail: not tracked where "); ok {
				tracked.Status, tracked.Reason = CheckFail, "tracked as "+strconv.Quote(r.TrackedAs)+" in one place but not where "+missing
				tracked.Next, tracked.Manual = fix([]string{"screen"})
			}
		}

		switch r.Overlay {
		case "missing":
			overlay.Status = CheckFail
			overlay.Reason = "no overlay host in " + file + "; campaigns on this screen won't render"
			kinds := []string{"overlay-host"}
			if p == project.ReactNative {
				// <AppStorys.Screen> is both the screen call and the overlay host.
				kinds = append(kinds, "screen")
			}
			overlay.Next, overlay.Manual = fix(kinds)
		case "root", "wrapper", rnInnerOverlay:
			overlay.Status = CheckPass
		default:
			overlay.Status, overlay.Reason = CheckUnknown, "doctor couldn't tell whether an overlay host is present"
		}
		checks = append(checks, tracked, overlay)
	}
	return checks
}

func screenDiscoveryScope(p project.Platform) string {
	switch p {
	case project.Android:
		return "Activities in AndroidManifest.xml"
	case project.Flutter:
		return "MaterialApp(routes:), go_router routes and AppStorysScreen uses"
	case project.ReactNative:
		return "React Navigation screens (JSX, the static API and version 4's maps), Expo Router files, react-native-navigation registrations, and the route helpers and tables in .appstorys-cli.yaml"
	case project.IOS:
		return "UIViewController subclasses, SwiftUI views that create a NavigationStack, NavigationView or NavigationSplitView or set .navigationTitle in their body, and views shown by a NavigationLink, .navigationDestination, .sheet, .fullScreenCover or a TabView"
	default:
		return "no screens on this platform yet"
	}
}

// flutterWrapperCheck is the generated Flutter wrapper's check: an app that
// wraps screens in AppStorysScreen must carry the current lib/appstorys_screen.dart,
// which re-tracks when a pushed route pops back. The file is written once and
// never overwritten by integrate, so an app upgraded from an older CLI keeps a
// wrapper that predates the pop-back re-track — a campaign leak status used to
// pass silently. The row is omitted when the app does not use the wrapper.
func flutterWrapperCheck(app *App, sites []extract.CallSite, cmd func(string) string) *StatusCheck {
	uses := slices.ContainsFunc(sites, func(s extract.CallSite) bool {
		return s.Via == "AppStorysScreen" && s.File != flutterWrapperFile
	})
	if !uses {
		return nil
	}
	c := &StatusCheck{
		ID:    "screen.wrapper",
		Title: "AppStorysScreen re-tracks when a pushed route pops back",
		File:  flutterWrapperFile,
	}
	data, err := os.ReadFile(filepath.Join(app.Root, flutterWrapperFile))
	if os.IsNotExist(err) {
		c.Status = CheckFail
		c.Reason = "the app wraps screens in AppStorysScreen but " + flutterWrapperFile + " is missing, so the app does not compile"
		c.Next = cmd("integrate --apply")
		c.Manual = "or write " + flutterWrapperFile + " back by hand (the current wrapper is what `integrate` writes into an app that has none)"
		return c
	}
	if err != nil {
		c.Status = CheckUnknown
		c.Reason = flutterWrapperFile + " could not be read: " + err.Error()
		c.Manual = "check by hand that it re-tracks on pop-back"
		return c
	}
	var missing []string
	for _, marker := range []string{"RouteAware", "didPopNext", "AppStorys.routeObserver"} {
		if !strings.Contains(string(data), marker) {
			missing = append(missing, marker)
		}
	}
	if len(missing) > 0 {
		c.Status = CheckWarn
		c.Reason = "the wrapper predates the pop-back re-track (no " + strings.Join(missing, ", ") + "), so a campaign on a pushed screen stays on the screens below it after Back"
		c.Manual = "delete " + flutterWrapperFile + " and re-run `integrate` (which restores the current one), or add the re-track by hand (mix in RouteAware, re-track in didPopNext, subscribe AppStorys.routeObserver)"
		return c
	}
	c.Status = CheckPass
	c.Reason = "the wrapper re-tracks on didPopNext and subscribes AppStorys.routeObserver"
	return c
}

// fixFor returns the command previewing the integrate suggestion for
// file, or manual instructions when integrate has none.
func fixFor(suggestions []suggest.Suggestion, file string, kinds []string, cmd func(string) string, screen ...string) (next, manual string) {
	for _, kind := range kinds {
		for _, s := range suggestions {
			// A Flutter stateless screen is fixed in its route's file, by
			// wrapping what the route returns.
			wraps := len(screen) > 0 && strings.HasPrefix(s.Anchor, wrapAnchorPrefix) && strings.HasSuffix(s.Anchor, ":"+screen[0]+"@"+file)
			// The wrap both tracks the screen and hosts its overlays.
			if wraps || (s.File == file && s.Kind == kind) {
				return cmd("integrate --suggestion " + s.ID + " --diff"),
					"review the diff, then run the same command with --apply instead of --diff"
			}
		}
	}
	return "", "integrate has no safe edit for this screen; add it by hand using the platform reference"
}

// lintChecks turns lint errors and warnings into checks. Info findings
// are left out: they're hints, not integration requirements. When
// nothing reaches warning, a single "lint" check passes.
func lintChecks(findings []rules.Finding) []StatusCheck {
	var checks []StatusCheck
	byID := map[string]int{}
	for _, f := range findings {
		var status string
		switch f.Severity {
		case rules.SeverityError:
			status = CheckFail
		case rules.SeverityWarning:
			status = CheckWarn
		default:
			continue
		}
		if f.RuleID == "init-missing" || f.RuleID == "init-multiple" {
			continue // init.present and init.single already cover these
		}
		id := "lint." + f.RuleID
		if f.Site.Name != "" {
			id += ":" + f.Site.Name
		}
		if i, ok := byID[id]; ok {
			// Same rule, same name: one check, more evidence.
			if status == CheckFail {
				checks[i].Status = CheckFail
			}
			if f.Site.File != "" {
				checks[i].Reason += fmt.Sprintf(" (also at %s:%d)", f.Site.File, f.Site.Line)
			}
			continue
		}
		byID[id] = len(checks)
		checks = append(checks, StatusCheck{
			ID: id, Status: status, Title: "Lint: " + f.RuleID,
			Reason: f.Message, File: f.Site.File, Line: f.Site.Line,
		})
	}
	if len(checks) == 0 {
		return []StatusCheck{{ID: "lint", Status: CheckPass, Title: "No lint errors or warnings"}}
	}
	return checks
}

// uniqueCheckIDs suffixes repeated IDs (two routes sharing a screen name,
// say) with #2, #3... so every ID in one report is unique.
func uniqueCheckIDs(checks []StatusCheck) []StatusCheck {
	seen := map[string]int{}
	for i := range checks {
		key := checks[i].Platform + "\x00" + checks[i].ID
		seen[key]++
		if n := seen[key]; n > 1 {
			checks[i].ID += "#" + strconv.Itoa(n)
		}
	}
	return checks
}

// unparsedFiles counts the Flutter files the parser couldn't fully read.
func unparsedFiles(app *App, info project.ProjectInfo) int {
	if info.Platform != project.Flutter {
		return 0
	}
	inv, err := flutterInventoryFor(app)
	if err != nil {
		return 0
	}
	return len(inv.Unparsed)
}
