#!/usr/bin/env python3
"""Print the fill-to-fill diff of two zq3 fills and say whether a delta review may do (task 125).

Direction item 2 (docs/Direction.md, 2026-12-14): when a new fill only
moves a few pins of the last reviewed fill, review the difference from that
fill instead of the whole fill. Every fill is still reviewed before a run;
the delta review reads less, it checks no less. The rule is in
docs/lab/zq3-run-plan.md, "Fill review: full or delta (task 125)".

  fill-delta.py [--repo DIR] [--sheet-context N] BASE NEW

BASE and NEW are committed fill directories (docs/lab/results/*-filled-plan),
BASE the last fill whose review passed. The tool only reads: the two
directories and, for the plan and tools checks, `git diff` in DIR (default:
the repository holding this script). It contacts no host and opens no key.

Output, in this order:
  - the verdict: `delta review allowed` or `FULL REVIEW REQUIRED`, with
    every reason for a full review;
  - pins.json: every leaf that changed, was added or was removed, after the
    run-ID rename (BASE's `zq3-rNN`, `zq3rNN` and directory name become
    NEW's). The fill author's `refill_rNN` notes are listed by name only;
  - the facts files of both fills, by name only (facts are always new and
    the reviewer checks every file in full against the pins);
  - `git diff --stat` of tools/ and docs/lab/ between the two pin commits
    (`repo_commit`), results excluded;
  - for each plan doc: the diff of its procedure (status blocks left out),
    then the full diff of its status blocks, which the reviewer reads in
    full because their "must also" bullets bind the new fill;
  - the unified diff of run-sheet.md after the rename.

A full review is required (exit 1) when any of these holds; anything the
tool cannot decide counts as a reason too (fail closed):
  - BASE has no review file, or its last verdict is not GO-READY;
  - BASE and NEW are the same fill, or a pins.json lacks `run_id` or
    `repo_commit`, or its `version` differs;
  - the candidate moved: any `candidate.*` leaf, `candidate_source_commit`
    or `controller_batch.candidate_manifest_sha256`;
  - a kernel moved: the custom kernel (`rocky_kernel_plan.kernel_build_id`,
    `.release`, `.manifest_sha256`, `candidate.kernel_build_id`) or Rocky's
    stock default kernel (`rocky_kernel_plan.stock_default_kernel`);
  - the run scope moved: `run_scope.controller_cases`, `.deferred`,
    `.family_mode`, `.sheet_order`, `controller_batch.cases_planned`,
    `controller_batch.deferred`, the `LiveFamilies` views and
    `stop_rather_than_legacy` in `live_families_tx4`;
  - the plan moved: docs/lab/zq3-run-plan.md or docs/lab/Run-sheet-passes.md
    differ between the two pin commits outside their status blocks (a
    paragraph starting "**State after zq3-rNN**" or "**zq3-rNN fill**" and the
    bullet list right after it) and outside the plan's own section "Fill
    review: full or delta", or git cannot tell;
  - a status block's obligations moved: its bullets ("The fill after zq3-rNN
    must also: - ...") bind the next fill, so any added, removed or edited
    bullet counts. A status block's lead paragraph (the run record) alone
    does not force a full review, but its diff is printed in full.

Exit 0: a delta review may do. Exit 1: a full review is required. Exit 2:
usage error or unreadable input; no verdict.
"""
import argparse
import difflib
import json
import re
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLAN_DOCS = ("docs/lab/zq3-run-plan.md", "docs/lab/Run-sheet-passes.md")
TOOLS_PATHS = ("tools", "docs/lab", ":(exclude)docs/lab/results")
REFILL = re.compile(r"^refill_r\d+$")
VERDICT = re.compile(r"(?:fill review round \d+|^## Round \d+.*?): (GO-READY|BLOCKED)\b")

# A plan doc's status blocks ("**State after zq3-rNN**", "**zq3-rNN fill**" and
# the bullet list after them) record runs and fills. Their bullets are the next
# fill's obligations ("must also"), compared on their own.
STATUS = re.compile(r"^\*\*(State after zq3-r\d+|zq3-r\d+ fill)\*\*")
# The plan's own review-rule section governs reviews, not what a run does.
REVIEW_RULE = "## Fill review: full or delta"


def under(path, *keys):
    return any(path == k or path.startswith(k + ".") for k in keys)


# (label, predicate on a dotted pins path). under("candidate") covers every
# candidate.* leaf; the other two candidate keys live outside that object.
FULL_REVIEW_PINS = (
    ("candidate moved", lambda p: under(p, "candidate", "candidate_source_commit",
                                        "controller_batch.candidate_manifest_sha256")),
    ("kernel moved", lambda p: under(p, "rocky_kernel_plan.kernel_build_id", "rocky_kernel_plan.release",
                                     "rocky_kernel_plan.manifest_sha256",
                                     "rocky_kernel_plan.stock_default_kernel")),
    ("run scope moved", lambda p: under(p, "run_scope.controller_cases", "run_scope.deferred",
                                        "run_scope.family_mode", "run_scope.sheet_order",
                                        "controller_batch.cases_planned", "controller_batch.deferred",
                                        "live_families_tx4.spec_views_live_families",
                                        "live_families_tx4.runtime_config_views_live_families",
                                        "live_families_tx4.stop_rather_than_legacy")),
)


class InputError(Exception):
    pass


def load_pins(fill):
    path = fill / "pins.json"
    try:
        with open(path, encoding="utf-8") as f:
            pins = json.load(f)
    except (OSError, ValueError) as e:
        raise InputError(f"{path}: {e}") from e
    if not isinstance(pins, dict):
        raise InputError(f"{path}: not a JSON object")
    return pins


def renamer(base_pins, new_pins, base_dir, new_dir):
    """Map BASE's run-ID spellings to NEW's, so a pure rename is no change."""
    pairs = []
    old, new = base_pins.get("run_id"), new_pins.get("run_id")
    if isinstance(old, str) and isinstance(new, str) and old != new:
        pairs.append((old, new))
        pairs.append((old.replace("-", ""), new.replace("-", "")))
    if base_dir.name != new_dir.name:
        pairs.append((base_dir.name, new_dir.name))
    roots = (private_root(base_pins), private_root(new_pins))
    if all(roots) and roots[0] != roots[1]:
        pairs.append(roots)
    pairs.sort(key=lambda p: -len(p[0]))

    def rename(value):
        if isinstance(value, str):
            for a, b in pairs:
                value = value.replace(a, b)
            return value
        if isinstance(value, list):
            return [rename(v) for v in value]
        if isinstance(value, dict):
            return {rename(k): rename(v) for k, v in value.items()}
        return value
    return rename


def private_root(pins):
    """The private fill tree's parent directory name, e.g. hfs-xz3-20261213-r34 in
    /home/…/hfs-xz3-20261213-r34/zq3-r34-fill/…; None when pins name none."""
    run_id = pins.get("run_id")
    if not isinstance(run_id, str):
        return None
    found = re.findall(r"/([^/\"]+)/" + re.escape(run_id) + r"-fill/", json.dumps(pins))
    return max(set(found), key=found.count) if found else None


def flatten(value, prefix=""):
    """Dotted leaf paths; list items are indexed (`args.3`)."""
    if isinstance(value, dict):
        if not value:
            yield prefix, {}
        for k, v in value.items():
            yield from flatten(v, f"{prefix}.{k}" if prefix else str(k))
    elif isinstance(value, list):
        if not value:
            yield prefix, []
        for i, v in enumerate(value):
            yield from flatten(v, f"{prefix}.{i}")
    else:
        yield prefix, value


def pin_delta(base_pins, new_pins, rename):
    base = {k: v for k, v in rename(base_pins).items() if not REFILL.match(k)}
    new = {k: v for k, v in new_pins.items() if not REFILL.match(k)}
    b, n = dict(flatten(base)), dict(flatten(new))
    changed = [(p, b[p], n[p]) for p in sorted(b.keys() & n.keys()) if b[p] != n[p]]
    added = [(p, n[p]) for p in sorted(n.keys() - b.keys())]
    removed = [(p, b[p]) for p in sorted(b.keys() - n.keys())]
    return changed, added, removed


def review_verdict(fill):
    """The last verdict in BASE's REVIEW-*.md, or None."""
    verdict = None
    for path in sorted(fill.glob("REVIEW-*.md")):
        try:
            text = path.read_text(encoding="utf-8")
        except OSError:
            continue
        for line in text.splitlines():
            m = VERDICT.search(line)
            if m:
                verdict = m.group(1)
    return verdict


def git(repo, *args):
    return subprocess.run(["git", "-C", str(repo), *args], capture_output=True, text=True, timeout=60, check=False)


def split_plan(text):
    """Split a plan doc into procedure, status blocks and the obligations in them.

    procedure: everything but the status blocks and the plan's review-rule
    section. status: every status block, lead paragraph and bullets, in order.
    obligations: only the bullet lists of the status blocks ("The fill after
    zq3-rNN must also: - ..."), which bind the next fill.
    """
    procedure, status, obligations = [], [], []
    in_block = in_rule = False
    for para in re.split(r"\n\s*\n", text):
        para = para.strip("\n")
        if para.startswith(REVIEW_RULE):
            in_rule = True
            continue
        if in_rule and not para.startswith("## "):
            continue
        in_rule = False
        if STATUS.match(para):
            in_block = True
            status.append(para)
            continue
        if in_block and para.startswith(("- ", "  ")):
            status.append(para)
            obligations.append(para)
            continue
        in_block = False
        procedure.append(para)
    return {k: "\n\n".join(v) for k, v in
            (("procedure", procedure), ("status", status), ("obligations", obligations))}


def strip_status(text):
    """The plan doc's procedure: no status blocks, no review-rule section."""
    return split_plan(text)["procedure"]


def show(repo, commit, path):
    r = git(repo, "show", f"{commit}:{path}")
    return r.stdout if r.returncode == 0 else None


def plan_parts(repo, old, new):
    """[(path, split_plan at old, split_plan at new)] for both plan docs; None when git cannot tell."""
    parts = []
    for path in PLAN_DOCS:
        a, b = show(repo, old, path), show(repo, new, path)
        if a is None or b is None:
            return None
        parts.append((path, split_plan(a), split_plan(b)))
    return parts


def full_review_reasons(base, new, base_pins, new_pins, changed, added, removed, repo):
    reasons = []
    if base.resolve() == new.resolve():
        reasons.append("BASE and NEW are the same fill")
    verdict = review_verdict(base)
    if verdict != "GO-READY":
        reasons.append(f"BASE's last review verdict is {verdict or 'missing'}, not GO-READY")
    for key in ("run_id", "repo_commit"):
        for name, pins in (("BASE", base_pins), ("NEW", new_pins)):
            if not isinstance(pins.get(key), str) or not pins.get(key):
                reasons.append(f"{name} pins.json has no {key}")
    if base_pins.get("version") != new_pins.get("version"):
        reasons.append(f"pins.json version moved: {base_pins.get('version')!r} -> {new_pins.get('version')!r}")
    paths = [p for p, *_ in changed] + [p for p, _ in added] + [p for p, _ in removed]
    for label, pred in FULL_REVIEW_PINS:
        hits = [p for p in paths if pred(p)]
        if hits:
            shown = ", ".join(hits[:5]) + (f" (+{len(hits) - 5} more)" if len(hits) > 5 else "")
            reasons.append(f"{label}: {shown}")
    old, new_c = base_pins.get("repo_commit"), new_pins.get("repo_commit")
    if isinstance(old, str) and isinstance(new_c, str) and old and new_c:
        plans = plan_parts(repo, old, new_c)
        if plans is None:
            reasons.append(f"git cannot compare the plan docs between {old[:12]} and {new_c[:12]}")
            plans = []
        span = f"between {old[:12]} and {new_c[:12]}"
        moved = [path for path, a, b in plans if a["procedure"] != b["procedure"]]
        if moved:
            reasons.append(f"plan moved: {', '.join(moved)} differ outside their status blocks {span}")
        bound = [path for path, a, b in plans if a["obligations"] != b["obligations"]]
        if bound:
            reasons.append(f"status-block obligations moved: {', '.join(bound)} 'must also' bullets differ {span}")
    return reasons


def short(value, limit=100):
    text = json.dumps(value, ensure_ascii=False, sort_keys=True)
    return text if len(text) <= limit else text[:limit - 1] + "…"


def sheet_diff(base, new, rename, context):
    def lines(fill):
        path = fill / "run-sheet.md"
        try:
            return path.read_text(encoding="utf-8").splitlines(keepends=True)
        except OSError as e:
            raise InputError(f"{path}: {e}") from e
    old = [rename(line) for line in lines(base)]
    return list(difflib.unified_diff(old, lines(new), f"{base.name}/run-sheet.md (renamed)",
                                     f"{new.name}/run-sheet.md", n=context))


def facts(fill):
    d = fill / "facts"
    return sorted(p.name for p in d.iterdir()) if d.is_dir() else []


def write_diff(out, title, a, b, name_a, name_b, context):
    d = list(difflib.unified_diff(a.splitlines(True), b.splitlines(True), name_a, name_b, n=context))
    if d:
        print(f"\n== {title} ==", file=out)
        out.writelines(d)
        if not d[-1].endswith("\n"):
            print(file=out)


def print_verdict(out, reasons):
    if reasons:
        print("verdict: FULL REVIEW REQUIRED", file=out)
        for r in reasons:
            print(f"  reason: {r}", file=out)
    else:
        print("verdict: delta review allowed (still read every line below, check the new facts in full and "
              "rerun the fill's scripted checks)", file=out)


def print_pins(out, base_pins, new_pins, changed, added, removed):
    print(f"\n== pins.json: {len(changed)} changed, {len(added)} added, {len(removed)} removed "
          "(after the run-ID rename) ==", file=out)
    for p, a, b in changed:
        print(f"~ {p}: {short(a)} -> {short(b)}", file=out)
    for p, v in added:
        print(f"+ {p}: {short(v)}", file=out)
    for p, v in removed:
        print(f"- {p}: {short(v)}", file=out)
    notes = sorted(k for k in list(base_pins) + list(new_pins) if REFILL.match(k))
    if notes:
        print(f"refill notes, not compared: {', '.join(notes)}", file=out)


def print_repo(out, repo, old_c, new_c):
    """The tools stat, each plan doc's procedure diff and its full status-block diff."""
    print(f"\n== tools and lab docs between pin commits {str(old_c)[:12]}..{str(new_c)[:12]} ==", file=out)
    if old_c == new_c:
        print("(same pin commit)", file=out)
        return
    r = git(repo, "diff", "--stat", str(old_c), str(new_c), "--", *TOOLS_PATHS)
    print(r.stdout.rstrip() if r.returncode == 0 else f"(git diff failed: {r.stderr.strip()})", file=out)
    for path, a, b in plan_parts(repo, str(old_c), str(new_c)) or []:
        names = (f"{path}@{str(old_c)[:12]}", f"{path}@{str(new_c)[:12]}")
        write_diff(out, f"{path} outside its status blocks", a["procedure"], b["procedure"], *names, 2)
        write_diff(out, f"{path} status blocks (read in full: a 'must also' bullet binds the new fill)",
                   a["status"], b["status"], *names, 2)


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("base", type=Path, help="the last reviewed fill directory")
    ap.add_argument("new", type=Path, help="the new fill directory")
    ap.add_argument("--repo", type=Path, default=HERE.parents[1], help="git repository for the commit checks")
    ap.add_argument("--sheet-context", type=int, default=3, help="context lines in the sheet diff")
    args = ap.parse_args(argv)
    try:
        for d in (args.base, args.new):
            if not d.is_dir():
                raise InputError(f"{d}: not a directory")
        base_pins, new_pins = load_pins(args.base), load_pins(args.new)
        rename = renamer(base_pins, new_pins, args.base, args.new)
        changed, added, removed = pin_delta(base_pins, new_pins, rename)
        diff = sheet_diff(args.base, args.new, rename, args.sheet_context)
        reasons = full_review_reasons(args.base, args.new, base_pins, new_pins, changed, added, removed, args.repo)
    except (InputError, OSError, subprocess.SubprocessError) as e:
        print(f"fill-delta: {e}", file=sys.stderr)
        return 2
    out = sys.stdout
    print(f"fill-delta: {base_pins.get('run_id')} ({args.base.name}) -> {new_pins.get('run_id')} ({args.new.name})",
          file=out)
    print_verdict(out, reasons)
    print_pins(out, base_pins, new_pins, changed, added, removed)
    print("\n== facts files, names only (always new: check every file in full against the pins) ==", file=out)
    print(f"BASE: {', '.join(facts(args.base)) or '(none)'}", file=out)
    print(f"NEW:  {', '.join(facts(args.new)) or '(none)'}", file=out)
    print_repo(out, args.repo, base_pins.get("repo_commit"), new_pins.get("repo_commit"))
    print(f"\n== run-sheet.md: {sum(1 for l in diff if l[:1] in '+-' and l[:3] not in ('+++', '---'))} "
          "changed lines (after the run-ID rename) ==", file=out)
    out.writelines(diff)
    return 1 if reasons else 0


if __name__ == "__main__":
    sys.exit(main())
