"""Where the agent runs: what it can read, how long, and that it ends.

    python3 cage.py sign-in <folder>    makes a Claude Code config folder for the agent and signs in to it
    python3 cage.py check <folder>      whether that sign-in works in the cage; sends no prompt
    python3 cage.py sign-out <folder>   signs that folder's login out, and no other

The agent never sees the home folder. On macOS Claude Code keeps a login in the
keychain, and in CLAUDE_CONFIG_DIR/.credentials.json when the keychain refuses
it (code.claude.com/docs/en/authentication, "Credential management"). sign-in
runs with the keychain closed, so that the login goes to that file and the
agent never needs the keychain. It is for a claude.ai account only: signing in
with a Console account can sign the machine's normal claude.ai login out.
"""
import collections
import json
import os
import re
import select
import shutil
import signal
import subprocess
import sys
import tempfile
import threading

HERE = os.path.dirname(os.path.abspath(__file__))
WORKSPACE = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))  # this repo, the survey's clones and the evidence
HOME = os.path.realpath(os.path.expanduser("~"))
USER_TEMP = os.path.realpath(os.confstr(65537) if sys.platform == "darwin" else tempfile.gettempdir())  # _CS_DARWIN_USER_TEMP_DIR
USER_CACHE = os.path.realpath(os.confstr(65538) if sys.platform == "darwin" else tempfile.gettempdir())  # _CS_DARWIN_USER_CACHE_DIR
KEYCHAIN = '(deny mach-lookup (global-name "com.apple.SecurityServer") (global-name "com.apple.securityd") (global-name "com.apple.securityd.xpc"))'
# They read the clipboard or the keychain, or have a program outside the cage do something.
OUTSIDE = '(deny process-exec ' + " ".join(f'(literal "{p}")' for p in (
    "/usr/bin/open", "/usr/bin/osascript", "/usr/bin/pbpaste", "/usr/bin/security", "/bin/launchctl")) + ")"
TOKEN = re.compile(r"sk-ant-[\w-]{16,}|\beyJ[\w-]{10,}\.[\w-]{10,}\.[\w-]*|(?<=Bearer )[\w.-]{20,}")
SESSIONS = ("file-history", "tasks", "todos", "session-env", "debug")  # config folders with an entry for each session

# result: the last result event, or None. start: the init event. late: the time limit ended it.
End = collections.namedtuple("End", "result start late")


def _paths(paths):
    return " ".join(f"(subpath {json.dumps(p)})" for p in paths)


def program():
    """The file `claude` really is; the only thing in the home folder the agent may read."""
    found = shutil.which("claude")
    return os.path.realpath(found) if found else ""


def profile(run_dir, config, session):
    """A macOS sandbox profile. The last rule that matches a path wins."""
    closed = [HOME, WORKSPACE, os.path.dirname(run_dir), USER_TEMP, USER_CACHE, "/private/tmp", "/private/var/tmp"]
    rules = ["(version 1)", "(allow default)", KEYCHAIN, OUTSIDE, f"(deny file-read-data file-write* {_paths(closed)})"]
    if program():
        rules.append(f"(allow file-read-data (literal {json.dumps(program())}))")
    if config:
        projects = os.path.join(config, "projects")
        own = os.path.join(projects, re.sub(r"[^A-Za-z0-9]", "-", run_dir + "/app"))
        others = [projects, os.path.join(config, "plans"), os.path.join(config, "history.jsonl"), *(os.path.join(config, d) for d in SESSIONS)]
        sessions = f"^{re.escape(config)}/({'|'.join(SESSIONS)})/{re.escape(session)}"
        rules += [
            f"(allow file-read-data file-write* {_paths([config])})",
            f"(deny file-read-data file-write* {_paths(others)})",  # what earlier runs left
            f"(allow file-read-data file-write* {_paths([own])} (regex #\"{sessions}\"))",
        ]
    rules += [f"(allow file-read-data file-write* {_paths([run_dir + '/app', run_dir + '/tmp'])})",
              f"(allow file-read-data {_paths([run_dir + '/bin'])})"]
    return "\n".join(rules)


def environment(run_dir, config):
    """Only what a program needs to start: no key or token, and an empty home."""
    keep = {k: os.environ[k] for k in ("USER", "LOGNAME", "SHELL", "LANG", "TERM") if k in os.environ}
    home = run_dir + "/tmp/home"
    os.makedirs(home, exist_ok=True)
    return {
        **keep, **({"CLAUDE_CONFIG_DIR": config} if config else {}),
        "HOME": home, "PATH": f"{run_dir}/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
        "TMPDIR": run_dir + "/tmp", "CLAUDE_CODE_TMPDIR": run_dir + "/tmp", "CLAUDE_ENV_FILE": run_dir + "/bin/path.sh",
        "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1", "CLAUDE_CODE_DISABLE_CLAUDE_MDS": "1", "DISABLE_AUTOUPDATER": "1",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
    }


def caged(command, run_dir, config, session="none"):
    return ["/usr/bin/sandbox-exec", "-p", profile(run_dir, config, session), *command]


def config_problem(config):
    """Why the agent can't use this config folder, or None."""
    how = f"Make one with: python3 {os.path.join(HERE, 'cage.py')} sign-in <folder>"
    if not config:
        return "A real run needs --claude-config <folder>: a Claude Code config folder of the agent's own. " + how
    config, own = os.path.realpath(config), os.path.join(HOME, ".claude")
    if (own + "/").startswith(config + "/") or (config + "/").startswith(own + "/") or (config + "/").startswith(WORKSPACE + "/"):
        return f"{config} can't be the agent's config folder: it would show the agent private files. " + how
    if not os.path.isfile(os.path.join(config, ".credentials.json")):
        return f"Nobody has signed in to {config} yet, or the login went to the keychain. " + how
    return None


def _auth(config, *args):
    """`claude auth` in the cage, where it reaches no config folder but this one. Sends no prompt."""
    with tempfile.TemporaryDirectory() as folder:
        run_dir = os.path.realpath(folder) + "/run"
        for d in ("app", "bin"):
            os.makedirs(os.path.join(run_dir, d))
        r = subprocess.run(caged([program(), "auth", *args], run_dir, config), env=environment(run_dir, config),
                           cwd=run_dir + "/app", text=True, capture_output=True, timeout=60)
    return r.returncode == 0, (r.stdout + r.stderr).strip()


def signed_in(config):
    """Whether Claude Code finds its login in the cage."""
    return _auth(config, "status", "--text")


def login_values(config):
    """The secret values in the agent's login file, to look for and never to print."""
    path, found = os.path.join(config or "", ".credentials.json"), set()

    def walk(value, name=""):
        if isinstance(value, dict):
            for k, v in value.items():
                walk(v, k)
        elif isinstance(value, list):
            for v in value:
                walk(v, name)
        elif isinstance(value, str) and (len(value) >= 40 or len(value) >= 12 and re.search("token|secret|key|password", name, re.I)):
            found.add(value)
    if config and os.path.isfile(path):
        with open(path, errors="replace") as f:
            try:
                walk(json.load(f))
            except ValueError:
                pass
    return found


def leaked(run_dir, values, known=lambda text: False):
    """Whether a file the run saved holds the login, or anything shaped like one that wasn't in the app."""
    names = [os.path.join(d, n) for d in (run_dir, run_dir + "/turns") if os.path.isdir(d) for n in os.listdir(d)]
    for name in filter(os.path.isfile, names):
        with open(name, errors="replace") as f:
            text = f.read()
        if any(v in text for v in values) or any(not known(m) for m in set(TOKEN.findall(text))):
            return True
    return False


# --- starting and ending it --------------------------------------------------

def stop_on_signals():
    """So that `finally` runs, as it does for control-C."""
    for number in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, lambda n, _: sys.exit(128 + n))


def _processes():
    table = {}
    for line in subprocess.run(["ps", "-axo", "pid=,ppid=,pgid=,stat=,lstart="], text=True, capture_output=True).stdout.splitlines():
        pid, parent, group, state, started = line.split(None, 4)
        if not state.startswith("Z"):
            table[int(pid)] = (int(parent), int(group), started)
    return table


def watch(root):
    """Runs beside the agent and remembers every process it starts. Stops them
    all when its input closes: run.py does that, and so does run.py's death."""
    known = {}  # pid: when it started, so that a number used again is another process
    done, tries = False, 0
    while tries < 20:
        done = done or bool(select.select([sys.stdin], [], [], 0.3)[0])
        now = _processes()
        known = {p: s for p, s in known.items() if p in now and now[p][2] == s}
        grew = True
        while grew:
            new = {p: s for p, (parent, group, s) in now.items()
                   if p not in known and (p == root or group == root or parent in known or group in known)}
            known.update(new)
            grew = bool(new)
        if done:
            if not known:
                return
            tries += 1
            for pid in known:
                try:
                    os.kill(pid, signal.SIGKILL)
                except OSError:
                    pass


def ask(command, prompt, run_dir, config, session, seconds):
    """Runs the agent once, on one prompt, for at most so many seconds."""
    with open(run_dir + "/agent-errors.log", "a") as errors:
        process = subprocess.Popen(caged(command, run_dir, config, session), cwd=run_dir + "/app", env=environment(run_dir, config), text=True,
                                   errors="replace", start_new_session=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=errors)
    watcher = subprocess.Popen([sys.executable, "-I", "-B", os.path.abspath(__file__), "watch", str(process.pid)],
                               stdin=subprocess.PIPE, start_new_session=True)
    seen, late = {}, False

    def read():
        with open(run_dir + "/transcript.jsonl", "a") as f:
            f.write(json.dumps({"type": "developer", "text": prompt}) + "\n")
            for line in process.stdout:
                f.write(line)
                f.flush()
                try:
                    event = json.loads(line)
                except ValueError:
                    continue
                if isinstance(event, dict) and event.get("type") == "result":
                    seen["result"] = event
                elif isinstance(event, dict) and event.get("subtype") == "init":
                    seen["start"] = event
    reader = threading.Thread(target=read, daemon=True)
    reader.start()
    try:
        try:
            process.stdin.write(prompt)
            process.stdin.close()
        except BrokenPipeError:
            pass
        process.wait(max(seconds, 1))
    except subprocess.TimeoutExpired:
        late = True
    finally:
        watcher.stdin.close()
        watcher.wait()
        process.wait()
        reader.join(5)  # not for ever: something that got away may still hold the output
        if not reader.is_alive():
            process.stdout.close()
    return End(seen.get("result"), seen.get("start") or {}, late)


def main(argv):
    if argv[:1] == ["watch"]:
        return watch(int(argv[1]))
    if len(argv) != 2 or argv[0] not in ("sign-in", "check", "sign-out"):
        sys.exit(__doc__)
    config = os.path.realpath(os.path.expanduser(argv[1]))
    if argv[0] == "sign-in":
        os.makedirs(config, mode=0o700, exist_ok=True)
        closed = f"(version 1)(allow default){KEYCHAIN}(deny file-read-data file-write* {_paths([HOME + p for p in ('/Library/Keychains', '/.claude', '/.claude.json', '/.config/anthropic')])})"
        problem = config_problem(config)
        if problem and "private files" in problem:
            sys.exit(problem)
        subprocess.run(["/usr/bin/sandbox-exec", "-p", closed, program(), "auth", "login", "--claudeai"], env={
            **{k: v for k, v in os.environ.items() if not k.startswith(("ANTHROPIC_", "CLAUDE"))}, "CLAUDE_CONFIG_DIR": config})
    if problem := config_problem(config):
        sys.exit(problem)
    if argv[0] == "sign-out":
        ok, text = _auth(config, "logout")
        if os.path.exists(os.path.join(config, ".credentials.json")):
            os.remove(os.path.join(config, ".credentials.json"))
        print(text)
        sys.exit(0 if ok else "The login file is deleted, but Claude Code couldn't sign out. End that session at claude.ai, under Settings.")
    ok, text = signed_in(config)
    print(text)
    sys.exit(0 if ok else "The login doesn't work in the cage: don't start a paid run.")


if __name__ == "__main__":
    main(sys.argv[1:])
