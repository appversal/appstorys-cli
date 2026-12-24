# appstorys-cli

A command-line tool that finds, checks and fixes AppStorys SDK instrumentation in a mobile app. It reads your source, tells you what's missing or wrong, and can write the fix as a reviewable diff. It also ships an agent skill so an AI coding agent can do the same work by driving the CLI.

It runs on your machine. It makes no network calls unless you run `appstorys-cli link`, and after that only when you ask with `status --push`. On iOS, `--apply --build` runs `xcodebuild`, which may download your project's Swift packages; the CLI itself sends nothing.

## Why

The AppStorys SDK never tells you when it's misplaced. A missing overlay host, a screen that's never tracked, or a reserved event name doesn't crash anything: campaigns just silently stop rendering. Each platform also places init, overlay hosts and screen tracking differently. `appstorys-cli` looks for those mistakes directly and proposes the edits.

## Supported platforms

| Platform | `scan` `lint` `validate` `events list` | `doctor` | `init` | `integrate` |
| --- | --- | --- | --- | --- |
| Android (Kotlin, Compose and XML) | yes | manifest Activities | yes, including Gradle | Compose `NavHost`, Activities |
| Flutter (Dart) | yes | `MaterialApp(routes:)`, `go_router`, `AppStorysScreen` uses | `main()` | `initState` + existing `Stack`; stateless screens via a generated `AppStorysScreen` route wrapper |
| React Native (TS/JS) | yes | React Navigation (JSX, static API, version 4 maps), Expo Router, react-native-navigation, an app's own `{ Name: { screen: X } }` map | where the app starts, on mount | wraps each return in `<AppStorys.Screen>` |
| iOS (Swift, SwiftUI + UIKit) | yes | UIViewController subclasses | yes | UIViewController `viewDidAppear`, SwiftUI root view |

Only the latest SDK version of each platform is supported. `appstorys-cli version` prints them.

A project is detected from files at `--root`: `settings.gradle(.kts)` plus `build.gradle(.kts)` (Android), a `pubspec.yaml` mentioning Flutter, a `package.json` depending on `react-native`, or `Package.swift` / a `*.xcodeproj` (iOS). Point `--root` at the app itself, not a monorepo parent.

## Install

**macOS:**

```
brew install --cask appversal/tap/appstorys-cli
```

(Installing by the fully-qualified name in one command auto-trusts just this cask. A separate `brew tap` followed by `brew install --cask appstorys-cli` hits Homebrew's [tap trust](https://docs.brew.sh/Tap-Trust) prompt instead — that's a per-user Homebrew security gate for any non-official tap, not something we control, so this is the form to hand users.)

**Windows:**

```
scoop bucket add appversal https://github.com/appversal/scoop-bucket.git
scoop install appversal/appstorys-cli
```

**Linux, or building from source:** download a prebuilt archive from the [releases page](https://github.com/appversal/appstorys-cli/releases), or build with Go 1.25 or newer and a C compiler (tree-sitter needs cgo):

```
CGO_ENABLED=1 go build -o appstorys-cli ./cmd/appstorys-cli
./appstorys-cli version
```

Because of cgo, build once per OS and architecture.

## Quick start

```
appstorys-cli status --root ./my-app
```

```
STATUS  CHECK                    FILE:LINE                         DETAIL
pass    sdk.dependency           package.json:7                    AppStorys SDK dependency at the supported version
pass    init.present             src/App.tsx:12                    SDK init call exists
pass    init.single              src/App.tsx:12                    Exactly one init call
pass    init.location            src/App.tsx:12                    Init runs at the app's entry point
pass    screens.discovered       -                                 2 screen(s) discovered from React Navigation screens (JSX and static API); screens declared other ways aren't checked
pass    screen.tracked:Home      src/screens/HomeScreen.tsx:5      Screen Home is tracked
pass    screen.overlay:Home      src/screens/HomeScreen.tsx:5      Screen Home hosts AppStorys overlays
fail    screen.tracked:Settings  src/screens/SettingsScreen.tsx:4  no screen-tracking call in src/screens/SettingsScreen.tsx → run: appstorys-cli integrate --suggestion c0ce8dbed5d7 --diff --root ./my-app
fail    screen.overlay:Settings  src/screens/SettingsScreen.tsx:4  no overlay host in src/screens/SettingsScreen.tsx; campaigns on this screen won't render → run: appstorys-cli integrate --suggestion c0ce8dbed5d7 --diff --root ./my-app
pass    lint                     -                                 No lint errors or warnings

8 passed, 2 failed, 0 warnings, 0 unknown, 0 skipped. Not complete: fix the failures from the top down, then re-run status.
```

`status` is the integration checklist. Every check has a stable ID and one of five statuses: `pass`, `fail`, `warn`, `unknown` (the CLI couldn't tell, never counted as a pass) or `skip` (waits on an earlier check). A failing check names the command that previews its fix, or what to do by hand. It exits 1 when a check fails, and the integration counts as complete only when nothing fails, is unknown or is skipped. The checks underneath come from `doctor` and `lint`:

```
appstorys-cli doctor --root ./my-app
```

```
CHECK   SCREEN    FILE:LINE                         TRACKED AS   OVERLAY  STATUS
init    -         src/App.tsx:12                    -            -        pass
screen  Home      src/screens/HomeScreen.tsx:5      Home Screen  root     pass
screen  Settings  src/screens/SettingsScreen.tsx:4  -            missing  fail: not tracked
```

`doctor` exits 1 when a check fails. To fix what it found:

```
appstorys-cli init --root ./my-app                     # diff of the init call; add --apply to write it
appstorys-cli integrate --root ./my-app                # list suggestions
appstorys-cli integrate --root ./my-app --diff         # show every change
appstorys-cli integrate --root ./my-app --suggestion c0ce8dbed5d7 --apply
```

```
ID            KIND    FILE                            CONFIDENCE  REASON
c0ce8dbed5d7  screen  src/screens/SettingsScreen.tsx  0.90        Wrap SettingsScreen's returned JSX in <AppStorys.Screen name="Settings">, which also tracks the screen
```

Then check the result:

```
appstorys-cli status --root ./my-app
```

## Commands

| Command | What it does |
| --- | --- |
| `status` | The integration checklist: SDK dependency and version, init presence and placement, tracking and overlay host per discovered screen, and lint, each with a stable ID and the command that fixes it. `--format table\|json\|md` |
| `scan` | Lists every init, screen, event, overlay-host, placement and tag call site. `--kind`, `--name`, `--platform`, `--group-by name\|file`, `--format table\|json\|sarif\|md` |
| `lint` | Checks tracking mistakes: reserved event names, near-duplicate names, property keys that look like personal data, missing or duplicate init, and more. `--format table\|json\|sarif\|md` |
| `validate` | The CI gate: `lint`, but exits 1 on findings at or above `--fail-on error\|warning` |
| `events list` | The deduplicated events, screens and widget positions the app uses. `--only events\|screens\|positions` |
| `doctor` | Checks init placement, and screen tracking and overlay hosts on every screen it can discover |
| `init` | Adds the init call for the detected platform. A diff by default; `--apply` writes it |
| `integrate` | Suggests overlay hosts and screen tracking. `--only overlay\|screen`, `--min-confidence`, `--suggestion <id>`, `--diff`, `--apply` |
| `integrate placement` | Inserts one stories or widget placement exactly where you say: `--kind`, `--position`, `--at file:line` |
| `link` | Log in with a one-time code approved in the dashboard, and link the repo to your app. Writes a `link:` section to `.appstorys-cli.yaml` |
| `unlink` | Log this machine out (the repo's `link:` section stays) |
| `skill export` | Writes the agent skill (see below) |
| `config init` / `config check` | Writes a commented `.appstorys-cli.yaml` template / shows what each entry matches in the code |
| `version` | The CLI version and the SDK version supported for each platform |

Every command takes `--root <dir>` (default: the current directory) and `--config <file>`. `--format json` is available on `status`, `scan`, `lint`, `validate`, `doctor`, `integrate` and `events list`.

## How it edits your code

- **Diff first.** `init` and `integrate` print what they would change and write nothing until you pass `--apply`.
- **Clean git tree required.** `--apply` refuses (exit 5) if the tree has uncommitted changes, so any edit is one `git checkout` from undone.
- **Insert only, and idempotent.** It adds lines; it never deletes, renames or moves existing code. Running it again after applying proposes nothing.
- **Screen names and widget positions are never renamed.** They are campaign-targeting keys that must match the dashboard exactly. New names are derived from route or class names and shown for confirmation.
- **When unsure, it skips.** A screen whose structure it can't safely edit is left to `doctor` to report, not guessed at.
- **What it reads.** Source files and build files (`AndroidManifest.xml`, `build.gradle(.kts)`, `settings.gradle(.kts)`, Gradle version catalogs (`*.versions.toml`), `pubspec.yaml`, `pubspec.lock`, `package.json`, `package-lock.json`, and, for iOS, `project.pbxproj` and the project workspace's `Package.resolved` — for target membership and for the packages the project references). Never `.env*`, keystores, `local.properties` or `Info.plist` values. Event property values and init arguments are never extracted, only property names and inferred types.
- **Tokens.** The generated init call references a build-time value (`BuildConfig.APPSTORYS_API_TOKEN` on Android, `String.fromEnvironment('APPSTORYS_API_TOKEN')` on Flutter (SDK 5.0.4+; older Flutter SDKs take `APPSTORYS_APP_ID` and `APPSTORYS_ACCOUNT_ID` instead), `Config.X`, `process.env.EXPO_PUBLIC_X` or `process.env.X` on React Native, depending on whether the app uses react-native-config or Expo, with the same two shapes by SDK version, and the `AppStorysAPIToken` Info.plist key on iOS, where the SDK takes an API key; `init` wires that key to an empty `APPSTORYS_API_TOKEN` in `AppStorys.xcconfig`). The CLI never reads or writes a token's value.

## Dashboard progress

```
appstorys-cli link                        # once per machine; approve the code in the dashboard
appstorys-cli status --push               # check, then upload the checklist
appstorys-cli status --push --dry-run     # print exactly what would be sent, send nothing
appstorys-cli verify --user <id>          # prove it on a device with the SDK's Capture screen button
```

- **Login.** `link` uses a device code: it prints a URL and a code, and you approve it in the dashboard. The login is stored in the OS keychain (or, where there is none, a file only your user can read). `unlink` removes it.
- **What `link` writes.** A `link:` section in `.appstorys-cli.yaml` with your app's ID and name, and a random `path_key`. Commit it. `status --push` refuses to upload when you're logged in to a different account than the repo is linked to.
- **What is sent.** Check IDs, statuses, titles and reasons, screen, event and position names (they're the dashboard's targeting keys), the commit hash, whether the tree is dirty, whether it's the default branch, the CLI version, and who ran it (`--actor human|agent`). File paths and the branch name are HMAC-hashed with `path_key`, which is never sent, so the backend can't reverse them. No source code, no absolute paths, no tokens.
- **Failures.** A network or backend error prints a warning and leaves the exit code to the checks. Not being linked, or an expired login, is an error (exit 2).
- **`verify`.** Static checks can't prove what the running app sends. `verify` turns on screen capture for a test user (`--user`, the id your debug build signs in as; added as a test user if needed), so the app shows the SDK's "Capture screen" button after the next screen change. As you capture each screen, it's ticked off against the screen names in the code. A screen captured under a name no screen call uses fails: campaigns targeting the code's name would silently miss it. It waits up to `--wait` (10 minutes; Ctrl-C to finish early) and turns screen capture back off when it exits. With `--format json` it takes one snapshot and leaves capture on, for agents that check in several calls; `--keep-capture=false` ends it. `--push` uploads the code and device checks together.
- **Backend location.** Production by default (`https://backend.appstorys.com`, login at `https://auth.appstorys.com`). Override with `api.url`, `api.auth_url` and `api.client_id` in `.appstorys-cli.yaml`, or `APPSTORYS_CLI_API_URL`, `APPSTORYS_CLI_AUTH_URL` and `APPSTORYS_CLI_CLIENT_ID`.

## Agent skill

```
appstorys-cli skill export --root ./my-app
```

writes `.claude/skills/appstorys-integration/` (or use `--dir`): a `SKILL.md` workflow for a coding agent, a reference file per platform, and `reference/output.md` with the JSON schemas and exit codes. It's generated by the binary, so it always matches the CLI and SDK versions that exported it; after upgrading the CLI, re-run with `--force` to refresh it. `SKILL.md` is plain Markdown, so it also works as instructions for agents without skill support.

The skill has the agent work through the `status` checklist from the top: preview each fix, apply it after your confirmation, and re-run `status` until it's complete or only manual items remain. It forbids reading secrets, editing `Info.plist`, renaming screens, and committing or stashing your changes.

## Configuration: tell the CLI about your setup

`.appstorys-cli.yaml` is optional and editable. It is where you tell the CLI what it can't infer: your own route helpers, screen-tracking widgets, analytics helpers, event classes, bootstrap function and env setup. `appstorys-cli config init` writes a commented template that changes nothing until you uncomment a line; unknown keys are an error, so a typo never silently does nothing. `appstorys-cli config check` shows what each entry matched in the code, and fails when one matches nothing.

```yaml
version: 1
init:
  entry: bootstrap                    # the function init goes in (default: the one all entry files call, else main)
  after: "await Firebase.initializeApp("   # put init after the first statement containing this
  token_expr: Env.appstorysKey        # read the key your way (envied, dotenv, flavor config)
  user_id_expr: currentUser.id        # and the user id, when it's known there
  # app_id_expr / account_id_expr: for SDKs before 5.0.4
screens:
  route_helpers:                      # your calls that take the screen widget
    - call: buildScreenRoute          # buildScreenRoute(screen: const SettingsScreen())
      widget_arg: screen              # a parameter name, or a position (0)
    - call: push                      # context.push(() => const HomePage())
      widget_arg: 0
  trackers:                           # your widgets that already track a screen and host overlays
    - widget: TrackedPage
      name_arg: title
  extra: [ReaderScreen]               # screens no route shows
  ignore: [SplashScreen]              # never screens
  names: { HomePage: Home }           # the name campaigns target
wrappers:                             # your analytics helpers
  - name: Analytics.log               # top-level function or static method
    concept: event
    name_arg: 0
    props_arg: 1
  - method: track                     # instance method, on these receivers
    receivers: [analyticsRepository]
    concept: event
    name_arg: 0
    props_arg: properties
events:
  classes:                            # event objects: subclass constructors pass the name up
    - base: AnalyticsEvent
      name_arg: 0
      props_arg: properties
receivers: [App.appStorys]            # other names for the SDK singleton
rules: { pii-property: error, dynamic-name: off }   # per-rule severity: error | warning | info | off
```

`wrappers`, `screens.trackers`, `receivers` and `rules` apply on every platform; `init`, `screens.route_helpers`, `extra`, `ignore` and `names` on Flutter and React Native; `events.classes` on Flutter; `screens.route_tables` on React Native, where a "widget" is a component:

```yaml
screens:
  route_helpers:
    - call: addScreen                 # addScreen('Home', {}, HomeScreen), or a JSX element's props
      name_arg: 0
      widget_arg: 2                   # or 0.component: a property of an object argument
  route_tables:
    - object: routeScreens            # const routeScreens = { Home: { Component: HomeScreen } }
      component_key: Component        # leave out when the values are the components
wrappers:
  - name: trackEvent
    name_arg: 0.action                # trackEvent({ action: 'tapped', id })
```

 `api` (`url`, `auth_url`, `client_id`) points the CLI at a different backend, and `link` is written by `appstorys-cli link` (see *Dashboard progress*). `platforms`, `include`, `exclude`, `naming` and `integrate` are parsed but not applied yet.

## JSON output and exit codes

Every `--format json` command writes `{ "schemaVersion": 1, "data": ... }`; an empty result is `[]`. Field-by-field schemas are in the exported skill's `reference/output.md`.

| Code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | `status`, `lint`, `validate` or `doctor` found errors or failing checks |
| 2 | Usage or config error |
| 3 | No project detected under `--root`, or the platform isn't supported by that command |
| 4 | Reserved for event registration (not in this version) |
| 5 | Refused: a dirty git tree (or a directory that is not a git repository) for `--apply`, `skill export` would overwrite a differing file without `--force`, or the repo is linked to a different app than the logged-in account |

Failures other than exit 1 print `error: ...` on standard error.

## In CI

```
appstorys-cli validate --root ./my-app --fail-on warning --format sarif > appstorys.sarif
```

`validate` never edits files. SARIF works with code-scanning annotations.

## Limitations

- **iOS symbols come from the binary SDK.** The SDK ships as an xcframework with no Swift source, so `internal/symbols/ios.yaml` is generated from the released `.swiftinterface`. Symbols are limited to what that interface exposes.
- **iOS screens are discovered from UIKit view controllers.** SwiftUI destination discovery (`NavigationLink`, `.navigationDestination`, `TabView`, `.sheet`) isn't implemented yet — the same block-containment gap the Android side has for Compose `NavHost`. A SwiftUI app still gets the init, overlay-host and lint checks.
- **iOS screens are only discovered in the app target.** Every iOS command reads the project's `project.pbxproj` — the sources each target compiles, or the folders an Xcode 16 project synchronises into it — and skips the Swift files that belong only to another target: an app extension, a framework, a test bundle. An app-extension view controller is not a screen of the app (nothing renders it for a campaign), and the extension cannot import the SDK, so a tracking call suggested there would not compile. `status` says how many files it skipped. A file no target claims, a file a synchronised folder's exception names, and a project the CLI cannot read, are all still checked.
- **iOS has no per-screen overlay host.** There is one `.withAppStorysOverlays()` on the root view (or `attachOverlaysToKeyWindow()`), so the overlay column in `doctor` is app-wide.
- **iOS package and key wiring are written by `init`; the key itself is yours.** `init` writes the init call with its `import AppStorys_iOS`, and adds the AppStorys_iOS package to `project.pbxproj` — the reference, the project's reference list, the app target's product dependency and a build file in its frameworks phase — and skips a project whose application targets all link the SDK — a build file for the product in the frameworks phase, from a package reference that resolves; a local-path package counts when its folder exists and its manifest declares the product — completing the wiring when the package is referenced but nothing links it. It also creates `AppStorys.xcconfig` (an empty `APPSTORYS_API_TOKEN` for you to fill) and, when the app target has no Info.plist of its own, `AppStorys-Info.plist`, which carries the value into the generated Info.plist; an existing `Info.plist` is never edited. `--apply` ends with an integration report, and `--apply --build` compiles the app for the iOS Simulator and reports the result.
- **`doctor` and `integrate` are heuristics.** They match a screen to its source file, and only see routes registered the common way: manifest Activities and Compose `NavHost` (Android), `MaterialApp(routes:)` and `go_router`'s `GoRoute` including nested routes (Flutter), React Navigation's JSX and static APIs, Expo Router files and react-native-navigation registrations (React Native, which follows imports to each component and name). Routes registered through `onGenerateRoute` or `Navigator.push` aren't seen; on React Native, a screen whose name or component is computed at runtime is reported, not guessed. Screens registered in files nothing in the app imports are left out and counted by `doctor` and `status`; `screens.extra` brings one back. `status` fails when the app's React Native is older than 0.70 or its React older than 18, which the SDK requires.
- **Run it in the app's folder.** At the top of a monorepo the CLI names the apps it finds inside and the `--root` to use.
- **Dependency setup is automated on Android and iOS.** Flutter (`pubspec.yaml`, desugaring) and React Native (npm packages and peer dependencies, Babel plugin, root wrappers, `appstorys.d.ts`) are printed as manual steps by `init`, and again after `--apply`.
- **Flutter `init` leaves the user id empty** on SDKs before 5.0.4, where `initialize` takes `(appId, accountId, userId)`: replace `''` with the signed-in user's id, since the SDK tracks nothing for an empty one.
- **No event suggestions.** The CLI finds and lints event calls but doesn't propose where to add them, and there's no `events register` yet, so nothing is sent to AppStorys.
- Names are read from string literals. On Flutter they are also read from string constants (`static const`, top-level `const`) and through one-hop helpers: a function or static method that passes its parameter straight to `event:` has its callers' names listed instead. Instance-method helpers aren't followed. `events list` lists every name it can't determine as `(unresolved)` with its call sites, and marks reserved names.

## Development

```
CGO_ENABLED=1 go build ./...
CGO_ENABLED=1 go test ./...
```

Small hand-written apps for every platform and scenario live in `testdata/fixtures/`; the tests run the scan, lint, doctor, init, integrate and skill commands against them, including that applied edits still parse and that a second run changes nothing. SDK facts (symbols, reserved event names) are data in `internal/symbols/*.yaml`, not Go code.

The original feature plan, roadmap and open questions are in [`docs/task-context.md`](docs/task-context.md).

## License

[MIT](LICENSE)
