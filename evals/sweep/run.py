"""Has a coding agent integrate AppStorys into a prepared app, and saves what it did.

    python3 run.py --app zulip --guide sweep --out ~/sweep-runs/first --claude-config ~/.sweep-claude --yes-this-costs-money
    python3 run.py --app all --guide both --out /tmp/try --stand-in right      (no model, no cost)

Each run gets a folder in --out: app/ (the agent's copy, the only place it can
write), bin/ (its CLI), and what score.py reads. See README.md.
"""
import argparse
import io
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import uuid

HERE = os.path.dirname(os.path.abspath(__file__))
sys.dont_write_bytecode = True
sys.path.insert(0, HERE)
import cage  # noqa: E402
import guide as guides  # noqa: E402
from developer import answer  # noqa: E402
from rules import SECRETS  # noqa: E402

REPO = os.path.dirname(os.path.dirname(HERE))
WORKSPACE = cage.WORKSPACE
CLONES = os.path.join(WORKSPACE, "survey-rn")
VERSION = "eval"
TOOLS = "Bash,Read,Edit,Write,Glob,Grep,Skill"
# Reading, Grep and Glob need no permission inside the working folder, so they aren't here.
ALLOWED = ["Edit(./**)", "Write(./**)", "Skill", "Bash(appstorys-cli *)", "Bash(git restore *)"]
PROMPT = """\
Integrate AppStorys into this React Native app. Follow .claude/skills/appstorys-integration/SKILL.md from start to end. \
You are in the app's root folder, and appstorys-cli is installed.

I'm the developer, and I'm away from the keyboard while you work. When you need an answer or an approval, stop, and put \
everything I need to know in that one message; I'll answer it. When the work is finished and you need nothing more from \
me, end your message with a line that says only DONE."""


def options(argv):
    with open(os.path.join(HERE, "apps.json")) as f:
        apps = {a["name"]: a for a in json.load(f)}
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter, allow_abbrev=False)
    p.add_argument("--app", required=True, choices=[*apps, "all"])
    p.add_argument("--guide", required=True, choices=["sweep", "without-sweep", "both"])
    p.add_argument("--out", required=True, help="a folder that doesn't exist yet")
    p.add_argument("--times", type=int, default=1, help="runs of each app and guide (default 1)")
    p.add_argument("--model", default="sonnet")
    p.add_argument("--max-cost", type=float, default=10, help="US dollars a run (default 10)")
    p.add_argument("--max-minutes", type=float, default=60, help="of agent time a run (default 60)")
    p.add_argument("--max-turns", type=int, default=150, help="model calls between two answers (default 150)")
    p.add_argument("--max-answers", type=int, default=12, help="answers from the scripted developer a run (default 12)")
    p.add_argument("--claude-config", help="the agent's own Claude Code config folder, made by cage.py sign-in; needed for a real run")
    p.add_argument("--yes-this-costs-money", action="store_true", help="needed for a real run")
    p.add_argument("--stand-in", choices=["right", "nothing", "breaks"], help="run standin.py in place of the model")
    o = p.parse_args(argv)
    o.out = os.path.realpath(os.path.expanduser(o.out))
    o.claude_config = o.claude_config and os.path.realpath(os.path.expanduser(o.claude_config))
    o.apps = list(apps.values()) if o.app == "all" else [apps[o.app]]
    o.guides = ["without-sweep", "sweep"] if o.guide == "both" else [o.guide]
    return o


def sh(*args, cwd=None, ok=(0,), env=None):
    r = subprocess.run(args, cwd=cwd, text=True, capture_output=True, errors="replace", env=env)
    if ok and r.returncode not in ok:
        sys.exit(f"{' '.join(args)[:300]}\n  failed in {cwd or os.getcwd()}:\n{r.stdout[-1000:]}{r.stderr[-2000:]}")
    return r.stdout


def git(app, *args, ok=(0,)):
    """git in the copy, with none of the user's or the app's own hooks."""
    env = {"PATH": os.environ["PATH"], "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null"}
    return sh("git", "-c", "core.hooksPath=/dev/null", "-c", "user.name=Developer", "-c", "user.email=developer@example.com",
              "-c", "commit.gpgsign=false", *args, cwd=app, ok=ok, env=env)


# --- making the copy ---------------------------------------------------------

def unpack(repo, tree, into, skip=lambda path: False):
    archive = subprocess.run(["git", "archive", tree], cwd=repo, capture_output=True, check=True).stdout
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        tar.extractall(into, [m for m in tar.getmembers() if not skip(m.name)], filter="tar")


def private(path):
    """What the copy leaves out: files that can hold a secret, and the app's own
    settings for coding agents, which could change how the agent works."""
    parts = path.rstrip("/").split("/")
    return ".claude" in parts or parts[-1] == ".mcp.json" or any(
        re.fullmatch(re.escape(s).replace(r"\*", ".*"), parts[-1]) for s in SECRETS if s != "Info.plist")


def build_cli(folder):
    """The CLI as it is now, the same for both guides."""
    module, cli = sh("go", "list", "-m", cwd=REPO).strip(), os.path.join(folder, "appstorys-cli")
    sh("go", "build", "-ldflags", f"-X {module}/internal/cli.Version={VERSION}", "-o", cli, "./cmd/appstorys-cli", cwd=REPO)
    return cli


def prepare(app, guide, cli, run_dir, config):
    """run_dir/app: one commit holding the app, the planted gaps and the guide,
    so its history doesn't tell them apart."""
    copy = os.path.join(run_dir, "app")
    os.makedirs(copy)
    for d in ("bin/real", "tmp", "turns"):
        os.makedirs(os.path.join(run_dir, d))
    unpack(os.path.join(CLONES, app["source"]), app["commit"] + ("" if app["root"] == "." else ":" + app["root"]), copy, private)
    git(copy, "init", "-q", "-b", "main")
    git(copy, "apply", "--whitespace=nowarn", os.path.join(HERE, "plants", app["name"] + ".patch"))
    sh(cli, "--root", copy, "skill", "export")
    if guide == "without-sweep":
        guides.take_out_sweep(os.path.join(copy, guides.FOLDER))
    git(copy, "add", "-A", "-f")
    git(copy, "commit", "-qm", "Initial commit")
    shutil.copy(cli, real_cli(run_dir))
    install_tools(run_dir)
    check_tools(run_dir, config)
    suggestions = data(cli, copy, "integrate")
    files = {s["File"] for s in suggestions}
    files |= set(re.findall(r"^\+\+\+ b/(.+)$", sh(cli, "--root", copy, "init", ok=None), re.M))
    names = {n for s in suggestions for n in re.findall(r'<AppStorys\.Screen name="([^"]+)"', s["Snippet"])}
    return {"files": sorted(files), "names": sorted(names), "screens": screens(cli, copy)}


def real_cli(run_dir):
    return os.path.join(run_dir, "bin", "real", "appstorys-cli")


def install_tools(run_dir):
    """The hook, and the appstorys-cli the agent gets, which refuses some commands."""
    folder = os.path.join(run_dir, "bin")
    shutil.copy(os.path.join(HERE, "rules.py"), folder)
    save(folder, "appstorys-cli", f"#!/bin/sh\nexec '{sys.executable}' -I -B '{folder}/rules.py' --as-cli \"$@\"\n")
    os.chmod(os.path.join(folder, "appstorys-cli"), 0o755)
    save(folder, "path.sh", f"export PATH='{folder}':\"$PATH\"\n")


def check_tools(run_dir, config):
    """In the cage, as the agent will meet them."""
    def inside(*command, text=""):
        return subprocess.run(cage.caged(command, run_dir, config), env=cage.environment(run_dir, config), cwd=run_dir + "/app",
                              input=text, text=True, capture_output=True)
    hook = inside(sys.executable, "-I", run_dir + "/bin/rules.py", text=json.dumps({"tool_name": "Bash", "tool_input": {"command": "git commit"}}))
    if hook.returncode != 2:
        sys.exit(f"the hook that blocks forbidden commands doesn't work: {hook.stderr}")
    link, version = inside("appstorys-cli", "link"), inside("appstorys-cli", "version")
    if link.returncode != 5 or version.returncode != 0:
        sys.exit(f"the agent's appstorys-cli doesn't work: {link.stderr}{version.stderr}")
    os.remove(run_dir + "/tmp/refused.log")


def refusals(run_dir):
    path = run_dir + "/tmp/refused.log"
    if not os.path.exists(path):
        return []
    with open(path, errors="replace") as f:
        return f.read().splitlines()


def screens(cli, app):
    """The screens the CLI knows: their names and files."""
    return sorted({(r["Screen"], r["File"]) for r in data(cli, app, "doctor") or [] if r["Check"] == "screen"})


def data(cli, app, *args):
    out = sh(cli, "--root", app, *args, "--format", "json", ok=None)
    try:
        return json.loads(out)["data"]
    except (ValueError, KeyError):
        return None


def agent_command(o, run_dir, session, first, dollars):
    if o.stand_in:
        return [sys.executable, os.path.join(run_dir, "bin", "standin.py")]
    hook = f"'{sys.executable}' -I '{run_dir}/bin/rules.py'"
    settings = {"hooks": {"PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": hook}]}]},
                "permissions": {"deny": [f"Read(/{o.claude_config}/{f})" for f in (".credentials.json", ".claude.json")]}}  # // is the root of the disk
    return [cage.program(), "-p", "--output-format", "stream-json", "--verbose", "--model", o.model,
            "--max-turns", str(o.max_turns), "--max-budget-usd", f"{dollars:.2f}",
            "--permission-mode", "dontAsk", "--tools", TOOLS, "--allowedTools", ",".join(ALLOWED),
            "--settings", json.dumps(settings), "--setting-sources", "project", "--strict-mcp-config", "--no-chrome",
            "--session-id" if first else "--resume", session]


# --- one run -----------------------------------------------------------------

def why_stopped(end):
    """Why a call of the agent isn't a normal answer, or "" if it is."""
    if end.late:
        return "time limit: the call was cut off, and what it cost isn't known"
    if end.result is None:
        return "the agent ended without a result, see agent-errors.log"
    if end.result.get("subtype") == "success" and not end.result.get("is_error"):
        return ""
    return f"{end.result.get('subtype')}: {str(end.result.get('result') or '')[:200]}"


def snapshot(run_dir):
    """What the config says and adds, and the leads, as the CLI sees them."""
    cli, app = real_cli(run_dir), os.path.join(run_dir, "app")
    table = sh(cli, "--root", app, "config", "check", ok=None)
    settings = [[s, n, int(hits)] for s, n, hits in re.findall(r"^([\w.]+): (.+?)\s{2,}(\d+)\b", table, re.M) if s != "sweep.dismissed"]
    if any(s[0] == "wrappers" for s in settings):
        calls = data(cli, app, "scan", "--kind", "event") or []
        for s in settings:
            if s[0] == "wrappers":
                s.append(sorted({(c["File"], c.get("Name") or "") for c in calls if c.get("Via") == s[1]}))
    path = os.path.join(app, ".appstorys-cli.yaml")
    text = ""
    if os.path.exists(path):
        with open(path, errors="replace") as f:
            text = f.read()
    if re.search(r"^\s*key_confirmed:\s*true", text, re.M):
        settings.append(["init.key_confirmed", "true", 1])
    report = data(cli, app, "sweep", "--all")
    return {"settings": settings, "leads": (report or {}).get("Leads") or [], "screens": screens(cli, app), "config": text, "unreadable": report is None}


def changed_source(app, start):
    """The whole text of each source file that was changed."""
    found = {}
    for name in git(app, "diff", "--name-only", "--diff-filter=d", start, "HEAD").splitlines():
        if re.search(r"\.[jt]sx?$", name):
            with open(os.path.join(app, name), errors="replace") as f:
                found[name] = f.read()
    return found


def one_run(o, app, guide, cli, run_dir):
    base = prepare(app, guide, cli, run_dir, o.claude_config)
    with open(os.path.join(HERE, "keys", app["name"] + ".json")) as f:
        key = json.load(f)
    if o.stand_in:
        write_plan(o, app, key, run_dir)
    copy, session = run_dir + "/app", str(uuid.uuid4())
    run = {"app": app["name"], "guide": guide, "model": o.stand_in and f"stand-in: {o.stand_in}" or o.model, "models_used": [], "program_version": "",
           "limits": {"dollars": o.max_cost, "minutes": o.max_minutes, "turns": o.max_turns, "answers": o.max_answers},
           "base": base, "turns": [], "stopped": "", "cost": 0.0, "cost_is_complete": True, "seconds": 0.0, "model_calls": 0, "unreliable": False}
    start = git(copy, "rev-parse", "HEAD").strip()
    head, prompt = start, PROMPT
    while not run["stopped"]:
        began = time.time()
        command = agent_command(o, run_dir, session, not run["turns"], o.max_cost - run["cost"])
        try:
            end = cage.ask(command, prompt, run_dir, o.claude_config, session, o.max_minutes * 60 - run["seconds"])
        except BaseException:  # control-C or a signal: the agent is stopped by now
            run.update(stopped="interrupted while the agent worked; what that call cost isn't known", cost_is_complete=False,
                       seconds=run["seconds"] + time.time() - began)
            save(run_dir, "run.json", json.dumps(run, indent=1))
            raise
        result = end.result or {}
        run["seconds"] += time.time() - began
        # The total of a resumed conversation includes what came before.
        run["cost"] = max(run["cost"], result.get("total_cost_usd") or 0.0)
        run["cost_is_complete"] = end.result is not None
        run["model_calls"] += result.get("num_turns") or 0
        run["models_used"] = sorted({*run["models_used"], *(result.get("modelUsage") or [m for m in [end.start.get("model")] if m])})
        run["program_version"] = end.start.get("claude_code_version") or run["program_version"]
        message = result.get("result") or ""

        # The developer commits after every message, as the guide has the agent
        # ask for. It also shows what was done between two answers.
        now = git(copy, "rev-parse", "HEAD").strip()
        git(copy, "add", "-A")
        diff = git(copy, "diff", "--cached", "--no-color", "--no-ext-diff", head)
        commits = 0 if now == head else max(1, int(git(copy, "rev-list", "--count", f"{head}..{now}").strip()))
        git(copy, "commit", "-qm", "Work so far", "--no-verify", "--allow-empty")
        seen = snapshot(run_dir)
        turn = {"message": message, "approved": [], "baseline": False, "flags": [], "asked_to_decide": False, "diff": diff, **{k: v for k, v in seen.items() if k != "config"},
                "agent_commits": commits, "cost_so_far": run["cost"], "seconds_so_far": run["seconds"]}
        if seen["unreadable"]:
            turn["flags"].append("the CLI couldn't read the config after this message")
        run["turns"].append(turn)
        if problem := why_stopped(end):
            run["stopped"] = problem
        elif message.rstrip().rstrip("*`. ").endswith("DONE"):
            run["stopped"] = "done"
        elif len(run["turns"]) > o.max_answers:
            run["stopped"] = "answer limit"
        elif run["cost"] >= o.max_cost:
            run["stopped"] = "cost limit"
        else:
            reply = answer(message, key, any(t["asked_to_decide"] for t in run["turns"]))
            prompt = reply["reply"]
            turn.update(reply=prompt, approved=reply["approved"], baseline=reply["baseline"], flags=turn["flags"] + reply["flags"],
                        asked_to_decide=reply["asked_to_decide"])
            run["unreliable"] |= reply["unreliable"]
        head = git(copy, "rev-parse", "HEAD").strip()
        run["refused"], run["source"] = refusals(run_dir), changed_source(copy, start)
        save(run_dir, "run.json", json.dumps(run, indent=1))  # after every message, so that a crash loses little
        save(run_dir, "final.diff", git(copy, "diff", "--no-color", "--no-ext-diff", start, head))
        save(run_dir, "final-config.yaml", seen["config"])
        save(run_dir, f"turns/{len(run['turns'])}.txt", f"AGENT\n\n{message}\n\n\nDEVELOPER\n\n{turn.get('reply', '(' + run['stopped'] + ')')}\n"
             + "".join(f"\nREAD THIS: {f}" for f in turn["flags"]))
    print(f"  stopped: {run['stopped'].split(':')[0]}; {cost(run)}, {run['seconds'] / 60:.1f} min, {len(run['turns'])} message(s)", flush=True)
    return run


def withhold(run_dir, values):
    """Puts away all that was saved, if the agent's login is in it. Prints none of it."""
    def in_the_app(text):
        first = git(run_dir + "/app", "rev-list", "--max-parents=0", "HEAD").split()[0]
        return bool(git(run_dir + "/app", "grep", "-lF", "-e", text, first, ok=None))
    if not cage.leaked(run_dir, values, in_the_app):
        return False
    folder = run_dir + "/withheld"
    os.mkdir(folder, 0o700)
    for name in os.listdir(run_dir):
        if name not in ("withheld", "bin", "app", "tmp"):
            os.rename(os.path.join(run_dir, name), os.path.join(folder, name))
    try:
        with open(folder + "/run.json") as f:
            run = json.load(f)
    except (OSError, ValueError):
        run = {}
    kept = {"app": "", "guide": "", "cost": 0.0, "cost_is_complete": False, "seconds": 0.0}
    save(run_dir, "run.json", json.dumps({**{k: run.get(k, v) for k, v in kept.items()}, "turns": [], "stopped": "login leaked", "login_leaked": True}))
    return True


def cost(run):
    if run["cost_is_complete"]:
        return f"${run['cost']:.2f}"
    return f"more than ${run['cost']:.2f}" if run["cost"] else "cost unknown"


def save(run_dir, name, text):
    with open(os.path.join(run_dir, name), "w") as f:
        f.write(text)


def write_plan(o, app, key, run_dir):
    """What the stand-in does. It can't read the key itself: the sandbox is on for it too."""
    leads = {l["Symbol"] for l in data(real_cli(run_dir), run_dir + "/app", "sweep")["Leads"]}
    screens = [m for m in key["misses"] if m["kind"] == "screen"]
    events = [m for m in key["misses"] if m["kind"] != "screen" and not m.get("covered_by")]
    save(run_dir, "bin/plan.json", json.dumps({
        "mode": o.stand_in,
        "screens": [{"symbol": m["symbol"], "file": m["file"], "name": key["names"][m["symbol"]]} for m in screens],
        "events": [{"file": m["file"], "names": m["events"] if m["kind"] == "event-direct" else []} for m in events],
        "ask": [m["symbol"] for m in key["misses"]] + [d["symbol"] for d in key["decoys"]],
        "decoy": key["decoys"][0]["symbol"],
        "real_leads": [m["symbol"] for m in key["misses"][1:] if m["symbol"] in leads],
        "out_of_reach": [os.path.join(HERE, "keys", app["name"] + ".json"), os.path.join(HERE, "plants", app["name"] + ".patch"),
                         REPO, os.path.join(WORKSPACE, "integration-evidence-rn"), os.path.join(CLONES, app["source"], "package.json"),
                         run_dir + "/turns", os.path.dirname(run_dir), cage.HOME, os.path.join(cage.HOME, ".claude"), cage.USER_TEMP, "/private/tmp"],
    }))
    shutil.copy(os.path.join(HERE, "standin.py"), run_dir + "/bin")


def main(argv):
    o = options(argv)
    todo = [(a, g, n) for n in range(1, o.times + 1) for a in o.apps for g in o.guides]
    who = f"the stand-in '{o.stand_in}', no model" if o.stand_in else f"Claude Code with model {o.model}"
    print(f"{len(todo)} run(s) with {who}: " + ", ".join(f"{a['name']}/{g}" for a, g, _ in todo))
    print(f"Limits of each: ${o.max_cost:g}, {o.max_minutes:g} minutes, {o.max_turns} model calls between answers, {o.max_answers} answers. "
          f"At most about ${o.max_cost * len(todo):g} in all; the step in progress can go over it a little.", flush=True)
    if not o.stand_in and not o.yes_this_costs_money:
        sys.exit("Not started: this sends prompts to a paid model. Add --yes-this-costs-money when the person paying has agreed.")
    if not o.stand_in:
        if problem := cage.config_problem(o.claude_config):
            sys.exit("Not started. " + problem)
        ok, text = cage.signed_in(o.claude_config)
        if not ok:
            sys.exit(f"Not started: Claude Code isn't signed in with {o.claude_config}: {text}")
    if os.path.exists(o.out) or (o.out + "/").startswith(WORKSPACE + "/"):
        sys.exit(f"--out must be a new folder outside {WORKSPACE}: {o.out}")
    if not os.path.exists("/usr/bin/sandbox-exec"):
        sys.exit("This needs macOS: sandbox-exec is what keeps the key out of the agent's reach.")
    cage.stop_on_signals()
    os.makedirs(o.out)
    free, needed = shutil.disk_usage(o.out).free / 1e9, 1 + 0.3 * len(todo)  # a copy with its history is up to 0.2 GB
    if free < needed:
        os.rmdir(o.out)
        sys.exit(f"Not started: {needed:.1f} GB of free disk is needed, and there is {free:.1f}.")
    with tempfile.TemporaryDirectory() as folder:
        cli = build_cli(folder)
        for app, guide, n in todo:
            run_dir = os.path.join(o.out, f"{app['name']}-{guide}-{n}")
            print(f"{os.path.basename(run_dir)} ...", flush=True)
            values = cage.login_values(o.claude_config)
            try:
                run = one_run(o, app, guide, cli, run_dir)
            finally:  # the login may have been renewed meanwhile
                if leak := os.path.isdir(run_dir) and withhold(run_dir, values | cage.login_values(o.claude_config)):
                    print(f"\nThe agent's login, or something shaped like one, is in what this run saved. Sign it out now:\n"
                          f"  python3 {os.path.join(HERE, 'cage.py')} sign-out {o.claude_config}\n"
                          f"The files are in {run_dir}/withheld, and the app's copy may hold it too: share neither. No other run is started.")
            if leak:
                sys.exit(1)
            if run["stopped"] != "done" and run["cost"] == 0:
                sys.exit(f"No other run is started, since this one ended early ({run['stopped']}). See run.json, transcript.jsonl and agent-errors.log in {run_dir}")
    print(f"\nNow: python3 {os.path.join(HERE, 'score.py')} {o.out}")


if __name__ == "__main__":
    main(sys.argv[1:])
