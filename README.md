# appstorys-cli

A command-line tool that finds, checks and fixes AppStorys SDK instrumentation in a mobile app. It reads your source, tells you what's missing or wrong, and can write the fix as a reviewable diff. It also ships an agent skill so an AI coding agent can do the same work by driving the CLI.

It runs on your machine. Once a day it asks GitHub whether a newer version of the CLI is out (see [Updates](#updates)). Otherwise it makes no network calls unless you run `appstorys-cli link`, and after that only when you ask with `status --push`, `verify` or `token`. On iOS, `--build`, `--run` and `setup --apply` run `xcodebuild`, which may download your project's Swift packages, and `--run` starts your app on a simulator, where the SDK logs in to AppStorys as it always does; the CLI itself sends nothing.

## Why

The AppStorys SDK never tells you when it's misplaced. A missing overlay host, a screen that's never tracked, or a reserved event name doesn't crash anything: campaigns just silently stop rendering. Each platform also places init, overlay hosts and screen tracking differently. `appstorys-cli` looks for those mistakes directly and proposes the edits.

## Supported platforms

| Platform | `scan` `lint` `validate` `events list` | `doctor` | `init` | `integrate` |
| --- | --- | --- | --- | --- |
| Android (Kotlin, Compose and XML) | yes | manifest Activities | yes, including Gradle | Compose `NavHost`, Activities |
| Flutter (Dart) | yes | `MaterialApp(routes:)`, `go_router`, `AppStorysScreen` uses | `main()` | a generated `AppStorysScreen` around each screen; `initState` + existing `Stack` where one can't be wrapped |
| React Native (TS/JS) | yes | React Navigation (JSX, static API, version 4 maps), Expo Router, react-native-navigation, an app's own `{ Name: { screen: X } }` map | where the app starts, on mount | wraps each return in `<AppStorys.Screen>` |
| iOS (Swift, SwiftUI + UIKit) | yes | UIViewController subclasses, SwiftUI views found by shape or by what shows them | yes | UIViewController `viewDidAppear`, SwiftUI screens, the overlay host in SwiftUI and UIKit |

Only the latest SDK version of each platform is supported, plus older ones whose calls were checked. `appstorys-cli version` prints the first, and `status` names them all when the app uses another.

A project is detected from files at `--root`: `settings.gradle(.kts)` plus `build.gradle(.kts)` (Android), a `pubspec.yaml` mentioning Flutter, a `package.json` depending on `react-native`, or `Package.swift`, a `*.xcodeproj`, a Tuist manifest or an XcodeGen `project.yml` (iOS). Point `--root` at the app itself, not a monorepo parent.

## Install

**macOS:**

```
brew install --cask appversal/tap/appstorys-cli
```

(Installing by the fully-qualified name in one command auto-trusts just this cask. A separate `brew tap` followed by `brew install --cask appstorys-cli` hits Homebrew's [tap trust](https://docs.brew.sh/Tap-Trust) prompt instead — that's a per-user Homebrew security gate for any non-official tap, not something we control, so this is the form to hand users.)

Or, without Homebrew:

```
curl -fsSL https://get.appstorys.com/install.sh | sh
```

That script picks the build for your machine, verifies it against the release's `checksums.txt` before installing anything, and installs to `/usr/local/bin` using `sudo`. If that directory is not writable and `sudo` is unavailable, it installs to `~/.local/bin` instead, and it tells you when the directory it used is not on your `PATH`. Set `APPSTORYS_CLI_INSTALL_DIR` to choose the directory yourself, or `APPSTORYS_CLI_VERSION` to pin a version instead of the latest.

If you already installed with Homebrew, uninstall the cask first (`brew uninstall --cask appstorys-cli`). On Apple Silicon the cask's binary is in `/opt/homebrew/bin`, which normally precedes `/usr/local/bin` on `PATH`, so the copy this script installs would be shadowed and you would keep running the older one. On Intel Homebrew's own bin *is* `/usr/local/bin`, so this script would overwrite the cask's binary in place and leave Homebrew's record of it stale.

It is also the way round a Gatekeeper refusal: `curl` does not set the `com.apple.quarantine` attribute, and that attribute — not the binary — is what Gatekeeper's check is keyed on. Homebrew sets it on what a cask installs, so while a release's notarization ticket is still pending, `brew install --cask` can be refused with *"Apple could not verify …"* and this form installs the same binary without the prompt. `--no-quarantine` is not an option any more — Homebrew deprecated it in 5.0.0 and removed the code in July 2026, so current `brew` rejects the flag.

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

## Updates

When a newer version of the CLI is out, every command ends with a line that names it and the command that installs it:

```
Update available: appstorys-cli 1.0.4 (this is 1.0.3). To update: brew upgrade --cask appstorys-cli
```

It goes to stderr, so what a script reads from stdout doesn't change. `version` prints it on stdout, and `status --format json` has it in `Update`, for agents. The CLI never updates itself.

The check asks GitHub for the latest release at most once a day, and sends nothing about you, your app or the version you have. Offline, a command waits for it at most 1.5 seconds, once an hour. It is off with `--quiet`, when `CI` is set, in a build from source, and when `APPSTORYS_CLI_NO_UPDATE_CHECK=1` is set.

For the SDK, `sdk.dependency` in `status` says when the app uses an older version than the newest this CLI knows.

## Quick start

To add AppStorys in one go:

```
appstorys-cli setup --root ./my-app            # shows every change, writes nothing
appstorys-cli setup --root ./my-app --apply    # writes them; on iOS it also builds the app
```

It does what `init` and `integrate` do, one after the other, and ends with one report: how each step went, every file changed and what is left to you. If a step fails it stops there, says so and says how to take back what it wrote. On iOS, `--run` also starts the app on a simulator and says whether AppStorys started.

To see where an app stands:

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
| `status` | The integration checklist: SDK dependency and version, init presence and placement, tracking and overlay host per discovered screen, the SDK import, and lint, each with a stable ID and the command that fixes it. `--format table\|json\|md` |
| `scan` | Lists every init, screen, event, overlay-host, placement and tag call site. On Flutter any `ValueKey<String>` can be a campaign's target, and most are the app's own, so they are only counted; `--kind widget-key` lists them. `--kind`, `--name`, `--platform`, `--group-by name\|file`, `--format table\|json\|sarif\|md` |
| `lint` | Checks tracking mistakes: reserved event names, near-duplicate names, property keys that look like personal data, missing or duplicate init (a warning when there is a call the CLI can't read), a file that calls `AppStorys` without importing it, an iOS app that doesn't link the SDK package, and more. `--format table\|json\|sarif\|md` |
| `validate` | The CI gate: `lint`, but exits 1 on findings at or above `--fail-on error\|warning` |
| `events list` | The deduplicated events, screens and widget positions the app uses. `--only events\|screens\|positions` |
| `setup` | `init` and `integrate` together, then on iOS a build (`--build=false` to leave it out) and, with `--run`, a run on the simulator. A dry run by default; `--apply` writes |
| `doctor` | Checks init placement, the SDK import (and on iOS that the package is linked), and screen tracking and overlay hosts on every screen it can discover; on iOS it says what made each type a screen, and `--run` builds the app and says whether AppStorys starts in it |
| `init` | Adds the init call for the detected platform. A diff by default; `--apply` writes it. On iOS, `--build` and `--run` check the result |
| `integrate` | Suggests overlay hosts and screen tracking. `--only overlay\|screen`, `--min-confidence` (default: `integrate.min_confidence` in the config), `--suggestion <id>`, `--diff`, `--apply`, and on iOS `--build` and `--run` |
| `integrate placement` | Inserts one stories or widget placement exactly where you say, with the SDK import on Flutter and React Native, unless the file already has it: `--kind`, `--position`, `--at file:line` |
| `sweep` | React Native: lists what the integration probably missed, for you or your agent to check in the code: screens shown outside the navigator, route tables it couldn't read, analytics calls AppStorys doesn't get. A lead is a question, not a failure, so it exits 0 either way. `--kind`, `--all` (dismissed ones too), `--format table\|json\|md` |
| `sweep dismiss` / `sweep restore` | Leaves leads out, saying why (`sweep dismiss <id>... --reason "..."`) / brings them back. The decision is saved in `.appstorys-cli.yaml`; commit it |
| `link` | Log in with a one-time code approved in the dashboard, and link the repo to your app. Writes a `link:` section to `.appstorys-cli.yaml` |
| `unlink` | Log this machine out (the repo's `link:` section stays) |
| `token create` | Mint an SDK API key for the linked app and print it once, alone on stdout (`--name`, `--scopes`, `--expires-at`). The CLI never stores the value |
| `token list` / `token revoke` | The account's SDK API keys — the same rows the dashboard's API keys page shows; `--format table\|json` on `list` / revoke one by its id or key id |
| `skill export` | Writes the agent skill (see below) |
| `config init` / `config check` | Writes a commented `.appstorys-cli.yaml` template / shows what each entry matches in the code |
| `version` | The CLI version and the SDK version supported for each platform |

Every command takes `--root <dir>` (default: the current directory) and `--config <file>`. `--format json` is available on `status`, `scan`, `lint`, `validate`, `doctor`, `integrate`, `events list`, `sweep`, `verify` and `token list`.

## How it edits your code

- **Diff first.** `setup`, `init` and `integrate` print what they would change and write nothing until you pass `--apply`.
- **Clean git tree required.** `--apply` refuses (exit 5) if the tree has uncommitted changes, so any edit can be undone with git. Only `.appstorys-cli.yaml` may have changed, since `--apply` never edits it. To undo an edit, restore the files it changed by name (`git restore <file>...`), not the whole tree, or you lose the settings and sweep decisions you haven't committed.
- **Insert only, and idempotent.** It adds lines; it never deletes, renames or moves existing code. Running it again after applying proposes nothing.
- **Screen names and widget positions are never renamed.** They are campaign-targeting keys that must match the dashboard exactly. New names are derived from route or class names (in SwiftUI, first from the screen's own literal title or tab label) and shown for confirmation; `integrate` points out names that are nearly the same.
- **When unsure, it skips.** A screen whose structure it can't safely edit is left to `doctor` to report, not guessed at.
- **What it reads.** Source files and build files (`AndroidManifest.xml`, `build.gradle(.kts)`, `settings.gradle(.kts)`, Gradle version catalogs (`*.versions.toml`), `pubspec.yaml`, `pubspec.lock`, `package.json`, `package-lock.json`, and, for iOS, `project.pbxproj`, an XcodeGen `project.yml` and the project workspace's `Package.resolved` — for target membership and for the packages the project references). Of an iOS app's own `Info.plist` it reads only whether the `AppStorysAPIToken` entry is there. Never `.env*`, keystores, `local.properties` or `Info.plist` values. Init arguments are never extracted, and of event properties only names and inferred types are listed. `sweep`, and `scan`, `doctor` and `status` for a name that isn't a plain string, show short pieces of source on this machine, with strings and long numbers in them replaced by `***`, except the event or screen name itself, property names and import paths. `status --push` sends none of those pieces.
- **Tokens.** The generated init call references a build-time value (`BuildConfig.APPSTORYS_API_TOKEN` on Android, `String.fromEnvironment('APPSTORYS_API_TOKEN')` on Flutter (SDK 5.0.4+; older Flutter SDKs take `APPSTORYS_APP_ID` and `APPSTORYS_ACCOUNT_ID` instead), `Config.X`, `process.env.EXPO_PUBLIC_X` or `process.env.X` on React Native, depending on whether the app uses react-native-config or Expo, with the same two shapes by SDK version). On iOS it passes the placeholder `"YOUR_API_KEY"`, as the SDK's documentation does, for you to replace; set `init.token_expr` first to have it read the key from somewhere else, such as a file you don't commit. The CLI never reads or writes a token's value in your project; `token create` mints a new key and prints it to you once, and stores nothing.

## Dashboard progress

```
appstorys-cli link                        # once per machine; approve the code in the dashboard
appstorys-cli status --push               # check, then upload the checklist
appstorys-cli status --push --dry-run     # print exactly what would be sent, send nothing
appstorys-cli verify --user <id>          # prove it on a device with the SDK's Capture screen button
appstorys-cli token create --name laptop  # mint an SDK API key; printed once
```

- **Login.** `link` uses a device code: it prints a URL and a code, and you approve it in the dashboard. The login is stored in the OS keychain (or, where there is none, a file only your user can read). `unlink` removes it.
- **What `link` writes.** A `link:` section in `.appstorys-cli.yaml` with your app's ID and name, and a random `path_key`. Commit it. `status --push` refuses to upload when you're logged in to a different account than the repo is linked to.
- **SDK API keys.** `token create --name <label>` mints a key for the linked app and prints the `apstr_live_…` token once, alone on stdout; the backend keeps only its hash and the CLI stores nothing, so copy it into the app's build config. `token list` shows the account's keys and `token revoke <id|key-id>` revokes one — the SDK stops authenticating with it once the backend's key cache refreshes. The same keys are on the dashboard's API keys page.
- **What is sent.** Check IDs, statuses, titles and reasons, screen, event and position names (they're the dashboard's targeting keys), the commit hash, whether the tree is dirty, whether it's the default branch, the CLI version, and who ran it (`--actor human|agent`). File paths and the branch name are HMAC-hashed with `path_key`, which is never sent, so the backend can't reverse them. No source code, no absolute paths, no tokens.
- **Failures.** A network or backend error prints a warning and leaves the exit code to the checks. Not being linked, or an expired login, is an error (exit 2).
- **`verify`.** Static checks can't prove what the running app sends. `verify` turns on screen capture for a test user (`--user`, the id your debug build signs in as; added as a test user if needed), so the app shows the SDK's "Capture screen" button after the next screen change. As you capture each screen, it's ticked off against the screen names in the code. A screen captured under a name no screen call uses fails: campaigns targeting the code's name would silently miss it. It waits up to `--wait` (10 minutes; Ctrl-C to finish early) and turns screen capture back off when it exits. With `--format json` it takes one snapshot and leaves capture on, for agents that check in several calls; `--keep-capture=false` ends it. `--push` uploads the code and device checks together.
- **Backend location.** Production by default (`https://backend.appstorys.com`, login at `https://auth.appstorys.com`). Override with `api.url`, `api.auth_url` and `api.client_id` in `.appstorys-cli.yaml`, or `APPSTORYS_CLI_API_URL`, `APPSTORYS_CLI_AUTH_URL` and `APPSTORYS_CLI_CLIENT_ID`.

## Agent skill

```
appstorys-cli skill export --root ./my-app
```

writes `.claude/skills/appstorys-integration/` (or use `--dir`): a `SKILL.md` workflow for a coding agent, a reference file per platform, and `reference/output.md` with the JSON schemas and exit codes. It's generated by the binary, so it always matches the CLI and SDK versions that exported it; after upgrading the CLI, re-run with `--force` to refresh it. `SKILL.md` is plain Markdown, so it also works as instructions for agents without skill support.

The skill has the agent work through the `status` checklist from the top: preview each fix, apply it after your confirmation, and re-run `status` until it's complete or only manual items remain. Then it runs `sweep`, reads the code behind each lead, and settles it: a setting or an edit you approve, or a dismissal with a reason. On platforms the sweep doesn't cover, it searches the code itself. The skill forbids reading secrets, editing `Info.plist`, renaming screens, and committing or stashing your changes.

## Configuration: tell the CLI about your setup

`.appstorys-cli.yaml` is optional and editable. It is where you tell the CLI what it can't infer: your own route helpers, screen-tracking widgets, analytics helpers, event classes, bootstrap function and env setup. `appstorys-cli config init` writes a commented template that changes nothing until you uncomment a line; unknown keys are an error, so a typo never silently does nothing. `appstorys-cli config check` shows what each entry matched in the code, and fails when one matches nothing.

```yaml
version: 1
init:
  entry: bootstrap                    # the function init goes in (default: the one all entry files call, else main)
  after: "await Firebase.initializeApp("   # put init after the first statement containing this
  token_expr: Env.appstorysKey        # read the key your way (envied, dotenv, flavor config)
  user_id_expr: currentUser.id        # and the user id, when it's known there (not on Android)
  key_confirmed: true                 # you have set the API key where init reads it, in every build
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
platforms: [ios]                      # only these: android, flutter, react-native, ios
include: [Sources]                    # only source files here
exclude: [Sources/Legacy, "*.g.dart"] # and none of these
integrate: { min_confidence: 0.6 }    # the default of integrate --min-confidence
rules: { pii-property: error, dynamic-name: off }   # per-rule severity: error | warning | info | off
sweep:                                # written by sweep dismiss: leads you read and decided to leave
  dismissed:
    - id: 3f9a1c7e                    # only the ID is matched
      kind: screen-elsewhere
      symbol: SplashScreen
      reason: shown for under a second at launch
```

`platforms`, `include`, `exclude`, `integrate`, `wrappers`, `screens.trackers`, `receivers` and `rules` apply on every platform; `init.token_expr` on every platform and `init.user_id_expr` on all but Android; the rest of `init`, `screens.route_helpers`, `extra`, `ignore` and `names` on Flutter and React Native; `init.key_confirmed` on every platform; `events.classes` on Flutter; `sweep` on React Native; `screens.route_tables` on React Native too, where a "widget" is a component:

```yaml
screens:
  route_helpers:
    - call: addScreen                 # addScreen('Home', {}, HomeScreen), or a JSX element's props
      name_arg: 0
      widget_arg: 2                   # or 0.component: a property of an object argument
  route_tables:
    - object: routeScreens            # const routeScreens = { Home: { Component: HomeScreen } }
      component_key: Component        # leave out when the values are the components
```

An argument is given by position (`0`) or name (`event`; in Swift, a label). An entry that no call could match is an error, and `lint` says so when a call lacks the argument. On every platform but Flutter, a path after it reads a property of an object. When a call's object doesn't have the path of `props_arg`, the object's own properties are listed. The CLI doesn't see properties that a helper adds by handing the object to another function, as in `enrich(p)`:

```yaml
wrappers:
  - name: trackEvent
    name_arg: 0.action                # trackEvent({ action: 'tapped', id }); 0.meta.action for a nested one
  - method: track
    receivers: [analytics]            # required with method
    concept: event
    name_arg: event.key               # analytics.track(event: .open), where open has a key
```

A function called without a receiver, `self.track(...)` and `this.track(...)` included, is declared with `name:`.

**Which files are read.** `include` and `exclude` take paths from the app's root, with `*` and `**`; a pattern without a slash matches a file or folder name anywhere, one that matches a folder covers everything in it, and `exclude` wins. They apply to every command that reads source: nothing in a file left out is listed, checked or edited, and `status` says how many there are. Constants and helpers declared there still give the other files' calls their names. Build files, manifests and dependencies are read either way, and build output, `node_modules`, `Pods` and what `.gitignore` names are always skipped. `platforms` limits detection, and `scan --platform` overrides it.

`api` (`url`, `auth_url`, `client_id`) points the CLI at a different backend, and `link` is written by `appstorys-cli link` (see *Dashboard progress*). `naming` and `integrate.flows` are parsed but not applied yet.

## JSON output and exit codes

Every `--format json` command writes `{ "schemaVersion": 1, "data": ... }`; an empty result is `[]`. Field-by-field schemas are in the exported skill's `reference/output.md`.

| Code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | `status`, `lint`, `validate` or `doctor` found errors or failing checks, `--build` didn't compile, or `--run` didn't see AppStorys start (it failed, or the log didn't say) |
| 2 | Usage or config error |
| 3 | No project detected under `--root`, or the platform isn't supported by that command |
| 4 | Reserved for event registration (not in this version) |
| 5 | Refused: a git tree with uncommitted changes other than to `.appstorys-cli.yaml` (or a directory that is not a git repository) for `--apply`, `skill export` would overwrite a differing file without `--force`, or the repo is linked to a different app than the logged-in account |

Failures other than exit 1 print `error: ...` on standard error.

## In CI

```
appstorys-cli validate --root ./my-app --fail-on warning --format sarif > appstorys.sarif
```

`validate` never edits files. SARIF works with code-scanning annotations.

## Limitations

- **iOS symbols come from the binary SDK.** The SDK ships as an xcframework with no Swift source, so `internal/symbols/ios.yaml` is generated from the released `.swiftinterface`. Symbols are limited to what that interface exposes.
- **iOS screens are UIKit view controllers, and SwiftUI views found by shape:** a `View` whose `body` creates a `NavigationStack`, `NavigationView` or `NavigationSplitView` (or the app's own container named after one) or sets `.navigationTitle`, and a view the app shows through `NavigationLink`, `.navigationDestination`, `.sheet`, `.fullScreenCover` or as a `TabView`'s child, looking through `Group` and `if`/`switch`. Rows, labels and helper views aren't screens. `doctor` and `integrate` say which it was for each, and on what line. A view reached another way (a variable, a function the CLI can't follow, a `UIHostingController`) isn't seen.
- **Screens in a local Swift package are tracked where the app shows them.** The package can't import the SDK, so the call goes on the view in the app target's own file, never in the package. One the app target never shows itself is counted by `status` and `doctor`, not edited.
- **The overlay host in a UIKit app** goes after the one `makeKeyAndVisible()` of the app's launch. With a storyboard, several windows or a call inside a closure there is no place sure to be right, so `integrate` prints the step.
- **iOS screens are only discovered in the app target.** Every iOS command reads the project's `project.pbxproj` — the sources each target compiles, or the folders an Xcode 16 project synchronises into it — and skips the Swift files that belong only to another target: an app extension, a framework, a test bundle. An app-extension view controller is not a screen of the app (nothing renders it for a campaign), and the extension cannot import the SDK, so a tracking call suggested there would not compile. `status` says how many files it skipped. A file no target claims, a file a synchronised folder's exception names, and a project the CLI cannot read, are all still checked.
- **iOS has no per-screen overlay host.** There is one `.withAppStorysOverlays()` on the root view (or `attachOverlaysToKeyWindow()`), so the overlay column in `doctor` is app-wide.
- **Tuist projects** (`Project.swift` or `Workspace.swift`) are read from their manifests: a target whose `product` or `sources` is computed isn't read, and its files are treated as the app's. Tuist writes the Xcode project, so `init` adds the call and prints the package steps instead of editing `project.pbxproj`.
- **XcodeGen projects** are read from `project.yml` when there is no `.xcodeproj`, and a generated project is never edited. `init` adds the package to `project.yml` when that is a matter of adding lines: one iOS app target, no `include`, templates or anchors. Otherwise it prints what to add. Wiring the API key and running `xcodegen generate` are printed as steps, and the build is left out until that is done. Other generators need the generated `.xcodeproj` to be there.
- **Older AppStorys integrations are reported, not migrated.** `status` and `doctor` fail an `initialize` call whose arguments fit another SDK version (on Android, whose old signature isn't confirmed, a call that passes an app id and an account id gets a warning that it looks like an older SDK's; only plain reads of a value whose name says which id it is are recognised, such as `BuildConfig.APP_ID`, `getString(R.string.app_id)` or `if (DEBUG) DEV_APP_ID else APP_ID`), and `status` warns of an AppStorys package that isn't this SDK's. With no init call, `status` and `init` list the `AppStorys` calls the CLI doesn't know, since one may be an older init. Beside an older Android call, `init` says what to pass now and leaves out the Gradle lines for the key. A removed or renamed method in an app whose init is right isn't reported, nor is a key written into the source. The CLI never removes or rewrites existing calls.
- **iOS: `init` writes the package and the init call; the key is yours to fill in.** It writes the call in a `.task` on the SwiftUI root view, as the SDK documents, with `YOUR_API_KEY` and `YOUR_USER_ID` in it for you to replace; an app without a root view it can find, such as a UIKit one, gets it in the init of its `@main` App or app delegate. No file is created for the key, and neither build settings nor an `Info.plist` are changed for it. It writes the init call with its `import AppStorys_iOS`, and adds the AppStorys_iOS package to `project.pbxproj` — the reference, the project's reference list, the app target's product dependency and a build file in its frameworks phase — and skips a project whose application targets all link the SDK — a build file for the product in the frameworks phase, from a package reference that resolves; a local-path package counts when its folder exists and its manifest declares the product — completing the wiring when the package is referenced but nothing links it. `status` fails `init.key` and `init.user_id` while a placeholder is there, and every `init` run repeats the step. An app that version 1.0.1 or earlier set up keeps its `AppStorys.xcconfig` wiring, which goes on working: there the CLI never reads the key's value, so `init.key` is `unknown`, and `status` isn't complete, until you set `init.key_confirmed: true`. When the init call gets the key only from the app's own `Info.plist` and that has no `AppStorysAPIToken` entry, `init.key` fails, whatever you confirmed; it fails only when nothing in the build could add the entry. Where the plist is preprocessed, a script build phase mentions one, or the app target has a script phase with a command the CLI doesn't know to be harmless (it knows SwiftLint, Crashlytics and the like), it stays `unknown`. Pass the signed-in user's id as `userID`, or one the app makes once and saves (`init.user_id_expr` writes it for you): an id that is new on every launch, such as `UUID()`, counts as a new user each time. `--apply` ends with an integration report, and `--apply --build` compiles the app for the iOS Simulator, signed ad hoc (no certificate or team needed) because the SDK uses the keychain, and reports the result.
- **What `--run` can and can't tell.** It installs the app that was just built on a simulator (one that is on, else the first iPhone of the newest iOS; `--simulator` picks one), launches it, reads the SDK's own log for up to 30 seconds and closes the app. It passes only when the SDK says it authenticated. It fails when the SDK reports an error or an empty key, or the app stops. Anything else, silence included, is "could not tell", which also exits 1: an app that starts AppStorys after a login looks like that. The SDK says little unless its log level is raised, so the CLI loads a small library into that one launch to raise it; nothing is added to your source, project or build. Log lines are never printed or saved, and anything in an error that could be a key or a token is hidden. It is about the Debug build, and doesn't set `init.key_confirmed`.
- **`doctor` and `integrate` are heuristics.** They match a screen to its source file, and only see routes registered the common way: manifest Activities and Compose `NavHost` (Android), `MaterialApp(routes:)` and `go_router`'s `GoRoute` including nested routes (Flutter), React Navigation's JSX and static APIs, Expo Router files and react-native-navigation registrations (React Native, which follows imports to each component and name). Routes registered through `onGenerateRoute` or `Navigator.push` aren't seen; on React Native, screens registered in a loop over a list or object in the source are read one by one, and a screen whose name or component is computed at runtime is reported, not guessed. When the CLI sees a registration or a route table it can't read, `status` warns (`screens.unread`) and prints the `screens` settings to add. Screens registered in files nothing in the app imports are left out and counted by `doctor` and `status`; `screens.extra` brings one back. `status` fails when the app's React Native is older than 0.70 or its React older than 18, which the SDK requires.
- **On Flutter, re-run `integrate` after upgrading the CLI.** It updates the `lib/appstorys_screen.dart` an earlier version wrote, or writes it again if it was deleted, and never touches one you edited; `status` (`screen.wrapper`) says which it is. The wrapper reports its screen again after Back and on a tab switch. Each return counts as a new visit, so a campaign on that screen sends `viewed` again. A screen that calls `trackScreen` in its own `initState` instead, as version 1.0.1 and earlier wrote for a stateful screen with a `Stack`, is reported only once and stays as it is: move it to an `AppStorysScreen` by hand if people can come back to it.
- **`sweep` covers React Native only, and its leads are guesses.** On other platforms it says it didn't check. When 40 leads from real apps were read, about half were real. It misses full screens whose name and folder don't look like a screen's, and events sent through a store, a queue or an injected object. When a file moves or a component is renamed, its lead comes back and the old decision is reported as matching nothing.
- **Run it in the app's folder.** At the top of a monorepo the CLI names the apps it finds inside and the `--root` to use.
- **Dependency setup is automated on Android and iOS.** Flutter (`pubspec.yaml`, and desugaring before SDK 5.0.4) and React Native (npm packages and peer dependencies, Babel plugin, root wrappers, `appstorys.d.ts`) are printed as manual steps by `init`, and again after `--apply`.
- **Flutter `init` leaves the user id empty** on SDKs before 5.0.4, where `initialize` takes `(appId, accountId, userId)`: replace `''` with the signed-in user's id, since the SDK tracks nothing for an empty one.
- **What the import check can't tell.** A file that gets `AppStorys` from a re-export, an alias or a type of its own passes. Where the name could come through a module the CLI can't read (a wildcard import of a library's package in Kotlin, a private Dart package), `status` names the files it didn't check. The Android composables (`overlayElements()`, `Stories`, `Widget`) aren't checked.
- **`integrate` can't always import `overlayElements()` on Android.** It adds the imports for `AppStorys` and `LaunchedEffect`. It doesn't know the package `overlayElements` is in, so it copies the import from another file of the app, or prints it as a step.
- **The CLI can't see whether the API key is set.** It doesn't read the environment, the build's arguments or the key's value in any file (of an iOS app's own `Info.plist`, only whether the entry is there), and with an empty one the app runs while the SDK does nothing. So `init.key` in `status` stays `unknown`, and the report incomplete, until you set `init.key_confirmed: true`. A key written in the init call passes, and an empty string there fails. For an older SDK's call that passes the app and account ids, the check is about both: one that is empty fails, and it passes only when both are written in the call. An old call on an SDK that takes a key (iOS 5.0.2 or later, React Native and Flutter 5.0.4 or later) fails `init.arguments` and has no `init.key`.
- **An init call the CLI can't read** is looked for in the source's text: one in a Java file, or on an instance. `init` and `setup` then add no second call and say where it is, and `init.present` in `status` is `unknown`, with the place, because the call isn't checked. `lint` and `validate` give a warning (`init-missing`) there, not an error. If the file isn't the app's own, add it to `exclude`.
- **The Application class is written only in Kotlin.** When the manifest names a class that is in Java, in a library, or doesn't extend `Application` directly, `init` prints which class to add the call to. It never adds a second `android:name`.
- **A diff hides what init calls are given.** In every diff the CLI prints, the strings in an AppStorys init call's arguments are shown as `***`, since they may be the key or the ids. So a printed diff may not work with `git apply`: use `--apply`, which writes the files with everything else in them unchanged. Names of environment variables, constants and resources stay visible. So do strings given to calls that don't look like an init (`Builder(...)`, `create(...)`), in a trailing lambda or in a comment outside the call, or that look like a name to look up.
- **Android `init` passes no user id**, because the CLI doesn't know that parameter's name on Android; it says so.
- **No event suggestions.** The CLI finds and lints event calls but doesn't propose where to add them, and there's no `events register` yet, so nothing is sent to AppStorys.
- Names are read from string literals. On Flutter they are also read from string constants (`static const`, top-level `const`) and through one-hop helpers: a function or static method that passes its parameter straight to `event:` has its callers' names listed instead. Instance-method helpers aren't followed. On Android, iOS and React Native the SDK is recognised by its import, and the app's own helpers are followed without any configuration: functions, methods, constructors and (React Native) hooks and components that pass a parameter or prop on to the SDK have their callers' names listed, through several hops, loops, choices and `when`/`switch` cases. Names and property keys are read from constants, enums, sealed classes, event objects and protocols or interfaces the app declares. A helper reached in a way the source doesn't settle (dependency injection by name, a registry, a React context) is reported by `status` (`events.unread`) and `lint`, with the `wrappers` entry to add; names kept in npm packages need `node_modules`, and names in a compiled Android or iOS library can't be read. `events list` lists every name it can't determine as `(unresolved)` with its call sites, and marks reserved names.

- **On Android and iOS, one call can be listed under several names.** A call that sends one of several events is listed once per name. When the CLI only knows an event's type, it lists every event of that type, or one unresolved call if there are more than 50.
- **What Android and iOS event reading leaves out.** Tests, previews (`@Preview`, `#Preview`) and app extensions are skipped, Java is only partly followed, and Objective-C isn't read. A local Swift package beside the app's folder is read when the Xcode project references it.

## Development

```
CGO_ENABLED=1 go build ./...
CGO_ENABLED=1 go test ./...
```

Small hand-written apps for every platform and scenario live in `testdata/fixtures/`; the tests run the scan, lint, doctor, init, integrate and skill commands against them, including that applied edits still parse and that a second run changes nothing. SDK facts (symbols, reserved event names) are data in `internal/symbols/*.yaml`, not Go code.

The original feature plan, roadmap and open questions are in [`docs/task-context.md`](docs/task-context.md).

## License

[MIT](LICENSE)
