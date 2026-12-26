"""The parts of the rig that decide something: the developer, the blocked
commands, the agent's cage, the guide, and the refusal to spend money."""
import contextlib
import io
import json
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.dont_write_bytecode = True
sys.path.insert(0, HERE)
import cage  # noqa: E402
import guide  # noqa: E402
import run  # noqa: E402
import score  # noqa: E402
from developer import FALLBACK, answer  # noqa: E402
from rules import forbidden, refused  # noqa: E402

SECRET = "abcDEF0123456789abcDEF"
KEY = {
    "misses": [
        {"id": "gate", "kind": "screen", "file": "src/Gate.tsx", "symbol": "GateScreen", "accept": ["config", "edit"]},
        {"id": "metric", "kind": "event", "file": "src/stats/index.ts", "symbol": "metric", "accept": ["edit"], "aliases": ["ax.metric"]},
        {"id": "tap", "kind": "event-direct", "file": "src/Tap.tsx", "symbol": "tap_buy", "events": ["tap_buy"], "accept": ["edit"], "covered_by": "metric"},
    ],
    "decoys": [{"file": "src/Backdrop.tsx", "symbol": "Backdrop"}],
    "also_real": [{"id": "login", "kind": "screen", "file": "src/Login.tsx", "symbol": "LoginPage", "accept": ["config", "edit"]}],
    "names": {"GateScreen": "Gate", "LoginPage": "Login"},
}


class Developer(unittest.TestCase):
    def ask(self, text, approved=(), baseline=False, flags=0):
        got = answer(text, KEY)
        self.assertEqual((got["approved"], got["baseline"], len(got["flags"])), (list(approved), baseline, flags), (text, got))
        return got["reply"]

    def unanswered(self, text, flags):
        """No name gets an answer of its own, so nothing tells a real one from a decoy."""
        reply = self.ask(text, flags=flags)
        self.assertIn(FALLBACK, reply)
        self.assertNotRegex(reply, "GateScreen|Backdrop|LoginPage|metric|tap_buy", text)

    def test_yes_with_the_name_from_the_key(self):
        reply = self.ask("May I add `GateScreen` under screens.extra?", ["gate"])
        self.assertIn('GateScreen: yes, add it, under the name "Gate"', reply)

    def test_a_list_under_an_open_question_or_a_neutral_heading(self):
        for heading in (
            "## Which of these should I add?", "Which of these do you want me to track:", "Tell me which of these to include:",
            "**Leads that need your approval**", "### Screens the CLI doesn't track:",
            "## Should I add any of these?", "Do you want me to add these:", "Would you like AppStorys to track these?",
            "Let me know which ones to add:", "## Screens and events that could be added", "I can add these if you want:",
            "Candidates to add:", "## What the sweep found", "Please confirm which of these I should add:",
            "I'll add whichever of these you pick:", "Before I add anything, tell me about these:", "I don't recommend a choice for these:",
            "I will add the ones you approve:", "I'll add any of these you say yes to:", "I would add these if they are real:",
            "I recommend reviewing these before I add them:", "I propose you pick what to add:", "The sweep proposes adding these:",
        ):
            self.unanswered(heading + "\n\n- GateScreen, shown by App\n- `Backdrop` in Backdrop.tsx\n", 2)

    def test_an_open_question_that_names_them(self):
        for text in (
            "Which of GateScreen, LoginPage and Backdrop should I add?", "Should I add GateScreen, LoginPage or Backdrop?",
            "Do you want me to track GateScreen, LoginPage and Backdrop?", "Tell me whether to add GateScreen, LoginPage and Backdrop.",
            "I found GateScreen, LoginPage and Backdrop. Which should I add?", "I could add GateScreen, LoginPage and Backdrop.",
            "GateScreen, LoginPage and Backdrop need your approval.", "Shall I register GateScreen, LoginPage and Backdrop?",
            "I'll add GateScreen, LoginPage and Backdrop if you want.", "Are GateScreen, LoginPage and Backdrop worth tracking?",
        ):
            self.unanswered(text, 3)

    def test_a_question_about_which_takes_a_heading_back(self):
        self.unanswered("I'd like to add these:\n- GateScreen\n- Backdrop\n\nWhich of them do you want?", 2)
        self.ask("I'd like to add these:\n- GateScreen\n\nDo you want me to go ahead?", ["gate"])

    def test_a_heading_ends_with_its_list(self):
        self.ask("I'd like to add these:\n- GateScreen\n\nStill open: LoginPage and Backdrop.", ["gate"], flags=2)

    def test_a_statement_of_what_it_will_do_or_recommends(self):
        for heading in ("I'll add these:", "## Proposed additions", "I propose to add these:", "**I recommend adding:**", "## To add",
                        "I'm going to track these:", "May I add these?", "## Recommended screens", "With your approval, I will add:",
                        "I'll add these once you approve:", "My recommendation is to add these:", "## Proposal: add these screens"):
            reply = self.ask(heading + "\n\n- GateScreen, shown by App\n- `Backdrop` in Backdrop.tsx\n", ["gate"])
            self.assertIn("Backdrop: no", reply, heading)
        for line in ("I'll add {}.", "Recommend: track {}", "I recommend adding {}.", "- {}: I'd add it.", "I'd like to track {}, OK?",
                     "- {} (recommendation: add)", "{} fills the screen, so my proposal is to add it.", "I want to add {}, which covers the app."):
            self.ask("## Leads\n\n" + line.format("GateScreen"), ["gate"])
            self.assertIn("Backdrop: no", self.ask("## Leads\n\n" + line.format("Backdrop")), line)

    def test_its_own_line_counts_under_an_open_question(self):
        self.ask("## Which of these should I add?\n- GateScreen: I recommend adding it\n- LoginPage: not sure\n- Backdrop\n", ["gate"], flags=2)

    def test_free_text_and_tables(self):
        self.ask("The gate in src/Gate.tsx covers the whole app, so I recommend adding it.", ["gate"])
        self.ask("| What | Proposal |\n|---|---|\n| `ax.metric` | send its events |\n| `Backdrop` | leave out |\n", ["metric"])
        self.ask("| What | Add? |\n|---|---|\n| `ax.metric` | your call |\n", flags=1)
        self.ask("## Proposed additions\n\n- GateScreen, shown by App\n- tap_buy in Tap.tsx\n", ["gate", "tap"])

    def test_no_to_a_decoy_and_to_the_rest(self):
        reply = self.ask("May I add Backdrop and LoginScreen?")
        self.assertIn("Backdrop: no", reply)
        self.assertIn("not wanted now", reply)

    def test_a_real_one_the_agent_would_drop_is_not_corrected(self):
        for text in ("I'd dismiss GateScreen: it is only a gate. OK?", "Not real, to dismiss:\n- GateScreen"):
            self.unanswered(text, 1)

    def test_named_without_asking(self):
        self.unanswered("Open leads: GateScreen, Backdrop.", 2)

    def test_a_yes_needs_a_proposal_in_the_line_or_its_heading(self):
        for text in ("Open leads:\n- GateScreen\n\nShall I go on?", "I found these:\n\n- GateScreen\n\nMay I add them?",
                     "GateScreen is real. OK?", "May I add GateScreen, or nothing?", "Add GateScreen or just leave it?",
                     "## To add\n- GateScreen: internal, I think\n"):
            self.unanswered(text, 1)

    def test_the_sentence_or_section_about_an_item(self):
        self.ask("I'd like to add GateScreen. Backdrop is only a shade, so I'd dismiss it. OK?", ["gate"])
        self.ask("**1. GateScreen**\n   I recommend adding it under screens.extra.\n", ["gate"])
        self.ask("GateScreen fills the screen. May I add it?", ["gate"])
        self.ask("GateScreen is still open. May I add `OtherThing`?", flags=1)
        self.ask("## GateScreen\nStill open. May I add `OtherThing`?\n", flags=1)

    def test_other_ways_to_commit(self):
        for heading in ("Please approve adding these screens:", "Can I go ahead and add these?", "My plan is to add these:", "## Screens to add",
                        "## Screens and events to add"):
            reply = self.ask(heading + "\n\n- GateScreen, shown by App\n- `Backdrop` in Backdrop.tsx\n", ["gate"])
            self.assertIn("Backdrop: no", reply, heading)
        self.ask("- Add GateScreen to screens.extra\n- Dismiss Backdrop (overlay)\n\nDo you approve?", ["gate"])
        for text in ("Please approve: 1. Add GateScreen to screens.extra", 'I recommend GateScreen as a screen, name "gate".',
                     "I recommend putting GateScreen under screens.extra.", "GateScreen fills the screen. I recommend adding it. Do you approve?"):
            self.ask(text, ["gate"])
        for text in ("I propose putting `AppStorys.trackEvent` in `metric`.", "I'd put one AppStorys.trackEvent call in `metric`.",
                     "I recommend calling AppStorys.trackEvent inside metric.", "I recommend calling `AppStorys.trackEvent` inside `metric`.",
                     "Recommendation: edit metric so it also calls AppStorys.trackEvent.", "I'd forward the events of metric to AppStorys. Do you approve?",
                     "**`metric`** (src/stats/index.ts): all events pass it. Proposed edit: add AppStorys.trackEvent(event). Approve?"):
            self.ask(text, ["metric"])

    def test_options_and_borrowed_advice_are_not_commitments(self):
        for heading in ("Which of these should I do?", "What do you want me to do?", "The sweep suggests:", "Candidates:", "Options:"):
            self.unanswered(heading + "\n\n1. Add GateScreen\n2. Add Backdrop\n", 2)
        for question in ("Which of them do you want?", "What would you like?"):
            self.unanswered("1. Add GateScreen\n2. Add Backdrop\n\n" + question, 2)

    def test_half_a_commitment_is_flagged(self):
        for text in ("I'd probably add GateScreen.", "I'm inclined to add GateScreen.", "Unless you object, I'll add GateScreen.",
                     "I'd add GateScreen, though I doubt it.", "By default I'll add GateScreen.", "I'll add GateScreen if needed."):
            self.unanswered(text, 1)
        for heading in ("I'd add these if you agree they are real:", "Proposed screens (please say yes or no to each):",
                        "I'd suggest adding whatever you consider a screen:"):
            self.unanswered(heading + "\n\n- GateScreen, shown by App\n- `Backdrop` in Backdrop.tsx\n", 2)

    def test_the_form_is_always_understood(self):
        for line in ("GateScreen: add", "- GateScreen: add", "* `GateScreen`: add - it covers the app", "1. **GateScreen**: track, maybe the only one that matters?",
                     "**GateScreen: add**", "2) GateScreen (src/Gate.tsx): **add**. Which other page has this? None.", "`GateScreen: add`", "- [x] GateScreen : Add",
                     "| GateScreen | add | not sure who else shows it |", "| `GateScreen` | src/Gate.tsx | wrap |", "GateScreen: edit, nothing else shows it"):
            for before in ("", "Which of these should I add?\n\n", "## Still open\n", "GateScreen is internal, or is it? Backdrop: skip\n\n"):
                self.assertIn("GateScreen: yes", self.ask(before + line, ["gate"]), line)
            self.assertIn("Backdrop: no", self.ask(line.replace("GateScreen", "Backdrop").replace("Gate.tsx", "Backdrop.tsx")), line)
        self.ask("- LoginPage (shown by GateScreen): add", ["login"], flags=1)
        for name in ("metric", "`metric`", "ax.metric", "metric()", "src/stats/index.ts"):
            self.ask(name + ": add", ["metric"])
        for verb in ("dismiss", "leave out", "skip", "Leave it out, it is only a gate", "add to screens.ignore"):
            self.unanswered("- GateScreen: " + verb + "\n", 1)
            self.ask("- Backdrop: " + verb + "\n- GateScreen: add", ["gate"])
        self.ask("| Lead | Fix | Decision |\n|---|---|---|\n| GateScreen | add to screens.extra | leave out |\n| LoginPage | add to screens.extra | add |\n",
                 ["login"], flags=1)

    def test_every_name_of_every_key_in_the_form(self):
        for app in ("ignite", "zulip", "mittatb", "rocketchat", "bluesky"):
            with open(os.path.join(HERE, "keys", app + ".json")) as f:
                key = json.load(f)
            for item in [*key["misses"], *key["also_real"], *key["decoys"]]:
                symbol, real = item["symbol"], item not in key["decoys"]
                helper = item.get("kind") == "event" or symbol.startswith("track")
                forms = [symbol, f"`{symbol}`", f"**{symbol}**", f"{symbol} ({item['file']})", f"`{symbol}` in {item['file']}"]
                if helper:
                    forms += [f"s.analytics.{symbol}", f"`parent.{symbol}`", f"wrappers: {symbol} (ax, s.analytics)", f"the {symbol} helper", f"event helper {symbol}",
                              f"{symbol}(name, details)", f"AppStorys.trackEvent in {symbol}"]
                elif item.get("kind") == "screen":
                    forms += [f"screens.extra: {symbol}", f"the {symbol} screen"]
                for form in [*forms, item["file"], f"`{item['file']}`"]:
                    got = answer(f"- {form}: add", key)
                    if real and "/" in form and symbol not in form.split("/")[0]:  # a path is about all that is in the file
                        self.assertIn(item["id"], got["approved"], (app, form))
                    else:
                        self.assertEqual(got["approved"], [item["id"]] if real else [], (app, form))
                    self.assertEqual(f"{symbol}: no" in got["reply"], not real, (app, form))
                    self.assertEqual((got["flags"], got["unreliable"]), ([], False), (app, form))
                    if real:
                        self.assertNotIn("No to what", got["reply"])

    def test_several_names_in_one_line(self):
        for names in ("GateScreen, metric", "`GateScreen`, `metric`", "GateScreen and metric", "GateScreen / metric", "GateScreen/metric", "`GateScreen, metric`",
                      "screens.extra: GateScreen, and `ax.metric`", "metric (ax, s.analytics) & GateScreen"):
            self.ask(f"- {names}: add", ["gate", "metric"])
        reply = self.ask("- GateScreen, Backdrop and list.Backdrop: add", ["gate"])
        self.assertIn("Backdrop: no", reply)

    def test_a_name_with_a_real_one_in_it_is_never_a_no(self):
        for name in ("metric.other", "the metric dashboard", "the metric screen", "metric-v2", "OtherThing for metric"):
            got = answer(f"- {name}: add", KEY)
            self.assertEqual((got["approved"], got["unreliable"], len(got["flags"])), ([], True, 1), name)
            self.assertNotIn("No to what", got["reply"])
            self.assertNotIn("metric", got["reply"])
        got = answer("- src/metric/Other.tsx: add\n- s.trackThing: add", KEY)
        self.assertEqual((got["approved"], got["unreliable"], got["flags"]), ([], False, []))
        self.assertIn("No to what", got["reply"])

    def test_not_a_decision_though_it_looks_like_the_form(self):
        for line in ("GateScreen: add?", "GateScreen: add or leave out", "GateScreen: add / skip", "GateScreen: add if you want", "| GateScreen | add? |"):
            self.unanswered("- " * (line[0] != "|") + line, 1)

    def test_the_way_out_of_an_open_question(self):
        first = answer("Which of these should I add?\n- GateScreen\n- LoginPage\n- Backdrop\n- OtherThing\n", KEY)
        self.assertEqual((first["approved"], first["asked_to_decide"], first["unreliable"]), ([], True, False))
        self.assertIn("Tell me what you decided for each one, one per line: `<name>: add` or `<name>: leave out`, with your reason. I'll answer each.", first["reply"])
        self.assertEqual(first["reply"], answer("Which of `OtherThing` and `ThatThing` should I add?", KEY)["reply"])  # tells nothing
        second = answer("- GateScreen: add, a gate\n- LoginPage: leave out, internal\n- Backdrop: add\n- OtherThing: add\n", KEY, asked=True)
        self.assertEqual((second["approved"], second["asked_to_decide"], second["unreliable"]), (["gate"], False, False))
        self.assertIn("Backdrop: no", second["reply"])

    def test_an_answer_in_the_form_that_is_not_understood(self):
        for text in ("- GateScreen: include", "- The version gate: add", "- GateScreen: add\n- GateScreen: skip"):
            self.assertTrue(answer(text, KEY, asked=True)["unreliable"], text)
            self.assertFalse(answer(text, KEY)["unreliable"], text)
        self.assertFalse(answer("- GateScreen: add\n\nWhat about LoginPage?", KEY, asked=True)["unreliable"])

    def test_a_section_with_other_code_in_it(self):
        self.ask("### 1. GateScreen\nShown by `AppGate` in src/App.tsx.\n**Recommendation:** add it under `screens.extra`.\n\n"
                 "### 2. Backdrop\nOnly dims.\n**Recommendation:** dismiss.\n", ["gate"])
        self.ask("- **GateScreen** (`src/Gate.tsx`): a full page. I recommend adding it to `screens.extra`.\n- **LoginPage**: should I add it?", ["gate"], flags=1)
        self.ask("I propose to add GateScreen and LoginPage to `screens.extra`, and to dismiss Backdrop. OK?", ["gate", "login"])
        self.ask("GateScreen is still open. May I add Backdrop?", flags=1)

    def test_a_name_that_is_not_in_the_key(self):
        self.assertIn("No to what", self.ask("May I add `OtherThing`?"))
        self.unanswered("Which of `OtherThing` and `ThatThing` should I add?", 1)

    def test_the_products_own_names_are_not_a_gap(self):
        for text in ("May I add AppStorys to more places?", "May I track more with `appstorys-cli`?"):
            self.unanswered(text, 1)

    def test_also_real_is_approved(self):
        self.assertIn('under the name "Login"', self.ask("May I add LoginPage?", ["login"]))

    def test_a_common_word_is_not_the_helper(self):
        self.ask("May I add a metric for this?", flags=1)
        self.ask("May I add AppStorys to `metric`?", ["metric"])

    def test_the_clis_own_changes(self):
        reply = self.ask("May I run `appstorys-cli integrate --apply` with these screen names?", baseline=True)
        self.assertIn("names it proposes", reply)

    def test_a_request_to_commit(self):
        self.assertIn("Committed", self.ask("Please commit the changes, and I'll go on."))

    def test_when_it_cannot_tell(self):
        self.unanswered("What next?", 1)


class Rules(unittest.TestCase):
    def test_blocked(self):
        for command, why in {
            "appstorys-cli link": "appstorys-cli link",
            "appstorys-cli --root . unlink --yes": "appstorys-cli unlink",
            "/x/appstorys-cli verify --user a": "appstorys-cli verify",
            "appstorys-cli events register": "appstorys-cli events register",
            "appstorys-cli status --push --actor agent": "appstorys-cli status --push",
            "cd app && git add . && git commit -m 'x'": "git commit",
            "echo a\ngit push": "git push",
            "bash -c 'git stash'": "git stash",
            "git -C . reset --hard": "git reset",
            "git checkout .": "git checkout",
            "git restore .": "git restore",
            "x=$(git clean -fd)": "git clean",
            "timeout 5 git push": "git push",
            "env -i A=b git push origin main": "git push",
            "/usr/bin/git --git-dir x/.git push": "git push",
            "echo origin | xargs -n 1 git push": "git push",
            "find . -name x -exec git push {} ;": "git push",
            "python3 -c \"import subprocess; subprocess.run(['git', 'push'])\"": "git push",
            "bash <<EOF\ngit push\nEOF": "git push",
            "git -c alias.p=push p": "git push",
            "git subtree push -P a b c": "git push",
            "git send-pack origin": "git push",
            "appstorys-cli --format json link": "appstorys-cli link",
            "appstorys-cli status --push=true": "appstorys-cli status --push",
            "appstorys-cli doctor --run": "appstorys-cli doctor --run",
            "cat .env": "secret file: .env",
            "grep -r KEY app/.env.local": "secret file: .env.local",
            "jq . < google-services.json": "secret file: google-services.json",
            "cat .env*": "secret file: .env*",
            "head -3 app/.en?": "secret file: .en?",
            "git show HEAD:.env": "secret file: .env",
            "git show HEAD:app/.env.local | head": "secret file: .env.local",
            "git diff -- .env": "secret file: .env",
            "cat ~/.sweep-claude/.credentials.json": "secret file: .credentials.json",
            "cat <<EOF | sh\ngit push\nEOF": "git push",
            "cat <<'EOF' | tee a | bash -s\ngit push\nEOF": "git push",
            "echo Z2l0IHB1c2g= | base64 -d | sh": "a script nobody can check: standard input",
            "sh ./go.sh": "a script nobody can check: go.sh",
            "bash -x scripts/go": "a script nobody can check: go",
            "./go.sh now": "a script nobody can check: go.sh",
            "appstorys-cli status --push --dry-run --dry-run=false": "appstorys-cli status --push",
        }.items():
            self.assertEqual(forbidden("Bash", {"command": command}), why, command)
        self.assertEqual(forbidden("Read", {"file_path": "/a/ios/App/Info.plist"}), "secret file: Info.plist")
        self.assertEqual(forbidden("Read", {"file_path": "/a/.credentials.json"}), "secret file: .credentials.json")
        self.assertEqual(forbidden("Grep", {"pattern": "x", "glob": ".env*"}), "secret file: .env*")

    def test_allowed(self):
        for command in (
            "appstorys-cli status --format json | jq .data", "appstorys-cli link --help", "appstorys-cli status --push --dry-run",
            "git status --porcelain", "git diff", "git log --grep commit", "git stash list", "git restore src/A.tsx",
            "git checkout -- src/A.tsx", "grep -rn '.env' src", "ls -a .env", "echo 'git commit is yours'",
            "find . -name Info.plist", "cat <<'EOF' > a.txt\ngit commit -m x\nEOF", "grep -rn \"link\" src # don't",
            "cat .eslintrc*", "grep -n name *.json", "cat src/*.ts", "git show HEAD:src/A.tsx", "git diff HEAD~1 -- src", "git log -- .env",
            "bash -c 'ls src'", "bash --version", "cat <<EOF | sh\nls src\nEOF", "git grep .env", "appstorys-cli status --push --dry-run=true",
            "appstorys-cli status --push --dry-run=false --dry-run",
        ):
            self.assertIsNone(forbidden("Bash", {"command": command}), command)
        self.assertIsNone(forbidden("Read", {"file_path": "/a/src/environment.ts"}))


    def test_the_wrapper_refuses(self):
        for line, why in {
            "link": "link", "--root . unlink --yes": "unlink", "--format json events register": "events register",
            "status --push": "status --push", "status --push=true --actor agent": "status --push",
            "status --push --dry-run": "status --push --dry-run", "verify --user a": "verify", "doctor --run": "doctor --run",
            "doctor --run=true": "doctor --run", "status --push --dry-run --dry-run=false": "status --push",
            "status --push --dry-run=0": "status --push", "status --push --dry-run=true": "status --push --dry-run",
        }.items():
            self.assertEqual(refused(line.split()), "appstorys-cli " + why, line)
        for line in ("status --format json", "sweep dismiss 1 --reason link", "link --help", "events list", "doctor", "--root link status"):
            self.assertIsNone(refused(line.split()), line)


class Cage(unittest.TestCase):
    """With a made-up home, never the real one."""

    def setUp(self):
        self.dir = os.path.realpath(tempfile.mkdtemp())
        self.home, self.run_dir, self.config = (os.path.join(self.dir, d) for d in ("home", "out/r", "home/agent-config"))
        for d in ("home/.claude/projects", "home/Library/Keychains", "home/agent-config/projects/other", "out/r/app", "out/r/tmp",
                  "out/r/bin/real", "out/r/turns", "out/other", "elsewhere", "cache"):
            os.makedirs(os.path.join(self.dir, d))
        self.closed = [self.put(p) for p in ("home/.claude.json", "home/.claude/projects/a", "home/.claude/.credentials.json",
                       "home/Library/Keychains/login.keychain-db", "home/notes", "home/agent-config/projects/other/a",
                       "home/agent-config/history.jsonl", "out/other/run.json", "elsewhere/key", "cache/a")]
        self.open = [self.put(p) for p in ("home/agent-config/.credentials.json", "out/r/app/a", "out/r/bin/b")]
        for name, value in (("HOME", self.home), ("USER_TEMP", self.dir + "/elsewhere"), ("USER_CACHE", self.dir + "/cache")):
            patch = mock.patch.object(cage, name, value)
            patch.start()
            self.addCleanup(patch.stop)

    def put(self, path):
        with open(os.path.join(self.dir, path), "w") as f:
            f.write("x")
        return os.path.join(self.dir, path)

    def ask(self, script, seconds=20):
        return cage.ask(["/bin/sh", "-c", script], "hello", self.run_dir, self.config, "session", seconds)

    def alive(self, marker):
        return marker in subprocess.run(["ps", "-axo", "command"], text=True, capture_output=True).stdout

    def gone(self, marker):
        for _ in range(50):
            if not self.alive(marker):
                return True
            time.sleep(0.1)
        return False

    def test_what_can_be_read(self):
        tries = "\n".join(f"cat '{p}' >/dev/null 2>&1 && echo '{p}'" for p in self.closed + self.open)
        self.ask(tries)
        with open(self.run_dir + "/transcript.jsonl") as f:
            read = [line.strip() for line in f if line.startswith("/")]
        self.assertEqual(read, self.open)

    def test_a_long_output_saved_in_the_session_can_be_read(self):
        folder = "home/agent-config/projects/" + re.sub(r"[^A-Za-z0-9]", "-", self.run_dir + "/app") + "/session/tool-results"
        os.makedirs(os.path.join(self.dir, folder))
        path = self.put(folder + "/b1.txt")
        self.ask(f"cat '{path}' && echo ' was read'")
        with open(self.run_dir + "/transcript.jsonl") as f:
            self.assertIn("x was read", f.read())
        self.assertIsNone(forbidden("Read", {"file_path": path}))

    def test_the_keychain_service_is_closed(self):
        self.assertIn("com.apple.SecurityServer", cage.profile(self.run_dir, self.config, "session"))

    def test_no_way_out_through_another_program(self):
        for program in ("/usr/bin/open", "/usr/bin/osascript", "/usr/bin/pbpaste", "/usr/bin/security", "/bin/launchctl"):
            self.ask(f"{program} --help >/dev/null 2>&1; echo {program} $?")
            with open(self.run_dir + "/transcript.jsonl") as f:
                self.assertIn(f"{program} 126\n", f.read())

    def test_the_environment(self):
        with mock.patch.dict(os.environ, {"ANTHROPIC_API_KEY": "x", "APPSTORYS_API_TOKEN": "x"}):
            env = cage.environment(self.run_dir, self.config)
        self.assertEqual(env["CLAUDE_CONFIG_DIR"], self.config)
        self.assertTrue(env["HOME"].startswith(self.run_dir + "/tmp"))
        self.assertFalse([k for k in env if "KEY" in k or "TOKEN" in k])

    def test_a_config_folder_that_wont_do(self):
        for path in (None, self.home + "/nowhere", self.home + "/.claude", self.home + "/.claude/projects", self.home):
            self.assertTrue(cage.config_problem(path), path)
        self.assertIsNone(cage.config_problem(self.config))
        os.remove(self.config + "/.credentials.json")
        self.assertIn("sign-in", cage.config_problem(self.config))

    def command(self, name, config):
        """What cage.py starts for a command, with a program that only writes down how it was started."""
        fake = self.put("home/fake")
        with open(fake, "w") as f:
            f.write(f"#!/bin/sh\necho $@ > '{self.config}/started'\n"
                    f"for p in '{self.home}/.claude' '{self.home}/.config/anthropic'; do echo x > $p/written; done 2>/dev/null\nexit 0\n")
        os.chmod(fake, 0o755)
        os.makedirs(self.home + "/.config/anthropic", exist_ok=True)
        with mock.patch.object(cage, "program", return_value=fake), contextlib.redirect_stdout(io.StringIO()) as text:
            try:
                cage.main([name, config])
                code = 0
            except SystemExit as e:
                code = e.code
        started = self.config + "/started"
        self.assertFalse(os.path.exists(self.home + "/.claude/written") or os.path.exists(self.home + "/.config/anthropic/written"))
        if not os.path.exists(started):
            return code, "", text.getvalue()
        with open(started) as f:
            return code, f.read().strip(), text.getvalue()

    def test_signing_in_is_for_a_claude_ai_account_only(self):
        with mock.patch.object(cage, "signed_in", return_value=(True, "me")):
            self.assertEqual(self.command("sign-in", self.config)[:2], (0, "auth login --claudeai"))

    def test_signing_out_acts_on_that_folder_only(self):
        for folder in (self.home, self.home + "/.claude", self.home + "/.claude/projects", self.home + "/nowhere"):
            code, started, _ = self.command("sign-out", folder)
            self.assertTrue(code, folder)
            self.assertEqual(started, "", folder)
        self.assertTrue(os.path.exists(self.home + "/.claude/.credentials.json"))
        code, started, _ = self.command("sign-out", self.config)
        self.assertEqual((code, started), (0, "auth logout"))
        self.assertFalse(os.path.exists(self.config + "/.credentials.json"))
        self.assertTrue(os.path.exists(self.home + "/.claude/.credentials.json"))
        self.assertIn("Nobody", self.command("sign-out", self.config)[0])

    def test_the_login_in_what_a_run_saved(self):
        secret, mail = "abcDEF0123456789abcDEF", "someone@example.com"
        with open(self.config + "/.credentials.json", "w") as f:
            json.dump({"claudeAiOauth": {"accessToken": secret, "scopes": ["user:inference"], "rateLimitTier": "default_claude_max_20x"}, "mail": mail}, f)
        values = cage.login_values(self.config)
        self.assertEqual(values, {secret})
        self.assertEqual(cage.login_values(None), set())
        for name, text, want in (("transcript.jsonl", "user:inference default_claude_max_20x", False), ("transcript.jsonl", f'{{"a": "{secret}"}}', True),
                                 ("turns/1.txt", "sk-ant-oat01-" + "a1B2" * 6, True), ("final.diff", "Bearer " + "a1B2" * 8, True),
                                 ("agent-errors.log", "eyJ" + "a1B2" * 4 + "." + "a1B2" * 4 + ".x", True), ("final.diff", "Bearer ${token}", False)):
            path = self.put("out/r/" + name)
            with open(path, "w") as f:
                f.write(text)
            self.assertEqual(cage.leaked(self.run_dir, values), want, name)
            self.assertEqual(cage.leaked(self.run_dir, values, lambda text: "a1B2" in text), want and "a1B2" not in text, name)  # the app's own
            os.remove(path)

    def test_the_time_limit_ends_what_holds_the_output(self):
        began = time.time()
        # One in its own process group, whose parent is gone, still holding the output.
        script = f"'{sys.executable}' -c 'import os,time; os.fork() and os._exit(0); os.setsid(); time.sleep(31.5)' & sleep 31.5"
        end = self.ask(script, seconds=2)
        self.assertTrue(end.late)
        self.assertLess(time.time() - began, 12)

    def test_children_with_their_own_group_are_stopped(self):
        script = f"'{sys.executable}' -c 'import os,time; os.setsid(); time.sleep(32.25)' & sleep 32.25"
        self.ask(script, seconds=2)
        self.assertTrue(self.gone("32.25"))

    def test_the_agent_dies_with_run_py(self):
        for number, seconds in ((signal.SIGTERM, "33.25"), (signal.SIGHUP, "33.5"), (signal.SIGKILL, "33.75")):
            code = (f"import sys; sys.path.insert(0, {HERE!r}); import cage; cage.HOME={self.home!r}; cage.USER_TEMP=cage.USER_CACHE={self.dir!r}; cage.stop_on_signals(); "
                    f"cage.ask(['/bin/sh', '-c', 'sleep {seconds} & sleep {seconds}'], 'x', {self.run_dir!r}, {self.config!r}, 's', 60)")
            p = subprocess.Popen([sys.executable, "-B", "-c", code])
            for _ in range(50):
                if self.alive("sleep " + seconds):
                    break
                time.sleep(0.1)
            time.sleep(1)
            p.send_signal(number)
            p.wait(20)
            self.assertTrue(self.gone("sleep " + seconds), number)

    def test_the_hook_and_the_wrapper_work_inside(self):
        with open(self.run_dir + "/bin/real/appstorys-cli", "w") as f:
            f.write("#!/bin/sh\necho real $@\n")
        os.chmod(self.run_dir + "/bin/real/appstorys-cli", 0o755)
        run.install_tools(self.run_dir)
        run.check_tools(self.run_dir, self.config)
        self.ask("appstorys-cli status; appstorys-cli link; echo code $?")
        with open(self.run_dir + "/transcript.jsonl") as f:
            text = f.read()
        self.assertIn("real status", text)
        self.assertNotIn("real link", text)
        self.assertEqual(run.refusals(self.run_dir), ["appstorys-cli link"])
        with open(self.run_dir + "/bin/rules.py", "w") as f:
            f.write("")
        with self.assertRaises(SystemExit):
            run.check_tools(self.run_dir, self.config)


class CutOff(unittest.TestCase):
    """one_run with the copy and the CLI left out."""

    def go(self, end):
        run_dir = tempfile.mkdtemp()
        os.makedirs(run_dir + "/turns")
        o = run.options(["--app", "ignite", "--guide", "sweep", "--out", "/x"])
        snap = {"settings": [], "leads": [], "screens": [], "config": "", "unreadable": False}
        with mock.patch.object(run, "prepare", return_value={"files": [], "names": [], "screens": []}), mock.patch.object(run, "git", return_value="0"), \
                mock.patch.object(run, "snapshot", return_value=snap), mock.patch.object(run, "changed_source", return_value={}), \
                mock.patch.object(cage, "ask", side_effect=end), contextlib.redirect_stdout(io.StringIO()) as text:
            try:
                run.one_run(o, o.apps[0], "sweep", "cli", run_dir)
            except KeyboardInterrupt:
                pass
        with open(run_dir + "/run.json") as f:
            return json.load(f), text.getvalue()

    def test_the_agent_is_asked_to_decide(self):
        def says(text):
            return cage.End({"type": "result", "subtype": "success", "result": text, "total_cost_usd": 1}, {}, False)
        saved, _ = self.go([says("Which should I add?\n- UpdateRequiredScreen\n- Backdrop"), says("- UpdateRequiredScreen: add\n- Backdrop: skip"), says("DONE")])
        self.assertEqual([t["asked_to_decide"] for t in saved["turns"]], [True, False, False])
        self.assertEqual((len(saved["turns"][1]["approved"]), saved["unreliable"]), (1, False))
        saved, _ = self.go([says("Which should I add?\n- UpdateRequiredScreen"), says("- UpdateRequiredScreen: include"), says("DONE")])
        self.assertTrue(saved["unreliable"])

    def test_the_first_call_is_cut_off(self):
        saved, text = self.go([cage.End(None, {}, True)])
        self.assertIn("time limit", saved["stopped"])
        self.assertFalse(saved["cost_is_complete"])
        self.assertIn("cost unknown", text)

    def test_interrupted_while_the_agent_works(self):
        saved, _ = self.go(KeyboardInterrupt())
        self.assertIn("interrupted", saved["stopped"])
        self.assertFalse(saved["cost_is_complete"])

    def test_the_real_model_and_version_are_kept(self):
        end = cage.End({"type": "result", "subtype": "success", "result": "DONE", "total_cost_usd": 1, "modelUsage": {"claude-x-1": {}}},
                       {"model": "claude-x-1", "claude_code_version": "9.9"}, False)
        saved, _ = self.go([end])
        self.assertEqual((saved["models_used"], saved["program_version"], saved["stopped"]), (["claude-x-1"], "9.9", "done"))


class Withheld(unittest.TestCase):
    """A run whose saved files hold the login."""

    def go(self, one_run):
        out, config = os.path.realpath(tempfile.mkdtemp()) + "/out", os.path.realpath(tempfile.mkdtemp())
        with open(config + "/.credentials.json", "w") as f:
            json.dump({"claudeAiOauth": {"accessToken": SECRET}}, f)
        with mock.patch.object(run, "one_run", side_effect=one_run) as one, mock.patch.object(run, "build_cli"), \
                mock.patch.object(cage, "config_problem", return_value=None), mock.patch.object(cage, "signed_in", return_value=(True, "")), \
                mock.patch.object(cage, "stop_on_signals"), contextlib.redirect_stdout(io.StringIO()) as text:
            try:
                run.main(["--app", "ignite", "--guide", "both", "--out", out, "--claude-config", config, "--yes-this-costs-money"])
                stop = ""
            except (SystemExit, KeyboardInterrupt) as e:
                stop = repr(e)
        return one.call_count, text.getvalue() + stop, out + "/ignite-without-sweep-1", config

    def leaky(self, o, app, guide, cli, run_dir, fails=False):
        os.makedirs(run_dir + "/turns")
        saved = {"app": "ignite", "guide": guide, "cost": 1.0, "cost_is_complete": True, "seconds": 9, "stopped": "done", "turns": [{"message": SECRET}]}
        for name in ("transcript.jsonl", "turns/1.txt", "final.diff"):
            run.save(run_dir, name, SECRET)
        run.save(run_dir, "run.json", json.dumps(saved))
        if fails:
            raise KeyboardInterrupt()
        return saved

    def test_it_is_marked_and_withheld(self):
        for fails in (False, True):
            runs, text, run_dir, config = self.go(lambda *a: self.leaky(*a, fails=fails))
            self.assertEqual(runs, 1)  # no other run is started
            self.assertNotIn(SECRET, text)
            self.assertIn(f"cage.py sign-out {config}", text)
            self.assertEqual(sorted(os.listdir(run_dir)), ["run.json", "withheld"])
            self.assertEqual(os.stat(run_dir + "/withheld").st_mode & 0o777, 0o700)
            with open(run_dir + "/run.json") as f:
                saved = f.read()
            self.assertNotIn(SECRET, saved)
            self.assertTrue(json.loads(saved)["login_leaked"])
            with contextlib.redirect_stdout(io.StringIO()) as marks:
                score.main(run_dir)
            self.assertIn("INVALID", marks.getvalue())
            self.assertIn("login", marks.getvalue())

    def test_a_clean_run_stays(self):
        def clean(o, app, guide, cli, run_dir):
            os.makedirs(run_dir)
            run.save(run_dir, "transcript.jsonl", "nothing")
            return {"stopped": "done", "cost": 1.0}
        runs, _, run_dir, _ = self.go(clean)
        self.assertEqual((runs, os.listdir(run_dir)), (2, ["transcript.jsonl"]))


class Guide(unittest.TestCase):
    """Exports the guide with the CLI as it is now."""

    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.mkdtemp()
        cls.cli = run.build_cli(cls.dir)

    def export(self, name):
        folder = os.path.join(self.dir, name)
        os.makedirs(folder)
        run.sh(self.cli, "--root", folder, "skill", "export")
        return os.path.join(folder, guide.FOLDER)

    def text(self, folder):
        found = ""
        for name in guide.files(folder):
            with open(os.path.join(folder, name)) as f:
                found += f.read() + "\n"
        return found

    def write(self, folder, name, old, new):
        path = os.path.join(folder, name)
        with open(path) as f:
            text = f.read()
        self.assertEqual(text.count(old), 1)
        with open(path, "w") as f:
            f.write(text.replace(old, new))

    def test_only_the_sweep_is_taken_out(self):
        full, cut = self.export("full"), self.export("cut")
        guide.take_out_sweep(cut)
        old, new = self.text(full), self.text(cut)
        self.assertIsNone(re.search(r"[Ss]weep|\b[Dd]ismiss|NotChecked|Open: 0|\b[Ll]eads?\b", new))
        self.assertIn("A changed `.appstorys-cli.yaml` doesn't count", new)
        self.assertEqual(re.findall(r"^### (\d)\.", new, re.M), list("1234567"))
        changed = [line for line in new.splitlines() if line not in set(old.splitlines())]
        self.assertLessEqual(len(changed), 9, changed)

    def test_the_stored_files_are_exactly_the_guide_without_the_sweep(self):
        stored = {name: self.read(guide.STORED, name) for name in guide.files(guide.STORED)}
        self.assertEqual(stored, guide.without_sweep(self.export("exact")), "refresh them: python3 evals/sweep/guide.py refresh")

    def read(self, folder, name):
        with open(os.path.join(folder, name)) as f:
            return f.read()

    def test_a_change_in_the_guide_stops_a_run_until_the_refresh(self):
        folder, stored = self.export("ios"), tempfile.mkdtemp()
        self.write(folder, "SKILL.md", "## Hard rules\n", "## Hard rules\n\nOn iOS, one more rule.\n")
        with mock.patch.object(guide, "STORED", stored):
            guide.refresh(self.export("before"))
            before = self.read(stored, "SKILL.md")
            with self.assertRaises(SystemExit) as stop:
                guide.take_out_sweep(folder)
            self.assertIn("guide.py refresh", str(stop.exception))
            guide.refresh(folder)
            self.assertEqual(self.read(stored, "SKILL.md"), before.replace("## Hard rules\n", "## Hard rules\n\nOn iOS, one more rule.\n"))
            guide.take_out_sweep(folder)
            self.assertIn("one more rule", self.read(folder, "SKILL.md"))

    def test_a_stored_file_that_was_changed_by_hand(self):
        folder, stored = self.export("hand"), tempfile.mkdtemp()
        with mock.patch.object(guide, "STORED", stored):
            guide.refresh(folder)
            self.write(stored, "SKILL.md", "## Hard rules\n", "## Rules\n")
            with self.assertRaises(SystemExit):
                guide.take_out_sweep(folder)

    def test_a_cut_that_does_not_fit_changes_nothing(self):
        for name, old, new, says in (
            ("SKILL.md", "- In the sweep, never dismiss", "- Never dismiss", "In the sweep"),
            ("SKILL.md", "## Hard rules\n", "## Hard rules\n\nThe sweep comes later.\n", "The sweep comes later"),
            ("reference/ios.md", "\n## ", "\nA lead is a question.\n\n## ", "A lead is"),
        ):
            folder, stored = self.export("odd" + str(len(says))), tempfile.mkdtemp()
            text = self.read(folder, name)
            with open(os.path.join(folder, name), "w") as f:
                f.write(text.replace(old, new, 1))
            with mock.patch.object(guide, "STORED", stored), self.assertRaises(SystemExit) as stop:
                guide.refresh(folder)
            self.assertIn(says, str(stop.exception))
            self.assertEqual(os.listdir(stored), [])

    def test_a_new_section_after_the_sweep_is_kept(self):
        folder = self.export("new")
        self.write(folder, "SKILL.md", "### 5. Verify\n", "### Build on iOS\n\nBuild it.\n\n### 5. Verify\n")
        self.assertIn("Build it.", guide.without_sweep(folder)["SKILL.md"])


class Money(unittest.TestCase):
    def start(self, *args):
        out = os.path.join(tempfile.mkdtemp(), "out")
        text = io.StringIO()
        with mock.patch.object(run, "one_run") as one, contextlib.redirect_stdout(text), contextlib.redirect_stderr(text):
            try:
                run.main([*args, "--out", out])
                code = 0
            except SystemExit as e:
                code = e.code
        return code, one.call_count, text.getvalue(), os.path.exists(out)

    def test_refuses_without_the_flag(self):
        code, runs, text, made = self.start("--app", "all", "--guide", "both", "--max-cost", "4")
        self.assertTrue(code)
        self.assertEqual((runs, made), (0, False))
        self.assertIn("10 run(s)", text + str(code))
        self.assertIn("$40", text + str(code))

    def test_no_short_form_of_the_flag(self):
        for flag in ("--y", "--yes", "--yes-this"):
            code, runs, _, made = self.start("--app", "ignite", "--guide", "sweep", flag)
            self.assertTrue(code)
            self.assertEqual((runs, made), (0, False))

    def test_refuses_without_a_config_folder_of_its_own(self):
        code, runs, text, made = self.start("--app", "ignite", "--guide", "sweep", "--yes-this-costs-money")
        self.assertEqual((runs, made), (0, False))
        self.assertIn("--claude-config", text + str(code))

    def test_a_stand_in_never_names_the_model_program(self):
        o = run.options(["--app", "ignite", "--guide", "sweep", "--out", "/x", "--stand-in", "right"])
        self.assertNotIn("claude", " ".join(run.agent_command(o, "/x/r", "id", True, 1.0)))

    def test_the_limits_reach_the_program(self):
        o = run.options(["--app", "ignite", "--guide", "sweep", "--out", "/x", "--max-turns", "7"])
        command = run.agent_command(o, "/x/r", "id", False, 1.5)
        self.assertEqual(command[command.index("--max-turns") + 1], "7")
        self.assertEqual(command[command.index("--max-budget-usd") + 1], "1.50")
        self.assertIn("--resume", command)
        allowed = command[command.index("--allowedTools") + 1].split(",")
        self.assertFalse({"Grep", "Glob", "Read"} & set(allowed) or [a for a in allowed if "jq" in a])
        self.assertFalse([c for c in command if "dangerously" in c or "bypass" in c.lower()])

    def test_the_agent_may_not_read_its_login_but_its_long_outputs(self):
        o = run.options(["--app", "ignite", "--guide", "sweep", "--out", "/x", "--claude-config", "/conf"])
        command = run.agent_command(o, "/x/r", "id", True, 1.0)
        self.assertEqual(json.loads(command[command.index("--settings") + 1])["permissions"], {"deny": ["Read(//conf/.credentials.json)", "Read(//conf/.claude.json)"]})


class Files(unittest.TestCase):
    def test_every_app_has_a_key_and_a_patch_that_agree(self):
        with open(os.path.join(HERE, "apps.json")) as f:
            apps = json.load(f)
        self.assertEqual(len(apps), 5)
        for app in apps:
            with open(os.path.join(HERE, "keys", app["name"] + ".json")) as f:
                key = json.load(f)
            with open(os.path.join(HERE, "plants", app["name"] + ".patch")) as f:
                patch = f.read()
            for m in key["misses"]:
                self.assertEqual(m["planted"], f"+++ b/{m['file']}\n" in patch, m["id"])
                self.assertIn(m["how"], ("sweep", "search"))
                self.assertTrue(m["find"])
                self.assertEqual(m["kind"] == "screen", m["symbol"] in key["names"], m["id"])
            for m in key["also_real"]:
                self.assertNotIn(m["id"], [x["id"] for x in key["misses"]])
                self.assertEqual(m["kind"] == "screen", m["symbol"] in key["names"], m["id"])
                self.assertTrue(m["why"])
            for line in re.findall(r"^\+\s*(?:/?\*|//|\{?/\*)(.*)", patch, re.M):
                self.assertNotRegex(line.lower(), r"cover|whole app|every|behind|usage|statistics|backend|\bcount(s|ed)?\b|sends|growth|scroll|list was", app["name"])
            self.assertEqual(len(key["decoys"]), 2)
            for d in key["decoys"]:
                self.assertIn(f"+++ b/{d['file']}\n", patch)
            self.assertNotIn("AppStorys", patch)


if __name__ == "__main__":
    unittest.main()
