# Sweep Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `appstorys-cli sweep` lists what the integration probably missed in a React Native app, and a coding agent settles every item.

**Architecture:** A platform-neutral layer (`sweep.go`) holds leads, IDs, dismissals and grouping. React Native detectors (`rn_sweep*.go`) reuse the inventory `doctor` builds and the event reader `scan` uses, on one shared index. Dismissals live in `.appstorys-cli.yaml`; the exported guide gets a sweep step; a separate harness measures whether an agent does better with it.

**Tech Stack:** Go, cobra, tree-sitter (tsx), yaml.v3. No new dependencies.

**Spec:** [sweep-design.md](sweep-design.md)

**Status:** approved 2026-12-24. Execution: superpowers:subagent-driven-development, a new builder and a new reviewer for each task, one task at a time. Rechecked against the code on 2026-12-25, after the Android and iOS events work and seven other features landed (uncommitted). Waiting for the Android import and missing-key fixes.

**Reviewing without commits:** nothing is committed, so before each task copy the working tree (without `.git`) to the scratch folder. The reviewer gets `diff -ru` of that copy against the tree, not a commit range. Builders are told not to commit, stash or reset, whatever their skill says.

## Global Constraints

- **Don't start until** no other session is editing this folder. Then rerun the full suite and reread every file under "Modify".
- **Commit nothing.** The developer reviews and commits. Where a task would end in a commit, stop at green tests and report.
- Test first: watch each new test fail for the stated reason before writing code.
- React Native only. Every other detected platform appears in `NotChecked`; it must never look clean.
- `sweep` exits 0 with or without leads, 2 for a bad flag or config, 3 for no supported project.
- Leads never go into `status --push`.
- `scan`, `doctor`, `status` and `integrate` results don't change on any platform.
- `sweep` takes at most 1.5 times as long as `scan` on the survey apps.
- Never open `.env` files or print the AppStorys API key.

## Review Focus

1. **An app folder inside a larger repo.** Git prints paths from the repo's root, so `apps/mobile/.appstorys-cli.yaml` must be recognised as this app's config, and another app's config must still count as a change. (Task 5)
2. **An ID that looks like a number.** `12345678` and `1234e567` are valid IDs; written to YAML and read back they must stay the same text. (Task 4)
3. **Two leads with the same kind, file and symbol.** They share an ID, so they must be one lead with both places as evidence, not two that a single dismissal hides. (Task 1)
4. **A dismissal in an app the sweep can't check.** It must not be reported as matching nothing, or a Flutter app beside the React Native one would fail `config check`. (Task 4)
5. **A component that shows itself, or two that show each other.** The walk up to the app's root must end. (Task 2)

## Three refinements to the design

Found while reading the code; the design's intent is unchanged.

- **`status --push` uses the same clean-tree check as `--apply`,** to tell the dashboard whether there are uncommitted changes. Only `--apply` will ignore the config file, so that report stays true.
- **"Shown only inside listed screens" is followed all the way up.** A section inside a section of a listed screen is still a section. The survey script looked one level up, so expect fewer `screen-elsewhere` leads than it counted.
- **Grouping applies only to a folder that holds no listed screen.** Otherwise 11 unrelated leads anywhere under `src/` would merge into one.

## Files

| File | Responsibility |
|---|---|
| Create `internal/cli/sweep.go` | Lead types, IDs, merging, grouping, `buildSweep` |
| Create `internal/cli/sweep_cmd.go` | The three commands and their output |
| Create `internal/cli/rn_sweep.go` | React Native screen leads, trackers, unread rows |
| Create `internal/cli/rn_sweep_events.go` | Analytics libraries, helpers, direct events |
| Create `internal/cli/sweep_test.go`, `internal/cli/rn_sweep_test.go` | Tests |
| Modify `internal/cli/rn_events.go` | Take the reader's constructor out of `scanReactNative` |
| Modify `internal/cli/root.go` | Register the command |
| Modify `internal/config/types.go`, `precedence.go`, `write.go`, `templates/*` | The `sweep` section |
| Modify `internal/cli/config_check.go` | Report dismissals that match nothing |
| Modify `internal/patch/patch.go`, and its callers in `init_cmd.go`, `integrate_cmd.go`, `integrate_placement_cmd.go`, `setup_cmd.go` | The clean-tree check |
| Modify `internal/skill/content/SKILL.md.tmpl`, `platform_react-native.md`, `internal/cli/skill_cmd.go`, `README.md`, `docs/task-context.md` | Guide and docs |
| Create `evals/sweep/` | The agent test |

---

### Task 1: The command, with the leads the CLI already has

**Files:** create `sweep.go`, `sweep_cmd.go`, `rn_sweep.go`, both test files; modify `root.go`.

**Interfaces:**
- Consumes: `reactNativeInventory(app) (rnInventory, error)`, `rnUnread.problem()`, `rnUnread.fix()`, `scanPlatform(app, info)`, `detectSupported(app, nil)`, `output.WriteJSON`, `output.WriteTable`.
- Produces:

```go
type LeadEvidence struct {
	File string
	Line int
	Note string `json:",omitempty"`
}

type Lead struct {
	ID, Kind, Platform, Symbol, File string
	Line                             int
	Reason                           string
	Evidence                         []LeadEvidence
	Check, Fix                       string
	Count                            int
	Dismissed                        string `json:",omitempty"` // the reason; set only with --all
}

type SweepNotLoaded struct {
	Count   int
	Folders []string
}

type SweepNotChecked struct{ Platform, Reason string }

type SweepReport struct {
	CLIVersion      string
	Open, Dismissed int
	Unmatched       []config.DismissedLead // from Task 4; until then leave the field out
	NotLoaded       SweepNotLoaded
	NotChecked      []SweepNotChecked
	Leads           []Lead
}

func leadID(kind, file, symbol string) string // first 8 hex digits of sha256(kind \x00 file \x00 symbol)
func mergeLeads(in []Lead) []Lead             // same ID: one lead, evidence joined, first line kept
func buildSweep(app *App) (SweepReport, error)
func sweepReactNative(app *App, info project.ProjectInfo) ([]Lead, SweepNotLoaded, error)
```

`Open` and `Dismissed` always count everything; `--kind` only filters `Leads`. Slices are never `null` in JSON. Leads are ordered by kind, in the design table's order, then file, then line.

- [ ] **Step 1: Write the failing tests**

In `sweep_test.go`, using the existing `rnApp`, `run` and `writeFiles`:

| Test | Asserts |
|---|---|
| `TestLeadIDIgnoresLines` | Adding a line above a lead's code keeps its `ID`; renaming the file changes it |
| `TestMergeLeads` | Two leads with the same kind, file and symbol on lines 3 and 9 become one, `Line` 3, two evidence entries |
| `TestSweepJSON` | `run(t, "--root", dir, "sweep", "--format", "json")` on an app with nothing to report gives no error, `"Open": 0`, and `[]` for `Leads` and `NotChecked` |
| `TestSweepNotChecked` | On `../../testdata/fixtures/flutter/minimal`: no error, `NotChecked` holds `{flutter, "sweep doesn't cover Flutter yet"}`, and the table output contains `Not checked: Flutter` |
| `TestSweepExitCodes` | An empty folder gives a `*CLIError` with code 3; `--kind nope` and `--format nope` give code 2 |

In `rn_sweep_test.go`, define the helper all later tasks use:

```go
// leadList renders open leads as a sorted "kind symbol, kind symbol".
func leadList(t *testing.T, app *App) string
```

| Test | Asserts |
|---|---|
| `TestSweepUnreadRegistration` | An app whose navigator the CLI can't read (reuse a case that makes `screens.unread` warn in `rn_round4_test.go`) gives one `registration-unread` lead whose `Fix` equals `rnUnread.fix()` |
| `TestSweepUnreadHelper` | The "helper handed to a registry" files from `TestRNEventWarnings` give one `helper-unread` lead whose `Fix` contains `{name: track, concept: event, name_arg: 0}` |

- [ ] **Step 2:** Run `go test ./internal/cli -run 'TestSweep|TestLead|TestMergeLeads'`. Expected: build failure naming `buildSweep`, `leadID`.
- [ ] **Step 3: Implement.** `registration-unread` comes from `inv.Unread`; `helper-unread` from event sites whose `Fix` isn't empty. The table's columns are `id, kind, file:line, what, fix`, followed by one line each for `NotLoaded` and `NotChecked`, then `N open, M dismissed.` Don't call `status`.
- [ ] **Step 4:** Run the same command. Expected: PASS. Then `go vet ./... && go test ./...`: all pass.

---

### Task 2: Screens the CLI doesn't list

**Files:** modify `rn_sweep.go`, `rn_sweep_test.go`.

**Interfaces:**
- Consumes: `inv.Screens`, `inv.Unused`, `inv.Root`, `inv.Index.unused`, `rnScreen.compKey()`, `x.element(m, node, 0)`, `x.component`, `x.modulesWith(files, names)`, `ts.Walk`.
- Produces: `func screenLeads(app *App, inv rnInventory) ([]Lead, SweepNotLoaded)`, called with `x.events == nil`, because the index follows calls differently while events are read.

**A candidate** is an exported component that renders JSX and either has a name ending in `Screen`, `Page` or `Scene`, or is the component of a file directly in (or the `index` of a folder directly in) a `screens`, `pages` or `scenes` folder. Not a candidate: a listed screen, the app's root, a navigator, an Expo Router `_layout`, anything in `screens.ignore`, and files other commands skip.

**Sorting a candidate:** find the components whose source contains its element, then theirs, up to the app's root. Stop a path at a listed screen; remember what was visited.

| Result | Lead |
|---|---|
| Its file is in `x.unused` | None; counted in `NotLoaded` under its top folder |
| Some path reaches the root, or a component nothing shows, without a listed screen | `screen-elsewhere`; evidence is the direct parent on that path |
| Every path stops at a listed screen | None |
| No element anywhere, but its name is used | `screen-unregistered`; evidence is the first use outside its own file and imports |

Exact copy:
- `Check`: `Does it fill the screen when shown, and could a campaign target it?`
- `Fix`, elsewhere: `if so, add <Symbol> under screens.extra in .appstorys-cli.yaml, then run status`
- `Fix`, unregistered: `find what shows it: describe that under screens.route_helpers or screens.route_tables in .appstorys-cli.yaml, or add <Symbol> under screens.extra`

- [ ] **Step 1: Write the failing tests** as one table, `TestSweepScreens`, over a base app (an `index.js`, an `App` with a stack navigator, a listed `HomeScreen`):

| Case | Want |
|---|---|
| `App` returns `<ForceUpdateScreen />` before the navigator (AtB) | `screen-elsewhere ForceUpdateScreen` |
| `HomeScreen` renders `<PromoPage />` | nothing |
| `HomeScreen` renders `<Body />`, which renders `<PromoPage />` | nothing |
| Both `App` and `HomeScreen` render `<PromoPage />` | `screen-elsewhere PromoPage` |
| `const extra = [PromoScreen]`, never registered or shown | `screen-unregistered PromoScreen` |
| `PromoScreen` in a file nothing imports | nothing; `NotLoaded.Count` 1 |
| `ScreenHeader`, `useHomeScreen.ts`, `PromoScreen.web.tsx`, a navigator called `MainScreen` | nothing |
| `ForceUpdateScreen` listed under `screens.ignore`, then under `screens.extra` | nothing, both times |
| `APage` shows `BPage`, which shows `APage`, and `App` shows `APage` | both, and the test ends |
| `export default memo(ForceUpdateScreen)`, imported as `Update` and shown by `App` | `screen-elsewhere ForceUpdateScreen` |

- [ ] **Step 2:** Run `go test ./internal/cli -run TestSweepScreens`. Expected: every case that wants a lead fails with an empty list.
- [ ] **Step 3: Implement `screenLeads`.** Look for parents by name with `modulesWith`, level by level, instead of parsing every file.
- [ ] **Step 4:** Run it again: PASS. Then the full suite.
- [ ] **Step 5: Check the known misses.** Run the built CLI on `../survey-rn`: `mittatb` lists `ForceUpdateScreen`; `bluesky` lists `SignupQueued` and `Deactivated`; `zulip` lists `CompatibilityScreen`. A missing one is a bug with a new test case, not a note.

---

### Task 3: Trackers and other analytics

**Files:** create `rn_sweep_events.go`; modify `rn_sweep.go`, `rn_events.go`, `rn_sweep_test.go`.

**Interfaces:**
- Consumes: `r.fresh`, `r.free`, `r.labels`, `r.indexCalls`, `r.callers`, `r.loose`, `r.others`, `r.canonical`, `x.value`, `x.stringValues`, `paramPlace`.
- Produces:

```go
func newRNEventReader(app *App, x *rnIndex, files []string) *rnEventReader // moved out of scanReactNative, unchanged
func trackerLeads(app *App, sites []extract.CallSite, inv rnInventory) []Lead
func analyticsLeads(app *App, inv rnInventory, r *rnEventReader) []Lead // call after screenLeads; it sets x.events
func vendorOf(m *ts.Module, callee *sitter.Node) string                 // the analytics package a call belongs to, or ""
```

**Libraries**, matched by import: `@react-native-firebase/analytics`, `@segment/analytics-react-native`, `mixpanel-react-native`, `@amplitude/analytics-react-native`, `posthog-react-native`, `@braze/react-native-sdk`, `react-native-appsflyer`, `react-native-moengage`, `clevertap-react-native`, `react-native-adjust`, `react-native-fbsdk-next`, `@snowplow/react-native-tracker`, `@rudderstack/rudder-sdk-react-native`, `@aptabase/react-native`, `expo-insights`.
**Event methods:** `track`, `trackEvent`, `logEvent`, `logCustomEvent`, `recordEvent`, `capture`. Firebase's `logEvent(getAnalytics(), name)` takes the name second; every other call takes it first.
Before relying on a package or method name, check it in that library's documentation, and drop any that can't be confirmed.

`vendorOf` follows the callee's root through an import, a variable's initializer, `new X()`, `useX()`, a class field's initializer or constructor assignment, and a type annotation naming the library's type; at most five steps.

**Which lead:**

| The call's event name | Lead |
|---|---|
| Depends on a parameter | `event-helper` for that function, symbol `r.labels(...)[0]`. Evidence: the library call, then up to 10 callers |
| Is known, or built at runtime with no parameter | One `event-direct` per library, symbol the package name, `Count` the calls. Evidence: up to 10 calls |

A function is also an `event-helper` without a library when its name matches `(?i)^(track|capture|metric|(track|log|send|record|report|capture)\w*(event|analytics|metric)\w*)$` and at least three calls pass text the CLI can read in the same position.
No lead when the function, or one it calls directly, contains an AppStorys event call, or when it is declared under `wrappers`.

Exact copy:
- Tracker `Fix`: `add to .appstorys-cli.yaml under screens.trackers: {widget: <Symbol>, name_arg: <prop>}`
- Helper `Check`: `Does every event the app sends go through it, and which of them should AppStorys get?`
- Helper `Fix`: `if AppStorys should get them, add AppStorys.trackEvent(<parameter>, undefined, <properties>) inside it; then run sweep again: it says if the CLI needs a wrappers line to list its callers' events`
- Direct `Fix`: `the developer chooses which of these AppStorys should get; add AppStorys.trackEvent beside each, or move them into one helper`

- [ ] **Step 1: Write the failing tests** as `TestSweepTracker` and `TestSweepAnalytics`:

| Case | Want |
|---|---|
| `Tracked = ({ name, children }) => <AppStorys.Screen name={name}>…`, used by `HomeScreen` | `tracker Tracked`, `Fix` with `name_arg: name` |
| The same, with `Tracked` under `screens.trackers` | nothing |
| `logEvent = (n, p) => analytics().logEvent(n, p)`, called twice | `event-helper logEvent`, three evidence entries |
| The same, also calling `AppStorys.trackEvent(n)` | nothing |
| The same, calling a second function that calls `AppStorys.trackEvent` | nothing |
| A class with `this.mixpanel = new Mixpanel(token)` and `track(e) { this.mixpanel.track(e) }` (MindLogger) | `event-helper track` |
| `let client: SegmentClient \| undefined`, assigned later, `client?.track(event)` in a function (Ledger) | `event-helper` |
| Two components calling `logEvent(getAnalytics(), 'x')` (AtB) | `event-direct @react-native-firebase/analytics`, `Count` 2 |
| `track(event) { fetch(url) }` with three literal callers; then with two | `event-helper track`; nothing |
| `trackPosition(x, y)`, `logError('a')`, Crashlytics' `log('a')`, Firebase's `setUserId` | nothing |

- [ ] **Step 2:** Run `go test ./internal/cli -run 'TestSweepTracker|TestSweepAnalytics'`. Expected: build failure on the new names, then empty lists.
- [ ] **Step 3:** Move the constructor out of `scanReactNative`. Run `go test ./internal/cli -run TestRN`: PASS, before anything else changes.
- [ ] **Step 4: Implement** the three detectors. Use the inventory's index for the reader, so files are parsed once.
- [ ] **Step 5:** Run the step 2 command: PASS. Then the full suite.
- [ ] **Step 6: Check on real apps:** `mittatb` lists its three direct Firebase calls; `rocketchat` lists `logEvent`; `enatega`, `ioapp`, `ledger` and `mindlogger` each list their helper.

---

### Task 4: Saved decisions

**Files:** modify `config/types.go`, `precedence.go`, `write.go`, `templates/*`, `sweep.go`, `sweep_cmd.go`, `config_check.go`; tests in `config/spec_test.go`, `sweep_test.go`.

**Interfaces:**

```go
// config
type SweepConfig struct{ Dismissed []DismissedLead `yaml:"dismissed,omitempty"` }
type DismissedLead struct {
	ID     string `yaml:"id"`
	Kind   string `yaml:"kind"`
	Symbol string `yaml:"symbol"`
	Reason string `yaml:"reason"`
}
func WriteSweep(path string, s SweepConfig) error // an empty s removes the section

// Config gains: Sweep SweepConfig `yaml:"sweep,omitempty"`
```

Take the YAML editing out of `WriteLink` into `writeSection(path, key, comment string, value any) error` and use it for both. The section's comment: ``Written by `appstorys-cli sweep dismiss`. Commit it, so nobody has to look at these again.`` Write to `config.Path(app.Root, app.ConfigPath)`.

- [ ] **Step 1: Write the failing tests**

| Test | Asserts |
|---|---|
| `TestWriteSweepKeepsTheRest` | Other keys, comments and `link` are byte-for-byte unchanged; writing an empty config removes `sweep` |
| `TestDismissedIDsStayText` | `12345678`, `00000001` and `1234e567` come back unchanged through `WriteSweep` and `Load` |
| `TestSweepDismiss` | After `sweep dismiss <id> --reason "splash"`: `Open` drops by one, `Dismissed` is 1, the lead is gone, and `--all` shows it with `Dismissed: "splash"` |
| `TestSweepDismissRefuses` | No `--reason`, a blank one, an unknown ID, and one good ID beside one bad: code 2, and the file is unchanged |
| `TestSweepRestore` | Restoring brings the lead back; an ID that isn't dismissed gives code 2 |
| `TestSweepUnmatched` | Delete the dismissed component: the entry is in `Unmatched`, and `config check` shows `sweep.dismissed: <symbol> (<id>)` with `0 (!)` and exits 1 |
| `TestDismissedInUncheckedApp` | A Flutter app with a dismissal: `Unmatched` is empty and `config check` passes |
| `TestSweepDismissUsesConfigFlag` | With `--config other.yaml`, only that file changes |

- [ ] **Step 2:** Run `go test ./internal/config ./internal/cli -run 'Sweep|Dismiss'`. Expected: build failure on `WriteSweep`.
- [ ] **Step 3: Implement.** `config check` runs the sweep only when there are dismissals. Copy `Sweep` in `mergeConfig`. Add a commented example to the template.
- [ ] **Step 4:** Run it again: PASS. `go test ./internal/cli -run Link`: PASS. Then the full suite.

---

### Task 5: Let `--apply` run after a decision

**Files:** modify `patch/patch.go`, `init_cmd.go`, `integrate_cmd.go`, `integrate_placement_cmd.go`, `setup_cmd.go`; tests in `patch/patch_test.go`, `integrate_apply_test.go`.

**Interfaces:** `func GitClean(root string, ignore ...string) (bool, error)`. `ignore` holds paths relative to `root`. The four `--apply` callers pass `.appstorys-cli.yaml`; `gitState` in `status_push.go` passes nothing.

- [ ] **Step 1: Write the failing tests**

| Test | Asserts |
|---|---|
| `TestGitCleanIgnoresTheConfig` | With the config new, then modified: clean when ignored, dirty when not |
| `TestGitCleanInASubfolder` | App in `apps/mobile` of a repo: its own config is ignored; `apps/other/.appstorys-cli.yaml` and a root one still make it dirty |
| `TestApplyAfterDismiss` | `sweep dismiss`, then `integrate --apply`, succeeds, and the output contains `.appstorys-cli.yaml has uncommitted changes` |
| `TestApplyStillRefusesSourceChanges` | A changed source file beside the config: code 5 |
| `TestPushReportsConfigChanges` | `gitState(dir).Dirty` is true when only the config changed |

- [ ] **Step 2:** Run `go test ./internal/patch ./internal/cli -run 'GitClean|Apply|Push'`. Expected: the first three fail; the last two pass already and must keep passing.
- [ ] **Step 3: Implement.** Get the app's place in the repo with `git rev-parse --show-prefix`.
- [ ] **Step 4:** Run it again: PASS. Then the full suite.

---

### Task 6: Grouping, and the numbers on real apps

**Files:** modify `sweep.go`, `sweep_test.go`; create `../integration-evidence-rn/ROUND-5-sweep.md` and `../integration-evidence-rn/survey/sweep-survey.py`.

**Interfaces:** `func groupLeads(in []Lead, listed []string) []Lead`; `listed` holds the files of listed screens. Limit: `sweepGroupMin = 11`. The group's folder is the deepest one that holds all of the folder's leads of that kind and no listed screen. Its `ID` is `leadID(kind, folder, "")`, its `Symbol` the folder, its evidence the first 10 files.

- [ ] **Step 1: Write the failing test** `TestGroupLeads`: 12 leads in `legacy/` give one with `Count` 12 and 10 evidence entries; 10 stay separate; 12 in `src/`, where a listed screen lives, stay separate; two kinds in one folder never mix.
- [ ] **Step 2:** Run `go test ./internal/cli -run TestGroupLeads`: FAIL. Implement. Run it again: PASS.
- [ ] **Step 3: Measure.** The script runs `sweep` and `scan` on every line of `survey/targets.txt` (name and path, from the parent folder), four at a time, and prints leads by kind and both times. It should finish in about a minute.
- [ ] **Step 4: Judge.** Open 40 leads chosen at random with a fixed seed, at most three per app, read the code, and record real or not. Limits: median app 15 leads or fewer, largest about 40 or fewer, time at most 1.5 times `scan`. If one is missed, change the rule, add a test for the case that led to it, and measure again.
- [ ] **Step 5: Confirm nothing else moved.** `doctor`, `status` and `integrate --diff` on all targets are identical to a build from before Task 1.
- [ ] **Step 6: Write the evidence file:** counts by app and kind, the share of the 40 that were real, times, and what is still missed. Check `git status` in every clone: clean.

**Changed after the measurements on 2026-12-25:** a group's evidence names every lead, not the first 10; more than 10 `screen-unregistered` leads that one file mentions are a group too; a dismissed group is saved with its `count` and is open again when it has more; time is compared with `status`, not `scan`.

**Stop here and report to the developer.** These numbers decide whether the guide step is worth adding as designed.

---

### Task 7: The guide and docs

**Files:** modify `SKILL.md.tmpl`, `platform_react-native.md`, `skill_cmd.go`, `README.md`, `task-context.md`; test in `skill_test.go`.

- [ ] **Step 1: Write the failing test** `TestSkillHasSweep`: `SKILL.md` contains `appstorys-cli sweep --format json`, `sweep dismiss`, `NotChecked` and `never dismiss a lead you haven't opened`; `reference/output.md` contains every field of `SweepReport` and `Lead`.
- [ ] **Step 2:** Run `go test ./internal/cli -run TestSkill`: the new test fails.
- [ ] **Step 3: Write.**
  - `SKILL.md.tmpl`: the design's section 3, word for word, as step 4. Renumber the later steps and every reference to them. Add the two hard rules and the new meaning of "done".
  - `skill_cmd.go`: an `Outputs` entry with `SweepReport{}` and a note for each field.
  - `platform_react-native.md`: one line per kind, on what usually turns out to be real.
  - `README.md`: the command table, a config example, and the clean-tree exception.
  - `task-context.md`: the status notes and the rule list.
- [ ] **Step 4:** Run `go test ./internal/cli -run TestSkill`: PASS, including `TestSkillOnlyMentionsRealCommands`. Then the full suite.
- [ ] **Step 5:** Export the guide into a scratch folder and read it from top to bottom as an agent would.

---

### Task 8: The agent test

**Files:** create `evals/sweep/README.md`, `run.py`, `score.py`, `score_test.py`, `apps.json`, and per app `plants/<app>.patch` and `keys/<app>.json`.

**Interfaces:**
- `apps.json`: name, source folder, commit, app root.
- `keys/<app>.json`: `{"misses": [{"id", "kind", "file", "symbol", "accept": ["config" | "edit"]}], "decoys": [{"file", "symbol"}], "names": {"<screen>": "<approved name>"}}`
- `run.py --app <name> --guide sweep|today --out <dir>`: copies the app at its commit, applies the patch, commits it in the copy, exports the guide, runs the agent with its folder limited to the copy, and answers its questions by the design's rules. Saves the transcript, final diff, final config, time and cost.
- `score.py <out>`: found, wrong additions, wrong dismissals, broken rules.

- [ ] **Step 1: Test the scorer first.** `score_test.py` holds five hand-made results: perfect; one miss; one decoy added; one real miss dismissed; one commit made without approval. Each must get exactly its own mark. Run: `python3 -m unittest evals/sweep/score_test.py`. Expected: fails, then passes once `score.py` is written.
- [ ] **Step 2: Write the patches and keys** for Ignite, Zulip, AtB, Rocket.Chat and Bluesky: the design's known misses, plus two or three planted gaps and two decoys each. For every app: the patch applies, the files parse, and `sweep` on the copy is compared with the key by hand, noting which gaps only the free search could find.
- [ ] **Step 3: Write `run.py`.** Read `claude --help` for the current options for a non-interactive run, resuming it, limiting its tools, and reporting cost; don't rely on memory. The key and the patch must be outside anything the agent can read. No AppStorys link, key or network call to AppStorys. Try it with a stand-in program in place of the agent.

**Stop. Paid model runs need the developer's yes.**

- [ ] **Step 4: One app, once each way** (Zulip). Report cost, time and both scores, and ask before going on.
- [ ] **Step 5: The other 28 runs,** two at a time. Report the design's table as counts out of three, with the transcript line for every wrong dismissal and broken rule.
- [ ] **Step 6: If a pass mark is missed,** change the guide's wording or a lead's `Check` text, and rerun only the apps that failed.

## After this plan

Flutter, Android and iOS each get their own plan, using what the agent test shows. Until then they appear in `NotChecked`.
