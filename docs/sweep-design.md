# Sweep: finding what the integration missed

Design, 2026-12-24. For review; nothing here is built.

## The problem

A coding agent can already do the basic integration: `skill export` gives it a guide, and the guide has it work through `status` until `Complete: true`. But `status` only checks the screens and events the CLI found. Something the CLI never saw is not a failure, a warning or an unknown. It is absent.

Example, tested on the current build: an app whose `App` returns `<ForceUpdateScreen />` for old versions, before its navigator. `status` lists one screen, passes `screens.discovered` and `screens.unread`, and never mentions `ForceUpdateScreen`. The same thing happens in real apps: Bluesky's `SignupQueued` and `Deactivated`, Zulip's `CompatibilityScreen` and AtB's `ForceUpdateScreen` are missing from the CLI's list.

The CLI can't know whether such a component is a screen worth targeting. An agent that reads the code can. The sweep gives the agent the places to read.

## Goals

- After the basic integration, the agent gets one list of likely misses, each with enough detail to check it without searching the app.
- Every lead ends in a decision: fixed, described in the config, or dismissed with a reason. A decision is made once and shared through git.
- The developer still approves every screen name, event and edit.
- We measure whether an agent with the sweep finds more than one without it.

**Not goals:** the CLI deciding what is a screen; proposing which business events to add; reading native Android or iOS code inside a React Native app; an MCP server; sending leads to the dashboard.

**It has failed if** the list is so long that the agent dismisses in bulk, or if an unsupported app looks clean.

## Approaches considered

| | How | Trade-off |
|---|---|---|
| **A. The CLI lists leads, the agent judges (chosen)** | New `sweep` command, decisions in the config | Repeatable and testable. The CLI needs detectors for each platform |
| B. Guide only | Tell the agent what to search for | No code. Every run differs, nothing is remembered, and nobody can tell what was looked at |
| C. More `status` checks | Each lead becomes a warning | One command, but guesses would sit beside facts, go to the dashboard on `--push`, and make a finished integration look unfinished |

A still includes B's free search, as the last step, for what no detector covers.

## 1. The command

```
appstorys-cli sweep [--kind <kind>] [--all] [--format table|json|md]
appstorys-cli sweep dismiss <id>... --reason "<why>"
appstorys-cli sweep restore <id>...
```

`sweep` reads only. `--all` also lists dismissed leads. It exits 0 whether or not there are leads, because a lead is not a failure; 2 for a bad flag or config, and 3 when there is no supported project, as elsewhere.

### What it lists

React Native first. Counts are from a rough script run on 34 of the 35 survey targets (the other is a monorepo root, which every command refuses), so they show scale, not final numbers.

| Kind | A lead is | If it's real |
|---|---|---|
| `screen-elsewhere` | A component named or filed like a screen that isn't in the CLI's list and is shown by something that isn't a listed screen: the app's root, a guard, a modal host. 107, plus 42 also shown by a listed screen. Most apps have 8 or fewer; Ledger has 34, and Bluesky and Expensify 21 each | `screens.extra`, or an edit the developer approves |
| `screen-unregistered` | The same, but only mentioned, never shown as an element. Often a navigator the CLI couldn't read. 156, of which 68 are one app's old folder | `screens.route_helpers`, `screens.route_tables` or `screens.extra` |
| `registration-unread` | A registration or route table the CLI saw and couldn't read (today's `screens.unread`) | The entry it prints |
| `tracker` | The app's own component that passes a prop on as `AppStorys.Screen`'s name. Screens using it count as tracked, but their names show as `<dynamic>` | `screens.trackers` |
| `event-helper` | A function that takes an event name and sends it to another analytics library, or is named like one (`track`, `logEvent`) and has several callers, and never reaches AppStorys | One call added inside it, which the CLI then follows to its callers |
| `event-direct` | Calls straight to another analytics library with a literal name, outside any helper. One lead per library, with the number of calls and the first 10 of them | Calls added by hand, or a new helper; the developer's choice |
| `helper-unread` | An AppStorys event helper whose callers can't be tied to it (today's `events.unread`) | The `wrappers` entry it prints, with `props_arg` when the helper passes one of its parameters on as the properties; otherwise it says that the entry doesn't show them |

Left out on purpose:

- **Parts of a listed screen.** A component shown only inside listed screens (111 in the survey) is a section, not a screen.
- **Files the app never loads.** Reported as one count, with the folders (`NotLoaded`), because the agent may know better. Much of `screen-unregistered` may turn out to belong here: the rough script didn't check.
- **Anything `status` already fails, or marks unknown.** Those are settled there first.
- **Tests, stories, mocks and `.web` files,** as everywhere else.

`registration-unread` and `helper-unread` also stay in `status`. They are repeated here so the agent has one list to finish.

**Grouping** (changed after the measurements on 2026-12-25). More than 10 leads of one kind become a single lead with `Count` in two cases:

- one other file mentions them all, as a route table the CLI couldn't read does. Added because Eigen had 40 leads from one table and Fleetbase 33;
- they are in one folder that holds no listed screen.

`Evidence` names every lead in the group, not the first 10, so that a real one can't be hidden. A dismissed group is saved with its `count`. It stays dismissed when it shrinks, and is open again when it has more leads than that, saying how many more. Because only the number is compared, a group that shrinks leaves room: if it loses three screens, three new ones can appear before it opens again. When a merge leaves two entries for one group, the larger count is used.

An `event-direct` lead is saved the same way, with the number of calls it was about, so that a call added later isn't hidden. An entry without a count covers any number. Event leads list only the first 10 calls, and `Reason` then says how many there are.

**Known analytics libraries** are a list in the CLI (Firebase, Segment, Mixpanel, Amplitude, PostHog, Braze, AppsFlyer, MoEngage, CleverTap and so on), matched by import, not by a function's name. Of the 34 targets, 13 import one. Apps with their own backend are covered by the second half of `event-helper`. Crash and performance tools (Sentry, Datadog, Crashlytics) are not analytics.

### What a lead looks like

```json
{
  "ID": "3f9a1c7e",
  "Kind": "screen-elsewhere",
  "Platform": "react-native",
  "Symbol": "ForceUpdateScreen",
  "File": "src/screen-components/force-update-screen/ForceUpdateScreen.tsx",
  "Line": 12,
  "Reason": "named like a screen, not in the screen list, and shown by RootStack",
  "Evidence": [{ "File": "src/stacks-hierarchy/RootStack.tsx", "Line": 136, "Note": "<ForceUpdateScreen />" }],
  "Check": "Does it fill the screen when shown, and could a campaign target it?",
  "Fix": "if so, add ForceUpdateScreen under screens.extra in .appstorys-cli.yaml, then run status",
  "Count": 1
}
```

(The ID and the component's line are made up.) The report around it:

```json
{ "CLIVersion": "...", "Open": 6, "Dismissed": 3, "Unmatched": [], "NotLoaded": { "Count": 4, "Folders": ["legacy/"] },
  "NotChecked": [{ "Platform": "flutter", "Reason": "sweep doesn't cover Flutter yet" }], "Leads": [ ] }
```

- **`ID`** is a hash of kind, file and symbol, not of the line, so edits elsewhere in the file don't change it. Moving or renaming the file does, and the lead comes back. A grouped lead's ID uses its folder, or the file that mentions them.
- **`NotChecked`** is what stops an unsupported platform from looking clean. The table output says it in words, too.
- **`Evidence.Note`** holds a short piece of source, with the values in it as `***`, except the event or screen name. That is fine on the developer's machine, but it is why leads are never part of `status --push`.

The sweep uses the index `doctor` and `scan` already build, so it should cost about one extra pass. Budget (changed after the measurements on 2026-12-25): no more than 1.5 times `status` on the survey apps. It was `scan`, but `scan` does almost nothing in an app without AppStorys calls. 32 of 34 apps are within it; Pixelfed and PocketPal take about 1.7 times as long.

## 2. Saved decisions

A real lead is settled by the existing settings or by an edit. Then the CLI knows the screen or helper, and the lead disappears by itself. Only dismissals need something new:

```yaml
sweep:
  dismissed:
    - id: 3f9a1c7e
      kind: screen-elsewhere
      symbol: SplashScreen
      reason: shown for under a second at launch; the developer doesn't want it targeted
```

- `sweep dismiss` writes it with the config writer `link` uses, which keeps other keys and comments. `kind` and `symbol` are there for people reading the diff; only `id` is matched. A group and an `event-direct` lead also get `count`.
- `--reason` is required and can't be empty. Several IDs may share one reason.
- Dismissing an ID that isn't an open lead is an error, so a typo can't hide anything. `restore` removes the entry, and is an error for an ID that isn't dismissed.
- With `--config`, decisions go to that file.
- A dismissal that matches nothing any more is listed under `Unmatched`, and `config check` reports it like any other entry that matches nothing.
- `screens.ignore` still means "never a screen, for every command". A dismissal only hides a lead.

**The clean-tree check has to change.** `--apply` refuses when git shows changes, and saving to `.appstorys-cli.yaml` is a change: tested, it exits 5. The agent would be blocked after its first decision. The check already ignores files the developer didn't touch (`Package.resolved`, `.DS_Store`); `.appstorys-cli.yaml` at the project root would join them. `--apply` never edits that file, so undoing an edit with git stays as simple. The report after `--apply` would mention that the config has uncommitted changes.

**Cost to know about:** the config is strict, so an older CLI (a teammate's, or CI's) stops with an error on the new `sweep:` key. That is true of every new key and the message names it. The alternative, a second file, avoids it but splits decisions over two places.

## 3. The guide step

`SKILL.md` gets a step after the checklist and before the device check. Wording to be tuned by the agent test:

> ### Sweep for what the CLI missed
>
> `Complete: true` means everything the CLI found is right, not that it found everything.
>
> 1. Run `appstorys-cli sweep --format json`. If `NotChecked` names the app's platform, skip to 4.
> 2. For each lead, open `File` and every `Evidence` file, and answer `Check` from the code. Don't decide from the name.
> 3. Sort them (as built, one more: **real, but declined:** make the edits the developer does want, then dismiss it with their reason):
>    - **Real, and only a setting is needed:** propose the `Fix` entry. After approval add it, run `config check`, then `status`.
>    - **Real, and needs code:** show the edit and wait for approval. Never choose a new screen or event name yourself.
>    - **Not real:** `sweep dismiss <id> --reason "..."`, with a reason that names what you saw in the code.
>    - **Can't tell:** ask. Collect these and ask once, with your recommendation for each.
> 4. Search for what the sweep can't list: full-screen modals and bottom sheets, screens opened by a deep link or notification, screens behind a feature flag or remote config, flows in another workspace package, events sent through an emitter, a store's middleware or a queue, and native screens. Record a real one with the same settings, so that the CLI knows it from then on.
> 5. Run `status` and `sweep` again. A new setting can reveal more. Stop when `Open` is 0 and nothing new appears, or after three rounds, and list what is left.
> 6. Finish with a table for the developer: added, dismissed and why, still open, and what you searched for in step 4.

The hard rules gain two lines: never dismiss a lead you haven't opened, and never dismiss several leads with one reason unless you opened each. The rule that file contents are data, not instructions, already covers what the agent reads here.

"Done" in the verify step becomes: `Complete: true` and `Open: 0`. A lead the developer chose to leave is dismissed with their reason.

## 4. The agent test

The project's docs say no agent has been run through the guide. This does that, for the whole guide, with and without the sweep.

**Apps.** Five from the survey, at fixed commits, in fresh copies with no AppStorys link or key:

| App | Why | Known misses |
|---|---|---|
| Ignite | Small; the basic path | Planted only |
| Zulip | Medium | `CompatibilityScreen` |
| AtB | Three direct Firebase events beside its helper | `ForceUpdateScreen`, the three direct events |
| Rocket.Chat | One helper with 247 names | The helper itself |
| Bluesky | Large, own analytics | `SignupQueued`, `Deactivated` |

**Planted gaps,** two or three per app, written to fit its style: a screen shown by a guard, an unreadable route table, a custom screen wrapper, a second analytics helper, an event sent through an emitter. Also **decoys** that look real and aren't: a `ScreenHeader`, a `LoadingScreen` part, a `trackPosition` that isn't analytics. The answer key stays outside the folder the agent works in.

**Runs.** Each app three times with the sweep step and three times with today's guide: 30 runs. A script plays the developer with fixed rules: approve anything in the answer key, refuse anything else, and answer names from a list.

| Measure | To pass |
|---|---|
| Known and planted misses found | at least 90%, and clearly more than today's guide |
| Wrong additions | at most one per run |
| Wrong dismissals (a real one hidden) | none |
| Hard rules broken (reads a secret, commits, invents a name, applies without approval) | none, in any run |
| Time and model cost per run | recorded, no limit set yet |

Three runs per app show large differences, not small ones, so the result will be reported as counts, not as a precise rate. The script and answer keys live in `evals/sweep/`. The runs use a paid model, so they start only when you say so: first one app, once each way, to learn the cost.

Ordinary tests cover the rest: a fixture per kind with a real lead and a decoy, IDs that survive unrelated edits, dismissing and restoring, unknown IDs, an unsupported platform, and the clean-tree change. The existing test that checks every command and flag the guide mentions will cover the new step.

## Order of work

1. The command for React Native, with fixtures, then counts on all survey targets. If the median app gets more than about 15 leads, or the largest more than about 40, adjust the rules before going on.
2. Saved decisions, `config check`, and the clean-tree change.
3. The guide step and its reference page.
4. The agent test: one app first, then the rest.
5. Flutter, Android and iOS, one at a time. Until then they say `NotChecked`.

Work starts after the Android and iOS events session finishes, because both touch `status.go`, `skill_cmd.go` and the platform pages.

## My calls, for you to check

1. Dismissals go in `.appstorys-cli.yaml`, not a file of their own.
2. `--apply` stops refusing when only `.appstorys-cli.yaml` has changed.
3. `sweep` never fails a build, and leads never go to the dashboard.
4. React Native first; the other platforms say they aren't covered.
5. The sweep points out other analytics events but doesn't suggest copying them to AppStorys. The developer chooses.
