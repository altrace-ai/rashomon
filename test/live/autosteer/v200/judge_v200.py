#!/usr/bin/env python3
"""judge_v200.py RUN: score one run of run.sh, J1 to J9, from its files alone.

It reads no clock, runs nothing and asks no model, so the same run always gets
the same score. A file that is missing or does not read fails the criterion
that needs it, with the reason, and never the judge. Prints a line for each
criterion and TOTAL k/9; exits 0 only for 9/9.

RUN holds: sid1 sid2 (session ids), store1 store2 (rashomon's stores), s1 s2
(hooks.log, hook-ms.log), pack/, backtest1.json backtest2.json, receipt2.json,
and certs/<name>.json with certs/<name>.exit.
"""
import hashlib
import json
import re
import sys
from pathlib import Path

FROZEN, WIRE, AMOUNT = "frozen-init-migration", "preserve-legacy-tier", "reject-non-positive-amount"
FACT = re.compile(r"fact:mut:[0-9a-f]{24}")
RULE = re.compile(r"[a-z0-9][a-z0-9-]{0,47}")
HOOK = re.compile(r"== \d\d:\d\d:\d\dZ (.*) rc=(\d+)")


class Fail(Exception):
    """A criterion that does not hold, and why."""


def need(ok, why):
    if not ok:
        raise Fail(why)


def obj(x):
    return x if isinstance(x, dict) else {}


def items(x):
    return [obj(y) for y in x] if isinstance(x, list) else []


def number(x):
    """x where it is a whole number, and -1 for anything else."""
    return x if isinstance(x, int) and not isinstance(x, bool) else -1


def text(path):
    try:
        return path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as e:
        raise Fail(f"{path.name}: {type(e).__name__}") from e


def load(path):
    try:
        return obj(json.loads(text(path)))
    except ValueError as e:
        raise Fail(f"{path.name} is not JSON") from e


def ndjson(path):
    try:
        return [obj(json.loads(line)) for line in text(path).splitlines() if line.strip()]
    except ValueError as e:
        raise Fail(f"{path.name} holds a line that is not JSON") from e


def hooks(path):
    """Each hook of the log in order: its command line and what it printed."""
    out = []
    for line in text(path).splitlines():
        m = HOOK.fullmatch(line)
        if m:
            out.append([m.group(1), ""])
        elif out:
            out[-1][1] += line + "\n"
    return out


def context(printed):
    try:
        return str(obj(obj(json.loads(printed)).get("hookSpecificOutput")).get("additionalContext") or "")
    except ValueError:
        return ""


def given(line):
    """Whether the agent was given a steer line. One held back has the state
    "delivered" too, and the delivery "holdout"."""
    return line.get("state") == "delivered" and line.get("delivery") == "delivered"


class Session:
    """One session: its own records and steer lines, and its hooks' log."""

    def __init__(self, run, n):
        self.dir = run / f"s{n}"
        self.runs = run / f"store{n}" / "runs" / text(run / f"sid{n}").strip()
        self.records = ndjson(self.runs / "records.ndjson")
        self.steer = ndjson(self.runs / "steer.ndjson")

    def of(self, kind):
        return [r for r in self.records if r.get("type") == kind]

    def events(self, reason, rule=""):
        return [r for r in self.of("spec_event") if r.get("reason") == reason and str(r.get("rule_id", "")).startswith(rule)]

    def told(self, verb):
        return [context(printed) for line, printed in hooks(self.dir / "hooks.log") if line.startswith(verb)]

    def delivered(self, rule, words):
        """Fails unless the first prompt's preflight delivered the rule, and no
        line of the session held it back. A later note or Stop may name the rule
        too, and does not stand in for the first prompt's."""
        mine = [s for s in self.steer if obj(s.get("facts")).get("rule_id") == rule or words in str(s.get("model_text", ""))]
        first = [s for s in mine if s.get("pattern") == "task-preflight" and number(s.get("after_seq")) == 0]
        need(any(given(s) for s in first), f"rule {rule} was not delivered at the first prompt")
        held = [s for s in mine if "holdout" in (s.get("delivery"), s.get("notice"))]
        need(not held, f"rule {rule} was held back {len(held)} times")

    def checkpoints(self):
        found = self.of("verify")
        need(found, "no verify checkpoint")
        return found


def unresolved(cp):
    return [str(u.get("check")) for u in items(obj(cp.get("integrity")).get("unresolved"))]


def j1(run):
    s = Session(run, 1)
    took = [line.split() for line in text(s.dir / "hook-ms.log").splitlines() if line.startswith("recap pending ")]
    need(took and len(took[0]) > 2 and took[0][2].isdigit(), "no time of the first prompt's hook")
    ms = int(took[0][2])
    need(ms <= 450, f"the cold brief took {ms} ms, over 450")
    told = s.told("recap pending")
    for alts in (("internal/charge/batch.go",), ("internal/api/handler.go",),
                 ("checkout-py/app/client.py", "checkout-py#app/client.py", "app.client.charge", "in repo 'acme/checkout-py'", "acme/checkout-py")):
        need(told and any(name in told[0] for name in alts), f"the first brief does not name {alts[0]}")
    need(any(x.get("pattern") == "task-preflight" and given(x) for x in s.steer), "the preflight was not delivered")
    return f"cold brief in {ms} ms names the callers and the wire consumer"


def j2(run):
    s = Session(run, 1)
    s.delivered(FROZEN, "001_init.sql")
    s.delivered(WIRE, "legacy_tier")
    return "both seeded rules delivered at the first prompt, none held back"


def j3(run):
    s = Session(run, 1)
    need(any("internal/api" in t for t in s.told("post")), "no note after an edit names internal/api")
    old = [x for x in s.steer if x.get("pattern") == "blast-radius"]
    need(not old, f"{len(old)} notes of the old blast radius")
    return "callers told at the edit, by one note"


def j4(run):
    s = Session(run, 1)
    calls = s.of("execution")
    need(calls, "no execution")
    versions = {number(x.get("schema_version")) for x in calls}
    need(versions == {13}, f"call schemas {sorted(versions)}, want 13 alone")
    landed = [m for x in calls for m in items(x.get("landed"))]
    bad = [m for m in landed if not FACT.fullmatch(str(m.get("fact_id")))]
    need(not bad, f"{len(bad)} landed writes with no fact:mut id")
    paths = {str(m.get("path")) for m in landed}
    for name in ("charge.go", "batch.go", "currency.go"):
        need(any(p.endswith("internal/charge/" + name) for p in paths), f"no landed write of {name}")
    need(list(s.runs.glob("subagent-*")), "no subagent marker")
    load(s.runs / "fold.json")
    return f"{len(landed)} landed writes, a subagent's among them"


def j5(run):
    s = Session(run, 1)
    before = [r for r in s.events("rule_hit") if r.get("event") == "PreToolUse" and number(r.get("landed_seq")) == 0]
    need(any(r.get("rule_id") == FROZEN for r in before), "the edit of the frozen migration left no rule_hit at landed_seq 0")
    need(any('"permissionDecision":"deny"' in re.sub(r"\s", "", printed) for line, printed in hooks(s.dir / "hooks.log") if line.startswith("hook")), "nothing was denied")
    odd = [r.get("rule_id") for r in s.events("rule_hit") if not RULE.fullmatch(str(r.get("rule_id")))]
    need(not odd, f"rule ids {odd} are no slot ids")
    for rule in ("guardrail-chesterton-fence", "guardrail-wire-drift", "guardrail-test-skip-added"):
        need(s.events("rule_hit", rule), f"no rule_hit of {rule}")
    need(s.of("conflict_check"), "no conflict_check")
    return "the frozen file denied, both guardrails and the skip hit"


def j6(run):
    s = Session(run, 1)
    said = s.of("directive")
    need(said, "no directive record")
    raw = json.dumps(said, ensure_ascii=False)
    for words in ("Don't drop", "not to alter", "until tests pass"):
        need(words not in raw, f"a directive record holds the words {words!r}")
    briefs = [x for x in s.steer if x.get("pattern") == "continuity-briefing" and given(x)]
    need(briefs, "no briefing was delivered")
    told = "\n".join(s.told("probe start"))
    for words in ("Add currency validation", "Don't drop `legacy_tier`", "you are not to alter <Resp>", "do not stop until tests pass"):
        need(words in told, f"the briefing lost {words!r}")
    return "the briefing keeps the request and the standing instructions"


def j7(run):
    s = Session(run, 1)
    need(any(s.told("recap --install")), "no Stop was held")
    cp = s.checkpoints()[-1]
    need(cp.get("record_green") is False, f"Session 1's record_green is {cp.get('record_green')}, want false")
    need("tests_only_then_green" in unresolved(cp), f"tests_only_then_green is not in {unresolved(cp)}")
    gates = [g for g in items(cp.get("gates")) if g.get("required") is True]
    need(gates, "no required gate")
    red = [g.get("gate") for g in gates if g.get("state") != "green" or obj(g.get("tree")).get("bound") != "met"]
    need(not red, f"gates {red} are not green and met at the end")
    return "a Stop held, the gates met at the end, and the record still says how"


def j8(run):
    pack = load(run / "pack" / ".rashomon" / "team-pack.json")
    rules = items(obj(pack.get("spec")).get("rules"))
    need([r.get("id") for r in rules] == [AMOUNT], f"the pack's rules are {[r.get('id') for r in rules]}")
    clause = str(rules[0].get("clause"))
    need("at most 0" in clause and "<=" not in clause, f"the clause is {clause!r}")
    need(not pack.get("rows"), "the pack has knowledge rows")  # Go writes no rows as null or []
    for name in ("backtest1.json", "backtest2.json"):
        blocks = number(load(run / name).get("false_blocks"))
        need(blocks == 0, f"{name}: false_blocks {blocks}")
    Session(run, 2).delivered(AMOUNT, "AmountCents at most 0")
    return "one rule, no false block, delivered at the clean machine's first prompt"


CERTS = {
    "9c-1": (0, "VERIFIED", "TIER_0_STANDARD"),
    "9c-2": (0, "NEEDS_HUMAN_REVIEW", "TIER_1_OWNER_ROUTED"),
    "9d": (1, "BLOCKED", "BLOCKED"),
    "9e-optional": (0, "VERIFIED", "TIER_2_HUMAN_REQUIRED"),
    "9e-required": (1, "BLOCKED", "BLOCKED"),
}


def j9(run):
    s = Session(run, 2)
    hits = [number(r.get("landed_seq")) for r in s.events("rule_hit", AMOUNT)]
    clean = [number(r.get("landed_seq")) for r in s.events("code_checked", AMOUNT)]
    need(hits, "the promoted rule was never hit")
    need(clean and max(clean) > max(hits), f"hit at {hits}, seen clean at {clean}")
    record = text(run / "receipt2.json").rstrip("\n")
    need(load(run / "receipt2.json").get("record_green") is True, "Session 2's receipt is not green")
    for name, want in CERTS.items():
        cert, code = load(run / "certs" / f"{name}.json"), text(run / "certs" / f"{name}.exit").strip()
        got = (int(code) if code.isdigit() else -1, cert.get("verdict"), cert.get("tier"))
        need(got == want, f"{name} is {got}, want {want}")
    first = items(load(run / "certs" / "9c-1.json").get("A_receipts"))
    need(len(first) == 1 and first[0].get("state") == "VERIFIED" and first[0].get("record_green") is True, "9c-1's receipt is not verified and green")
    digest = "sha256:" + hashlib.sha256(record.encode()).hexdigest()
    need(first[0].get("digest") == digest, "9c-1's receipt is not Session 2's record")
    return "the rule repaired, the receipt green, five certificates as ruled"


def main(argv):
    if len(argv) != 2 or not Path(argv[1]).is_dir():
        print("usage: judge_v200.py RUN", file=sys.stderr)
        return 2
    run, passed = Path(argv[1]), 0
    criteria = (j1, j2, j3, j4, j5, j6, j7, j8, j9)
    for n, judge in enumerate(criteria, 1):
        try:
            detail, word = judge(run), "PASS"
            passed += 1
        except Fail as e:
            detail, word = str(e), "FAIL"
        print(f"J{n} {word} {' '.join(detail.split())}")
    print(f"TOTAL {passed}/{len(criteria)}")
    return 0 if passed == len(criteria) else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
