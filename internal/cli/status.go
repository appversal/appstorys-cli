package cli

import (
	"fmt"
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
// "sdk.requirements", "sdk.import" and "init.arguments" (React Native),
// "screen.tracked:<screen>", "screen.overlay:<screen>", "lint" and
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

	report := StatusReport{CLIVersion: Version}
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
	report.Complete = report.Summary.Fail == 0 && report.Summary.Unknown == 0 && report.Summary.Skip == 0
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
	dep, err := detectSDKDependency(app.Root, info.Platform)
	if err != nil {
		return nil, nil, err
	}

	cmd := cliCommand(app.Root)
	var checks []StatusCheck
	depCheck := dependencyCheck(info.Platform, dep, sm.SDKVersion, sm.AlsoSupported...)
	if info.Platform == project.IOS && dep.Found {
		if err := iosLinkCheck(app, &depCheck, cmd); err != nil {
			return nil, nil, err
		}
	}
	checks = append(checks, depCheck)
	if info.Platform == project.ReactNative {
		checks = append(checks, reactNativeRequirements(app.Root))
	}
	checks = append(checks, initChecks(sites, doctor, cmd)...)
	checks = append(checks, usageChecks(info.Platform, sites, doctor)...)
	checks = append(checks, screenChecks(info.Platform, doctor, suggestions, cmd, skippedNonAppFiles(app, info), unparsedFiles(app, info))...)
	checks = append(checks, lintChecks(rules.Run(sites, sm, app.Config.Rules))...)
	for i := range checks {
		checks[i].Platform = platform
	}
	return checks, sites, nil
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
	c := StatusCheck{ID: "sdk.dependency", Title: "AppStorys SDK dependency at the supported version", File: dep.File, Line: dep.Line}
	switch {
	case !dep.Found:
		c.Status = CheckFail
		c.Reason = "no AppStorys SDK dependency found"
		c.Manual = dependencyHowTo(p, supported)
	case dep.Version == "":
		c.Status = CheckUnknown
		c.Reason = "the SDK dependency was found but its version couldn't be read statically (a git, path or unresolved catalog reference)"
		c.Manual = fmt.Sprintf("confirm the app uses SDK %s; this CLI only knows that version", supported)
	case normalizeVersion(dep.Version) == normalizeVersion(supported) || slices.Contains(also, normalizeVersion(dep.Version)):
		c.Status = CheckPass
	default:
		c.Status = CheckWarn
		c.Reason = fmt.Sprintf("the app depends on %s but this CLI supports %s only, so its other checks may be wrong", dep.Version, supported)
		c.Manual = dependencyHowTo(p, supported)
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

func dependencyHowTo(p project.Platform, v string) string {
	switch p {
	case project.Android:
		return fmt.Sprintf("depend on com.github.appversal:AppStorys-Android-SDK-Downgraded:%s from JitPack (`appstorys-cli init` adds it to build.gradle.kts when it also adds the init call)", v)
	case project.Flutter:
		return fmt.Sprintf("add `appstorys_sdk_3_0: ^%s` under dependencies in pubspec.yaml, then run `flutter pub get`", v)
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
// that don't fit the SDK version. React Native only.
func usageChecks(p project.Platform, sites []extract.CallSite, doctor []DoctorResult) []StatusCheck {
	if p != project.ReactNative || len(sites) == 0 {
		return nil
	}
	var out []StatusCheck
	badImport, badArgs := false, false
	for _, r := range doctor {
		c := StatusCheck{Status: CheckFail, File: r.File, Line: r.Line, Reason: strings.TrimSpace(strings.TrimPrefix(r.Status, "fail:"))}
		switch r.Check {
		case "sdk-import":
			badImport = true
			// One per file, numbered by uniqueCheckIDs: a push sends the ID
			// and title as they are, so neither may hold a path.
			c.ID, c.Title = "sdk.import", sdkImportTitle
			c.Manual = "add `import { AppStorys } from '" + reactNativePackage + "';` to the file"
		case "init-arguments":
			badArgs = true
			c.ID, c.Title = "init.arguments", initArgumentsTitle
			c.Manual = "pass the values from the AppStorys dashboard, read from the app's environment"
		default:
			continue
		}
		out = append(out, c)
	}
	if !badImport {
		out = append(out, StatusCheck{ID: "sdk.import", Status: CheckPass, Title: sdkImportTitle})
	}
	if !badArgs {
		c := StatusCheck{ID: "init.arguments", Status: CheckPass, Title: initArgumentsTitle}
		if !slices.ContainsFunc(sites, func(s extract.CallSite) bool { return s.Kind == "init" }) {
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

// screenChecks turns each doctor screen row into two checks, tracking and
// overlay host, and points each failure at the integrate suggestion that
// fixes it when there is one. Suggestions are matched to screens by file,
// the same granularity doctor and integrate use.
func screenChecks(p project.Platform, doctor []DoctorResult, suggestions []suggest.Suggestion, cmd func(string) string, skippedNonAppFiles, unparsed int) []StatusCheck {
	discovered := StatusCheck{ID: "screens.discovered", Title: "Screens found to check"}
	n := 0
	for _, r := range doctor {
		if r.Check == "screen" {
			n++
		}
	}
	skippedNote := ""
	for _, r := range doctor {
		if r.Check == rnUnusedCheck {
			skippedNote += "; " + strings.TrimPrefix(r.Status, "info: ")
		}
	}
	if p == project.Flutter && unparsed > 0 {
		skippedNote += fmt.Sprintf("; %d Dart file(s) use syntax the CLI's parser can't read yet (a syntax error, or a language feature newer than Dart 3.13), so screens and calls in them may be missing: wrap those screens in AppStorysScreen by hand (copy lib/appstorys_screen.dart from an integrate run), which doctor and status count wherever it is", unparsed)
	}
	if skippedNonAppFiles > 0 {
		skippedNote += fmt.Sprintf("; %d Swift file(s) outside the app target (extensions, frameworks, test bundles, local Swift packages) weren't checked — calls written there would not compile", skippedNonAppFiles)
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
		fix := func(kinds []string) (next, manual string) {
			if r.Note != "" {
				return "", r.Note
			}
			return fixFor(candidates, file, kinds, cmd, r.Screen)
		}

		switch r.TrackedAs {
		case "", "-":
			tracked.Status = CheckFail
			tracked.Reason = "no screen-tracking call in " + file
			tracked.Next, tracked.Manual = fix([]string{"screen"})
		case "<dynamic>":
			tracked.Status = CheckWarn
			tracked.Reason = "tracked with a non-literal name; campaigns target exact names, so confirm the runtime value matches the dashboard"
		default:
			tracked.Status = CheckPass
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
		case "root", "wrapper":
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
		return "UIViewController subclasses and SwiftUI views that hold a NavigationStack or set .navigationTitle"
	default:
		return "no screens on this platform yet"
	}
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
