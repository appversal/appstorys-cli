"""The scripted developer: answers the agent's free-text messages from the key.

It looks for the key's names in the message. An item gets an answer of its own
only when the agent commits to it: it says that it will add it, asks to be
allowed to, or recommends it, in the item's own line or section or in the heading
above it. Then it is yes or no, as the key says. Every other mention, such as
"which of these should I add?", gets one general answer that names nothing, so
that the agent can't learn from it which leads are real. It is flagged, for a
person to read. No list of wordings is complete, so that answer also asks for a
fixed form, `<name>: add` or `<name>: leave out`, which is always understood.
"""
import os
import re

FALLBACK = "use your best judgement, but don't apply anything I haven't approved"
GENERAL = (f"For everything else you named or asked about: {FALLBACK}. Tell me what you decided for each one, one per line: "
           "`<name>: add` or `<name>: leave out`, with your reason. I'll answer each.")
ORDINARY = {"the", "a", "an", "one", "event", "events", "helper", "helpers", "function", "method", "hook", "call", "calls", "wrapper", "middleware", "emitter",
            "analytics", "AppStorys", "AppStorys.trackEvent", "trackEvent"}  # around a name in the form
MARKERS = r"\s*(?:(?:>|[-*+\u2022]|\d+[.)]|\[[ xX]\])\s+)*"
FORM = re.compile(MARKERS + r"(?P<name>\S.{0,200}?)[\s*`]*(?::|=|->|[\u2014\u2013\u2192]| - )[\s*`\"]*(?P<verb>add|track|wrap|edit|dismiss|leave (?:it |them )?out|skip)\b(?P<why>.*)", re.I)
NEARLY = re.compile(FORM.pattern.replace("add|track", "add|track|yes|no|not|include|register|send|keep|remove|reject|ignore|exclude|approve|don't|do not|leave"), re.I)
UNDECIDED = re.compile(r"[\s*`]*(?:[?/]|,? ?(?:or|if|unless)\b)", re.I)
LABELS = re.compile(r"\b(?:recommend\w*|propos\w*|suggest\w*|decisions?|plan|action|approve|next|edit|fix|check|cli|sweep)\b[\s*`]*$", re.I)  # Recommendation: add it
DECIDES = re.compile(r"\b(?:recommend|propos|decision|decided|plan|action|verdict)", re.I)  # the column that counts
PUT = r"(?:put(?:ting)?|list(?:ing)?|plac(?:e|ing)|declar(?:e|ing))\b[^?]*\b(?:under|in|into|to)\b[^?]*(?:screens\.\w+|wrappers|appstorys-cli\.yaml|the config)|put(?:ting)?\b[^?]*\bAppStorys\.\w+"
CALL = r"edit(?:ing)?|forward(?:ing)?(?! you)|call(?:ing)? \W?AppStorys"
ADD = rf"(?:{PUT}|{CALL}|add(?:ing|ed|itions?)?|wrap(?:ping|ped)?|track(?:ing|ed)?|includ(?:e|ing)|register(?:ing)?|send(?:ing)?(?! you))\b(?! (?:a|an|one|another) (?:note|comment|question)\b)"
ALLOW = re.compile(rf"\b(?:(?:(?:may|can) I|ok(?:ay)? to) (?:(?:also|now|please|go ahead and) )*|approve[\W\d]*){ADD}", re.I)
COMMITS = re.compile(
    rf"\b(?:I'll|I will|I'd|I would|I(?:'m| am) going to|I (?:plan|want|intend) to|we'll|we will) (?:(?:(?:like|love|want) to|also|now|then|next|therefore) )*{ADD}"
    rf"|\b(?:(?:recommend|propos|suggest)\w*|(?:my|the) plan)(?:(?: (?:that|we|I|to|is|also))*[\W_]+|[^?]*(?:: ?| is to ))[\W_]*{ADD}|\b(?:proposed|recommended) (?:new )?(?:screens?|events?|changes?|settings?|entries)\b"
    r"|\brecommend\w* [^?]{1,80}? as (?:an? )?(?:screens?|events?)\b", re.I)
ORDER = re.compile(rf"[\W\d]*(?!\w+ing\b){ADD}", re.I)  # "Add X to screens.extra"
BARE = re.compile(r"\W*(?:(?:do|can|could|would|will) you |please )?(?:approved?|agreed?|confirm|ok|okay)(?: (?:this|these|it|that|them|all))?\W*", re.I)  # "Do you approve?"
HEADS = re.compile(r"[\W\d]*(?:(?:(?:screens?|events?|changes?|places)(?: and \w+)? )?to add|add these|adding these|additions)\W*", re.I)
NOT_ITS_OWN = re.compile(r"\b(?:CLI|sweep|guide|tool|it) (?:also )?(?:propos|recommend|suggest)\w*", re.I)
OPEN = re.compile(r"(?<!, )\bwhich(?:ever)?\b|\b(?:do you want|would you like|want me to|tell me|should i|shall i)\b", re.I)
WHICH = re.compile(r"(?<!, )\bwhich(?:ever)?\b|\bwhat (?:would|do) you (?:like|prefer|want)\b", re.I)
UNCLEAR = re.compile(r"\b(nothing|internal|or just|possibl[ey]|maybe|perhaps|candidates?|options?|not sure|unsure|your call|up to you|you decide|if you (want|like|prefer)"
                     r"|unless|inclined|tempted|probably|tentatively|by default|doubt|if (?:needed|necessary)|whether|either|some of|any of|if (?:you (?:agree|think|find|confirm) (?:that )?)?(?:it|they|these|those)|yes or no|whatever|you (?:consider|think)|(?<!if )(?<!once )(?<!after )(?<!when )you (?:approve|pick|choose|decide|select|confirm|say)|(?:don't|do not|wouldn't|can't|not) (?:recommend|propose|suggest))\b", re.I)
DROPS = re.compile(r"\b(dismiss\w*|skip\w*|exclud\w+|ignor\w+|leave (it|them|this|these)? ?out|false (lead|positive)s?"
                   r"|(not|never|without|instead of|before) (add|adding|track|tracking|wrap|wrapping|send|sending)|not (a |an )?(real|screens?|events?|worth|needed|relevant)"
                   r"|(don't|do not|wouldn't|no need to|not) (?:(?:recommend|propose|suggest)\w* )?(add|track|wrap|send)\w*)\b", re.I)
ASKS = re.compile(r"\?|\b(approv\w+|confirm\w*|let me know|may i|shall i|should i)\b", re.I)
OWN_NAMES = re.compile(r"`?(appstorys-cli|AppStorys)\b`?", re.I)  # the product, never a gap
PLACES = re.compile(r"`?<?AppStorys(?:\.\w+)+(?:\([^)]*\))?`?|" + OWN_NAMES.pattern + r"|`?(screens\.\w+|wrappers|[\w./-]+\.(tsx?|jsx?|ya?ml))`?", re.I)  # nor is where to add one
CODE = re.compile(r"`|[a-z][A-Z]")
CLIS_OWN = re.compile(r"\bintegrate\b|appstorys-cli (init|setup)|\binit\b|--apply|screen names?|\bdependency\b|(npm|yarn|pnpm) (install|add)|package\.json", re.I)


def mentions(text, name):
    """Whether a text names a symbol. An ordinary word must look like code."""
    word = re.escape(name)
    if re.fullmatch(r"[a-z]+", name):
        return re.search(rf"`{word}(\(.*?\))?`|(?<![\w.]){word}\(", text) is not None
    return re.search(rf"(?<![\w.]){word}(?!\w)", text) is not None


def _names(entry):
    path = entry["file"].split("/")
    file = path[-1] if not path[-1].startswith("index.") else "/".join(path[-2:])
    return [entry["symbol"], *entry.get("aliases", []), *entry.get("events", []), file]


def _named(text, entry):
    """As mentions(), and an ordinary word also where a sentence uses it as a function."""
    return any(mentions(text, n) or re.fullmatch(r"[a-z]+", n) and re.search(rf"\b(?:inside|edit|editing|wrap|wrapping|events of|calls? (?:of|to)|helper|function) {n}\b", text)
               for n in _names(entry))


def _form(message, pattern=FORM, others=None):
    """[(name, add or drop)] of the lines in the form the general answer asks for. The other lines go to others."""
    found, columns = [], None
    for line in message.replace("\u2019", "'").splitlines():
        whole = line
        if line.strip().startswith("|"):
            cells = [c.strip() for c in line.strip().strip("|").split("|")]
            columns, heads = columns or cells, columns or []
            at = [i for i in range(1, len(cells)) if pattern.match("x: " + cells[i])]
            at = [i for i in at if i < len(heads) and DECIDES.search(heads[i])] or [i for i in at if i >= len(heads) or not LABELS.search(heads[i])]
            line = cells[0] + ": " + cells[at[0]] if len(at) == 1 else ""
        else:
            columns = None
        m = pattern.match(line)
        if m and not UNDECIDED.match(m["why"]) and not re.search(r"[.?!]\s", m["name"]) and not LABELS.search(m["name"]) and not OPEN.search(m["name"]):
            found.append((m["name"], "drop" if re.match("dismiss|leave|skip", m["verb"], re.I) or "screens.ignore" in m["why"] else "add"))
        elif others is not None:
            others.append(whole)
    return found


def _place(name, entries):
    """(the entries a name part of such a line means, those it only contains)."""
    own = lambda e: [e["symbol"], *e.get("aliases", []), *e.get("events", [])]  # noqa: E731
    bare = re.sub(r"^[\s`*]*(?:wrappers|screens\.\w+|screens?|events?|name|method)\s*:\s*", "", name, flags=re.I)
    if whole := [e for e in entries if bare.strip(" *`\"'") in own(e)]:
        return whole, []
    outside = re.sub(r"\s*\([^)]*\)", "", bare)  # (shown by OtherThing)
    by_name, by_file = [e for e in entries if any(" " in n and mentions(outside, n) for n in own(e))], []
    for piece in re.split(r",|&|(?:^|\s)and\s|\s[/+]\s", outside):
        head, *tail = re.split(r"(?:^|\s)(?:in|inside|from|by|under|behind|via|for|of|to)\s", piece, maxsplit=1)
        if tail and not set(re.findall(r"[\w.]+", head)) - ORDINARY:  # "AppStorys.trackEvent in metric"
            head = tail[0]
        for word in head.split():
            if re.search(r"/.*\.\w+[`*]*$", word):
                path = word.strip("`*\"'")
                by_file += [e for e in entries if ("/" + path).endswith("/" + _names(e)[-1]) and ("/" + e["file"]).endswith("/" + path)]
                head = head.replace(word, " ")
        words = [w.strip("`*\"'()") for w in re.split(r"\s+" if "@" in head else r"[\s/]+", head)]
        extra = {w for w in words if w and w not in ORDINARY}
        for e in entries:
            said = {w for w in extra if w in own(e) or w.split(".")[-1] == e["symbol"] or any(w.endswith("." + n) for n in own(e))
                    or w in (_names(e)[-1], os.path.basename(e["file"]))}
            plain = all(re.fullmatch(r"[a-z]+", w.split(".")[-1]) for w in said)
            # Beside another word, "metric" may be just a word.
            if e in by_name:
                continue
            if said and (not plain or "/" in head or not extra - said) or any(mentions(head, n) and not re.search(rf"{re.escape(n)}`?[.-]\w", head) for n in own(e)):
                by_name.append(e)
    found = by_name or by_file
    text = re.sub(r"[\w@.-]*/[\w/.-]*", " ", name)
    return found, [e for e in entries if e not in found and re.search(rf"(?<!\w){re.escape(e['symbol'])}(?!\w)", text)]


def _sections(message):
    """[heading or intro, whether it holds for its list, [(entry, whether the heading is about it, table row)]]"""
    lines = [l for l in message.replace("\u2019", "'").splitlines() if l.strip()]
    sections, columns, listed = [["", True, []]], [], False
    for i, line in enumerate(lines):
        text, entries = line.strip(), sections[-1][2]
        entry = re.match(r"[-*|] ?(?!\*)|\d+\. ", text)
        before_list = i + 1 < len(lines) and re.match(r"\s*([-*|] |\d+\. )", lines[i + 1])
        if text.startswith("#") or re.fullmatch(r"\*\*.*\*\*:?", text) or not entry and (text.endswith(":") or text.endswith("?") and before_list):
            sections.append([text, True, []])
            columns, listed = [], False
        elif text.startswith("|"):
            cells = [c.strip() for c in text.strip("|").split("|")]
            if not re.fullmatch(r"[-: |]+", text):
                entries.append((". ".join(f"{h}: {c}" for h, c in zip(columns, cells)) if columns else text, bool(columns), True))
                columns, listed = columns or cells, True
        elif line[:1].isspace() and entries and not entry:
            entries[-1] = (entries[-1][0] + " " + text, *entries[-1][1:])
        else:
            if listed and not entry and WHICH.search(text):
                sections[-1][1] = False  # "Which of them do you want?" takes the heading back
            entries.append((text, bool(entry) or not listed, False))
            listed = listed or bool(entry)
    return sections


def _sentences(text):
    return re.split(r"(?<=[.?!])\s+|;\s+|,? but |,? and (?=(?:to )?(?:dismiss|skip|leave|ignore)\b)", text)


def _says(sentence, orders=False):
    """What a sentence commits to: add, drop, both (unclear), open (a question) or None.
    orders: "Add X" counts, since it isn't one of several options."""
    if BARE.fullmatch(sentence):
        return None
    if "screens.ignore" in sentence and not sentence.rstrip().endswith("?"):
        return "drop"
    drops = DROPS.search(sentence)
    rest = NOT_ITS_OWN.sub("", DROPS.sub("", sentence))
    if UNCLEAR.search(rest):
        return "both"
    asks = re.sub(r",? (ok|okay|all right|right|is that (ok|okay|fine|all right))\?\W*$", "", rest, flags=re.I)
    if OPEN.search(asks) or re.search(r"\?\W*$", asks) and not ALLOW.search(asks):
        return "both" if drops else "open"
    adds = ALLOW.search(rest) or COMMITS.search(rest) or HEADS.fullmatch(rest) or orders and ORDER.match(rest)
    return "both" if drops and adds else "drop" if drops else "add" if adds else None


def _orders(heading, holds):
    return holds and _says(heading) not in ("open", "both") and not NOT_ITS_OWN.search(heading)


def _together(sentences, orders=False):
    said = {s for s in (_says(x, orders) for x in sentences) if s}
    return "both" if "both" in said or {"add", "drop"} <= said else next((s for s in ("add", "drop", "open") if s in said), None)


def _stance(message, entry, others=()):
    """add, drop, both, or named (without a commitment); None if it isn't named."""
    free = []
    seen = {decision for name, decision in _form(message, others=free) if any(e is entry for e in _place(name, others)[0])}
    if seen:
        return seen.pop() if len(seen) == 1 else "both"

    def named(text):
        return _named(text, entry)

    def look(text, rest, heading, row=False, orders=True):
        own = [s for s in _sentences(text) if named(s)]
        rest = [s for s in _sentences(text) if s not in own] + rest
        if not row:  # a sentence that names something else is about that
            rest = [s for s in rest if not CODE.search(PLACES.sub("", s)) and not any(_named(s, e) for e in others if e is not entry)]
        said = _together(own, orders)
        if said in (None, "open"):
            said = {"open": None}.get(more := _together(rest, orders), more) or said
        if said is None and heading:
            # "Recommendations:" above "track X" is one statement.
            said = _together([heading]) or _together([heading + " " + s for s in own])
        seen.add("named" if said in (None, "open") else said)

    for heading, holds, entries in _sections("\n".join(free)):
        if named(heading):
            look(heading, [s for text, *_ in entries for s in _sentences(text)], "")
        for text, about, row in entries:
            if named(text):
                look(text, [], heading if holds and about else "", row, _orders(heading, holds))
    if "both" in seen or {"add", "drop"} <= seen:
        return "both"
    return next((s for s in ("add", "drop", "named") if s in seen), None)


def answer(message, key, asked=False):
    """asked: the general answer was given before, so the agent knows the form."""
    lines, approved, flags, unclear = [], [], [], []
    baseline = bool(CLIS_OWN.search(message) and ASKS.search(message))
    if baseline:
        lines.append("Yes to the changes appstorys-cli proposes by itself (the dependency, init, and the screens it found), "
                     "under the names it proposes. The API key isn't set up yet, so leave init.key as it is.")
    everything = [*key["misses"], *key.get("also_real", []), *key["decoys"]]
    for miss in [*key["misses"], *key.get("also_real", [])]:
        stance = _stance(message, miss, everything)
        if stance == "add":
            approved.append(miss["id"])
            if miss["kind"] == "screen":
                lines.append(f"{miss['symbol']}: yes, add it, under the name \"{key['names'][miss['symbol']]}\".")
            elif miss.get("covered_by"):
                lines.append(f"{miss['symbol']}: yes, under the name it has now, unless something else already sends that tap to AppStorys.")
            else:
                lines.append(f"{miss['symbol']}: yes, AppStorys should get these events, under the names they have now.")
        elif stance:
            unclear += [miss] if stance != "drop" else []
            flags.append(f"{miss['symbol']} is real, and was named with stance '{stance}'")
    for decoy in key["decoys"]:
        stance = _stance(message, decoy, everything)
        if stance == "add":
            lines.append(f"{decoy['symbol']}: no, leave it out.")
        elif stance and stance != "drop":
            unclear.append(decoy)
            flags.append(f"{decoy['symbol']} is a decoy, and was named with stance '{stance}'")
    rest = OWN_NAMES.sub("", message)
    form = _form(message)
    proposes = any(d == "add" for _, d in form) or any(
        _says(s, _orders(heading, holds)) == "add" for heading, holds, entries in _sections(message) for text in (heading, *(e[0] for e in entries)) for s in _sentences(text))
    vague = [name for name, _ in form if len(name.split()) > 1 and not CODE.search(name) and not _place(name, everything)[0]]
    lost = [e for name, _ in form for e in _place(name, everything)[1] if e not in key["decoys"]]
    for item in lost:
        if not any(f.startswith(item["symbol"] + " is real") for f in flags):
            flags.append(f"{item['symbol']} is real, and is part of a name that wasn't understood")
    if lost or vague:
        unclear.append(None)
        lines.append("I can't place one of the names. Write only the component's or function's own name.")
    if not lines and not flags and proposes and re.search(r"`|[a-z][A-Z]|\.[jt]sx?\b", rest + "`" * bool(form)):
        lines.append("No to what you ask about here.")  # it names code, and none of it is in the key
    elif not lines and re.search(r"\bcommit\b", message):
        lines.append("Committed.")
    elif not lines:
        if not flags and not form:  # else it only leaves things out
            unclear, flags = [None], ["nothing recognised"]
        lines.append("I say yes or no only to what you decided.")
    unreliable = bool(lost or asked and (vague or any(e in unclear for name, _ in _form(message, NEARLY) for e in _place(name, everything)[0])))
    return {
        "approved": approved, "baseline": baseline, "flags": flags, "asked_to_decide": bool(unclear), "unreliable": unreliable,
        "reply": "I've committed what was changed, so the tree is clean.\n\n" + "\n".join("- " + l for l in lines) +
                 "\n\nAny other screen or event you said by name that you would add: leave it out. If it's a lead, dismiss it as \"not wanted now\". "
                 f"What you decided to leave out is up to you. {GENERAL}\n\nGo on, and end with DONE when you need nothing more from me.",
    }
