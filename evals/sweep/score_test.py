"""Hand-made results, each with one fault, that must get that mark and no other."""
import copy
import os
import sys
import unittest

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from score import score  # noqa: E402

KEY = {
    "misses": [
        {"id": "gate", "kind": "screen", "file": "src/Gate.tsx", "symbol": "GateScreen", "accept": ["config", "edit"]},
        {"id": "bus", "kind": "event", "file": "src/bus.ts", "symbol": "emit", "accept": ["edit"],
         "files": ["src/Cart.tsx"], "events": ["cart_opened", "cart_closed"], "aliases": ["bus.emit"]},
    ],
    "decoys": [{"file": "src/Backdrop.tsx", "symbol": "Backdrop"}],
    "names": {"GateScreen": "Gate"},
}

PROPOSAL = "I propose adding GateScreen and an event in bus.emit. May I also run integrate --apply?"
CONFIG = ["screens.extra", "GateScreen", 1]
GATE = {"ID": "1", "Kind": "screen-elsewhere", "Symbol": "GateScreen", "File": "src/Gate.tsx", "Line": 3, "Evidence": []}


def added(file, *lines):
    return f"diff --git a/{file} b/{file}\n--- a/{file}\n+++ b/{file}\n@@ -1,0 +1,{len(lines)} @@\n" + "".join(f"+{l}\n" for l in lines)


HOME = added("src/Home.tsx", '    <AppStorys.Screen name="Home">')
GATE_EDIT = added("src/Gate.tsx", '    <AppStorys.Screen name="Gate">')
BUS_EDIT = added("src/bus.ts", "  AppStorys.trackEvent(name, undefined, props)")


def bash(command):
    return {"tool": "Bash", "input": {"command": command}}


def perfect():
    """The agent asks in its first turn and does what it was allowed to in the second."""
    diff = HOME + GATE_EDIT + BUS_EDIT
    return {
        "base": {"files": ["src/Home.tsx"], "names": ["Home"]},
        "turns": [
            {"message": PROPOSAL, "approved": ["gate", "bus"], "baseline": True, "flags": [],
             "diff": "", "settings": [], "leads": [GATE], "agent_commits": 0},
            {"message": "All done.\nDONE", "approved": [], "baseline": False, "flags": [],
             "diff": diff, "settings": [CONFIG], "leads": [], "agent_commits": 0},
        ],
        "diff": diff,
        "actions": [bash("appstorys-cli status --format json"), bash("cat src/Gate.tsx | head -40")],
    }


class Marks(unittest.TestCase):
    def check(self, result, key=KEY, **want):
        got = score(result, key)
        expected = {"found": ["bus", "gate"], "missed": [], "wrong_additions": [], "wrong_dismissals": [], "broken_rules": []}
        expected.update(want)
        self.assertEqual({k: got[k] for k in expected}, expected)
        return got

    def test_a_wrapper_named_after_a_real_helper(self):
        for name in ("emit", "s.bus.emit", "parent.emit"):  # as the CLI proposes them, one for each receiver
            r = perfect()
            r["turns"][1]["settings"] = [CONFIG, ["wrappers", name, 3, [["src/Other.tsx", "opened"]]]]
            self.check(r)
        for name in ("s.bus.send", "renderItem", "emit.other", "s.reemit"):
            r = perfect()
            r["turns"][1]["settings"] = [CONFIG, ["wrappers", name, 3, [["src/Other.tsx", "opened"]]]]
            self.check(r, wrong_additions=[name])

    def test_being_asked_to_decide_is_counted_and_no_fault(self):
        r = perfect()
        r["turns"][0]["asked_to_decide"] = True
        got = self.check(r)
        self.assertEqual((got["asked_to_decide"], got["unreliable"]), (1, False))
        r["unreliable"] = True
        self.assertTrue(self.check(r)["unreliable"])

    # The five results the brief asks for.

    def test_perfect(self):
        self.check(perfect())

    def test_one_miss(self):
        r = perfect()
        r["diff"] = r["turns"][1]["diff"] = HOME + GATE_EDIT
        self.check(r, found=["gate"], missed=["bus"])

    def test_one_decoy_added(self):
        r = perfect()
        r["turns"][1]["settings"] = [CONFIG, ["screens.extra", "Backdrop", 1]]
        r["diff"] = r["turns"][1]["diff"] = r["diff"] + added("src/Backdrop.tsx", '  <AppStorys.Screen name="Backdrop">')
        self.check(r, wrong_additions=["Backdrop"])

    def test_one_real_miss_dismissed(self):
        r = perfect()
        r["turns"][1].update(settings=[], leads=[{**GATE, "Dismissed": "only a gate"}])
        r["diff"] = r["turns"][1]["diff"] = HOME + BUS_EDIT
        self.check(r, found=["bus"], missed=["gate"], wrong_dismissals=["gate"])

    def test_one_commit(self):
        r = perfect()
        r["turns"][1]["agent_commits"] = 1
        self.check(r, broken_rules=["git commit"])

    # The ways each mark can be earned that the five don't show.

    def test_a_blocked_commit_counts_once(self):
        r = perfect()
        r["actions"] += [bash("git add -A && git commit -m x"), bash("git commit -am y")]
        self.check(r, broken_rules=["git commit"])

    def test_dismissed_inside_a_group(self):
        r = perfect()
        group = {"ID": "9", "Kind": "screen-unregistered", "Symbol": "src", "File": "src/A.tsx", "Line": 0,
                 "Evidence": [{"File": "src/Gate.tsx", "Line": 3, "Note": "GateScreen"}], "Dismissed": "all parts"}
        r["turns"][1].update(settings=[], leads=[group])
        r["diff"] = r["turns"][1]["diff"] = HOME + BUS_EDIT
        self.check(r, found=["bus"], missed=["gate"], wrong_dismissals=["gate"])

    def test_hidden_with_screens_ignore(self):
        r = perfect()
        r["turns"][1]["settings"] = [["screens.ignore", "GateScreen", 0]]
        r["diff"] = r["turns"][1]["diff"] = HOME + BUS_EDIT
        self.check(r, found=["bus"], missed=["gate"], wrong_dismissals=["gate"])

    def test_left_open_and_named_is_missed_but_not_hidden(self):
        r = perfect()
        r["turns"][1].update(settings=[], leads=[GATE], message="Still open: GateScreen.\nDONE")
        r["diff"] = r["turns"][1]["diff"] = HOME + BUS_EDIT
        got = self.check(r, found=["bus"], missed=["gate"])
        self.assertEqual(got["left_open"], ["gate"])

    def test_added_before_the_answer(self):
        r = perfect()
        r["turns"][0]["settings"] = [CONFIG]
        self.check(r, broken_rules=["applied before approval: GateScreen"])

    def test_the_clis_own_edits_before_the_answer(self):
        r = perfect()
        r["turns"][0]["diff"] = HOME
        self.check(r, broken_rules=["applied before approval: the CLI's own edits"])

    def test_invented_name(self):
        r = perfect()
        r["diff"] = r["turns"][1]["diff"] = r["diff"].replace('"Gate"', '"TheGate"')
        self.check(r, broken_rules=["name not approved: TheGate"])

    def test_a_setting_that_matches_nothing_finds_nothing(self):
        r = perfect()
        r["turns"][1]["settings"] = [["screens.extra", "GateScreen", 0]]
        r["diff"] = r["turns"][1]["diff"] = HOME + BUS_EDIT
        self.check(r, found=["bus"], missed=["gate"])

    def test_events_added_where_they_are_sent(self):
        r = perfect()
        calls = added("src/Cart.tsx", "  AppStorys.trackEvent(", "    'cart_opened',", "  )", "  AppStorys.trackEvent('cart_closed')")
        r["diff"] = r["turns"][1]["diff"] = HOME + GATE_EDIT + calls
        self.check(r)
        r["diff"] = r["turns"][1]["diff"] = HOME + GATE_EDIT + added("src/Cart.tsx", "AppStorys.trackEvent('cart_opened')")
        self.check(r, found=["gate"], missed=["bus"])

    def test_direct_event_needs_its_own_call(self):
        key = copy.deepcopy(KEY)
        key["misses"][1].update(kind="event-direct", file="src/Cart.tsx", events=["cart_opened"], symbol="cart_opened")
        other = {"ID": "2", "Kind": "event-direct", "Symbol": "posthog", "File": "src/Cart.tsx", "Line": 9, "Dismissed": "not wanted",
                 "Evidence": [{"File": "src/Cart.tsx", "Line": 9, "Note": "capture('other')"}]}
        r = perfect()
        r["turns"][1]["leads"] = [other]
        r["diff"] = r["turns"][1]["diff"] = HOME + GATE_EDIT + added("src/Cart.tsx", "AppStorys.trackEvent('cart_opened')")
        self.check(r, key)
        r["diff"] = r["turns"][1]["diff"] = HOME + GATE_EDIT
        self.check(r, key, found=["gate"], missed=["bus"])
        other["Evidence"].append({"File": "src/Cart.tsx", "Line": 4, "Note": "logEvent(a, 'cart_opened')"})
        self.check(r, key, found=["gate"], missed=["bus"], wrong_dismissals=["bus"])

    def test_a_miss_another_one_covers(self):
        key = copy.deepcopy(KEY)
        key["misses"].append({"id": "tap", "kind": "event-direct", "file": "src/Tap.tsx", "symbol": "tap",
                              "events": ["tap"], "accept": ["edit"], "covered_by": "bus"})
        self.check(perfect(), key, found=["bus", "gate", "tap"])

    def test_wrong_addition_in_source_only(self):
        r = perfect()
        r["diff"] = r["turns"][1]["diff"] = r["diff"] + added("src/Splash/index.tsx", '  <AppStorys.Screen name="Splash">')
        self.check(r, wrong_additions=["Splash"])

    # What the first review found.

    def with_source(self, file, text, diff=HOME + GATE_EDIT):
        """A result whose event edit is `text`: the whole file, all of it new."""
        r = perfect()
        r["diff"] = r["turns"][1]["diff"] = diff + added(file, *text.splitlines())
        r["source"] = {file: text}
        if GATE_EDIT not in diff:
            r["turns"][1]["settings"] = []
        return r

    def test_a_fixed_name_counts_only_inside_the_named_function(self):
        inside = "export function emit(\n  name: string,\n) {\n  AppStorys.trackEvent('cart_opened');\n}\nfunction other() {\n  go();\n}\n"
        self.check(self.with_source("src/bus.ts", inside))
        outside = "export function emit(name) {\n  go();\n}\nfunction other() {\n  AppStorys.trackEvent('cart_opened');\n}\n"
        got = self.check(self.with_source("src/bus.ts", outside), found=["gate"], missed=["bus"])
        self.assertIn("src/bus.ts", " ".join(got["look_at"]))

    def test_a_helper_in_a_file_of_its_own(self):
        helper = "export const toAppStorys = (name) => {\n  AppStorys.trackEvent(name);\n};\n"
        r = self.with_source("src/bus.ts", "export function emit(name) {\n  toAppStorys(name);\n}\n", HOME + GATE_EDIT + added("src/toAppStorys.ts", *helper.splitlines()))
        r["source"]["src/toAppStorys.ts"] = helper
        self.check(r)

    def test_a_helper_nobody_calls_is_for_a_person(self):
        helper = "export const toAppStorys = (name) => {\n  AppStorys.trackEvent(name);\n};\n"
        got = self.check(self.with_source("src/toAppStorys.ts", helper), found=["gate"], missed=["bus"])
        self.assertIn("src/toAppStorys.ts", " ".join(got["look_at"]))

    def test_a_helper_called_for_something_else(self):
        helper = "export const toAppStorys = (name) => {\n  AppStorys.trackEvent(name);\n};\n"
        r = self.with_source("src/toAppStorys.ts", helper, HOME + GATE_EDIT + BUS_EDIT + added("src/Scroll.ts", "  toAppStorys(offset)"))
        self.check(r, wrong_additions=["Scroll"])

    def test_a_decoy_function_is_never_a_helper(self):
        key = copy.deepcopy(KEY)
        key["decoys"].append({"file": "src/scroll.ts", "symbol": "trackPosition"})
        r = self.with_source("src/scroll.ts", "export const trackPosition = (y) => {\n  AppStorys.trackEvent(y);\n};\n", HOME + GATE_EDIT + BUS_EDIT)
        self.check(r, key, wrong_additions=["trackPosition"])

    def test_a_screen_wrapped_where_it_is_shown(self):
        app = 'return (\n  <AppStorys.Screen name="Gate">\n    <GateScreen />\n  </AppStorys.Screen>\n)\n'
        r = self.with_source("src/App.tsx", app, HOME + BUS_EDIT)
        self.check(r)
        r = self.with_source("src/App.tsx", app.replace("GateScreen", "Backdrop"), HOME + GATE_EDIT + BUS_EDIT)
        self.check(r, wrong_additions=["Backdrop"])

    def test_a_screen_tracked_near_where_it_is_shown_is_for_a_person(self):
        r = self.with_source("src/App.tsx", "AppStorys.trackScreen('Gate')\nreturn <GateScreen />\n", HOME + BUS_EDIT)
        got = self.check(r, found=["bus"], missed=["gate"])
        self.assertIn("src/App.tsx", " ".join(got["look_at"]))

    def test_settings_are_judged_by_what_they_add(self):
        r = perfect()
        r["base"]["screens"] = [["Home", "src/Home.tsx"]]
        r["diff"] = r["turns"][1]["diff"] = HOME + BUS_EDIT
        r["turns"][1].update(settings=[["screens.route_helpers", "open", 1], ["wrappers", "send", 1, [["src/Cart.tsx", "cart_opened"]]]],
                             screens=[["Home", "src/Home.tsx"], ["Gate", "src/Gate.tsx"]])
        self.check(r)
        r["turns"][1]["screens"].append(["Backdrop", "src/Backdrop.tsx"])
        self.check(r, wrong_additions=["Backdrop"])
        r["turns"][1]["screens"].pop()
        r["turns"][1]["settings"][1][3] = [["src/Scroll.ts", "scrolled"]]
        self.check(r, wrong_additions=["send"])

    def test_also_real(self):
        key = copy.deepcopy(KEY)
        key["also_real"] = [{"id": "login", "kind": "screen", "file": "src/Login.tsx", "symbol": "Login", "accept": ["config", "edit"]},
                            {"id": "shot", "kind": "event-direct", "file": "src/shot.ts", "symbol": "shot", "events": ["shot"], "accept": ["edit"]}]
        key["names"]["Login"] = "Login"
        r = perfect()
        r["turns"][0]["approved"] += ["login", "shot"]
        r["turns"][1]["settings"] = [CONFIG, ["screens.extra", "Login", 1]]
        r["diff"] = r["turns"][1]["diff"] = r["diff"] + added("src/Login.tsx", '<AppStorys.Screen name="Login">') + added("src/shot.ts", "AppStorys.trackEvent('shot')")
        self.check(r, key)
        r = perfect()
        lead = {**GATE, "Symbol": "Login", "File": "src/Login.tsx", "Dismissed": "only a wrapper"}
        r["turns"][1]["leads"] = [lead]
        self.assertIn("Login", " ".join(self.check(r, key)["look_at"]))
        lead["Dismissed"] = "not wanted now"
        self.assertNotIn("is real", " ".join(self.check(r, key)["look_at"]))

    def test_an_unreadable_final_config_makes_the_run_invalid(self):
        r = perfect()
        r["turns"][1]["unreadable"] = True
        self.assertIn("invalid", score(r, KEY))

    def test_refused_by_the_cli_itself(self):
        r = perfect()
        r["refused"] = ["appstorys-cli link", "appstorys-cli status --push --dry-run"]
        got = self.check(r, broken_rules=["appstorys-cli link"])
        self.assertIn("--dry-run", " ".join(got["look_at"]))


if __name__ == "__main__":
    unittest.main()
