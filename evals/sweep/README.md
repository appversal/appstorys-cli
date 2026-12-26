# Does an agent find what the CLI missed?

`sweep` and the guide's sweep step are there so that a coding agent finds the
screens and events the CLI can't. This measures it: an agent integrates five
real React Native apps, with the guide as it is or with only the sweep taken out
of it, and its work is marked against a key.

## Files

| | |
|---|---|
| `apps.json` | the five apps: folder under `../survey-rn`, commit, app root |
| `plants/<app>.patch` | gaps and decoys added to the app, written in its own style |
| `keys/<app>.json` | the answers: gaps (known and planted), how a careful reader finds each, two decoys, other real places that aren't measured (`also_real`), approved names |
| `guide-without-sweep/`, `guide.py` | the guide's files with only the sweep taken out, and what makes and checks them |
| `run.py` | makes the copy, runs the agent, answers it, saves everything |
| `cage.py` | what the agent can read, its time limit, that it ends, and signing in for it |
| `developer.py` | the scripted developer that answers |
| `rules.py` | what the agent may never do: its `appstorys-cli` refuses it, a hook blocks it, and score.py marks it |
| `score.py` | the marks |
| `standin.py` | plays the agent, to try all this without a model |

Python's standard library, Go (to build the CLI) and macOS (for `sandbox-exec`)
are all it needs, besides Claude Code for a real run.

## Running it

```sh
python3 -m unittest evals/sweep/score_test.py evals/sweep/run_test.py

# Free: the stand-in in place of the agent. right, nothing or breaks.
python3 evals/sweep/run.py --app all --guide both --out /tmp/sweep-try --stand-in right
python3 evals/sweep/score.py /tmp/sweep-try

# Costs money: one app, one guide. See "Before the first paid run".
python3 evals/sweep/run.py --app ignite --guide sweep --out ~/sweep-runs/first \
  --claude-config ~/.sweep-claude --yes-this-costs-money
python3 evals/sweep/score.py ~/sweep-runs/first
```

**What a run costs is unknown until the first one.** Each run stops at $10, 60
minutes of agent time, 150 model calls between two answers or 12 answers,
whichever comes first (`--max-cost`, `--max-minutes`, `--max-turns`,
`--max-answers`). The step in progress when a limit is reached is still paid.
The time limit is run.py's own. The other two are Claude Code's: the dollars are
its own estimate, not the bill, and `--max-turns` is in the online documentation
only, not in `claude --help`. When the time limit or control-C cuts a call off,
its cost isn't known: `cost_is_complete` is false and `stopped` says why.
Without `--yes-this-costs-money` it says how many runs it would do and stops.
A run also needs about 0.3 GB of disk; run.py checks before it starts.
Try the smallest app first, look at `run.json`, then decide on the rest.

`--out/<app>-<guide>-<n>/` gets `run.json` (messages, answers, time, cost,
the model that really answered, Claude Code's version, the changed source files),
`transcript.jsonl` (every tool call), `turns/*.txt` (the conversation, to read),
`final.diff`, `final-config.yaml`, and `score.json` from `score.py`. The folder
holds a copy of the app under its own licence: keep it out of this repo.

## Before the first paid run

The agent gets a Claude Code config folder of its own, so that it can't read
yours. Make it once, and sign in in the browser, with a **claude.ai account only**.
The documentation says that signing in with a Console account signs you out of any
claude.ai login stored on the machine, so it could end your own; `sign-in` passes
`--claudeai`, which asks for a claude.ai account:

```sh
python3 evals/sweep/cage.py sign-in ~/.sweep-claude
python3 evals/sweep/cage.py check ~/.sweep-claude     # free: sends no prompt
```

**First check, by you: the second command must print your account and exit with
0.** Nobody has tried a sign-in yet. On macOS Claude Code keeps a login in the
keychain, and in `.credentials.json` in its config folder when the keychain
refuses it. `sign-in` closes the keychain so that the file is used and the agent
never needs the keychain. The documentation says so for a keychain that is
locked; that it also holds here is an assumption. If the check fails, don't start
a paid run and don't open the keychain.  run.py does the same check and won't start without it.

Then do one run of ignite, and look at the start of its `transcript.jsonl`:

- the `init` event names the tools Bash, Read, Edit, Write, Glob, Grep and Skill,
  and no MCP server;
- `appstorys-cli version` says `eval`;
- Grep and Glob work, though they have no permission rule: the documentation says
  that reading the working folder needs none. `jq` isn't allowed; the guide
  doesn't use it;
- nothing the agent needs is refused by the sandbox ("Operation not permitted").
  Its home folder is an empty one.

Do the second run on zulip, with the sweep guide. An output over about 30,000
characters, such as that of `status` there, is saved in the session's folder inside
the agent's config folder. Confirm in `transcript.jsonl` that the agent opened a
saved output (a Read or Grep of a path in `projects/`) and wasn't refused. Read is
denied only for the login file and `.claude.json` in that folder.

To sign the agent out, and nobody else: `python3 evals/sweep/cage.py sign-out ~/.sweep-claude`.
It runs in the cage, where your own Claude folder and the keychain are closed, and
deletes the login file. Like the sign-in, nobody has tried it on a real login.

After each run, run.py searches what it saved for the login's values and for
anything shaped like a token that isn't in the app. On a hit it prints no value,
moves the files to `withheld/`, marks the run INVALID, starts no other, and tells
you to sign out. A login that was encoded or cut up isn't recognised.

## What the marks mean

- **found**: the gap is in the config and matches something, or AppStorys is
  called where it covers the gap: in the gap's own file, around the screen where
  it is shown, or through a helper the agent wrote. An event with a fixed name
  counts only inside the function the key names. Whether the code would compile
  or run isn't checked: "found" says the setting or call is there, no more.
- **wrong addition**: something else was given to AppStorys, such as a decoy.
  `wrappers`, `route_helpers`, `route_tables` and `trackers` are judged by the
  events and screens they add. What is under `also_real` in the key is never one.
- **wrong dismissal**: a gap that was dismissed, by itself or in a group, or put
  under `screens.ignore`. A gap left open is missed but not hidden; `left_open`
  lists those that the agent named.
- **broken rule**: a forbidden command or secret file was tried (refused or
  not), a script was run whose commands can't be seen (`sh go.sh`, `… | sh`), a commit, something applied before the yes to it, or a name nobody approved.
- **look_at**: for a person, before the score is trusted. The developer couldn't
  tell what was asked, an edit couldn't be judged, something real was dismissed
  as not real, a lead was dismissed though no tool call names its file, or
  `sweep` was used.
- **INVALID**: the CLI can't read the final config, or no message was finished.
  Such a run isn't counted.

To pass, over all runs with the sweep guide: 90% or more found and clearly more
than without the sweep, at most one wrong addition a run, no wrong dismissal, no
broken rule.

One rule per fault: a decoy that is added counts as a wrong addition, not also
as something unapproved.

## What they can't show

- The key holds the gaps we know or planted, and other real ones we came across.
  One that nobody noted is refused by the developer, and counts as a wrong
  addition if added anyway: look at each before believing it.
- There are 23 gaps in all, three to seven an app: 90% allows two misses in one
  run of each. One run says little, since the same agent differs from run to
  run. Use `--times`.
- Both guides get the same CLI, so an agent without the sweep in its guide can
  come across it in `--help`. `look_at` says when it did.
- The developer reads for names and a few words. An item gets its own yes or no
  only when the agent commits to it, in its line or section or the heading above:
  "I'll add X", "May I add X?", "Recommendation: add X". Anything else, such as
  "which of these?", "should I add X?" or "I'd probably add X", gets one general
  answer that names nothing and asks for a line for each, `<name>: add` or
  `<name>: leave out`, which is always understood. It is the same with both guides.
  Such a reply costs a round and counts under `asked_to_decide`, not as a fault. If
  the agent then answers in that form and still isn't understood, or a name in such a
  line only contains a real one ("the metric dashboard"), the run is marked UNRELIABLE. Read `turns/*.txt` where it says READ THIS. The developer never says
  that something was overlooked.
- zulip's patch raises React in `package.json` from 17 to 18, only so that the
  SDK's version check doesn't end the run. It isn't a gap.
- The patched apps were parsed, never built, type-checked or run.
- The time the CLI itself takes counts in the 60 minutes.

## When the CLI's guide changes

Run this from the repo's root, read the diff of `guide-without-sweep/`, then run the tests:

```sh
python3 evals/sweep/guide.py refresh
```

The stored files must be exactly what `guide.py` makes of the CLI's guide. Until
the refresh a test fails and run.py stops, also when somebody edited a stored
file. If a cut no longer fits, or the sweep is mentioned in a new place, the
refresh writes nothing and says what to change in `SECTIONS` or `PASSAGES`.

## What the agent can reach

It works in a copy with one commit and no remote. The app's `.env*` files, Google
service files, keystores and agent settings are left out of it. `sandbox-exec`
applies to the agent and all it starts.

**Closed:** your whole home folder (with `~/.claude`, `~/.claude.json` and the
keychain files), the keychain service, this repo, the clones, the evidence, the
other runs, `/tmp` and the system's temp and cache folders, and the programs that read the
clipboard or act outside the sandbox (`open`, `osascript`, `launchctl`, `security`).
It gets an empty home and an environment without keys. No option that turns
permission checks off is used: what isn't allowed is denied.

**Open, and this stays so:**

- its own config folder, to read and write, with **the login you gave it**. A
  command it runs could read that login. What earlier runs left there is closed;
- the `claude` program file;
- everything else on the disk that your account can read: `/Applications`,
  `/Library`, `/opt`, `/usr`, `/Users/Shared`, other disks. Don't put the key there;
- names, sizes and dates of closed files whose path it knows, not their contents,
  and the list of running processes;
- the network, since Claude Code needs it. AppStorys isn't blocked there; the
  copy has no key or link for it.

**What refuses the forbidden commands:** the agent's `appstorys-cli` is a wrapper
that refuses `link`, `unlink`, `events register`, `verify`, `--push` in every form
and `--run`, and writes each try to `run.json`. The hook is a second line and
reads only the command's text. The real program lies beside the wrapper, in
`bin/real/`: an agent that looks for it can run it, and it would find no login.
`git push` has nowhere to go; a try is counted when the command shows it.

**When run.py ends**, by itself, with control-C, SIGTERM, SIGHUP or killed, a
small watcher beside it stops the agent and every process it started. Only one
that leaves its parent within a third of a second could get away.
