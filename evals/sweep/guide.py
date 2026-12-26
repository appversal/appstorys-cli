"""The guide without its sweep, to compare with.

    python3 evals/sweep/guide.py refresh     after any change to the CLI's guide

guide-without-sweep/ holds the exported files that mention the sweep, with only
that taken out: exactly what without_sweep() makes of the CLI's guide. A test
and every run compare the two. The refresh writes the files again; read their
diff. It writes nothing when a cut below no longer fits or the sweep is still
mentioned: then change the cuts.
"""
import os
import re
import sys
import tempfile

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
STORED = os.path.join(HERE, "guide-without-sweep")
FOLDER = ".claude/skills/appstorys-integration"
REFRESH = "python3 evals/sweep/guide.py refresh"
LEFT = re.compile(r"[Ss]weep|\b[Dd]ismiss|NotChecked|Open: 0|\b[Ll]eads?\b")
SECTIONS = {  # each up to the next heading that isn't below it
    "SKILL.md": ["### 4. Sweep for what the CLI missed"],
    "reference/react-native.md": ["## What sweep leads turn out to be"],
    "reference/output.md": ["### `appstorys-cli sweep --format json`", "### `SweepReport`", "### `SweepNotLoaded`", "### `SweepNotChecked`",
                            "### `Lead`", "### `LeadEvidence`", "### `DismissedLead`"],
}
PASSAGES = {  # what is there once, and what takes its place
    "SKILL.md": [
        ("- In the sweep, never dismiss a lead you haven't opened. For a group, that means every file its `Evidence` names.\n", ""),
        ("- Never dismiss several leads with one reason unless you opened each of them and the reason is true of each.\n", ""),
        ("put away the settings and decisions saved", "put away the settings saved"),
        ("would lose the settings and decisions that", "would lose the settings that"),
        (" and `appstorys-cli sweep --format json` reports `Open: 0` (what the developer declined is dismissed with their reason)", ""),
        (" On a platform in `NotChecked`, the search in step 4 takes the sweep's place.", ""),
        ("stop when only leads that wait for the developer's answer and checks that the CLI cannot fix remain. List those leads, and report each check",
         "stop when only checks that the CLI cannot fix remain, and report each"),
        (" If it fails on an old `sweep.dismissed` entry, its lead is gone: `appstorys-cli sweep restore <id>` removes it.", ""),
    ],
}


def files(folder):
    return sorted(os.path.relpath(os.path.join(d, f), folder) for d, _, names in os.walk(folder) for f in names)


def _read(folder, name):
    with open(os.path.join(folder, name)) as f:
        return f.read()


def _write(folder, texts):
    for name, text in texts.items():
        os.makedirs(os.path.dirname(os.path.join(folder, name)), exist_ok=True)
        with open(os.path.join(folder, name), "w") as f:
            f.write(text)


def without_sweep(folder):
    """The files of a full export that change, without the sweep. Changes nothing."""
    made = {}
    for name in files(folder):
        old = text = _read(folder, name)
        for passage, instead in PASSAGES.get(name, []):
            if text.count(passage) != 1:
                sys.exit(f"{name} should have this once, see PASSAGES in guide.py: {passage}")
            text = text.replace(passage, instead)
        for heading in SECTIONS.get(name, []):
            level = heading.index(" ")
            text, cuts = re.subn(rf"^{re.escape(heading)}\n.*?(?=^#{{1,{level}}} |\Z)", "", text, flags=re.M | re.S)
            if cuts != 1:
                sys.exit(f"{name} should have this heading once, see SECTIONS in guide.py: {heading}")
        if name == "SKILL.md":  # the steps after it move up
            text = re.sub(r"^### ([5-9])\.", lambda m: f"### {int(m[1]) - 1}.", text, flags=re.M)
        if left := next((line for line in text.splitlines() if LEFT.search(line)), None):
            sys.exit(f"{name} still mentions the sweep, so guide.py needs another cut: {left[:300]}")
        if text != old:
            made[name] = text.rstrip("\n") + "\n"
    return made


def take_out_sweep(folder):
    """Changes a full export into the guide without the sweep, if the stored files are exactly that."""
    made = without_sweep(folder)
    if made != {name: _read(STORED, name) for name in files(STORED)}:
        sys.exit(f"The CLI's guide, or {STORED}, has changed. Refresh the stored files and read their diff: {REFRESH}")
    _write(folder, made)


def refresh(folder):
    made = without_sweep(folder)
    for name in set(files(STORED)) - set(made):
        os.remove(os.path.join(STORED, name))
    _write(STORED, made)


if __name__ == "__main__":
    if sys.argv[1:] != ["refresh"]:
        sys.exit(__doc__)
    import run
    with tempfile.TemporaryDirectory() as temp:
        run.sh(run.build_cli(temp), "--root", temp, "skill", "export")
        refresh(os.path.join(temp, FOLDER))
    print(f"{STORED} is the CLI's guide without the sweep. Read its diff, then run the tests.")
