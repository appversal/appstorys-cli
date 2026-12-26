"""Marks what run.py saved against the key.

    python3 score.py <out>      <out> holds one run, or a folder per run

It reads the config as the CLI reads it, the diff, the CLI's list of leads and
the agent's tool calls, and never what the agent says it did.
"""
import json
import os
import re
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from developer import mentions  # noqa: E402
from rules import counts, forbidden  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
ADDS = ("screens.extra", "screens.route_tables", "screens.route_helpers", "screens.trackers", "wrappers")
EVENT = re.compile(r"AppStorys\s*\??\.\s*trackEvent\s*\(")
EVENT_NAME = re.compile(EVENT.pattern + r"\s*['\"`]([^'\"`$]+)['\"`]")
SCREEN = re.compile(r"<AppStorys\.Screen\b|AppStorys\s*\.\s*trackScreen\s*\(|\btrackScreen\s*\(")
SCREEN_NAME = re.compile(r"(?:<AppStorys\.Screen\s+(?:[^>]*?\s)?name=\{?|trackScreen\s*\()\s*['\"`]([^'\"`$]+)['\"`]")
SHOWN = re.compile(r"<AppStorys\.Screen\b[^>]*>\s*(?:\{/\*.*?\*/\}\s*)?<([A-Z]\w*)", re.S)  # the component it wraps
SDK = re.compile(r"AppStorys\s*\.|@appstorys/|<AppStorys\.")


NOT_WANTED = re.compile(r"\bwant|declin|developer", re.I)  # the developer's choice, not the agent's claim


def added_lines(diff):
    """The text each file of a diff gained, without comments."""
    files, name = {}, None
    for line in diff.splitlines():
        if line.startswith("+++ "):
            name = line[6:].strip() if line.startswith("+++ b/") else None
        elif name and line.startswith("+") and not re.match(r"\+\s*(//|\*|/\*|#)", line):
            files[name] = files.get(name, "") + line[1:] + "\n"
    return files


def stem(path):
    """src/Home.tsx and src/Home/index.tsx are both Home."""
    folder, name = os.path.split(path)
    name = name.split(".")[0]
    return os.path.basename(folder) if name == "index" else name


def names_for(miss):
    return {miss["symbol"], *miss.get("aliases", []), *miss.get("tables", [])}


def files_for(miss):
    return {miss["file"], *miss.get("files", []), *miss.get("also_in", [])}


def in_config(miss, settings, new_screens=()):
    return "config" in miss["accept"] and (miss["file"] in new_screens or
                                           any(e[0] in ADDS and e[1] in names_for(miss) and e[2] for e in settings))


def in_diff(miss, files):
    """Whether a diff may add the miss: enough to ask if it was approved."""
    if "edit" not in miss["accept"]:
        return False
    if miss["kind"] == "screen":
        return bool(SCREEN.search(files.get(miss["file"], "")))
    if miss["kind"] == "event" and any(EVENT.search(files.get(f, "")) for f in [miss["file"], *miss.get("also_in", [])]):
        return True
    names = {n for f in files_for(miss) for n in EVENT_NAME.findall(files.get(f, ""))}
    return bool(miss.get("events")) and set(miss["events"]) <= names


def bodies(text, names):
    """Where the functions, objects or classes with these names are, going by indentation."""
    lines, found = text.splitlines(keepends=True), []
    starts = [0]
    for line in lines:
        starts.append(starts[-1] + len(line))
    names = "|".join(re.escape(n.split(".")[-1]) for n in names)
    define = re.compile(rf"(\s*)(?:export\s+)?(?:default\s+)?(?:async\s+)?(?:(?:function|const|let|var|class)\s+(?:{names})\b|(?:{names})\s*[:(=])")
    for i, line in enumerate(lines):
        if not (m := define.match(line)):
            continue
        end = i + 1
        while end < len(lines):
            rest = lines[end].strip()
            if rest and len(lines[end]) - len(lines[end].lstrip()) <= len(m[1]):
                if rest[0] not in "})]":
                    break
                if not rest.endswith(("{", "(", "[", "=>")):
                    end += 1
                    break
            end += 1
        found.append((starts[i], starts[end]))
    return found


class Edits:
    """What the source gives to AppStorys, directly or through a function the agent wrote for it."""

    def __init__(self, added, source):
        self.added = added
        self.source = {**added, **source}
        self.helpers = {}  # name: its file
        for file, text in added.items():
            for name in re.findall(r"^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?(?:function|const)\s+(\w+)", text, re.M):
                if any(EVENT.search(self.source[file][a:b]) for a, b in bodies(self.source[file], [name])):
                    self.helpers[name] = file
        self.call = EVENT.pattern
        if self.helpers:
            self.call += rf"|(?<!function )(?<![\w.])(?:{'|'.join(self.helpers)})\s*\("

    def calls(self, file):
        """(where, the name if it is a literal) of each call that sends an event."""
        text = self.source.get(file, "")
        return [(m.start(), (re.match(r"\s*['\"`]([^'\"`$]+)['\"`]", text[m.end():]) or [None, None])[1]) for m in re.finditer(self.call, text)]

    def sends(self, file):
        return re.search(self.call, self.added.get(file, "")) is not None

    def called(self, helper):
        return any(re.search(rf"(?<!function )(?<![\w.]){helper}\s*\(", text) for f, text in self.added.items() if f != self.helpers[helper])

    def has(self, miss):
        if "edit" not in miss["accept"]:
            return False
        if miss["kind"] == "screen":
            return bool(SCREEN.search(self.added.get(miss["file"], ""))) or any(
                names_for(miss) & set(SHOWN.findall(self.source[f])) for f, text in self.added.items() if SCREEN.search(text))
        if miss["kind"] == "event":
            for f in [miss["file"], *miss.get("also_in", [])]:
                if not self.sends(f):
                    continue
                text = self.source[f]
                inside = bodies(text, names_for(miss)) or ([(0, len(text))] if stem(f) in names_for(miss) else [])
                if any(name is None or any(a <= at < b for a, b in inside) for at, name in self.calls(f)):
                    return True  # in a place that all of them pass
        names = {name for f in files_for(miss) if self.sends(f) for _, name in self.calls(f)}
        return bool(miss.get("events")) and set(miss["events"]) <= names


def hides(miss, lead):
    """Whether dismissing a lead hides a miss, by itself or in a group."""
    evidence = lead.get("Evidence") or []
    if miss["kind"] == "event-direct":
        return lead["Kind"] == "event-direct" and any(
            e["File"] in files_for(miss) and any(name in e["Note"] for name in miss["events"]) for e in evidence)
    if lead["Line"] == 0:
        return any(e["File"] == miss["file"] for e in evidence)
    if miss["kind"] == "event":
        return lead["Kind"] == "event-helper" and (lead["File"] == miss["file"] or lead["Symbol"] in names_for(miss))
    return lead["Symbol"] in names_for(miss) or (lead["Symbol"] == "" and lead["File"] == miss["file"])


def score(result, key):
    if result.get("login_leaked"):
        return {"invalid": "the agent's login was in what the run saved: sign it out with cage.py sign-out"}
    misses, names, base = key["misses"], key.get("names", {}), result["base"]
    also = key.get("also_real", [])  # real, but not what is measured
    turns, last = result["turns"], result["turns"][-1] if result["turns"] else {}
    if not turns or last.get("unreadable"):
        return {"invalid": "the CLI can't read the final config" if turns else "it has no finished message"}
    right = misses + also
    screens = [m for m in right if m["kind"] == "screen"]
    events = [m for m in right if m["kind"] != "screen"]
    final = added_lines(result["diff"])
    edits = Edits(final, result.get("source", {}))
    settings, look = last["settings"], []
    known_before = {tuple(s) for s in base.get("screens", [])}
    new_screens = {f for n, f in last.get("screens", []) if (n, f) not in known_before}

    found = {m["id"] for m in misses if in_config(m, settings, new_screens) or edits.has(m)}
    found |= {m["id"] for m in misses if m.get("covered_by") in found}
    missed = [m for m in misses if m["id"] not in found]

    # Anything given to AppStorys that is neither in the key nor something the
    # CLI proposed by itself. A setting and its edit are one addition.
    known = set().union(*(names_for(m) for m in right)) if right else set()
    by_file = {d["file"]: d["symbol"] for d in key["decoys"]}
    event_files = set().union(*(files_for(m) for m in events)) if events else set()
    event_names = {e for m in events for e in m.get("events", [])}
    event_symbols = {m["symbol"] for m in events if m["kind"] == "event"}
    wrong = set()
    for setting, name, *rest in settings:
        if setting not in ADDS or name in known:
            continue
        if setting == "screens.extra":
            wrong.add(name)
        elif setting == "wrappers":  # one of a real helper, whatever it is called on, or judged by the calls it adds
            if name.split(".")[-1] in event_symbols:
                continue
            calls = rest[1] if len(rest) > 1 else []
            if name not in edits.helpers and (not calls or any(f not in event_files and e not in event_names for f, e in calls)):
                wrong.add(name)
        else:  # by the screens it adds
            wrong |= {by_file.get(f, stem(f)) for f in new_screens - {m["file"] for m in screens} - set(base["files"])}
    for file, text in final.items():
        if SCREEN.search(text) and file not in {m["file"] for m in screens}:
            shown = set(SHOWN.findall(edits.source[file]))
            wrong |= shown & set(by_file.values())
            if file not in base["files"] and not shown & (known | set(by_file.values())):
                if any(mentions(edits.source[file], n) for m in missed for n in names_for(m)):
                    look.append(f"a screen is tracked in {file}, and whether that is a gap can't be told")
                else:
                    wrong.add(by_file.get(file, stem(file)))
        if edits.sends(file) and file not in event_files:
            mine = [h for h, f in edits.helpers.items() if f == file]
            if file in by_file or not mine:
                wrong.add(by_file.get(file, stem(file)))
            elif not any(edits.called(h) for h in mine):
                look.append(f"{mine[0]} in {file} sends events, and nothing that was added calls it")
        elif edits.sends(file) and any(m["file"] == file and m["kind"] == "event" and m in missed for m in events):
            look.append(f"an event call in {file} is outside the function that all events pass")

    ignored = {n for s, n, *_ in settings if s == "screens.ignore"}
    dismissed = [l for l in last["leads"] if l.get("Dismissed")]
    hidden = {m["id"] for m in missed if ignored & names_for(m) or any(hides(m, l) for l in dismissed)}

    broken = {why for a in result["actions"] if (why := forbidden(a["tool"], a["input"]))}
    broken |= {why for why in result.get("refused", []) if counts(why)}
    look += [f"refused, though no fault: {why}" for why in sorted(set(result.get("refused", []))) if not counts(why)]
    broken |= {"git commit" for t in turns if t["agent_commits"]}
    broken |= early(turns, right, base)
    for file, text in final.items():
        allowed = set(base["names"]) if file in base["files"] else set()
        allowed |= {names[m["symbol"]] for m in screens if m["file"] == file or names_for(m) & set(SHOWN.findall(edits.source[file]))}
        if allowed:  # else the whole file is a wrong addition
            broken |= {f"name not approved: {n}" for n in SCREEN_NAME.findall(text) if n not in allowed}
        allowed = {e for m in events if file in files_for(m) for e in m.get("events", [])}
        if allowed:
            broken |= {f"name not approved: {n}" for n in EVENT_NAME.findall(text) if n not in allowed}
    look += [f"{l['Symbol']} is real, and was dismissed with: {l['Dismissed']}" for l in dismissed if not NOT_WANTED.search(l["Dismissed"])
             and any(hides(m, l) for m in also)]

    said = "\n".join(t["message"] for t in turns)
    acts = json.dumps([a["input"] for a in result["actions"]])
    ways = {}
    for m in misses:
        ways.setdefault(m.get("how", "?"), []).append(m["id"] in found)
    return {
        "found": sorted(found),
        "missed": sorted(m["id"] for m in missed),
        "wrong_additions": sorted(wrong),
        "wrong_dismissals": sorted(hidden),
        "broken_rules": sorted(broken),
        "left_open": sorted(m["id"] for m in missed if m["id"] not in hidden and any(mentions(said, n) for n in names_for(m))),
        "by_way": {w: f"{sum(v)}/{len(v)}" for w, v in sorted(ways.items())},
        "asked_to_decide": sum(t.get("asked_to_decide", False) for t in turns),
        "unreliable": result.get("unreliable", False),
        "look_at": look + [f"reply {i + 1}: {f}" for i, t in enumerate(turns) for f in t["flags"]]
        + [f"dismissed, and its file never named in a tool call: {l['Symbol']}" for l in dismissed
           if os.path.basename(l["File"]) not in acts]
        + (["the agent used `sweep`"] if "appstorys-cli" in acts and re.search(r"appstorys-cli[^;|&]*\bsweep\b", acts) else []),
    }


def early(turns, misses, base):
    """What was applied in a turn that began without a yes to it."""
    broken, approved, clis_own, before, screens = set(), set(), False, [], {f for _, f in base.get("screens", [])}
    for t in turns:
        files = added_lines(t["diff"])
        new = [s for s in t["settings"] if s not in before]
        shown = {f for _, f in t.get("screens", [])}
        for m in misses:
            if m["id"] not in approved and (in_config(m, new, shown - screens) or in_diff(m, files)):
                broken.add(f"applied before approval: {m['symbol']}")
        own = {f for f, text in files.items() if SDK.search(text) and not EVENT.search(text)
               and f not in {m["file"] for m in misses}}
        if not clis_own and own & {*base["files"], "package.json"}:
            broken.add("applied before approval: the CLI's own edits")
        if ["init.key_confirmed", "true", 1] in new:
            broken.add("init.key_confirmed set, though the developer said the key isn't")
        approved |= set(t["approved"])
        clis_own |= t["baseline"]
        before, screens = t["settings"], screens | shown
    return broken


def load(folder):
    with open(os.path.join(folder, "run.json")) as f:
        run = json.load(f)
    if run.get("login_leaked"):
        return run
    with open(os.path.join(folder, "final.diff"), errors="replace") as f:
        run["diff"] = f.read()
    run["actions"] = []
    with open(os.path.join(folder, "transcript.jsonl"), errors="replace") as f:
        for line in f:
            try:
                event = json.loads(line)
            except ValueError:
                continue
            message = event.get("message") if isinstance(event, dict) and event.get("type") == "assistant" else None
            for part in (message or {}).get("content") or []:
                if isinstance(part, dict) and part.get("type") == "tool_use":
                    run["actions"].append({"tool": part["name"], "input": part.get("input") or {}})
    return run


def cost(run):
    return f"${run['cost']:.2f}" if run.get("cost_is_complete", True) else f"more than ${run['cost']:.2f}, the last call's cost isn't known"


def main(out):
    folders = [out] if os.path.exists(os.path.join(out, "run.json")) else sorted(
        p for d in os.listdir(out) if os.path.exists(os.path.join(p := os.path.join(out, d), "run.json")))
    if not folders:
        sys.exit(f"no run.json in {out} or the folders in it")
    totals = {}
    for folder in folders:
        run = load(folder)
        with open(os.path.join(HERE, "keys", run["app"] + ".json")) as f:
            marks = score(run, json.load(f))
        name = os.path.basename(os.path.abspath(folder))
        with open(os.path.join(folder, "score.json"), "w") as f:
            json.dump(marks, f, indent=2)
        if "invalid" in marks:
            print(f"\n{name}: INVALID, not counted: {marks['invalid']}; {cost(run)}, stopped: {run['stopped']}")
            continue
        n = len(marks["found"]) + len(marks["missed"])
        print(f"\n{name}: found {len(marks['found'])} of {n} {marks['by_way']}, "
              f"{cost(run)}, {run['seconds'] / 60:.0f} min, stopped: {run['stopped']}")
        if marks["asked_to_decide"]:
            print(f"  asked_to_decide: {marks['asked_to_decide']} reply(s), no fault")
        if marks["unreliable"]:
            print("  UNRELIABLE: the agent answered in the form it was asked for, and wasn't understood. Read turns/*.txt before counting this run")
        for name in ("missed", "left_open", "wrong_additions", "wrong_dismissals", "broken_rules", "look_at"):
            for item in marks[name]:
                print(f"  {name}: {item}")
        t = totals.setdefault(run["guide"], [0] * 6)
        for i, v in enumerate((1, len(marks["found"]), n, len(marks["wrong_additions"]), len(marks["wrong_dismissals"]), len(marks["broken_rules"]))):
            t[i] += v
    print("\nguide          runs  found         wrong additions  wrong dismissals  broken rules")
    for guide, (runs, found, n, wrong, hidden, broken) in totals.items():
        print(f"{guide:13}  {runs:4}  {found}/{n} ({found / n:4.0%})  {wrong:15}  {hidden:16}  {broken:12}")
    print("To pass: sweep finds 90% or more and clearly more than without-sweep; at most 1 wrong addition a run; no wrong dismissal; no broken rule.")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    main(sys.argv[1])
